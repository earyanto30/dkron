package dkron

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/distribworks/dkron/v4/plugin"
	"github.com/hashicorp/go-metrics"
	"github.com/hashicorp/raft"
	"github.com/hashicorp/serf/serf"
	"github.com/sirupsen/logrus"
	"github.com/tidwall/buntdb"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"golang.org/x/net/context"
	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

var (
	// ErrExecutionDoneForDeletedJob is returned when an execution done
	// is received for a non existent job.
	ErrExecutionDoneForDeletedJob = errors.New("grpc: Received execution done for a deleted job")
	// ErrRPCDialing is returned on dialing fail.
	ErrRPCDialing = errors.New("grpc: Error dialing, verify the network connection to the server")
	// ErrNotLeader is the error returned when the operation need the node to be the leader,
	// but the current node is not the leader.
	ErrNotLeader = errors.New("grpc: Error, server is not leader, this operation should be run on the leader")
	// ErrBrokenStream is the error that indicates a sudden disconnection of the agent streaming an execution
	ErrBrokenStream = errors.New("grpc: Error on execution streaming, agent connection was abruptly terminated")
)

// DkronGRPCServer defines the basics that a gRPC server should implement.
type DkronGRPCServer interface {
	typesv1.DkronServer
	Serve(net.Listener) error
}

// GRPCServer is the local implementation of the gRPC server interface.
type GRPCServer struct {
	typesv1.DkronServer
	agent              *Agent
	logger             *logrus.Entry
	executionDoneGroup singleflight.Group
}

// NewGRPCServer creates and returns an instance of a DkronGRPCServer implementation
func NewGRPCServer(agent *Agent, logger *logrus.Entry) DkronGRPCServer {
	return &GRPCServer{
		agent:  agent,
		logger: logger,
	}
}

// Serve creates and start a new gRPC dkron server
func (grpcs *GRPCServer) Serve(lis net.Listener) error {
	serverOpts := grpc.StatsHandler(otelgrpc.NewServerHandler()) // Add otel support
	grpcServer := grpc.NewServer(serverOpts)
	typesv1.RegisterDkronServer(grpcServer, grpcs)

	as := NewAgentServer(grpcs.agent, grpcs.logger)
	typesv1.RegisterAgentServiceServer(grpcServer, as)
	go grpcServer.Serve(lis)

	return nil
}

// Encode is used to encode a Protoc object with type prefix
func Encode(t MessageType, msg interface{}) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte(uint8(t))
	m, err := proto.Marshal(msg.(proto.Message))
	if err != nil {
		return nil, err
	}
	_, err = buf.Write(m)
	return buf.Bytes(), err
}

// SetJob broadcast a state change to the cluster members that will store the job.
// Then restart the scheduler
// This only works on the leader
func (grpcs *GRPCServer) SetJob(ctx context.Context, setJobReq *typesv1.SetJobRequest) (*typesv1.SetJobResponse, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_job"}, time.Now())
	grpcs.logger.WithFields(logrus.Fields{
		"job": setJobReq.Job.Name,
	}).Debug("grpc: Received SetJob")

	if err := grpcs.agent.applySetJob(setJobReq.Job); err != nil {
		return nil, err
	}

	// If everything is ok, add the job to the scheduler
	job := NewJobFromProto(setJobReq.Job, grpcs.logger)
	job.Agent = grpcs.agent
	if err := grpcs.agent.sched.AddJob(job); err != nil {
		return nil, err
	}

	return &typesv1.SetJobResponse{}, nil
}

