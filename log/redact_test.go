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
			want: `E11000 duplicate key error collection: db.user index: email_1 dup key: { <redacted> }`,
		},
		{
			name: "unnamed key",
			in:   `index: alias_1 dup key: { : "made-up-team" }`,
			want: `index: alias_1 dup key: { <redacted> }`,
		},
		{
			name: "collation key",
			in:   `index: email_1 collation: { locale: "en", strength: 2 } dup key: { email: "0x3f4d2d" }`,
			want: `index: email_1 collation: { locale: "en", strength: 2 } dup key: { <redacted> }`,
		},
		{
			name: "unescaped quote and brace in the value",
			in:   `index: alias_1 dup key: { alias: "made"up}one" } two@example.test`,
			want: `index: alias_1 dup key: { <redacted> }`,
		},
		{
			name: "found value suffix",
			in:   `index: email_1 dup key: { email: "made.up@example.test" } found value: { _id: "made-up-id", email: "other@example.test" }`,
			want: `index: email_1 dup key: { <redacted> }`,
		},
		{
			name: "two duplicate key errors in a bulk write",
			in:   `write errors: [E11000 duplicate key error collection: db.user index: email_1 dup key: { email: "made.up@example.test" }, E11000 duplicate key error collection: db.workspace index: alias_1 dup key: { alias: "made-up-team" }]`,
			want: `write errors: [E11000 duplicate key error collection: db.user index: email_1 dup key: { <redacted> }`,
		},
		{
			name: "truncated value",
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
