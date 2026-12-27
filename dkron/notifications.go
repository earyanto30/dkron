package dkron

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"time"

	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/distribworks/dkron/v4/plugin"
	"github.com/gin-gonic/gin"
)

const (
	notificationTimeout = 15 * time.Second
	// maxTelegramOutput leaves room for the rest of the message in the 4096 characters Telegram allows.
	maxTelegramOutput = 1500
)

var (
	// telegramAPIURL is replaced in tests.
	telegramAPIURL = "https://api.telegram.org"

	validBotToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	validChatID   = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]+)$`)
)

// notificationSettings returns the settings saved in the cluster, or the ones in the
// configuration of this node if they were never saved.
func (a *Agent) notificationSettings(ctx context.Context) (*typesv1.NotificationSettings, error) {
	settings, err := a.Store.GetNotificationSettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		settings = &typesv1.NotificationSettings{
			Email: &typesv1.EmailNotification{
				Enabled:  a.config.MailHost != "" && a.config.MailPort != 0,
				Host:     a.config.MailHost,
				Port:     uint32(a.config.MailPort),
				Username: a.config.MailUsername,
				Password: a.config.MailPassword,
				From:     a.config.MailFrom,
			},
		}
	}
	if settings.Email == nil {
		settings.Email = &typesv1.EmailNotification{}
	}
	if settings.Telegram == nil {
		settings.Telegram = &typesv1.TelegramNotification{}
	}
	return settings, nil
}

// mailConfig returns the configuration of the node with the email settings applied.
func (a *Agent) mailConfig(email *typesv1.EmailNotification) *Config {
	config := *a.config
	config.MailHost = ""
	if email.Enabled {
		config.MailHost = email.Host
		config.MailPort = uint16(email.Port)
		config.MailUsername = email.Username
		config.MailPassword = email.Password
		config.MailFrom = email.From
	}
	return &config
}

// sendPostNotifications notifies a finished execution using all the enabled types.
func (a *Agent) sendPostNotifications(execution *Execution, exGroup []*Execution, job *Job) error {
	settings, err := a.notificationSettings(context.Background())
	if err != nil {
		return err
	}
	recipient := job.OwnerEmail
	if recipient == "" {
		recipient = settings.Email.To
	}
	if !job.notifiesBy("email", execution.Success) {
		recipient = ""
	}
	// The webhooks and cronitor of the node don't depend on the job, so this is always called
	err = SendPostNotifications(a.mailConfig(settings.Email), execution, exGroup, &Job{Name: job.Name, OwnerEmail: recipient}, a.logger)
	if settings.Telegram.Enabled && job.notifiesBy("telegram", execution.Success) {
		chats := job.TelegramChatID
		if chats == "" {
			chats = settings.Telegram.ChatId
		}
		for _, chat := range plugin.SplitList(chats) {
			if e := sendTelegram(settings.Telegram.BotToken, chat, telegramText(execution)); e != nil {
				err = errors.Join(err, fmt.Errorf("chat %s: %w", chat, e))
			}
		}
	}
	return err
}

// notifiesBy tells if the job wants to notify this result with a type of notification.
func (j *Job) notifiesBy(kind string, success bool) bool {
	if j.NotifyBy != "" && j.NotifyBy != kind {
		return false
	}
	return j.NotifyOn == "" || success && j.NotifyOn == "success" || !success && j.NotifyOn == "failure"
}

// checkJobNotifications is only for the jobs that someone saves, see checkJobConfig.
func checkJobNotifications(j *Job) error {
	if !slices.Contains([]string{"", "success", "failure", "never"}, j.NotifyOn) {
		return jobError("notify_on", "is %q, use success, failure or never, or leave it empty to always notify", j.NotifyOn)
	}
	if !slices.Contains([]string{"", "email", "telegram"}, j.NotifyBy) {
		return jobError("notify_by", "is %q, use email or telegram, or leave it empty for both", j.NotifyBy)
	}
	for _, address := range plugin.SplitList(j.OwnerEmail) {
		if parsed, err := mail.ParseAddress(address); err != nil || parsed.Address != address {
			return jobError("owner_email", "%q is not a valid email address, separate them with commas", address)
		}
	}
	for _, chat := range plugin.SplitList(j.TelegramChatID) {
		if !validChatID.MatchString(chat) {
			return jobError("telegram_chat_id", "%q is not valid, use the number of the chat or the @name of a public channel, separated by commas", chat)
		}
	}
	return nil
}

// notificationTypesHandler tells everyone which types are enabled, without their settings.
func (h *HTTPTransport) notificationTypesHandler(c *gin.Context) {
	settings, err := h.agent.notificationSettings(c.Request.Context())
	if err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	renderJSON(c, http.StatusOK, gin.H{
		"email":                   settings.Email.Enabled,
		"email_default_recipient": settings.Email.To != "",
		"telegram":                settings.Telegram.Enabled,
	})
}

func telegramText(ex *Execution) string {
	status := "❌ Failed"
	if ex.Success {
		status = "✅ Success"
	}
	output := []rune(ex.Output)
	if len(output) > maxTelegramOutput {
		// Errors are usually at the end
		output = append([]rune("…"), output[len(output)-maxTelegramOutput:]...)
	}
	return fmt.Sprintf("%s: %s\nNode: %s\nStarted: %s\nDuration: %s\n\n%s",
		status, ex.JobName, ex.NodeName, ex.StartedAt.Format(time.RFC3339),
		ex.FinishedAt.Sub(ex.StartedAt).Round(time.Millisecond), string(output))
}

func sendTelegram(botToken, chatID, text string) error {
	payload, err := json.Marshal(struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}{chatID, text})
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: notificationTimeout}
	resp, err := client.Post(telegramAPIURL+"/bot"+botToken+"/sendMessage", "application/json", bytes.NewReader(payload))
	if err != nil {
		// The URL in this error includes the bot token
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("telegram: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var res struct {
			Description string `json:"description"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res)
		return fmt.Errorf("telegram: %s: %s", resp.Status, res.Description)
	}
	return nil
}

