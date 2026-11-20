package servicetoken

import (
	"context"
	"fmt"
)

// ActAsHeader names the subject a client token acts for (ADR-0002 decisions 5
// and 6). Transport sets it only from the Subject attached with WithSubject.
const ActAsHeader = "X-Reearth-Act-As"

const maxSubjectIDLen = 64

type subjectKind int

const (
	noSubject subjectKind = iota
	integrationSubject
	userSubject
)

var subjectKindNames = map[subjectKind]string{
	integrationSubject: "integration",
	userSubject:        "user",
}

// Subject is what a client token acts for. The zero Subject means no subject.
type Subject struct {
	kind subjectKind
	id   string
}

func Integration(id string) (Subject, error) {
	return newSubject(integrationSubject, id)
}

func User(id string) (Subject, error) {
	return newSubject(userSubject, id)
}

func newSubject(k subjectKind, id string) (Subject, error) {
	if err := validateSubjectID(id); err != nil {
		return Subject{}, fmt.Errorf("servicetoken: invalid %s subject: %w", subjectKindNames[k], err)
	}
	return Subject{kind: k, id: id}, nil
}

// validateSubjectID keeps the ID safe to put in a header and free of the ":"
// that separates the kind from the ID.
func validateSubjectID(id string) error {
	if id == "" {
		return fmt.Errorf("empty ID")
	}
	if len(id) > maxSubjectIDLen {
		return fmt.Errorf("ID longer than %d bytes", maxSubjectIDLen)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !('0' <= c && c <= '9' || 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || c == '_' || c == '-') {
			return fmt.Errorf("ID has a character outside [0-9A-Za-z_-] at byte %d", i)
		}
	}
	return nil
}

func (s Subject) IsZero() bool {
	return s.kind == noSubject
}

// String returns the ActAsHeader value, such as "integration:<id>" or "user:<id>".
func (s Subject) String() string {
	if s.IsZero() {
		return ""
	}
	return subjectKindNames[s.kind] + ":" + s.id
}

type subjectKey struct{}

// WithSubject returns a context whose requests through Transport act for s.
func WithSubject(ctx context.Context, s Subject) context.Context {
	return context.WithValue(ctx, subjectKey{}, s)
}

func SubjectFrom(ctx context.Context) (Subject, bool) {
	s, _ := ctx.Value(subjectKey{}).(Subject)
	return s, !s.IsZero()
}
