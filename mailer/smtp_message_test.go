package mailer

import (
	"bufio"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startHELORelay starts an SMTP relay that rejects EHLO, accepts HELO, and
// sends the DATA of the first message, without dot-stuffing, on the channel.
func startHELORelay(t *testing.T) (host, port string, data <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		r := bufio.NewReader(c)
		w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
		w("220 relay")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				w("502 not implemented")
			case strings.HasPrefix(cmd, "HELO"), strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				w("250 ok")
			case cmd == "DATA":
				w("354 go ahead")
				var body strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					body.WriteString(strings.TrimPrefix(l, "."))
				}
				w("250 queued")
				got <- body.String()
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
	return host, port, got
}

func sendViaRelay(t *testing.T, to []Contact, subject, plain, html string) *mail.Message {
	t.Helper()
	host, port, data := startHELORelay(t)
	m := NewSMTP(host, port, "", "from@example.com", "")
	require.NoError(t, m.SendMail(context.Background(), to, subject, plain, html))

	msg, err := mail.ReadMessage(strings.NewReader(<-data))
	require.NoError(t, err)
	return msg
}

type part struct {
	contentType string
	body        string
}

func readAlternativeParts(t *testing.T, msg *mail.Message) []part {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", mediaType)

	var parts []part
	r := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := r.NextRawPart()
		if err == io.EOF {
			return parts
		}
		require.NoError(t, err)
		require.Equal(t, "quoted-printable", p.Header.Get("Content-Transfer-Encoding"))
		body, err := io.ReadAll(quotedprintable.NewReader(p))
		require.NoError(t, err)
		parts = append(parts, part{contentType: p.Header.Get("Content-Type"), body: string(body)})
	}
}

func TestSMTP_SendMail_EncodesMIMEMessage(t *testing.T) {
	subject := "ようこそ Re:Earth へ"
	plain := "こんにちは\r\n" + strings.Repeat("long line ", 20)
	html := `<p style="color:red">こんにちは</p>`

	msg := sendViaRelay(t, []Contact{{Email: "to@example.com"}, {Email: "other@example.org"}}, subject, plain, html)

	assert.Equal(t, "1.0", msg.Header.Get("MIME-Version"))

	gotSubject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	assert.Equal(t, subject, gotSubject)

	from, err := msg.Header.AddressList("From")
	require.NoError(t, err)
	assert.Equal(t, []*mail.Address{{Address: "from@example.com"}}, from)

	to, err := msg.Header.AddressList("To")
	require.NoError(t, err)
	assert.Equal(t, []*mail.Address{{Address: "to@example.com"}, {Address: "other@example.org"}}, to)

	_, err = msg.Header.Date()
	assert.NoError(t, err)

	assert.Equal(t, []part{
		{contentType: "text/plain; charset=UTF-8", body: plain},
		{contentType: "text/html; charset=UTF-8", body: html},
	}, readAlternativeParts(t, msg))
}

func TestSMTP_SendMail_SubjectCannotInjectHeaders(t *testing.T) {
	subject := "hello\r\nBcc: attacker@example.com\r\n\r\ninjected body"

	msg := sendViaRelay(t, []Contact{{Email: "to@example.com"}}, subject, "plain", "html")

	assert.Empty(t, msg.Header.Get("Bcc"))
	assert.Len(t, msg.Header["Subject"], 1)
	gotSubject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	assert.Equal(t, subject, gotSubject)
	assert.Len(t, readAlternativeParts(t, msg), 2)
}
