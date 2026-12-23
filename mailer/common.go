package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"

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

func New(ctx context.Context, conf *Config) (m Mailer) {
	mt := conf.Mailer
	switch mt {
	case "sendgrid":
		m = NewSendGrid(conf.SendGrid.Name, conf.SendGrid.Email, conf.SendGrid.API)
	case "smtp":
		m = NewSMTP(conf.SMTP.Host, conf.SMTP.Port, conf.SMTP.SMTPUsername, conf.SMTP.Email, conf.SMTP.Password)
	case "ses":
		m = NewSES(ctx, conf.SES.Name, conf.SES.Email)
	case "cloudflare":
		m = NewCloudflare(conf.Cloudflare.Name, conf.Cloudflare.Email, conf.Cloudflare.AccountID, conf.Cloudflare.APIToken)
	default:
		mt = "logger"
		m = NewLogger()
	}
	log.Infofc(ctx, "mailer: %s is used", mt)
	return
}

var errNoRecipients = permanent(errors.New("mailer: no recipients"))

func verifyEmails(contacts []Contact) ([]string, error) {
	emails := make([]string, 0, len(contacts))
	for _, c := range contacts {
		_, err := mail.ParseAddress(c.Email)
		if err != nil {
			return nil, permanent(errors.New("invalid email"))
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

func (m *message) encodeMessage() ([]byte, error) {
	from, err := mail.ParseAddress(m.from)
	if err != nil {
		return nil, fmt.Errorf("invalid sender address: %w", err)
	}
	to := make([]string, 0, len(m.to))
	for _, t := range m.to {
		a, err := mail.ParseAddress(t)
		if err != nil {
			return nil, fmt.Errorf("invalid recipient address: %w", err)
		}
		to = append(to, a.String())
	}

	body := &bytes.Buffer{}
	parts := multipart.NewWriter(body)
	if err := writeTextPart(parts, "text/plain", m.plainContent); err != nil {
		return nil, err
	}
	if err := writeTextPart(parts, "text/html", m.htmlContent); err != nil {
		return nil, err
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}

	buf := &bytes.Buffer{}
	for _, h := range [][2]string{
		{"From", from.String()},
		{"To", strings.Join(to, ", ")},
		{"Subject", mime.QEncoding.Encode("UTF-8", m.subject)},
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", newMessageID(from.Address)},
		{"MIME-Version", "1.0"},
		{"Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": parts.Boundary()})},
	} {
		fmt.Fprintf(buf, "%s: %s\r\n", h[0], h[1])
	}
	buf.WriteString("\r\n")
	buf.Write(body.Bytes())
	return buf.Bytes(), nil
}

func writeTextPart(w *multipart.Writer, mediaType, content string) error {
	p, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {mediaType + "; charset=UTF-8"},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return err
	}
	qp := quotedprintable.NewWriter(p)
	if _, err := qp.Write([]byte(content)); err != nil {
		return err
	}
	return qp.Close()
}

func newMessageID(sender string) string {
	domain := sender[strings.LastIndex(sender, "@")+1:]
	return fmt.Sprintf("<%s@%s>", rand.Text(), domain)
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
