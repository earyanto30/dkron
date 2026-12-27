//go:build !windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/armon/circbuf"

	dktypes "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	dkplugin "github.com/distribworks/dkron/v4/plugin"
)

const (
	// maxBufSize limits how much output we keep in memory.
	maxBufSize = 256000
	// unusedAfter is when the libraries that no job used are deleted.
	unusedAfter = 30 * 24 * time.Hour
	// readyFile marks the environments that were installed completely.
	readyFile = ".dkron-ready"
)

// Python runs scripts using the python3 command of the node.
type Python struct{}

// Execute installs the libraries if needed, runs the script and waits for it to finish.
//
//	"executor": "python",
//	"executor_config": {
//	    "script": "import requests\nprint(requests.__version__)",
//	    "requirements": "requests==2.32.3",        // libraries, one per line as in requirements.txt
//	    "index_url": "https://pypi.org/simple",    // where to download the libraries from
//	    "cache": "true",                           // keep the installed libraries for the next runs
//	    "env": "KEY1=value1,KEY2=value2",          // environment variables of the script
//	    "timeout": "10m"                           // stop after this time, including the installation
//	}
func (p *Python) Execute(args *dktypes.ExecuteRequest, cb dkplugin.StatusHelper) (*dktypes.ExecuteResponse, error) {
	out, err := p.ExecuteImpl(args, cb)
	resp := &dktypes.ExecuteResponse{Output: out}
	if err != nil {
		resp.Error = "python: " + err.Error()
	}
	return resp, nil
}

// ExecuteImpl runs the script and returns its output.
func (p *Python) ExecuteImpl(args *dktypes.ExecuteRequest, cb dkplugin.StatusHelper) ([]byte, error) {
	if strings.TrimSpace(args.Config["script"]) == "" {
		return nil, errors.New("script is required")
	}
	cache := true
	if value := args.Config["cache"]; value != "" {
		var err error
		if cache, err = strconv.ParseBool(value); err != nil {
			return nil, fmt.Errorf("cache is %q, use true or false", value)
		}
	}
	env := []string{"ENV_JOB_NAME=" + args.JobName, "PYTHONUNBUFFERED=1"}
	for _, item := range dkplugin.SplitList(args.Config["env"]) {
		if strings.Index(item, "=") < 1 {
			return nil, fmt.Errorf("env %q must have the format KEY=value", item)
		}
		env = append(env, item)
	}

	ctx := context.Background()
	timeout := args.Config["timeout"]
	if timeout != "" {
		d, err := time.ParseDuration(timeout)
		if err != nil {
			return nil, fmt.Errorf("invalid timeout: %w", err)
		}
		if d <= 0 {
			return nil, errors.New("timeout must be positive")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	dir, err := os.MkdirTemp("", "dkron-python-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "job.py")
	if err := os.WriteFile(script, []byte(args.Config["script"]), 0o600); err != nil {
		return nil, err
	}

	output, err := circbuf.NewBuffer(maxBufSize)
	if err != nil {
		return nil, err
	}
	w := &reportingWriter{buffer: output, cb: cb}

	python := "python3"
	if requirements := normalize(args.Config["requirements"]); requirements != "" {
		inst := installer{ctx: ctx, out: w, dir: dir, requirements: requirements, indexURL: args.Config["index_url"]}
		var release func()
		if cache {
			python, release, err = inst.cached()
		} else {
			python, release, err = inst.temporary()
		}
		if err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("timeout of %s exceeded while installing the libraries", timeout)
			}
			return output.Bytes(), err
		}
		defer release()
	}

	err = run(ctx, dir, env, w, python, script)
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("timeout of %s exceeded, script stopped", timeout)
	} else if err != nil {
		err = fmt.Errorf("script failed: %w", err)
	}
	return output.Bytes(), err
}