// DeleteJob broadcast a state change to the cluster members that will delete the job.
// This only works on the leader
func (grpcs *GRPCServer) DeleteJob(ctx context.Context, delJobReq *typesv1.DeleteJobRequest) (*typesv1.DeleteJobResponse, error) {
	defer metrics.MeasureSince([]string{"grpc", "delete_job"}, time.Now())
	grpcs.logger.WithField("job", delJobReq.GetJobName()).Debug("grpc: Received DeleteJob")

	cmd, err := Encode(DeleteJobType, delJobReq)
	if err != nil {
		return nil, err
	}
	af := grpcs.agent.raft.Apply(cmd, raftTimeout)
	if err := af.Error(); err != nil {
		return nil, err
	}
	res := af.Response()
	job, ok := res.(*Job)
	if !ok {
		return nil, fmt.Errorf("grpc: Error wrong response from apply in DeleteJob: %v", res)
	}
	jpb := job.ToProto()

	// If everything is ok, remove the job
	grpcs.agent.sched.RemoveJob(job.Name)
	if job.Ephemeral {
		grpcs.logger.WithField("job", job.Name).Info("grpc: Done deleting ephemeral job")
	}

	return &typesv1.DeleteJobResponse{Job: jpb}, nil
}

// DeleteExecutions removes all executions for a job and resets counters
func (grpcs *GRPCServer) DeleteExecutions(ctx context.Context, delExecReq *typesv1.DeleteExecutionsRequest) (*typesv1.DeleteExecutionsResponse, error) {
	defer metrics.MeasureSince([]string{"grpc", "delete_executions"}, time.Now())
	grpcs.logger.WithField("job", delExecReq.GetJobName()).Debug("grpc: Received DeleteExecutions")

	cmd, err := Encode(DeleteExecutionsType, delExecReq)
	if err != nil {
		return nil, err
	}
	af := grpcs.agent.raft.Apply(cmd, raftTimeout)
	if err := af.Error(); err != nil {
		return nil, err
	}
	res := af.Response()
	job, ok := res.(*Job)
	if !ok {
		return nil, fmt.Errorf("grpc: Error wrong response from apply in DeleteExecutions: %v", res)
	}
	jpb := job.ToProto()

	return &typesv1.DeleteExecutionsResponse{Job: jpb}, nil
}

// GetJob loads the job from the datastore
func (grpcs *GRPCServer) GetJob(ctx context.Context, getJobReq *typesv1.GetJobRequest) (*typesv1.GetJobResponse, error) {
	defer metrics.MeasureSince([]string{"grpc", "get_job"}, time.Now())
	grpcs.logger.WithField("job", getJobReq.JobName).Debug("grpc: Received GetJob")

	j, err := grpcs.agent.Store.GetJob(ctx, getJobReq.JobName, nil)
	if err != nil {
		return nil, err
	}

	gjr := &typesv1.GetJobResponse{
		Job: &typesv1.Job{},
	}

	// Copy the data structure
	gjr.Job.Name = j.Name
	gjr.Job.Executor = j.Executor
	gjr.Job.ExecutorConfig = j.ExecutorConfig

	return gjr, nil
}

// ExecutionDone saves the execution to the store
func (grpcs *GRPCServer) ExecutionDone(ctx context.Context, execDoneReq *typesv1.ExecutionDoneRequest) (*typesv1.ExecutionDoneResponse, error) {
	defer metrics.MeasureSince([]string{"grpc", "execution_done"}, time.Now())
	grpcs.logger.WithFields(logrus.Fields{
		"group": execDoneReq.Execution.Group,
		"job":   execDoneReq.Execution.JobName,
		"from":  execDoneReq.Execution.NodeName,
	}).Debug("grpc: Received execution done")

	// Get the leader address and compare with the current node address.
	// Forward the request to the leader in case current node is not the leader.
	if !grpcs.agent.IsLeader() {
		addr := grpcs.agent.Leader()
		if err := grpcs.agent.GRPCClient.ExecutionDone(string(addr), NewExecutionFromProto(execDoneReq.Execution)); err != nil {
			if isNotLeaderError(err) || isRetryableError(err) {
				return nil, status.Errorf(codes.Unavailable, "grpc: failed forwarding ExecutionDone to leader %q: %v", addr, err)
			}
			return nil, fmt.Errorf("grpc: failed forwarding ExecutionDone to leader %q: %w", addr, err)
		}

		return &typesv1.ExecutionDoneResponse{
			From:    string(addr),
			Payload: []byte("forwarded"),
		}, nil
	}

	execution := NewExecutionFromProto(execDoneReq.Execution)
	result, err, _ := grpcs.executionDoneGroup.Do(execution.JobName+":"+execution.Key(), func() (interface{}, error) {
		return grpcs.completeExecution(ctx, execDoneReq)
	})
	if err != nil {
		return nil, err
	}

	return result.(*typesv1.ExecutionDoneResponse), nil
}

