package authserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
)

func TestLogoutReturnTo(t *testing.T) {
	e := echo.New()
	Endpoint(context.Background(), EndpointConfig{
		URL:             lo.Must(url.Parse("https://example.com")),
		WebURL:          lo.Must(url.Parse("https://web.example.com")),
		DefaultClientID: "default-client",
		UserRepo:        &userRepo{},
		ConfigRepo:      &configRepo{},
		RequestRepo:     &requestRepo{},
	}, e.Group(""))
	ts := httptest.NewServer(e)
	defer ts.Close()

	tests := map[string]string{
		"https://other.example.net/x":                "https://web.example.com",
		"//other.example.net":                        "https://web.example.com",
		"https://web.example.com@other.example.net/": "https://web.example.com",
		"https://x@web.example.com/":                 "https://web.example.com",
		"http://web.example.com/":                    "https://web.example.com",
		"ftp://web.example.com/":                     "https://web.example.com",
		"":                                           "https://web.example.com",
		"https://web.example.com/?error=x":           "https://web.example.com/?error=x",
		"https://web.example.com/login":              "https://web.example.com/login",
	}
	for _, path := range []string{"/api/logout", "/v2/logout"} {
		for returnTo, want := range tests {
			res := send(http.MethodGet, ts.URL+path, false, map[string]string{"returnTo": returnTo}, nil)
			assert.Equal(t, http.StatusTemporaryRedirect, res.StatusCode, path+" "+returnTo)
			assert.Equal(t, want, res.Header.Get("Location"), path+" "+returnTo)
		}
	}
}
