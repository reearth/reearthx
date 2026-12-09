package servicetoken

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeIdP struct {
	t             *testing.T
	key           *rsa.PublicKey
	srv           *httptest.Server
	fetches       atomic.Int32
	expiresIn     int64
	responseDelay time.Duration

	mu         sync.Mutex
	assertions []jwt.MapClaims
	headers    []map[string]any
	forms      []map[string]string
}

func newFakeIdP(t *testing.T, key *rsa.PublicKey) *fakeIdP {
	f := &fakeIdP{t: t, key: key, expiresIn: 3600}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) tokenURL() string { return f.srv.URL + "/oauth/token" }

func (f *fakeIdP) serve(w http.ResponseWriter, r *http.Request) {
	n := f.fetches.Add(1)
	time.Sleep(f.responseDelay)
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tok, err := jwt.Parse(r.PostForm.Get("client_assertion"), func(*jwt.Token) (any, error) { return f.key, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithoutClaimsValidation())
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	f.assertions = append(f.assertions, tok.Claims.(jwt.MapClaims))
	f.headers = append(f.headers, tok.Header)
	form := map[string]string{}
	for k := range r.PostForm {
		form[k] = r.PostForm.Get(k)
	}
	f.forms = append(f.forms, form)
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": fmt.Sprintf("token-%d", n),
		"token_type":   "Bearer",
		"expires_in":   f.expiresIn,
	})
}

func newSource(t *testing.T) (*Source, *fakeIdP) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	idp := newFakeIdP(t, &key.PublicKey)
	s, err := New(Config{TokenURL: idp.tokenURL(), ClientID: "svc-flow", Audience: "https://accounts", Key: key, KeyID: "k1"})
	require.NoError(t, err)
	return s, idp
}

func TestSource_ConcurrentCallersShareOneFetch(t *testing.T) {
	s, idp := newSource(t)
	idp.responseDelay = 20 * time.Millisecond
	var wg sync.WaitGroup
	got := make([]string, 50)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tok, err := s.Token(context.Background())
			assert.NoError(t, err)
			got[i] = tok
		}(i)
	}
	wg.Wait()
	assert.Equal(t, int32(1), idp.fetches.Load())
	for _, tok := range got {
		assert.Equal(t, "token-1", tok)
	}
}

func TestSource_RefetchesShortlyBeforeExpiry(t *testing.T) {
	s, idp := newSource(t)
	clock := useFakeClock(s)

	tok, err := s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok)

	clock.Advance(58 * time.Minute)
	tok, _ = s.Token(context.Background())
	assert.Equal(t, "token-1", tok, "still cached two minutes before expiry")
	assert.Equal(t, int32(1), idp.fetches.Load())

	clock.Advance(90 * time.Second)
	tok, _ = s.Token(context.Background())
	assert.Equal(t, "token-1", tok, "served while the refresh runs")
	waitForIdle(t, s)
	tok, _ = s.Token(context.Background())
	assert.Equal(t, "token-2", tok, "refetched inside the refresh window")
	assert.Equal(t, int32(2), idp.fetches.Load())
}

func TestSource_AssertionClaims(t *testing.T) {
	s, idp := newSource(t)
	before := time.Now().Add(-time.Second)
	now := time.Now()
	s.now = func() time.Time { return now }
	_, err := s.Token(context.Background())
	require.NoError(t, err)
	now = now.Add(2 * time.Hour)
	_, err = s.Token(context.Background())
	require.NoError(t, err)

	require.Len(t, idp.assertions, 2)
	c := idp.assertions[0]
	assert.Equal(t, "svc-flow", c["iss"])
	assert.Equal(t, "svc-flow", c["sub"])
	assert.Equal(t, []any{idp.tokenURL()}, c["aud"])
	exp, err := c.GetExpirationTime()
	require.NoError(t, err)
	assert.True(t, exp.After(before) && exp.Before(time.Now().Add(assertionLifetime+time.Second)))
	assert.NotEmpty(t, c["jti"])
	assert.NotEqual(t, c["jti"], idp.assertions[1]["jti"], "jti is unique per request")
	assert.Equal(t, "k1", idp.headers[0]["kid"])

	f := idp.forms[0]
	assert.Equal(t, "client_credentials", f["grant_type"])
	assert.Equal(t, clientAssertionType, f["client_assertion_type"])
	assert.Equal(t, "https://accounts", f["audience"])
	assert.NotContains(t, f, "client_secret")
}

