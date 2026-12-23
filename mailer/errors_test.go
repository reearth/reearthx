package mailer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/reearth/reearthx/rerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errorStatuses = []int{
	http.StatusBadRequest,
	http.StatusRequestEntityTooLarge,
	http.StatusUnprocessableEntity,
	http.StatusUnauthorized,
	http.StatusForbidden,
	http.StatusNotFound,
	http.StatusRequestTimeout,
	http.StatusTooManyRequests,
	http.StatusInternalServerError,
	http.StatusBadGateway,
	http.StatusServiceUnavailable,
}

func TestIsPermanent(t *testing.T) {
	base := errors.New("boom")

	assert.False(t, IsPermanent(nil))
	assert.False(t, IsPermanent(base))

	err := permanent(base)
	assert.True(t, IsPermanent(err))
	assert.True(t, errors.Is(err, base))
	assert.Equal(t, "boom", err.Error())
	assert.True(t, IsPermanent(fmt.Errorf("send: %w", err)))
	assert.Nil(t, permanent(nil))
}

func TestVerifyEmails_InvalidIsPermanent(t *testing.T) {
	_, err := verifyEmails([]Contact{{Email: "not-an-email"}})
	assert.True(t, IsPermanent(err))
	assert.NotContains(t, err.Error(), "not-an-email")
}

func TestSendGrid_SendMail_Classification(t *testing.T) {
	for _, status := range errorStatuses {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer srv.Close()

			m := NewSendGrid("name", "from@example.com", "key").(*sendgridMailer)
			m.client.BaseURL = srv.URL + "/v3/mail/send"

			err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
			require.Error(t, err)
			assert.Equal(t, status == http.StatusRequestEntityTooLarge, IsPermanent(err))
		})
	}
}

func TestSendGrid_SendMail_TransportErrorIsTransient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()

	m := NewSendGrid("name", "from@example.com", "key").(*sendgridMailer)
	m.client.BaseURL = srv.URL + "/v3/mail/send"

	err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
}

func TestCloudflare_SendMail_ErrorStatusIsTransient(t *testing.T) {
	for _, status := range errorStatuses {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			m := newTestCloudflare(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10001,"message":"failed"}],"messages":[],"result":null}`))
			})

			err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
			require.Error(t, err)
			assert.False(t, IsPermanent(err))
		})
	}
}

func TestCloudflare_SendMail_HTMLErrorPageIsTransient(t *testing.T) {
	m := newTestCloudflare(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<html><body>Access denied</body></html>`))
	})

	err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
}

