package dkron

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/distribworks/dkron/v4/extcron"
	proto "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/distribworks/dkron/v4/ntime"
	"github.com/distribworks/dkron/v4/plugin"
	"github.com/sirupsen/logrus"
	"github.com/tidwall/buntdb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// StatusNotSet is the initial job status.
	StatusNotSet = ""
	// StatusSuccess is status of a job whose last run was a success.
	StatusSuccess = "success"
	// StatusRunning is status of a job whose last run has not finished.
	StatusRunning = "running"
	// StatusFailed is status of a job whose last run was not successful on any nodes.
	StatusFailed = "failed"
	// StatusPartiallyFailed is status of a job whose last run was successful on only some nodes.
	StatusPartiallyFailed = "partially_failed"

	// ConcurrencyAllow allows a job to execute concurrency.
	ConcurrencyAllow = "allow"
	// ConcurrencyForbid forbids a job from executing concurrency.
	ConcurrencyForbid = "forbid"

	// HashSymbol is the "magic" character used in scheduled to be replaced with a value based on job name
	HashSymbol = "~"

	// DefaultStaleExecutionThreshold is the duration after which a "running" execution
	// in storage that is not found in active in-memory executions is considered stale.
	// Stale executions are automatically cleaned up to prevent permanently blocking
	// jobs with concurrency=forbid.
	DefaultStaleExecutionThreshold = 4 * time.Hour
)

var (
	// ErrParentJobNotFound is returned when the parent job is not found.
	ErrParentJobNotFound = errors.New("specified parent job not found")
	// ErrNoAgent is returned when the job's agent is nil.
	ErrNoAgent = errors.New("no agent defined")
	// ErrSameParent is returned when the job's parent is itself.
	ErrSameParent = errors.New("the job can not have itself as parent")
	// ErrNoParent is returned when the job has no parent.
	ErrNoParent = errors.New("the job doesn't have a parent job set")
	// ErrNoCommand is returned when attempting to store a job that has no command.
	ErrNoCommand = errors.New("unspecified command for job")
	// ErrWrongConcurrency is returned when Concurrency is set to a non existing setting.
	ErrWrongConcurrency = errors.New("invalid concurrency policy value, use \"allow\" or \"forbid\"")
)

const maxFolderLength = 200

// cleanFolder removes what users can add around the path of a folder.
func cleanFolder(path string) string {
	return strings.Trim(strings.TrimSpace(path), "/")
}

func validateFolder(path string) error {
	if len(path) > maxFolderLength || !validFolder.MatchString(path) {
		return fmt.Errorf("invalid folder %q, use letters, numbers, spaces, '_', '.' or '-', and '/' between folders", path)
	}
	return nil
}

var validFolder = regexp.MustCompile(`^[\p{L}\p{N}_.-]+([ /][\p{L}\p{N}_.-]+)*$`)