func TestSource_TokenEndpointError(t *testing.T) {
	clientKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	wrongKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	idp := newFakeIdP(t, &wrongKey.PublicKey)
	s, err := New(Config{TokenURL: idp.tokenURL(), ClientID: "c", Audience: "a", Key: clientKey})
	require.NoError(t, err)
	_, err = s.Token(context.Background())
	assert.ErrorContains(t, err, "401")
}

func TestSource_TokenEndpointErrorCarriesOnlyTheOAuthCode(t *testing.T) {
	tests := []struct {
		name     string
		body     func(assertion string) string
		wantCode string
	}{
		{
			name: "OAuth error with a description",
			body: func(a string) string {
				return `{"error":"invalid_client","error_description":"bad assertion ` + a + `\nlevel=info msg=forged"}`
			},
			wantCode: "invalid_client",
		},
		{name: "error code with a line break", body: func(string) string { return `{"error":"invalid_client\nlevel=info"}` }},
		{name: "error code with upper case", body: func(string) string { return `{"error":"Invalid_Client"}` }},
		{name: "error code too long", body: func(string) string { return `{"error":"` + strings.Repeat("a", 65) + `"}` }},
		{name: "plain text echoing the assertion", body: func(a string) string { return "bad assertion: " + a + "\nlevel=info msg=forged" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			var assertion string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				assertion = r.PostForm.Get("client_assertion")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, tt.body(assertion))
			}))
			defer srv.Close()
			s, err := New(Config{TokenURL: srv.URL, ClientID: "c", Audience: "a", Key: key})
			require.NoError(t, err)

			_, err = s.Token(context.Background())
			require.Error(t, err)
			msg := err.Error()
			assert.Contains(t, msg, "401")
			assert.NotContains(t, msg, assertion[:20])
			assert.NotContains(t, msg, "\n")
			assert.NotContains(t, msg, "level=info")
			assert.NotContains(t, msg, "bad assertion")
			if tt.wantCode != "" {
				assert.Contains(t, msg, tt.wantCode)
			} else {
				assert.NotContains(t, strings.ToLower(msg), "invalid_client")
				assert.NotContains(t, msg, "aaaa")
			}
		})
	}
}

func TestSource_TokenRequestDoesNotFollowRedirects(t *testing.T) {
	for _, tt := range []struct {
		name   string
		client *http.Client
	}{
		{name: "default client"},
		{name: "caller's client", client: &http.Client{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			var forwarded atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				forwarded.Add(1)
				_, _ = io.WriteString(w, `{"access_token":"other-token","expires_in":3600}`)
			}))
			defer other.Close()
			idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+"/token", http.StatusTemporaryRedirect)
			}))
			defer idp.Close()
			s, err := New(Config{TokenURL: idp.URL, ClientID: "c", Audience: "a", Key: key, HTTPClient: tt.client})
			require.NoError(t, err)

			tok, err := s.Token(context.Background())
			assert.ErrorContains(t, err, "307")
			assert.Empty(t, tok)
			assert.Zero(t, forwarded.Load(), "the assertion is not sent to the redirect target")
			if tt.client != nil {
				assert.Nil(t, tt.client.CheckRedirect, "the caller's client is not modified")
			}
		})
	}
}

func TestTransport_AddsServiceTokenOnlyWithoutUser(t *testing.T) {
	s, _ := newSource(t)
	var seen []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
	}))
	defer api.Close()
	c := &http.Client{Transport: newTransport(t, s, api.URL, nil)}

	req, _ := http.NewRequest(http.MethodPost, api.URL, nil)
	_, err := c.Do(req)
	require.NoError(t, err)

	req, _ = http.NewRequest(http.MethodPost, api.URL, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	_, err = c.Do(req)
	require.NoError(t, err)

	assert.Equal(t, []string{"Bearer token-1", "Bearer user-token"}, seen)
}

