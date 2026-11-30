package authserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/url"
	"time"

	"github.com/zitadel/oidc/pkg/op"
)

const (
	authRequestTTL      = 10 * time.Minute
	bindingCookiePrefix = "authsrv_"
	bindingKeyLabel     = "reearthx/authserver browser binding v1"
)

// browserBinding ties an auth request to the browser that started it with a per-request HMAC cookie.
type browserBinding struct {
	key    []byte
	path   string
	secure bool
}

func newBrowserBinding(s *Storage, u *url.URL) browserBinding {
	path := u.Path
	if path == "" {
		path = "/"
	}
	return browserBinding{key: s.bindingKey(), path: path, secure: u.Scheme == "https"}
}

func (s *Storage) bindingKey() []byte {
	if s.key == nil {
		return nil
	}
	h := sha256.New()
	h.Write([]byte(bindingKeyLabel))
	h.Write(x509.MarshalPKCS1PrivateKey(s.key))
	return h.Sum(nil)
}

func (b browserBinding) cookieName(id string) string {
	return bindingCookiePrefix + id
}

func (b browserBinding) mac(id string) []byte {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte(id))
	return m.Sum(nil)
}

func (b browserBinding) set(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:     b.cookieName(id),
		Value:    base64.RawURLEncoding.EncodeToString(b.mac(id)),
		Path:     b.path,
		MaxAge:   int(authRequestTTL.Seconds()),
		HttpOnly: true,
		Secure:   b.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (b browserBinding) verify(r *http.Request, id string) bool {
	if len(b.key) == 0 || id == "" {
		return false
	}
	c, err := r.Cookie(b.cookieName(id))
	if err != nil {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return false
	}
	return hmac.Equal(got, b.mac(id))
}

func (b browserBinding) interceptor() op.HttpInterceptor {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/authorize":
				next.ServeHTTP(&bindingWriter{ResponseWriter: w, binding: b}, r)
			case "/authorize/callback":
				if !b.verify(r, r.URL.Query().Get("id")) {
					http.Error(w, "auth request is not bound to this browser", http.StatusBadRequest)
					return
				}
				next.ServeHTTP(w, r)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

// bindingWriter sets the binding cookie when /authorize redirects to the login page with a new request id.
type bindingWriter struct {
	http.ResponseWriter
	binding browserBinding
}

func (w *bindingWriter) WriteHeader(status int) {
	if status == http.StatusFound {
		if loc, err := url.Parse(w.Header().Get("Location")); err == nil {
			if id := loc.Query().Get("id"); id != "" {
				w.binding.set(w.ResponseWriter, id)
			}
		}
	}
	w.ResponseWriter.WriteHeader(status)
}
