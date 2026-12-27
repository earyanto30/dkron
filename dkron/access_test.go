package dkron

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testUserPassword = "user-password"

func (c *authClient) want(status int, token, method, path, body string) string {
	c.t.Helper()
	code, res := c.do(token, method, path, body)
	require.Equal(c.t, status, code, "%s %s %s: %s", method, path, body, res)
	return res
}

func (c *authClient) createUser(admin, username string) string {
	c.t.Helper()
	c.want(201, admin, "POST", "/v1/users", fmt.Sprintf(`{"username":%q,"password":%q,"role":"user"}`, username, testUserPassword))
	return c.mustLogin(username, testUserPassword)
}

func jobNames(t *testing.T, body string) (names []string) {
	var jobs []struct{ Name string }
	require.NoError(t, json.Unmarshal([]byte(body), &jobs))
	for _, j := range jobs {
		names = append(names, j.Name)
	}
	return names
}

func TestAccessLevels(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	tokens := map[string]string{"admin": admin}
	for _, u := range []string{"viewer", "runner", "manager", "outsider", "guest", "limited"} {
		tokens[u] = c.createUser(admin, u)
	}
	c.want(201, admin, "POST", "/v1/teams", `{"name":"finance","members":[
		{"username":"viewer","level":"view"},{"username":"runner","level":"run"},{"username":"manager","level":"manage"}]}`)
	c.want(201, admin, "POST", "/v1/teams", `{"name":"ops","members":[{"username":"limited","level":"view"}]}`)

	// guest and the ops team get access from the job, a team member never gets more than its level in the team
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"payroll","schedule":"@manually","executor":"http","team":"finance",
		"access":[{"type":"user","name":"guest","level":"run"},{"type":"team","name":"ops","level":"manage"}]}`)
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"private","schedule":"@manually","executor":"http"}`)
	c.want(200, admin, "POST", "/v1/jobs/payroll/run", "")
	c.want(200, admin, "POST", "/v1/jobs/private/run", "")
	require.Eventually(t, func() bool {
		return strings.Contains(c.want(200, admin, "GET", "/v1/jobs/private/executions", ""), `"finished_at":"2`)
	}, 10*time.Second, 100*time.Millisecond)

	level := map[string]int{"outsider": 0, "viewer": 1, "limited": 1, "runner": 2, "guest": 2, "manager": 3, "admin": 3}
	actions := []string{`[]`, `["view"]`, `["view","run"]`, `["view","run","manage","edit"]`}
	for user, token := range tokens {
		for _, r := range []struct {
			method, path string
			level        int
		}{
			{"GET", "/v1/jobs/payroll", 1},
			{"GET", "/v1/jobs/payroll/executions", 1},
			{"POST", "/v1/jobs/payroll", 2},
			{"POST", "/v1/jobs/payroll/run", 2},
			{"POST", "/v1/jobs/payroll/toggle", 3},
			{"DELETE", "/v1/jobs/payroll/executions", 3},
		} {
			want := 200
			if level[user] == 0 {
				want = 404
			} else if level[user] < r.level {
				want = 403
			}
			code, body := c.do(token, r.method, r.path, "")
			assert.Equal(t, want, code, "%s %s as %s: %s", r.method, r.path, user, body)
			if strings.HasSuffix(r.path, "toggle") && code == 200 {
				c.want(200, token, r.method, r.path, "") // disabled jobs can't run
			}
		}
		if level[user] > 0 {
			assert.Contains(t, c.want(200, token, "GET", "/v1/jobs/payroll", ""), `"allowed_actions":`+actions[level[user]], user)
		}
		if level[user] < 3 {
			code, _ := c.do(token, "DELETE", "/v1/jobs/payroll", "")
			assert.Contains(t, []int{403, 404}, code)
			code, _ = c.do(token, "PUT", "/v1/jobs/payroll", `{"name":"payroll","schedule":"@manually","executor":"http","team":"finance"}`)
			assert.Contains(t, []int{403, 404}, code)
		}

		// Nobody else sees the job without team
		wantJobs := []string{"payroll"}
		if user == "admin" {
			wantJobs = []string{"payroll", "private"}
		} else if level[user] == 0 {
			wantJobs = nil
		}
		assert.Equal(t, wantJobs, jobNames(t, c.want(200, token, "GET", "/v1/jobs", "")), user)
		if user != "admin" {
			for _, path := range []string{"/v1/jobs/private", "/v1/jobs/private/executions", "/v1/jobs/private/executions/1"} {
				c.want(404, token, "GET", path, "")
			}
			c.want(404, token, "POST", "/v1/jobs/private/run", "")
		}
	}

	// Statistics only include visible jobs
	assert.NotContains(t, c.want(200, tokens["outsider"], "GET", "/v1/stats", ""), `"failed_count":1`)
	assert.Regexp(t, `"failed_count":[1-9]`, c.want(200, admin, "GET", "/v1/stats", ""))
}

