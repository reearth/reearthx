package servicetoken

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubject_String(t *testing.T) {
	i, err := Integration("01jk8w3c5d")
	require.NoError(t, err)
	assert.Equal(t, "integration:01jk8w3c5d", i.String())

	u, err := User("user_A-9")
	require.NoError(t, err)
	assert.Equal(t, "user:user_A-9", u.String())

	ok, err := User(strings.Repeat("a", 64))
	require.NoError(t, err)
	assert.False(t, ok.IsZero())
}

func TestSubject_RejectsInvalidIDs(t *testing.T) {
	for name, id := range map[string]string{
		"empty":     "",
		"too long":  strings.Repeat("a", 65),
		"separator": "a:b",
		"newline":   "a\nX-Other: b",
		"space":     "a b",
		"non-ascii": "ü",
	} {
		t.Run(name, func(t *testing.T) {
			for _, newSubject := range []func(string) (Subject, error){User, Integration} {
				s, err := newSubject(id)
				assert.Error(t, err)
				assert.False(t, s.IsZero(), "an invalid subject is not the zero Subject")
				assert.Empty(t, s.String())
				_, ok := SubjectFrom(WithSubject(context.Background(), s))
				assert.True(t, ok)
			}
		})
	}
}

func TestSubjectFrom(t *testing.T) {
	_, ok := SubjectFrom(context.Background())
	assert.False(t, ok)

	_, ok = SubjectFrom(WithSubject(context.Background(), Subject{}))
	assert.False(t, ok, "the zero Subject is no subject")

	u, err := User("u1")
	require.NoError(t, err)
	got, ok := SubjectFrom(WithSubject(context.Background(), u))
	assert.True(t, ok)
	assert.Equal(t, u, got)
}
