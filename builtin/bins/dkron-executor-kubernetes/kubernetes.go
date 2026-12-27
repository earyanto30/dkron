package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/armon/circbuf"
	"github.com/mattn/go-shellwords"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	_ "k8s.io/client-go/plugin/pkg/client/auth/oidc"
	"k8s.io/client-go/tools/clientcmd"

	dktypes "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	dkplugin "github.com/distribworks/dkron/v4/plugin"
)

const (
	// maxBufSize limits how much output we keep in memory.
	maxBufSize     = 256000
	requestTimeout = 30 * time.Second
	containerName  = "job"
	// maxLogAttempts is how many times we try to read the output of a finished container.
	maxLogAttempts = 5
)

var (
	pollInterval = 2 * time.Second
	// maxOutage is how long the API can fail before we give up on a job.
	maxOutage = 2 * time.Minute

	invalidNameChars = regexp.MustCompile(`[^a-z0-9]+`)

	// fatalReasons need a change in the job or the cluster, so waiting doesn't help.
	fatalReasons = map[string]bool{
		"ImagePullBackOff":           true,
		"InvalidImageName":           true,
		"ErrImageNeverPull":          true,
		"CreateContainerConfigError": true,
		"CreateContainerError":       true,
	}
)

// Kubernetes runs containers as Kubernetes jobs. It finds the cluster like kubectl does: in
// the file of the KUBECONFIG variable of the node, in ~/.kube/config, or in the service
// account of its own pod.
type Kubernetes struct{}

// Execute runs a Kubernetes job and waits for it to finish.
//
//	"executor": "kubernetes",
//	"executor_config": {
//	    "image": "alpine",                 // image to run
//	    "command": "echo \"Hello\"",       // command to run in the container
//	    "env": "KEY1=value1,KEY2=value2",  // environment variables of the container
//	    "context": "production",           // context of the kubeconfig file
//	    "namespace": "dkron",              // namespace of the job
//	    "cpu": "500m",                     // CPU reserved for the container, and its limit
//	    "memory": "256Mi",                 // memory reserved for the container, and its limit
//	    "timeout": "10m"                   // delete the job after this time
//	}
func (k *Kubernetes) Execute(args *dktypes.ExecuteRequest, cb dkplugin.StatusHelper) (*dktypes.ExecuteResponse, error) {
	out, err := k.ExecuteImpl(args, cb)
	resp := &dktypes.ExecuteResponse{Output: out}
	if err != nil {
		resp.Error = "kubernetes: " + err.Error()
	}
	return resp, nil
}

// ExecuteImpl runs the job and returns its output.
func (k *Kubernetes) ExecuteImpl(args *dktypes.ExecuteRequest, cb dkplugin.StatusHelper) ([]byte, error) {
	timeout, err := parseTimeout(args.Config["timeout"])
	if err != nil {
		return nil, err
	}
	job, err := buildJob(args, timeout)
	if err != nil {
		return nil, err
	}

	config := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{CurrentContext: args.Config["context"]})
	restConfig, err := config.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("can't load the configuration of the cluster: %w", err)
	}
	namespace := args.Config["namespace"]
	if namespace == "" {
		if namespace, _, err = config.Namespace(); err != nil {
			return nil, err
		}
	}
	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	output, err := circbuf.NewBuffer(maxBufSize)
	if err != nil {
		return nil, err
	}
	r := &run{client: client, namespace: namespace, name: job.Name, out: &reportingWriter{buffer: output, cb: cb}}

	createCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	_, err = client.BatchV1().Jobs(namespace).Create(createCtx, job, metav1.CreateOptions{})
	cancel()
	if err != nil {
		// Without an answer we don't know if it was created
		_ = r.delete()
		return nil, fmt.Errorf("can't create the job: %w", err)
	}

	err = r.wait(ctx)
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("timeout of %s exceeded", timeout)
		if r.waiting != "" {
			err = fmt.Errorf("%w while waiting for the container to start: %s", err, r.waiting)
		}
	}
	if deleteErr := r.delete(); deleteErr != nil {
		if err != nil {
			return output.Bytes(), fmt.Errorf("%w, and job %s/%s may still be running: %v", err, namespace, job.Name, deleteErr)
		}
		// The job has finished, Kubernetes deletes it after its TTL
		_, _ = fmt.Fprintf(r.out, "\ndkron: can't delete job %s/%s: %v\n", namespace, job.Name, deleteErr)
	}
	return output.Bytes(), err
}

