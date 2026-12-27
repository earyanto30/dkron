package dkron

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/buntdb"
)

const (
	accessTypeUser = "user"
	accessTypeTeam = "team"

	levelView   = 1
	levelRun    = 2
	levelManage = 3
)

var (
	// ErrTeamExists is returned when creating a team that already exists.
	ErrTeamExists = errors.New("team already exists")
	// ErrTeamNotFound is returned when the team does not exist.
	ErrTeamNotFound = errors.New("team not found")
	// ErrTeamInUse is returned when deleting a team that jobs still refer to.
	ErrTeamInUse = errors.New("the team is used by jobs or credentials, change them first")
	// ErrFolderNotFound is returned when a folder wasn't created.
	ErrFolderNotFound = errors.New("folder not found")
	// ErrFolderExists is returned when creating a folder that was already created.
	ErrFolderExists = errors.New("this folder already exists")
	// ErrFolderInUse is returned when deleting a folder that isn't empty.
	ErrFolderInUse = errors.New("the folder has jobs or subfolders")

	// accessLevels are the levels of access to a job, each one includes the lower ones.
	accessLevels = map[string]int{"view": levelView, "run": levelRun, "manage": levelManage}
)

// JobAccess gives a level of access to a job to a user or to the members of a team.
type JobAccess struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Level string `json:"level"`
}

// jobAccess is what the user of a request can do with jobs. A nil value, used when
// authentication is disabled, allows everything.
type jobAccess struct {
	username string
	admin    bool
	teams    map[string]string
	// adminExecutors can only be used in jobs written by admins.
	adminExecutors []string
}

func (h *HTTPTransport) newJobAccess(ctx context.Context, user *typesv1.User) (*jobAccess, error) {
	settings, err := h.agent.securitySettings(ctx)
	if err != nil {
		return nil, err
	}
	a := &jobAccess{adminExecutors: settings.AdminExecutors, username: user.Username, admin: user.Role == RoleAdmin, teams: map[string]string{}}
	teams, err := h.agent.Store.GetTeams(ctx)
	for _, t := range teams {
		for _, m := range t.Members {
			if m.Username == user.Username {
				a.teams[t.Name] = m.Level
			}
		}
	}
	return a, err
}

// requestAccess returns the access set by authMiddleware.
func requestAccess(c *gin.Context) *jobAccess {
	a, _ := c.Get("access")
	access, _ := a.(*jobAccess)
	return access
}

// level returns the level of access to a job, 0 means that the user must not know it exists.
func (a *jobAccess) level(job *Job) int {
	if a == nil || a.admin {
		return levelManage
	}
	level := accessLevels[a.teams[job.Team]]
	for _, entry := range job.Access {
		switch {
		case entry.Type == accessTypeUser && entry.Name == a.username:
			level = max(level, accessLevels[entry.Level])
		case entry.Type == accessTypeTeam:
			// Members keep the limits of their level in the team
			level = max(level, min(accessLevels[entry.Level], accessLevels[a.teams[entry.Name]]))
		}
	}
	return level
}

// adminOnly tells if just admins can write the job, because it can take control of a node.
func (a *jobAccess) canCreateJobs() bool {
	if a == nil || a.admin {
		return true
	}
	for _, level := range a.teams {
		if accessLevels[level] == levelManage {
			return true
		}
	}
	return false
}

func (a *jobAccess) adminOnly(job *Job) bool {
	return slices.Contains(a.adminExecutors, job.Executor) || job.Processors["files"]["log_dir"] != ""
}

func (a *jobAccess) adminExecutorsText() string {
	if len(a.adminExecutors) == 0 {
		return ""
	}
	return ", or these executors: " + strings.Join(a.adminExecutors, ", ")
}

// apiJob adds what the user can do with the job.
type apiJob struct {
	*Job
	AllowedActions []string `json:"allowed_actions,omitempty"`
}

