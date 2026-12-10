package mailer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewFromConfig(t *testing.T) {
	ctx := context.Background()

	for _, name := range []string{"", "log", "logger"} {
		m, err := NewFromConfig(ctx, &Config{Mailer: name})
		require.NoError(t, err, name)
		assert.IsType(t, &logger{}, m, name)
	}

	m, err := NewFromConfig(ctx, &Config{Mailer: "smtp", SMTP: SMTPConfig{Host: "localhost", Port: "25"}})
	require.NoError(t, err)
	assert.IsType(t, &smtpMailer{}, m)

	m, err = NewFromConfig(ctx, &Config{Mailer: "sentgrid"})
	assert.ErrorIs(t, err, ErrUnknownMailer)
	assert.ErrorContains(t, err, `"sentgrid"`)
	assert.Nil(t, m)
}

func TestNew_UnknownNameFallsBackToLogger(t *testing.T) {
	logs := &bytes.Buffer{}
	ctx := log.ContextWith(context.Background(), log.NewWithOutput(logs))

	assert.IsType(t, &logger{}, New(ctx, &Config{Mailer: "sentgrid"}))
	assert.Contains(t, logs.String(), `mailer: unknown mailer: "sentgrid", falling back to logger`)
}

func TestNewSES_ConfigError(t *testing.T) {
	awsConfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(awsConfig, nil, 0o600))
	t.Setenv("AWS_CONFIG_FILE", awsConfig)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", awsConfig)
	t.Setenv("AWS_PROFILE", "no-such-profile")
	ctx := context.Background()

	m, err := NewSES(ctx, "Re:Earth", "noreply@example.com")
	assert.ErrorContains(t, err, "mailer: ses: load aws config")
	assert.Nil(t, m)

	m, err = NewFromConfig(ctx, &Config{Mailer: "ses"})
	assert.Error(t, err)
	assert.Nil(t, m)

	assert.Nil(t, New(ctx, &Config{Mailer: "ses"}))
}
