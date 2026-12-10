package mailer

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogger_SendMail_OmitsBody(t *testing.T) {
	logs := &bytes.Buffer{}
	ctx := log.ContextWith(context.Background(), log.NewWithOutput(logs))

	r, w, err := os.Pipe()
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = stdout })

	sendErr := NewLogger().SendMail(ctx, []Contact{{Name: "Alice", Email: "alice@example.com"}},
		"Reset your password", "plain https://example.com/reset?token=plain-secret", "<a>html-secret</a>")
	require.NoError(t, w.Close())
	os.Stdout = stdout
	printed, err := io.ReadAll(r)
	require.NoError(t, err)

	require.NoError(t, sendErr)
	for _, out := range []string{string(printed), logs.String()} {
		out = strings.ToLower(out)
		for _, s := range []string{"plain-secret", "html-secret", "alice", "reset your password"} {
			assert.NotContains(t, out, s)
		}
	}
	assert.Contains(t, logs.String(), "recipients: 1")
}
