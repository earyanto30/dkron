package dkron

import (
	"context"
	"io"

	dkronpb "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/hashicorp/raft"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

// MessageType is the type to encode FSM commands.
type MessageType uint8

const (
	// SetJobType is the command used to store a job in the store.
	SetJobType MessageType = iota
	// DeleteJobType is the command used to delete a Job from the store.
	DeleteJobType
	// SetExecutionType is the command used to store an Execution to the store.
	SetExecutionType
	// DeleteExecutionsType is the command used to delete executions from the store.
	DeleteExecutionsType
	// ExecutionDoneType is the command to perform the logic needed once an execution
	// is done.
	ExecutionDoneType
	// SetUserType is the command used to create or update a user.
	SetUserType
	// DeleteUserType is the command used to delete a user.
	DeleteUserType
	// SetNotificationSettingsType is the command used to store the notification settings.
	SetNotificationSettingsType
	// SetTeamType is the command used to create or update a team.
	SetTeamType
	// DeleteTeamType is the command used to delete a team.
	DeleteTeamType
	// AddAuditEventType is the command used to record a change made by a user.
	AddAuditEventType
	// SetSecuritySettingsType is the command used to store the security settings.
	SetSecuritySettingsType
	// CreateFolderType is the command used to create a folder.
	CreateFolderType
	// DeleteFolderType is the command used to delete a folder.
	DeleteFolderType
	// SetCredentialType is the command used to create or update a credential.
	SetCredentialType
	// DeleteCredentialType is the command used to delete a credential.
	DeleteCredentialType
	// SetRetentionSettingsType is the command used to store the limits of the history of jobs.
	SetRetentionSettingsType
	// PruneExecutionsType is the command used to delete the executions over the limits.
	PruneExecutionsType
)

// LogApplier is the definition of a function that can apply a Raft log
type LogApplier func(buf []byte, index uint64) interface{}

// LogAppliers is a mapping of the Raft MessageType to the appropriate log
// applier
type LogAppliers map[MessageType]LogApplier

type dkronFSM struct {
	store Storage

	// proAppliers holds the set of pro only LogAppliers
	proAppliers LogAppliers
	logger      *logrus.Entry
}

// NewFSM is used to construct a new FSM with a blank state
func newFSM(store Storage, logAppliers LogAppliers, logger *logrus.Entry) *dkronFSM {
	return &dkronFSM{
		store:       store,
		proAppliers: logAppliers,
		logger:      logger,
	}
}

// Apply applies a Raft log entry to the key-value store.
func (d *dkronFSM) Apply(l *raft.Log) interface{} {
	buf := l.Data
	msgType := MessageType(buf[0])

	d.logger.WithField("command", msgType).Debug("fsm: received command")

	ctx := context.Background()

	switch msgType {
	case SetJobType:
		return d.applySetJob(ctx, buf[1:])
	case DeleteJobType:
		return d.applyDeleteJob(ctx, buf[1:])
	case DeleteExecutionsType:
		return d.applyDeleteExecutions(ctx, buf[1:])
	case ExecutionDoneType:
		return d.applyExecutionDone(ctx, buf[1:])
	case SetExecutionType:
		return d.applySetExecution(ctx, buf[1:])
	case SetUserType:
		return d.applySetUser(ctx, buf[1:])
	case DeleteUserType:
		return d.applyDeleteUser(ctx, buf[1:])
	case SetNotificationSettingsType:
		return d.applySetNotificationSettings(ctx, buf[1:])
	case SetTeamType:
		return d.applySetTeam(ctx, buf[1:])
	case DeleteTeamType:
		return d.applyDeleteTeam(ctx, buf[1:])
	case CreateFolderType:
		return d.applyCreateFolder(ctx, buf[1:])
	case DeleteFolderType:
		return d.applyDeleteFolder(ctx, buf[1:])
	case SetCredentialType:
		return d.applySetCredential(ctx, buf[1:])
	case DeleteCredentialType:
		return d.applyDeleteCredential(ctx, buf[1:])
	case AddAuditEventType:
		return d.applyAddAuditEvent(ctx, buf[1:], l.Index)
	case SetSecuritySettingsType:
		return d.applySetSecuritySettings(ctx, buf[1:])
	case SetRetentionSettingsType:
		return d.applySetRetentionSettings(ctx, buf[1:])
	case PruneExecutionsType:
		return d.applyPruneExecutions(ctx, buf[1:])
	}

	// Check enterprise only message types.
	if applier, ok := d.proAppliers[msgType]; ok {
		return applier(buf[1:], l.Index)
	}

	return nil
}

func (d *dkronFSM) applySetJob(ctx context.Context, buf []byte) interface{} {
	var pj dkronpb.Job
	if err := proto.Unmarshal(buf, &pj); err != nil {
		return err
	}
	job := NewJobFromProto(&pj, d.logger)
	if err := d.store.SetJob(ctx, job, true); err != nil {
		return err
	}
	return nil
}

func (d *dkronFSM) applyDeleteJob(ctx context.Context, buf []byte) interface{} {
	var djr dkronpb.DeleteJobRequest
	if err := proto.Unmarshal(buf, &djr); err != nil {
		return err
	}
	job, err := d.store.DeleteJob(ctx, djr.GetJobName())
	if err != nil {
		return err
	}
	return job
}

func (d *dkronFSM) applyDeleteExecutions(ctx context.Context, buf []byte) interface{} {
	var der dkronpb.DeleteExecutionsRequest
	if err := proto.Unmarshal(buf, &der); err != nil {
		return err
	}
	err := d.store.DeleteExecutions(ctx, der.GetJobName())
	if err != nil {
		return err
	}
	// Return the updated job
	job, err := d.store.GetJob(ctx, der.GetJobName(), nil)
	if err != nil {
		return err
	}
	return job
}

func (d *dkronFSM) applyExecutionDone(ctx context.Context, buf []byte) interface{} {
	var execDoneReq dkronpb.ExecutionDoneRequest
	if err := proto.Unmarshal(buf, &execDoneReq); err != nil {
		return err
	}
	execution := NewExecutionFromProto(execDoneReq.Execution)

	d.logger.WithField("execution", execution.Key()).
		WithField("output", string(execution.Output)).
		Debug("fsm: Setting execution")
	_, err := d.store.SetExecutionDone(ctx, execution)

	return err
}

func (d *dkronFSM) applySetExecution(ctx context.Context, buf []byte) interface{} {
	var pbex dkronpb.Execution
	if err := proto.Unmarshal(buf, &pbex); err != nil {
		return err
	}
	execution := NewExecutionFromProto(&pbex)
	key, err := d.store.SetExecution(ctx, execution)
	if err != nil {
		return err
	}
	return key
}

func (d *dkronFSM) applySetUser(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.SetUserRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.SetUser(ctx, &req)
}

func (d *dkronFSM) applyDeleteUser(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.DeleteUserRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.DeleteUser(ctx, req.GetUsername())
}

func (d *dkronFSM) applySetNotificationSettings(ctx context.Context, buf []byte) interface{} {
	var settings dkronpb.NotificationSettings
	if err := proto.Unmarshal(buf, &settings); err != nil {
		return err
	}
	return d.store.SetNotificationSettings(ctx, &settings)
}

func (d *dkronFSM) applySetTeam(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.SetTeamRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.SetTeam(ctx, req.GetTeam(), req.GetCreate())
}

func (d *dkronFSM) applyDeleteTeam(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.DeleteTeamRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.DeleteTeam(ctx, req.GetName())
}

func (d *dkronFSM) applyAddAuditEvent(ctx context.Context, buf []byte, index uint64) interface{} {
	var event dkronpb.AuditEvent
	if err := proto.Unmarshal(buf, &event); err != nil {
		return err
	}
	return d.store.AddAuditEvent(ctx, index, &event)
}

func (d *dkronFSM) applySetRetentionSettings(ctx context.Context, buf []byte) interface{} {
	var settings dkronpb.RetentionSettings
	if err := proto.Unmarshal(buf, &settings); err != nil {
		return err
	}
	return d.store.SetRetentionSettings(ctx, &settings)
}

func (d *dkronFSM) applyPruneExecutions(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.PruneExecutionsRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.PruneExecutions(ctx, req.Now.AsTime())
}

func (d *dkronFSM) applySetSecuritySettings(ctx context.Context, buf []byte) interface{} {
	var settings dkronpb.SecuritySettings
	if err := proto.Unmarshal(buf, &settings); err != nil {
		return err
	}
	return d.store.SetSecuritySettings(ctx, &settings)
}

func (d *dkronFSM) applyCreateFolder(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.CreateFolderRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.CreateFolder(ctx, req.GetPath())
}

func (d *dkronFSM) applyDeleteFolder(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.DeleteFolderRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.DeleteFolder(ctx, req.GetPath())
}

func (d *dkronFSM) applySetCredential(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.SetCredentialRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.SetCredential(ctx, req.GetCredential(), req.GetCreate())
}

func (d *dkronFSM) applyDeleteCredential(ctx context.Context, buf []byte) interface{} {
	var req dkronpb.DeleteCredentialRequest
	if err := proto.Unmarshal(buf, &req); err != nil {
		return err
	}
	return d.store.DeleteCredential(ctx, req.GetName())
}

// Snapshot returns a snapshot of the key-value store. We wrap
// the things we need in dkronSnapshot and then send that over to Persist.
// Persist encodes the needed data from dkronSnapshot and transport it to
// Restore where the necessary data is replicated into the finite state machine.
// This allows the consensus algorithm to truncate the replicated log.
func (d *dkronFSM) Snapshot() (raft.FSMSnapshot, error) {
	return &dkronSnapshot{store: d.store}, nil
}

// Restore stores the key-value store to a previous state.
func (d *dkronFSM) Restore(r io.ReadCloser) error {
	defer r.Close()
	return d.store.Restore(r)
}

type dkronSnapshot struct {
	store Storage
}

func (d *dkronSnapshot) Persist(sink raft.SnapshotSink) error {
	if err := d.store.Snapshot(sink); err != nil {
		_ = sink.Cancel()
		return err
	}

	// Close the sink.
	if err := sink.Close(); err != nil {
		return err
	}

	return nil
}

func (d *dkronSnapshot) Release() {}
