package dkron

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/distribworks/dkron/v4/plugin"
	"github.com/gin-gonic/gin"
)

const (
	credentialSecretText       = "secret_text"
	credentialUsernamePassword = "username_password"
	credentialEnvFile          = "env_file"

	// minSecretLength avoids masking common texts in the output of jobs.
	minSecretLength = 4
	maxSecretLength = 64 * 1024
)

var (
	// ErrCredentialExists is returned when creating a credential that already exists.
	ErrCredentialExists = errors.New("credential already exists")
	// ErrCredentialNotFound is returned when the credential does not exist.
	ErrCredentialNotFound = errors.New("credential not found")

	errNoEncryptKey = errors.New("credentials need the shared key of the cluster to encrypt them, set the encrypt option (DKRON_ENCRYPT) in all the servers")

	validCredentialName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	// credentialRef also matches wrong references, to report them. It is used like
	// {{credential:name}} or {{credential:name:username}}.
	credentialRef = regexp.MustCompile(`\{\{\s*credential\s*:([^{}]*)\}\}`)
)

// credentialCipher encrypts with a key derived from the shared key of the cluster.
func (a *Agent) credentialCipher() (cipher.AEAD, error) {
	shared, err := a.config.EncryptBytes()
	if err != nil {
		return nil, err
	}
	if len(shared) == 0 {
		return nil, errNoEncryptKey
	}
	key, err := hkdf.Key(sha256.New, shared, nil, "dkron credentials", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// The name is authenticated, so an encrypted secret is only valid in its credential.
func (a *Agent) encryptSecret(name, secret string) ([]byte, error) {
	gcm, err := a.credentialCipher()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(secret), []byte(name)), nil
}

func (a *Agent) decryptSecret(cred *typesv1.Credential) (string, error) {
	gcm, err := a.credentialCipher()
	if err != nil {
		return "", err
	}
	if len(cred.EncryptedSecret) < gcm.NonceSize() {
		return "", fmt.Errorf("credential %q has no secret", cred.Name)
	}
	nonce, data := cred.EncryptedSecret[:gcm.NonceSize()], cred.EncryptedSecret[gcm.NonceSize():]
	secret, err := gcm.Open(nil, nonce, data, []byte(cred.Name))
	if err != nil {
		return "", fmt.Errorf("can't decrypt the credential %q, the shared key of the cluster was changed. Enter its secret again", cred.Name)
	}
	return string(secret), nil
}

// parseCredentialRef returns the name of a reference and if it is for the username.
func parseCredentialRef(ref string) (name string, username bool, err error) {
	name, field, hasField := strings.Cut(credentialRef.FindStringSubmatch(ref)[1], ":")
	name, field = strings.TrimSpace(name), strings.TrimSpace(field)
	if !validCredentialName.MatchString(name) || hasField && field != "username" && field != "password" {
		return "", false, fmt.Errorf("%s is not valid, use {{credential:name}} for the secret or {{credential:name:username}} for the username", ref)
	}
	return name, field == "username", nil
}

func hasCredentials(config map[string]string) bool {
	for _, value := range config {
		if credentialRef.MatchString(value) {
			return true
		}
	}
	return false
}

// resolveCredentials returns the executor config with the values of its credentials, and the
// secrets that must not be shown.
func (a *Agent) resolveCredentials(ctx context.Context, executor string, config map[string]string) (map[string]string, []string, error) {
	if !hasCredentials(config) {
		return config, nil, nil
	}
	var secrets []string
	var envFile map[string]string
	resolved := maps.Clone(config)
	for key, value := range config {
		var failed error
		whole := credentialRef.FindString(value) == strings.TrimSpace(value)
		resolved[key] = credentialRef.ReplaceAllStringFunc(value, func(ref string) string {
			name, username, err := parseCredentialRef(ref)
			if err != nil {
				failed = err
				return ""
			}
			cred, err := a.Store.GetCredential(ctx, name)
			if err != nil {
				failed = fmt.Errorf("%w: %s", err, name)
				return ""
			}
			if err := checkEnvFileUse(executor, key, name, cred.Type); err != nil {
				failed = err
				return ""
			}
			if username {
				if cred.Type != credentialUsernamePassword {
					failed = fmt.Errorf("the credential %q has no username", name)
				}
				return escapeCredential(executor, key, cred.Username, whole)
			}
			secret, err := a.decryptSecret(cred)
			if err != nil {
				failed = err
				return ""
			}
			if cred.Type == credentialEnvFile {
				envFile, failed = parseEnvFile(secret)
				return ""
			}
			secrets = append(secrets, secret)
			return escapeCredential(executor, key, secret, whole)
		})
		if failed != nil {
			return nil, nil, failed
		}
	}
	if envFile != nil {
		secrets = append(secrets, addEnvFile(resolved, envFile)...)
	}
	return resolved, secrets, nil
}

// escapeCredential keeps the format of the setting whatever characters the value has.
func escapeCredential(executor, key, value string, whole bool) string {
	switch {
	case key == "env" && slices.Contains(envExecutors, executor):
		return strings.ReplaceAll(value, ",", plugin.EscapedComma)
	case whole:
		return value
	case key == "headers" || key == "attributes":
		return jsonEscape(value)
	case key == "url" || key == "index_url":
		return urlEscape(value)
	}
	return value
}

func jsonEscape(value string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
	return strings.Trim(strings.TrimSpace(b.String()), `"`)
}

func urlEscape(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

// maskSecrets hides the secrets in the output of a job, also in the encodings it may show.
func maskSecrets(output []byte, secrets []string) []byte {
	return maskValues(output, secretValues(secrets))
}

// secretValues returns the texts to hide, the longest first as others can be part of it.
func secretValues(secrets []string) []string {
	var values []string
	for _, secret := range secrets {
		values = append(values, secret, strings.TrimSpace(secret), jsonEscape(secret), urlEscape(secret),
			url.QueryEscape(secret), base64.StdEncoding.EncodeToString([]byte(secret)))
		if lines := strings.Split(secret, "\n"); len(lines) > 1 {
			// Such as the lines of a private key, which can be shown apart
			for _, line := range lines {
				if line = strings.TrimSpace(line); len(line) >= 8 {
					values = append(values, line)
				}
			}
		}
	}
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	return slices.DeleteFunc(slices.Compact(values), func(value string) bool { return value == "" })
}

func maskValues(output []byte, values []string) []byte {
	if len(values) == 0 {
		return output
	}
	var pairs []string
	for _, value := range values {
		pairs = append(pairs, value, "****")
	}
	return []byte(strings.NewReplacer(pairs...).Replace(string(output)))
}

// canManageCredentials tells if the user can change the credentials of a team and use them in
// jobs. The ones without a team are for admins.
func (a *jobAccess) canManageCredentials(team string) bool {
	return a == nil || a.admin || team != "" && accessLevels[a.teams[team]] == levelManage
}

// checkJobCredentials verifies that who saves the job can use all its credentials. Otherwise
// they could be read by changing where the job sends them.
func (h *HTTPTransport) checkJobCredentials(ctx context.Context, access *jobAccess, job *Job) error {
	for _, key := range slices.Sorted(maps.Keys(job.ExecutorConfig)) {
		for _, ref := range credentialRef.FindAllString(job.ExecutorConfig[key], -1) {
			name, username, err := parseCredentialRef(ref)
			if err != nil {
				return jobError("executor_config", "%s: %s", key, err)
			}
			cred, err := h.agent.Store.GetCredential(ctx, name)
			if err != nil && !errors.Is(err, ErrCredentialNotFound) {
				return err
			}
			if err != nil || !access.canManageCredentials(cred.Team) {
				return jobError("executor_config", "%s: the credential %q doesn't exist, or you can't use it", key, name)
			}
			if username && cred.Type != credentialUsernamePassword {
				return jobError("executor_config", "%s: the credential %q has no username", key, name)
			}
			if err := checkEnvFileUse(job.Executor, key, name, cred.Type); err != nil {
				return jobError("executor_config", "%s: %s", key, err)
			}
		}
	}
	return nil
}

// apiCredential never has the secret in responses.
type apiCredential struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Team        string `json:"team"`
	Username    string `json:"username"`
	Secret      string `json:"secret,omitempty"`
}

func newAPICredential(c *typesv1.Credential) apiCredential {
	return apiCredential{ID: c.Name, Name: c.Name, Type: c.Type, Description: c.Description, Team: c.Team, Username: c.Username}
}

// credentialsHandler returns the credentials the user can use in jobs.
func (h *HTTPTransport) credentialsHandler(c *gin.Context) {
	creds, err := h.agent.Store.GetCredentials(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	res := []apiCredential{}
	for _, cred := range creds {
		if requestAccess(c).canManageCredentials(cred.Team) {
			res = append(res, newAPICredential(cred))
		}
	}
	c.Header("X-Total-Count", strconv.Itoa(len(res)))
	renderJSON(c, http.StatusOK, res)
}

// requestCredential returns the credential of the route, or writes the error.
func (h *HTTPTransport) requestCredential(c *gin.Context) (*typesv1.Credential, bool) {
	cred, err := h.agent.Store.GetCredential(c.Request.Context(), c.Param("credential"))
	if err == nil && !requestAccess(c).canManageCredentials(cred.Team) {
		err = ErrCredentialNotFound
	}
	if err != nil {
		h.renderUserError(c, userStatusError(err))
		return nil, false
	}
	return cred, true
}

func (h *HTTPTransport) credentialGetHandler(c *gin.Context) {
	if cred, ok := h.requestCredential(c); ok {
		renderJSON(c, http.StatusOK, newAPICredential(cred))
	}
}

// credentialSetHandler creates credentials on POST and updates them on PUT, where an empty
// secret keeps the stored one.
func (h *HTTPTransport) credentialSetHandler(c *gin.Context) {
	badRequest := func(message string) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": message})
	}
	var req apiCredential
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest("unable to parse payload")
		return
	}
	cred := &typesv1.Credential{Name: req.Name}
	create := c.Request.Method == http.MethodPost
	if !create {
		current, ok := h.requestCredential(c)
		if !ok {
			return
		}
		if req.Secret == "" && req.Type != current.Type && (req.Type == credentialEnvFile || current.Type == credentialEnvFile) {
			badRequest("the current secret isn't valid for the new type, enter it again")
			return
		}
		cred.Name, cred.EncryptedSecret = current.Name, current.EncryptedSecret
	}
	cred.Type, cred.Description, cred.Team, cred.Username = req.Type, req.Description, req.Team, req.Username

	switch {
	case !validCredentialName.MatchString(cred.Name):
		badRequest("name must have 1 to 64 lowercase letters, numbers, _ or - and start with a letter or number")
		return
	case !slices.Contains([]string{credentialSecretText, credentialUsernamePassword, credentialEnvFile}, cred.Type):
		badRequest("type must be secret_text, username_password or env_file")
		return
	case cred.Type == credentialUsernamePassword && cred.Username == "":
		badRequest("username is required")
		return
	case strings.ContainsRune(cred.Username+req.Secret, 0):
		badRequest("the username and the secret can't have NUL characters")
		return
	case create && req.Secret == "":
		badRequest("secret is required")
		return
	case req.Secret != "" && (len(req.Secret) < minSecretLength || len(req.Secret) > maxSecretLength):
		badRequest(fmt.Sprintf("the secret must have between %d and %d bytes, so it can be hidden in the output of jobs", minSecretLength, maxSecretLength))
		return
	}
	if cred.Type == credentialEnvFile && req.Secret != "" {
		if _, err := parseEnvFile(req.Secret); err != nil {
			badRequest(err.Error())
			return
		}
	}
	if cred.Type != credentialUsernamePassword {
		cred.Username = ""
	}
	if !requestAccess(c).canManageCredentials(cred.Team) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "choose a team where you can manage jobs"})
		return
	}
	if cred.Team != "" {
		if _, err := h.agent.Store.GetTeam(c.Request.Context(), cred.Team); err != nil {
			badRequest(fmt.Sprintf("%s: %s", err, cred.Team))
			return
		}
	}
	if req.Secret != "" {
		// Encrypted here, so it is never written or sent to other servers without encryption
		encrypted, err := h.agent.encryptSecret(cred.Name, req.Secret)
		if err != nil {
			badRequest(err.Error())
			return
		}
		cred.EncryptedSecret = encrypted
	}

	c.Set("audit_target", cred.Name)
	if err := h.agent.GRPCClient.SetCredential(&typesv1.SetCredentialRequest{Credential: cred, Create: create}); err != nil {
		h.renderUserError(c, err)
		return
	}
	code := http.StatusOK
	if create {
		code = http.StatusCreated
	}
	renderJSON(c, code, newAPICredential(cred))
}

func (h *HTTPTransport) credentialDeleteHandler(c *gin.Context) {
	cred, ok := h.requestCredential(c)
	if !ok {
		return
	}
	jobs, err := h.agent.Store.GetJobs(c.Request.Context(), nil)
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	used, names := false, []string{}
	for _, job := range jobs {
		if jobUsesCredential(job, cred.Name) {
			used = true
			if requestAccess(c).level(job) > 0 {
				names = append(names, job.Name)
			}
		}
	}
	if used {
		message := "the credential is used by jobs, change them first"
		if len(names) > 0 {
			message += ": " + strings.Join(names, ", ")
		}
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"message": message})
		return
	}
	if err := h.agent.GRPCClient.DeleteCredential(cred.Name); err != nil {
		h.renderUserError(c, err)
		return
	}
	renderJSON(c, http.StatusOK, gin.H{"id": cred.Name})
}

func jobUsesCredential(job *Job, name string) bool {
	for _, value := range job.ExecutorConfig {
		for _, ref := range credentialRef.FindAllString(value, -1) {
			if used, _, err := parseCredentialRef(ref); err == nil && used == name {
				return true
			}
		}
	}
	return false
}
