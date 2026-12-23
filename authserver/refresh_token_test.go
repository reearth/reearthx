package authserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/labstack/echo/v4"
	"github.com/reearth/reearthx/appx"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRefreshTokenIsNotAnAPIBearer(t *testing.T) {
	ts := startTokenServer(t, &configRepo{})
	tokens := issueTokens(t, ts.URL)
	refreshed := refresh(t, ts.URL, tokens["refresh_token"])

	assert.Equal(t, http.StatusOK, apiStatus(ts.URL, tokens["access_token"]))
	assert.Equal(t, http.StatusOK, apiStatus(ts.URL, refreshed["access_token"]), "an access token from a refresh is accepted")
	assert.Equal(t, http.StatusUnauthorized, apiStatus(ts.URL, tokens["refresh_token"]), "a refresh token is not an API bearer")
	assert.Equal(t, http.StatusUnauthorized, apiStatus(ts.URL, refreshed["refresh_token"]), "a rotated refresh token is not an API bearer")
}

func TestRefreshTokenWithoutAPIAudienceStillRefreshes(t *testing.T) {
	cr := &configRepo{}
	ts := startTokenServer(t, cr)
	tokens := issueTokens(t, ts.URL)

	var claims map[string]any
	require.NoError(t, json.Unmarshal(lo.Must(base64.RawURLEncoding.DecodeString(strings.Split(tokens["refresh_token"], ".")[1])), &claims))
	claims["aud"] = claims["api_aud"]
	delete(claims, "api_aud")
	_, sigKey, _, err := initKeys([]byte(cr.c.Key), []byte(cr.c.Cert))
	require.NoError(t, err)
	signer := lo.Must(jose.NewSigner(*sigKey, (&jose.SignerOptions{}).WithType("JWT")))
	legacy := lo.Must(lo.Must(signer.Sign(lo.Must(json.Marshal(claims)))).CompactSerialize())

	refreshed := refresh(t, ts.URL, legacy)
	assert.Equal(t, http.StatusOK, apiStatus(ts.URL, refreshed["access_token"]), "a refresh token minted without api_aud yields an access token for the API")
}

func startTokenServer(t *testing.T, cr *configRepo) *httptest.Server {
	t.Helper()
	e := echo.New()
	ts := httptest.NewUnstartedServer(e)
	Endpoint(context.Background(), EndpointConfig{
		URL:             lo.Must(url.Parse("http://" + ts.Listener.Addr().String())),
		WebURL:          lo.Must(url.Parse("https://web.example.com")),
		DefaultClientID: "default-client",
		UserRepo:        &userRepo{},
		ConfigRepo:      cr,
		RequestRepo:     &requestRepo{},
	}, e.Group(""))
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func refresh(t *testing.T, base, refreshToken string) map[string]string {
	t.Helper()
	return tokenResponse(t, send(http.MethodPost, base+"/oauth/token", true, map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     "default-client",
		"refresh_token": refreshToken,
	}, nil))
}

func apiStatus(base, token string) int {
	mw := lo.Must(appx.AuthMiddleware([]appx.JWTProvider{{ISS: base + "/", AUD: []string{base}}}, nil, false))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(rec, req)
	return rec.Code
}

func issueTokens(t *testing.T, base string) map[string]string {
	t.Helper()
	verifier, challenge := randomCodeChallenge()
	res := send(http.MethodGet, base+"/authorize", false, map[string]string{
		"response_type":         "code",
		"client_id":             "default-client",
		"redirect_uri":          "https://web.example.com",
		"scope":                 "openid email profile offline_access",
		"state":                 "s",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, nil)
	id := lo.Must(url.Parse(res.Header.Get("Location"))).Query().Get("id")
	send(http.MethodPost, base+"/api/login", true, map[string]string{"username": "aaa@example.com", "password": "aaa", "id": id}, nil)
	res = send(http.MethodGet, base+"/authorize/callback?id="+id, false, nil, nil)
	code := lo.Must(url.Parse(res.Header.Get("Location"))).Query().Get("code")
	return tokenResponse(t, send(http.MethodPost, base+"/oauth/token", true, map[string]string{
		"grant_type":    "authorization_code",
		"redirect_uri":  "https://web.example.com",
		"client_id":     "default-client",
		"code":          code,
		"code_verifier": verifier,
	}, nil))
}

func tokenResponse(t *testing.T, res *http.Response) map[string]string {
	t.Helper()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var body map[string]any
	require.NoError(t, json.Unmarshal(lo.Must(io.ReadAll(res.Body)), &body))
	return map[string]string{
		"access_token":  body["access_token"].(string),
		"refresh_token": body["refresh_token"].(string),
	}
}
