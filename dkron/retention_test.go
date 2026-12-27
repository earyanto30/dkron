package dkron

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetentionSettings(t *testing.T) {
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	ctx := context.Background()
	// Each run is of a different day, the first is from yesterday
	addRuns := func(job string, days int) {
		for day := days; day > 0; day-- {
			start := time.Now().AddDate(0, 0, -day).Add(time.Minute)
			_, err := c.agent.Store.SetExecution(ctx, &Execution{JobName: job, Group: start.UnixNano(), StartedAt: start, FinishedAt: start, NodeName: "test", Success: true})
			require.NoError(t, err)
		}
	}
	runs := func(job string) int {
		var executions []any
		require.NoError(t, json.Unmarshal([]byte(c.want(200, admin, "GET", "/v1/jobs/"+job+"/executions", "")), &executions))
		return len(executions)
	}
	job := func(code int, name, limits string) string {
		return c.want(code, admin, "POST", "/v1/jobs", fmt.Sprintf(`{"name":%q,"schedule":"@manually","executor":"http"%s}`, name, limits))
	}

	assert.JSONEq(t, `{"max_executions":100,"max_days":0}`, c.want(200, admin, "GET", "/v1/retention", ""))
	for _, body := range []string{`{`, `{}`, `{"max_executions":0}`, `{"max_executions":1001}`, `{"max_executions":-1}`, `{"max_executions":10,"max_days":3651}`} {
		c.want(400, admin, "PUT", "/v1/retention", body)
	}
	assert.Contains(t, job(400, "a", `,"keep_executions":1001`), "keep_executions")
	assert.Contains(t, job(400, "a", `,"keep_days":3651`), "keep_days")

	job(201, "a", "")
	job(201, "a-few", `,"keep_executions":3`)
	job(201, "a-long", `,"keep_executions":200,"keep_days":60`)
	job(201, "a-rare", "")
	addRuns("a", 105)
	addRuns("a-few", 5)
	addRuns("a-long", 105)
	assert.Equal(t, 100, runs("a"), "default")
	assert.Equal(t, 3, runs("a-few"))
	assert.Equal(t, 105, runs("a-long"), "days are only checked by the leader")
	require.NoError(t, c.agent.pruneExpiredExecutions(ctx))
	assert.Equal(t, 60, runs("a-long"))
	assert.Equal(t, 100, runs("a"))

	start := time.Now().AddDate(-1, 0, 0)
	for _, node := range []string{"n1", "n2"} {
		_, err := c.agent.Store.SetExecution(ctx, &Execution{JobName: "a-rare", Group: start.UnixNano(), StartedAt: start, FinishedAt: start, NodeName: node})
		require.NoError(t, err)
	}
	c.want(200, admin, "PUT", "/v1/retention", `{"max_executions":50,"max_days":7}`)
	assert.JSONEq(t, `{"max_executions":50,"max_days":7}`, c.want(200, admin, "GET", "/v1/retention", ""))
	assert.Equal(t, 7, runs("a"), "applied when saving")
	assert.Equal(t, 3, runs("a-few"))
	assert.Equal(t, 60, runs("a-long"), "its own limits win")
	assert.Equal(t, 2, runs("a-rare"), "the last run is kept in all its nodes")
	assert.Contains(t, c.want(200, admin, "GET", "/v1/audit", ""), `"retention.update"`)

	// Other jobs whose name starts the same keep their history
	c.want(200, admin, "DELETE", "/v1/jobs/a/executions", "")
	assert.Equal(t, 0, runs("a"))
	assert.Equal(t, 3, runs("a-few"))
	_, err := c.agent.Store.DeleteJob(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, 60, runs("a-long"))
}

func TestRetentionLimits(t *testing.T) {
	executions, days := retention(nil, nil)
	assert.Equal(t, []int{100, 0}, []int{executions, days})
	executions, days = retention(&typesv1.RetentionSettings{MaxExecutions: 10, MaxDays: 5}, &typesv1.Job{KeepDays: 30})
	assert.Equal(t, []int{10, 30}, []int{executions, days})
}
