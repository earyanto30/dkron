//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dktypes "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type noUpdates struct{}

func (noUpdates) Update([]byte, bool) (int64, error) { return 0, nil }

// stubPython puts a python3 command in the PATH that runs the scripts with sh, and only
// records what pip would install. It returns the cache and a function that counts installs.
func stubPython(t *testing.T) (string, func() int) {
	dir := t.TempDir()
	log := filepath.Join(dir, "installs")
	stub := `#!/bin/sh
case "$1 $2" in
"-c "*) echo 3.12 ;;
"-m venv") mkdir -p "$3/bin" && cp "$0" "$3/bin/python" ;;
"-m pip")
	sleep 0.3
	for last; do :; done
	echo "$PIP_INDEX_URL $*" >> ` + log + `
	for file; do case "$file" in *requirements.txt) if grep -q missing "$file"; then echo "No matching distribution"; exit 1; fi ;; esac; done ;;
*) exec sh "$1" ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "python3"), []byte(stub), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", dir)
	return filepath.Join(dir, "dkron-python"), func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "\n")
	}
}

func execute(t *testing.T, config map[string]string) *dktypes.ExecuteResponse {
	resp, err := (&Python{}).Execute(&dktypes.ExecuteRequest{JobName: "my job", Config: config}, noUpdates{})
	require.NoError(t, err)
	return resp
}

func TestRunsScript(t *testing.T) {
	_, installs := stubPython(t)
	t.Setenv("DKRON_ENCRYPT", "key of the cluster")

	resp := execute(t, map[string]string{"script": `echo "$ENV_JOB_NAME,$A,$B,$DKRON_ENCRYPT."`, "env": "A=1, B=x=y"})
	assert.Empty(t, resp.Error)
	assert.Equal(t, "my job,1,x=y,.\n", string(resp.Output))
	assert.Zero(t, installs(), "no libraries")

	resp = execute(t, map[string]string{"script": "echo boom >&2; exit 3"})
	assert.Equal(t, "python: script failed: exit status 3", resp.Error)
	assert.Equal(t, "boom\n", string(resp.Output))
}

func TestInstallsLibrariesOnce(t *testing.T) {
	cache, installs := stubPython(t)
	config := map[string]string{"script": "echo ok", "requirements": "requests==2.32.3\npandas"}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			resp, _ := (&Python{}).Execute(&dktypes.ExecuteRequest{Config: config}, noUpdates{})
			assert.Empty(t, resp.Error)
			assert.True(t, strings.HasSuffix(string(resp.Output), "ok\n"))
		})
	}
	wg.Wait()
	assert.Equal(t, 1, installs(), "jobs at the same time share the installation")

	config["requirements"] = "# comment\n requests==2.32.3 \n\npandas\n"
	assert.Equal(t, "ok\n", string(execute(t, config).Output))
	assert.Equal(t, 1, installs(), "same libraries")

	config["index_url"] = "https://pypi.example.com/simple"
	execute(t, config)
	assert.Equal(t, 2, installs(), "other index")

	config["cache"] = "false"
	execute(t, config)
	execute(t, config)
	assert.Equal(t, 4, installs(), "without cache")
	envs, _ := filepath.Glob(filepath.Join(cache, "envs", "*", readyFile))
	assert.Len(t, envs, 2)
}

func TestFailedInstallIsNotKept(t *testing.T) {
	_, installs := stubPython(t)
	config := map[string]string{"script": "echo ok", "requirements": "missing"}
	for range 2 {
		resp := execute(t, config)
		assert.Equal(t, "python: can't install the libraries: exit status 1", resp.Error)
		assert.Contains(t, string(resp.Output), "No matching distribution")
	}
	assert.Equal(t, 2, installs())
}

func TestTimeoutStopsChildren(t *testing.T) {
	stubPython(t)
	file := filepath.Join(t.TempDir(), "late")
	start := time.Now()
	resp := execute(t, map[string]string{"script": "(sleep 1; touch " + file + ") & wait", "timeout": "300ms"})
	assert.Equal(t, "python: timeout of 300ms exceeded, script stopped", resp.Error)
	assert.Less(t, time.Since(start), time.Second)
	time.Sleep(time.Second)
	assert.NoFileExists(t, file)

	resp = execute(t, map[string]string{"script": "true", "requirements": "slow", "timeout": "100ms"})
	assert.Equal(t, "python: timeout of 100ms exceeded while installing the libraries", resp.Error)
}

func TestRemovesUnusedLibraries(t *testing.T) {
	cache, _ := stubPython(t)
	old := time.Now().Add(-unusedAfter - time.Hour)
	envs := func() []string {
		names, _ := filepath.Glob(filepath.Join(cache, "envs", "*", readyFile))
		return names
	}

	execute(t, map[string]string{"script": "true", "requirements": "unused"})
	require.Len(t, envs(), 1)
	unused := envs()[0]
	require.NoError(t, os.Chtimes(unused, old, old))
	download := filepath.Join(cache, "pip", "download")
	require.NoError(t, os.MkdirAll(filepath.Dir(download), 0o700))
	require.NoError(t, os.WriteFile(download, nil, 0o600))
	require.NoError(t, os.Chtimes(download, old, old))

	// The script of this one keeps using it, although its date is old
	running := make(chan struct{})
	go func() {
		defer close(running)
		execute(t, map[string]string{"script": "sleep 1.5", "requirements": "running"})
	}()
	require.Eventually(t, func() bool { return len(envs()) == 1 && envs()[0] != unused }, 3*time.Second, 10*time.Millisecond)
	assert.NoFileExists(t, download)
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, os.Chtimes(envs()[0], old, old))

	execute(t, map[string]string{"script": "true", "requirements": "new"})
	assert.Len(t, envs(), 2)
	<-running
}