func TestSource_WaiterHonoursItsOwnContext(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer hang.Close()
	defer close(release)
	s, err := New(Config{TokenURL: hang.URL, ClientID: "c", Audience: "a", Key: key, HTTPClient: &http.Client{}})
	require.NoError(t, err)

	go func() { _, _ = s.Token(context.Background()) }()
	time.Sleep(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.Token(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(time.Second):
		t.Fatal("waiter blocked past its own deadline")
	}
}

func TestSource_CachesShortLivedTokens(t *testing.T) {
	s, idp := newSource(t)
	idp.expiresIn = int64(defaultRefreshEarly / time.Second)
	for range 3 {
		_, err := s.Token(context.Background())
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), idp.fetches.Load())
}

func newTransport(t *testing.T, s *Source, accountsURL string, base http.RoundTripper) *Transport {
	t.Helper()
	tr, err := NewTransport(s, accountsURL, base)
	require.NoError(t, err)
	return tr
}

type recordingTransport struct {
	reqs []*http.Request
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.reqs = append(r.reqs, req)
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
}

func TestTransport_Routes(t *testing.T) {
	user, err := User("u1")
	require.NoError(t, err)
	integration, err := Integration("i1")
	require.NoError(t, err)

	tests := []struct {
		name          string
		authorization string
		subject       Subject
		wantAuth      string
		wantActAs     string
	}{
		{name: "user token passes through", authorization: "Bearer user-token", wantAuth: "Bearer user-token"},
		{name: "anonymous client", wantAuth: "Bearer token-1"},
		{name: "client acting for an integration", subject: integration, wantAuth: "Bearer token-1", wantActAs: "integration:i1"},
		{name: "client acting for a user", subject: user, wantAuth: "Bearer token-1", wantActAs: "user:u1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newSource(t)
			base := &recordingTransport{}
			ctx := context.Background()
			if !tt.subject.IsZero() {
				ctx = WithSubject(ctx, tt.subject)
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://accounts.invalid", nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			req.Header.Set(ActAsHeader, "user:forged")

			res, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
			require.NoError(t, err)
			_ = res.Body.Close()

			require.Len(t, base.reqs, 1)
			got := base.reqs[0].Header
			assert.Equal(t, tt.wantAuth, got.Get("Authorization"))
			assert.Equal(t, tt.wantActAs, strings.Join(got.Values(ActAsHeader), ","), "a caller-set header never reaches the base transport")
			assert.Equal(t, "user:forged", req.Header.Get(ActAsHeader), "the caller's request is not modified")
		})
	}
}

func TestTransport_RejectsUserTokenWithSubject(t *testing.T) {
	s, idp := newSource(t)
	base := &recordingTransport{}
	u, err := User("u1")
	require.NoError(t, err)
	body := &closeTracker{Reader: strings.NewReader("{}")}
	req, _ := http.NewRequestWithContext(WithSubject(context.Background(), u), http.MethodPost, "http://accounts.invalid", body)
	req.Header.Set("Authorization", "Bearer user-token")

	_, err = newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
	assert.ErrorIs(t, err, ErrSubjectWithUserToken)
	assert.Empty(t, base.reqs, "nothing is sent")
	assert.Zero(t, idp.fetches.Load(), "no client token is fetched")
	assert.True(t, body.closed)
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error { c.closed = true; return nil }

func TestTransport_ClosesBodyWhenTokenFails(t *testing.T) {
	clientKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	wrongKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	idp := newFakeIdP(t, &wrongKey.PublicKey)
	s, err := New(Config{TokenURL: idp.tokenURL(), ClientID: "c", Audience: "a", Key: clientKey})
	require.NoError(t, err)

	body := &closeTracker{Reader: strings.NewReader("{}")}
	req, _ := http.NewRequest(http.MethodPost, "http://accounts.invalid", body)
	_, err = newTransport(t, s, "http://accounts.invalid", nil).RoundTrip(req)
	assert.Error(t, err)
	assert.True(t, body.closed)
}

func TestSource_HungFetchDoesNotWedgeTheSource(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	idp := newFakeIdP(t, &key.PublicKey)
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		idp.serve(w, r)
	}))
	defer srv.Close()
	defer close(release)

	s, err := New(Config{TokenURL: srv.URL, ClientID: "svc-flow", Audience: "https://accounts", Key: key, HTTPClient: &http.Client{}})
	require.NoError(t, err)
	s.fetchTimeout = 100 * time.Millisecond

	_, err = s.Token(context.Background())
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	tok, err := s.Token(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, tok)
	assert.Equal(t, int32(2), hits.Load())
}