func (grpcs *GRPCServer) completeExecution(ctx context.Context, execDoneReq *typesv1.ExecutionDoneRequest) (*typesv1.ExecutionDoneResponse, error) {
	execution := NewExecutionFromProto(execDoneReq.Execution)
	storedExecution, err := grpcs.agent.Store.GetExecution(ctx, execution.JobName, execution.Key())
	if err == nil && !storedExecution.FinishedAt.IsZero() && !execution.FinishedAt.After(storedExecution.FinishedAt) {
		grpcs.logger.WithFields(logrus.Fields{
			"execution": execution.Key(),
			"job":       execution.JobName,
		}).Debug("grpc: ExecutionDone already committed")
		return &typesv1.ExecutionDoneResponse{
			From:    grpcs.agent.config.NodeName,
			Payload: []byte("duplicate"),
		}, nil
	}
	if err != nil && !errors.Is(err, buntdb.ErrNotFound) {
		return nil, err
	}

	// This is the leader at this point, so process the execution, encode the value and apply the log to the cluster.
	// Get the defined output types for the job, and call them
	job, err := grpcs.agent.Store.GetJob(ctx, execDoneReq.Execution.JobName, nil)
	if err != nil {
		return nil, err
	}

	pbex := execDoneReq.Execution
	for k, v := range job.Processors {
		grpcs.logger.WithField("plugin", k).Info("grpc: Processing execution with plugin")
		if processor, ok := grpcs.agent.ProcessorPlugins[k]; ok {
			v["reporting_node"] = grpcs.agent.config.NodeName
			pbex = processor.Process(&plugin.ProcessorArgs{Execution: pbex, Config: v})
		} else {
			grpcs.logger.WithField("plugin", k).Error("grpc: Specified plugin not found")
		}
	}

	execDoneReq.Execution = pbex
	cmd, err := Encode(ExecutionDoneType, execDoneReq)
	if err != nil {
		return nil, err
	}
	af := grpcs.agent.raft.Apply(cmd, raftTimeout)
	if err := af.Error(); err != nil {
		return nil, err
	}

	// Retrieve the fresh, updated job from the store to work on stored values
	job, err = grpcs.agent.Store.GetJob(ctx, job.Name, nil)
	if err != nil {
		grpcs.logger.WithError(err).WithField("job", execDoneReq.Execution.JobName).Error("grpc: Error retrieving job from store")
		return nil, err
	}

	// If the execution failed, retry it until retries limit (default: don't retry)
	execution = NewExecutionFromProto(pbex)
	if !execution.Success &&
		uint(execution.Attempt) < job.Retries+1 {
		// Increment the attempt counter
		execution.Attempt++

		// Keep all execution properties intact except the last output
		execution.Output = ""

		eb := execution.CalculateExponentialBackoff()
		grpcs.logger.WithFields(logrus.Fields{
			"attempt":   execution.Attempt,
			"execution": execution,
			"backoff":   eb,
		}).Debug("grpc: Retrying execution")

		time.Sleep(eb)

		if _, err := grpcs.agent.Run(ctx, job.Name, execution); err != nil {
			return nil, err
		}

		return &typesv1.ExecutionDoneResponse{
			From:    grpcs.agent.config.NodeName,
			Payload: []byte("retry"),
		}, nil
	}

	exg, err := grpcs.agent.Store.GetExecutionGroup(ctx, execution, &ExecutionOptions{
		Timezone: job.GetTimeLocation(),
	})
	if err != nil {
		grpcs.logger.WithError(err).WithField("group", execution.Group).Error("grpc: Error getting execution group.")
		return nil, err
	}

	// Notifications can be slow or fail, that must not affect the result or the dependent jobs
	go func() {
		if err := grpcs.agent.sendPostNotifications(execution, exg, job); err != nil {
			grpcs.logger.WithError(err).WithField("job", execution.JobName).Error("grpc: Error sending notifications")
		}
	}()

	// Jobs that have dependent jobs are a bit more expensive because we need to call the Status() method for every execution.
	// Check first if there's dependent jobs and then check for the job status to begin execution dependent jobs on success.
	if len(job.DependentJobs) > 0 && job.Status == StatusSuccess {
		for _, djn := range job.DependentJobs {
			dj, err := grpcs.agent.Store.GetJob(ctx, djn, nil)
			if err != nil {
				return nil, err
			}
			dj.Agent = grpcs.agent
			grpcs.logger.WithField("job", djn).Debug("grpc: Running dependent job")
			dj.Run()
		}
	}

	if job.Ephemeral && job.Status == StatusSuccess {
		if _, err := grpcs.DeleteJob(ctx, &typesv1.DeleteJobRequest{JobName: job.Name}); err != nil {
			return nil, err
		}
		return &typesv1.ExecutionDoneResponse{
			From:    grpcs.agent.config.NodeName,
			Payload: []byte("deleted"),
		}, nil
	}

	return &typesv1.ExecutionDoneResponse{
		From:    grpcs.agent.config.NodeName,
		Payload: []byte("saved"),
	}, nil
}

