package dkron

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAdminPassword = "admin-password"

// authClient calls the API of a server that has authentication enabled.
type authClient struct {
	t     *testing.T
	base  string
	agent *Agent
}

func setupAuthTest(t *testing.T) *authClient {
	port := getFreePort(t)
	dir, a := setupAPITest(t, port, func(c *Config) {
		c.Auth = true
		c.AuthAdminPassword = testAdminPassword
	})
	t.Cleanup(func() {
		_ = a.Stop()
		os.RemoveAll(dir)
	})
	return &authClient{t: t, base: fmt.Sprintf("http://localhost:%s", port), agent: a}
}

func (c *authClient) do(token, method, path, body string) (int, string) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, strings.NewReader(body))
	require.NoError(c.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(c.t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(c.t, err)
	return resp.StatusCode, string(b)
}

func (c *authClient) login(username, password string) (int, string) {
	c.t.Helper()
	code, body := c.do("", "POST", "/v1/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, password))
	var res struct{ Token string }
	_ = json.Unmarshal([]byte(body), &res)
	return code, res.Token
}

func (c *authClient) mustLogin(username, password string) string {
	c.t.Helper()
	code, token := c.login(username, password)
	require.Equal(c.t, http.StatusOK, code)
	require.NotEmpty(c.t, token)
	return token
}

func TestAuthLogin(t *testing.T) {
	c := setupAuthTest(t)

	for _, path := range []string{"/v1", "/v1/", "/v1/jobs", "/v1/members", "/debug/vars"} {
		code, _ := c.do("", "GET", path, "")
		assert.Equal(t, http.StatusUnauthorized, code, path)
	}
	code, _ := c.do("", "GET", "/health", "")
	assert.Equal(t, http.StatusOK, code, "health checks need no login")

	code, _ = c.login("admin", "wrong-password")
	assert.Equal(t, http.StatusUnauthorized, code)
	code, _ = c.login("nobody", testAdminPassword)
	assert.Equal(t, http.StatusUnauthorized, code)

	token := c.mustLogin("admin", testAdminPassword)
	code, _ = c.do(token, "GET", "/v1/jobs", "")
	assert.Equal(t, http.StatusOK, code)

	code, body := c.do(token, "POST", "/v1/jobs", `{"name":"owned","schedule":"@manually","executor":"shell","executor_config":{"command":"true"}}`)
	assert.Equal(t, http.StatusCreated, code)
	assert.Contains(t, body, `"owner":"admin"`)

	code, _ = c.do(token[:len(token)-4]+"AAAA", "GET", "/v1/jobs", "")
	assert.Equal(t, http.StatusUnauthorized, code, "tampered signature")
}

func TestAuthUIDoesNotLeakClusterState(t *testing.T) {
	c := setupAuthTest(t)

	code, body := c.do("", "GET", "/ui/", "")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "DKRON_ACL_ENABLED =  true")
	assert.Contains(t, body, `DKRON_LEADER = ""`)
	assert.Contains(t, body, `DKRON_TOTAL_JOBS = ""`)
}

func TestAuthManageUsers(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)

	for _, body := range []string{
		`{"username":"bob","password":"short","role":"viewer"}`,
		`{"username":"bob","role":"viewer"}`,
		`{"username":"bob","password":"bob-password","role":"root"}`,
		`{"username":"../bob","password":"bob-password","role":"viewer"}`,
		`{"username":"","password":"bob-password","role":"viewer"}`,
		`{`,
	} {
		code, _ := c.do(admin, "POST", "/v1/users", body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}

	newBob := `{"username":"bob","password":"bob-password","role":"viewer"}`
	code, body := c.do(admin, "POST", "/v1/users", newBob)
	require.Equal(t, http.StatusCreated, code)
	assert.JSONEq(t, `{"id":"bob","username":"bob","role":"viewer"}`, body)
	code, _ = c.do(admin, "POST", "/v1/users", newBob)
	assert.Equal(t, http.StatusConflict, code)

	code, body = c.do(admin, "GET", "/v1/users", "")
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `[{"id":"admin","username":"admin","role":"admin"},{"id":"bob","username":"bob","role":"viewer"}]`, body)

	// A role change keeps the password and applies to open sessions
	bob := c.mustLogin("bob", "bob-password")
	code, _ = c.do(bob, "POST", "/v1/jobs/missing/toggle", "")
	assert.Equal(t, http.StatusForbidden, code)
	code, _ = c.do(admin, "PUT", "/v1/users/bob", `{"role":"operator"}`)
	require.Equal(t, http.StatusOK, code)
	code, _ = c.do(bob, "POST", "/v1/jobs/missing/toggle", "")
	assert.Equal(t, http.StatusNotFound, code)
	c.mustLogin("bob", "bob-password")

	// A password change closes open sessions
	code, _ = c.do(admin, "PUT", "/v1/users/bob", `{"role":"operator","password":"new-password"}`)
	require.Equal(t, http.StatusOK, code)
	code, _ = c.do(bob, "GET", "/v1/jobs", "")
	assert.Equal(t, http.StatusUnauthorized, code)
	code, _ = c.login("bob", "bob-password")
	assert.Equal(t, http.StatusUnauthorized, code)

	// So does deleting the user
	bob = c.mustLogin("bob", "new-password")
	code, _ = c.do(admin, "DELETE", "/v1/users/bob", "")
	assert.Equal(t, http.StatusOK, code)
	code, _ = c.do(bob, "GET", "/v1/jobs", "")
	assert.Equal(t, http.StatusUnauthorized, code)

	for _, req := range [][2]string{{"GET", ""}, {"PUT", `{"role":"viewer"}`}, {"DELETE", ""}} {
		code, _ = c.do(admin, req[0], "/v1/users/bob", req[1])
		assert.Equal(t, http.StatusNotFound, code, req[0])
	}

	// The cluster always keeps an admin
	code, _ = c.do(admin, "DELETE", "/v1/users/admin", "")
	assert.Equal(t, http.StatusConflict, code)
	code, _ = c.do(admin, "PUT", "/v1/users/admin", `{"role":"viewer"}`)
	assert.Equal(t, http.StatusConflict, code)
	code, _ = c.do(admin, "GET", "/v1/users/admin", "")
	assert.Equal(t, http.StatusOK, code)
}

