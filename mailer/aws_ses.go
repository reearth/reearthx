package mailer

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/samber/lo"
)

var (
	charSet = "UTF-8"
)

type awsMailer struct {
	sender Contact
	client *ses.Client
}

func NewSES(ctx context.Context, senderName, senderEmail string) (Mailer, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("mailer: ses: load aws config: %w", err)
	}

	return &awsMailer{
		sender: Contact{
			Email: senderEmail,
			Name:  senderName,
		},
		client: ses.NewFromConfig(cfg),
	}, nil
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

	_, err := m.client.SendEmail(ctx, mail)

	if err != nil {
		return err
	}

	logMail(ctx, tos, subject)
	return nil
}

func formatContact(contact Contact) string {
	return fmt.Sprintf("%s <%s>", contact.Name, contact.Email)
}
