// Package servicetoken gets OAuth client credentials tokens for calling the
// reearth-accounts API when no user token goes with the call, following ADR-0002
// in the reearth-accounts repository. The client authenticates with
// private_key_jwt (RFC 7523), fetches a token on first use and caches it in
// memory until shortly before it expires, and for at most 24 hours whatever
// expires_in says.
package servicetoken

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	clientAssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	assertionLifetime   = 5 * time.Minute
	defaultRefreshEarly = time.Minute
	fetchTimeout        = 30 * time.Second
	maxTokenLifetime    = 24 * time.Hour
	refreshRetryDelay   = 5 * time.Second
)

var oauthErrorCode = regexp.MustCompile(`^[a-z_]{1,64}$`)

type Config struct {
	// TokenURL is the identity provider's token endpoint, such as
	// https://idp.example.com/oauth/token. It is also the assertion audience.
	TokenURL string
	ClientID string
	// Audience is the accounts API audience the token is requested for.
	Audience string
	// Key signs the client assertion. It must be an *rsa.PrivateKey of at least
	// 2048 bits or an *ecdsa.PrivateKey on P-256, the keys ParsePrivateKeyPEM
	// returns. New rejects any other crypto.Signer.
	Key   crypto.Signer
	KeyID string
	// SigningMethod defaults to RS256 for an RSA key and ES256 for a P-256 key.
	// If set, it must be an RS method for an RSA key or ES256 for a P-256 key.
	SigningMethod jwt.SigningMethod
	// RefreshEarly is how long before expiry a cached token is replaced.
	// Defaults to one minute, and is capped at half the token's lifetime.
	RefreshEarly time.Duration
	// HTTPClient sends the token request. New uses a copy that never follows
	// redirects, so the assertion goes only to TokenURL.
	HTTPClient *http.Client
}

// Source returns a valid access token. Shortly before the cached token expires
// it refreshes the token in the background and keeps returning the cached one
// until it expires; a caller waits for a fetch only when no unexpired token is
// cached. It is safe for concurrent use; concurrent callers share a single
// fetch, and each waits only as long as its own context allows.
type Source struct {
	cfg          Config
	now          func() time.Time
	fetchTimeout time.Duration

	mu        sync.Mutex
	token     string
	expiresAt time.Time
	refreshAt time.Time
	inflight  *fetchCall
}

type fetchCall struct {
	done  chan struct{}
	token string
	err   error
}

func New(cfg Config) (*Source, error) {
	if cfg.TokenURL == "" || cfg.ClientID == "" || cfg.Audience == "" || cfg.Key == nil {
		return nil, errors.New("servicetoken: TokenURL, ClientID, Audience and Key are required")
	}
	key, err := checkKeyPolicy(cfg.Key)
	if err != nil {
		return nil, err
	}
	if cfg.SigningMethod, err = signingMethodFor(key, cfg.SigningMethod); err != nil {
		return nil, err
	}
	if cfg.RefreshEarly < 0 {
		return nil, errors.New("servicetoken: RefreshEarly must not be negative")
	}
	if cfg.RefreshEarly == 0 {
		cfg.RefreshEarly = defaultRefreshEarly
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	client := *cfg.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.HTTPClient = &client
	return &Source{cfg: cfg, now: time.Now, fetchTimeout: fetchTimeout}, nil
}

func signingMethodFor(key crypto.Signer, m jwt.SigningMethod) (jwt.SigningMethod, error) {
	var allowed []jwt.SigningMethod
	switch key.(type) {
	case *rsa.PrivateKey:
		allowed = []jwt.SigningMethod{jwt.SigningMethodRS256, jwt.SigningMethodRS384, jwt.SigningMethodRS512}
	case *ecdsa.PrivateKey:
		allowed = []jwt.SigningMethod{jwt.SigningMethodES256}
	}
	if m == nil {
		return allowed[0], nil
	}
	if !slices.Contains(allowed, m) {
		return nil, fmt.Errorf("servicetoken: signing method %s does not fit a %T", m.Alg(), key)
	}
	return m, nil
}

func (s *Source) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	now := s.now()
	usable := s.token != "" && now.Before(s.expiresAt)
	if usable && now.Before(s.refreshAt) {
		tok := s.token
		s.mu.Unlock()
		return tok, nil
	}
	call := s.inflight
	if call == nil {
		call = &fetchCall{done: make(chan struct{})}
		s.inflight = call
		go s.run(ctx, call)
	}
	tok := s.token
	s.mu.Unlock()
	if usable {
		return tok, nil
	}

	select {
	case <-call.done:
		return call.token, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Source) run(callerCtx context.Context, call *fetchCall) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(callerCtx), s.fetchTimeout)
	defer cancel()
	start := s.now()
	tok, expiresIn, err := s.fetch(ctx)
	s.mu.Lock()
	if err == nil {
		s.token = tok
		s.expiresAt = start.Add(expiresIn)
		s.refreshAt = s.expiresAt.Add(-min(s.cfg.RefreshEarly, expiresIn/2))
	} else {
		s.refreshAt = s.now().Add(refreshRetryDelay)
	}
	s.inflight = nil
	s.mu.Unlock()
	call.token, call.err = tok, err
	close(call.done)
}

