package dkron

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/expvar"
	"github.com/gin-gonic/gin"
	"github.com/hashicorp/go-uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/sirupsen/logrus"
	"github.com/tidwall/buntdb"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"google.golang.org/grpc/status"
)

const (
	pretty        = "pretty"
	apiPathPrefix = "v1"
)

var (
	promHandler     http.Handler
	promHandlerOnce sync.Once
)

// Transport is the interface that wraps the ServeHTTP method.
type Transport interface {
	ServeHTTP()
}

// HTTPTransport stores pointers to an agent and a gin Engine.
type HTTPTransport struct {
	Engine *gin.Engine

	agent  *Agent
	logger *logrus.Entry
	logins loginLimiter
}

// NewTransport creates an HTTPTransport with a bound agent.
func NewTransport(a *Agent, log *logrus.Entry) *HTTPTransport {
	return &HTTPTransport{
		agent:  a,
		logger: log,
	}
}

func (h *HTTPTransport) ServeHTTP() {
	h.Engine = gin.Default()
	// By default gin trusts any X-Forwarded-For header, which would hide the real client
	if err := h.Engine.SetTrustedProxies(h.agent.config.TrustedProxies); err != nil {
		h.logger.WithError(err).Fatal("api: Invalid trusted-proxies")
	}
	useCORS(h.Engine)

	rootPath := h.Engine.Group("/")

	// Skip tracing on auxiliary endpoints
	filter := func(c *gin.Context) bool {
		return !(strings.Contains(c.FullPath(), "metrics") || strings.Contains(c.FullPath(), "health") || strings.Contains(c.FullPath(), "ui"))
	}
	rootPath.Use(otelgin.Middleware("dkron-api", otelgin.WithGinFilter(filter))) // Adds OpenTelemetry tracing to HTTP API
	rootPath.Use(h.MetaMiddleware())

	h.APIRoutes(rootPath)
	if h.agent.config.UI {
		h.UI(rootPath, h.agent.config.Auth)
	}

	h.logger.WithFields(logrus.Fields{
		"address": h.agent.config.HTTPAddr,
	}).Info("api: Running HTTP server")

	go func() {
		if err := h.Engine.Run(h.agent.config.HTTPAddr); err != nil {
			h.logger.WithError(err).Error("api: Error starting HTTP server")
		}
	}()
}

func useCORS(engine *gin.Engine) {
	config := cors.DefaultConfig()
	config.AllowAllOrigins = true
	config.AllowMethods = []string{"*"}
	config.AllowHeaders = []string{"*"}
	config.ExposeHeaders = []string{"*"}
	engine.Use(cors.New(config))
}

