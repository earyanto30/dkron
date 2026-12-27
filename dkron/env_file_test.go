package dkron

import (
	"encoding/json"
	"testing"

	"github.com/distribworks/dkron/v4/plugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCredentialsParseEnvFile(t *testing.T) {
	vars, err := parseEnvFile("\ufeff# comment\r\nA=1\r\n\r\nexport B = x=y # note\nEMPTY=\nONLY_COMMENT= # note\n" +
		`HASH=pa#ss$HOME` + "\n" + `D="a \"b\" \\n\n#c" # note` + "\n" + `S='a\n "b"'` + "\nKEY=\"-----BEGIN\n  abc\n-----END\"\nA=2")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"A": "2", "B": "x=y", "EMPTY": "", "ONLY_COMMENT": "", "HASH": "pa#ss$HOME",
		"D": "a \"b\" \\n\n#c", "S": `a\n "b"`, "KEY": "-----BEGIN\n  abc\n-----END",
	}, vars)

	for content, want := range map[string]string{
		"A=1\nhunter2":         "line 2 of the .env file must be like NAME=value",
		"1A=hunter2":           "line 1 of the .env file must be like NAME=value",
		"\nA=\"hunter2\nB=1":   "line 2 of the .env file has a quote that isn't closed",
		`A='hunter2' hunter2`:  "line 1 of the .env file has text after the closing quote",
		"# only comments\n\n ": "the .env file has no variables",
	} {
		_, err := parseEnvFile(content)
		assert.EqualError(t, err, want)
	}
}

func TestCredentialsEnvFileInJobs(t *testing.T) {
	c, executor := setupCredentialsTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	do := func(want int, method, path string, body any) string {
		t.Helper()
		b, _ := json.Marshal(body)
		code, res := c.do(admin, method, path, string(b))
		require.Equal(t, want, code, res)
		return res
	}
	type m = map[string]any
	job := func(executor string, config m) m {
		return m{"name": "j", "schedule": "@manually", "executor": executor, "executor_config": config}
	}

	assert.Contains(t, do(400, "POST", "/v1/credentials", m{"name": "app", "type": "env_file", "secret": "no variables"}), "line 1")
	res := do(201, "POST", "/v1/credentials", m{"name": "app", "type": "env_file", "secret": "DB_PASSWORD='p@ss, word'\nPORT=5432\nMODE=from-file\n"})
	assert.NotContains(t, res, "5432")
	do(201, "POST", "/v1/credentials", m{"name": "text", "type": "secret_text", "secret": "A=12345678"})
	assert.Contains(t, do(400, "PUT", "/v1/credentials/text", m{"type": "env_file"}), "enter it again")
	do(200, "PUT", "/v1/credentials/app", m{"type": "env_file", "description": "same file"})

	assert.Contains(t, do(400, "POST", "/v1/jobs", job("shell", m{"command": "true", "env_file": "/etc/app.env"})), "env_file must be")
	assert.Contains(t, do(400, "POST", "/v1/jobs", job("shell", m{"command": "true", "env_file": "{{credential:text}}"})), "isn't a .env file")
	assert.Contains(t, do(400, "POST", "/v1/jobs", job("shell", m{"command": "true", "env": "A={{credential:app}}"})), "only be used in env_file")
	assert.Contains(t, do(400, "POST", "/v1/jobs", job("http", m{"env_file": "{{credential:app}}"})), "only be used in env_file")

	do(201, "POST", "/v1/jobs", job("shell", m{"command": "true", "env_file": "{{credential:app}}", "env": "MODE=from-job,B={{credential:text}}"}))
	execution := c.runJob(admin, "j")
	assert.True(t, execution.Success, execution.Output)
	assert.ElementsMatch(t, []string{"DB_PASSWORD=p@ss, word", "PORT=5432", "MODE=from-job", "B=A=12345678"}, plugin.SplitList(executor.config["env"]))
	assert.NotContains(t, executor.config, "env_file")
	assert.NotContains(t, execution.Output, "12345678")
	assert.Contains(t, execution.Output, "PORT=5432")
	assert.Contains(t, do(409, "DELETE", "/v1/credentials/app", nil), "j")
}