// apiNotificationSettings is the public representation of the settings. The secrets
// are only accepted, responses just tell if they are set.
type apiNotificationSettings struct {
	ID    string `json:"id"`
	Email struct {
		Enabled     bool   `json:"enabled"`
		Host        string `json:"host"`
		Port        uint16 `json:"port"`
		Username    string `json:"username"`
		Password    string `json:"password,omitempty"`
		HasPassword bool   `json:"has_password"`
		From        string `json:"from"`
		To          string `json:"to"`
	} `json:"email"`
	Telegram struct {
		Enabled     bool   `json:"enabled"`
		BotToken    string `json:"bot_token,omitempty"`
		HasBotToken bool   `json:"has_bot_token"`
		ChatID      string `json:"chat_id"`
	} `json:"telegram"`
}

func newAPINotificationSettings(s *typesv1.NotificationSettings) (res apiNotificationSettings) {
	res.ID = "settings"
	res.Email.Enabled = s.Email.Enabled
	res.Email.Host = s.Email.Host
	res.Email.Port = uint16(s.Email.Port)
	res.Email.Username = s.Email.Username
	res.Email.HasPassword = s.Email.Password != ""
	res.Email.From = s.Email.From
	res.Email.To = s.Email.To
	res.Telegram.Enabled = s.Telegram.Enabled
	res.Telegram.HasBotToken = s.Telegram.BotToken != ""
	res.Telegram.ChatID = s.Telegram.ChatId
	return res
}

