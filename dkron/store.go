package dkron

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	dkronpb "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/sirupsen/logrus"
	"github.com/tidwall/buntdb"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"
)

const (
	// MaxExecutions to maintain in the storage
	MaxExecutions = 100

	jobsPrefix        = "jobs"
	executionsPrefix  = "executions"
	statsPrefix       = "stats"
	usersPrefix       = "users"
	teamsPrefix       = "teams"
	auditPrefix       = "audit"
	foldersPrefix     = "folders"
	credentialsPrefix = "credentials"

	notificationSettingsKey = "settings:notifications"
	securitySettingsKey     = "settings:security"
)

var (
	// ErrDependentJobs is returned when deleting a job that has dependent jobs
	ErrDependentJobs = errors.New("store: could not delete job with dependent jobs, delete children first")
)

// Store is the local implementation of the Storage interface.
// It gives dkron the ability to manipulate its embedded storage
// BuntDB.
type Store struct {
	db   *buntdb.DB
	lock *sync.Mutex

	tracer trace.Tracer
	logger *logrus.Entry
}

// JobOptions additional options to apply when loading a Job.
type JobOptions struct {
	Metadata map[string]string `json:"tags"`
	Sort     string
	Order    string
	Query    string
	Status   string
	Disabled string
	// Folder also returns the jobs in its subfolders. Use "/" for the jobs without a folder.
	Folder string
}

// ExecutionOptions additional options like "Sort" will be ready for JSON marshall
type ExecutionOptions struct {
	Sort     string
	Order    string
	Timezone *time.Location
}

type kv struct {
	Key   string
	Value []byte
}

// NewStore creates a new Storage instance.
func NewStore(logger *logrus.Entry, tracer trace.Tracer) (*Store, error) {
	db, err := buntdb.Open(":memory:")
	if err != nil {
		return nil, err
	}
	_ = db.CreateIndex("name", jobsPrefix+":*", buntdb.IndexJSON("name"))
	_ = db.CreateIndex("started_at", executionsPrefix+":*", buntdb.IndexJSON("started_at"))
	_ = db.CreateIndex("finished_at", executionsPrefix+":*", buntdb.IndexJSON("finished_at"))
	_ = db.CreateIndex("attempt", executionsPrefix+":*", buntdb.IndexJSON("attempt"))
	_ = db.CreateIndex("displayname", jobsPrefix+":*", buntdb.IndexJSON("displayname"))
	_ = db.CreateIndex("schedule", jobsPrefix+":*", buntdb.IndexJSON("schedule"))
	_ = db.CreateIndex("success_count", jobsPrefix+":*", buntdb.IndexJSON("success_count"))
	_ = db.CreateIndex("error_count", jobsPrefix+":*", buntdb.IndexJSON("error_count"))
	_ = db.CreateIndex("last_success", jobsPrefix+":*", buntdb.IndexJSON("last_success"))
	_ = db.CreateIndex("last_error", jobsPrefix+":*", buntdb.IndexJSON("last_error"))
	_ = db.CreateIndex("next", jobsPrefix+":*", buntdb.IndexJSON("next"))

	store := &Store{
		db:     db,
		lock:   &sync.Mutex{},
		logger: logger,
		tracer: tracer,
	}

	return store, nil
}

func (s *Store) setJobTxFunc(pbj *dkronpb.Job) func(tx *buntdb.Tx) error {
	return func(tx *buntdb.Tx) error {
		jobKey := fmt.Sprintf("%s:%s", jobsPrefix, pbj.Name)

		jb, err := json.Marshal(pbj)
		if err != nil {
			return err
		}
		s.logger.WithField("job", pbj.Name).Debug("store: Setting job")

		if _, _, err := tx.Set(jobKey, string(jb), nil); err != nil {
			return err
		}

		return nil
	}
}

// DB is the getter for the BuntDB instance
func (s *Store) DB() *buntdb.DB {
	return s.db
}

