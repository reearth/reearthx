package mailer

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/reearth/reearthx/log"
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
	if len(tos) == 0 {
		return errNoRecipients
	}
	// Send one message per recipient so recipients don't see each other's addresses.
	for _, t := range tos {
		if err := m.send(ctx, t, subject, plainContent, htmlContent); err != nil {
			return err
		}
	}

	logMail(ctx, tos, subject)
	return nil
}

func (m *awsMailer) send(ctx context.Context, to Contact, subject, plainContent, htmlContent string) error {
	mail := &ses.SendEmailInput{
		Destination: &types.Destination{
			ToAddresses: []string{formatContact(to)},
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
	return err
}

func formatContact(contact Contact) string {
	return fmt.Sprintf("%s <%s>", contact.Name, contact.Email)
}
