package dkron

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/hashicorp/go-metrics"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"golang.org/x/net/context"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// DkronGRPCClient defines the interface that any gRPC client for
// dkron should implement.
type DkronGRPCClient interface {
	Connect(string) (*grpc.ClientConn, error)
	ExecutionDone(string, *Execution) error
	GetJob(string, string) (*Job, error)
	SetJob(*Job) error
	DeleteJob(string) (*Job, error)
	DeleteExecutions(string) (*Job, error)
	Leave(string) error
	RunJob(string) (*Job, error)
	RaftGetConfiguration(string) (*typesv1.RaftGetConfigurationResponse, error)
	RaftRemovePeerByID(string, string) error
	GetActiveExecutions(string) ([]*typesv1.Execution, error)
	GetActiveExecution(addr, key string) (*typesv1.Execution, error)
	SetExecution(execution *typesv1.Execution) error
	AgentRun(addr string, job *typesv1.Job, execution *typesv1.Execution) error
	SetUser(req *typesv1.SetUserRequest) error
	DeleteUser(username string) error
	SetNotificationSettings(settings *typesv1.NotificationSettings) error
	SetTeam(req *typesv1.SetTeamRequest) error
	DeleteTeam(name string) error
	CreateFolder(path string) error
	DeleteFolder(path string) error
	SetCredential(req *typesv1.SetCredentialRequest) error
	DeleteCredential(name string) error
	AddAuditEvent(event *typesv1.AuditEvent) error
	SetSecuritySettings(settings *typesv1.SecuritySettings) error
	SetRetentionSettings(settings *typesv1.RetentionSettings) error
}

// GRPCClient is the local implementation of the DkronGRPCClient interface.
type GRPCClient struct {
	dialOpt []grpc.DialOption
	agent   *Agent
	logger  *logrus.Entry
}

// NewGRPCClient returns a new instance of the gRPC client.
func NewGRPCClient(dialOpt grpc.DialOption, agent *Agent, logger *logrus.Entry) DkronGRPCClient {
	if dialOpt == nil {
		dialOpt = grpc.WithInsecure()
	}
	return &GRPCClient{
		dialOpt: []grpc.DialOption{
			dialOpt,
			grpc.WithBlock(),
			grpc.WithKeepaliveParams(keepalive.ClientParameters{
				Time:    5 * time.Minute,
				Timeout: 20 * time.Second,
			}),
			grpc.WithStatsHandler(otelgrpc.NewClientHandler()), // Add tracing to gRPC client
		},
		agent:  agent,
		logger: logger,
	}
}

// Connect dialing to a gRPC server
func (grpcc *GRPCClient) Connect(addr string) (*grpc.ClientConn, error) {
	// Initiate a connection with the server
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, addr, grpcc.dialOpt...)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// ExecutionDone calls the ExecutionDone gRPC method
func (grpcc *GRPCClient) ExecutionDone(addr string, execution *Execution) error {
	defer metrics.MeasureSince([]string{"grpc", "call_execution_done"}, time.Now())

	maxRetries, initialInterval, maxInterval := grpcc.retrySettings()
	target := addr
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(retryBackoff(attempt, initialInterval, maxInterval))
			if leader := grpcc.agent.Leader(); leader != "" {
				target = string(leader)
			}
		}

		lastErr = grpcc.executionDoneAttempt(target, execution)
		if lastErr == nil {
			return nil
		}
		if !isNotLeaderError(lastErr) && !isRetryableError(lastErr) {
			return lastErr
		}

		grpcc.logger.WithError(lastErr).WithFields(logrus.Fields{
			"attempt":        attempt + 1,
			"total_attempts": maxRetries + 1,
			"server_addr":    target,
		}).Warn("grpc: ExecutionDone was not committed; retrying")
	}

	return fmt.Errorf("grpc: ExecutionDone failed after %d attempts: %w", maxRetries+1, lastErr)
}

func (grpcc *GRPCClient) executionDoneAttempt(addr string, execution *Execution) error {
	var conn *grpc.ClientConn

	conn, err := grpcc.Connect(addr)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "ExecutionDone",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	d := typesv1.NewDkronClient(conn)
	edr, err := d.ExecutionDone(context.Background(), &typesv1.ExecutionDoneRequest{Execution: execution.ToProto()})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "ExecutionDone",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return err
	}
	grpcc.logger.WithFields(logrus.Fields{
		"method":      "ExecutionDone",
		"server_addr": addr,
		"from":        edr.From,
		"payload":     string(edr.Payload),
	}).Debug("grpc: Response from method")
	return nil
}