// presentJob returns the representation of a job for the user of the request.
func (h *HTTPTransport) presentJob(c *gin.Context, job *Job) *apiJob {
	a := requestAccess(c)
	if a == nil || job == nil {
		return &apiJob{Job: job}
	}
	level := a.level(job)
	actions := []string{"view", "run", "manage"}[:level]
	if level == levelManage && (a.admin || !a.adminOnly(job)) {
		actions = append(slices.Clone(actions), "edit")
	}
	visible := *job
	if !a.admin {
		visible.DependentJobs = slices.DeleteFunc(slices.Clone(job.DependentJobs), func(name string) bool {
			dependent, err := h.agent.Store.GetJob(c.Request.Context(), name, nil)
			return err != nil || a.level(dependent) == 0
		})
	}
	return &apiJob{Job: &visible, AllowedActions: actions}
}

// checkJobRoute limits the routes of a job, except PUT because it can create it.
// It returns 0 when the user has access.
func (h *HTTPTransport) checkJobRoute(c *gin.Context, a *jobAccess) (int, string) {
	name := c.Param("job")
	if name == "" || c.Request.Method == http.MethodPut || a.admin {
		return 0, ""
	}
	required := levelManage
	switch route := c.Request.Method + " " + c.FullPath(); {
	case c.Request.Method == http.MethodGet:
		required = levelView
	case route == "POST /v1/jobs/:job", route == "POST /v1/jobs/:job/run":
		required = levelRun
	}
	job, err := h.agent.Store.GetJob(c.Request.Context(), name, nil)
	if err != nil && !errors.Is(err, buntdb.ErrNotFound) {
		return http.StatusInternalServerError, err.Error()
	}
	if err != nil || a.level(job) == 0 {
		return http.StatusNotFound, "job not found"
	}
	if a.level(job) < required {
		return http.StatusForbidden, "you don't have enough access to this job"
	}
	return 0, ""
}

// checkJobChange verifies that the user can save the job. It returns 0 if so.
func (h *HTTPTransport) checkJobChange(c *gin.Context, a *jobAccess, job *Job) (int, string) {
	ctx := c.Request.Context()
	existing, err := h.agent.Store.GetJob(ctx, job.Name, nil)
	if err != nil && !errors.Is(err, buntdb.ErrNotFound) {
		return http.StatusInternalServerError, err.Error()
	}

	if !a.admin {
		if existing != nil {
			switch level := a.level(existing); {
			case level == 0 && c.Request.Method == http.MethodPut:
				return http.StatusNotFound, "job not found"
			case level == 0:
				return http.StatusConflict, "this job name is already in use"
			case level < levelManage:
				return http.StatusForbidden, "you don't have enough access to this job"
			}
		}
		if a.adminOnly(job) || existing != nil && a.adminOnly(existing) {
			return http.StatusForbidden, "only admins can create or edit jobs that use a custom folder for output files" + a.adminExecutorsText()
		}
		if (existing == nil || existing.Team != job.Team) && accessLevels[a.teams[job.Team]] < levelManage {
			return http.StatusForbidden, "choose a team where you can manage jobs"
		}
		if job.ParentJob != "" && (existing == nil || existing.ParentJob != job.ParentJob) {
			if parent, err := h.agent.Store.GetJob(ctx, job.ParentJob, nil); err != nil || a.level(parent) == 0 {
				return http.StatusNotFound, ErrParentJobNotFound.Error()
			}
		}
		// Dependent jobs run after this one, they are only set by their parent_job
		job.DependentJobs = nil
	}

	if job.Team != "" {
		if _, err := h.agent.Store.GetTeam(ctx, job.Team); err != nil {
			return http.StatusBadRequest, fmt.Sprintf("%s: %s", err, job.Team)
		}
	}
	seen := map[string]bool{}
	for _, entry := range job.Access {
		switch entry.Type {
		case accessTypeUser:
			_, err = h.agent.Store.GetUser(ctx, entry.Name)
		case accessTypeTeam:
			_, err = h.agent.Store.GetTeam(ctx, entry.Name)
		default:
			return http.StatusBadRequest, "access type must be user or team"
		}
		if err != nil {
			return http.StatusBadRequest, fmt.Sprintf("%s: %s", err, entry.Name)
		}
		if accessLevels[entry.Level] == 0 {
			return http.StatusBadRequest, "access level must be view, run or manage"
		}
		if key := entry.Type + ":" + entry.Name; seen[key] {
			return http.StatusBadRequest, fmt.Sprintf("%s %s is repeated in the access list", entry.Type, entry.Name)
		} else {
			seen[key] = true
		}
	}

	action := "job.create"
	if existing != nil {
		action = "job.update"
	}
	c.Set("audit_action", action)
	c.Set("audit_target", job.Name)
	return 0, ""
}

