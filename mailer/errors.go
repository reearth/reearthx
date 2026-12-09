package mailer

import (
	"errors"
	"net/http"
	"net/textproto"
)

// ErrPermanent marks a send failure that a retry will not fix, such as an
// invalid address, a rejected sender or bad credentials. Errors without it are
// transient: a retry may succeed.
var ErrPermanent = errors.New("mailer: permanent failure")

// IsPermanent reports whether err is a send failure that a retry will not fix.
func IsPermanent(err error) bool {
	return errors.Is(err, ErrPermanent)
}

// permanentError keeps the wrapped error's message, so marking an error does
// not change what callers log or match on.
type permanentError struct {
	err error
}

func (e *permanentError) Error() string { return e.err.Error() }

func (e *permanentError) Unwrap() []error { return []error{e.err, ErrPermanent} }

func permanent(err error) error {
	if err == nil || IsPermanent(err) {
		return err
	}
	return &permanentError{err: err}
}

// permanentStatus reports whether an HTTP status means the request will fail
// again unchanged. 408 and 429 ask the client to come back later.
func permanentStatus(code int) bool {
	return code >= 400 && code < 500 &&
		code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
}

func classifyHTTPStatus(err error, code int) error {
	if permanentStatus(code) {
		return permanent(err)
	}
	return err
}

// classifySMTP marks 5xx SMTP replies as permanent. 4xx replies are temporary
// by definition (RFC 5321 4.2.1), and network errors carry no reply.
func classifySMTP(err error) error {
	var tpErr *textproto.Error
	if errors.As(err, &tpErr) && tpErr.Code >= 500 && tpErr.Code < 600 {
		return permanent(err)
	}
	return err
}