// Job describes a scheduled Job.
type Job struct {
	// Job id. Must be unique, it's a copy of name.
	ID string `json:"id"`

	// Job name. Must be unique, acts as the id.
	Name string `json:"name"`

	// Display name of the job. If present, displayed instead of the name
	DisplayName string `json:"displayname"`

	// The timezone where the cron expression will be evaluated in.
	// Empty means local time.
	Timezone string `json:"timezone"`

	// Cron expression for the job. When to run the job.
	Schedule string `json:"schedule"`

	// Arbitrary string indicating the owner of the job.
	Owner string `json:"owner"`

	// Email address to use for notifications.
	OwnerEmail string `json:"owner_email"`

	// Number of successful executions of this job.
	SuccessCount int `json:"success_count"`

	// Number of errors running this job.
	ErrorCount int `json:"error_count"`

	// Last time this job executed successfully.
	LastSuccess ntime.NullableTime `json:"last_success"`

	// Last time this job failed.
	LastError ntime.NullableTime `json:"last_error"`

	// Is this job disabled?
	Disabled bool `json:"disabled"`

	// Tags of the target servers to run this job against.
	Tags map[string]string `json:"tags"`

	// Job metadata describes the job and allows filtering from the API.
	Metadata map[string]string `json:"metadata"`

	// Pointer to the calling agent.
	Agent *Agent `json:"-"`

	// Number of times to retry a job that failed an execution.
	Retries uint `json:"retries"`

	// Jobs that are dependent upon this one will be run after this job runs.
	DependentJobs []string `json:"dependent_jobs"`

	// Job pointer that are dependent upon this one
	ChildJobs []*Job `json:"-"`

	// Job id of job that this job is dependent upon.
	ParentJob string `json:"parent_job"`

	// Processors to use for this job.
	Processors map[string]plugin.Config `json:"processors"`

	// Concurrency policy for this job (allow, forbid).
	Concurrency string `json:"concurrency"`

	// Executor plugin to be used in this job.
	Executor string `json:"executor"`

	// Configuration arguments for the specific executor.
	ExecutorConfig plugin.ExecutorPluginConfig `json:"executor_config"`

	// Computed job status.
	Status string `json:"status"`

	// Computed next execution.
	Next time.Time `json:"next"`

	// Delete the job after the first successful execution.
	Ephemeral bool `json:"ephemeral"`

	// The job will not be executed before this time.
	StartsAt ntime.NullableTime `json:"starts_at"`

	// The job will not be executed after this time.
	ExpiresAt ntime.NullableTime `json:"expires_at"`

	// Team that owns the job. Its members can access it with their level in the team.
	Team string `json:"team,omitempty"`

	// Access given to other users and teams.
	Access []JobAccess `json:"access,omitempty"`

	// Folder where the UI shows the job, like "finance/reports". It doesn't change the access.
	Folder string `json:"folder,omitempty"`

	// Limits of the history of this job, 0 uses the ones of the cluster.
	KeepExecutions uint32 `json:"keep_executions,omitempty"`
	KeepDays       uint32 `json:"keep_days,omitempty"`

	// When to notify that the job finished: success, failure, never, or empty for always.
	NotifyOn string `json:"notify_on,omitempty"`
	// How to notify: email, telegram, or empty for all the enabled ones.
	NotifyBy string `json:"notify_by,omitempty"`
	// Chats separated by commas, empty uses the one of the cluster. The email is OwnerEmail.
	TelegramChatID string `json:"telegram_chat_id,omitempty"`

	logger *logrus.Entry
}

// NewJobFromProto create a new Job from a PB Job struct
func NewJobFromProto(in *proto.Job, logger *logrus.Entry) *Job {
	job := &Job{
		ID:             in.Name,
		Name:           in.Name,
		DisplayName:    in.Displayname,
		Timezone:       in.Timezone,
		Schedule:       in.Schedule,
		Owner:          in.Owner,
		OwnerEmail:     in.OwnerEmail,
		SuccessCount:   int(in.SuccessCount),
		ErrorCount:     int(in.ErrorCount),
		Disabled:       in.Disabled,
		Tags:           in.Tags,
		Retries:        uint(in.Retries),
		KeepExecutions: in.KeepExecutions,
		KeepDays:       in.KeepDays,
		NotifyOn:       in.NotifyOn,
		NotifyBy:       in.NotifyBy,
		TelegramChatID: in.TelegramChatId,
		DependentJobs:  in.DependentJobs,
		ParentJob:      in.ParentJob,
		Concurrency:    in.Concurrency,
		Executor:       in.Executor,
		ExecutorConfig: in.ExecutorConfig,
		Status:         in.Status,
		Metadata:       in.Metadata,
		Next:           in.GetNext().AsTime(),
		Ephemeral:      in.Ephemeral,
		Team:           in.Team,
		Folder:         in.Folder,
		logger:         logger,
	}
	for _, a := range in.Access {
		job.Access = append(job.Access, JobAccess{Type: a.Type, Name: a.Name, Level: a.Level})
	}
	if in.GetLastSuccess().GetHasValue() {
		t := in.GetLastSuccess().GetTime().AsTime()
		job.LastSuccess.Set(t)
	}
	if in.GetLastError().GetHasValue() {
		t := in.GetLastError().GetTime().AsTime()
		job.LastError.Set(t)
	}
	if in.GetStartsAt().GetHasValue() {
		t := in.GetStartsAt().GetTime().AsTime()
		job.StartsAt.Set(t)
	}
	if in.GetExpiresAt().GetHasValue() {
		t := in.GetExpiresAt().GetTime().AsTime()
		job.ExpiresAt.Set(t)
	}

	procs := make(map[string]plugin.Config)
	for k, v := range in.Processors {
		if len(v.Config) == 0 {
			v.Config = make(map[string]string)
		}
		procs[k] = v.Config
	}
	job.Processors = procs

	return job
}

