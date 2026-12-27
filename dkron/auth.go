package dkron

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// RoleUser can only see and use the jobs its teams, or the jobs themselves, give access to.
	RoleUser = "user"
	// RoleAdmin can do everything, including managing users, teams and the cluster.
	RoleAdmin = "admin"

	initialAdminUsername = "admin"
	// minPasswordLength is the default and the lowest that can be set.
	minPasswordLength = 8
	// maxPasswordLength is the bcrypt limit, in bytes.
	maxPasswordLength = 72
)

var (
	// ErrUserExists is returned when creating a user that already exists.
	ErrUserExists = errors.New("user already exists")
	// ErrUserNotFound is returned when the user does not exist.
	ErrUserNotFound = errors.New("user not found")
	// ErrLastAdmin is returned when a change would leave the cluster without admins.
	ErrLastAdmin = errors.New("the last admin cannot be deleted or change role")

	validUsername = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,63}$`)

	// dummyPasswordHash is compared on logins of unknown users, so that response
	// times do not reveal which usernames exist.
	dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password"), bcrypt.DefaultCost)
)

func hashPassword(password string, minLength uint32) (string, error) {
	if len(password) < int(minLength) || len(password) > maxPasswordLength {
		return "", fmt.Errorf("password must be between %d and %d bytes long", minLength, maxPasswordLength)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func sessionExpiry(settings *typesv1.SecuritySettings) time.Time {
	return time.Now().Add(time.Duration(settings.SessionHours) * time.Hour)
}

// newSessionToken returns a token any server can verify. It is signed with the
// user's password hash and session version, so changing the password or deleting the user revokes it.
func newSessionToken(user *typesv1.User, expires time.Time) string {
	payload := strconv.FormatInt(expires.Unix(), 10) + ":" + user.Username
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(payload)) + "." + enc.EncodeToString(signSession(user, payload))
}

func signSession(user *typesv1.User, payload string) []byte {
	mac := hmac.New(sha256.New, []byte(user.PasswordHash))
	mac.Write([]byte(payload))
	if user.SessionVersion > 0 {
		mac.Write([]byte(":" + strconv.FormatUint(user.SessionVersion, 10)))
	}
	return mac.Sum(nil)
}

// sessionUser returns the current state of the user a valid token belongs to.
func (h *HTTPTransport) sessionUser(ctx context.Context, token string) (*typesv1.User, error) {
	errInvalid := errors.New("invalid or expired session")

	encPayload, encSig, _ := strings.Cut(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(encPayload)
	if err != nil {
		return nil, errInvalid
	}
	sig, err := base64.RawURLEncoding.DecodeString(encSig)
	if err != nil {
		return nil, errInvalid
	}
	expires, username, _ := strings.Cut(string(payload), ":")
	user, err := h.agent.Store.GetUser(ctx, username)
	if err != nil {
		return nil, errInvalid
	}
	if !hmac.Equal(sig, signSession(user, string(payload))) {
		return nil, errInvalid
	}
	if exp, err := strconv.ParseInt(expires, 10, 64); err != nil || time.Now().Unix() >= exp {
		return nil, errInvalid
	}
	return user, nil
}

// adminRoute tells if only admins can use a route. Changes not listed need an admin.
// Access to each job is checked apart.
func adminRoute(method, route string) bool {
	switch {
	case strings.HasPrefix(route, "/v1/jobs"), strings.HasPrefix(route, "/v1/me/"), strings.HasPrefix(route, "/v1/folders"),
		strings.HasPrefix(route, "/v1/credentials"): // their handlers check the team
		return false
	case route == "/debug/vars", route == "/v1/audit", strings.HasPrefix(route, "/v1/users"),
		strings.HasPrefix(route, "/v1/teams"), strings.HasPrefix(route, "/v1/notifications"), route == "/v1/security", route == "/v1/retention":
		return true
	}
	return method != http.MethodGet
}

// authMiddleware rejects requests without a valid session or enough permissions, and records changes.
func (h *HTTPTransport) authMiddleware(c *gin.Context) {
	token, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	user, err := h.sessionUser(c.Request.Context(), token)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": err.Error()})
		return
	}
	access, err := h.newJobAccess(c.Request.Context(), user)
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	c.Set("user", user)
	c.Set("access", access)
	c.Set("accessor", user.Username) // jobs are owned by who saves them

	if !access.admin && adminRoute(c.Request.Method, c.FullPath()) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "this action requires the admin role"})
		return
	}
	if code, message := h.checkJobRoute(c, access); code != 0 {
		c.AbortWithStatusJSON(code, gin.H{"message": message})
		return
	}

	if c.Request.Method == http.MethodGet {
		return
	}
	if c.FullPath() == "/v1/leave" {
		h.auditRequest(c, user.Username) // the node can't store it later
		return
	}
	c.Next()
	if c.Writer.Status() < http.StatusBadRequest {
		h.auditRequest(c, user.Username)
	}
}

// checkPassword verifies the password of a user, limiting the attempts. When it is wrong it
// writes the response and returns false.
func (h *HTTPTransport) checkPassword(c *gin.Context, username, password string, code int, message string) (*typesv1.User, bool) {
	settings, err := h.agent.securitySettings(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return nil, false
	}
	key := c.ClientIP() + " " + username
	if wait := h.logins.begin(key, int(settings.MaxLoginFailures), time.Duration(settings.LoginBlockMinutes)*time.Minute); wait > 0 {
		h.logger.WithFields(logrus.Fields{"client": c.ClientIP(), "user": username}).Warn("api: Too many failed logins")
		c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"message": "too many failed attempts, try again later"})
		return nil, false
	}
	hash := dummyPasswordHash
	user, userErr := h.agent.Store.GetUser(c.Request.Context(), username)
	if userErr == nil {
		hash = []byte(user.PasswordHash)
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(password)); err != nil || userErr != nil {
		h.logger.WithField("client", c.ClientIP()).Warn("api: Failed login")
		c.AbortWithStatusJSON(code, gin.H{"message": message})
		return nil, false
	}
	h.logins.succeed(key)
	return user, true
}

func (h *HTTPTransport) loginHandler(c *gin.Context) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "unable to parse payload"})
		return
	}
	user, ok := h.checkPassword(c, req.Username, req.Password, http.StatusUnauthorized, "invalid username or password")
	if !ok {
		return
	}
	settings, err := h.agent.securitySettings(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"token":    newSessionToken(user, sessionExpiry(settings)),
		"username": user.Username,
		"role":     user.Role,
	})
	h.audit(c, user.Username, "login", "")
}

// apiUser is the public representation of a user, it never includes the password.
type apiUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

func newAPIUser(u *typesv1.User) apiUser {
	return apiUser{ID: u.Username, Username: u.Username, Role: u.Role}
}

func (h *HTTPTransport) usersHandler(c *gin.Context) {
	users, err := h.agent.Store.GetUsers(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	res := make([]apiUser, 0, len(users))
	for _, u := range users {
		res = append(res, newAPIUser(u))
	}
	c.Header("X-Total-Count", strconv.Itoa(len(res)))
	renderJSON(c, http.StatusOK, res)
}

func (h *HTTPTransport) userGetHandler(c *gin.Context) {
	user, err := h.agent.Store.GetUser(c.Request.Context(), c.Param("username"))
	if err != nil {
		h.renderUserError(c, userStatusError(err))
		return
	}
	renderJSON(c, http.StatusOK, newAPIUser(user))
}

// userSetHandler creates users on POST and updates them on PUT, where the password is optional.
func (h *HTTPTransport) userSetHandler(c *gin.Context) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	badRequest := func(message string) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": message})
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest("unable to parse payload")
		return
	}
	create := c.Request.Method == http.MethodPost
	if !create {
		req.Username = c.Param("username")
	}
	if !validUsername.MatchString(req.Username) {
		badRequest("username must have 1 to 64 letters, numbers or _.@- and start with a letter or number")
		return
	}
	if req.Role != RoleUser && req.Role != RoleAdmin {
		badRequest("role must be user or admin")
		return
	}

	user := &typesv1.User{Username: req.Username, Role: req.Role}
	if create || req.Password != "" {
		settings, err := h.agent.securitySettings(c.Request.Context())
		if err != nil {
			h.renderUserError(c, err)
			return
		}
		hash, err := hashPassword(req.Password, settings.MinPasswordLength)
		if err != nil {
			badRequest(err.Error())
			return
		}
		user.PasswordHash = hash
	}
	c.Set("audit_target", req.Username)
	if err := h.agent.GRPCClient.SetUser(&typesv1.SetUserRequest{User: user, Create: create}); err != nil {
		h.renderUserError(c, err)
		return
	}

	code := http.StatusOK
	if create {
		code = http.StatusCreated
	}
	renderJSON(c, code, newAPIUser(user))
}

func (h *HTTPTransport) userDeleteHandler(c *gin.Context) {
	username := c.Param("username")
	if err := h.agent.GRPCClient.DeleteUser(username); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusOK, gin.H{"id": username})
}

// userStatusError adds the gRPC code of known user, team, folder and credential errors, so they survive the call to the leader.
func userStatusError(err error) error {
	switch {
	case errors.Is(err, ErrUserNotFound), errors.Is(err, ErrTeamNotFound), errors.Is(err, ErrFolderNotFound), errors.Is(err, ErrCredentialNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrUserExists), errors.Is(err, ErrTeamExists), errors.Is(err, ErrFolderExists), errors.Is(err, ErrCredentialExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, ErrLastAdmin), errors.Is(err, ErrTeamInUse), errors.Is(err, ErrFolderInUse):
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	return err
}

func (h *HTTPTransport) renderUserError(c *gin.Context, err error) {
	code := http.StatusInternalServerError
	switch status.Code(err) {
	case codes.NotFound:
		code = http.StatusNotFound
	case codes.AlreadyExists, codes.FailedPrecondition:
		code = http.StatusConflict
	default:
		h.logger.WithError(err).Error("api: Error managing access")
	}
	c.AbortWithStatusJSON(code, gin.H{"message": status.Convert(err).Message()})
}

// createInitialAdmin creates the admin user in a cluster without users.
func (a *Agent) createInitialAdmin(ctx context.Context) error {
	users, err := a.Store.GetUsers(ctx)
	if err != nil || len(users) > 0 {
		return err
	}
	if a.config.AuthAdminPassword == "" {
		return errors.New("there are no users, set auth-admin-password to create the admin user")
	}
	hash, err := hashPassword(a.config.AuthAdminPassword, minPasswordLength)
	if err != nil {
		return err
	}
	return a.applyCommand(SetUserType, &typesv1.SetUserRequest{
		User:   &typesv1.User{Username: initialAdminUsername, PasswordHash: hash, Role: RoleAdmin},
		Create: true,
	})
}

// applyCommand commits a change to the cluster. It only works on the leader.
func (a *Agent) applyCommand(t MessageType, msg interface{}) error {
	if !a.IsLeader() {
		return ErrNotLeader
	}
	cmd, err := Encode(t, msg)
	if err != nil {
		return err
	}
	af := a.RaftApply(cmd)
	if af == nil {
		return errors.New("raft not initialized")
	}
	if err := af.Error(); err != nil {
		return err
	}
	if err, ok := af.Response().(error); ok {
		return err
	}
	return nil
}
