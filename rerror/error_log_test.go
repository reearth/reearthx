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
	const dupErr = `E11000 duplicate key error collection: reearthx_test.user index: email_case_insensitive_unique dup key: `

	tests := []struct {
		name  string
		text  string
		drops []string
	}{
		{
			name:  "plain value",
			text:  `write exception: write errors: [` + dupErr + `{ email: "made.up@example.test" }]`,
			drops: []string{"made.up@example.test"},
		},
		{
			name:  "unnamed key",
			text:  dupErr + `{ : "made-up-team" }`,
			drops: []string{"made-up-team"},
		},
		{
			name:  "unescaped quote and brace in the value",
			text:  "(DuplicateKey) " + dupErr + `{ email: "made"up}one" } two@example.test`,
			drops: []string{"made", "one", "two@example.test"},
		},
		{
			name:  "found value suffix",
			text:  dupErr + `{ email: "made.up@example.test" } found value: { _id: "made-up-id", email: "other@example.test" }`,
			drops: []string{"made.up@example.test", "made-up-id", "other@example.test"},
		},
		{
			name:  "two duplicate key errors in a bulk write",
			text:  `bulk write exception: write errors: [` + dupErr + `{ email: "made.up@example.test" }, E11000 duplicate key error collection: reearthx_test.workspace index: alias_1 dup key: { alias: "made-up-team" }]`,
			drops: []string{"made.up@example.test", "made-up-team", "reearthx_test.workspace"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			orig := errors.New(tc.text)

			got := ErrInternalByWithContext(context.Background(), fmt.Errorf("save: %w", orig))

			for _, d := range tc.drops {
				assert.NotContains(t, buf.String(), d)
			}
			assert.Contains(t, buf.String(), "save: ")
			assert.Contains(t, buf.String(), "reearthx_test.user")
			assert.Contains(t, buf.String(), "email_case_insensitive_unique")
			assert.ErrorIs(t, got, orig)
			assert.Equal(t, "save: "+tc.text, errors.Unwrap(got).Error())
		})
	}
}

func TestErrInternalBy_OtherErrorsAreLoggedUnchanged(t *testing.T) {
	buf := captureLog(t)

	_ = ErrInternalByWithContext(context.Background(), errors.New("lock held by worker-1 { not a key }"))

	assert.Contains(t, buf.String(), "internal: lock held by worker-1 { not a key }")
}