func (grpcc *GRPCClient) retrySettings() (int, time.Duration, time.Duration) {
	if grpcc.agent == nil || grpcc.agent.config == nil {
		return 0, 0, 0
	}

	return grpcc.agent.config.AgentRunMaxRetries,
		grpcc.agent.config.AgentRunRetryInitialInterval,
		grpcc.agent.config.AgentRunRetryMaxInterval
}

func retryBackoff(attempt int, initialInterval, maxInterval time.Duration) time.Duration {
	backoff := initialInterval
	for i := 1; i < attempt && backoff < maxInterval; i++ {
		backoff *= 2
	}
	if backoff > maxInterval {
		return maxInterval
	}
	return backoff
}

func isNotLeaderError(err error) bool {
	if errors.Is(err, ErrNotLeader) {
		return true
	}

	st, ok := status.FromError(err)
	return ok && strings.Contains(st.Message(), ErrNotLeader.Error())
}

// GetJob calls GetJob gRPC method in the server
func (grpcc *GRPCClient) GetJob(addr, jobName string) (*Job, error) {
	defer metrics.MeasureSince([]string{"grpc", "get_job"}, time.Now())
	var conn *grpc.ClientConn

	// Initiate a connection with the server
	conn, err := grpcc.Connect(addr)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "GetJob",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return nil, err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	gjr, err := d.GetJob(context.Background(), &typesv1.GetJobRequest{JobName: jobName})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "GetJob",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return nil, err
	}

	return NewJobFromProto(gjr.Job, grpcc.logger), nil
}

// Leave calls Leave method on the gRPC server
func (grpcc *GRPCClient) Leave(addr string) error {
	var conn *grpc.ClientConn

	// Initiate a connection with the server
	conn, err := grpcc.Connect(addr)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "Leave",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	_, err = d.Leave(context.Background(), &emptypb.Empty{})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "Leave",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return err
	}

	return nil
}

// SetJob calls the leader passing the job
func (grpcc *GRPCClient) SetJob(job *Job) error {
	var conn *grpc.ClientConn

	addr := grpcc.agent.Leader()

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "SetJob",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	_, err = d.SetJob(context.Background(), &typesv1.SetJobRequest{
		Job: job.ToProto(),
	})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "SetJob",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return err
	}
	return nil
}

// DeleteJob calls the leader passing the job name
func (grpcc *GRPCClient) DeleteJob(jobName string) (*Job, error) {
	var conn *grpc.ClientConn

	addr := grpcc.agent.Leader()

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "DeleteJob",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return nil, err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	res, err := d.DeleteJob(context.Background(), &typesv1.DeleteJobRequest{
		JobName: jobName,
	})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "DeleteJob",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return nil, err
	}

	job := NewJobFromProto(res.Job, grpcc.logger)

	return job, nil
}

// DeleteExecutions calls the leader to delete all executions for a job and reset counters
func (grpcc *GRPCClient) DeleteExecutions(jobName string) (*Job, error) {
	if jobName == "" {
		return nil, fmt.Errorf("job name cannot be empty")
	}

	var conn *grpc.ClientConn

	addr := grpcc.agent.Leader()

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "DeleteExecutions",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return nil, err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	res, err := d.DeleteExecutions(context.Background(), &typesv1.DeleteExecutionsRequest{
		JobName: jobName,
	})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "DeleteExecutions",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return nil, err
	}

	job := NewJobFromProto(res.Job, grpcc.logger)

	return job, nil
}

// RunJob calls the leader passing the job name
func (grpcc *GRPCClient) RunJob(jobName string) (*Job, error) {
	var conn *grpc.ClientConn

	addr := grpcc.agent.Leader()

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "RunJob",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return nil, err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	res, err := d.RunJob(context.Background(), &typesv1.RunJobRequest{
		JobName: jobName,
	})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "RunJob",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return nil, err
	}

	job := NewJobFromProto(res.Job, grpcc.logger)

	return job, nil
}

