package log

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactDuplicateKey(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "no duplicate key",
			in:   `lock held by worker-1 { not a key }`,
			want: `lock held by worker-1 { not a key }`,
		},
		{
			name: "plain value",
			in:   `E11000 duplicate key error collection: db.user index: email_1 dup key: { email: "made.up@example.test" }]`,
			want: `E11000 duplicate key error collection: db.user index: email_1 dup key: { <redacted> }]`,
		},
		{
			name: "unnamed key",
			in:   `index: alias_1 dup key: { : "made-up-team" } tail`,
			want: `index: alias_1 dup key: { <redacted> } tail`,
		},
		{
			name: "collation key",
			in:   `index: email_1 collation: { locale: "en", strength: 2 } dup key: { email: "0x3f4d2d" }`,
			want: `index: email_1 collation: { locale: "en", strength: 2 } dup key: { <redacted> }`,
		},
		{
			name: "brace and escaped quote in the value",
			in:   `dup key: { alias: "made-up-}\"team" } tail`,
			want: `dup key: { <redacted> } tail`,
		},
		{
			name: "nested document",
			in:   `dup key: { owner: { id: "made-up" }, alias: "team" } tail`,
			want: `dup key: { <redacted> } tail`,
		},
		{
			name: "more than one",
			in:   `[dup key: { a: "one" }, dup key: { b: "two" }]`,
			want: `[dup key: { <redacted> }, dup key: { <redacted> }]`,
		},
		{
			name: "unclosed document",
			in:   `index: email_1 dup key: { email: "made.up@exam`,
			want: `index: email_1 dup key: { <redacted> }`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, RedactDuplicateKey(tc.in))
		})
	}
}