// Every route is listed here, so adding one requires deciding who can use it.
func TestAuthRoles(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)

	tokens := map[string]string{"": "", "admin": admin}
	for _, role := range []string{"viewer", "operator"} {
		code, _ := c.do(admin, "POST", "/v1/users", fmt.Sprintf(`{"username":%q,"password":"some-password","role":%q}`, role, role))
		require.Equal(t, http.StatusCreated, code)
		tokens[role] = c.mustLogin(role, "some-password")
	}

	minRole := map[string]string{
		"GET /":             "",
		"GET /health":       "",
		"GET /ui/*filepath": "",
		"POST /v1/login":    "",

		"GET /v1":                      "viewer",
		"GET /v1/":                     "viewer",
		"GET /v1/members":              "viewer",
		"GET /v1/leader":               "viewer",
		"GET /v1/isleader":             "viewer",
		"GET /v1/busy":                 "viewer",
		"GET /v1/pause":                "viewer",
		"GET /v1/stats":                "viewer",
		"GET /v1/jobs":                 "viewer",
		"GET /v1/jobs/:job":            "viewer",
		"GET /v1/jobs/:job/executions": "viewer",
		"GET /v1/jobs/:job/executions/:execution": "viewer",

		"POST /v1/jobs":                   "operator",
		"PATCH /v1/jobs":                  "operator",
		"PUT /v1/jobs/:job":               "operator",
		"POST /v1/jobs/:job":              "operator",
		"POST /v1/jobs/:job/run":          "operator",
		"POST /v1/jobs/:job/toggle":       "operator",
		"DELETE /v1/jobs/:job":            "operator",
		"DELETE /v1/jobs/:job/executions": "operator",

		"GET /debug/vars":                   "admin",
		"POST /v1/leave":                    "admin",
		"POST /v1/restore":                  "admin",
		"POST /v1/pause":                    "admin",
		"POST /v1/unpause":                  "admin",
		"GET /v1/users":                     "admin",
		"POST /v1/users":                    "admin",
		"GET /v1/users/:username":           "admin",
		"GET /v1/notifications":             "admin",
		"PUT /v1/notifications":             "admin",
		"POST /v1/notifications/:type/test": "admin",
		"PUT /v1/users/:username":           "admin",
		"DELETE /v1/users/:username":        "admin",
	}

	rank := map[string]int{"": 0, "viewer": 1, "operator": 2, "admin": 3}
	for _, route := range c.agent.HTTPTransport.(*HTTPTransport).Engine.Routes() {
		name := route.Method + " " + route.Path
		want, ok := minRole[name]
		if !assert.True(t, ok, "%s has no expected role", name) || want == "" {
			continue
		}
		path := strings.NewReplacer(":job", "missing", ":execution", "missing", ":username", "missing").Replace(route.Path)
		for role, token := range tokens {
			if name == "POST /v1/leave" && role == "admin" {
				continue // it would stop the agent
			}
			code, _ := c.do(token, route.Method, path, "")
			switch {
			case role == "":
				assert.Equal(t, http.StatusUnauthorized, code, name)
			case rank[role] < rank[want]:
				assert.Equal(t, http.StatusForbidden, code, "%s as %s", name, role)
			default:
				assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, code, "%s as %s", name, role)
			}
		}
	}
}

func TestAuthRejectsWeakInitialPassword(t *testing.T) {
	c := DefaultConfig()
	c.Auth = true
	c.AuthAdminPassword = "short"
	assert.ErrorContains(t, NewAgent(c).Start(), "auth-admin-password")
}
