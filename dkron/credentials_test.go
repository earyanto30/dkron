package dkron

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/distribworks/dkron/v4/plugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leakyExecutor prints its configuration, and keeps it for the test.
type leakyExecutor struct {
	sync.Mutex
	config map[string]string
	fail   bool
}

func (e *leakyExecutor) Execute(args *typesv1.ExecuteRequest, cb plugin.StatusHelper) (*typesv1.ExecuteResponse, error) {
	e.Lock()
	defer e.Unlock()
	e.config = args.Config
	out := fmt.Sprintf("config: %v, encoded: %s", args.Config, base64.StdEncoding.EncodeToString([]byte(args.Config["token"])))
	_, _ = cb.Update([]byte(out), false)
	if e.fail {
		return nil, errors.New("failed with " + args.Config["token"])
	}
	return &typesv1.ExecuteResponse{Output: []byte(out)}, nil
}

func setupCredentialsTest(t *testing.T) (*authClient, *leakyExecutor) {
	c := setupAuthTest(t)
	c.agent.config.EncryptKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	executor := &leakyExecutor{}
	c.agent.ExecutorPlugins = map[string]plugin.Executor{"leaky": executor, "shell": executor}
	return c, executor
}

// runJob returns the output of the next execution of the job.
func (c *authClient) runJob(token, name string) *Execution {
	c.t.Helper()
	code, body := c.do(token, "DELETE", "/v1/jobs/"+name+"/executions", "")
	require.Equal(c.t, 200, code, body)
	code, body = c.do(token, "POST", "/v1/jobs/"+name, "")
	require.Equal(c.t, 200, code, body)
	var executions []*Execution
	require.Eventually(c.t, func() bool {
		_, body := c.do(token, "GET", "/v1/jobs/"+name+"/executions", "")
		executions = nil
		return json.Unmarshal([]byte(body), &executions) == nil && len(executions) == 1 && !executions[0].FinishedAt.IsZero()
	}, 10*time.Second, 50*time.Millisecond)
	return executions[0]
}

func TestCredentialsInJobs(t *testing.T) {
	c, executor := setupCredentialsTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	const password = `p@ss,"w/rd`
	created, _ := json.Marshal(map[string]string{"name": "db", "type": "username_password", "username": "bob@x", "secret": password})
	code, body := c.do(admin, "POST", "/v1/credentials", string(created))
	require.Equal(t, 201, code, body)
	code, _ = c.do(admin, "POST", "/v1/credentials", string(created))
	assert.Equal(t, 409, code)

	job := `{"name":"use","schedule":"@manually","executor":"leaky","executor_config":{
		"token":"{{credential:db}}", "user":"{{ credential:db:username }}", "url":"amqp://{{credential:db:username}}:{{credential:db}}@host",
		"headers":"[\"Authorization: Bearer {{credential:db}}\"]"}}`
	code, body = c.do(admin, "POST", "/v1/jobs", job)
	require.Equal(t, 201, code, body)

	execution := c.runJob(admin, "use")
	assert.True(t, execution.Success)
	assert.Equal(t, map[string]string{
		"token": password, "user": "bob@x", "url": "amqp://bob%40x:p%40ss%2C%22w%2Frd@host",
		"headers": `["Authorization: Bearer p@ss,\"w/rd"]`,
	}, executor.config)
	assert.Contains(t, execution.Output, "token:****")
	assert.Contains(t, execution.Output, "encoded: ****")
	for _, secret := range []string{password, `p@ss`, `p%40ss`, base64.StdEncoding.EncodeToString([]byte(password))} {
		assert.NotContains(t, execution.Output, secret)
	}

	executor.fail = true
	execution = c.runJob(admin, "use")
	assert.False(t, execution.Success)
	assert.Contains(t, execution.Output, "failed with ****")
	executor.fail = false

	// Commas don't split the env
	code, body = c.do(admin, "POST", "/v1/jobs", `{"name":"env","schedule":"@manually","executor":"shell","executor_config":{"command":"true","shell":"true","env":"A=1,B={{credential:db}}"}}`)
	require.Equal(t, 201, code, body)
	c.runJob(admin, "env")
	assert.Equal(t, []string{"A=1", "B=" + password}, plugin.SplitList(executor.config["env"]))

	// The secret is nowhere in the API or in the files
	for _, path := range []string{"/v1/credentials", "/v1/credentials/db", "/v1/jobs", "/v1/jobs/use", "/v1/jobs/use/executions", "/v1/audit"} {
		_, body := c.do(admin, "GET", path, "")
		assert.NotContains(t, body, "p@ss", path)
		assert.NotContains(t, body, "encrypted", path)
	}
	require.NoError(t, filepath.Walk(c.agent.config.DataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, _ := os.ReadFile(path)
			assert.NotContains(t, string(b), "p@ss", path)
		}
		return nil
	}))

	// An empty secret keeps the current one
	code, body = c.do(admin, "PUT", "/v1/credentials/db", `{"type":"username_password","username":"ann"}`)
	require.Equal(t, 200, code, body)
	c.runJob(admin, "use")
	assert.Equal(t, password, executor.config["token"])
	assert.Equal(t, "ann", executor.config["user"])

	code, body = c.do(admin, "DELETE", "/v1/credentials/db", "")
	assert.Equal(t, 409, code)
	assert.Contains(t, body, "env, use")

	// Without the key the job fails with the reason, also when it has retries
	c.agent.config.EncryptKey = base64.StdEncoding.EncodeToString([]byte("another key 0123"))
	execution = c.runJob(admin, "use")
	assert.False(t, execution.Success)
	assert.Contains(t, execution.Output, "shared key of the cluster was changed")
}