// SetJob stores a job in the storage
func (s *Store) SetJob(ctx context.Context, job *Job, copyDependentJobs bool) error {
	ctx, span := s.tracer.Start(ctx, "buntdb.set.job")
	defer span.End()

	var pbej dkronpb.Job
	var ej *Job

	if err := job.Validate(); err != nil {
		return err
	}

	// Abort if parent not found before committing job to the store
	if job.ParentJob != "" {
		if j, _ := s.GetJob(ctx, job.ParentJob, nil); j == nil {
			return ErrParentJobNotFound
		}
	}

	err := s.db.Update(func(tx *buntdb.Tx) error {
		// Get if the requested job already exist
		err := s.getJobTxFunc(job.Name, &pbej)(tx)
		if err != nil && err != buntdb.ErrNotFound {
			return err
		}

		ej = NewJobFromProto(&pbej, s.logger)

		if ej.Name != "" {
			// When the job runs, these status vars are updated
			// otherwise use the ones that are stored
			if ej.LastError.After(job.LastError) {
				job.LastError = ej.LastError
			}
			if ej.LastSuccess.After(job.LastSuccess) {
				job.LastSuccess = ej.LastSuccess
			}
			if ej.SuccessCount > job.SuccessCount {
				job.SuccessCount = ej.SuccessCount
			}
			if ej.ErrorCount > job.ErrorCount {
				job.ErrorCount = ej.ErrorCount
			}
			if len(ej.DependentJobs) != 0 && copyDependentJobs {
				job.DependentJobs = ej.DependentJobs
			}
			if ej.Status != "" {
				job.Status = ej.Status
			}
		}

		if job.Schedule != ej.Schedule {
			job.Next, err = job.GetNext()
			if err != nil {
				return err
			}
		} else {
			// If coming from a backup us the previous value, don't allow overwriting this
			if job.Next.Before(ej.Next) {
				job.Next = ej.Next
			}
		}

		pbj := job.ToProto()
		if err := s.setJobTxFunc(pbj)(tx); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}

	// If the parent job changed update the parents of the old (if any) and new jobs
	if job.ParentJob != ej.ParentJob {
		if err := s.removeFromParent(ctx, ej); err != nil {
			return err
		}
		if err := s.addToParent(ctx, job); err != nil {
			return err
		}
	}

	return nil
}

// Removes the given job from its parent.
// Does nothing if nil is passed as child.
func (s *Store) removeFromParent(ctx context.Context, child *Job) error {
	ctx, span := s.tracer.Start(ctx, "buntdb.remove_from_parent")
	defer span.End()

	// Do nothing if no job was given or job has no parent
	if child == nil || child.ParentJob == "" {
		return nil
	}

	parent, err := child.GetParent(ctx, s)
	if err != nil {
		return err
	}

	// Remove all occurrences from the parent, not just one.
	// Due to an old bug (in v1), a parent can have the same child more than once.
	djs := []string{}
	for _, djn := range parent.DependentJobs {
		if djn != child.Name {
			djs = append(djs, djn)
		}
	}
	parent.DependentJobs = djs
	if err := s.SetJob(ctx, parent, false); err != nil {
		return err
	}

	return nil
}

// Adds the given job to its parent.
func (s *Store) addToParent(ctx context.Context, child *Job) error {
	ctx, span := s.tracer.Start(ctx, "buntdb.add_to_parent")
	defer span.End()

	// Do nothing if job has no parent
	if child.ParentJob == "" {
		return nil
	}

	parent, err := child.GetParent(ctx, s)
	if err != nil {
		return err
	}

	parent.DependentJobs = append(parent.DependentJobs, child.Name)
	if err := s.SetJob(ctx, parent, false); err != nil {
		return err
	}

	return nil
}

// SetExecutionDone saves the execution and updates the job with the corresponding
// results
func (s *Store) SetExecutionDone(ctx context.Context, execution *Execution) (bool, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.set.execution_done")
	defer span.End()

	var success bool
	var counted bool
	err := s.db.Update(func(tx *buntdb.Tx) error {
		// Load the job from the store
		var pbj dkronpb.Job
		if err := s.getJobTxFunc(execution.JobName, &pbj)(tx); err != nil {
			if err == buntdb.ErrNotFound {
				s.logger.Warn(ErrExecutionDoneForDeletedJob)
				return ErrExecutionDoneForDeletedJob
			}
			s.logger.WithError(err).Fatal(err)
			return err
		}

		key := fmt.Sprintf("%s:%s:%s", executionsPrefix, execution.JobName, execution.Key())

		// Save the execution to store
		pbe := execution.ToProto()
		shouldCount := true
		if existing, err := tx.Get(key); err != nil && err != buntdb.ErrNotFound {
			return err
		} else if existing != "" {
			var previous dkronpb.Execution
			if err := proto.Unmarshal([]byte(existing), &previous); err != nil {
				if err := json.Unmarshal([]byte(existing), &previous); err != nil {
					return err
				}
			}

			previousFinishedAt := previous.GetFinishedAt().AsTime()
			finishedAt := pbe.GetFinishedAt().AsTime()
			if previousFinishedAt.After(finishedAt) {
				return nil
			}
			if previousFinishedAt.Equal(finishedAt) && previous.GetSuccess() == pbe.GetSuccess() {
				if pbe.GetSuccess() {
					shouldCount = !pbj.LastSuccess.HasValue || !pbj.LastSuccess.Time.AsTime().Equal(finishedAt)
				} else {
					shouldCount = !pbj.LastError.HasValue || !pbj.LastError.Time.AsTime().Equal(finishedAt)
				}
			}
		}

		var err error
		_, err = s.setExecutionTx(tx, key, pbe)
		if err != nil {
			return err
		}
		if !shouldCount {
			return nil
		}
		counted = true

		success = pbe.Success
		if pbe.Success {
			pbj.LastSuccess.HasValue = true
			pbj.LastSuccess.Time = pbe.FinishedAt
			pbj.SuccessCount++
			JobExecutionsSucceededTotal.WithLabelValues(execution.JobName).Inc()
		} else {
			pbj.LastError.HasValue = true
			pbj.LastError.Time = pbe.FinishedAt
			pbj.ErrorCount++
			JobExecutionsFailedTotal.WithLabelValues(execution.JobName).Inc()
		}

		status, err := s.computeStatus(pbj.Name, pbe.Group, tx)
		if err != nil {
			return err
		}
		pbj.Status = status

		if err := s.setJobTxFunc(&pbj)(tx); err != nil {
			return err
		}

		// Update execution statistics for the day
		if err := s.incrementStatTxFunc(execution.FinishedAt, success)(tx); err != nil {
			s.logger.WithError(err).Warn("store: Failed to update execution stats")
			// Don't fail the whole operation if stats update fails
		}

		return nil
	})
	if err != nil {
		s.logger.WithError(err).Error("store: Error in SetExecutionDone")
		return false, err
	}

	return counted, nil
}

func (s *Store) jobHasMetadata(job *Job, metadata map[string]string) bool {
	if job == nil || job.Metadata == nil || len(job.Metadata) == 0 {
		return false
	}

	for k, v := range metadata {
		if val, ok := job.Metadata[k]; !ok || v != val {
			return false
		}
	}

	return true
}

func inFolder(folder, filter string) bool {
	if filter == "/" {
		return folder == ""
	}
	return filter == "" || folder == filter || strings.HasPrefix(folder, filter+"/")
}

// GetJobs returns all jobs
func (s *Store) GetJobs(ctx context.Context, options *JobOptions) ([]*Job, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.jobs")
	defer span.End()

	if options == nil {
		options = &JobOptions{
			Sort: "name",
		}
	}

	jobs := make([]*Job, 0)
	jobsFn := func(key, item string) bool {
		var pbj dkronpb.Job
		// [TODO] This condition is temporary while we migrate to JSON marshalling for jobs
		// so we can use BuntDb indexes. To be removed in future versions.
		if err := proto.Unmarshal([]byte(item), &pbj); err != nil {
			if err := json.Unmarshal([]byte(item), &pbj); err != nil {
				return false
			}
		}
		job := NewJobFromProto(&pbj, s.logger)
		job.logger = s.logger

		if options == nil ||
			(options.Metadata == nil || len(options.Metadata) == 0 || s.jobHasMetadata(job, options.Metadata)) &&
				(options.Query == "" || strings.Contains(job.Name, options.Query) || strings.Contains(job.DisplayName, options.Query)) &&
				inFolder(job.Folder, options.Folder) &&
				(options.Disabled == "" || strconv.FormatBool(job.Disabled) == options.Disabled) &&
				((options.Status == "untriggered" && job.Status == "") || (options.Status == "" || job.Status == options.Status)) {

			jobs = append(jobs, job)
		}
		return true
	}

	err := s.db.View(func(tx *buntdb.Tx) error {
		var err error
		if options.Order == "DESC" {
			err = tx.Descend(options.Sort, jobsFn)
		} else {
			err = tx.Ascend(options.Sort, jobsFn)
		}
		return err
	})

	return jobs, err
}

// GetJob finds and return a Job from the store
func (s *Store) GetJob(ctx context.Context, name string, options *JobOptions) (*Job, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.job", trace.WithAttributes(attribute.String("job_name", name)))
	defer span.End()

	var pbj dkronpb.Job

	err := s.db.View(s.getJobTxFunc(name, &pbj))
	if err != nil {
		return nil, err
	}

	job := NewJobFromProto(&pbj, s.logger)
	job.logger = s.logger

	return job, nil
}

// This will allow reuse this code to avoid nesting transactions
func (s *Store) getJobTxFunc(name string, pbj *dkronpb.Job) func(tx *buntdb.Tx) error {
	return func(tx *buntdb.Tx) error {
		item, err := tx.Get(fmt.Sprintf("%s:%s", jobsPrefix, name))
		if err != nil {
			return err
		}

		// [TODO] This condition is temporary while we migrate to JSON marshalling for jobs
		// so we can use BuntDb indexes. To be removed in future versions.
		if err := proto.Unmarshal([]byte(item), pbj); err != nil {
			if err := json.Unmarshal([]byte(item), pbj); err != nil {
				return err
			}
		}

		s.logger.WithFields(logrus.Fields{
			"job": pbj.Name,
		}).Debug("store: Retrieved job from datastore")

		return nil
	}
}

// DeleteJob deletes the given job from the store, along with
// all its executions and references to it.
func (s *Store) DeleteJob(ctx context.Context, name string) (*Job, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.delete.job", trace.WithAttributes(attribute.String("job_name", name)))
	defer span.End()

	var job *Job
	err := s.db.Update(func(tx *buntdb.Tx) error {
		// Get the job
		var pbj dkronpb.Job
		if err := s.getJobTxFunc(name, &pbj)(tx); err != nil {
			return err
		}
		// Check if the job has dependent jobs
		// and return an error indicating to remove childs
		// first.
		if len(pbj.DependentJobs) > 0 {
			return ErrDependentJobs
		}
		job = NewJobFromProto(&pbj, s.logger)

		if err := s.deleteExecutionsTxFunc(name)(tx); err != nil {
			return err
		}

		_, err := tx.Delete(fmt.Sprintf("%s:%s", jobsPrefix, name))
		return err
	})
	if err != nil {
		return nil, err
	}

	// If the transaction succeeded, remove from parent
	if job.ParentJob != "" {
		if err := s.removeFromParent(ctx, job); err != nil {
			return nil, err
		}
	}

	return job, nil
}

// GetExecutions returns the executions given a Job name.
func (s *Store) GetExecutions(ctx context.Context, jobName string, opts *ExecutionOptions) ([]*Execution, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.executions", trace.WithAttributes(attribute.String("job_name", jobName)))
	defer span.End()

	prefix := fmt.Sprintf("%s:%s:", executionsPrefix, jobName)

	kvs, err := s.list(prefix, true, opts)
	if err != nil {
		return nil, err
	}

	return s.unmarshalExecutions(kvs, opts.Timezone)
}

// GetExecution returns a specific execution by job name and execution name.
func (s *Store) GetExecution(ctx context.Context, jobName string, executionName string) (*Execution, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.execution", trace.WithAttributes(
		attribute.String("job_name", jobName),
		attribute.String("execution_name", executionName)))
	defer span.End()

	key := fmt.Sprintf("%s:%s:%s", executionsPrefix, jobName, executionName)

	var pbe dkronpb.Execution
	err := s.db.View(func(tx *buntdb.Tx) error {
		item, err := tx.Get(key)
		if err != nil {
			return err
		}

		// [TODO] This condition is temporary while we migrate to JSON marshalling for executions
		// so we can use BuntDB indexes. To be removed in future versions.
		if err := proto.Unmarshal([]byte(item), &pbe); err != nil {
			if err := json.Unmarshal([]byte(item), &pbe); err != nil {
				return err
			}
		}

		s.logger.WithFields(logrus.Fields{
			"job":       jobName,
			"execution": executionName,
		}).Debug("store: Retrieved execution from datastore")

		return nil
	})
	if err != nil {
		return nil, err
	}

	execution := NewExecutionFromProto(&pbe)
	return execution, nil
}

