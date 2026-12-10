package mailer

import (
	"errors"
	"net/http"
	"net/textproto"
)

// ErrPermanent marks a send failure caused by the message or its recipients,
// such as an invalid address or a message the provider rejects, so sending it
// again will never succeed. Failures of the sender's account, credentials,
// configuration or provider are never permanent, because they can be fixed
// while the message waits. Errors without the mark are transient.
var ErrPermanent = errors.New("mailer: permanent failure")

// IsPermanent reports whether err is a failure of the message or its
// recipients that a retry will not fix.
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

// permanentStatus reports whether an HTTP status rejects the message itself.
// 401, 403 and 404 are left transient because a bad key, missing permission
// or wrong account ID returns them, and fixing the config makes the same
// message go through.
func permanentStatus(code int) bool {
	switch code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

func classifyHTTPStatus(err error, code int) error {
	if permanentStatus(code) {
		return permanent(err)
	}
	return err
}

// classifySMTP marks 5xx SMTP replies as permanent. 4xx replies are temporary
// by definition (RFC 5321 4.2.1), and network errors carry no reply.
// Authentication replies (RFC 4954) are 5xx but describe the sender's
// credentials, so they stay transient.
func classifySMTP(err error) error {
	var tpErr *textproto.Error
	if !errors.As(err, &tpErr) || tpErr.Code < 500 || tpErr.Code >= 600 {
		return err
	}
	switch tpErr.Code {
	case 530, 534, 535, 538:
		return err
	}
	return permanent(err)
}