// APIRoutes registers the api routes on the gin RouterGroup.
func (h *HTTPTransport) APIRoutes(r *gin.RouterGroup, middleware ...gin.HandlerFunc) {
	if h.agent.config.Auth {
		middleware = append(middleware, h.authMiddleware)
		r.POST("/v1/login", h.loginHandler)
	}
	protected := r.Group("/", middleware...)

	protected.GET("/debug/vars", expvar.Handler())

	h.Engine.GET("/health", func(c *gin.Context) {
		healthy := true
		issues := []string{}

		// Check if all plugin processes are running
		if h.agent.PluginClients != nil {
			for name, client := range h.agent.PluginClients {
				if client.Exited() {
					healthy = false
					issues = append(issues, fmt.Sprintf("plugin %s has exited", name))
				}
			}
		}

		// Determine status code and response
		statusCode := http.StatusOK
		response := gin.H{
			"status": "healthy",
		}

		if !healthy {
			statusCode = http.StatusServiceUnavailable
			response = gin.H{
				"status": "unhealthy",
				"issues": issues,
			}
		}

		// Add cluster information if available
		if h.agent.config.Server {
			response["leader"] = h.agent.IsLeader()
		}

		c.JSON(statusCode, response)
	})

	if h.agent.config.EnablePrometheus {
		// Prometheus metrics scrape endpoint
		r.GET("/metrics", gin.WrapH(h.prometheusHandler()))
	}

	protected.GET("/v1", h.indexHandler)
	v1 := protected.Group("/v1")
	v1.GET("/", h.indexHandler)
	v1.GET("/members", h.membersHandler)
	v1.GET("/leader", h.leaderHandler)
	v1.GET("/isleader", h.isLeaderHandler)
	v1.POST("/leave", h.leaveHandler)
	v1.POST("/restore", h.restoreHandler)

	v1.GET("/busy", h.busyHandler)

	v1.GET("/pause", h.pauseStatusHandler)
	v1.POST("/pause", h.pauseHandler)
	v1.POST("/unpause", h.unpauseHandler)

	v1.GET("/stats", h.statsHandler)

	v1.GET("/credentials", h.credentialsHandler)
	v1.POST("/credentials", h.credentialSetHandler)
	v1.GET("/credentials/:credential", h.credentialGetHandler)
	v1.PUT("/credentials/:credential", h.credentialSetHandler)
	v1.DELETE("/credentials/:credential", h.credentialDeleteHandler)

	v1.GET("/notification-types", h.notificationTypesHandler)
	v1.GET("/notifications", h.notificationsGetHandler)
	v1.PUT("/notifications", h.notificationsSetHandler)
	v1.POST("/notifications/:type/test", h.notificationsTestHandler)

	v1.GET("/retention", h.retentionGetHandler)
	v1.PUT("/retention", h.retentionSetHandler)

	if h.agent.config.Auth {
		v1.GET("/users", h.usersHandler)
		v1.POST("/users", h.userSetHandler)
		v1.GET("/users/:username", h.userGetHandler)
		v1.PUT("/users/:username", h.userSetHandler)
		v1.DELETE("/users/:username", h.userDeleteHandler)
		v1.GET("/teams", h.teamsHandler)
		v1.POST("/teams", h.teamSetHandler)
		v1.GET("/teams/:team", h.teamGetHandler)
		v1.PUT("/teams/:team", h.teamSetHandler)
		v1.DELETE("/teams/:team", h.teamDeleteHandler)
		v1.GET("/access-options", h.accessOptionsHandler)
		v1.GET("/audit", h.auditHandler)
		v1.GET("/security", h.securityGetHandler)
		v1.PUT("/security", h.securitySetHandler)
		v1.GET("/me", h.meHandler)
		v1.POST("/me/password", h.myPasswordHandler)
		v1.POST("/me/logout-all", h.logoutAllHandler)
	}

	v1.POST("/jobs", h.jobCreateOrUpdateHandler)
	v1.PATCH("/jobs", h.jobCreateOrUpdateHandler)
	// Place fallback routes last
	v1.GET("/jobs", h.jobsHandler)
	v1.GET("/folders", h.foldersHandler)
	v1.POST("/folders", h.folderCreateHandler)
	v1.DELETE("/folders/*path", h.folderDeleteHandler)

	jobs := v1.Group("/jobs")
	jobs.DELETE("/:job", h.jobDeleteHandler)
	jobs.POST("/:job", h.jobRunHandler)
	jobs.POST("/:job/run", h.jobRunHandler)
	jobs.POST("/:job/toggle", h.jobToggleHandler)
	jobs.PUT("/:job", h.jobCreateOrUpdateHandler)

	// Place fallback routes last
	jobs.GET("/:job", h.jobGetHandler)
	jobs.GET("/:job/executions", h.executionsHandler)
	jobs.DELETE("/:job/executions", h.executionsDeleteHandler)
	jobs.GET("/:job/executions/:execution", h.executionHandler)
}

// MetaMiddleware adds middleware to the gin Context.
func (h *HTTPTransport) MetaMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Whom", h.agent.config.NodeName)
		c.Next()
	}
}

func (h *HTTPTransport) prometheusHandler() http.Handler {
	promHandlerOnce.Do(func() {
		promHandler = promhttp.HandlerFor(prometheus.DefaultGatherer, promhttp.HandlerOpts{
			ErrorHandling:      promhttp.ContinueOnError,
			DisableCompression: true,
		})
	})

	return promHandler
}

func renderJSON(c *gin.Context, status int, v interface{}) {
	if _, ok := c.GetQuery(pretty); ok {
		c.IndentedJSON(status, v)
	} else {
		c.JSON(status, v)
	}
}

