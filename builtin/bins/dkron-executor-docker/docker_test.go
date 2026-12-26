package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	dktypes "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type updates struct {
	sync.Mutex
	out string
}

func (u *updates) Update(b []byte, _ bool) (int64, error) {
	u.Lock()
	defer u.Unlock()
	u.out += string(b)
	return 0, nil
}

// stubDocker puts a docker command in the PATH that records its arguments, one per
// line, and then runs the script. It returns a function that reads the calls.
func stubDocker(t *testing.T, script string) func() string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + log + "\n" + script + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}
}

func execute(t *testing.T, config map[string]string) (*dktypes.ExecuteResponse, *updates) {
	cb := &updates{}
	resp, err := (&Docker{}).Execute(&dktypes.ExecuteRequest{JobName: "my job", Config: config}, cb)
	require.NoError(t, err)
	return resp, cb
}

func TestRunsContainer(t *testing.T) {
	calls := stubDocker(t, "echo out; echo err >&2")

	resp, cb := execute(t, map[string]string{
		"image":   "alpine:3",
		"command": `sh -c "echo 'a b' | cat"`,
		"env":     "A=1, B=x=y",
		"volumes": "/logs:/var/log, data:/data:ro",
	})

	assert.Empty(t, resp.Error)
	assert.ElementsMatch(t, []string{"out", "err"}, strings.Fields(string(resp.Output)))
	assert.Equal(t, string(resp.Output), cb.out, "output is streamed")

	args := regexp.MustCompile(`dkron-my-job-[0-9a-f]+`).ReplaceAllString(calls(), "NAME")
	assert.Equal(t, strings.Join([]string{
		"run", "--rm", "--quiet", "--name=NAME", "--label=io.dkron.job=my job",
		"--env=ENV_JOB_NAME=my job", "--env=A=1", "--env=B=x=y",
		"--volume=/logs:/var/log", "--volume=data:/data:ro",
		"--", "alpine:3", "sh", "-c", "echo 'a b' | cat",
	}, "\n")+"\n", args)
}

func TestReportsFailure(t *testing.T) {
	stubDocker(t, "echo boom; exit 3")

	resp, _ := execute(t, map[string]string{"image": "alpine"})
	assert.Equal(t, "docker: container failed: exit status 3", resp.Error)
	assert.Equal(t, "boom\n", string(resp.Output))
}

func TestTimeoutRemovesContainer(t *testing.T) {
	calls := stubDocker(t, `if [ "$1" = run ]; then echo started; exec sleep 30; fi`)

	start := time.Now()
	resp, _ := execute(t, map[string]string{"image": "alpine", "timeout": "500ms"})

	assert.Less(t, time.Since(start), 10*time.Second)
	assert.Equal(t, "docker: timeout of 500ms exceeded, container removed", resp.Error)
	assert.Equal(t, "started\n", string(resp.Output))
	name := regexp.MustCompile(`--name=(\S+)`).FindStringSubmatch(calls())[1]
	assert.True(t, strings.HasSuffix(calls(), "rm\n--force\n"+name+"\n"), calls())
}

func TestRejectsInvalidConfig(t *testing.T) {
	calls := stubDocker(t, "")

	for want, config := range map[string]map[string]string{
		"image is required": {},
		"sh -c":             {"image": "alpine", "command": "echo a | cat"},
		"KEY=value":         {"image": "alpine", "env": "DKRON_AUTH_ADMIN_PASSWORD"},
		"timeout":           {"image": "alpine", "timeout": "soon"},
		"must be positive":  {"image": "alpine", "timeout": "-1s"},
	} {
		resp, _ := execute(t, config)
		assert.Contains(t, resp.Error, want)
	}
	assert.Empty(t, calls(), "docker must not run")
}