func (s *Store) list(prefix string, checkRoot bool, opts *ExecutionOptions) ([]kv, error) {
	var found bool
	kvs := []kv{}

	err := s.db.View(s.listTxFunc(prefix, &kvs, &found, opts))
	if err == nil && !found && checkRoot {
		return nil, buntdb.ErrNotFound
	}

	return kvs, err
}

func (*Store) listTxFunc(prefix string, kvs *[]kv, found *bool, opts *ExecutionOptions) func(tx *buntdb.Tx) error {
	fnc := func(key, value string) bool {
		if strings.HasPrefix(key, prefix) {
			*found = true
			// ignore self in listing
			if !bytes.Equal(trimDirectoryKey([]byte(key)), []byte(prefix)) {
				kv := kv{Key: key, Value: []byte(value)}
				*kvs = append(*kvs, kv)
			}
		}
		return true
	}

	return func(tx *buntdb.Tx) (err error) {
		if opts.Order == "DESC" {
			err = tx.Descend(opts.Sort, fnc)
		} else {
			err = tx.Ascend(opts.Sort, fnc)
		}
		return err
	}
}

// GetExecutionGroup returns all executions in the same group of a given execution
func (s *Store) GetExecutionGroup(ctx context.Context, execution *Execution, opts *ExecutionOptions) ([]*Execution, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.executions_group")
	defer span.End()

	res, err := s.GetExecutions(ctx, execution.JobName, opts)
	if err != nil {
		return nil, err
	}

	var executions []*Execution
	for _, ex := range res {
		if ex.Group == execution.Group {
			executions = append(executions, ex)
		}
	}
	return executions, nil
}

