package dkron

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecuritySettings(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	c.want(201, admin, "POST", "/v1/teams", `{"name":"x","members":[{"username":"alice","level":"manage"}]}`)

	assert.JSONEq(t, `{"session_hours":24,"max_login_failures":10,"login_block_minutes":15,"min_password_length":8,
		"admin_executors":["shell","docker","kubernetes","python"],"node":{"name":"test","encrypt":false,"tls":false,"trusted_proxies":[]}}`,
		c.want(200, admin, "GET", "/v1/security", ""))

	for _, body := range []string{
		`{`, `{}`,
		`{"session_hours":0,"max_login_failures":10,"login_block_minutes":15,"min_password_length":8}`,
		`{"session_hours":24,"max_login_failures":1,"login_block_minutes":15,"min_password_length":8}`,
		`{"session_hours":24,"max_login_failures":10,"login_block_minutes":0,"min_password_length":8}`,
		`{"session_hours":24,"max_login_failures":10,"login_block_minutes":15,"min_password_length":7}`,
		`{"session_hours":24,"max_login_failures":10,"login_block_minutes":15,"min_password_length":73}`,
		`{"session_hours":24,"max_login_failures":10,"login_block_minutes":15,"min_password_length":8,"admin_executors":["a b"]}`,
	} {
		c.want(400, admin, "PUT", "/v1/security", body)
	}
	c.want(200, admin, "PUT", "/v1/security",
		`{"session_hours":1,"max_login_failures":3,"login_block_minutes":5,"min_password_length":12,"admin_executors":["http"]}`)
	assert.Contains(t, c.want(200, admin, "GET", "/v1/audit", ""), `"security.update"`)
	assert.JSONEq(t, `{"users":["admin","alice"],"teams":["x"],"admin_executors":["http"],"min_password_length":12}`,
		c.want(200, alice, "GET", "/v1/access-options", ""))

	// Executors
	c.want(403, alice, "POST", "/v1/jobs", `{"name":"a","schedule":"@manually","executor":"http","team":"x"}`)
	assert.Contains(t, c.want(201, alice, "POST", "/v1/jobs", `{"name":"a","schedule":"@manually","executor":"shell","team":"x"}`), `"edit"`)
	c.want(403, alice, "POST", "/v1/jobs", `{"name":"b","schedule":"@manually","executor":"shell","team":"x","processors":{"files":{"log_dir":"/etc"}}}`)

	// Passwords, the current ones keep working
	c.want(400, admin, "POST", "/v1/users", `{"username":"bob","password":"eleven-char","role":"user"}`)
	c.want(400, alice, "POST", "/v1/me/password", `{"current_password":"user-password","new_password":"eleven-char"}`)
	c.want(201, admin, "POST", "/v1/users", `{"username":"bob","password":"twelve-chars","role":"user"}`)
	c.mustLogin("alice", testUserPassword)

	// Failed logins
	for i := 0; i < 3; i++ {
		code, _ := c.login("bob", "wrong-password")
		assert.Equal(t, http.StatusUnauthorized, code)
	}
	code, _ := c.login("bob", "twelve-chars")
	assert.Equal(t, http.StatusTooManyRequests, code)

	// An empty list allows all the executors, instead of going back to the default
	c.want(200, admin, "PUT", "/v1/security",
		`{"session_hours":1,"max_login_failures":3,"login_block_minutes":5,"min_password_length":12,"admin_executors":[]}`)
	c.want(201, alice, "POST", "/v1/jobs", `{"name":"c","schedule":"@manually","executor":"docker","team":"x"}`)
	assert.Contains(t, c.want(200, admin, "GET", "/v1/security", ""), `"admin_executors":[]`)
}

func TestSecuritySessionHours(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	c.want(200, admin, "PUT", "/v1/security",
		`{"session_hours":2,"max_login_failures":10,"login_block_minutes":15,"min_password_length":8,"admin_executors":[]}`)
	assert.InDelta(t, 2*3600, sessionSeconds(t, c.mustLogin("admin", testAdminPassword)), 60)
	c.want(200, admin, "GET", "/v1/me", "") // open sessions are kept
}

// sessionSeconds returns how long a session token lasts.
func sessionSeconds(t *testing.T, token string) float64 {
	encoded, _, _ := strings.Cut(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	require.NoError(t, err)
	expires, _, _ := strings.Cut(string(payload), ":")
	unix, err := strconv.ParseInt(expires, 10, 64)
	require.NoError(t, err)
	return time.Until(time.Unix(unix, 0)).Seconds()
}
