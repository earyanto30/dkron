package dkron

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testBotToken = "123:secret-token"

// fakeTelegram receives messages as "path body". It must be started before the agent.
func fakeTelegram(t *testing.T) chan string {
	received := make(chan string, 10)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"@missing"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"description":"Bad Request: chat not found"}`)
			return
		}
		received <- r.URL.Path + " " + string(b)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	previous := telegramAPIURL
	telegramAPIURL = ts.URL
	t.Cleanup(func() { ts.Close(); telegramAPIURL = previous })
	return received
}

// fakeSMTP receives the SMTP conversation of each email.
func fakeSMTP(t *testing.T) (int, chan string) {
	received := make(chan string, 10)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				log, data := "", false
				fmt.Fprint(conn, "220 fake\r\n")
				for sc := bufio.NewScanner(conn); sc.Scan(); {
					line := sc.Text()
					log += line + "\n"
					switch {
					case data && line != ".":
					case data:
						data = false
						fmt.Fprint(conn, "250 ok\r\n")
						received <- log
					case strings.HasPrefix(line, "EHLO"):
						fmt.Fprint(conn, "250-fake\r\n250 AUTH PLAIN\r\n")
					case strings.HasPrefix(line, "AUTH"):
						fmt.Fprint(conn, "235 ok\r\n")
					case line == "DATA":
						data = true
						fmt.Fprint(conn, "354 go\r\n")
					case line == "QUIT":
						fmt.Fprint(conn, "221 bye\r\n")
					default:
						fmt.Fprint(conn, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, received
}

func waitFor(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		require.Fail(t, "notification not received")
		return ""
	}
}

func TestNotificationSettings(t *testing.T) {
	telegram := fakeTelegram(t)
	smtpPort, mail := fakeSMTP(t)
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	put := func(body string) (int, string) { return c.do(admin, "PUT", "/v1/notifications", body) }

	code, body := c.do(admin, "GET", "/v1/notifications", "")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"enabled":false`)
	assert.NotContains(t, body, `"enabled":true`)

	for _, body := range []string{
		`{"telegram":{"enabled":true,"chat_id":"1"}}`,
		`{"telegram":{"enabled":true,"bot_token":"123:abc/../x","chat_id":"1"}}`,
		`{"telegram":{"enabled":true,"bot_token":"123:abc"}}`,
		`{"email":{"enabled":true,"host":"","port":25,"from":"a@b.c"}}`,
		`{"email":{"enabled":true,"host":"h","port":0,"from":"a@b.c"}}`,
		`{"email":{"enabled":true,"host":"h","port":25,"from":"nope"}}`,
		`{"email":{"enabled":true,"host":"h","port":25,"from":"a@b.c","to":"x\r\nBcc: y"}}`,
		`{`,
	} {
		code, _ := put(body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}

	email := func(host, password string) string {
		return fmt.Sprintf(`"email":{"enabled":true,"host":%q,"port":%d,"username":"u","password":%q,"from":"cron@example.com","to":"ops@example.com"}`, host, smtpPort, password)
	}
	code, body = put(`{"telegram":{"enabled":true,"bot_token":"` + testBotToken + `","chat_id":"-100"},` + email("127.0.0.1", "mail-pass") + `}`)
	require.Equal(t, http.StatusOK, code, body)

	// Secrets can be replaced but never read, an empty value keeps them
	code, body = put(`{"telegram":{"enabled":true,"chat_id":"-200"},` + email("127.0.0.1", "") + `}`)
	require.Equal(t, http.StatusOK, code, body)
	_, saved := c.do(admin, "GET", "/v1/notifications", "")
	assert.JSONEq(t, fmt.Sprintf(`{"id":"settings",
		"email":{"enabled":true,"host":"127.0.0.1","port":%d,"username":"u","has_password":true,"from":"cron@example.com","to":"ops@example.com"},
		"telegram":{"enabled":true,"has_bot_token":true,"chat_id":"-200"}}`, smtpPort), saved)
	assert.JSONEq(t, saved, body)

	// The saved password must not be sent to a different server
	code, _ = put(`{` + email("evil.example.com", "") + `}`)
	assert.Equal(t, http.StatusBadRequest, code)

	// Test messages
	code, body = c.do(admin, "POST", "/v1/notifications/telegram/test", "")
	assert.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, waitFor(t, telegram), "/bot"+testBotToken+`/sendMessage {"chat_id":"-200"`)
	code, body = c.do(admin, "POST", "/v1/notifications/email/test", "")
	assert.Equal(t, http.StatusOK, code, body)
	msg := waitFor(t, mail)
	assert.Contains(t, msg, "RCPT TO:<ops@example.com>")
	assert.Contains(t, msg, base64.StdEncoding.EncodeToString([]byte("\x00u\x00mail-pass")))
	code, _ = c.do(admin, "POST", "/v1/notifications/fax/test", "")
	assert.Equal(t, http.StatusNotFound, code)

	// Executions notify both, the owner email wins over the default one
	code, body = c.do(admin, "POST", "/v1/jobs?runoncreate", `{"name":"notified","schedule":"@manually","executor":"none","owner_email":"owner@example.com"}`)
	require.Equal(t, http.StatusCreated, code, body)
	msg = waitFor(t, telegram)
	assert.Contains(t, msg, "Failed: notified")
	assert.Contains(t, msg, "Specified executor is not present")
	msg = waitFor(t, mail)
	assert.Contains(t, msg, "RCPT TO:<owner@example.com>")
	assert.NotContains(t, msg, "ops@example.com")

	// Errors explain the problem without exposing the token
	code, body = put(`{"telegram":{"enabled":true,"chat_id":"@missing"}}`)
	require.Equal(t, http.StatusOK, code, body)
	code, body = c.do(admin, "POST", "/v1/notifications/telegram/test", "")
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Contains(t, body, "chat not found")
	telegramAPIURL = "http://127.0.0.1:1"
	code, body = c.do(admin, "POST", "/v1/notifications/telegram/test", "")
	assert.Equal(t, http.StatusBadGateway, code)
	assert.NotContains(t, body, "secret-token")
	code, _ = c.do(admin, "POST", "/v1/notifications/email/test", "")
	assert.Equal(t, http.StatusBadRequest, code, "email is disabled")
}