// GetRunningExecutions returns all executions for a job that have started but not finished.
// An execution is considered running if it has a StartedAt time but FinishedAt is zero.
// Note: This method loads all executions and filters in memory. Since the store limits
// executions to MaxExecutions (100) per job and BuntDB is in-memory, this is acceptable.
// For jobs with concurrent executions forbidden, there should typically be 0-1 running executions.
func (s *Store) GetRunningExecutions(ctx context.Context, jobName string) ([]*Execution, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.running_executions", trace.WithAttributes(attribute.String("job_name", jobName)))
	defer span.End()

	allExecs, err := s.GetExecutions(ctx, jobName, &ExecutionOptions{})
	if err != nil {
		if err == buntdb.ErrNotFound {
			return []*Execution{}, nil
		}
		return nil, err
	}

	var runningExecs []*Execution
	for _, exec := range allExecs {
		// An execution is running if it has started but not finished
		if !exec.StartedAt.IsZero() && exec.FinishedAt.IsZero() {
			runningExecs = append(runningExecs, exec)
		}
	}

	return runningExecs, nil
}

// GetGroupedExecutions returns executions for a job grouped and with an ordered index
// to facilitate access.
func (s *Store) GetGroupedExecutions(ctx context.Context, jobName string, opts *ExecutionOptions) (map[int64][]*Execution, []int64, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.get.grouped_executions", trace.WithAttributes(attribute.String("job_name", jobName)))
	defer span.End()

	execs, err := s.GetExecutions(ctx, jobName, opts)
	if err != nil {
		return nil, nil, err
	}
	groups := make(map[int64][]*Execution)
	for _, exec := range execs {
		groups[exec.Group] = append(groups[exec.Group], exec)
	}

	// Build a separate data structure to show in order
	var byGroup int64arr
	for key := range groups {
		byGroup = append(byGroup, key)
	}
	sort.Sort(sort.Reverse(byGroup))

	return groups, byGroup, nil
}

func (s *Store) setExecutionTxFunc(key string, pbe *dkronpb.Execution) func(tx *buntdb.Tx) error {
	return func(tx *buntdb.Tx) error {
		_, err := s.setExecutionTx(tx, key, pbe)
		return err
	}
}

func (*Store) setExecutionTx(tx *buntdb.Tx, key string, pbe *dkronpb.Execution) (bool, error) {
	// Get previous execution
	i, err := tx.Get(key)
	if err != nil && err != buntdb.ErrNotFound {
		return false, err
	}
	// Do nothing if a previous execution exists and is
	// more recent, avoiding non ordered execution set
	if i != "" {
		var p dkronpb.Execution
		// [TODO] This condition is temporary while we migrate to JSON marshalling for executions
		// so we can use BuntDb indexes. To be removed in future versions.
		if err := proto.Unmarshal([]byte(i), &p); err != nil {
			if err := json.Unmarshal([]byte(i), &p); err != nil {
				return false, err
			}
		}
		// Compare existing execution
		if p.GetFinishedAt().AsTime().After(pbe.GetFinishedAt().AsTime()) {
			return false, nil
		}
	}

	eb, err := json.Marshal(pbe)
	if err != nil {
		return false, err
	}

	_, _, err = tx.Set(key, string(eb), nil)
	return err == nil, err
}

// SetExecution Save a new execution and returns the key of the new saved item or an error.
func (s *Store) SetExecution(ctx context.Context, execution *Execution) (string, error) {
	ctx, span := s.tracer.Start(ctx, "buntdb.set.executions")
	defer span.End()

	pbe := execution.ToProto()
	key := fmt.Sprintf("%s:%s:%s", executionsPrefix, execution.JobName, execution.Key())

	s.logger.WithFields(logrus.Fields{
		"job":       execution.JobName,
		"execution": key,
		"finished":  execution.FinishedAt.String(),
	}).Debug("store: Setting key")

	err := s.db.Update(s.setExecutionTxFunc(key, pbe))

	if err != nil {
		s.logger.WithError(err).WithFields(logrus.Fields{
			"job":       execution.JobName,
			"execution": key,
		}).Debug("store: Failed to set key")
		return "", err
	}

	execs, err := s.GetExecutions(ctx, execution.JobName, &ExecutionOptions{})
	if err != nil && err != buntdb.ErrNotFound {
		s.logger.WithError(err).
			WithField("job", execution.JobName).
			Error("store: Error getting executions for job")
	}

	// Delete all execution results over the limit, starting from olders
	if len(execs) > MaxExecutions {
		//sort the array of all execution groups by StartedAt time
		sort.Slice(execs, func(i, j int) bool {
			return execs[i].StartedAt.Before(execs[j].StartedAt)
		})

		for i := 0; i < len(execs)-MaxExecutions; i++ {
			s.logger.WithFields(logrus.Fields{
				"job":       execs[i].JobName,
				"execution": execs[i].Key(),
			}).Debug("store: to delete key")
			err = s.db.Update(func(tx *buntdb.Tx) error {
				k := fmt.Sprintf("%s:%s:%s", executionsPrefix, execs[i].JobName, execs[i].Key())
				_, err := tx.Delete(k)
				return err
			})
			if err != nil {
				s.logger.WithError(err).
					WithField("execution", execs[i].Key()).
					Error("store: Error trying to delete overflowed execution")
			}
		}
	}

	return key, nil
}

