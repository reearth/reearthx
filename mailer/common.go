package mailer

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/mail"
	"net/textproto"
	"strings"

	"github.com/reearth/reearthx/log"
)

type Mailer interface {
	SendMail(ctx context.Context, toContacts []Contact, subject, plainContent, htmlContent string) error
}

type Contact struct {
	Email string
	Name  string
}

type Config struct {
	Mailer     string
	SMTP       SMTPConfig
	SendGrid   SendGridConfig
	SES        SESConfig
	Cloudflare CloudflareConfig
}

type SendGridConfig struct {
	Email string
	Name  string
	API   string
}

type SMTPConfig struct {
	Host         string
	Port         string
	SMTPUsername string
	Email        string
	Password     string
}

type SESConfig struct {
	Email string
	Name  string
}

type CloudflareConfig struct {
	Email     string
	Name      string
	AccountID string
	APIToken  string
}

// ErrUnknownMailer is returned by NewFromConfig when Config.Mailer names no provider.
var ErrUnknownMailer = errors.New("mailer: unknown mailer")

// New returns the mailer that conf.Mailer names, the logger mailer for an
// unknown name, and nil when the provider fails to start.
//
// Deprecated: use NewFromConfig, which returns both failures as errors.
func New(ctx context.Context, conf *Config) Mailer {
	m, err := NewFromConfig(ctx, conf)
	if errors.Is(err, ErrUnknownMailer) {
		log.Warnfc(ctx, "%v, falling back to logger", err)
		return NewLogger()
	}
	if err != nil {
		log.Errorfc(ctx, "%v", err)
		return nil
	}
	return m
}

// NewFromConfig returns the mailer that conf.Mailer names. An empty name,
// "log" and "logger" select the logger mailer.
func NewFromConfig(ctx context.Context, conf *Config) (Mailer, error) {
	var m Mailer
	switch conf.Mailer {
	case "", "log", "logger":
		m = NewLogger()
	case "sendgrid":
		m = NewSendGrid(conf.SendGrid.Name, conf.SendGrid.Email, conf.SendGrid.API)
	case "smtp":
		m = NewSMTP(conf.SMTP.Host, conf.SMTP.Port, conf.SMTP.SMTPUsername, conf.SMTP.Email, conf.SMTP.Password)
	case "ses":
		var err error
		if m, err = NewSES(ctx, conf.SES.Name, conf.SES.Email); err != nil {
			return nil, err
		}
	case "cloudflare":
		m = NewCloudflare(conf.Cloudflare.Name, conf.Cloudflare.Email, conf.Cloudflare.AccountID, conf.Cloudflare.APIToken)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownMailer, conf.Mailer)
	}
	log.Infofc(ctx, "mailer: %s is used", cmp.Or(conf.Mailer, "logger"))
	return m, nil
}

func verifyEmails(contacts []Contact) ([]string, error) {
	emails := make([]string, 0, len(contacts))
	for _, c := range contacts {
		_, err := mail.ParseAddress(c.Email)
		if err != nil {
			return nil, errors.New("invalid email")
		}
		emails = append(emails, c.Email)
	}

	return emails, nil
}

type message struct {
	to           []string
	from         string
	subject      string
	plainContent string
	htmlContent  string
}

func (m *message) encodeContent() (string, error) {
	buf := bytes.NewBuffer(nil)
	writer := multipart.NewWriter(buf)
	boundary := writer.Boundary()

	altBuffer, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"multipart/alternative; boundary=" + boundary}})
	if err != nil {
		return "", err
	}
	altWriter := multipart.NewWriter(altBuffer)
	err = altWriter.SetBoundary(boundary)
	if err != nil {
		return "", err
	}
	var content io.Writer
	content, err = altWriter.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain"}})
	if err != nil {
		return "", err
	}

	_, err = content.Write([]byte(m.plainContent + "\r\n\r\n"))
	if err != nil {
		return "", err
	}
	content, err = altWriter.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/html"}})
	if err != nil {
		return "", err
	}
	_, err = content.Write([]byte(m.htmlContent + "\r\n"))
	if err != nil {
		return "", err
	}
	_ = altWriter.Close()
	return buf.String(), nil
}

func (m *message) encodeMessage() ([]byte, error) {
	buf := bytes.NewBuffer(nil)
	fmt.Fprintf(buf, "Subject: %s\n", m.subject)
	fmt.Fprintf(buf, "From: %s\n", m.from)
	fmt.Fprintf(buf, "To: %s\n", strings.Join(m.to, ","))
	content, err := m.encodeContent()
	if err != nil {
		return nil, err
	}
	buf.WriteString(content)

	return buf.Bytes(), nil
}

type ToList []Contact

func (l ToList) String() string {
	tos := &strings.Builder{}
	for i, t := range l {
		if t.Name != "" {
			_, _ = tos.WriteString(t.Name)
			if t.Email != "" {
				_, _ = tos.WriteString(" ")
			}
		}
		if t.Email != "" {
			_, _ = tos.WriteString("<")
			_, _ = tos.WriteString(t.Email)
			_, _ = tos.WriteString(">")
		}
		if len(l)-1 > i {
			_, _ = tos.WriteString(", ")
		}
	}
	return tos.String()
}

func logMail(ctx context.Context, to ToList, subject string) {
	log.Infofc(ctx, "mailer: mail sent: recipients: %d, subject length: %d", len(to), len(subject))
}