// Leave calls the Stop method, stopping everything in the server
func (grpcs *GRPCServer) Leave(ctx context.Context, in *emptypb.Empty) (*emptypb.Empty, error) {
	return in, grpcs.agent.Stop()
}

// RunJob runs a job in the cluster
func (grpcs *GRPCServer) RunJob(ctx context.Context, req *typesv1.RunJobRequest) (*typesv1.RunJobResponse, error) {
	ex := NewExecution(req.JobName)
	job, err := grpcs.agent.Run(ctx, req.JobName, ex)
	if err != nil {
		return nil, err
	}
	jpb := job.ToProto()

	return &typesv1.RunJobResponse{Job: jpb}, nil
}

// ToggleJob toggle the enablement of a job
func (grpcs *GRPCServer) ToggleJob(ctx context.Context, getJobReq *typesv1.ToggleJobRequest) (*typesv1.ToggleJobResponse, error) {
	return nil, nil
}

// RaftGetConfiguration get raft config
func (grpcs *GRPCServer) RaftGetConfiguration(ctx context.Context, in *emptypb.Empty) (*typesv1.RaftGetConfigurationResponse, error) {
	// We can't fetch the leader and the configuration atomically with
	// the current Raft API.
	future := grpcs.agent.raft.GetConfiguration()
	if err := future.Error(); err != nil {
		return nil, err
	}

	// Index the information about the servers.
	serverMap := make(map[raft.ServerAddress]serf.Member)
	for _, member := range grpcs.agent.serf.Members() {
		valid, parts := isServer(member)
		if !valid {
			continue
		}

		addr := (&net.TCPAddr{IP: member.Addr, Port: parts.Port}).String()
		serverMap[raft.ServerAddress(addr)] = member
	}

	// Fill out the reply.
	_, leaderID := grpcs.agent.raft.LeaderWithID()
	reply := &typesv1.RaftGetConfigurationResponse{}
	reply.Index = future.Index()
	for _, server := range future.Configuration().Servers {
		node := "(unknown)"
		raftProtocolVersion := "unknown"
		if member, ok := serverMap[server.Address]; ok {
			node = member.Name
			if raftVsn, ok := member.Tags["raft_vsn"]; ok {
				raftProtocolVersion = raftVsn
			}
		}

		entry := &typesv1.RaftServer{
			Id:           string(server.ID),
			Node:         node,
			Address:      string(server.Address),
			Leader:       server.ID == leaderID,
			Voter:        server.Suffrage == raft.Voter,
			RaftProtocol: raftProtocolVersion,
		}
		reply.Servers = append(reply.Servers, entry)
	}
	return reply, nil
}