// DeleteExecutions removes all executions of a job and resets counters.
// This operation is atomic to ensure consistency - if execution deletion succeeds,
// the counters must be reset, and vice versa. This prevents inconsistent state
// where executions are deleted but counters still show non-zero values.
func (s *Store) DeleteExecutions(ctx context.Context, jobName string) error {
	ctx, span := s.tracer.Start(ctx, "buntdb.delete.executions", trace.WithAttributes(attribute.String("job_name", jobName)))
	defer span.End()

	err := s.db.Update(func(tx *buntdb.Tx) error {
		// Delete all executions for the job
		if err := s.deleteExecutionsTxFunc(jobName)(tx); err != nil {
			return err
		}

		// Load the job to reset counters
		var pbj dkronpb.Job
		if err := s.getJobTxFunc(jobName, &pbj)(tx); err != nil {
			return err
		}

		// Reset counters and timestamps
		pbj.SuccessCount = 0
		pbj.ErrorCount = 0
		pbj.LastSuccess = &dkronpb.Job_NullableTime{HasValue: false}
		pbj.LastError = &dkronpb.Job_NullableTime{HasValue: false}

		// Save the updated job
		if err := s.setJobTxFunc(&pbj)(tx); err != nil {
			return err
		}

		return nil
	})

	return err
}

// deleteExecutionsTxFunc removes all executions of a job (internal helper)
func (s *Store) deleteExecutionsTxFunc(jobName string) func(tx *buntdb.Tx) error {
	return func(tx *buntdb.Tx) error {
		var delkeys []string
		prefix := fmt.Sprintf("%s:%s", executionsPrefix, jobName)
		if err := tx.Ascend("", func(key, value string) bool {
			if strings.HasPrefix(key, prefix) {
				delkeys = append(delkeys, key)
			}
			return true
		}); err != nil {
			return err
		}

		for _, k := range delkeys {
			_, _ = tx.Delete(k)
		}

		return nil
	}
}

// Shutdown close the KV store
func (s *Store) Shutdown() error {
	return s.db.Close()
}

// Snapshot creates a backup of the data stored in BuntDB
func (s *Store) Snapshot(w io.WriteCloser) error {
	_, span := s.tracer.Start(context.Background(), "buntdb.create.snapshot")
	defer span.End()

	return s.db.Save(w)
}

// Restore load data created with backup in to Bunt
func (s *Store) Restore(r io.ReadCloser) error {
	_, span := s.tracer.Start(context.Background(), "buntdb.restore.snapshot")
	defer span.End()

	// Load only adds keys. Without this, users and jobs deleted while this node
	// was disconnected would come back.
	if err := s.db.Update(func(tx *buntdb.Tx) error { return tx.DeleteAll() }); err != nil {
		return err
	}
	return s.db.Load(r)
}

func (s *Store) unmarshalExecutions(items []kv, timezone *time.Location) ([]*Execution, error) {
	var executions []*Execution
	for _, item := range items {
		var pbe dkronpb.Execution

		// [TODO] This condition is temporary while we migrate to JSON marshalling for jobs
		// so we can use BuntDb indexes. To be removed in future versions.
		if err := proto.Unmarshal([]byte(item.Value), &pbe); err != nil {
			if err := json.Unmarshal(item.Value, &pbe); err != nil {
				s.logger.WithError(err).WithField("key", item.Key).Debug("error unmarshaling JSON")
				return nil, err
			}
		}
		execution := NewExecutionFromProto(&pbe)
		if timezone != nil {
			execution.FinishedAt = execution.FinishedAt.In(timezone)
			execution.StartedAt = execution.StartedAt.In(timezone)
		}
		executions = append(executions, execution)
	}
	return executions, nil
}

func (s *Store) computeStatus(jobName string, exGroup int64, tx *buntdb.Tx) (string, error) {
	// compute job status based on execution group
	kvs := []kv{}
	found := false
	prefix := fmt.Sprintf("%s:%s:", executionsPrefix, jobName)

	if err := s.listTxFunc(prefix, &kvs, &found, &ExecutionOptions{})(tx); err != nil {
		return "", err
	}

	execs, err := s.unmarshalExecutions(kvs, nil)
	if err != nil {
		return "", err
	}

	var executions []*Execution
	for _, ex := range execs {
		if ex.Group == exGroup {
			executions = append(executions, ex)
		}
	}

	success := 0
	failed := 0

	var status string
	for _, ex := range executions {
		if ex.Success {
			success = success + 1
		} else {
			failed = failed + 1
		}
	}

	if failed == 0 {
		status = StatusSuccess
	} else if failed > 0 && success == 0 {
		status = StatusFailed
	} else if failed > 0 && success > 0 {
		status = StatusPartiallyFailed
	}

	return status, nil
}

func trimDirectoryKey(key []byte) []byte {
	if isDirectoryKey(key) {
		return key[:len(key)-1]
	}

	return key
}

func isDirectoryKey(key []byte) bool {
	return len(key) > 0 && key[len(key)-1] == ':'
}

// formatStatDate formats a time to the date key format used in stats storage
func formatStatDate(t time.Time) string {
	return t.UTC().Truncate(24 * time.Hour).Format("2006-01-02")
}

// incrementStatTxFunc returns a transaction function to increment execution stats
func (s *Store) incrementStatTxFunc(date time.Time, success bool) func(tx *buntdb.Tx) error {
	return func(tx *buntdb.Tx) error {
		dateKey := formatStatDate(date)
		key := fmt.Sprintf("%s:%s", statsPrefix, dateKey)

		var stat ExecutionStat

		item, err := tx.Get(key)
		if err != nil && err != buntdb.ErrNotFound {
			return err
		}

		if err == buntdb.ErrNotFound {
			// Create new stat entry
			stat = ExecutionStat{
				Date:         date.UTC().Truncate(24 * time.Hour),
				SuccessCount: 0,
				FailedCount:  0,
			}
		} else {
			// Parse existing stat
			if err := json.Unmarshal([]byte(item), &stat); err != nil {
				return err
			}
		}

		// Increment the appropriate counter
		if success {
			stat.SuccessCount++
		} else {
			stat.FailedCount++
		}

		// Save the updated stat
		data, err := json.Marshal(stat)
		if err != nil {
			return err
		}

		_, _, err = tx.Set(key, string(data), nil)
		return err
	}
}