func (h *HTTPTransport) indexHandler(c *gin.Context) {
	local := h.agent.serf.LocalMember()

	stats := map[string]map[string]string{
		"agent": {
			"name":    local.Name,
			"version": Version,
		},
		"serf": h.agent.serf.Stats(),
		"tags": local.Tags,
	}

	renderJSON(c, http.StatusOK, stats)
}

func (h *HTTPTransport) jobsHandler(c *gin.Context) {
	metadata := c.QueryMap("metadata")
	sort := c.DefaultQuery("_sort", "id")
	if sort == "id" {
		sort = "name"
	}
	order := c.DefaultQuery("_order", "ASC")
	q := c.Query("q")

	jobs, err := h.agent.Store.GetJobs(c.Request.Context(), &JobOptions{
		Metadata: metadata,
		Sort:     sort,
		Order:    order,
		Query:    q,
		Status:   c.Query("status"),
		Disabled: c.Query("disabled"),
		Folder:   c.Query("folder"),
	})
	if err != nil {
		h.logger.WithError(err).Error("api: Unable to get jobs, store not reachable.")
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}

	access := requestAccess(c)
	jobs = slices.DeleteFunc(jobs, func(job *Job) bool { return access.level(job) == 0 })

	start, ok := c.GetQuery("_start")
	if !ok {
		start = "0"
	}
	s, _ := strconv.Atoi(start)

	end, ok := c.GetQuery("_end")
	e := 0
	if !ok {
		e = len(jobs)
	} else {
		e, _ = strconv.Atoi(end)
		if e > len(jobs) {
			e = len(jobs)
		}
	}

	c.Header("X-Total-Count", strconv.Itoa(len(jobs)))
	e = max(e, 0)
	s = min(max(s, 0), e)
	res := make([]*apiJob, 0, e-s)
	for _, job := range jobs[s:e] {
		res = append(res, h.presentJob(c, job))
	}
	renderJSON(c, http.StatusOK, res)
}

type apiFolder struct {
	Path string `json:"path"`
	// Jobs in the folder, without the ones in its subfolders.
	Jobs int `json:"jobs"`
}

// foldersHandler returns the created folders, and the ones with jobs the user can see. An
// empty path has the jobs without a folder.
func (h *HTTPTransport) foldersHandler(c *gin.Context) {
	jobs, err := h.agent.Store.GetJobs(c.Request.Context(), nil)
	if err != nil {
		h.logger.WithError(err).Error("api: Unable to get jobs, store not reachable.")
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	created, err := h.agent.Store.GetFolders(c.Request.Context())
	if err != nil {
		h.logger.WithError(err).Error("api: Unable to get folders, store not reachable.")
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	access := requestAccess(c)
	count := map[string]int{}
	for _, path := range created {
		count[path] = 0
	}
	for _, job := range jobs {
		if access.level(job) > 0 {
			count[job.Folder]++
		}
	}
	folders := make([]apiFolder, 0, len(count))
	for _, path := range slices.Sorted(maps.Keys(count)) {
		folders = append(folders, apiFolder{Path: path, Jobs: count[path]})
	}
	renderJSON(c, http.StatusOK, folders)
}

// canChangeFolders stops the request of users that can't create jobs.
func canChangeFolders(c *gin.Context) bool {
	if requestAccess(c).canCreateJobs() {
		return true
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "only users who can manage the jobs of a team can change folders"})
	return false
}

func (h *HTTPTransport) folderCreateHandler(c *gin.Context) {
	if !canChangeFolders(c) {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "unable to parse payload"})
		return
	}
	path := cleanFolder(req.Path)
	if err := validateFolder(path); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	c.Set("audit_target", path)
	if err := h.agent.GRPCClient.CreateFolder(path); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusCreated, apiFolder{Path: path})
}

func (h *HTTPTransport) folderDeleteHandler(c *gin.Context) {
	if !canChangeFolders(c) {
		return
	}
	path := cleanFolder(c.Param("path"))
	c.Set("audit_target", path)
	if err := h.agent.GRPCClient.DeleteFolder(path); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusOK, apiFolder{Path: path})
}

func (h *HTTPTransport) jobGetHandler(c *gin.Context) {
	jobName := c.Param("job")

	job, err := h.agent.Store.GetJob(c.Request.Context(), jobName, nil)
	if err != nil {
		h.logger.Error(err)
	}
	if job == nil {
		abortWithError(c, http.StatusNotFound, buntdb.ErrNotFound)
		return
	}
	renderJSON(c, http.StatusOK, h.presentJob(c, job))
}