func TestTransport_RefusesCrossHostRedirect(t *testing.T) {
	user, err := User("u1")
	require.NoError(t, err)
	tests := []struct {
		name          string
		authorization string
		subject       Subject
	}{
		{name: "user token", authorization: "Bearer user-token"},
		{name: "anonymous client"},
		{name: "client acting for a user", subject: user},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newSource(t)
			var leaked atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
			defer other.Close()
			otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, otherURL+"/steal", http.StatusFound)
			}))
			defer api.Close()
			c := &http.Client{Transport: newTransport(t, s, api.URL, nil)}

			ctx := context.Background()
			if !tt.subject.IsZero() {
				ctx = WithSubject(ctx, tt.subject)
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, api.URL, nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			_, err := c.Do(req)
			assert.ErrorIs(t, err, ErrOtherOrigin)
			assert.Zero(t, leaked.Load(), "the redirect target receives no request")
		})
	}
}

func TestTransport_FollowsSameOriginRedirect(t *testing.T) {
	s, idp := newSource(t)
	var got string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		got = r.Header.Get("Authorization")
	}))
	defer api.Close()
	c := &http.Client{Transport: newTransport(t, s, api.URL+"/api", nil)}

	req, _ := http.NewRequest(http.MethodGet, api.URL+"/old", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	res, err := c.Do(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, "Bearer user-token", got)
	assert.Zero(t, idp.fetches.Load())
}

func TestTransport_RefusesOtherOrigins(t *testing.T) {
	for _, target := range []string{
		"http://accounts.invalid:8080/api",
		"https://accounts.invalid/api",
		"http://other.invalid/api",
	} {
		for _, authorization := range []string{"", "Bearer user-token"} {
			t.Run(target+" "+authorization, func(t *testing.T) {
				s, idp := newSource(t)
				base := &recordingTransport{}
				body := &closeTracker{Reader: strings.NewReader("{}")}
				req, _ := http.NewRequest(http.MethodPost, target, body)
				if authorization != "" {
					req.Header.Set("Authorization", authorization)
				}

				_, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
				assert.ErrorIs(t, err, ErrOtherOrigin)
				assert.Empty(t, base.reqs, "nothing is sent")
				assert.Zero(t, idp.fetches.Load(), "no client token is fetched")
				assert.True(t, body.closed)
			})
		}
	}
}

