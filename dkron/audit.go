package dkron

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// maxAuditEvents to maintain in the storage. All of them are also written to the log.
	maxAuditEvents = 5000
)

// auditActions names the changes made with each route. The route is used for the others.
var auditActions = map[string]string{
	"DELETE /v1/jobs/:job":               "job.delete",
	"POST /v1/jobs/:job":                 "job.run",
	"POST /v1/jobs/:job/run":             "job.run",
	"POST /v1/jobs/:job/toggle":          "job.toggle",
	"DELETE /v1/jobs/:job/executions":    "job.delete_executions",
	"POST /v1/users":                     "user.create",
	"PUT /v1/users/:username":            "user.update",
	"DELETE /v1/users/:username":         "user.delete",
	"POST /v1/teams":                     "team.create",
	"PUT /v1/teams/:team":                "team.update",
	"DELETE /v1/teams/:team":             "team.delete",
	"POST /v1/credentials":               "credential.create",
	"PUT /v1/credentials/:credential":    "credential.update",
	"DELETE /v1/credentials/:credential": "credential.delete",
	"POST /v1/folders":                   "folder.create",
	"DELETE /v1/folders/*path":           "folder.delete",
	"POST /v1/me/password":               "account.password",
	"POST /v1/me/logout-all":             "account.logout_all",
	"PUT /v1/notifications":              "notifications.update",
	"PUT /v1/security":                   "security.update",
	"PUT /v1/retention":                  "retention.update",
	"POST /v1/notifications/:type/test":  "notifications.test",
	"POST /v1/pause":                     "cluster.pause",
	"POST /v1/unpause":                   "cluster.unpause",
	"POST /v1/restore":                   "cluster.restore",
	"POST /v1/leave":                     "cluster.leave",
}

// auditRequest records the change made by a request.
func (h *HTTPTransport) auditRequest(c *gin.Context, username string) {
	action := c.GetString("audit_action")
	if action == "" {
		route := c.Request.Method + " " + c.FullPath()
		if action = auditActions[route]; action == "" {
			action = route
		}
	}
	target := c.GetString("audit_target")
	for _, param := range []string{"job", "username", "team", "credential", "type"} {
		if target == "" {
			target = c.Param(param)
		}
	}
	h.audit(c, username, action, target)
	if _, ok := c.GetQuery("runoncreate"); ok && (action == "job.create" || action == "job.update") {
		h.audit(c, username, "job.run", target)
	}
}

func (h *HTTPTransport) audit(c *gin.Context, username, action, target string) {
	log := h.logger.WithFields(logrus.Fields{
		"user": username, "client": c.ClientIP(), "action": action, "target": target,
	})
	log.Info("audit: Change by user")
	if err := h.agent.GRPCClient.AddAuditEvent(&typesv1.AuditEvent{
		Time: timestamppb.Now(), Username: username, Client: c.ClientIP(), Action: action, Target: target,
	}); err != nil {
		log.WithError(err).Error("audit: Error storing the event")
	}
}

// auditHandler returns the events, newest first.
func (h *HTTPTransport) auditHandler(c *gin.Context) {
	events, err := h.agent.Store.GetAuditEvents(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	start, _ := strconv.Atoi(c.Query("_start"))
	end, err := strconv.Atoi(c.Query("_end"))
	if err != nil {
		end = len(events)
	}
	end = min(max(end, 0), len(events))
	start = min(max(start, 0), end)

	res := make([]gin.H, 0, end-start)
	for _, e := range events[start:end] {
		res = append(res, gin.H{
			"id": e.ID, "time": e.Event.Time.AsTime().Format(time.RFC3339), "username": e.Event.Username,
			"client": e.Event.Client, "action": e.Event.Action, "target": e.Event.Target,
		})
	}
	c.Header("X-Total-Count", strconv.Itoa(len(events)))
	renderJSON(c, http.StatusOK, res)
}

// loginLimiter blocks the attempts on a user from an address after too many wrong passwords.
// Each server counts its own.
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string]*loginAttempts
}

type loginAttempts struct {
	count int
	until time.Time
}

// begin counts an attempt before checking the password, so that parallel ones can't
// avoid the limit. It returns how long to wait if there were too many.
func (l *loginLimiter) begin(key string, maxFailures int, blockTime time.Duration) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.attempts == nil {
		l.attempts = map[string]*loginAttempts{}
	}
	if len(l.attempts) > 1000 {
		for k, a := range l.attempts {
			if now.After(a.until) {
				delete(l.attempts, k)
			}
		}
	}
	a := l.attempts[key]
	if a == nil || now.After(a.until) {
		a = &loginAttempts{}
		l.attempts[key] = a
	}
	if a.count >= maxFailures {
		return a.until.Sub(now)
	}
	a.count++
	a.until = now.Add(blockTime)
	return 0
}

// succeed forgets the previous failures.
func (l *loginLimiter) succeed(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}