// visibleStats counts the executions of the jobs the user can see.
// shortcut: it only knows the last MaxExecutions of each job, store the statistics by job if that is not enough.
func (h *HTTPTransport) visibleStats(ctx context.Context, a *jobAccess, stats *ExecutionStats) error {
	days := make(map[string]*ExecutionStat, len(stats.Stats))
	for i := range stats.Stats {
		stat := &stats.Stats[i]
		stat.SuccessCount, stat.FailedCount = 0, 0
		days[formatStatDate(stat.Date)] = stat
	}
	jobs, err := h.agent.Store.GetJobs(ctx, nil)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if a.level(job) == 0 {
			continue
		}
		executions, err := h.agent.Store.GetExecutions(ctx, job.Name, &ExecutionOptions{})
		if err != nil && !errors.Is(err, buntdb.ErrNotFound) {
			return err
		}
		for _, ex := range executions {
			stat := days[formatStatDate(ex.FinishedAt)]
			switch {
			case stat == nil || ex.FinishedAt.IsZero():
			case ex.Success:
				stat.SuccessCount++
			default:
				stat.FailedCount++
			}
		}
	}
	return nil
}

type apiTeamMember struct {
	Username string `json:"username"`
	Level    string `json:"level"`
}

type apiTeam struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Members []apiTeamMember `json:"members"`
}

func newAPITeam(t *typesv1.Team) apiTeam {
	res := apiTeam{ID: t.Name, Name: t.Name, Members: []apiTeamMember{}}
	for _, m := range t.Members {
		res.Members = append(res.Members, apiTeamMember{m.Username, m.Level})
	}
	return res
}

func (h *HTTPTransport) teamsHandler(c *gin.Context) {
	teams, err := h.agent.Store.GetTeams(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	res := make([]apiTeam, 0, len(teams))
	for _, t := range teams {
		res = append(res, newAPITeam(t))
	}
	c.Header("X-Total-Count", strconv.Itoa(len(res)))
	renderJSON(c, http.StatusOK, res)
}

func (h *HTTPTransport) teamGetHandler(c *gin.Context) {
	team, err := h.agent.Store.GetTeam(c.Request.Context(), c.Param("team"))
	if err != nil {
		h.renderUserError(c, userStatusError(err))
		return
	}
	renderJSON(c, http.StatusOK, newAPITeam(team))
}

// teamSetHandler creates teams on POST and replaces their members on PUT.
func (h *HTTPTransport) teamSetHandler(c *gin.Context) {
	badRequest := func(message string) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": message})
	}
	var req apiTeam
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest("unable to parse payload")
		return
	}
	create := c.Request.Method == http.MethodPost
	if !create {
		req.Name = c.Param("team")
	}
	if !validUsername.MatchString(req.Name) {
		badRequest("team name must have 1 to 64 letters, numbers or _.@- and start with a letter or number")
		return
	}
	team := &typesv1.Team{Name: req.Name}
	seen := map[string]bool{}
	for _, m := range req.Members {
		if _, err := h.agent.Store.GetUser(c.Request.Context(), m.Username); err != nil {
			badRequest(fmt.Sprintf("%s: %s", err, m.Username))
			return
		}
		if accessLevels[m.Level] == 0 {
			badRequest("level must be view, run or manage")
			return
		}
		if seen[m.Username] {
			badRequest(m.Username + " is repeated")
			return
		}
		seen[m.Username] = true
		team.Members = append(team.Members, &typesv1.TeamMember{Username: m.Username, Level: m.Level})
	}
	c.Set("audit_target", req.Name)
	if err := h.agent.GRPCClient.SetTeam(&typesv1.SetTeamRequest{Team: team, Create: create}); err != nil {
		h.renderUserError(c, err)
		return
	}
	code := http.StatusOK
	if create {
		code = http.StatusCreated
	}
	renderJSON(c, code, newAPITeam(team))
}