func TestCredentialsValidation(t *testing.T) {
	c, _ := setupCredentialsTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	for body, want := range map[string]string{
		`{"name":"My cred","type":"secret_text","secret":"12345678"}`:      "name must have",
		`{"name":"a","type":"other","secret":"12345678"}`:                  "type must be",
		`{"name":"a","type":"username_password","secret":"12345678"}`:      "username is required",
		`{"name":"a","type":"secret_text"}`:                                "secret is required",
		`{"name":"a","type":"secret_text","secret":"123"}`:                 "between 4 and",
		`{"name":"a","type":"secret_text","secret":"12345678","team":"x"}`: "team not found",
	} {
		code, res := c.do(admin, "POST", "/v1/credentials", body)
		assert.Equal(t, 400, code, body)
		assert.Contains(t, res, want)
	}
	code, body := c.do(admin, "POST", "/v1/credentials", `{"name":"text","type":"secret_text","secret":"12345678"}`)
	require.Equal(t, 201, code, body)

	for config, want := range map[string]string{
		`"executor":"leaky","executor_config":{"a":"{{credential:nope}}"}`:                        "doesn't exist",
		`"executor":"leaky","executor_config":{"a":"{{credential:text:username}}"}`:               "has no username",
		`"executor":"leaky","executor_config":{"a":"{{credential:text:pass}}"}`:                   "is not valid",
		`"executor":"shell","executor_config":{"shell":"true","command":"x {{credential:text}}"}`: "command can't have credentials",
		`"executor":"http","executor_config":{"url":"{{credential:text}}","debug":"true"}`:        "remove debug",
	} {
		code, res := c.do(admin, "POST", "/v1/jobs", `{"name":"j","schedule":"@manually",`+config+`}`)
		assert.Equal(t, 400, code, config)
		assert.Contains(t, res, want)
	}
	for _, config := range []string{
		`"executor":"http","executor_config":{"method":"GET","url":"https://u:{{credential:text}}@host/x","headers":"[\"A: {{credential:text}}\"]"}`,
		`"executor":"rabbitmq","executor_config":{"url":"{{credential:text}}","queue.name":"q"}`,
	} {
		code, res := c.do(admin, "POST", "/v1/jobs", `{"name":"j","schedule":"@manually",`+config+`}`)
		assert.Equal(t, 201, code, res)
	}

	c.agent.config.EncryptKey = ""
	code, body = c.do(admin, "POST", "/v1/credentials", `{"name":"b","type":"secret_text","secret":"12345678"}`)
	assert.Equal(t, 400, code)
	assert.Contains(t, body, "DKRON_ENCRYPT")
}