func TestAccessChangingJobs(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	bob := c.createUser(admin, "bob")
	c.want(201, admin, "POST", "/v1/teams", `{"name":"finance","members":[{"username":"alice","level":"manage"}]}`)
	c.want(201, admin, "POST", "/v1/teams", `{"name":"ops","members":[{"username":"alice","level":"run"},{"username":"bob","level":"manage"}]}`)
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"secret","schedule":"@manually","executor":"shell"}`)

	job := func(name, extra string) string {
		return fmt.Sprintf(`{"name":%q,"schedule":"@manually","executor":"http"%s}`, name, extra)
	}
	// New jobs need a team the user manages
	c.want(403, alice, "POST", "/v1/jobs", job("a", ``))
	c.want(403, alice, "POST", "/v1/jobs", job("a", `,"team":"ops"`))
	c.want(403, alice, "POST", "/v1/jobs", job("a", `,"team":"nope"`))
	c.want(201, alice, "POST", "/v1/jobs", job("a", `,"team":"finance"`))
	// and can't leave the teams the user manages
	c.want(403, alice, "PUT", "/v1/jobs/a", job("a", ``))
	c.want(403, alice, "PUT", "/v1/jobs/a", job("a", `,"team":"ops"`))
	c.want(409, alice, "POST", "/v1/jobs", job("secret", `,"team":"finance"`))
	c.want(404, alice, "PUT", "/v1/jobs/secret", job("secret", `,"team":"finance"`))

	// Sharing
	for _, access := range []string{
		`{"type":"user","name":"nobody","level":"view"}`, `{"type":"team","name":"nope","level":"view"}`,
		`{"type":"user","name":"bob","level":"root"}`, `{"type":"group","name":"bob","level":"view"}`,
		`{"type":"user","name":"bob","level":"view"},{"type":"user","name":"bob","level":"run"}`,
	} {
		c.want(400, alice, "PUT", "/v1/jobs/a", job("a", `,"team":"finance","access":[`+access+`]`))
	}
	c.want(404, bob, "GET", "/v1/jobs/a", "")
	c.want(201, alice, "PUT", "/v1/jobs/a", job("a", `,"team":"finance","access":[{"type":"user","name":"bob","level":"manage"}]`))
	// bob can change the job but not move it to a team it does not manage, keeping the team is fine
	c.want(201, bob, "PUT", "/v1/jobs/a", job("a", `,"team":"finance","retries":1,"access":[{"type":"user","name":"bob","level":"manage"}]`))

	// Other jobs can't be reached through dependencies
	c.want(404, alice, "POST", "/v1/jobs", `{"name":"child","parent_job":"secret","executor":"http","team":"finance"}`)
	body := c.want(201, alice, "POST", "/v1/jobs", job("trigger", `,"team":"finance","dependent_jobs":["secret"]`))
	assert.NotContains(t, body, "secret")
	assert.NotContains(t, c.want(200, admin, "GET", "/v1/jobs/trigger", ""), "secret")
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"hidden-child","parent_job":"a","executor":"shell"}`)
	assert.Contains(t, c.want(200, admin, "GET", "/v1/jobs/a", ""), "hidden-child")
	assert.NotContains(t, c.want(200, alice, "GET", "/v1/jobs/a", ""), "hidden-child")
	c.want(201, alice, "PUT", "/v1/jobs/a", job("a", `,"team":"finance"`))
	assert.Contains(t, c.want(200, admin, "GET", "/v1/jobs/a", ""), "hidden-child", "saving keeps the hidden dependency")

	// Only admins write jobs that can take control of the nodes
	for _, extra := range []string{
		`{"name":"x","schedule":"@manually","team":"finance","executor":"shell"}`,
		`{"name":"x","schedule":"@manually","team":"finance","executor":"docker"}`,
		`{"name":"x","schedule":"@manually","team":"finance","executor":"http","processors":{"files":{"log_dir":"/etc"}}}`,
		`{"name":"a","schedule":"@manually","team":"finance","executor":"shell"}`,
	} {
		c.want(403, alice, "POST", "/v1/jobs", extra)
	}
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"backup","schedule":"@manually","executor":"shell","team":"finance"}`)
	c.want(403, alice, "PUT", "/v1/jobs/backup", job("backup", `,"team":"finance"`))
	assert.Contains(t, c.want(200, alice, "GET", "/v1/jobs/backup", ""), `"allowed_actions":["view","run","manage"]`)
	c.want(200, alice, "POST", "/v1/jobs/backup/run", "")

	// Deleting users and teams never leaves access behind
	c.want(409, admin, "DELETE", "/v1/teams/finance", "")
	c.want(201, admin, "PUT", "/v1/jobs/a", job("a", `,"access":[{"type":"user","name":"bob","level":"view"}]`))
	c.want(200, admin, "DELETE", "/v1/users/bob", "")
	assert.NotContains(t, c.want(200, admin, "GET", "/v1/teams/ops", ""), "bob")
	bob = c.createUser(admin, "bob")
	c.want(404, bob, "GET", "/v1/jobs/a", "")
	c.want(200, admin, "DELETE", "/v1/teams/ops", "")
	c.want(404, admin, "GET", "/v1/teams/ops", "")
}

func TestAccessTeams(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	for _, body := range []string{
		`{"name":""}`, `{"name":"../x"}`, `{"name":"x","members":[{"username":"nobody","level":"view"}]}`,
		`{"name":"x","members":[{"username":"alice","level":"root"}]}`,
		`{"name":"x","members":[{"username":"alice","level":"view"},{"username":"alice","level":"run"}]}`, `{`,
	} {
		c.want(400, admin, "POST", "/v1/teams", body)
	}
	c.want(201, admin, "POST", "/v1/teams", `{"name":"x"}`)
	c.want(409, admin, "POST", "/v1/teams", `{"name":"x"}`)
	c.want(404, admin, "PUT", "/v1/teams/y", `{}`)
	assert.JSONEq(t, `{"username":"alice","role":"user","teams":{}}`, c.want(200, alice, "GET", "/v1/me", ""))
	assert.JSONEq(t, `{"id":"x","name":"x","members":[{"username":"alice","level":"run"}]}`,
		c.want(200, admin, "PUT", "/v1/teams/x", `{"members":[{"username":"alice","level":"run"}]}`))
	assert.JSONEq(t, `{"username":"alice","role":"user","teams":{"x":"run"}}`, c.want(200, alice, "GET", "/v1/me", ""))
	assert.JSONEq(t, `{"users":["admin","alice"],"teams":["x"],"admin_executors":["shell","docker","kubernetes","python"],"min_password_length":8}`, c.want(200, alice, "GET", "/v1/access-options", ""))
}

func TestAccessOwnAccount(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	other := c.mustLogin("alice", testUserPassword)

	c.want(403, alice, "POST", "/v1/me/password", `{"current_password":"wrong","new_password":"new-password"}`)
	c.want(400, alice, "POST", "/v1/me/password", `{"current_password":"user-password","new_password":"short"}`)
	var res struct{ Token string }
	require.NoError(t, json.Unmarshal([]byte(c.want(200, alice, "POST", "/v1/me/password", `{"current_password":"user-password","new_password":"new-password"}`)), &res))
	c.want(401, other, "GET", "/v1/me", "")
	c.want(200, res.Token, "GET", "/v1/me", "")
	assert.Contains(t, c.want(200, admin, "GET", "/v1/users/alice", ""), `"role":"user"`)

	other = c.mustLogin("alice", "new-password")
	c.want(200, other, "POST", "/v1/me/logout-all", "")
	c.want(401, other, "GET", "/v1/me", "")
	c.want(401, res.Token, "GET", "/v1/me", "")
	c.mustLogin("alice", "new-password")
}

func TestAccessLoginLimit(t *testing.T) {
	c := setupAuthTest(t)
	for i := 0; i < 10; i++ {
		code, _ := c.login("admin", "wrong-password")
		require.Equal(t, http.StatusUnauthorized, code)
	}
	req, _ := http.NewRequest("POST", c.base+"/v1/login", strings.NewReader(`{"username":"admin","password":"`+testAdminPassword+`"}`))
	req.Header.Set("X-Forwarded-For", "10.9.9.9") // must not avoid the limit
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("Retry-After"))
	code, _ := c.login("other", "wrong-password")
	assert.Equal(t, http.StatusUnauthorized, code, "other users are not affected")
}

func TestAccessAudit(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	c.want(201, admin, "POST", "/v1/teams", `{"name":"x","members":[{"username":"alice","level":"manage"}]}`)
	body := `{"name":"a","schedule":"@manually","executor":"http","team":"x"}`
	c.want(201, alice, "POST", "/v1/jobs", body)
	c.want(201, alice, "PUT", "/v1/jobs/a", body)
	c.want(200, alice, "POST", "/v1/jobs/a/run", "")
	c.want(403, alice, "POST", "/v1/pause", "")
	c.want(200, alice, "DELETE", "/v1/jobs/a", "")

	var events []struct{ ID, Username, Client, Action, Target, Time string }
	require.NoError(t, json.Unmarshal([]byte(c.want(200, admin, "GET", "/v1/audit", "")), &events))
	var got []string
	for _, e := range events {
		got = append(got, e.Username+" "+e.Action+" "+e.Target)
		assert.NotEmpty(t, e.ID)
		assert.Equal(t, "127.0.0.1", e.Client)
	}
	assert.Equal(t, []string{
		"alice job.delete a", "alice job.run a", "alice job.update a", "alice job.create a",
		"admin team.create x", "alice login ", "admin user.create alice", "admin login ",
	}, got)
	assert.Equal(t, 2, strings.Count(c.want(200, admin, "GET", "/v1/audit?_start=1&_end=3", ""), `"action"`))
}

func TestAccessFolders(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	c.want(201, admin, "POST", "/v1/teams", `{"name":"x","members":[{"username":"alice","level":"manage"}]}`)
	create := func(status int, token, name, folder, team string) string {
		return c.want(status, token, "POST", "/v1/jobs",
			fmt.Sprintf(`{"name":%q,"schedule":"@manually","executor":"http","folder":%q,"team":%q}`, name, folder, team))
	}
	create(201, admin, "a", "", "x")
	assert.Contains(t, create(201, admin, "b", "/finance/", "x"), `"folder":"finance"`)
	create(201, admin, "c", "finance/Monthly reports", "x")
	create(201, admin, "d", "finance-old", "")
	for _, folder := range []string{"a//b", "a/ b", "a /b", "<b>", "a\nb", strings.Repeat("a", 201)} {
		create(400, admin, "e", folder, "x")
	}

	list := func(token, folder string) []string {
		return jobNames(t, c.want(200, token, "GET", "/v1/jobs?folder="+url.QueryEscape(folder), ""))
	}
	assert.Equal(t, []string{"a", "b", "c", "d"}, list(admin, ""))
	assert.Equal(t, []string{"a"}, list(admin, "/"))
	assert.Equal(t, []string{"b", "c"}, list(admin, "finance"), "includes subfolders")
	assert.Equal(t, []string{"c"}, list(admin, "finance/Monthly reports"))

	assert.JSONEq(t, `[{"path":"","jobs":1},{"path":"finance","jobs":1},{"path":"finance-old","jobs":1},{"path":"finance/Monthly reports","jobs":1}]`,
		c.want(200, admin, "GET", "/v1/folders", ""))
	// Folders with only hidden jobs are hidden too
	assert.NotContains(t, c.want(200, alice, "GET", "/v1/folders", ""), "finance-old")
	assert.Empty(t, list(alice, "finance-old"))

	c.want(201, alice, "PUT", "/v1/jobs/a", `{"name":"a","schedule":"@manually","executor":"http","folder":"finance","team":"x"}`)
	assert.Equal(t, []string{"a", "b", "c"}, list(alice, "finance"))
}

func TestAccessCreateFolders(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	bob := c.createUser(admin, "bob")
	c.want(201, admin, "POST", "/v1/teams", `{"name":"x","members":[{"username":"alice","level":"manage"},{"username":"bob","level":"run"}]}`)

	assert.JSONEq(t, `{"path":"finance/Monthly reports","jobs":0}`, c.want(201, alice, "POST", "/v1/folders", `{"path":" /finance/Monthly reports/ "}`))
	c.want(201, alice, "POST", "/v1/folders", `{"path":"finance"}`)
	c.want(409, admin, "POST", "/v1/folders", `{"path":"finance"}`)
	c.want(403, bob, "POST", "/v1/folders", `{"path":"other"}`)
	for _, body := range []string{`{`, `{}`, `{"path":"/"}`, `{"path":"a//b"}`} {
		c.want(400, admin, "POST", "/v1/folders", body)
	}
	// Everyone sees the created folders
	assert.JSONEq(t, `[{"path":"finance","jobs":0},{"path":"finance/Monthly reports","jobs":0}]`, c.want(200, bob, "GET", "/v1/folders", ""))

	// Only empty folders can be deleted, even if the user can't see what they have
	c.want(201, admin, "POST", "/v1/jobs", `{"name":"hidden","schedule":"@manually","executor":"http","folder":"finance/Monthly reports"}`)
	c.want(403, bob, "DELETE", "/v1/folders/finance", "")
	c.want(409, alice, "DELETE", "/v1/folders/finance", "")
	c.want(409, alice, "DELETE", "/v1/folders/finance/Monthly%20reports", "")
	c.want(200, admin, "DELETE", "/v1/jobs/hidden", "")
	c.want(409, alice, "DELETE", "/v1/folders/finance", "")
	c.want(200, alice, "DELETE", "/v1/folders/finance%2FMonthly%20reports", "")
	c.want(200, alice, "DELETE", "/v1/folders/finance", "")
	c.want(404, alice, "DELETE", "/v1/folders/finance", "")
	assert.JSONEq(t, `[]`, c.want(200, admin, "GET", "/v1/folders", ""))
	audit := c.want(200, admin, "GET", "/v1/audit", "")
	assert.Contains(t, audit, `"folder.create"`)
	assert.Contains(t, audit, `"finance/Monthly reports"`)
}

// The UI shows the message, and each error next to its field.
func TestAccessJobErrors(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	_, res := c.do(admin, "POST", "/v1/jobs", `{`)
	assert.Contains(t, res, `"message":"Unable to parse payload`)

	for _, test := range []struct{ change, field, want string }{
		{`"name":"My job"`, "name", `"My job" contains illegal character "M"`},
		{`"folder":"a//b"`, "folder", `"a//b"`},
		{`"schedule":""`, "schedule", "it's empty"},
		{`"schedule":"0 2 * *"`, "schedule", `"0 2 * *" has 4 fields. Use 5`},
		{`"schedule":"0 25 * * *"`, "schedule", `"25" in "0 25 * * *" is not valid for hours`},
		{`"schedule":"0 0 2 * FOO *"`, "schedule", `not valid for month`},
		{`"schedule":"TZ=UTC 0 2 32 * *"`, "schedule", `not valid for day of month`},
		{`"schedule":"@dayly"`, "schedule", "@daily"},
		{`"timezone":"Jakarta"`, "timezone", `unknown timezone "Jakarta"`},
		{`"concurrency":"maybe"`, "concurrency", "invalid concurrency"},
		{`"parent_job":"nope"`, "parent_job", `not found: "nope"`},
		{`"executor_config":{"timeout":"30"}`, "executor_config", `timeout is "30"`},
		{`"executor_config":{"mem_limit":"lots"}`, "executor_config", `mem_limit is "lots"`},
		{`"executor":"http","executor_config":{"timeout":"30s"}`, "executor_config", `timeout is "30s"`},
		{`"name":"A","executor_config":{"timeout":"30","shell":"si"}`, "executor_config", `shell is "si", use true or false; timeout is "30"`},
		{`"name":"A","executor_config":{"timeout":"30"}`, "name", "illegal"},
		{`"processors":{"log":{"forward":"si"}}`, "processors", `log: forward is "si"`},
	} {
		job := map[string]any{"name": "a", "schedule": "@manually", "executor": "shell"}
		require.NoError(t, json.Unmarshal([]byte("{"+test.change+"}"), &job))
		body, _ := json.Marshal(job)
		_, res := c.do(admin, "POST", "/v1/jobs", string(body))
		var got struct {
			Message string
			Errors  map[string]string
		}
		require.NoError(t, json.Unmarshal([]byte(res), &got), res)
		assert.Contains(t, got.Errors[test.field], test.want, res)
		assert.Contains(t, got.Message, got.Errors[test.field])
	}
}

// Every failed request explains the reason.
func TestAccessErrorsHaveMessage(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	c.do(admin, "POST", "/v1/jobs", `{"name":"lost","schedule":"@manually","executor":"http","tags":{"gpu":"true:1"}}`)
	for route, want := range map[string]string{
		"GET /v1/jobs/nope":              "not found",
		"DELETE /v1/jobs/nope":           "not found",
		"POST /v1/jobs/nope":             "not found",
		"POST /v1/jobs/nope/toggle":      "not found",
		"GET /v1/jobs/nope/executions":   "not found",
		"GET /v1/jobs/lost/executions/x": "not found",
		"POST /v1/restore":               "",
		"POST /v1/jobs/lost":             "matches its target tags [gpu=true:1]",
	} {
		method, path, _ := strings.Cut(route, " ")
		code, res := c.do(admin, method, path, "")
		var got struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(res), &got), "%s: %s", route, res)
		assert.GreaterOrEqual(t, code, 400, route)
		assert.NotEmpty(t, got.Message, route)
		assert.Contains(t, got.Message, want, route)
	}
}
