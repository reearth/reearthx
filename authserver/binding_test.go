package authserver

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/oklog/ulid"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/mongox/mongotest"
	"github.com/reearth/reearthx/pgxx"
	"github.com/reearth/reearthx/pgxx/pgxtest"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type browser struct{ c *http.Client }

func newBrowser() browser {
	jar := lo.Must(cookiejar.New(nil))
	return browser{c: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (b browser) get(u string, q url.Values) *http.Response {
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return lo.Must(b.c.Get(u))
}

func (b browser) login(ts *httptest.Server, id string) *http.Response {
	return lo.Must(b.c.PostForm(ts.URL+"/api/login", url.Values{
		"username": {"aaa@example.com"},
		"password": {"aaa"},
		"id":       {id},
	}))
}

func (b browser) callback(ts *httptest.Server, id string) *http.Response {
	return b.get(ts.URL+"/authorize/callback", url.Values{"id": {id}})
}

func (b browser) authorize(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	_, challenge := randomCodeChallenge()
	res := b.get(ts.URL+"/authorize", url.Values{
		"response_type":         {"code"},
		"client_id":             {"default-client"},
		"redirect_uri":          {"https://web.example.com"},
		"scope":                 {"openid email profile offline_access"},
		"state":                 {"s"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	})
	require.Equal(t, http.StatusFound, res.StatusCode)
	id := lo.Must(url.Parse(res.Header.Get("Location"))).Query().Get("id")
	require.NotEmpty(t, id)
	return id
}

func startServer(t *testing.T, rr RequestRepo) *httptest.Server {
	t.Helper()
	e := echo.New()
	ts := httptest.NewUnstartedServer(e)
	Endpoint(context.Background(), EndpointConfig{
		URL:             lo.Must(url.Parse("http://" + ts.Listener.Addr().String())),
		WebURL:          lo.Must(url.Parse("https://web.example.com")),
		DefaultClientID: "default-client",
		UserRepo:        &userRepo{},
		ConfigRepo:      &configRepo{},
		RequestRepo:     rr,
	}, e.Group(""))
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func codeOf(res *http.Response) string {
	return lo.Must(url.Parse(res.Header.Get("Location"))).Query().Get("code")
}

func isCallbackRedirect(res *http.Response) bool {
	return strings.Contains(res.Header.Get("Location"), "/authorize/callback")
}

func expiredRequest() *Request {
	old := ulid.MustNew(ulid.Timestamp(time.Now().Add(-11*time.Minute)), rand.Reader)
	return NewRequest().
		ID(lo.Must(RequestIDFrom(strings.ToLower(old.String())))).
		ClientID("default-client").
		RedirectURI("https://web.example.com").
		ResponseType("code").
		MustBuild()
}

func TestLoginFromAnotherBrowserIsRefused(t *testing.T) {
	ts := startServer(t, &requestRepo{})
	starter, other := newBrowser(), newBrowser()
	id := starter.authorize(t, ts)

	res := other.login(ts, id)
	assert.Equal(t, http.StatusFound, res.StatusCode)
	assert.False(t, isCallbackRedirect(res), "login completed a request started in another browser")
	assert.Empty(t, codeOf(starter.callback(ts, id)), "the starting browser got a code for a login it did not make")
}

func TestCallbackIsSingleUse(t *testing.T) {
	ts := startServer(t, &requestRepo{})
	b := newBrowser()
	id := b.authorize(t, ts)
	require.True(t, isCallbackRedirect(b.login(ts, id)))

	assert.NotEmpty(t, codeOf(b.callback(ts, id)))
	assert.Empty(t, codeOf(b.callback(ts, id)), "a second callback issued another code")
}

func TestCallbackWithoutBindingCookieIsRefused(t *testing.T) {
	ts := startServer(t, &requestRepo{})
	starter, other := newBrowser(), newBrowser()
	id := starter.authorize(t, ts)
	require.True(t, isCallbackRedirect(starter.login(ts, id)))

	res := other.callback(ts, id)
	assert.NotEqual(t, http.StatusFound, res.StatusCode)
	assert.Empty(t, codeOf(res))
	assert.NotEmpty(t, codeOf(starter.callback(ts, id)), "the starting browser can still finish its login")
}

func TestAuthRequestExpires(t *testing.T) {
	ctx := context.Background()
	repos := map[string]func(*testing.T) RequestRepo{
		"memory": func(*testing.T) RequestRepo { return NewMemory() },
		"mongo": func(t *testing.T) RequestRepo {
			r := NewMongo(mongox.NewCollection(mongotest.Connect(t)(t).Collection("auth_request")))
			require.NoError(t, r.Init(ctx))
			return r
		},
		"postgres": func(t *testing.T) RequestRepo {
			r := NewPostgres(pgxx.NewClient(pgxtest.Connect(t)(t)))
			require.NoError(t, r.Init(ctx))
			return r
		},
	}
	for name, newRepo := range repos {
		t.Run(name, func(t *testing.T) {
			rr := newRepo(t)
			ts := startServer(t, rr)
			req := expiredRequest()
			require.NoError(t, rr.Save(ctx, req))

			res := newBrowser().login(ts, req.GetID())
			assert.False(t, isCallbackRedirect(res), "an 11 minute old auth request was completed")

			got, _ := rr.FindByID(ctx, req.ID())
			assert.Nil(t, got, "the expired auth request is still stored")
		})
	}
}

func TestMemoryDropsExpiredRequestsOnSave(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	old := expiredRequest()
	require.NoError(t, m.Save(ctx, old))
	require.NoError(t, m.Save(ctx, NewRequest().NewID().MustBuild()))

	got, _ := m.FindByID(ctx, old.ID())
	assert.Nil(t, got)
}

func TestServerRequiresBrowserBinding(t *testing.T) {
	ctx := context.Background()
	u := lo.Must(url.Parse("https://example.com"))
	web := lo.Must(url.Parse("https://web.example.com"))
	storage := lo.Must(NewStorage(ctx, StorageConfig{
		Domain:       u.String(),
		ClientDomain: web.String(),
		ClientID:     "default-client",
		ConfigRepo:   &configRepo{},
		RequestRepo:  &requestRepo{},
		Issuer:       "https://example.com/",
	}))
	cfg := ServerConfig{Issuer: "https://example.com/", Storage: storage}

	_, err := Server(ctx, cfg)
	assert.Error(t, err)

	cfg.Binding = newBrowserBinding(storage.(*Storage), u, web)
	_, err = Server(ctx, cfg)
	assert.NoError(t, err)
}