// IncrementExecutionStat increments the execution statistics for a given date
func (s *Store) IncrementExecutionStat(ctx context.Context, date time.Time, success bool) error {
	_, span := s.tracer.Start(ctx, "buntdb.increment.execution_stat")
	defer span.End()

	return s.db.Update(s.incrementStatTxFunc(date, success))
}

// GetExecutionStats retrieves execution statistics for the specified number of days
func (s *Store) GetExecutionStats(ctx context.Context, days int) (*ExecutionStats, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.execution_stats")
	defer span.End()

	if days <= 0 {
		days = 30 // Default to 30 days
	}
	const maxDays = 365
	if days > maxDays {
		days = maxDays
	}

	stats := &ExecutionStats{
		Stats: make([]ExecutionStat, 0, days),
	}

	// Generate date keys for the requested period
	today := time.Now().UTC().Truncate(24 * time.Hour)

	err := s.db.View(func(tx *buntdb.Tx) error {
		for i := days - 1; i >= 0; i-- {
			date := today.AddDate(0, 0, -i)
			dateKey := formatStatDate(date)
			key := fmt.Sprintf("%s:%s", statsPrefix, dateKey)

			item, err := tx.Get(key)
			if err == buntdb.ErrNotFound {
				// No stats for this day, add zero entry
				stats.Stats = append(stats.Stats, ExecutionStat{
					Date:         date,
					SuccessCount: 0,
					FailedCount:  0,
				})
				continue
			} else if err != nil {
				return err
			}

			var stat ExecutionStat
			if err := json.Unmarshal([]byte(item), &stat); err != nil {
				return err
			}
			stats.Stats = append(stats.Stats, stat)
		}
		return nil
	})

	return stats, err
}

// SetUser creates or updates a user. When updating, an empty password hash or role keeps the stored one.
func (s *Store) SetUser(ctx context.Context, req *dkronpb.SetUserRequest) error {
	user, create := req.User, req.Create
	_, span := s.tracer.Start(ctx, "buntdb.set.user")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		current, err := getUserTx(tx, user.Username)
		if err != nil && err != ErrUserNotFound {
			return err
		}
		if create && current != nil {
			return ErrUserExists
		}
		if !create {
			if current == nil {
				return ErrUserNotFound
			}
			if user.PasswordHash == "" {
				user.PasswordHash = current.PasswordHash
			}
			user.SessionVersion = current.SessionVersion
			if req.RevokeSessions {
				user.SessionVersion++
			}
			if user.Role == "" {
				user.Role = current.Role
			}
			if user.Role != RoleAdmin {
				if err := checkNotLastAdminTx(tx, current); err != nil {
					return err
				}
			}
		}

		b, err := json.Marshal(user)
		if err != nil {
			return err
		}
		_, _, err = tx.Set(usersPrefix+":"+user.Username, string(b), nil)
		return err
	})
}

// DeleteUser deletes a user, unless it is the last admin.
func (s *Store) DeleteUser(ctx context.Context, username string) error {
	_, span := s.tracer.Start(ctx, "buntdb.delete.user")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		user, err := getUserTx(tx, username)
		if err != nil {
			return err
		}
		if err := checkNotLastAdminTx(tx, user); err != nil {
			return err
		}
		if _, err = tx.Delete(usersPrefix + ":" + username); err != nil {
			return err
		}
		return s.removeUserAccessTx(tx, username)
	})
}

// GetUser returns a user, or ErrUserNotFound.
func (s *Store) GetUser(ctx context.Context, username string) (*dkronpb.User, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.user")
	defer span.End()

	var user *dkronpb.User
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		user, err = getUserTx(tx, username)
		return err
	})
	return user, err
}

// GetUsers returns all users sorted by username.
func (s *Store) GetUsers(ctx context.Context) ([]*dkronpb.User, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.users")
	defer span.End()

	var users []*dkronpb.User
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		users, err = getUsersTx(tx)
		return err
	})
	return users, err
}

func getUserTx(tx *buntdb.Tx, username string) (*dkronpb.User, error) {
	item, err := tx.Get(usersPrefix + ":" + username)
	if err == buntdb.ErrNotFound {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeUser(item)
}

func decodeUser(item string) (*dkronpb.User, error) {
	user := &dkronpb.User{}
	if err := json.Unmarshal([]byte(item), user); err != nil {
		return nil, err
	}
	if user.Role != RoleAdmin {
		user.Role = RoleUser // there were other roles before teams
	}
	return user, nil
}

func getUsersTx(tx *buntdb.Tx) ([]*dkronpb.User, error) {
	users := []*dkronpb.User{}
	var decodeErr error
	err := tx.AscendKeys(usersPrefix+":*", func(_, item string) bool {
		var user *dkronpb.User
		if user, decodeErr = decodeUser(item); decodeErr != nil {
			return false
		}
		users = append(users, user)
		return true
	})
	return users, errors.Join(err, decodeErr)
}

func checkNotLastAdminTx(tx *buntdb.Tx, user *dkronpb.User) error {
	if user.Role != RoleAdmin {
		return nil
	}
	users, err := getUsersTx(tx)
	if err != nil {
		return err
	}
	for _, u := range users {
		if u.Role == RoleAdmin && u.Username != user.Username {
			return nil
		}
	}
	return ErrLastAdmin
}

// SetNotificationSettings stores the notification settings.
func (s *Store) SetNotificationSettings(ctx context.Context, settings *dkronpb.NotificationSettings) error {
	return s.setSettings(ctx, notificationSettingsKey, settings)
}

// GetNotificationSettings returns the notification settings, or nil if they were never saved.
func (s *Store) GetNotificationSettings(ctx context.Context) (*dkronpb.NotificationSettings, error) {
	settings := &dkronpb.NotificationSettings{}
	if found, err := s.getSettings(ctx, notificationSettingsKey, settings); !found || err != nil {
		return nil, err
	}
	return settings, nil
}

// SetSecuritySettings stores the security settings.
func (s *Store) SetSecuritySettings(ctx context.Context, settings *dkronpb.SecuritySettings) error {
	return s.setSettings(ctx, securitySettingsKey, settings)
}

// GetSecuritySettings returns the security settings, or nil if they were never saved.
func (s *Store) GetSecuritySettings(ctx context.Context) (*dkronpb.SecuritySettings, error) {
	settings := &dkronpb.SecuritySettings{}
	if found, err := s.getSettings(ctx, securitySettingsKey, settings); !found || err != nil {
		return nil, err
	}
	return settings, nil
}

func (s *Store) setSettings(ctx context.Context, key string, settings any) error {
	_, span := s.tracer.Start(ctx, "buntdb.set.settings")
	defer span.End()

	b, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *buntdb.Tx) error {
		_, _, err := tx.Set(key, string(b), nil)
		return err
	})
}

