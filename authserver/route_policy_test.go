package authserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type routeClass string

const (
	publicDiscovery routeClass = "public-discovery"
	anonymousOIDC   routeClass = "anonymous-oidc"
	boundBrowser    routeClass = "bound-browser"
	bearer          routeClass = "bearer"
	tokenEndpoint   routeClass = "token-endpoint"
	m2mOutOfScope   routeClass = "m2m-out-of-scope"
)

var routePolicy = map[string]routeClass{
	"/.well-known/openid-configuration": publicDiscovery,
	"/jwks.json":                        publicDiscovery,
	"/healthz":                          publicDiscovery,
	"/ready":                            publicDiscovery,
	"/authorize":                        anonymousOIDC,
	"/api/logout":                       anonymousOIDC,
	"/v2/logout":                        anonymousOIDC,
	"/api/login":                        boundBrowser,
	"/authorize/callback":               boundBrowser,
	"/userinfo":                         bearer,
	"/oauth/token":                      tokenEndpoint,
	"/oauth/introspect":                 m2mOutOfScope,
	"/revoke":                           m2mOutOfScope,
}

type routeOutcome struct {
	Method       string     `json:"method"`
	Path         string     `json:"path"`
	Class        routeClass `json:"class"`
	Status       int        `json:"status"`
	LocationHost string     `json:"location_host,omitempty"`
}

func anonymousOutcomeFits(o routeOutcome) bool {
	switch o.Class {
	case bearer, tokenEndpoint, m2mOutOfScope:
		return o.Status >= http.StatusBadRequest
	case boundBrowser:
		return o.Status >= http.StatusBadRequest || o.LocationHost == "web.example.com"
	default:
		return true
	}
}

const routesSnapshot = "testdata/routes.snapshot.json"

func TestRoutePolicy(t *testing.T) {
	e := echo.New()
	Endpoint(context.Background(), EndpointConfig{
		Issuer:          "https://example.com/",
		URL:             lo.Must(url.Parse("https://example.com")),
		WebURL:          lo.Must(url.Parse("https://web.example.com")),
		DefaultClientID: "default-client",
		UserRepo:        &userRepo{},
		ConfigRepo:      &configRepo{},
		RequestRepo:     NewMemory(),
	}, e.Group(""))
	ts := httptest.NewServer(e)
	t.Cleanup(ts.Close)

	anonymous := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	seen := map[string]bool{}
	var got []routeOutcome
	for _, r := range e.Routes() {
		key := r.Method + " " + r.Path
		if seen[key] {
			continue
		}
		seen[key] = true

		class, ok := routePolicy[r.Path]
		if !assert.Truef(t, ok, "route %s is not in routePolicy; classify it before mounting it", key) {
			continue
		}

		req := lo.Must(http.NewRequest(r.Method, ts.URL+r.Path, nil))
		res, err := anonymous.Do(req)
		require.NoError(t, err, key)
		_ = res.Body.Close()

		o := routeOutcome{Method: r.Method, Path: r.Path, Class: class, Status: res.StatusCode}
		if loc := res.Header.Get("Location"); loc != "" {
			o.LocationHost = lo.Must(url.Parse(loc)).Host
		}
		assert.Truef(t, anonymousOutcomeFits(o), "%s is classed %s but answered an anonymous request with %d %s", key, class, o.Status, o.LocationHost)
		got = append(got, o)
	}

	for path := range routePolicy {
		assert.Truef(t, lo.ContainsBy(got, func(o routeOutcome) bool { return o.Path == path }), "routePolicy lists %s, which is no longer mounted", path)
	}

	sort.Slice(got, func(i, j int) bool {
		if got[i].Path != got[j].Path {
			return got[i].Path < got[j].Path
		}
		return got[i].Method < got[j].Method
	})
	actual := append(lo.Must(json.MarshalIndent(got, "", "  ")), '\n')

	if os.Getenv("UPDATE_ROUTES") == "1" {
		require.NoError(t, os.MkdirAll(filepath.Dir(routesSnapshot), 0o755))
		require.NoError(t, os.WriteFile(routesSnapshot, actual, 0o644))
		return
	}

	want, err := os.ReadFile(routesSnapshot)
	require.NoError(t, err, "missing %s; run UPDATE_ROUTES=1 go test ./authserver -run TestRoutePolicy", routesSnapshot)
	assert.Equal(t, string(want), string(actual), "anonymous route outcomes changed; review the diff, then run UPDATE_ROUTES=1 go test ./authserver -run TestRoutePolicy")
}