// RaftGetConfiguration get the current raft configuration of peers
func (grpcc *GRPCClient) RaftGetConfiguration(addr string) (*typesv1.RaftGetConfigurationResponse, error) {
	var conn *grpc.ClientConn

	// Initiate a connection with the server
	conn, err := grpcc.Connect(addr)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "RaftGetConfiguration",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return nil, err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	res, err := d.RaftGetConfiguration(context.Background(), &emptypb.Empty{})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "RaftGetConfiguration",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return nil, err
	}

	return res, nil
}

// RaftRemovePeerByID remove a raft peer
func (grpcc *GRPCClient) RaftRemovePeerByID(addr, peerID string) error {
	var conn *grpc.ClientConn

	// Initiate a connection with the server
	conn, err := grpcc.Connect(addr)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "RaftRemovePeerByID",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	_, err = d.RaftRemovePeerByID(context.Background(),
		&typesv1.RaftRemovePeerByIDRequest{Id: peerID},
	)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "RaftRemovePeerByID",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return err
	}

	return nil
}

// GetActiveExecutions returns the active executions of a server node
func (grpcc *GRPCClient) GetActiveExecutions(addr string) ([]*typesv1.Execution, error) {
	var conn *grpc.ClientConn

	// Initiate a connection with the server
	conn, err := grpcc.Connect(addr)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "GetActiveExecutions",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return nil, err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	gaer, err := d.GetActiveExecutions(context.Background(), &emptypb.Empty{})
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "GetActiveExecutions",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return nil, err
	}

	return gaer.Executions, nil
}

// GetActiveExecution returns a running execution with all its output so far, or nil if that
// server isn't running it.
func (grpcc *GRPCClient) GetActiveExecution(addr, key string) (*typesv1.Execution, error) {
	conn, err := grpcc.Connect(addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := typesv1.NewDkronClient(conn).GetActiveExecution(ctx, &typesv1.GetActiveExecutionRequest{Key: key})
	if err != nil {
		return nil, err
	}
	return res.Execution, nil
}

// SetExecution calls the leader passing the execution
func (grpcc *GRPCClient) SetExecution(execution *typesv1.Execution) error {
	var conn *grpc.ClientConn

	addr := grpcc.agent.Leader()

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "SetExecution",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	// Synchronous call
	d := typesv1.NewDkronClient(conn)
	_, err = d.SetExecution(context.Background(), execution)
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "SetExecution",
			"server_addr": addr,
		}).Error("grpc: Error calling gRPC method")
		return err
	}
	return nil
}

// AgentRun runs a job in the given agent
func (grpcc *GRPCClient) AgentRun(addr string, job *typesv1.Job, execution *typesv1.Execution) error {
	defer metrics.MeasureSince([]string{"grpc_client", "agent_run"}, time.Now())

	maxRetries := grpcc.agent.config.AgentRunMaxRetries
	initialInterval := grpcc.agent.config.AgentRunRetryInitialInterval
	maxInterval := grpcc.agent.config.AgentRunRetryMaxInterval

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			// Calculate exponential backoff, preventing overflow
			// For attempt 1: initialInterval * 1 (2^0)
			// For attempt 2: initialInterval * 2 (2^1)
			// For attempt 3: initialInterval * 4 (2^2), etc.
			backoff := initialInterval
			for i := 1; i < attempt; i++ {
				backoff *= 2
				// Cap early to prevent overflow
				if backoff > maxInterval {
					backoff = maxInterval
					break
				}
			}
			if backoff > maxInterval {
				backoff = maxInterval
			}

			grpcc.logger.WithError(lastErr).WithFields(logrus.Fields{
				"attempt":        attempt + 1,
				"total_attempts": maxRetries + 1,
				"backoff":        backoff,
				"job":            job.Name,
				"node":           addr,
			}).Warn("grpc: Retrying AgentRun after failure")

			time.Sleep(backoff)
		}

		err := grpcc.agentRunAttempt(addr, job, execution)
		if err == nil {
			// Success
			if attempt > 0 {
				grpcc.logger.WithFields(logrus.Fields{
					"attempt": attempt + 1,
					"job":     job.Name,
					"node":    addr,
				}).Info("grpc: AgentRun succeeded after retry")
			}
			return nil
		}

		lastErr = err

		// Check if error is retryable
		if !isRetryableError(err) {
			grpcc.logger.WithError(err).WithFields(logrus.Fields{
				"job":  job.Name,
				"node": addr,
			}).Error("grpc: Non-retryable error in AgentRun")
			break
		}
	}

	// All retries exhausted
	grpcc.logger.WithError(lastErr).WithFields(logrus.Fields{
		"job":            job.Name,
		"node":           addr,
		"total_attempts": maxRetries + 1,
	}).Error("grpc: AgentRun failed after all retry attempts")

	return lastErr
}

