package mailer

import (
	"errors"
	"net/http"
	"net/textproto"
	"strings"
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

// smtpPermanentCodes are the enhanced status codes (RFC 3463) that blame the
// recipient address or the message. Subject 6 (message content) is matched by
// prefix in classifySMTP.
var smtpPermanentCodes = map[string]bool{
	"5.1.1":  true,
	"5.1.2":  true,
	"5.1.3":  true,
	"5.1.6":  true,
	"5.1.10": true,
	"5.2.1":  true,
	"5.2.3":  true,
	"5.3.4":  true,
}

// classifySMTP marks a 5xx reply permanent only when its enhanced status code
// blames the recipient or the message. Call it only on replies to RCPT, DATA
// and the end of the message. A bare 5xx code is also what a relay answers
// for a refused client, a rejected sender, denied relaying or a spent quota,
// so a reply without a listed enhanced code stays transient.
func classifySMTP(err error) error {
	var tpErr *textproto.Error
	if !errors.As(err, &tpErr) || tpErr.Code < 500 || tpErr.Code >= 600 {
		return err
	}
	code, _, _ := strings.Cut(tpErr.Msg, " ")
	if smtpPermanentCodes[code] || strings.HasPrefix(code, "5.6.") {
		return permanent(err)
	}
	return err
}