// abortWithError answers with the reason, for the UI to show it.
func abortWithError(c *gin.Context, code int, err error) {
	_ = c.Error(err)
	message := status.Convert(err).Message()
	if message == buntdb.ErrNotFound.Error() {
		message = "not found, it may have been deleted"
	}
	c.AbortWithStatusJSON(code, gin.H{"message": message})
}

// jobErrorBody has the errors, and also under the name of their field, where the UI shows them.
func jobErrorBody(prefix string, err error) gin.H {
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	fields := gin.H{}
	messages := []string{}
	for _, err := range errs {
		var jobErr *JobError
		if errors.As(err, &jobErr) {
			if fields[jobErr.Field] != nil {
				continue
			}
			fields[jobErr.Field] = jobErr.Message
		}
		messages = append(messages, err.Error())
	}
	body := gin.H{"message": prefix + strings.Join(messages, "; ")}
	if len(fields) > 0 {
		body["errors"] = fields
	}
	return body
}

func (h *HTTPTransport) jobCreateOrUpdateHandler(c *gin.Context) {
	// Check if new job submissions are paused
	if h.agent.IsNewJobsPaused() {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"message": "New job submissions are currently paused"})
		return
	}

	// Init the Job object with defaults
	job := Job{
		Concurrency: ConcurrencyAllow,
	}

	// Check if the job is already in the context set by the middleware
	val, exists := c.Get("job")
	if exists {
		job = val.(Job)
	} else {
		// Parse values from JSON
		if err := c.ShouldBindJSON(&job); err != nil {
			h.logger.Error(err)
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": fmt.Sprintf("Unable to parse payload: %s.", err)})
			return
		}

		// Get the owner from the context, if it exists
		// this is coming from the ACL middleware
		accessor := c.GetString("accessor")
		if accessor != "" {
			job.Owner = accessor
		}
	}
	if c.Request.Method == http.MethodPut && c.Param("job") != job.Name {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Job name cannot be changed after creation."})
		return
	}
	job.ID = job.Name
	job.Folder = cleanFolder(job.Folder)

	// Validate job
	if err := errors.Join(checkJobConfig(&job), job.Validate()); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, jobErrorBody("Job validation failed: ", err))
		return
	}

	if access := requestAccess(c); access != nil {
		if code, message := h.checkJobChange(c, access, &job); code != 0 {
			c.AbortWithStatusJSON(code, gin.H{"message": message})
			return
		}
	}

	if err := h.checkJobCredentials(c.Request.Context(), requestAccess(c), &job); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, jobErrorBody("Job validation failed: ", err))
		return
	}

	// Call gRPC SetJob
	if err := h.agent.GRPCClient.SetJob(&job); err != nil {
		s := status.Convert(err)
		code := http.StatusInternalServerError
		if s.Message() == ErrParentJobNotFound.Error() {
			code = http.StatusNotFound
		}
		var body error = errors.New(s.Message())
		if code == http.StatusNotFound {
			body = jobError("parent_job", "%s: %q", ErrParentJobNotFound, job.ParentJob)
		}
		c.AbortWithStatusJSON(code, jobErrorBody("", body))
		return
	}

	// Immediately run the job if so requested
	if _, exists := c.GetQuery("runoncreate"); exists {
		go func() {
			if _, err := h.agent.GRPCClient.RunJob(job.Name); err != nil {
				h.logger.WithError(err).Error("api: Unable to run job.")
			}
		}()
	}

	c.Header("Location", fmt.Sprintf("%s/%s", c.Request.RequestURI, job.Name))
	renderJSON(c, http.StatusCreated, h.presentJob(c, &job))
}

func (h *HTTPTransport) jobDeleteHandler(c *gin.Context) {
	jobName := c.Param("job")

	// Call gRPC DeleteJob
	job, err := h.agent.GRPCClient.DeleteJob(jobName)
	if err != nil {
		abortWithError(c, http.StatusNotFound, err)
		return
	}
	renderJSON(c, http.StatusOK, h.presentJob(c, job))
}

