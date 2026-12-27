package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dktypes "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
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

// fakeCluster is a Kubernetes API with one job. Each request of its pods returns the next
// state, and the last one is repeated. An empty state means there are no pods.
type fakeCluster struct {
	sync.Mutex
	states    []string
	logs      []string // answers to the requests of logs, the last one is repeated
	noJob     bool
	namespace string
	created   *batchv1.Job
	deleted   bool
}

func next(list *[]string) string {
	item := (*list)[0]
	if len(*list) > 1 {
		*list = (*list)[1:]
	}
	return item
}

func (f *fakeCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	notFound := func() {
		w.WriteHeader(404)
		_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Header.Get("Authorization") != "Bearer secret":
		w.WriteHeader(401)
	case r.Method == "POST":
		f.namespace = strings.Split(r.URL.Path, "/")[5]
		f.created = &batchv1.Job{}
		_ = json.NewDecoder(r.Body).Decode(f.created)
		_ = json.NewEncoder(w).Encode(f.created)
	case r.Method == "DELETE":
		f.deleted = true
		_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
	case strings.HasSuffix(r.URL.Path, "/log"):
		_, _ = fmt.Fprint(w, next(&f.logs))
	case strings.HasSuffix(r.URL.Path, "/pods"):
		state, pods := next(&f.states), ""
		if state != "" {
			pods = fmt.Sprintf(`{"metadata":{"name":"p"},"status":{"containerStatuses":[
				{"name":"sidecar","state":{"running":{}}},{"name":"job","state":%s}]}}`, state)
		}
		_, _ = fmt.Fprintf(w, `{"kind":"PodList","apiVersion":"v1","items":[%s]}`, pods)
	case f.noJob:
		notFound()
	default:
		_ = json.NewEncoder(w).Encode(f.created)
	}
}

const (
	waiting   = `{"waiting":{"reason":"ContainerCreating"}}`
	running   = `{"running":{}}`
	succeeded = `{"terminated":{"exitCode":0,"reason":"Completed"}}`
)

func start(t *testing.T, f *fakeCluster) {
	pollInterval = 10 * time.Millisecond
	server := httptest.NewTLSServer(f)
	t.Cleanup(server.Close)
	file := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf(`
apiVersion: v1
kind: Config
current-context: main
clusters: [{name: c, cluster: {server: %q, insecure-skip-tls-verify: true}}, {name: down, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: secret}}]
contexts:
  - {name: main, context: {cluster: down, user: u}}
  - {name: other, context: {cluster: c, user: u, namespace: batch}}
`, server.URL)), 0o600))
	t.Setenv("KUBECONFIG", file)
}

func execute(t *testing.T, config map[string]string) (*dktypes.ExecuteResponse, *updates) {
	cb := &updates{}
	if config["context"] == "" {
		config["context"] = "other"
	}
	resp, err := (&Kubernetes{}).Execute(&dktypes.ExecuteRequest{JobName: "My_job é", Config: config}, cb)
	require.NoError(t, err)
	return resp, cb
}

func TestRunsJob(t *testing.T) {
	// The first connection to the logs is lost
	f := &fakeCluster{states: []string{"", waiting, running, running, succeeded}, logs: []string{"one\n", "one\ntwo\n", "one\ntwo\nthree\n"}}
	start(t, f)

	resp, cb := execute(t, map[string]string{
		"image": "alpine:3", "command": `sh -c "echo $(date) | cat"`, "env": "A=1, B=x=y", "cpu": "500m", "memory": "64Mi", "timeout": "1m",
	})

	assert.Empty(t, resp.Error)
	assert.Equal(t, "one\ntwo\nthree\n", string(resp.Output))
	assert.Equal(t, string(resp.Output), cb.out, "output is streamed")
	assert.True(t, f.deleted)
	assert.Equal(t, "batch", f.namespace, "the namespace of the context")

	assert.Regexp(t, `^dkron-my-job-[0-9a-f]{12}$`, f.created.Name)
	assert.Equal(t, "My_job é", f.created.Annotations["dkron.io/job"])
	assert.EqualValues(t, 0, *f.created.Spec.BackoffLimit)
	assert.EqualValues(t, 120, *f.created.Spec.ActiveDeadlineSeconds)
	container := f.created.Spec.Template.Spec.Containers[0]
	assert.Equal(t, "alpine:3", container.Image)
	assert.Equal(t, []string{"sh", "-c", "echo $$(date) | cat"}, container.Args)
	env := map[string]string{}
	for _, e := range container.Env {
		env[e.Name] = e.Value
	}
	assert.Equal(t, map[string]string{"ENV_JOB_NAME": "My_job é", "A": "1", "B": "x=y"}, env)
	assert.Equal(t, "500m", container.Resources.Limits.Cpu().String())
	assert.Equal(t, "64Mi", container.Resources.Requests.Memory().String())
}

func TestReportsFailures(t *testing.T) {
	for want, f := range map[string]*fakeCluster{
		"kubernetes: container failed: exit code 3 (Error)": {states: []string{`{"terminated":{"exitCode":3,"reason":"Error"}}`}},
		"kubernetes: can't start the container: ImagePullBackOff no such image": {states: []string{
			`{"waiting":{"reason":"ErrImagePull"}}`, `{"waiting":{"reason":"ImagePullBackOff","message":"no such image"}}`}},
		"kubernetes: the job was deleted from the cluster": {states: []string{waiting, ""}, noJob: true},
	} {
		f.logs = []string{"boom\n"}
		start(t, f)
		resp, _ := execute(t, map[string]string{"image": "alpine", "namespace": "jobs"})
		assert.Equal(t, want, resp.Error)
		assert.Equal(t, "jobs", f.namespace)
		assert.True(t, f.deleted)
		if strings.Contains(want, "exit code") {
			assert.Equal(t, "boom\n", string(resp.Output))
		}
	}
}

func TestTimeoutDeletesJob(t *testing.T) {
	f := &fakeCluster{states: []string{waiting}}
	start(t, f)
	resp, _ := execute(t, map[string]string{"image": "alpine", "timeout": "200ms"})
	assert.Equal(t, "kubernetes: timeout of 200ms exceeded while waiting for the container to start: ContainerCreating", resp.Error)
	assert.True(t, f.deleted)
}

func TestRejectsInvalidConfig(t *testing.T) {
	f := &fakeCluster{}
	start(t, f)
	for want, config := range map[string]map[string]string{
		"image is required":     {},
		"sh -c":                 {"image": "alpine", "command": "echo a | cat"},
		"KEY=value":             {"image": "alpine", "env": "SECRET"},
		"invalid timeout":       {"image": "alpine", "timeout": "soon"},
		"must be positive":      {"image": "alpine", "timeout": "-1s"},
		"invalid memory":        {"image": "alpine", "memory": "lots"},
		`"missing" does not`:    {"image": "alpine", "context": "missing"},
		"can't create the job:": {"image": "alpine", "context": "main"},
	} {
		resp, _ := execute(t, config)
		assert.Contains(t, resp.Error, want)
	}
	assert.Nil(t, f.created)
}