// Servers configured with mail options keep working, and show them in the UI.
func TestNotificationSettingsFromConfig(t *testing.T) {
	fakeTelegram(t)
	smtpPort, mail := fakeSMTP(t)
	port := getFreePort(t)
	_, a := setupAPITest(t, port, func(c *Config) {
		c.MailHost, c.MailPort, c.MailFrom = "127.0.0.1", uint16(smtpPort), "cron@example.com"
		c.MailUsername, c.MailPassword = "u", "config-pass"
	})
	t.Cleanup(func() { _ = a.Stop() })
	c := &authClient{t: t, base: "http://localhost:" + port}

	_, body := c.do("", "GET", "/v1/notifications", "")
	assert.Contains(t, body, `"host":"127.0.0.1"`)
	assert.Contains(t, body, `"has_password":true`)
	assert.NotContains(t, body, "config-pass")

	code, _ := c.do("", "POST", "/v1/jobs?runoncreate", `{"name":"legacy","schedule":"@manually","executor":"none","owner_email":"owner@example.com"}`)
	require.Equal(t, http.StatusCreated, code)
	assert.Contains(t, waitFor(t, mail), "RCPT TO:<owner@example.com>")
}

func TestFailedNotificationDoesNotBlockDependentJobs(t *testing.T) {
	telegram := fakeTelegram(t)
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	code, body := c.do(admin, "PUT", "/v1/notifications", `{"telegram":{"enabled":true,"bot_token":"`+testBotToken+`","chat_id":"@missing"}}`)
	require.Equal(t, http.StatusOK, code, body)
	for _, job := range []string{
		`{"name":"parent","schedule":"@manually","executor":"none"}`,
		`{"name":"child","parent_job":"parent","executor":"none"}`,
	} {
		code, body := c.do(admin, "POST", "/v1/jobs", job)
		require.Equal(t, http.StatusCreated, code, body)
	}

	now := time.Now()
	ex := NewExecution("parent")
	ex.StartedAt, ex.FinishedAt, ex.Success, ex.NodeName = now, now, true, "test"
	require.NoError(t, c.agent.GRPCClient.ExecutionDone(c.agent.advertiseRPCAddr(), ex))
	assert.Eventually(t, func() bool {
		_, body := c.do(admin, "GET", "/v1/jobs/child/executions", "")
		return strings.Contains(body, `"job_name":"child"`)
	}, 10*time.Second, 200*time.Millisecond)
	assert.Empty(t, telegram)
}