func (h *HTTPTransport) jobRunHandler(c *gin.Context) {
	jobName := c.Param("job")

	// Call gRPC RunJob
	job, err := h.agent.GRPCClient.RunJob(jobName)
	if err != nil {
		abortWithError(c, http.StatusNotFound, err)
		return
	}

	c.Header("Location", c.Request.RequestURI)
	c.Status(http.StatusAccepted)
	renderJSON(c, http.StatusOK, h.presentJob(c, job))
}

// Restore jobs from file.
// Overwrite job if the job is exist.
func (h *HTTPTransport) restoreHandler(c *gin.Context) {
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		abortWithError(c, http.StatusNotFound, err)
		return
	}

	data, err := ioutil.ReadAll(file)
	if err != nil {
		abortWithError(c, http.StatusBadRequest, err)
		return
	}

	var jobs []*Job
	err = json.Unmarshal(data, &jobs)
	if err != nil {
		abortWithError(c, http.StatusBadRequest, err)
		return
	}

	jobTree, err := generateJobTree(jobs)
	if err != nil {
		abortWithError(c, http.StatusBadRequest, err)
		return
	}

	result := h.agent.recursiveSetJob(jobTree)
	resp, err := json.Marshal(result)
	if err != nil {
		abortWithError(c, http.StatusBadRequest, err)
		return
	}

	renderJSON(c, http.StatusOK, string(resp))
}

type apiExecution struct {
	*Execution
	OutputTruncated bool `json:"output_truncated"`
}

func (h *HTTPTransport) executionsHandler(c *gin.Context) {
	jobName := c.Param("job")

	sort := c.DefaultQuery("_sort", "")
	if sort == "id" {
		sort = "started_at"
	}
	order := c.DefaultQuery("_order", "DESC")
	outputSizeLimit, err := strconv.Atoi(c.DefaultQuery("output_size_limit", ""))
	if err != nil {
		outputSizeLimit = -1
	}

	job, err := h.agent.Store.GetJob(c.Request.Context(), jobName, nil)
	if err != nil {
		abortWithError(c, http.StatusNotFound, err)
		return
	}

	executions, err := h.agent.Store.GetExecutions(c.Request.Context(), job.Name, &ExecutionOptions{
		Sort:     sort,
		Order:    order,
		Timezone: job.GetTimeLocation(),
	})
	if err == buntdb.ErrNotFound {
		executions = make([]*Execution, 0)
	} else if err != nil {
		h.logger.Error(err)
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}

	apiExecutions := make([]*apiExecution, len(executions))
	for j, execution := range executions {
		apiExecutions[j] = &apiExecution{execution, false}
		if outputSizeLimit > -1 {
			// truncate execution output
			size := len(execution.Output)
			if size > outputSizeLimit {
				apiExecutions[j].Output = apiExecutions[j].Output[size-outputSizeLimit:]
				apiExecutions[j].OutputTruncated = true
			}
		}
	}

	c.Header("X-Total-Count", strconv.Itoa(len(executions)))
	renderJSON(c, http.StatusOK, apiExecutions)
}

func (h *HTTPTransport) executionsDeleteHandler(c *gin.Context) {
	jobName := c.Param("job")

	// Call gRPC DeleteExecutions
	job, err := h.agent.GRPCClient.DeleteExecutions(jobName)
	if err != nil {
		// Check for specific error types to return appropriate status codes
		if err.Error() == "rpc error: code = NotFound desc = not found" {
			abortWithError(c, http.StatusNotFound, err)
		} else {
			abortWithError(c, http.StatusInternalServerError, err)
		}
		return
	}
	renderJSON(c, http.StatusOK, h.presentJob(c, job))
}

func (h *HTTPTransport) executionHandler(c *gin.Context) {
	jobName := c.Param("job")
	executionName := c.Param("execution")

	job, err := h.agent.Store.GetJob(c.Request.Context(), jobName, nil)
	if err != nil {
		abortWithError(c, http.StatusNotFound, err)
		return
	}

	execution, err := h.agent.Store.GetExecution(c.Request.Context(), job.Name, executionName)
	if err != nil {
		if err == buntdb.ErrNotFound {
			abortWithError(c, http.StatusNotFound, err)
		} else {
			h.logger.WithError(err).Error("api: Error getting execution")
			abortWithError(c, http.StatusInternalServerError, err)
		}
		return
	}

	if execution.FinishedAt.Unix() <= 0 {
		if output, ok := h.agent.liveOutput(execution); ok {
			execution.Output = output
		}
	}
	renderJSON(c, http.StatusOK, execution)
}

