package dkron

import (
	"context"
	"io"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
)

// Storage is the interface that should be used by any
// storage engine implemented for dkron. It contains the
// minimum set of operations that are needed to have a working
// dkron store.
type Storage interface {
	SetJob(ctx context.Context, job *Job, copyDependentJobs bool) error
	DeleteJob(ctx context.Context, name string) (*Job, error)
	DeleteExecutions(ctx context.Context, jobName string) error
	SetExecution(ctx context.Context, execution *Execution) (string, error)
	SetExecutionDone(ctx context.Context, execution *Execution) (bool, error)
	GetJobs(ctx context.Context, options *JobOptions) ([]*Job, error)
	GetJob(ctx context.Context, name string, options *JobOptions) (*Job, error)
	GetExecution(ctx context.Context, jobName string, executionName string) (*Execution, error)
	GetExecutions(ctx context.Context, jobName string, opts *ExecutionOptions) ([]*Execution, error)
	GetRunningExecutions(ctx context.Context, jobName string) ([]*Execution, error)
	GetExecutionGroup(ctx context.Context, execution *Execution, opts *ExecutionOptions) ([]*Execution, error)
	GetGroupedExecutions(ctx context.Context, jobName string, opts *ExecutionOptions) (map[int64][]*Execution, []int64, error)
	Shutdown() error
	Snapshot(w io.WriteCloser) error
	Restore(r io.ReadCloser) error
	// GetExecutionStats retrieves execution statistics for the specified number of days
	GetExecutionStats(ctx context.Context, days int) (*ExecutionStats, error)
	// IncrementExecutionStat increments the execution statistics for a given date
	IncrementExecutionStat(ctx context.Context, date time.Time, success bool) error
	// SetUser creates or updates a user. When updating, an empty password hash or role keeps the stored one.
	SetUser(ctx context.Context, req *typesv1.SetUserRequest) error
	// DeleteUser also removes the user from the teams and jobs that gave access to it.
	DeleteUser(ctx context.Context, username string) error
	GetUser(ctx context.Context, username string) (*typesv1.User, error)
	GetUsers(ctx context.Context) ([]*typesv1.User, error)
	SetTeam(ctx context.Context, team *typesv1.Team, create bool) error
	// DeleteTeam fails if there are jobs or credentials that refer to the team.
	DeleteTeam(ctx context.Context, name string) error
	GetTeam(ctx context.Context, name string) (*typesv1.Team, error)
	GetTeams(ctx context.Context) ([]*typesv1.Team, error)
	SetCredential(ctx context.Context, cred *typesv1.Credential, create bool) error
	DeleteCredential(ctx context.Context, name string) error
	GetCredential(ctx context.Context, name string) (*typesv1.Credential, error)
	GetCredentials(ctx context.Context) ([]*typesv1.Credential, error)
	CreateFolder(ctx context.Context, path string) error
	// DeleteFolder fails if the folder has jobs or subfolders.
	DeleteFolder(ctx context.Context, path string) error
	// GetFolders returns the created folders. Jobs can also be in others.
	GetFolders(ctx context.Context) ([]string, error)
	// AddAuditEvent stores an event, dropping the oldest ones. The id must grow.
	AddAuditEvent(ctx context.Context, id uint64, event *typesv1.AuditEvent) error
	// GetAuditEvents returns the events, newest first.
	GetAuditEvents(ctx context.Context) ([]StoredAuditEvent, error)
	SetNotificationSettings(ctx context.Context, settings *typesv1.NotificationSettings) error
	// GetNotificationSettings returns nil if they were never saved.
	GetNotificationSettings(ctx context.Context) (*typesv1.NotificationSettings, error)
	SetRetentionSettings(ctx context.Context, settings *typesv1.RetentionSettings) error
	// GetRetentionSettings returns nil if they were never saved.
	GetRetentionSettings(ctx context.Context) (*typesv1.RetentionSettings, error)
	// PruneExecutions deletes the executions over the limits of their jobs at that time.
	PruneExecutions(ctx context.Context, now time.Time) error
	SetSecuritySettings(ctx context.Context, settings *typesv1.SecuritySettings) error
	// GetSecuritySettings returns nil if they were never saved.
	GetSecuritySettings(ctx context.Context) (*typesv1.SecuritySettings, error)
}
