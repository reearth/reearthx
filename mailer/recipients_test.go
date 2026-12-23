package mailer

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var twoRecipients = []Contact{
	{Name: "Alice", Email: "alice@example.com"},
	{Name: "Bob", Email: "bob@example.org"},
}

type smtpTransaction struct {
	rcpts []string
	data  string
}

func recordSMTP(t *testing.T) (host, port string, transactions func() []smtpTransaction) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var got []smtpTransaction
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
				w("220 relay")
				var tx smtpTransaction
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.TrimSpace(line)
					upper := strings.ToUpper(cmd)
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"), strings.HasPrefix(upper, "MAIL"):
						w("250 ok")
					case strings.HasPrefix(upper, "RCPT"):
						tx.rcpts = append(tx.rcpts, cmd[len("RCPT TO:"):])
						w("250 ok")
					case upper == "DATA":
						w("354 go ahead")
						var body strings.Builder
						for {
							l, err := r.ReadString('\n')
							if err != nil || l == ".\r\n" {
								break
							}
							body.WriteString(l)
						}
						tx.data = body.String()
						mu.Lock()
						got = append(got, tx)
						mu.Unlock()
						tx = smtpTransaction{}
						w("250 queued")
					case upper == "QUIT":
						w("221 bye")
						return
					default:
						w("500 unknown")
					}
				}
			}()
		}
	}()

	host, port, err = net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	return host, port, func() []smtpTransaction {
		mu.Lock()
		defer mu.Unlock()
		return append([]smtpTransaction{}, got...)
	}
}

func TestSMTP_SendMail_OneMessagePerRecipient(t *testing.T) {
	host, port, transactions := recordSMTP(t)
	m := NewSMTP(host, port, "", "from@example.com", "")

	require.NoError(t, m.SendMail(context.Background(), twoRecipients, "subject", "plain", "html"))

	txs := transactions()
	require.Len(t, txs, 2)
	for i, tx := range txs {
		own, other := twoRecipients[i].Email, twoRecipients[1-i].Email
		assert.Equal(t, []string{"<" + own + ">"}, tx.rcpts)
		assert.Contains(t, tx.data, own)
		assert.NotContains(t, tx.data, other)
	}
}

func TestSES_SendMail_OneMessagePerRecipient(t *testing.T) {
	var mu sync.Mutex
	var destinations [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !assert.NoError(t, r.ParseForm()) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var to []string
		for k, v := range r.PostForm {
			if strings.HasPrefix(k, "Destination.") {
				to = append(to, k+"="+v[0])
			}
		}
		mu.Lock()
		destinations = append(destinations, to)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<SendEmailResponse><SendEmailResult><MessageId>id</MessageId></SendEmailResult></SendEmailResponse>`))
	}))
	defer srv.Close()

	m := &awsMailer{
		sender: Contact{Name: "Re:Earth", Email: "noreply@example.com"},
		client: ses.New(ses.Options{
			Region:       "us-east-1",
			BaseEndpoint: aws.String(srv.URL),
			Credentials:  aws.AnonymousCredentials{},
		}),
	}

	require.NoError(t, m.SendMail(context.Background(), twoRecipients, "subject", "plain", "html"))

	assert.ElementsMatch(t, [][]string{
		{"Destination.ToAddresses.member.1=Alice <alice@example.com>"},
		{"Destination.ToAddresses.member.1=Bob <bob@example.org>"},
	}, destinations)
}

func TestSendMail_NoRecipients(t *testing.T) {
	ctx := context.Background()
	assert.ErrorIs(t, NewSMTP("localhost", "25", "", "from@example.com", "").SendMail(ctx, nil, "s", "p", "h"), errNoRecipients)
	assert.ErrorIs(t, (&awsMailer{}).SendMail(ctx, nil, "s", "p", "h"), errNoRecipients)
	assert.True(t, IsPermanent(errNoRecipients))
}
