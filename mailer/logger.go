package mailer

import (
	"context"
)

type logger struct{}

func NewLogger() Mailer {
	return &logger{}
}

func (m *logger) SendMail(ctx context.Context, to []Contact, subject, _, _ string) error {
	logMail(ctx, to, subject)
	return nil
}