func parseTimeout(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	timeout, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid timeout: %w", err)
	}
	if timeout <= 0 {
		return 0, errors.New("timeout must be positive")
	}
	return timeout, nil
}

func buildJob(args *dktypes.ExecuteRequest, timeout time.Duration) (*batchv1.Job, error) {
	image := args.Config["image"]
	if image == "" {
		return nil, errors.New("image is required")
	}

	parser := shellwords.NewParser()
	command, err := parser.Parse(args.Config["command"])
	if err != nil {
		return nil, fmt.Errorf("invalid command: %w", err)
	}
	// The parser stops at shell operators, which would silently cut the command
	if parser.Position >= 0 {
		return nil, errors.New(`command can't use shell operators, wrap it in sh -c "..."`)
	}

	env := []corev1.EnvVar{{Name: "ENV_JOB_NAME", Value: args.JobName}}
	for _, item := range strings.Split(args.Config["env"], ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		name, value, ok := strings.Cut(item, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("env %q must have the format KEY=value", item)
		}
		// Kubernetes would replace $(NAME) with the value of other variables
		env = append(env, corev1.EnvVar{Name: name, Value: strings.ReplaceAll(value, "$(", "$$(")})
	}
	for i := range command {
		command[i] = strings.ReplaceAll(command[i], "$(", "$$(")
	}

	resources := corev1.ResourceList{}
	for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
		value := args.Config[string(name)]
		if value == "" {
			continue
		}
		quantity, err := resource.ParseQuantity(value)
		if err != nil {
			return nil, fmt.Errorf("invalid %s %q: %w", name, value, err)
		}
		resources[name] = quantity
	}

	name, err := kubernetesName(args.JobName)
	if err != nil {
		return nil, err
	}
	// Dkron does the retries
	backoffLimit := int32(0)
	// The jobs of an agent that stopped are deleted after this time
	ttl := int32(3600)
	automountToken := false
	meta := metav1.ObjectMeta{
		Name:        name,
		Labels:      map[string]string{"app.kubernetes.io/managed-by": "dkron"},
		Annotations: map[string]string{"dkron.io/job": args.JobName},
	}
	job := &batchv1.Job{
		ObjectMeta: meta,
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoffLimit,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: meta.Labels, Annotations: meta.Annotations},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					AutomountServiceAccountToken: &automountToken,
					Containers: []corev1.Container{{
						Name:      containerName,
						Image:     image,
						Args:      command,
						Env:       env,
						Resources: corev1.ResourceRequirements{Requests: resources, Limits: resources},
					}},
				},
			},
		},
	}
	if timeout > 0 {
		// We delete the job at the timeout, this is for when the agent stops before
		deadline := int64(timeout.Seconds()) + 60
		job.Spec.ActiveDeadlineSeconds = &deadline
	}
	return job, nil
}

// kubernetesName returns a unique name that is valid for jobs and for the labels of their pods.
func kubernetesName(jobName string) (string, error) {
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	name := invalidNameChars.ReplaceAllString(strings.ToLower(jobName), "-")
	name = strings.Trim("dkron-"+name[:min(len(name), 40)], "-")
	return name + "-" + hex.EncodeToString(suffix), nil
}

// run follows a Kubernetes job.
type run struct {
	client    kubernetes.Interface
	namespace string
	name      string
	out       io.Writer

	waiting     string // why the container didn't start yet
	logBytes    int64  // output already read
	logAttempts int
}