func TestNotificationsOfJob(t *testing.T) {
	telegram := fakeTelegram(t)
	smtpPort, mail := fakeSMTP(t)
	c := setupAuthTest(t)
	admin := c.mustLogin("admin", testAdminPassword)
	alice := c.createUser(admin, "alice")
	assert.JSONEq(t, `{"email":false,"email_default_recipient":false,"telegram":false}`, c.want(200, alice, "GET", "/v1/notification-types", ""))
	c.want(200, admin, "PUT", "/v1/notifications", fmt.Sprintf(`{"telegram":{"enabled":true,"bot_token":%q,"chat_id":"-1"},
		"email":{"enabled":true,"host":"127.0.0.1","port":%d,"from":"cron@example.com","to":"ops@example.com"}}`, testBotToken, smtpPort))
	assert.JSONEq(t, `{"email":true,"email_default_recipient":true,"telegram":true}`, c.want(200, alice, "GET", "/v1/notification-types", ""))

	for config, field := range map[string]string{
		`"notify_on":"error"`:                     "notify_on",
		`"notify_by":"sms"`:                       "notify_by",
		`"owner_email":"a@example.com; b@x.com"`:  "owner_email",
		`"owner_email":"a@example.com\nBcc: b@x"`: "owner_email",
		`"telegram_chat_id":"my group"`:           "telegram_chat_id",
	} {
		assert.Contains(t, c.want(400, admin, "POST", "/v1/jobs", `{"name":"j","schedule":"@manually","executor":"none",`+config+`}`), `"`+field+`"`)
	}

	// received returns the chats and addresses notified of a result
	received := func(config string, success bool) []string {
		c.want(201, admin, "POST", "/v1/jobs", `{"name":"j","schedule":"@manually","executor":"none"`+config+`}`)
		job, err := c.agent.Store.GetJob(context.Background(), "j", nil)
		require.NoError(t, err)
		require.NoError(t, c.agent.sendPostNotifications(&Execution{JobName: "j", Success: success}, nil, job))
		res := []string{}
		for {
			select {
			case m := <-telegram:
				res = append(res, regexp.MustCompile(`"chat_id":"([^"]*)"`).FindStringSubmatch(m)[1])
			case m := <-mail:
				for _, to := range regexp.MustCompile(`RCPT TO:<([^>]*)>`).FindAllStringSubmatch(m, -1) {
					res = append(res, to[1])
				}
			case <-time.After(100 * time.Millisecond):
				return res
			}
		}
	}
	defaults := []string{"-1", "ops@example.com"}
	both := `,"owner_email":"a@example.com, b@example.com","telegram_chat_id":"-5, @channel"`
	for _, test := range []struct {
		config           string
		success, failure []string
	}{
		{``, defaults, defaults},
		{both, []string{"-5", "@channel", "a@example.com", "b@example.com"}, []string{"-5", "@channel", "a@example.com", "b@example.com"}},
		{both + `,"notify_on":"failure","notify_by":"email"`, nil, []string{"a@example.com", "b@example.com"}},
		{both + `,"notify_on":"success","notify_by":"telegram"`, []string{"-5", "@channel"}, nil},
		{`,"notify_on":"never"`, nil, nil},
	} {
		assert.ElementsMatch(t, test.success, received(test.config, true), test.config)
		assert.ElementsMatch(t, test.failure, received(test.config, false), test.config)
	}
}