// isRetryableError determines if an error is retryable
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}

	// Try to extract gRPC status code first
	if st, ok := status.FromError(err); ok {
		code := st.Code()
		// Retry on common transient gRPC status codes
		return code == codes.Unavailable ||
			code == codes.DeadlineExceeded ||
			code == codes.ResourceExhausted ||
			code == codes.Aborted ||
			code == codes.Internal // Internal errors may be transient
	}

	// Fall back to string matching for non-gRPC errors
	errStr := err.Error()
	return strings.Contains(errStr, "transport is closing") ||
		strings.Contains(errStr, "connection refused") ||
		strings.Contains(errStr, "connection reset") ||
		strings.Contains(errStr, "broken pipe") ||
		strings.Contains(errStr, "context deadline exceeded")
}

// agentRunAttempt performs a single attempt of AgentRun
func (grpcc *GRPCClient) agentRunAttempt(addr string, job *typesv1.Job, execution *typesv1.Execution) error {
	// Only the agent gets the values, job keeps the names of the credentials
	config, secrets, err := grpcc.agent.resolveCredentials(context.Background(), job.Executor, job.ExecutorConfig)
	if err != nil {
		// Record it, or nobody would know why the job doesn't run
		execution.StartedAt = timestamppb.Now()
		execution.FinishedAt = execution.StartedAt
		execution.NodeName = grpcc.agent.config.NodeName
		execution.Output = []byte("The job didn't run: " + err.Error())
		execution.Attempt = job.Retries + 1 // it would fail again
		return grpcc.ExecutionDone(string(grpcc.agent.Leader()), NewExecutionFromProto(execution))
	}
	agentJob := job
	if len(secrets) > 0 || hasCredentials(job.ExecutorConfig) {
		agentJob = proto.Clone(job).(*typesv1.Job)
		agentJob.ExecutorConfig = config
	}

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      "AgentRun",
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	// Streaming call
	a := typesv1.NewAgentServiceClient(conn)
	stream, err := a.AgentRun(context.Background(), &typesv1.AgentRunRequest{
		Job:       agentJob,
		Execution: execution,
		Secrets:   secrets,
	})
	if err != nil {
		return err
	}

	var first bool
	var activeKey string
	defer func() {
		if activeKey != "" {
			grpcc.agent.activeExecutions.Delete(activeKey)
		}
	}()
	for {
		ars, err := stream.Recv()

		// Stream ends
		if err == io.EOF {
			addr := grpcc.agent.Leader()
			if err := grpcc.ExecutionDone(string(addr), NewExecutionFromProto(execution)); err != nil {
				return err
			}
			return nil
		}

		// Error received from the stream
		if err != nil {
			// At this point the execution status will be unknown, set the FinishedAt time and an explanatory message
			execution.FinishedAt = timestamppb.Now()
			execution.Success = false
			execution.Output = []byte(ErrBrokenStream.Error() + ": " + err.Error())

			grpcc.logger.WithError(err).Error(ErrBrokenStream)

			addr := grpcc.agent.Leader()
			if err := grpcc.ExecutionDone(string(addr), NewExecutionFromProto(execution)); err != nil {
				return err
			}
			// The remote execution has already started and its failed result was recorded.
			// Do not let the outer AgentRun retry loop dispatch the same execution again.
			return nil
		}

		// Registers an active stream
		newActiveKey := ars.Execution.Key()
		if activeKey != "" && activeKey != newActiveKey {
			grpcc.agent.activeExecutions.Delete(activeKey)
		}
		activeKey = newActiveKey
		grpcc.agent.activeExecutions.Store(activeKey, ars.Execution)
		grpcc.logger.WithField("key", activeKey).Debug("grpc: received execution stream")

		execution = ars.Execution

		// Store the received execution in the raft log and store
		if !first {
			if err := grpcc.SetExecution(ars.Execution); err != nil {
				return err
			}
			first = true

			// Notify the starting of the execution
			if err := SendPreNotifications(grpcc.agent.config, NewExecutionFromProto(execution), nil, NewJobFromProto(job, grpcc.logger), grpcc.logger); err != nil {
				grpcc.logger.WithFields(map[string]interface{}{
					"job_name": job.Name,
					"node":     grpcc.agent.config.NodeName,
				}).Error("agent: Error sending start notification")
			}
		}
	}
}