func (r *run) wait(ctx context.Context) error {
	lastAnswer := time.Now()
	for {
		done, err := r.poll(ctx)
		if done {
			return err
		}
		if err == nil {
			lastAnswer = time.Now()
		} else if time.Since(lastAnswer) > maxOutage {
			return fmt.Errorf("lost the connection with the cluster: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// poll returns true when the job has finished, with an error if it failed. Without it,
// the error is of the API.
func (r *run) poll(ctx context.Context) (bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	pods, err := r.client.CoreV1().Pods(r.namespace).List(reqCtx, metav1.ListOptions{LabelSelector: "job-name=" + r.name})
	if err != nil {
		return apierrors.IsForbidden(err), err
	}
	if len(pods.Items) == 0 {
		return r.pollJob(reqCtx)
	}

	pod := &pods.Items[0]
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != containerName {
			continue
		}
		switch state := status.State; {
		case state.Terminated != nil:
			r.waiting = ""
			if err := r.readLogs(ctx, pod.Name, false); err != nil {
				if r.logAttempts++; r.logAttempts < maxLogAttempts {
					return false, err
				}
				_, _ = fmt.Fprintf(r.out, "\ndkron: can't read all the output: %v\n", err)
			}
			if state.Terminated.ExitCode != 0 {
				return true, fmt.Errorf("container failed: exit code %d (%s)", state.Terminated.ExitCode,
					strings.TrimSpace(state.Terminated.Reason+" "+state.Terminated.Message))
			}
			return true, nil
		case state.Running != nil:
			r.waiting = ""
			// It returns when the container ends, or earlier if the connection is lost
			return false, r.readLogs(ctx, pod.Name, true)
		case state.Waiting != nil:
			r.waiting = strings.TrimSpace(state.Waiting.Reason + " " + state.Waiting.Message)
			if fatalReasons[state.Waiting.Reason] {
				return true, fmt.Errorf("can't start the container: %s", r.waiting)
			}
		}
	}
	if pod.Status.Phase == corev1.PodFailed {
		return true, fmt.Errorf("pod failed: %s", strings.TrimSpace(pod.Status.Reason+" "+pod.Status.Message))
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			r.waiting = strings.TrimSpace(condition.Reason + " " + condition.Message)
		}
	}
	return false, nil
}

// pollJob finds out why a job has no pods.
func (r *run) pollJob(ctx context.Context) (bool, error) {
	job, err := r.client.BatchV1().Jobs(r.namespace).Get(ctx, r.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, errors.New("the job was deleted from the cluster")
	}
	if err != nil {
		return apierrors.IsForbidden(err), err
	}
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			return true, fmt.Errorf("job failed: %s %s", condition.Reason, condition.Message)
		}
	}
	r.waiting = "the cluster didn't create the pod, see kubectl describe job"
	return false, nil
}

// readLogs writes the output that wasn't read yet.
func (r *run) readLogs(ctx context.Context, pod string, follow bool) error {
	stream, err := r.client.CoreV1().Pods(r.namespace).
		GetLogs(pod, &corev1.PodLogOptions{Container: containerName, Follow: follow}).Stream(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	// shortcut: assumes the log starts at the same place, output is lost if Kubernetes rotates
	// it (10 MB by default) while we reconnect. Use timestamps if that matters.
	if _, err := io.CopyN(io.Discard, stream, r.logBytes); err != nil {
		if err == io.EOF {
			return nil
		}
		return err
	}
	n, err := io.Copy(r.out, stream)
	r.logBytes += n
	return err
}

// delete removes the job and its pod, which stops the container.
func (r *run) delete() error {
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	propagation := metav1.DeletePropagationBackground
	err := r.client.BatchV1().Jobs(r.namespace).Delete(ctx, r.name, metav1.DeleteOptions{PropagationPolicy: &propagation})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// reportingWriter keeps the output and streams it to the server.
type reportingWriter struct {
	buffer *circbuf.Buffer
	cb     dkplugin.StatusHelper
}

func (w *reportingWriter) Write(data []byte) (int, error) {
	// A failed progress update must not stop the job
	_, _ = w.cb.Update(data, false)
	return w.buffer.Write(data)
}
