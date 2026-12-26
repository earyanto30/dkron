package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/armon/circbuf"
	"github.com/mattn/go-shellwords"

	dktypes "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	dkplugin "github.com/distribworks/dkron/v4/plugin"
)

const (
	// maxBufSize limits how much output we keep in memory.
	maxBufSize    = 256000
	removeTimeout = 30 * time.Second
)

var invalidNameChars = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// Docker runs containers using the docker command of the node.
type Docker struct{}

// Execute runs a container and waits for it to finish.
//
//	"executor": "docker",
//	"executor_config": {
//	    "image": "alpine",                 // image to run
//	    "command": "echo \"Hello\"",       // command to run in the container
//	    "env": "KEY1=value1,KEY2=value2",  // environment variables of the container
//	    "volumes": "/logs:/var/log",       // comma separated list of volume mappings
//	    "timeout": "10m"                   // remove the container after this time
//	}
func (d *Docker) Execute(args *dktypes.ExecuteRequest, cb dkplugin.StatusHelper) (*dktypes.ExecuteResponse, error) {
	out, err := d.ExecuteImpl(args, cb)
	resp := &dktypes.ExecuteResponse{Output: out}
	if err != nil {
		resp.Error = err.Error()
	}
	return resp, nil
}

// ExecuteImpl runs the container and returns its output.
func (d *Docker) ExecuteImpl(args *dktypes.ExecuteRequest, cb dkplugin.StatusHelper) ([]byte, error) {
	name, err := containerName(args.JobName)
	if err != nil {
		return nil, err
	}
	runArgs, err := buildRunArgs(name, args)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()
	timeout := args.Config["timeout"]
	if timeout != "" {
		d, err := time.ParseDuration(timeout)
		if err != nil {
			return nil, fmt.Errorf("docker: invalid timeout: %w", err)
		}
		if d <= 0 {
			return nil, errors.New("docker: timeout must be positive")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	output, err := circbuf.NewBuffer(maxBufSize)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "docker", runArgs...)
	// Using the same writer for both makes exec serialize the writes
	w := &reportingWriter{buffer: output, cb: cb}
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = 5 * time.Second

	err = cmd.Run()
	if err != nil && ctx.Err() != nil {
		// Killing the docker command doesn't stop the container
		if err := removeContainer(name); err != nil {
			return output.Bytes(), fmt.Errorf("docker: timeout of %s exceeded, container %s may still be running: %w", timeout, name, err)
		}
		return output.Bytes(), fmt.Errorf("docker: timeout of %s exceeded, container removed", timeout)
	}
	if err != nil {
		return output.Bytes(), fmt.Errorf("docker: container failed: %w", err)
	}
	return output.Bytes(), nil
}

func buildRunArgs(name string, args *dktypes.ExecuteRequest) ([]string, error) {
	image := args.Config["image"]
	if image == "" {
		return nil, errors.New("docker: image is required")
	}

	parser := shellwords.NewParser()
	command, err := parser.Parse(args.Config["command"])
	if err != nil {
		return nil, fmt.Errorf("docker: invalid command: %w", err)
	}
	// The parser stops at shell operators, which would silently cut the command
	if parser.Position >= 0 {
		return nil, errors.New(`docker: command can't use shell operators, wrap it in sh -c "..."`)
	}

	run := []string{
		"run", "--rm", "--quiet", "--name=" + name, "--label=io.dkron.job=" + args.JobName,
		"--env=ENV_JOB_NAME=" + args.JobName,
	}
	for _, env := range splitList(args.Config["env"]) {
		// Without a value docker would copy the variable from this node, which may be a secret
		if strings.Index(env, "=") < 1 {
			return nil, fmt.Errorf("docker: env %q must have the format KEY=value", env)
		}
		run = append(run, "--env="+env)
	}
	for _, volume := range splitList(args.Config["volumes"]) {
		run = append(run, "--volume="+volume)
	}
	return append(append(run, "--", image), command...), nil
}

func splitList(list string) []string {
	var items []string
	for _, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func containerName(jobName string) (string, error) {
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	return "dkron-" + invalidNameChars.ReplaceAllString(jobName, "-") + "-" + hex.EncodeToString(suffix), nil
}

func removeContainer(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), removeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "rm", "--force", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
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
