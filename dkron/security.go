package dkron

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"regexp"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/gin-gonic/gin"
)

var validExecutorName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// defaultSecuritySettings are used until an admin saves others.
func defaultSecuritySettings() *typesv1.SecuritySettings {
	return &typesv1.SecuritySettings{
		SessionHours:      24,
		MaxLoginFailures:  10,
		LoginBlockMinutes: 15,
		MinPasswordLength: minPasswordLength,
		// They run anything on the node or the cluster
		AdminExecutors: []string{"shell", "docker", "kubernetes", "python"},
	}
}

func (a *Agent) securitySettings(ctx context.Context) (*typesv1.SecuritySettings, error) {
	settings, err := a.Store.GetSecuritySettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		settings = defaultSecuritySettings()
	}
	return settings, nil
}

type apiSecuritySettings struct {
	SessionHours      uint32   `json:"session_hours"`
	MaxLoginFailures  uint32   `json:"max_login_failures"`
	LoginBlockMinutes uint32   `json:"login_block_minutes"`
	MinPasswordLength uint32   `json:"min_password_length"`
	AdminExecutors    []string `json:"admin_executors"`

	// Node is the configuration of the server that answers, it is read only.
	Node apiNodeSecurity `json:"node"`
}

type apiNodeSecurity struct {
	Name           string     `json:"name"`
	Encrypt        bool       `json:"encrypt"`
	TLS            bool       `json:"tls"`
	TLSExpires     *time.Time `json:"tls_expires,omitempty"`
	TrustedProxies []string   `json:"trusted_proxies"`
}

func (h *HTTPTransport) renderSecuritySettings(c *gin.Context, s *typesv1.SecuritySettings) {
	config := h.agent.config
	node := apiNodeSecurity{
		Name:           config.NodeName,
		Encrypt:        config.EncryptKey != "",
		TLS:            h.agent.TLSConfig != nil,
		TrustedProxies: append([]string{}, config.TrustedProxies...),
	}
	if node.TLS && len(h.agent.TLSConfig.Certificates) > 0 {
		if cert, err := x509.ParseCertificate(h.agent.TLSConfig.Certificates[0].Certificate[0]); err == nil {
			node.TLSExpires = &cert.NotAfter
		}
	}
	renderJSON(c, http.StatusOK, apiSecuritySettings{
		SessionHours:      s.SessionHours,
		MaxLoginFailures:  s.MaxLoginFailures,
		LoginBlockMinutes: s.LoginBlockMinutes,
		MinPasswordLength: s.MinPasswordLength,
		AdminExecutors:    append([]string{}, s.AdminExecutors...),
		Node:              node,
	})
}

func (h *HTTPTransport) securityGetHandler(c *gin.Context) {
	settings, err := h.agent.securitySettings(c.Request.Context())
	if err != nil {
		h.renderUserError(c, err)
		return
	}
	h.renderSecuritySettings(c, settings)
}

func (h *HTTPTransport) securitySetHandler(c *gin.Context) {
	badRequest := func(message string) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": message})
	}
	var req apiSecuritySettings
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest("unable to parse payload")
		return
	}
	for _, field := range []struct {
		name            string
		value, min, max uint32
	}{
		{"session_hours", req.SessionHours, 1, 720},
		// A lower limit would block users for a typo
		{"max_login_failures", req.MaxLoginFailures, 3, 100},
		{"login_block_minutes", req.LoginBlockMinutes, 1, 1440},
		{"min_password_length", req.MinPasswordLength, minPasswordLength, maxPasswordLength},
	} {
		if field.value < field.min || field.value > field.max {
			badRequest(fmt.Sprintf("%s must be between %d and %d", field.name, field.min, field.max))
			return
		}
	}
	for _, name := range req.AdminExecutors {
		if !validExecutorName.MatchString(name) {
			badRequest(fmt.Sprintf("invalid executor name: %q", name))
			return
		}
	}

	settings := &typesv1.SecuritySettings{
		SessionHours:      req.SessionHours,
		MaxLoginFailures:  req.MaxLoginFailures,
		LoginBlockMinutes: req.LoginBlockMinutes,
		MinPasswordLength: req.MinPasswordLength,
		AdminExecutors:    req.AdminExecutors,
	}
	if err := h.agent.GRPCClient.SetSecuritySettings(settings); err != nil {
		h.renderUserError(c, err)
		return
	}
	h.renderSecuritySettings(c, settings)
}
