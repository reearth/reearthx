package authserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zitadel/oidc/v3/pkg/op"
)

const (
	authRequestTTL      = 10 * time.Minute
	bindingCookiePrefix = "authsrv_"
	hostOnlyPrefix      = "__Host-"
	bindingKeyLabel     = "reearthx/authserver browser binding v1"
)

type browserBinding struct {
	key      []byte
	secure   bool
	loginURL string
}

func newBrowserBinding(s *Storage, u, webURL *url.URL) browserBinding {
	return browserBinding{key: s.bindingKey(), secure: u.Scheme == "https", loginURL: webURL.String() + "/login"}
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
	if b.secure {
		return hostOnlyPrefix + bindingCookiePrefix + id
	}
	return bindingCookiePrefix + id
}

func (b browserBinding) mac(id string) []byte {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte(id))
	return m.Sum(nil)
}

func (b browserBinding) set(w http.ResponseWriter, id string) {
	b.write(w, id, base64.RawURLEncoding.EncodeToString(b.mac(id)), int(authRequestTTL.Seconds()))
}

func (b browserBinding) clear(w http.ResponseWriter, id string) {
	b.write(w, id, "", -1)
}

func (b browserBinding) write(w http.ResponseWriter, id, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     b.cookieName(id),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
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
				next.ServeHTTP(&loginRedirectWriter{ResponseWriter: w, binding: b}, r)
			case "/authorize/callback":
				if !b.verify(r, r.URL.Query().Get("id")) {
					http.Error(w, "auth request is not bound to this browser", http.StatusBadRequest)
					return
				}
				b.clear(w, r.URL.Query().Get("id"))
				next.ServeHTTP(w, r)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

type loginRedirectWriter struct {
	http.ResponseWriter
	binding browserBinding
}

func (w *loginRedirectWriter) WriteHeader(status int) {
	if status == http.StatusFound {
		if id, ok := w.binding.loginRequestID(w.Header().Get("Location")); ok {
			w.binding.set(w.ResponseWriter, id)
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (b browserBinding) loginRequestID(location string) (string, bool) {
	page, query, _ := strings.Cut(location, "?")
	if page != b.loginURL {
		return "", false
	}
	v, err := url.ParseQuery(query)
	if err != nil || v.Get("id") == "" {
		return "", false
	}
	return v.Get("id"), true
}