func TestTransport_OriginIgnoresCaseAndDefaultPort(t *testing.T) {
	s, _ := newSource(t)
	base := &recordingTransport{}
	req, _ := http.NewRequest(http.MethodGet, "HTTP://Accounts.Invalid:80/api", nil)
	res, err := newTransport(t, s, "http://accounts.invalid/", base).RoundTrip(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Len(t, base.reqs, 1)
}

func TestNewTransport_RejectsBadAccountsURL(t *testing.T) {
	s, _ := newSource(t)
	for _, raw := range []string{"", "accounts.invalid", "/api", "ftp://accounts.invalid", "http://user:pw@accounts.invalid", "http://", "://x"} {
		t.Run(raw, func(t *testing.T) {
			tr, err := NewTransport(s, raw, nil)
			assert.Error(t, err)
			assert.Nil(t, tr)
		})
	}
	_, err := NewTransport(nil, "http://accounts.invalid", nil)
	assert.Error(t, err)
}

func TestTransport_ZeroValueSendsNothing(t *testing.T) {
	body := &closeTracker{Reader: strings.NewReader("{}")}
	req, _ := http.NewRequest(http.MethodPost, "http://accounts.invalid", body)
	_, err := (&Transport{}).RoundTrip(req)
	assert.ErrorIs(t, err, ErrOtherOrigin)
	assert.True(t, body.closed)
}

func TestTransport_NonCanonicalHeaderKeys(t *testing.T) {
	user, err := User("u1")
	require.NoError(t, err)

	t.Run("a raw act-as key never reaches the base transport", func(t *testing.T) {
		s, _ := newSource(t)
		base := &recordingTransport{}
		req, _ := http.NewRequest(http.MethodGet, "http://accounts.invalid", nil)
		req.Header["x-reearth-act-as"] = []string{"user:victim"}
		req.Header["X-REEARTH-ACT-AS"] = []string{"user:victim"}

		res, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
		require.NoError(t, err)
		_ = res.Body.Close()
		require.Len(t, base.reqs, 1)
		for k, v := range base.reqs[0].Header {
			assert.False(t, strings.EqualFold(k, ActAsHeader), "header %q=%q was forwarded", k, v)
		}
		assert.Equal(t, "Bearer token-1", base.reqs[0].Header.Get("Authorization"))
	})

	t.Run("a raw authorization key with a subject is rejected", func(t *testing.T) {
		s, idp := newSource(t)
		base := &recordingTransport{}
		req, _ := http.NewRequestWithContext(WithSubject(context.Background(), user), http.MethodGet, "http://accounts.invalid", nil)
		req.Header["authorization"] = []string{"Bearer user-token"}

		_, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
		assert.ErrorIs(t, err, ErrSubjectWithUserToken)
		assert.Empty(t, base.reqs)
		assert.Zero(t, idp.fetches.Load())
	})

	t.Run("a raw authorization key without a subject passes through alone", func(t *testing.T) {
		s, idp := newSource(t)
		base := &recordingTransport{}
		req, _ := http.NewRequest(http.MethodGet, "http://accounts.invalid", nil)
		req.Header["authorization"] = []string{"Bearer user-token"}

		res, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
		require.NoError(t, err)
		_ = res.Body.Close()
		require.Len(t, base.reqs, 1)
		assert.Equal(t, http.Header{"authorization": {"Bearer user-token"}}, base.reqs[0].Header)
		assert.Zero(t, idp.fetches.Load())
	})

	t.Run("an empty raw authorization key is replaced by the client token", func(t *testing.T) {
		s, _ := newSource(t)
		base := &recordingTransport{}
		req, _ := http.NewRequest(http.MethodGet, "http://accounts.invalid", nil)
		req.Header["authorization"] = []string{""}

		res, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
		require.NoError(t, err)
		_ = res.Body.Close()
		require.Len(t, base.reqs, 1)
		assert.Equal(t, http.Header{"Authorization": {"Bearer token-1"}}, base.reqs[0].Header)
	})
}

func newSourceWithExpiry(t *testing.T, expiresIn string, cfg Config) (*Source, *atomic.Int32) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var fetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := fetches.Add(1)
		_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":%s}`, n, expiresIn)
	}))
	t.Cleanup(srv.Close)
	cfg.TokenURL, cfg.ClientID, cfg.Audience, cfg.Key = srv.URL, "c", "a", key
	s, err := New(cfg)
	require.NoError(t, err)
	return s, &fetches
}

func TestSource_CapsTokenLifetimeAtOneDay(t *testing.T) {
	for _, expiresIn := range []string{"9000000000", "9300000000", "27000000000"} {
		t.Run(expiresIn, func(t *testing.T) {
			s, fetches := newSourceWithExpiry(t, expiresIn, Config{})
			now := time.Now()
			s.now = func() time.Time { return now }

			for range 3 {
				tok, err := s.Token(context.Background())
				require.NoError(t, err)
				assert.Equal(t, "token-1", tok)
			}
			assert.Equal(t, int32(1), fetches.Load(), "the token is cached")

			now = now.Add(24 * time.Hour)
			tok, err := s.Token(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "token-2", tok, "the token is replaced within a day")
		})
	}
}