// normalize removes the differences that don't change what is installed.
func normalize(requirements string) string {
	var lines []string
	for _, line := range strings.Split(requirements, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// run runs a command in its own process group, so the timeout also stops its children.
func run(ctx context.Context, dir string, env []string, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	for _, item := range os.Environ() {
		// Libraries are code from others, don't hand them the keys of the cluster
		if !strings.HasPrefix(item, "DKRON_") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	// Using the same writer for both makes exec serialize the writes
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

type installer struct {
	ctx          context.Context
	out          io.Writer
	dir          string
	requirements string
	indexURL     string
}

func (i *installer) temporary() (string, func(), error) {
	venv := filepath.Join(i.dir, "venv")
	return filepath.Join(venv, "bin", "python"), func() {}, i.install(venv, "")
}

// cached returns the python command of the environment that has the libraries, which is
// installed only if no job did it before. It can't be deleted until release is called.
func (i *installer) cached() (python string, release func(), err error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", nil, fmt.Errorf("can't find where to keep the libraries: %w", err)
	}
	base = filepath.Join(base, "dkron-python")
	envs := filepath.Join(base, "envs")
	if err := os.MkdirAll(envs, 0o700); err != nil {
		return "", nil, err
	}
	// Environments only work with the version of python that created them
	version, err := exec.CommandContext(i.ctx, "python3", "-c", "import sys; print(sys.executable, sys.version)").Output()
	if err != nil {
		return "", nil, fmt.Errorf("can't run python3 on this node: %w", err)
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{string(version), i.indexURL, i.requirements}, "\x00")))
	venv := filepath.Join(envs, hex.EncodeToString(sum[:16]))
	ready := filepath.Join(venv, readyFile)

	lock, err := os.OpenFile(venv+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			lock.Close()
		}
	}()
	// Jobs share the lock while they use the environment, only installing needs it alone
	for {
		if tryLock(lock, syscall.LOCK_SH) {
			// Its date is the last time it was used
			now := time.Now()
			if os.Chtimes(ready, now, now) == nil {
				break
			}
		}
		if tryLock(lock, syscall.LOCK_EX) {
			if _, err := os.Stat(ready); err != nil {
				if err := os.RemoveAll(venv); err != nil {
					return "", nil, err
				}
				if err := i.install(venv, filepath.Join(base, "pip")); err != nil {
					os.RemoveAll(venv)
					return "", nil, err
				}
				if err := os.WriteFile(ready, nil, 0o600); err != nil {
					return "", nil, err
				}
				removeUnused(base)
			}
			continue
		}
		select {
		case <-i.ctx.Done():
			return "", nil, i.ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return filepath.Join(venv, "bin", "python"), func() { lock.Close() }, nil
}

// install creates an environment with the libraries. Without pipCache nothing is kept.
func (i *installer) install(venv, pipCache string) error {
	requirements := filepath.Join(i.dir, "requirements.txt")
	if err := os.WriteFile(requirements, []byte(i.requirements+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Fprintln(i.out, "Installing the libraries")
	if err := run(i.ctx, i.dir, nil, i.out, "python3", "-m", "venv", venv); err != nil {
		return fmt.Errorf("can't create the environment for the libraries: %w", err)
	}
	args := []string{"-m", "pip", "install", "--quiet", "--no-input", "--disable-pip-version-check", "--requirement", requirements}
	var env []string
	if i.indexURL != "" {
		// Not an argument, because other users of the node could see its password
		env = append(env, "PIP_INDEX_URL="+i.indexURL)
	}
	if pipCache != "" {
		env = append(env, "PIP_CACHE_DIR="+pipCache)
	} else {
		args = append(args, "--no-cache-dir")
	}
	if err := run(i.ctx, i.dir, env, i.out, filepath.Join(venv, "bin", "python"), args...); err != nil {
		return fmt.Errorf("can't install the libraries: %w", err)
	}
	return nil
}

// tryLock takes the lock if it's free. If it isn't, the lock that the file had is lost.
func tryLock(file *os.File, how int) bool {
	return syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB) == nil
}

// removeUnused frees the space of libraries that no job used for a long time.
func removeUnused(base string) {
	limit := time.Now().Add(-unusedAfter)
	locks, _ := filepath.Glob(filepath.Join(base, "envs", "*.lock"))
	for _, name := range locks {
		venv := strings.TrimSuffix(name, ".lock")
		info, err := os.Stat(filepath.Join(venv, readyFile))
		if err != nil || info.ModTime().After(limit) {
			continue
		}
		if lock, err := os.OpenFile(name, os.O_RDWR, 0o600); err == nil {
			// A script may be using it since before the limit
			if tryLock(lock, syscall.LOCK_EX) {
				os.RemoveAll(venv)
			}
			lock.Close()
		}
	}
	_ = filepath.WalkDir(filepath.Join(base, "pip"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(limit) {
			os.Remove(path)
		}
		return nil
	})
}

// reportingWriter keeps the output and streams it to the server.
type reportingWriter struct {
	buffer *circbuf.Buffer
	cb     dkplugin.StatusHelper
}

func (w *reportingWriter) Write(data []byte) (int, error) {
	// A failed progress update must not stop the job
	_, _ = w.cb.Update(data, false)
	return w.buffer.Write(data)
}