// ToProto return the corresponding representation of this Job in proto struct
func (j *Job) ToProto() *proto.Job {
	lastSuccess := &proto.Job_NullableTime{
		HasValue: j.LastSuccess.HasValue(),
	}
	if j.LastSuccess.HasValue() {
		lastSuccess.Time = timestamppb.New(j.LastSuccess.Get())
	}
	lastError := &proto.Job_NullableTime{
		HasValue: j.LastError.HasValue(),
	}
	if j.LastError.HasValue() {
		lastError.Time = timestamppb.New(j.LastError.Get())
	}

	next := timestamppb.New(j.Next)

	startsAt := &proto.Job_NullableTime{
		HasValue: j.StartsAt.HasValue(),
	}
	if j.StartsAt.HasValue() {
		startsAt.Time = timestamppb.New(j.StartsAt.Get())
	}

	expiresAt := &proto.Job_NullableTime{
		HasValue: j.ExpiresAt.HasValue(),
	}
	if j.ExpiresAt.HasValue() {
		expiresAt.Time = timestamppb.New(j.ExpiresAt.Get())
	}

	processors := make(map[string]*proto.PluginConfig)
	for k, v := range j.Processors {
		processors[k] = &proto.PluginConfig{Config: v}
	}
	var access []*proto.JobAccess
	for _, a := range j.Access {
		access = append(access, &proto.JobAccess{Type: a.Type, Name: a.Name, Level: a.Level})
	}
	return &proto.Job{
		Team:           j.Team,
		Folder:         j.Folder,
		Access:         access,
		Name:           j.Name,
		Displayname:    j.DisplayName,
		Timezone:       j.Timezone,
		Schedule:       j.Schedule,
		Owner:          j.Owner,
		OwnerEmail:     j.OwnerEmail,
		SuccessCount:   int32(j.SuccessCount),
		ErrorCount:     int32(j.ErrorCount),
		Disabled:       j.Disabled,
		Tags:           j.Tags,
		Retries:        uint32(j.Retries),
		KeepExecutions: j.KeepExecutions,
		KeepDays:       j.KeepDays,
		NotifyOn:       j.NotifyOn,
		NotifyBy:       j.NotifyBy,
		TelegramChatId: j.TelegramChatID,
		DependentJobs:  j.DependentJobs,
		ParentJob:      j.ParentJob,
		Concurrency:    j.Concurrency,
		Processors:     processors,
		Executor:       j.Executor,
		ExecutorConfig: j.ExecutorConfig,
		Status:         j.Status,
		Metadata:       j.Metadata,
		LastSuccess:    lastSuccess,
		LastError:      lastError,
		Next:           next,
		Ephemeral:      j.Ephemeral,
		ExpiresAt:      expiresAt,
		StartsAt:       startsAt,
	}
}