func TestSource_RejectsNonPositiveExpiresIn(t *testing.T) {
	for _, expiresIn := range []string{"0", "-1", "-9300000000"} {
		t.Run(expiresIn, func(t *testing.T) {
			s, _ := newSourceWithExpiry(t, expiresIn, Config{})
			tok, err := s.Token(context.Background())
			assert.Error(t, err)
			assert.Empty(t, tok)
		})
	}
}

func TestNew_RejectsNegativeRefreshEarly(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s, err := New(Config{TokenURL: "http://idp.invalid", ClientID: "c", Audience: "a", Key: key, RefreshEarly: -time.Hour})
	assert.Error(t, err)
	assert.Nil(t, s)
}

type opaqueSigner struct{ crypto.Signer }

func TestNew_EnforcesKeyPolicy(t *testing.T) {
	rsa1024, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p224, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	require.NoError(t, err)
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"t","expires_in":3600}`)
	}))
	defer idp.Close()

	tests := []struct {
		name   string
		key    crypto.Signer
		method jwt.SigningMethod
		ok     bool
	}{
		{name: "RSA 2048", key: rsa2048, ok: true},
		{name: "RSA 2048 with RS384", key: rsa2048, method: jwt.SigningMethodRS384, ok: true},
		{name: "P-256", key: p256, ok: true},
		{name: "P-256 with ES256", key: p256, method: jwt.SigningMethodES256, ok: true},
		{name: "RSA 1024", key: rsa1024},
		{name: "P-224", key: p224},
		{name: "P-384", key: p384},
		{name: "Ed25519", key: ed},
		{name: "opaque signer", key: opaqueSigner{rsa2048}},
		{name: "RSA with ES256", key: rsa2048, method: jwt.SigningMethodES256},
		{name: "RSA with PS256", key: rsa2048, method: jwt.SigningMethodPS256},
		{name: "P-256 with RS256", key: p256, method: jwt.SigningMethodRS256},
		{name: "P-256 with ES384", key: p256, method: jwt.SigningMethodES384},
		{name: "P-256 with a look-alike ES256", key: p256, method: &jwt.SigningMethodECDSA{Name: "ES256", Hash: crypto.SHA512, KeySize: 32, CurveBits: 256}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := New(Config{TokenURL: idp.URL, ClientID: "c", Audience: "a", Key: tt.key, SigningMethod: tt.method})
			if !tt.ok {
				assert.Error(t, err)
				assert.Nil(t, s)
				return
			}
			require.NoError(t, err)
			_, err = s.Token(context.Background())
			assert.NoError(t, err, "the assertion signs")
		})
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func useFakeClock(s *Source) *fakeClock {
	c := &fakeClock{now: time.Now()}
	s.now = c.Now
	return c
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func waitForIdle(t *testing.T, s *Source) {
	t.Helper()
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.inflight == nil
	}, time.Second, time.Millisecond)
}

func TestSource_TokenLifetimeCountsFromFetchStart(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var clock *fakeClock
	var fetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clock.Advance(90 * time.Second)
		_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":120}`, fetches.Add(1))
	}))
	defer srv.Close()
	s, err := New(Config{TokenURL: srv.URL, ClientID: "c", Audience: "a", Key: key})
	require.NoError(t, err)
	clock = useFakeClock(s)

	tok, err := s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok)

	clock.Advance(40 * time.Second)
	tok, err = s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-2", tok, "token-1 expired 120s after its fetch started")
}

type refreshIdP struct {
	srv     *httptest.Server
	fetches atomic.Int32
	fail    atomic.Bool
	hold    chan struct{}
}

