package mailer

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/aws/smithy-go"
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

// sesPermanentCodes are the SendEmail error codes that reject the message or
// its recipients. MessageRejected is left out because SES also returns it for
// an unverified sender identity and for a sandbox account. Codes about the
// account, identity or configuration set stay transient.
var sesPermanentCodes = map[string]bool{
	"InvalidParameterValue": true,
}

// classifySES marks an error permanent only when SES itself answered
// SendEmail with a code in sesPermanentCodes. A nested operation error, such
// as an STS call made to fetch credentials, is not an SES answer.
func classifySES(err error) error {
	var opErr *smithy.OperationError
	if !errors.As(err, &opErr) || opErr.Service() != ses.ServiceID {
		return err
	}
	var nested *smithy.OperationError
	if errors.As(opErr.Err, &nested) {
		return err
	}
	var apiErr smithy.APIError
	if errors.As(opErr.Err, &apiErr) && sesPermanentCodes[apiErr.ErrorCode()] {
		return permanent(err)
	}
	return err
}

func formatContact(contact Contact) string {
	return fmt.Sprintf("%s <%s>", contact.Name, contact.Email)
}