func TestCloudflare_SendMail_PermanentBounceIsPermanent(t *testing.T) {
	m := newTestCloudflare(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"messages":[],"result":{"delivered":[],"permanent_bounces":["to@example.com"],"queued":[]}}`))
	})

	err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.True(t, IsPermanent(err))
	assert.NotContains(t, err.Error(), "to@example.com")
}

func TestCloudflare_SendMail_TimeoutIsTransient(t *testing.T) {
	m := newTestCloudflare(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := m.SendMail(ctx, []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
}

func TestSES_SendMail_ErrorIsTransient(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   string
	}{
		{"message rejected", http.StatusBadRequest, "MessageRejected"},
		{"invalid parameter", http.StatusBadRequest, "InvalidParameterValue"},
		{"mail from domain not verified", http.StatusBadRequest, "MailFromDomainNotVerifiedException"},
		{"account sending paused", http.StatusBadRequest, "AccountSendingPausedException"},
		{"configuration set sending paused", http.StatusBadRequest, "ConfigurationSetSendingPausedException"},
		{"access denied", http.StatusForbidden, "AccessDenied"},
		{"signature mismatch", http.StatusForbidden, "SignatureDoesNotMatch"},
		{"bad credentials", http.StatusForbidden, "InvalidClientTokenId"},
		{"throttled", http.StatusBadRequest, "Throttling"},
		{"server error", http.StatusInternalServerError, "InternalFailure"},
		{"unavailable", http.StatusServiceUnavailable, "ServiceUnavailable"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/xml")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `<ErrorResponse><Error><Type>Sender</Type><Code>%s</Code><Message>failed</Message></Error><RequestId>req</RequestId></ErrorResponse>`, tc.code)
			}))
			defer srv.Close()

			m := &awsMailer{
				sender: Contact{Email: "from@example.com"},
				client: ses.New(ses.Options{
					Region:           "us-east-1",
					BaseEndpoint:     aws.String(srv.URL),
					Credentials:      aws.AnonymousCredentials{},
					RetryMaxAttempts: 1,
				}),
			}

			err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
			require.Error(t, err)
			assert.False(t, IsPermanent(err))
		})
	}
}

// serveSMTP runs a one-connection SMTP server. reply returns the response to
// each command, or "" for the default.
func serveSMTP(t *testing.T, ehlo string, reply func(cmd string) string) (host, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		r := bufio.NewReader(c)
		w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
		if res := reply("GREETING"); res != "" {
			w(res)
		} else {
			w("220 stub")
		}
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			if res := reply(cmd); res != "" {
				w(res)
				continue
			}
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				w(ehlo)
			case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				w("250 ok")
			case cmd == "DATA":
				w("354 go ahead")
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
				}
				if res := reply("."); res != "" {
					w(res)
				} else {
					w("250 queued")
				}
			case cmd == "QUIT":
				w("221 bye")
				return
			default:
				w("500 unknown")
			}
		}
	}()

	host, port, err = net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	return host, port
}

func TestSMTP_SendMail_Classification(t *testing.T) {
	tests := []struct {
		name      string
		ehlo      string
		username  string
		reply     func(cmd string) string
		permanent bool
	}{
		{
			name:      "unknown recipient",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "550 5.1.1 no such user"),
			permanent: true,
		},
		{
			name:      "unknown recipient in a multiline reply",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "550-5.1.1 no such user\r\n550 5.1.1 check the address"),
			permanent: true,
		},
		{
			name:      "recipient refused without an enhanced status code",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "550 rejected"),
			permanent: false,
		},
		{
			name:      "relay denied",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "554 5.7.1 relay access denied"),
			permanent: false,
		},
		{
			name:      "sending quota exceeded",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "550 5.4.5 daily sending quota exceeded"),
			permanent: false,
		},
		{
			name:      "client refused at greeting",
			ehlo:      "250 stub",
			reply:     replyTo("GREETING", "554 5.7.1 no service"),
			permanent: false,
		},
		{
			name:      "sender rejected",
			ehlo:      "250 stub",
			reply:     replyTo("MAIL", "550 5.7.1 sender not allowed"),
			permanent: false,
		},
		{
			name:      "sender mailbox unknown",
			ehlo:      "250 stub",
			reply:     replyTo("MAIL", "550 5.1.1 no such sender"),
			permanent: false,
		},
		{
			name:      "auth mechanism rejected",
			ehlo:      "250-stub\r\n250 AUTH PLAIN",
			username:  "user",
			reply:     replyTo("AUTH", "504 5.5.4 unrecognized authentication type"),
			permanent: false,
		},
		{
			name:      "mailbox busy",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "451 try again later"),
			permanent: false,
		},
		{
			name:      "unknown recipient reported after the message",
			ehlo:      "250 stub",
			reply:     replyTo(".", "550 5.1.1 no such user"),
			permanent: true,
		},
		{
			name:      "message content rejected",
			ehlo:      "250 stub",
			reply:     replyTo(".", "554 5.6.0 invalid message content"),
			permanent: false,
		},
		{
			name:      "message too large",
			ehlo:      "250 stub",
			reply:     replyTo(".", "552 5.3.4 message too big"),
			permanent: false,
		},
		{
			name:      "recipient limit exceeded",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "550 5.1.90 daily recipient limit exceeded"),
			permanent: false,
		},
		{
			name:      "sender domain rejected at RCPT",
			ehlo:      "250 stub",
			reply:     replyTo("RCPT", "550 5.1.8 sender domain not found"),
			permanent: false,
		},
		{
			name:      "message refused by policy",
			ehlo:      "250 stub",
			reply:     replyTo(".", "554 5.7.1 rejected by policy"),
			permanent: false,
		},
		{
			name:      "transaction refused before the message",
			ehlo:      "250 stub",
			reply:     replyTo("DATA", "554 transaction failed"),
			permanent: false,
		},
		{
			name:      "auth rejected",
			ehlo:      "250-stub\r\n250 AUTH PLAIN",
			username:  "user",
			reply:     replyTo("AUTH", "535 authentication failed"),
			permanent: false,
		},
		{
			name:      "auth required",
			ehlo:      "250 stub",
			reply:     replyTo("MAIL", "530 authentication required"),
			permanent: false,
		},
		{
			name:      "auth temporarily unavailable",
			ehlo:      "250-stub\r\n250 AUTH PLAIN",
			username:  "user",
			reply:     replyTo("AUTH", "454 temporary authentication failure"),
			permanent: false,
		},
		{
			name:      "auth not supported",
			ehlo:      "250 stub",
			username:  "user",
			reply:     func(string) string { return "" },
			permanent: false,
		},
		{
			name:      "server unavailable",
			ehlo:      "250 stub",
			reply:     replyTo("MAIL", "421 shutting down"),
			permanent: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host, port := serveSMTP(t, tc.ehlo, tc.reply)
			password := ""
			if tc.username != "" {
				password = "pass"
			}
			m := NewSMTP(host, port, tc.username, "from@example.com", password)

			err := m.SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
			require.Error(t, err)
			assert.Equal(t, tc.permanent, IsPermanent(err))
		})
	}
}

func replyTo(prefix, res string) func(string) string {
	return func(cmd string) string {
		if prefix != "" && strings.HasPrefix(cmd, prefix) {
			return res
		}
		return ""
	}
}

func TestSMTP_SendMail_ConnectionRefusedIsTransient(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	host, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	_ = ln.Close()

	err = NewSMTP(host, port, "", "from@example.com", "").SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
}

func TestSMTP_SendMail_MissingHostIsTransient(t *testing.T) {
	err := NewSMTP("", "25", "", "from@example.com", "").SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
}

func TestSMTP_SendMail_CRLFInRecipientIsPermanent(t *testing.T) {
	err := sendMail(context.Background(), "127.0.0.1", "1", nil, "from@example.com", []string{"to@example.com\r\nRCPT TO:<x@example.com>"}, nil)
	require.Error(t, err)
	assert.True(t, IsPermanent(err))
}

func TestSMTP_SendMail_CRLFInSenderIsTransient(t *testing.T) {
	err := NewSMTP("127.0.0.1", "1", "", "from@example.com\r\nRCPT TO:<x@example.com>", "").SendMail(context.Background(), []Contact{{Email: "to@example.com"}}, "s", "p", "h")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
}

func TestDirect_Classification(t *testing.T) {
	d := &direct{}

	_, err := d.hosts([]string{"no-at-sign"})
	assert.True(t, IsPermanent(err))

	// send wraps SMTP failures in rerror's internal error; the mark must survive it.
	ctx := context.Background()
	assert.True(t, IsPermanent(rerror.ErrInternalByWithContext(ctx, classifySMTP(&textproto.Error{Code: 550, Msg: "5.1.1 no such user"}))))
	assert.False(t, IsPermanent(rerror.ErrInternalByWithContext(ctx, classifySMTP(&textproto.Error{Code: 451, Msg: "later"}))))
}
