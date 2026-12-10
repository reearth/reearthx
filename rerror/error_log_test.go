package rerror

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/pkg/errors"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	w := &bytes.Buffer{}
	log.SetOutput(w)
	t.Cleanup(func() {
		log.SetOutput(log.DefaultOutput)
	})
	return w
}

func TestErrInternalBy_DuplicateKeyValuesStayOutOfLogs(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		value string
		keeps []string
	}{
		{
			name:  "plain value",
			text:  `write exception: write errors: [E11000 duplicate key error collection: reearthx_test.user index: email_case_insensitive_unique dup key: { email: "made.up@example.test" }]`,
			value: "made.up@example.test",
			keeps: []string{"reearthx_test.user", "email_case_insensitive_unique", "E11000"},
		},
		{
			name:  "unnamed key",
			text:  `E11000 duplicate key error collection: reearthx_test.workspace index: alias_1 dup key: { : "made-up-team" }`,
			value: "made-up-team",
			keeps: []string{"reearthx_test.workspace", "alias_1"},
		},
		{
			name:  "brace and escaped quote in the value",
			text:  `(DuplicateKey) E11000 duplicate key error collection: reearthx_test.workspace index: alias_1 dup key: { alias: "made-up-}\"team" }`,
			value: "team",
			keeps: []string{"reearthx_test.workspace", "alias_1", "DuplicateKey"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			orig := errors.New(tc.text)

			got := ErrInternalByWithContext(context.Background(), fmt.Errorf("save: %w", orig))

			assert.NotContains(t, buf.String(), tc.value)
			for _, k := range tc.keeps {
				assert.Contains(t, buf.String(), k)
			}
			assert.Contains(t, buf.String(), "save: ")
			assert.ErrorIs(t, got, orig)
			assert.Contains(t, errors.Unwrap(got).Error(), tc.value)
		})
	}
}

func TestErrInternalBy_OtherErrorsAreLoggedUnchanged(t *testing.T) {
	buf := captureLog(t)

	_ = ErrInternalByWithContext(context.Background(), errors.New("lock held by worker-1 { not a key }"))

	assert.Contains(t, buf.String(), "internal: lock held by worker-1 { not a key }")
}