// callLeader connects to the leader to make a call.
func (grpcc *GRPCClient) callLeader(method string, call func(context.Context, typesv1.DkronClient) error) error {
	addr := grpcc.agent.Leader()

	// Initiate a connection with the server
	conn, err := grpcc.Connect(string(addr))
	if err != nil {
		grpcc.logger.WithError(err).WithFields(logrus.Fields{
			"method":      method,
			"server_addr": addr,
		}).Error("grpc: error dialing.")
		return err
	}
	defer conn.Close()

	return call(context.Background(), typesv1.NewDkronClient(conn))
}

// SetUser calls the leader to create or update the user
func (grpcc *GRPCClient) SetUser(req *typesv1.SetUserRequest) error {
	return grpcc.callLeader("SetUser", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.SetUser(ctx, req)
		return err
	})
}

// DeleteUser calls the leader to delete the user
func (grpcc *GRPCClient) DeleteUser(username string) error {
	return grpcc.callLeader("DeleteUser", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.DeleteUser(ctx, &typesv1.DeleteUserRequest{Username: username})
		return err
	})
}

// SetNotificationSettings calls the leader to store the notification settings
func (grpcc *GRPCClient) SetNotificationSettings(settings *typesv1.NotificationSettings) error {
	return grpcc.callLeader("SetNotificationSettings", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.SetNotificationSettings(ctx, settings)
		return err
	})
}

// SetTeam calls the leader to create or update the team
func (grpcc *GRPCClient) SetTeam(req *typesv1.SetTeamRequest) error {
	return grpcc.callLeader("SetTeam", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.SetTeam(ctx, req)
		return err
	})
}

// DeleteTeam calls the leader to delete the team
func (grpcc *GRPCClient) DeleteTeam(name string) error {
	return grpcc.callLeader("DeleteTeam", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.DeleteTeam(ctx, &typesv1.DeleteTeamRequest{Name: name})
		return err
	})
}

// AddAuditEvent calls the leader to record a change made by a user
func (grpcc *GRPCClient) AddAuditEvent(event *typesv1.AuditEvent) error {
	return grpcc.callLeader("AddAuditEvent", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.AddAuditEvent(ctx, event)
		return err
	})
}

// SetRetentionSettings calls the leader to store the limits of the history of jobs
func (grpcc *GRPCClient) SetRetentionSettings(settings *typesv1.RetentionSettings) error {
	return grpcc.callLeader("SetRetentionSettings", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.SetRetentionSettings(ctx, settings)
		return err
	})
}

// SetSecuritySettings calls the leader to store the security settings
func (grpcc *GRPCClient) SetSecuritySettings(settings *typesv1.SecuritySettings) error {
	return grpcc.callLeader("SetSecuritySettings", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.SetSecuritySettings(ctx, settings)
		return err
	})
}

// CreateFolder calls the leader to create the folder
func (grpcc *GRPCClient) CreateFolder(path string) error {
	return grpcc.callLeader("CreateFolder", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.CreateFolder(ctx, &typesv1.CreateFolderRequest{Path: path})
		return err
	})
}

// SetCredential calls the leader to create or update the credential
func (grpcc *GRPCClient) SetCredential(req *typesv1.SetCredentialRequest) error {
	return grpcc.callLeader("SetCredential", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.SetCredential(ctx, req)
		return err
	})
}

// DeleteCredential calls the leader to delete the credential
func (grpcc *GRPCClient) DeleteCredential(name string) error {
	return grpcc.callLeader("DeleteCredential", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.DeleteCredential(ctx, &typesv1.DeleteCredentialRequest{Name: name})
		return err
	})
}

// DeleteFolder calls the leader to delete the folder
func (grpcc *GRPCClient) DeleteFolder(path string) error {
	return grpcc.callLeader("DeleteFolder", func(ctx context.Context, d typesv1.DkronClient) error {
		_, err := d.DeleteFolder(ctx, &typesv1.DeleteFolderRequest{Path: path})
		return err
	})
}