func (h *HTTPTransport) teamDeleteHandler(c *gin.Context) {
	name := c.Param("team")
	if err := h.agent.GRPCClient.DeleteTeam(name); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusOK, gin.H{"id": name})
}

// accessOptionsHandler returns what forms need: the names that can be used in the access list
// of a job, and the limits of executors and passwords.
func (h *HTTPTransport) accessOptionsHandler(c *gin.Context) {
	users, err := h.agent.Store.GetUsers(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	teams, err := h.agent.Store.GetTeams(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	settings, err := h.agent.securitySettings(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	res := struct {
		Users             []string `json:"users"`
		Teams             []string `json:"teams"`
		AdminExecutors    []string `json:"admin_executors"`
		MinPasswordLength uint32   `json:"min_password_length"`
	}{[]string{}, []string{}, append([]string{}, settings.AdminExecutors...), settings.MinPasswordLength}
	for _, u := range users {
		res.Users = append(res.Users, u.Username)
	}
	for _, t := range teams {
		res.Teams = append(res.Teams, t.Name)
	}
	renderJSON(c, http.StatusOK, res)
}

func (h *HTTPTransport) meHandler(c *gin.Context) {
	user := c.MustGet("user").(*typesv1.User)
	renderJSON(c, http.StatusOK, gin.H{"username": user.Username, "role": user.Role, "teams": requestAccess(c).teams})
}

// myPasswordHandler changes the password of the user and closes the other sessions.
func (h *HTTPTransport) myPasswordHandler(c *gin.Context) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "unable to parse payload"})
		return
	}
	username := c.MustGet("user").(*typesv1.User).Username
	if _, ok := h.checkPassword(c, username, req.CurrentPassword, http.StatusForbidden, "the current password is wrong"); !ok {
		return
	}
	settings, err := h.agent.securitySettings(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	hash, err := hashPassword(req.NewPassword, settings.MinPasswordLength)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	if err := h.agent.GRPCClient.SetUser(&typesv1.SetUserRequest{
		User: &typesv1.User{Username: username, PasswordHash: hash}, RevokeSessions: true,
	}); err != nil {
		h.renderUserError(c, err)
		return
	}
	// This server may be a follower that has not applied the change yet
	user := &typesv1.User{Username: username}
	for deadline := time.Now().Add(5 * time.Second); user.PasswordHash != hash && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if user, err = h.agent.Store.GetUser(c.Request.Context(), username); err != nil {
			h.renderUserError(c, userStatusError(err))
			return
		}
	}
	renderJSON(c, http.StatusOK, gin.H{"token": newSessionToken(user, sessionExpiry(settings))})
}

func (h *HTTPTransport) logoutAllHandler(c *gin.Context) {
	username := c.MustGet("user").(*typesv1.User).Username
	if err := h.agent.GRPCClient.SetUser(&typesv1.SetUserRequest{
		User: &typesv1.User{Username: username}, RevokeSessions: true,
	}); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusOK, gin.H{"id": username})
}