// RaftRemovePeerByID is used to kick a stale peer (one that is in the Raft
// quorum but no longer known to Serf or the catalog) by address in the form of
// "IP:port". The reply argument is not used, but is required to fulfill the RPC
// interface.
func (grpcs *GRPCServer) RaftRemovePeerByID(ctx context.Context, in *typesv1.RaftRemovePeerByIDRequest) (*emptypb.Empty, error) {
	// Since this is an operation designed for humans to use, we will return
	// an error if the supplied id isn't among the peers since it's
	// likely they screwed up.
	{
		future := grpcs.agent.raft.GetConfiguration()
		if err := future.Error(); err != nil {
			return nil, err
		}
		for _, s := range future.Configuration().Servers {
			if s.ID == raft.ServerID(in.Id) {
				goto REMOVE
			}
		}
		return nil, fmt.Errorf("id %q was not found in the Raft configuration", in.Id)
	}

REMOVE:
	// The Raft library itself will prevent various forms of foot-shooting,
	// like making a configuration with no voters. Some consideration was
	// given here to adding more checks, but it was decided to make this as
	// low-level and direct as possible. We've got ACL coverage to lock this
	// down, and if you are an operator, it's assumed you know what you are
	// doing if you are calling this. If you remove a peer that's known to
	// Serf, for example, it will come back when the leader does a reconcile
	// pass.
	future := grpcs.agent.raft.RemoveServer(raft.ServerID(in.Id), 0, 0)
	if err := future.Error(); err != nil {
		grpcs.logger.WithError(err).WithField("peer", in.Id).Warn("failed to remove Raft peer")
		return nil, err
	}

	grpcs.logger.WithField("peer", in.Id).Warn("removed Raft peer")
	return new(emptypb.Empty), nil
}

// GetActiveExecutions returns the active executions on the server node
func (grpcs *GRPCServer) GetActiveExecutions(ctx context.Context, in *emptypb.Empty) (*typesv1.GetActiveExecutionsResponse, error) {
	defer metrics.MeasureSince([]string{"grpc", "agent_run"}, time.Now())

	var executions []*typesv1.Execution
	grpcs.agent.activeExecutions.Range(func(k, v interface{}) bool {
		e := v.(*typesv1.Execution)
		if size := len(e.Output); size > maxActiveOutput {
			e = proto.Clone(e).(*typesv1.Execution)
			e.Output = e.Output[size-maxActiveOutput:]
		}
		executions = append(executions, e)
		return true
	})

	return &typesv1.GetActiveExecutionsResponse{
		Executions: executions,
	}, nil
}

// maxActiveOutput keeps the list of running executions under the size limit of gRPC messages.
const maxActiveOutput = 1000

// GetActiveExecution returns a running execution with all its output so far.
func (grpcs *GRPCServer) GetActiveExecution(ctx context.Context, req *typesv1.GetActiveExecutionRequest) (*typesv1.GetActiveExecutionResponse, error) {
	res := &typesv1.GetActiveExecutionResponse{}
	if e, ok := grpcs.agent.activeExecutions.Load(req.Key); ok {
		res.Execution = e.(*typesv1.Execution)
	}
	return res, nil
}

// SetExecution broadcast a state change to the cluster members that will store the execution.
// This only works on the leader
func (grpcs *GRPCServer) SetExecution(ctx context.Context, execution *typesv1.Execution) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_execution"}, time.Now())
	grpcs.logger.WithFields(logrus.Fields{
		"execution": execution.Key(),
	}).Debug("grpc: Received SetExecution")

	if err := grpcs.agent.applySetExecution(execution); err != nil {
		return nil, err
	}

	return new(emptypb.Empty), nil
}