// Run the job
func (j *Job) Run() {
	// As this function should comply with the Job interface of the cron package we will use
	// the agent property on execution, this is why it need to check if it's set and otherwise fail.
	if j.Agent == nil {
		j.logger.Fatal("job: agent not set")
	}

	// Check if it's runnable
	if j.isRunnable(j.logger) {
		j.logger.WithFields(logrus.Fields{
			"job":      j.Name,
			"schedule": j.Schedule,
		}).Debug("job: Run job")

		cronInspect.Set(j.Name, j)

		// Simple execution wrapper
		ex := NewExecution(j.Name)

		if _, err := j.Agent.Run(context.Background(), j.Name, ex); err != nil {
			j.logger.WithError(err).Error("job: Error running job")
		}
	}
}

// Friendly format a job
func (j *Job) String() string {
	return fmt.Sprintf("\"Job: %s, scheduled at: %s, tags:%v\"", j.Name, j.Schedule, j.Tags)
}

// GetParent returns the parent job of a job
func (j *Job) GetParent(ctx context.Context, store *Store) (*Job, error) {
	if j.Name == j.ParentJob {
		return nil, ErrSameParent
	}

	if j.ParentJob == "" {
		return nil, ErrNoParent
	}

	parentJob, err := store.GetJob(ctx, j.ParentJob, nil)
	if err != nil {
		if err == buntdb.ErrNotFound {
			return nil, ErrParentJobNotFound
		}
		return nil, err

	}

	return parentJob, nil
}

// GetTimeLocation returns the time.Location based on the job's Timezone, or
// the default (UTC) if none is configured, or
// nil if an error occurred while creating the timezone from the property
func (j *Job) GetTimeLocation() *time.Location {
	loc, _ := time.LoadLocation(j.Timezone)
	return loc
}

// nameHash returns hash code of the job name
func (j *Job) nameHash() int {
	hash := 0
	for _, c := range j.Name {
		hash += int(c)
	}
	return hash
}

// scheduleHash replaces H in the cron spec by a value derived from job Name
// such as "0 0 ~ * * *"
func (j *Job) scheduleHash() string {
	spec := j.Schedule

	if !strings.Contains(spec, HashSymbol) {
		return spec
	}

	hash := j.nameHash()
	parts := strings.Split(spec, " ")
	partIndex := 0
	fields := slices.DeleteFunc(strings.Fields(spec), func(f string) bool { return strings.Contains(f, "TZ=") })
	if len(fields) == 5 {
		// The seconds are optional
		partIndex = 1
	}
	for index, part := range parts {
		if strings.HasPrefix(part, "@") {
			// this is a pre-defined scheduled, ignore everything
			return spec
		}
		if strings.HasPrefix(part, "TZ=") || strings.HasPrefix(part, "CRON_TZ=") {
			// do not increase partIndex
			continue
		}

		if strings.Contains(part, HashSymbol) {
			// mods taken in accordance with https://dkron.io/docs/usage/cron-spec/#cron-expression-format
			partHash := hash
			switch partIndex {
			case 2:
				partHash %= 24
			case 3:
				partHash = (partHash % 28) + 1
			case 4:
				partHash = (partHash % 12) + 1
			case 5:
				partHash %= 7
			default:
				partHash %= 60
			}
			parts[index] = strings.ReplaceAll(part, HashSymbol, strconv.Itoa(partHash))
		}

		partIndex++
	}
	return strings.Join(parts, " ")
}

// cronSpec returns the schedule with the timezone of the job, unless the schedule already has
// one or is a descriptor, as they don't support timezones.
func (j *Job) cronSpec() string {
	schedule := j.scheduleHash()
	if j.Timezone != "" &&
		!strings.HasPrefix(schedule, "@") &&
		!strings.HasPrefix(schedule, "TZ=") &&
		!strings.HasPrefix(schedule, "CRON_TZ=") {
		schedule = "CRON_TZ=" + j.Timezone + " " + schedule
	}
	return schedule
}

