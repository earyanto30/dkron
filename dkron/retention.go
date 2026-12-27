package dkron

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/buntdb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// maxKeepExecutions limits the memory used, as the history is loaded in memory.
	maxKeepExecutions = 1000
	maxKeepDays       = 3650
	// pruneInterval is how often the leader deletes the executions that are too old.
	pruneInterval = time.Hour
)

// retention returns the limits of the history of a job, which can be nil. No days means that
// executions don't expire.
func retention(settings *typesv1.RetentionSettings, job *typesv1.Job) (executions, days int) {
	executions = MaxExecutions
	if settings != nil {
		executions, days = int(settings.MaxExecutions), int(settings.MaxDays)
	}
	if job.GetKeepExecutions() > 0 {
		executions = int(job.KeepExecutions)
	}
	if job.GetKeepDays() > 0 {
		days = int(job.KeepDays)
	}
	return executions, days
}

// pruneJobExecutions deletes the oldest executions over the limits of the job. The ones of its
// last run are always kept. Without now, it only looks at how many there are: this runs in all
// the servers, so the time must come from the leader for all to delete the same.
func (s *Store) pruneJobExecutions(ctx context.Context, jobName string, now time.Time) error {
	settings, err := s.GetRetentionSettings(ctx)
	if err != nil {
		return err
	}
	job := &typesv1.Job{}
	if err := s.db.View(s.getJobTxFunc(jobName, job)); err != nil && err != buntdb.ErrNotFound {
		return err
	}
	execs, err := s.GetExecutions(ctx, jobName, &ExecutionOptions{})
	if err != nil {
		if err == buntdb.ErrNotFound {
			return nil
		}
		return err
	}
	sort.Slice(execs, func(i, j int) bool {
		return execs[i].StartedAt.Before(execs[j].StartedAt)
	})

	keep, days := retention(settings, job)
	var last int64
	for _, e := range execs {
		last = max(last, e.Group)
	}
	return s.db.Update(func(tx *buntdb.Tx) error {
		for i, e := range execs {
			expired := days > 0 && !now.IsZero() && e.StartedAt.Before(now.AddDate(0, 0, -days))
			if e.Group == last || i >= len(execs)-keep && !expired {
				continue
			}
			if _, err := tx.Delete(fmt.Sprintf("%s:%s:%s", executionsPrefix, jobName, e.Key())); err != nil && err != buntdb.ErrNotFound {
				return err
			}
		}
		return nil
	})
}

// PruneExecutions deletes the executions of all the jobs that are over their limits.
func (s *Store) PruneExecutions(ctx context.Context, now time.Time) error {
	jobs, err := s.GetJobs(ctx, nil)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if err := s.pruneJobExecutions(ctx, job.Name, now); err != nil {
			return err
		}
	}
	return nil
}

// SetRetentionSettings stores the limits of the history of jobs.
func (s *Store) SetRetentionSettings(ctx context.Context, settings *typesv1.RetentionSettings) error {
	return s.setSettings(ctx, retentionSettingsKey, settings)
}

// GetRetentionSettings returns the limits of the history, or nil if they were never saved.
func (s *Store) GetRetentionSettings(ctx context.Context) (*typesv1.RetentionSettings, error) {
	settings := &typesv1.RetentionSettings{}
	if found, err := s.getSettings(ctx, retentionSettingsKey, settings); !found || err != nil {
		return nil, err
	}
	return settings, nil
}

func (a *Agent) pruneExecutions() error {
	return a.applyCommand(PruneExecutionsType, &typesv1.PruneExecutionsRequest{Now: timestamppb.Now()})
}

// pruneExpiredExecutions runs in the leader. The limits by number don't need it, because they
// are applied each time a job runs.
func (a *Agent) pruneExpiredExecutions(ctx context.Context) error {
	settings, err := a.Store.GetRetentionSettings(ctx)
	if err != nil {
		return err
	}
	expire := settings.GetMaxDays() > 0
	if !expire {
		jobs, err := a.Store.GetJobs(ctx, nil)
		if err != nil {
			return err
		}
		for _, job := range jobs {
			expire = expire || job.KeepDays > 0
		}
	}
	if !expire {
		return nil
	}
	return a.pruneExecutions()
}

type apiRetentionSettings struct {
	MaxExecutions uint32 `json:"max_executions"`
	// MaxDays is 0 when executions don't expire.
	MaxDays uint32 `json:"max_days"`
}

func (h *HTTPTransport) retentionGetHandler(c *gin.Context) {
	settings, err := h.agent.Store.GetRetentionSettings(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	executions, days := retention(settings, nil)
	renderJSON(c, http.StatusOK, apiRetentionSettings{MaxExecutions: uint32(executions), MaxDays: uint32(days)})
}

func (h *HTTPTransport) retentionSetHandler(c *gin.Context) {
	var req apiRetentionSettings
	message := ""
	if err := c.ShouldBindJSON(&req); err != nil {
		message = "unable to parse payload, max_executions and max_days must be whole numbers"
	} else if req.MaxExecutions < 1 || req.MaxExecutions > maxKeepExecutions {
		message = fmt.Sprintf("max_executions must be between 1 and %d", maxKeepExecutions)
	} else if req.MaxDays > maxKeepDays {
		message = fmt.Sprintf("max_days must be between 0 and %d, 0 keeps them without a time limit", maxKeepDays)
	}
	if message != "" {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": message})
		return
	}
	settings := &typesv1.RetentionSettings{MaxExecutions: req.MaxExecutions, MaxDays: req.MaxDays}
	if err := h.agent.GRPCClient.SetRetentionSettings(settings); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusOK, req)
}
