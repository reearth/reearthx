package mongox

import (
	"bytes"
	"context"
	"testing"

	"github.com/reearth/reearthx/log"
	"github.com/reearth/reearthx/usecasex"
	"github.com/stretchr/testify/assert"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/x/mongo/driver"
)

func TestWrapError_DuplicateKeyValuesStayOutOfLogs(t *testing.T) {
	dupKey := mongo.WriteError{
		Code:    11000,
		Message: `E11000 duplicate key error collection: reearthx_test.user index: email_case_insensitive_unique dup key: { email: "made.up@example.test" }`,
	}

	tests := []struct {
		name string
		err  mongo.WriteException
		want func(*testing.T, error)
	}{
		{
			name: "write error",
			err:  mongo.WriteException{WriteErrors: mongo.WriteErrors{dupKey}},
			want: func(t *testing.T, got error) {
				assert.True(t, mongo.IsDuplicateKeyError(got))
			},
		},
		{
			name: "transaction error",
			err: mongo.WriteException{
				WriteErrors: mongo.WriteErrors{dupKey},
				Labels:      []string{driver.TransientTransactionError},
			},
			want: func(t *testing.T, got error) {
				assert.Same(t, usecasex.ErrTransaction, got)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			log.SetOutput(buf)
			t.Cleanup(func() {
				log.SetOutput(log.DefaultOutput)
			})

			got := wrapError(context.Background(), tc.err)

			assert.NotContains(t, buf.String(), "made.up@example.test")
			assert.Contains(t, buf.String(), "reearthx_test.user")
			assert.Contains(t, buf.String(), "email_case_insensitive_unique")
			tc.want(t, got)
		})
	}
}
