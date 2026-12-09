package mailer

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/reearth/reearthx/log"
	"github.com/samber/lo"
)

var (
	charSet = "UTF-8"
)

type awsMailer struct {
	sender Contact
	client *ses.Client
}

func NewSES(ctx context.Context, senderName, senderEmail string) Mailer {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Errorfc(ctx, "mail: filed to load ses config: %+v\n", err)
		return nil
	}

	return &awsMailer{
		sender: Contact{
			Email: senderEmail,
			Name:  senderName,
		},
		client: ses.NewFromConfig(cfg),
	}
}

func (m *awsMailer) SendMail(ctx context.Context, tos []Contact, subject, plainContent, htmlContent string) error {
	mail := &ses.SendEmailInput{
		Destination: &types.Destination{
			CcAddresses: []string{},
			ToAddresses: lo.Map(tos, func(t Contact, _ int) string {
				return formatContact(t)
			}),
		},
		Message: &types.Message{
			Body: &types.Body{
				Html: &types.Content{
					Charset: aws.String(charSet),
					Data:    aws.String(htmlContent),
				},
				Text: &types.Content{
					Charset: aws.String(charSet),
					Data:    aws.String(plainContent),
				},
			},
			Subject: &types.Content{
				Charset: aws.String(charSet),
				Data:    aws.String(subject),
			},
		},
		Source: aws.String(formatContact(m.sender)),
	}

	if _, err := m.client.SendEmail(ctx, mail); err != nil {
		return classifySES(err)
	}

	logMail(ctx, tos, subject)
	return nil
}

// classifySES marks client errors (4xx) as permanent, except the throttling
// and timeout codes the SDK itself treats as retryable.
func classifySES(err error) error {
	if retry.IsErrorThrottles(retry.DefaultThrottles).IsErrorThrottle(err).Bool() ||
		retry.IsErrorRetryables(retry.DefaultRetryables).IsErrorRetryable(err).Bool() {
		return err
	}
	var respErr interface{ HTTPStatusCode() int }
	if errors.As(err, &respErr) {
		return classifyHTTPStatus(err, respErr.HTTPStatusCode())
	}
	return err
}

func formatContact(contact Contact) string {
	return fmt.Sprintf("%s <%s>", contact.Name, contact.Email)
}