func validateNotificationSettings(s *typesv1.NotificationSettings) error {
	if s.Email.Enabled {
		if s.Email.Host == "" || s.Email.Port == 0 {
			return errors.New("email: host and port are required")
		}
		if _, err := mail.ParseAddress(s.Email.From); err != nil {
			return errors.New("email: from must be a valid address")
		}
		if _, err := mail.ParseAddress(s.Email.To); s.Email.To != "" && err != nil {
			return errors.New("email: default recipient must be a valid address")
		}
	}
	if s.Telegram.Enabled {
		if !validBotToken.MatchString(s.Telegram.BotToken) {
			return errors.New("telegram: a valid bot token is required, like 123456:ABC-DEF")
		}
		if !validChatID.MatchString(s.Telegram.ChatId) {
			return errors.New("telegram: chat ID must be a number or a @channel name")
		}
	}
	return nil
}

func (h *HTTPTransport) notificationsGetHandler(c *gin.Context) {
	settings, err := h.agent.notificationSettings(c.Request.Context())
	if err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	renderJSON(c, http.StatusOK, newAPINotificationSettings(settings))
}

func (h *HTTPTransport) notificationsSetHandler(c *gin.Context) {
	badRequest := func(message string) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": message})
	}
	var req apiNotificationSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest("unable to parse payload")
		return
	}
	current, err := h.agent.notificationSettings(c.Request.Context())
	if err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}

	settings := &typesv1.NotificationSettings{
		Email: &typesv1.EmailNotification{
			Enabled:  req.Email.Enabled,
			Host:     req.Email.Host,
			Port:     uint32(req.Email.Port),
			Username: req.Email.Username,
			Password: req.Email.Password,
			From:     req.Email.From,
			To:       req.Email.To,
		},
		Telegram: &typesv1.TelegramNotification{
			Enabled:  req.Telegram.Enabled,
			BotToken: req.Telegram.BotToken,
			ChatId:   req.Telegram.ChatID,
		},
	}
	if settings.Telegram.BotToken == "" {
		settings.Telegram.BotToken = current.Telegram.BotToken
	}
	if settings.Email.Username == "" {
		settings.Email.Password = ""
	} else if settings.Email.Password == "" && current.Email.Password != "" {
		// Otherwise the saved password could be read by pointing it to another server
		if settings.Email.Host != current.Email.Host {
			badRequest("email: enter the password again to change the host")
			return
		}
		settings.Email.Password = current.Email.Password
	}
	if err := validateNotificationSettings(settings); err != nil {
		badRequest(err.Error())
		return
	}

	if err := h.agent.GRPCClient.SetNotificationSettings(settings); err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	renderJSON(c, http.StatusOK, newAPINotificationSettings(settings))
}

// notificationsTestHandler sends a message using the saved settings.
func (h *HTTPTransport) notificationsTestHandler(c *gin.Context) {
	settings, err := h.agent.notificationSettings(c.Request.Context())
	if err != nil {
		abortWithError(c, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	execution := &Execution{
		JobName: "test-notification", NodeName: h.agent.config.NodeName, Success: true,
		StartedAt: now, FinishedAt: now, Output: "Dkron notifications are working.",
	}

	var send func() error
	switch c.Param("type") {
	case "email":
		if !settings.Email.Enabled || settings.Email.To == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "enable email and set a default recipient first"})
			return
		}
		n := &notifier{Config: h.agent.mailConfig(settings.Email), Execution: execution, Job: &Job{OwnerEmail: settings.Email.To}, logger: h.logger}
		send = n.sendExecutionEmail
	case "telegram":
		if !settings.Telegram.Enabled {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "enable telegram first"})
			return
		}
		send = func() error {
			return sendTelegram(settings.Telegram.BotToken, settings.Telegram.ChatId, telegramText(execution))
		}
	default:
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"message": "unknown notification type"})
		return
	}

	// The mail library has no timeout
	result := make(chan error, 1)
	go func() { result <- send() }()
	select {
	case err = <-result:
	case <-time.After(notificationTimeout):
		err = errors.New("timeout, check the host and port")
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"message": err.Error()})
		return
	}
	renderJSON(c, http.StatusOK, gin.H{"sent": true})
}