func newRefreshIdP(t *testing.T) *refreshIdP {
	f := &refreshIdP{hold: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := f.fetches.Add(1)
		if n > 1 {
			select {
			case <-f.hold:
			case <-r.Context().Done():
				return
			}
		}
		if n > 1 && f.fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":3600}`, n)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newRefreshSource(t *testing.T, idp *refreshIdP) (*Source, *fakeClock) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s, err := New(Config{TokenURL: idp.srv.URL, ClientID: "c", Audience: "a", Key: key})
	require.NoError(t, err)
	clock := useFakeClock(s)
	tok, err := s.Token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-1", tok)
	return s, clock
}

func TestSource_ServesCachedTokenWhileRefreshing(t *testing.T) {
	idp := newRefreshIdP(t)
	s, clock := newRefreshSource(t, idp)
	clock.Advance(59*time.Minute + 30*time.Second)

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			tok, err := s.Token(ctx)
			assert.NoError(t, err)
			assert.Equal(t, "token-1", tok)
		}()
	}
	wg.Wait()
	require.Eventually(t, func() bool { return idp.fetches.Load() == 2 }, time.Second, time.Millisecond)
	assert.Equal(t, int32(2), idp.fetches.Load(), "callers share one refresh")

	close(idp.hold)
	waitForIdle(t, s)
	tok, err := s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-2", tok)
	assert.Equal(t, int32(2), idp.fetches.Load())
}

func TestSource_ServesCachedTokenAfterFailedRefresh(t *testing.T) {
	idp := newRefreshIdP(t)
	close(idp.hold)
	idp.fail.Store(true)
	s, clock := newRefreshSource(t, idp)
	clock.Advance(59*time.Minute + 30*time.Second)

	tok, err := s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok)
	waitForIdle(t, s)
	require.Equal(t, int32(2), idp.fetches.Load())

	tok, err = s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok, "the cached token outlives a failed refresh")
	assert.Equal(t, int32(2), idp.fetches.Load(), "no retry before refreshRetryDelay")

	clock.Advance(refreshRetryDelay)
	tok, err = s.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok)
	waitForIdle(t, s)
	assert.Equal(t, int32(3), idp.fetches.Load(), "the refresh is retried")

	clock.Advance(time.Minute)
	_, err = s.Token(context.Background())
	assert.ErrorContains(t, err, "503", "an expired token is not served")
}

func TestTransport_ChecksTheHostOverride(t *testing.T) {
	for _, tt := range []struct {
		host string
		ok   bool
	}{
		{host: "accounts.invalid", ok: true},
		{host: "Accounts.Invalid:80", ok: true},
		{host: "other.invalid"},
		{host: "accounts.invalid:8080"},
		{host: "accounts.invalid:443"},
	} {
		for _, authorization := range []string{"", "Bearer user-token"} {
			t.Run(tt.host+" "+authorization, func(t *testing.T) {
				s, idp := newSource(t)
				base := &recordingTransport{}
				body := &closeTracker{Reader: strings.NewReader("{}")}
				req, _ := http.NewRequest(http.MethodPost, "http://accounts.invalid/api", body)
				req.Host = tt.host
				if authorization != "" {
					req.Header.Set("Authorization", authorization)
				}

				res, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
				if tt.ok {
					require.NoError(t, err)
					_ = res.Body.Close()
					assert.Len(t, base.reqs, 1)
					return
				}
				assert.ErrorIs(t, err, ErrOtherOrigin)
				assert.Empty(t, base.reqs, "nothing is sent")
				assert.Zero(t, idp.fetches.Load(), "no client token is fetched")
				assert.True(t, body.closed)
			})
		}
	}
}

func TestTransport_RejectsInvalidSubject(t *testing.T) {
	invalid, err := User("a:b")
	require.Error(t, err)
	for _, authorization := range []string{"", "Bearer user-token"} {
		t.Run(authorization, func(t *testing.T) {
			s, idp := newSource(t)
			base := &recordingTransport{}
			body := &closeTracker{Reader: strings.NewReader("{}")}
			req, _ := http.NewRequestWithContext(WithSubject(context.Background(), invalid), http.MethodPost, "http://accounts.invalid", body)
			if authorization != "" {
				req.Header.Set("Authorization", authorization)
			}

			_, err := newTransport(t, s, "http://accounts.invalid", base).RoundTrip(req)
			assert.ErrorIs(t, err, ErrInvalidSubject)
			assert.Empty(t, base.reqs, "nothing is sent")
			assert.Zero(t, idp.fetches.Load(), "no client token is fetched")
			assert.True(t, body.closed)
		})
	}
}
