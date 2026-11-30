package appx

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt"
	"github.com/jarcoal/httpmock"
	"github.com/reearth/reearthx/util"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/square/go-jose.v2"
)

func TestAuthMiddlewareContract(t *testing.T) {
	const iss = "https://example.com/"
	key := lo.Must(rsa.GenerateKey(rand.Reader, 2048))

	httpmock.Activate()
	t.Cleanup(httpmock.DeactivateAndReset)
	httpmock.RegisterResponder(
		http.MethodGet,
		iss+".well-known/openid-configuration",
		util.DR(httpmock.NewJsonResponder(http.StatusOK, map[string]string{"jwks_uri": iss + "jwks"})),
	)
	httpmock.RegisterResponder(
		http.MethodGet,
		iss+"jwks",
		httpmock.NewBytesResponder(http.StatusOK, lo.Must(json.Marshal(jose.JSONWebKeySet{
			Keys: []jose.JSONWebKey{{KeyID: "0", Key: &key.PublicKey, Algorithm: jwt.SigningMethodRS256.Name}},
		}))),
	)

	claims := func(edit func(jwt.MapClaims)) jwt.MapClaims {
		c := jwt.MapClaims{
			"iss": iss,
			"sub": "subsub",
			"aud": []string{"a"},
			"exp": time.Now().Add(time.Hour).Unix(),
		}
		if edit != nil {
			edit(c)
		}
		return c
	}
	signRS256 := func(c jwt.MapClaims) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
		tok.Header["kid"] = "0"
		return lo.Must(tok.SignedString(key))
	}
	signHS256 := func(c jwt.MapClaims) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
		tok.Header["kid"] = "0"
		return lo.Must(tok.SignedString([]byte("shared-secret")))
	}
	signNone := func(c jwt.MapClaims) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodNone, c)
		tok.Header["kid"] = "0"
		return lo.Must(tok.SignedString(jwt.UnsafeAllowNoneSignatureType))
	}

	type outcome struct {
		status   int
		authInfo bool
	}
	refused := outcome{status: http.StatusUnauthorized}
	accepted := outcome{status: http.StatusOK, authInfo: true}

	cases := []struct {
		name     string
		token    string
		required outcome
		optional outcome
	}{
		{"no token", "", outcome{status: http.StatusBadRequest}, outcome{status: http.StatusOK}},
		{"garbage", "not-a-jwt", refused, refused},
		{"wrong iss", signRS256(claims(func(c jwt.MapClaims) { c["iss"] = "https://other.example.net/" })), refused, refused},
		{"wrong aud", signRS256(claims(func(c jwt.MapClaims) { c["aud"] = []string{"other"} })), refused, refused},
		{"alg HS256", signHS256(claims(nil)), refused, refused},
		{"alg none", signNone(claims(nil)), refused, refused},
		{"expired", signRS256(claims(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() })), refused, refused},
		{"valid", signRS256(claims(nil)), accepted, accepted},
		{"no exp is accepted (known gap, revisit by 2027-03-31)", signRS256(claims(func(c jwt.MapClaims) { delete(c, "exp") })), accepted, accepted},
	}

	for _, optional := range []bool{false, true} {
		ctxKey := struct{ name string }{"contract"}
		m, err := AuthMiddleware([]JWTProvider{{ISS: iss, AUD: []string{"a"}, ALG: &jwt.SigningMethodRS256.Name}}, ctxKey, optional)
		require.NoError(t, err)
		h := m(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := r.Context().Value(ctxKey).(AuthInfo); ok {
				w.Header().Set("X-Auth-Info", "present")
			}
			w.WriteHeader(http.StatusOK)
		}))

		for _, tc := range cases {
			t.Run(lo.Ternary(optional, "optional/", "required/")+tc.name, func(t *testing.T) {
				expected := lo.Ternary(optional, tc.optional, tc.required)

				req := httptest.NewRequest(http.MethodGet, "/", nil)
				if tc.token != "" {
					req.Header.Set("Authorization", "Bearer "+tc.token)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				assert.Equal(t, expected.status, rec.Code)
				assert.Equal(t, expected.authInfo, rec.Header().Get("X-Auth-Info") == "present")
			})
		}
	}
}