func TestCredentialsAccess(t *testing.T) {
	c, _ := setupCredentialsTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	for _, u := range []string{"boss", "runner"} {
		code, body := c.do(admin, "POST", "/v1/users", fmt.Sprintf(`{"username":%q,"password":"user-password","role":"user"}`, u))
		require.Equal(t, 201, code, body)
	}
	for _, body := range []string{
		`{"name":"finance","members":[{"username":"boss","level":"manage"},{"username":"runner","level":"run"}]}`,
		`{"name":"ops","members":[]}`,
	} {
		code, res := c.do(admin, "POST", "/v1/teams", body)
		require.Equal(t, 201, code, res)
	}
	boss, runner := c.mustLogin("boss", "user-password"), c.mustLogin("runner", "user-password")
	for name, team := range map[string]string{"global": "", "of-ops": "ops", "of-finance": "finance"} {
		code, res := c.do(admin, "POST", "/v1/credentials", fmt.Sprintf(`{"name":%q,"team":%q,"type":"secret_text","secret":"12345678"}`, name, team))
		require.Equal(t, 201, code, res)
	}

	_, body := c.do(boss, "GET", "/v1/credentials", "")
	assert.Contains(t, body, "of-finance")
	assert.NotContains(t, body, "of-ops")
	assert.NotContains(t, body, "global")
	_, body = c.do(runner, "GET", "/v1/credentials", "")
	assert.Equal(t, "[]", strings.TrimSpace(body))
	code, _ := c.do("", "GET", "/v1/credentials", "")
	assert.Equal(t, 401, code)

	for _, test := range []struct {
		token, method, name, body string
		code                      int
	}{
		{boss, "GET", "/of-ops", "", 404},
		{boss, "PUT", "/of-ops", `{"type":"secret_text","team":"finance"}`, 404},
		{boss, "DELETE", "/global", "", 404},
		{boss, "PUT", "/of-finance", `{"type":"secret_text","team":"ops"}`, 403},
		{boss, "PUT", "/of-finance", `{"type":"secret_text"}`, 403},
		{boss, "POST", "", `{"name":"mine","type":"secret_text","secret":"12345678"}`, 403},
		{runner, "POST", "", `{"name":"mine","type":"secret_text","secret":"12345678","team":"finance"}`, 403},
		{runner, "DELETE", "/of-finance", "", 404},
		{boss, "POST", "", `{"name":"mine","type":"secret_text","secret":"12345678","team":"finance"}`, 201},
		{boss, "PUT", "/mine", `{"type":"secret_text","team":"finance","description":"x"}`, 200},
		{boss, "DELETE", "/mine", "", 200},
	} {
		code, res := c.do(test.token, test.method, "/v1/credentials"+test.name, test.body)
		assert.Equal(t, test.code, code, "%s %s %s: %s", test.method, test.name, test.body, res)
	}

	job := func(credential string) string {
		return fmt.Sprintf(`{"name":"report","schedule":"@manually","executor":"leaky","team":"finance","executor_config":{"a":"{{credential:%s}}"}}`, credential)
	}
	code, res := c.do(boss, "POST", "/v1/jobs", job("of-finance"))
	assert.Equal(t, 201, code, res)
	for _, name := range []string{"of-ops", "global"} {
		code, res = c.do(boss, "POST", "/v1/jobs", job(name))
		assert.Equal(t, 400, code, res)
	}
	// Managing a job is not enough to send the credentials it has somewhere else
	code, res = c.do(admin, "PUT", "/v1/jobs/report", job("global"))
	require.Equal(t, 201, code, res)
	code, res = c.do(boss, "PUT", "/v1/jobs/report", strings.Replace(job("global"), `"a"`, `"url"`, 1))
	assert.Equal(t, 400, code, res)

	code, res = c.do(admin, "DELETE", "/v1/teams/ops", "")
	assert.Equal(t, 409, code, res)
	_, err := c.agent.Store.GetCredential(context.Background(), "of-ops")
	assert.NoError(t, err)
}