func (s *Source) fetch(ctx context.Context) (string, time.Duration, error) {
	assertion, err := s.assertion()
	if err != nil {
		return "", 0, err
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {s.cfg.ClientID},
		"client_assertion_type": {clientAssertionType},
		"client_assertion":      {assertion},
		"audience":              {s.cfg.Audience},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("servicetoken: token request: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", 0, fmt.Errorf("servicetoken: token response: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return "", 0, redactedTokenEndpointError(res.StatusCode, body)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil {
		return "", 0, fmt.Errorf("servicetoken: token response: %w", err)
	}
	if tr.AccessToken == "" || tr.ExpiresIn <= 0 {
		return "", 0, errors.New("servicetoken: token response lacks access_token or expires_in")
	}
	return tr.AccessToken, time.Duration(min(tr.ExpiresIn, int64(maxTokenLifetime/time.Second))) * time.Second, nil
}

func redactedTokenEndpointError(status int, body []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && oauthErrorCode.MatchString(e.Error) {
		return fmt.Errorf("servicetoken: token endpoint returned %d %s", status, e.Error)
	}
	return fmt.Errorf("servicetoken: token endpoint returned %d", status)
}

// assertion builds the RFC 7523 client assertion: iss and sub are the client ID,
// aud is the token endpoint, and jti is unique per request.
func (s *Source) assertion() (string, error) {
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	now := s.now()
	t := jwt.NewWithClaims(s.cfg.SigningMethod, jwt.RegisteredClaims{
		Issuer:    s.cfg.ClientID,
		Subject:   s.cfg.ClientID,
		Audience:  jwt.ClaimStrings{s.cfg.TokenURL},
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(assertionLifetime)),
		ID:        hex.EncodeToString(jti),
	})
	if s.cfg.KeyID != "" {
		t.Header["kid"] = s.cfg.KeyID
	}
	return t.SignedString(s.cfg.Key)
}

// ErrSubjectWithUserToken is returned by Transport for a request that carries
// an Authorization header and a context Subject. Accounts rejects a user token
// that names a subject, so Transport sends nothing.
var ErrSubjectWithUserToken = errors.New("servicetoken: request has both an Authorization header and a subject")

// ErrInvalidSubject is returned by Transport for a request whose context holds
// the Subject that User or Integration returned with an error. Transport sends
// nothing.
var ErrInvalidSubject = errors.New("servicetoken: request has an invalid subject")

type route int

const (
	forwardUserToken route = iota
	rejectRequest
	sendClientToken
	sendClientTokenActingAs
)

type routeKey struct {
	hasAuthorization bool
	hasSubject       bool
}

var routes = map[routeKey]route{
	{hasAuthorization: true, hasSubject: false}:  forwardUserToken,
	{hasAuthorization: true, hasSubject: true}:   rejectRequest,
	{hasAuthorization: false, hasSubject: false}: sendClientToken,
	{hasAuthorization: false, hasSubject: true}:  sendClientTokenActingAs,
}

// ErrOtherOrigin is returned by Transport for a request whose URL or Host is
// outside its origin, such as the target of a cross-host redirect. Transport
// sends nothing, so no token leaves the accounts API's origin.
var ErrOtherOrigin = errors.New("servicetoken: request URL is outside the transport's origin")

// Transport authenticates requests to the accounts API. A request that already
// carries an Authorization header keeps it, so calls made for a user keep the
// user's token. Any other request gets the client token, plus ActAsHeader when
// the context holds a Subject (see WithSubject). Place it inside any transport
// that sets the user's token, so it sees the final headers.
type Transport struct {
	source *Source
	origin origin
	base   http.RoundTripper
}

// NewTransport returns a Transport that sends requests only to the scheme,
// host and port of accountsURL, the accounts API base URL. Any path in
// accountsURL is ignored. base defaults to http.DefaultTransport.
func NewTransport(source *Source, accountsURL string, base http.RoundTripper) (*Transport, error) {
	if source == nil {
		return nil, errors.New("servicetoken: Transport needs a Source")
	}
	o, err := parseOrigin(accountsURL)
	if err != nil {
		return nil, err
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return &Transport{source: source, origin: o, base: base}, nil
}

type origin struct {
	scheme, host, port string
}

var defaultPorts = map[string]string{"http": "80", "https": "443"}

func parseOrigin(raw string) (origin, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || defaultPorts[u.Scheme] == "" {
		return origin{}, errors.New("servicetoken: the accounts URL must be an absolute http or https URL without user info")
	}
	return originOf(u), nil
}

func originOf(u *url.URL) origin {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = defaultPorts[scheme]
	}
	return origin{scheme: scheme, host: strings.ToLower(u.Hostname()), port: port}
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.origin == (origin{}) || originOf(req.URL) != t.origin ||
		req.Host != "" && originOf(&url.URL{Scheme: req.URL.Scheme, Host: req.Host}) != t.origin {
		closeBody(req)
		return nil, ErrOtherOrigin
	}
	ctx := req.Context()
	subject, hasSubject := SubjectFrom(ctx)
	if subject.kind == invalidSubject {
		closeBody(req)
		return nil, ErrInvalidSubject
	}
	out := req.Clone(ctx)
	delHeaderFold(out.Header, ActAsHeader)

	switch routes[routeKey{hasAuthorization: hasHeaderFold(out.Header, "Authorization"), hasSubject: hasSubject}] {
	case forwardUserToken:
		return t.base.RoundTrip(out)
	case rejectRequest:
		closeBody(req)
		return nil, ErrSubjectWithUserToken
	case sendClientTokenActingAs:
		out.Header.Set(ActAsHeader, subject.String())
	}
	tok, err := t.source.Token(ctx)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	delHeaderFold(out.Header, "Authorization")
	out.Header.Set("Authorization", "Bearer "+tok)
	return t.base.RoundTrip(out)
}

// A caller can set a header map key directly, bypassing canonicalization, and
// net/http still sends it, so header names are matched without regard to case.
func hasHeaderFold(h http.Header, name string) bool {
	for k, vs := range h {
		if strings.EqualFold(k, name) && slices.ContainsFunc(vs, func(v string) bool { return v != "" }) {
			return true
		}
	}
	return false
}

func delHeaderFold(h http.Header, name string) {
	for k := range h {
		if strings.EqualFold(k, name) {
			delete(h, k)
		}
	}
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}