// GetNext returns the job's next schedule from now
func (j *Job) GetNext() (time.Time, error) {
	if j.StartsAt.HasValue() && time.Now().Before(j.StartsAt.Get()) {
		return j.StartsAt.Get(), nil
	}

	if j.Schedule != "" {
		s, err := extcron.Parse(j.cronSpec())
		if err != nil {
			return time.Time{}, err
		}
		return s.Next(time.Now()), nil
	}

	return time.Time{}, nil
}

func (j *Job) isRunnable(logger *logrus.Entry) bool {
	if j.Disabled {
		logger.WithField("job", j.Name).
			Debug("job: Skipping execution because job is disabled")
		return false
	}

	if j.StartsAt.HasValue() && time.Now().Before(j.StartsAt.Get()) {
		logger.WithField("job", j.Name).
			Debug("job: Skipping execution because job not due to start yet")
		return false
	}

	if j.ExpiresAt.HasValue() && time.Now().After(j.ExpiresAt.Get()) {
		logger.WithField("job", j.Name).
			Debug("job: Skipping execution because job is expired")
		return false
	}

	if j.Agent.GlobalLock {
		logger.WithField("job", j.Name).
			Warning("job: Skipping execution because active global lock")
		return false
	}

	if j.Concurrency == ConcurrencyForbid {
		// Check in-memory active executions first - these are definitely running
		exs, err := j.Agent.GetActiveExecutions()
		if err != nil {
			logger.WithError(err).Error("job: Error querying for active executions")
			return false
		}

		for _, e := range exs {
			if e.JobName == j.Name {
				logger.WithFields(logrus.Fields{
					"job":         j.Name,
					"concurrency": j.Concurrency,
					"job_status":  j.Status,
				}).Info("job: Skipping concurrent execution (found in active executions)")
				return false
			}
		}

		// Check persistent storage for running executions
		// This catches executions that might be running on nodes after a leader change
		ctx := context.Background()
		runningExecs, err := j.Agent.cleanupStaleRunningExecutions(ctx, j.Name, activeExecutionKeys(exs), logger, "job: Cleaning up stale execution from storage")
		if err != nil {
			logger.WithError(err).Error("job: Error querying for running executions in storage")
			return false
		}

		for _, exec := range runningExecs {
			// Execution is not in active memory but hasn't exceeded the stale threshold.
			// Conservatively block to avoid potential concurrent execution.
			runningFor := time.Now().UTC().Sub(exec.StartedAt)
			logger.WithFields(logrus.Fields{
				"job":           j.Name,
				"concurrency":   j.Concurrency,
				"job_status":    j.Status,
				"running_count": len(runningExecs),
				"execution":     exec.Key(),
				"node":          exec.NodeName,
				"started_at":    exec.StartedAt,
				"running_for":   runningFor.String(),
			}).Info("job: Skipping concurrent execution (found running execution in storage)")
			return false
		}
	}

	return true
}

// JobError tells what to change in a job, and in which field of its JSON.
type JobError struct {
	Field   string
	Message string
}

func (e *JobError) Error() string { return e.Message }