func (s *Store) getSettings(ctx context.Context, key string, settings any) (bool, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.settings")
	defer span.End()

	var item string
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		item, err = tx.Get(key)
		return err
	})
	if err == buntdb.ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(item), settings)
}

// removeUserAccessTx removes a user from teams and jobs, so that a new user with the same
// name does not get its access.
func (s *Store) removeUserAccessTx(tx *buntdb.Tx, username string) error {
	teams, err := getTeamsTx(tx)
	if err != nil {
		return err
	}
	for _, team := range teams {
		members := slices.DeleteFunc(slices.Clone(team.Members), func(m *dkronpb.TeamMember) bool { return m.Username == username })
		if len(members) == len(team.Members) {
			continue
		}
		team.Members = members
		if err := setTeamTx(tx, team); err != nil {
			return err
		}
	}
	jobs, err := getJobsWithAccessTx(tx)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		access := slices.DeleteFunc(slices.Clone(job.Access), func(a *dkronpb.JobAccess) bool {
			return a.Type == accessTypeUser && a.Name == username
		})
		if len(access) == len(job.Access) {
			continue
		}
		job.Access = access
		if err := s.setJobTxFunc(job)(tx); err != nil {
			return err
		}
	}
	return nil
}

// getJobsWithAccessTx returns the jobs that have a team or an access list.
func getJobsWithAccessTx(tx *buntdb.Tx) ([]*dkronpb.Job, error) {
	jobs := []*dkronpb.Job{}
	err := tx.AscendKeys(jobsPrefix+":*", func(_, item string) bool {
		// Jobs that are not JSON are from versions without teams
		job := &dkronpb.Job{}
		if json.Unmarshal([]byte(item), job) == nil && (job.Team != "" || len(job.Access) > 0) {
			jobs = append(jobs, job)
		}
		return true
	})
	return jobs, err
}

func setTeamTx(tx *buntdb.Tx, team *dkronpb.Team) error {
	b, err := json.Marshal(team)
	if err != nil {
		return err
	}
	_, _, err = tx.Set(teamsPrefix+":"+team.Name, string(b), nil)
	return err
}

func getTeamTx(tx *buntdb.Tx, name string) (*dkronpb.Team, error) {
	item, err := tx.Get(teamsPrefix + ":" + name)
	if err == buntdb.ErrNotFound {
		return nil, ErrTeamNotFound
	}
	if err != nil {
		return nil, err
	}
	team := &dkronpb.Team{}
	return team, json.Unmarshal([]byte(item), team)
}

func getTeamsTx(tx *buntdb.Tx) ([]*dkronpb.Team, error) {
	teams := []*dkronpb.Team{}
	var decodeErr error
	err := tx.AscendKeys(teamsPrefix+":*", func(_, item string) bool {
		team := &dkronpb.Team{}
		if decodeErr = json.Unmarshal([]byte(item), team); decodeErr != nil {
			return false
		}
		teams = append(teams, team)
		return true
	})
	return teams, errors.Join(err, decodeErr)
}

// SetTeam creates or updates a team.
func (s *Store) SetTeam(ctx context.Context, team *dkronpb.Team, create bool) error {
	_, span := s.tracer.Start(ctx, "buntdb.set.team")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		_, err := getTeamTx(tx, team.Name)
		if create && err == nil {
			return ErrTeamExists
		}
		if err != nil && !(create && err == ErrTeamNotFound) {
			return err
		}
		return setTeamTx(tx, team)
	})
}

// DeleteTeam deletes a team, unless there are jobs that refer to it.
func (s *Store) DeleteTeam(ctx context.Context, name string) error {
	_, span := s.tracer.Start(ctx, "buntdb.delete.team")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		if _, err := getTeamTx(tx, name); err != nil {
			return err
		}
		jobs, err := getJobsWithAccessTx(tx)
		if err != nil {
			return err
		}
		for _, job := range jobs {
			if job.Team == name || slices.ContainsFunc(job.Access, func(a *dkronpb.JobAccess) bool {
				return a.Type == accessTypeTeam && a.Name == name
			}) {
				return ErrTeamInUse
			}
		}
		creds, err := getCredentialsTx(tx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(creds, func(c *dkronpb.Credential) bool { return c.Team == name }) {
			return ErrTeamInUse
		}
		_, err = tx.Delete(teamsPrefix + ":" + name)
		return err
	})
}

// GetTeam returns a team, or ErrTeamNotFound.
func (s *Store) GetTeam(ctx context.Context, name string) (*dkronpb.Team, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.team")
	defer span.End()

	var team *dkronpb.Team
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		team, err = getTeamTx(tx, name)
		return err
	})
	return team, err
}

// GetTeams returns all teams sorted by name.
func (s *Store) GetTeams(ctx context.Context) ([]*dkronpb.Team, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.teams")
	defer span.End()

	var teams []*dkronpb.Team
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		teams, err = getTeamsTx(tx)
		return err
	})
	return teams, err
}

// StoredAuditEvent is an audit event with its id.
type StoredAuditEvent struct {
	ID    string
	Event *dkronpb.AuditEvent
}