// SetUser creates or updates a user in the cluster.
// This only works on the leader
func (grpcs *GRPCServer) SetUser(ctx context.Context, req *typesv1.SetUserRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_user"}, time.Now())
	if err := grpcs.agent.applyCommand(SetUserType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// DeleteUser deletes a user from the cluster.
// This only works on the leader
func (grpcs *GRPCServer) DeleteUser(ctx context.Context, req *typesv1.DeleteUserRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "delete_user"}, time.Now())
	if err := grpcs.agent.applyCommand(DeleteUserType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// SetNotificationSettings stores the notification settings in the cluster.
// This only works on the leader
func (grpcs *GRPCServer) SetNotificationSettings(ctx context.Context, settings *typesv1.NotificationSettings) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_notification_settings"}, time.Now())
	if err := grpcs.agent.applyCommand(SetNotificationSettingsType, settings); err != nil {
		return nil, err
	}
	return new(emptypb.Empty), nil
}

// SetTeam creates or updates a team in the cluster.
// This only works on the leader
func (grpcs *GRPCServer) SetTeam(ctx context.Context, req *typesv1.SetTeamRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_team"}, time.Now())
	if err := grpcs.agent.applyCommand(SetTeamType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// DeleteTeam deletes a team from the cluster.
// This only works on the leader
func (grpcs *GRPCServer) DeleteTeam(ctx context.Context, req *typesv1.DeleteTeamRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "delete_team"}, time.Now())
	if err := grpcs.agent.applyCommand(DeleteTeamType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// AddAuditEvent records a change made by a user.
// This only works on the leader
func (grpcs *GRPCServer) AddAuditEvent(ctx context.Context, event *typesv1.AuditEvent) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "add_audit_event"}, time.Now())
	if err := grpcs.agent.applyCommand(AddAuditEventType, event); err != nil {
		return nil, err
	}
	return new(emptypb.Empty), nil
}

// SetRetentionSettings stores the limits of the history of jobs, and applies them.
// This only works on the leader
func (grpcs *GRPCServer) SetRetentionSettings(ctx context.Context, settings *typesv1.RetentionSettings) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_retention_settings"}, time.Now())
	if err := grpcs.agent.applyCommand(SetRetentionSettingsType, settings); err != nil {
		return nil, err
	}
	if err := grpcs.agent.pruneExecutions(); err != nil {
		return nil, err
	}
	return new(emptypb.Empty), nil
}

// SetSecuritySettings stores the security settings in the cluster.
// This only works on the leader
func (grpcs *GRPCServer) SetSecuritySettings(ctx context.Context, settings *typesv1.SecuritySettings) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_security_settings"}, time.Now())
	if err := grpcs.agent.applyCommand(SetSecuritySettingsType, settings); err != nil {
		return nil, err
	}
	return new(emptypb.Empty), nil
}

// CreateFolder creates a folder in the cluster.
// This only works on the leader
func (grpcs *GRPCServer) CreateFolder(ctx context.Context, req *typesv1.CreateFolderRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "create_folder"}, time.Now())
	if err := grpcs.agent.applyCommand(CreateFolderType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// SetCredential creates or updates a credential in the cluster.
func (grpcs *GRPCServer) SetCredential(ctx context.Context, req *typesv1.SetCredentialRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "set_credential"}, time.Now())
	if err := grpcs.agent.applyCommand(SetCredentialType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// DeleteCredential deletes a credential from the cluster.
func (grpcs *GRPCServer) DeleteCredential(ctx context.Context, req *typesv1.DeleteCredentialRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "delete_credential"}, time.Now())
	if err := grpcs.agent.applyCommand(DeleteCredentialType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}

// DeleteFolder deletes a folder from the cluster.
// This only works on the leader
func (grpcs *GRPCServer) DeleteFolder(ctx context.Context, req *typesv1.DeleteFolderRequest) (*emptypb.Empty, error) {
	defer metrics.MeasureSince([]string{"grpc", "delete_folder"}, time.Now())
	if err := grpcs.agent.applyCommand(DeleteFolderType, req); err != nil {
		return nil, userStatusError(err)
	}
	return new(emptypb.Empty), nil
}
