package dkron

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/distribworks/dkron/v4/plugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// steppedExecutor writes each part it receives, until the channel is closed.
type steppedExecutor chan string

func (e steppedExecutor) Execute(args *typesv1.ExecuteRequest, cb plugin.StatusHelper) (*typesv1.ExecuteResponse, error) {
	all := ""
	for part := range e {
		part = strings.ReplaceAll(part, "TOKEN", args.Config["token"])
		all += part
		_, _ = cb.Update([]byte(part), false)
	}
	return &typesv1.ExecuteResponse{Output: []byte(all)}, nil
}

func TestLiveOutput(t *testing.T) {
	c, _ := setupCredentialsTest(t)
	parts := make(steppedExecutor)
	c.agent.ExecutorPlugins["stepped"] = parts
	var started atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { started.Add(1) }))
	defer hook.Close()
	c.agent.config.PreWebhookEndpoint, c.agent.config.PreWebhookPayload = hook.URL, "started"

	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	c.want(201, admin, "POST", "/v1/credentials", `{"name":"api","type":"secret_text","secret":"top-secret-token"}`)
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"live","schedule":"@manually","executor":"stepped","executor_config":{"token":"{{credential:api}}"}}`)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.do(admin, "POST", "/v1/jobs/live", "")
	}()

	var url string
	get := func() (e Execution) {
		require.NoError(t, json.Unmarshal([]byte(c.want(200, admin, "GET", url, "")), &e))
		return e
	}
	wantOutput := func(output string) {
		t.Helper()
		require.Eventually(t, func() bool { return get().Output == output }, 5*time.Second, 50*time.Millisecond, output)
	}
	parts <- "one\n"
	require.Eventually(t, func() bool {
		var executions []Execution
		_, body := c.do(admin, "GET", "/v1/jobs/live/executions", "")
		if json.Unmarshal([]byte(body), &executions) != nil || len(executions) != 1 {
			return false
		}
		url = "/v1/jobs/live/executions/" + executions[0].Id
		return true
	}, 5*time.Second, 50*time.Millisecond)
	wantOutput("one\n")
	parts <- "two TOKEN and top-sec"
	wantOutput("one\ntwo **** and ")
	parts <- "ret-token.\n"
	wantOutput("one\ntwo **** and ****.\n")

	// Only for the users who can see the job
	c.want(404, alice, "GET", url, "")
	// The list has the end of the output, or many jobs would not fit in a message
	parts <- strings.Repeat("x", 5000)
	wantOutput("one\ntwo **** and ****.\n" + strings.Repeat("x", 5000))
	var busy []Execution
	require.NoError(t, json.Unmarshal([]byte(c.want(200, admin, "GET", "/v1/busy", "")), &busy))
	require.Len(t, busy, 1)
	assert.Equal(t, strings.Repeat("x", maxActiveOutput), busy[0].Output)

	close(parts)
	<-done
	finished := get()
	assert.True(t, finished.Success)
	assert.False(t, finished.FinishedAt.IsZero())
	assert.Equal(t, "one\ntwo **** and ****.\n"+strings.Repeat("x", 5000), finished.Output)
	assert.EqualValues(t, 1, started.Load(), "the start is notified once")
}

// Masking the output in parts of any size must hide the same as masking all of it.
func TestLiveOutputMasksSplitSecrets(t *testing.T) {
	for _, test := range []struct {
		secrets []string
		output  string
	}{
		{[]string{"secret-1234"}, "a secret-1234 b secret-12 secret-secret-1234"},
		{[]string{"xab", "abcd"}, "xab xabc xabcd abcab abcd xxab"},
		{[]string{"abc", "abcdef"}, "abc abcd abcdef abcde"},
		{[]string{"line one\nline two!"}, "line one\nline two! line one\nother"},
	} {
		values := secretValues(test.secrets)
		for size := 1; size <= len(test.output); size++ {
			l := newLiveOutput(&typesv1.Execution{}, test.secrets, nil)
			for i := 0; i < len(test.output); i += size {
				l.pending = append(l.pending, test.output[i:min(i+size, len(test.output))]...)
				l.collect()
			}
			got := l.output.String() + string(maskValues(l.pending, values))
			assert.Equal(t, string(maskValues([]byte(test.output), values)), got, "parts of %d", size)
		}
	}
}