// AddAuditEvent stores an event and drops the oldest ones over maxAuditEvents.
func (s *Store) AddAuditEvent(ctx context.Context, id uint64, event *dkronpb.AuditEvent) error {
	_, span := s.tracer.Start(ctx, "buntdb.set.audit_event")
	defer span.End()

	b, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *buntdb.Tx) error {
		// Keys sort by id thanks to the padding
		if _, _, err := tx.Set(fmt.Sprintf("%s:%020d", auditPrefix, id), string(b), nil); err != nil {
			return err
		}
		keys := []string{}
		if err := tx.AscendKeys(auditPrefix+":*", func(key, _ string) bool {
			keys = append(keys, key)
			return true
		}); err != nil {
			return err
		}
		for len(keys) > maxAuditEvents {
			if _, err := tx.Delete(keys[0]); err != nil {
				return err
			}
			keys = keys[1:]
		}
		return nil
	})
}

// GetAuditEvents returns the events, newest first.
func (s *Store) GetAuditEvents(ctx context.Context) ([]StoredAuditEvent, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.audit_events")
	defer span.End()

	events := []StoredAuditEvent{}
	var decodeErr error
	err := s.db.View(func(tx *buntdb.Tx) error {
		return tx.DescendKeys(auditPrefix+":*", func(key, item string) bool {
			event := &dkronpb.AuditEvent{}
			if decodeErr = json.Unmarshal([]byte(item), event); decodeErr != nil {
				return false
			}
			events = append(events, StoredAuditEvent{strings.TrimLeft(strings.TrimPrefix(key, auditPrefix+":"), "0"), event})
			return true
		})
	})
	return events, errors.Join(err, decodeErr)
}

// CreateFolder creates a folder, so it exists without jobs.
func (s *Store) CreateFolder(ctx context.Context, path string) error {
	_, span := s.tracer.Start(ctx, "buntdb.create.folder")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		_, replaced, err := tx.Set(foldersPrefix+":"+path, path, nil)
		if err == nil && replaced {
			return ErrFolderExists
		}
		return err
	})
}

// DeleteFolder deletes a folder, unless it has jobs or subfolders.
func (s *Store) DeleteFolder(ctx context.Context, path string) error {
	_, span := s.tracer.Start(ctx, "buntdb.delete.folder")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		if _, err := tx.Delete(foldersPrefix + ":" + path); err == buntdb.ErrNotFound {
			return ErrFolderNotFound
		} else if err != nil {
			return err
		}
		used := false
		err := tx.AscendKeys(jobsPrefix+":*", func(_, item string) bool {
			// Jobs that are not JSON are from versions without folders
			job := &dkronpb.Job{}
			used = json.Unmarshal([]byte(item), job) == nil && inFolder(job.Folder, path)
			return !used
		})
		if err != nil {
			return err
		}
		folders, err := getFoldersTx(tx)
		if err != nil {
			return err
		}
		// An error also undoes the deletion
		if used || slices.ContainsFunc(folders, func(f string) bool { return inFolder(f, path) }) {
			return ErrFolderInUse
		}
		return nil
	})
}

func getFoldersTx(tx *buntdb.Tx) ([]string, error) {
	var folders []string
	err := tx.AscendKeys(foldersPrefix+":*", func(_, path string) bool {
		folders = append(folders, path)
		return true
	})
	return folders, err
}

// GetFolders returns the created folders. Jobs can also be in others.
func (s *Store) GetFolders(ctx context.Context) ([]string, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.folders")
	defer span.End()

	var folders []string
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		folders, err = getFoldersTx(tx)
		return err
	})
	return folders, err
}

func getCredentialTx(tx *buntdb.Tx, name string) (*dkronpb.Credential, error) {
	item, err := tx.Get(credentialsPrefix + ":" + name)
	if err == buntdb.ErrNotFound {
		return nil, ErrCredentialNotFound
	}
	if err != nil {
		return nil, err
	}
	cred := &dkronpb.Credential{}
	return cred, json.Unmarshal([]byte(item), cred)
}

func getCredentialsTx(tx *buntdb.Tx) ([]*dkronpb.Credential, error) {
	var creds []*dkronpb.Credential
	var decodeErr error
	err := tx.AscendKeys(credentialsPrefix+":*", func(_, item string) bool {
		cred := &dkronpb.Credential{}
		if decodeErr = json.Unmarshal([]byte(item), cred); decodeErr != nil {
			return false
		}
		creds = append(creds, cred)
		return true
	})
	return creds, errors.Join(err, decodeErr)
}

// SetCredential creates or updates a credential.
func (s *Store) SetCredential(ctx context.Context, cred *dkronpb.Credential, create bool) error {
	_, span := s.tracer.Start(ctx, "buntdb.set.credential")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		_, err := getCredentialTx(tx, cred.Name)
		if create && err == nil {
			return ErrCredentialExists
		}
		if err != nil && !(create && err == ErrCredentialNotFound) {
			return err
		}
		b, err := json.Marshal(cred)
		if err != nil {
			return err
		}
		_, _, err = tx.Set(credentialsPrefix+":"+cred.Name, string(b), nil)
		return err
	})
}

// DeleteCredential deletes a credential.
func (s *Store) DeleteCredential(ctx context.Context, name string) error {
	_, span := s.tracer.Start(ctx, "buntdb.delete.credential")
	defer span.End()

	return s.db.Update(func(tx *buntdb.Tx) error {
		_, err := tx.Delete(credentialsPrefix + ":" + name)
		if err == buntdb.ErrNotFound {
			return ErrCredentialNotFound
		}
		return err
	})
}

// GetCredential returns a credential, or ErrCredentialNotFound.
func (s *Store) GetCredential(ctx context.Context, name string) (*dkronpb.Credential, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.credential")
	defer span.End()

	var cred *dkronpb.Credential
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		cred, err = getCredentialTx(tx, name)
		return err
	})
	return cred, err
}

// GetCredentials returns all the credentials.
func (s *Store) GetCredentials(ctx context.Context) ([]*dkronpb.Credential, error) {
	_, span := s.tracer.Start(ctx, "buntdb.get.credentials")
	defer span.End()

	var creds []*dkronpb.Credential
	err := s.db.View(func(tx *buntdb.Tx) (err error) {
		creds, err = getCredentialsTx(tx)
		return err
	})
	return creds, err
}
