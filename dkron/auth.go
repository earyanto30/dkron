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
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// RoleViewer can read everything except users.
	RoleViewer = "viewer"
	// RoleOperator can also create, change, run and delete jobs.
	RoleOperator = "operator"
	// RoleAdmin can also manage users and the cluster.
	RoleAdmin = "admin"

	initialAdminUsername = "admin"
	sessionTTL           = 24 * time.Hour
	minPasswordLength    = 8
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

	// roleRank orders roles, each one includes the permissions of the lower ones.
	roleRank = map[string]int{RoleViewer: 1, RoleOperator: 2, RoleAdmin: 3}

	validUsername = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,63}$`)

	// dummyPasswordHash is compared on logins of unknown users, so that response
	// times do not reveal which usernames exist.
	dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password"), bcrypt.DefaultCost)
)

func hashPassword(password string) (string, error) {
	if len(password) < minPasswordLength || len(password) > maxPasswordLength {
		return "", fmt.Errorf("password must be between %d and %d bytes long", minPasswordLength, maxPasswordLength)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

// newSessionToken returns a token any server can verify. It is signed with the
// user's password hash, so changing the password or deleting the user revokes it.
func newSessionToken(user *typesv1.User, expires time.Time) string {
	payload := strconv.FormatInt(expires.Unix(), 10) + ":" + user.Username
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(payload)) + "." + enc.EncodeToString(signSession(user, payload))
}

func signSession(user *typesv1.User, payload string) []byte {
	mac := hmac.New(sha256.New, []byte(user.PasswordHash))
	mac.Write([]byte(payload))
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

// requiredRole returns the minimum role for a route. Routes not listed need an admin.
func requiredRole(method, route string) string {
	switch {
	case route == "/debug/vars", strings.HasPrefix(route, "/v1/users"), strings.HasPrefix(route, "/v1/notifications"):
		return RoleAdmin
	case method == http.MethodGet:
		return RoleViewer
	case route == "/v1/jobs", strings.HasPrefix(route, "/v1/jobs/"):
		return RoleOperator
	}
	return RoleAdmin
}

// authMiddleware rejects requests without a valid session or enough permissions.
func (h *HTTPTransport) authMiddleware(c *gin.Context) {
	token, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	user, err := h.sessionUser(c.Request.Context(), token)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": err.Error()})
		return
	}
	c.Set("accessor", user.Username) // jobs are owned by who saves them
	role := requiredRole(c.Request.Method, c.FullPath())
	if roleRank[user.Role] < roleRank[role] {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": fmt.Sprintf("this action requires the %s role", role)})
	}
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

	hash := dummyPasswordHash
	user, userErr := h.agent.Store.GetUser(c.Request.Context(), req.Username)
	if userErr == nil {
		hash = []byte(user.PasswordHash)
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(req.Password)); err != nil || userErr != nil {
		h.logger.WithField("client", c.ClientIP()).Warn("api: Failed login")
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "invalid username or password"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token":    newSessionToken(user, time.Now().Add(sessionTTL)),
		"username": user.Username,
		"role":     user.Role,
	})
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
	if roleRank[req.Role] == 0 {
		badRequest("role must be viewer, operator or admin")
		return
	}

	user := &typesv1.User{Username: req.Username, Role: req.Role}
	if create || req.Password != "" {
		hash, err := hashPassword(req.Password)
		if err != nil {
			badRequest(err.Error())
			return
		}
		user.PasswordHash = hash
	}
	if err := h.agent.GRPCClient.SetUser(user, create); err != nil {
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

// userStatusError adds the gRPC code of known user errors, so they survive the call to the leader.
func userStatusError(err error) error {
	switch {
	case errors.Is(err, ErrUserNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrUserExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, ErrLastAdmin):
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
		h.logger.WithError(err).Error("api: Error managing users")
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
	hash, err := hashPassword(a.config.AuthAdminPassword)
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