func (h *HTTPTransport) membersHandler(c *gin.Context) {
	mems := []*typesv1.Member{}
	for _, m := range h.agent.serf.Members() {
		id, _ := uuid.GenerateUUID()
		mid := &typesv1.Member{
			Member:     m,
			Id:         id,
			StatusText: m.Status.String(),
		}
		mems = append(mems, mid)
	}
	c.Header("X-Total-Count", strconv.Itoa(len(mems)))
	renderJSON(c, http.StatusOK, mems)
}

func (h *HTTPTransport) leaderHandler(c *gin.Context) {
	member, err := h.agent.leaderMember()
	if err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	if member == nil {
		abortWithError(c, http.StatusNotFound, errors.New("the cluster has no leader now"))
		return
	}
	renderJSON(c, http.StatusOK, member)
}

func (h *HTTPTransport) isLeaderHandler(c *gin.Context) {
	isleader := h.agent.IsLeader()
	if isleader {
		renderJSON(c, http.StatusOK, "I am a leader")
	} else {
		renderJSON(c, http.StatusNotFound, "I am a follower")
	}
}

func (h *HTTPTransport) leaveHandler(c *gin.Context) {
	if err := h.agent.Stop(); err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	renderJSON(c, http.StatusOK, h.agent.peers)
}

func (h *HTTPTransport) jobToggleHandler(c *gin.Context) {
	jobName := c.Param("job")

	job, err := h.agent.Store.GetJob(c.Request.Context(), jobName, nil)
	if err != nil {
		abortWithError(c, http.StatusNotFound, err)
		return
	}

	// Toggle job status
	job.Disabled = !job.Disabled

	// Call gRPC SetJob
	if err := h.agent.GRPCClient.SetJob(job); err != nil {
		abortWithError(c, http.StatusUnprocessableEntity, err)
		return
	}

	c.Header("Location", c.Request.RequestURI)
	renderJSON(c, http.StatusOK, h.presentJob(c, job))
}

func (h *HTTPTransport) busyHandler(c *gin.Context) {
	executions := []*Execution{}

	exs, err := h.agent.GetActiveExecutions()
	if err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}

	access := requestAccess(c)
	for _, e := range exs {
		if access != nil && !access.admin {
			job, err := h.agent.Store.GetJob(c.Request.Context(), e.JobName, nil)
			if err != nil || access.level(job) == 0 {
				continue
			}
		}
		executions = append(executions, NewExecutionFromProto(e))
	}

	sort.SliceStable(executions, func(i, j int) bool {
		return executions[i].StartedAt.Before(executions[j].StartedAt)
	})

	c.Header("X-Total-Count", strconv.Itoa(len(executions)))
	renderJSON(c, http.StatusOK, executions)
}

func (h *HTTPTransport) pauseHandler(c *gin.Context) {
	h.agent.PauseNewJobs()
	renderJSON(c, http.StatusOK, gin.H{"paused": true})
}

func (h *HTTPTransport) unpauseHandler(c *gin.Context) {
	h.agent.UnpauseNewJobs()
	renderJSON(c, http.StatusOK, gin.H{"paused": false})
}

func (h *HTTPTransport) pauseStatusHandler(c *gin.Context) {
	paused := h.agent.IsNewJobsPaused()
	renderJSON(c, http.StatusOK, gin.H{"paused": paused})
}

func (h *HTTPTransport) statsHandler(c *gin.Context) {
	daysStr := c.DefaultQuery("days", "30")
	days, err := strconv.Atoi(daysStr)
	if err != nil {
		days = 30
	}

	stats, err := h.agent.Store.GetExecutionStats(c.Request.Context(), days)
	if access := requestAccess(c); err == nil && access != nil && !access.admin {
		err = h.visibleStats(c.Request.Context(), access, stats)
	}
	if err != nil {
		h.logger.WithError(err).Error("api: Unable to get execution stats")
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}

	renderJSON(c, http.StatusOK, stats)
}