func jobError(field, format string, args ...any) error {
	return &JobError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// Validate validates whether all values in the job are acceptable. Its errors are JobError.
func (j *Job) Validate() error {
	if j.Name == "" {
		return jobError("name", "name cannot be empty")
	}

	if valid, chr := isSlug(j.Name); !valid {
		return jobError("name", "name %q contains illegal character %q, use only lowercase letters, numbers, '_' and '-'", j.Name, chr)
	}

	if j.Folder != "" {
		if err := validateFolder(j.Folder); err != nil {
			return jobError("folder", "%s", err)
		}
	}

	if j.ParentJob == j.Name {
		return jobError("parent_job", "%s", ErrSameParent)
	}

	// Validate schedule, allow empty schedule if parent job set.
	if j.Schedule != "" || j.ParentJob == "" {
		if _, err := extcron.Parse(j.scheduleHash()); err != nil {
			return jobError("schedule", "%s: %s", ErrScheduleParse, explainScheduleError(j.scheduleHash(), err))
		}
	}

	if j.KeepExecutions > maxKeepExecutions {
		return jobError("keep_executions", "must be between 1 and %d, or empty to use the cluster settings", maxKeepExecutions)
	}
	if j.KeepDays > maxKeepDays {
		return jobError("keep_days", "must be between 1 and %d, or empty to use the cluster settings", maxKeepDays)
	}

	if j.Concurrency != ConcurrencyAllow && j.Concurrency != ConcurrencyForbid && j.Concurrency != "" {
		return jobError("concurrency", "%s", ErrWrongConcurrency)
	}

	// An empty string is a valid timezone for LoadLocation
	if _, err := time.LoadLocation(j.Timezone); err != nil {
		return jobError("timezone", "unknown timezone %q, use a name like Asia/Jakarta or UTC", j.Timezone)
	}

	if timeout := j.ExecutorConfig["timeout"]; j.Executor == "shell" && timeout != "" {
		if _, err := time.ParseDuration(timeout); err != nil {
			return jobError("executor_config", "timeout is %q, it needs a number and a unit, like 30s, 10m or 1h", timeout)
		}
	}

	if limit := j.ExecutorConfig["mem_limit"]; j.Executor == "shell" && limit != "" {
		if err := validateMemoryLimit(limit); err != nil {
			return jobError("executor_config", "mem_limit is %q: %s. Use a size like 512MB or 1GB", limit, err)
		}
	}

	return nil
}

// scheduleFields are the parts of a cron expression, in order.
var scheduleFields = []struct{ name, allowed string }{
	{"seconds", "0-59"},
	{"minutes", "0-59"},
	{"hours", "0-23"},
	{"day of month", "1-31"},
	{"month", "1-12 or JAN-DEC"},
	{"day of week", "0-6 or SUN-SAT"},
}

// explainScheduleError tells which part of the schedule is wrong and how to write it.
func explainScheduleError(spec string, err error) string {
	if strings.TrimSpace(spec) == "" {
		return "it's empty. Use a cron expression like 0 2 * * *, or choose a parent job"
	}
	if strings.HasPrefix(spec, "@") {
		return fmt.Sprintf("%q: %s. Use one like @every 5m, @hourly, @daily, @manually or @at 2030-01-31T08:00:00Z", spec, err)
	}
	fields := strings.Fields(spec)
	if strings.Contains(fields[0], "TZ=") {
		fields = fields[1:]
	}
	names := scheduleFields
	switch len(fields) {
	case 6:
	case 5:
		names = names[1:]
	default:
		return fmt.Sprintf("%q has %d fields. Use 5: minutes, hours, day of month, month and day of week, "+
			"like 0 2 * * * for every day at 02:00. For seconds, add them at the start", spec, len(fields))
	}
	for i, field := range fields {
		// Parse each one alone to find the wrong one
		alone := []string{"*", "*", "*", "*", "*"}
		if len(fields) == 6 {
			alone = append(alone, "*")
		}
		alone[i] = field
		if _, fieldErr := extcron.Parse(strings.Join(alone, " ")); fieldErr != nil {
			return fmt.Sprintf("%q in %q is not valid for %s (%s). Allowed: %s", field, spec, names[i].name, fieldErr, names[i].allowed)
		}
	}
	return fmt.Sprintf("%q: %s", spec, err)
}

// isSlug determines whether the given string is a proper value to be used as
// key in the backend store (a "slug"). If false, the 2nd return value
// will contain the first illegal character found.
func isSlug(candidate string) (bool, string) {
	// Allow only lower case letters (unicode), digits, underscore and dash.
	illegalCharPattern, _ := regexp.Compile(`[^\p{Ll}0-9_-]`)
	whyNot := illegalCharPattern.FindString(candidate)
	return whyNot == "", whyNot
}

// generate Job Tree
func generateJobTree(jobs []*Job) ([]*Job, error) {
	length := len(jobs)
	j := 0
	for i := 0; i < length; i++ {
		rejobs, isTopParentNodeFlag, err := findParentJobAndValidateJob(jobs, j)
		if err != nil {
			return nil, err
		}
		if isTopParentNodeFlag {
			j++
		}
		jobs = rejobs
	}
	return jobs, nil
}

// findParentJobAndValidateJob...
func findParentJobAndValidateJob(jobs []*Job, index int) ([]*Job, bool, error) {
	childJob := jobs[index]
	// Validate job
	if err := childJob.Validate(); err != nil {
		return nil, false, err
	}
	if childJob.ParentJob == "" {
		return jobs, true, nil
	}
	for _, parentJob := range jobs {
		if parentJob.Name == childJob.Name {
			continue
		}
		if childJob.ParentJob == parentJob.Name {
			parentJob.ChildJobs = append(parentJob.ChildJobs, childJob)
			jobs = append(jobs[:index], jobs[index+1:]...)
			return jobs, false, nil
		}
		if len(parentJob.ChildJobs) > 0 {
			flag := findParentJobInChildJobs(parentJob.ChildJobs, childJob)
			if flag {
				jobs = append(jobs[:index], jobs[index+1:]...)
				return jobs, false, nil
			}
		}
	}
	return nil, false, ErrNoParent
}

func findParentJobInChildJobs(jobs []*Job, job *Job) bool {
	for _, parentJob := range jobs {
		if job.ParentJob == parentJob.Name {
			parentJob.ChildJobs = append(parentJob.ChildJobs, job)
			return true
		} else {
			if len(parentJob.ChildJobs) > 0 {
				flag := findParentJobInChildJobs(parentJob.ChildJobs, job)
				if flag {
					return true
				}
			}

		}
	}
	return false
}

// validateMemoryLimit validates a memory limit string and returns an error if invalid.
// Accepts formats like "1024", "1024MB", "1GB", "512KB", etc.
func validateMemoryLimit(limit string) error {
	if limit == "" {
		return nil // Empty limit is valid (no limit)
	}

	// Try to parse as a plain number (bytes)
	if value, err := strconv.ParseInt(limit, 10, 64); err == nil {
		if value <= 0 {
			return fmt.Errorf("memory limit must be greater than 0")
		}
		return nil
	}

	// Try to parse with units
	limit = strings.ToUpper(strings.TrimSpace(limit))

	// Extract the numeric part and unit
	var numStr string
	var unit string

	// Find where the number ends and unit begins
	i := 0
	for i < len(limit) && (limit[i] >= '0' && limit[i] <= '9' || limit[i] == '.') {
		i++
	}

	if i == 0 {
		return fmt.Errorf("invalid memory limit format: %s", limit)
	}

	numStr = limit[:i]
	unit = limit[i:]

	// Parse the numeric part
	value, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return fmt.Errorf("invalid numeric value in memory limit: %s", numStr)
	}

	if value <= 0 {
		return fmt.Errorf("memory limit must be greater than 0")
	}

	// Validate and convert unit to bytes
	var multiplier int64
	switch unit {
	case "", "B", "BYTES":
		multiplier = 1
	case "KB", "K":
		multiplier = 1024
	case "MB", "M":
		multiplier = 1024 * 1024
	case "GB", "G":
		multiplier = 1024 * 1024 * 1024
	case "TB", "T":
		multiplier = 1024 * 1024 * 1024 * 1024
	default:
		return fmt.Errorf("unsupported memory unit: %s (supported: B, KB, MB, GB, TB)", unit)
	}

	// Check for overflow
	bytes := int64(value * float64(multiplier))
	if bytes <= 0 {
		return fmt.Errorf("memory limit too large or causes overflow")
	}

	return nil
}
