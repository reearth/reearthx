package mailer

import (
	"errors"
	"net/textproto"
	"strings"
)

// ErrPermanent marks a send failure that only the message or its recipients can
// cause, such as an invalid address or a message over the provider's size limit,
// so sending it again will never succeed. A failure that the sender's account,
// credentials, configuration or provider can also cause, such as a general bad
// request, is never permanent, because it can be fixed while the message waits.
// Errors without the mark are transient.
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

// smtpPermanentCodes are the enhanced status codes (RFC 3463) that blame the
// recipient address. Size and content codes are left out because a relay's
// own limits or the encoding this package writes can cause them.
var smtpPermanentCodes = map[string]bool{
	"5.1.1":  true,
	"5.1.2":  true,
	"5.1.3":  true,
	"5.1.6":  true,
	"5.1.10": true,
	"5.2.1":  true,
}

// classifySMTP marks a 5xx reply permanent only when its enhanced status code
// blames the recipient. Call it only on replies to RCPT, DATA and the end of
// the message. A bare 5xx code is also what a relay answers for a refused
// client, a rejected sender, denied relaying or a spent quota, so a reply
// without a listed enhanced code stays transient.
func classifySMTP(err error) error {
	var tpErr *textproto.Error
	if !errors.As(err, &tpErr) || tpErr.Code < 500 || tpErr.Code >= 600 {
		return err
	}
	code, _, _ := strings.Cut(tpErr.Msg, " ")
	if smtpPermanentCodes[code] {
		return permanent(err)
	}
	return err
}
