package githubapp

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewClientRejects(t *testing.T) {
	s := newFakeSigner(t)
	tests := []struct {
		name string
		cfg  Config
	}{
		{"empty app id", Config{Signer: s}},
		{"nil signer", Config{AppID: "1"}},
		{"http non-loopback", Config{AppID: "1", Signer: s, APIURL: "http://api.github.com"}},
		{"http private ip", Config{AppID: "1", Signer: s, APIURL: "http://10.0.0.1/api/v3"}},
		{"ftp", Config{AppID: "1", Signer: s, APIURL: "ftp://api.github.com"}},
		{"no scheme", Config{AppID: "1", Signer: s, APIURL: "api.github.com"}},
		{"query", Config{AppID: "1", Signer: s, APIURL: "https://api.github.com?a=b"}},
		{"fragment", Config{AppID: "1", Signer: s, APIURL: "https://api.github.com#x"}},
		{"query on path", Config{AppID: "1", Signer: s, APIURL: "https://ghe.example.com/api/v3?x=1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if c, err := NewClient(tc.cfg); err == nil {
				t.Errorf("NewClient accepted %+v: %v", tc.cfg, c)
			}
		})
	}
}

func TestNewClientAccepts(t *testing.T) {
	s := newFakeSigner(t)
	for _, u := range []string{"", "https://api.github.com", "https://ghe.example.com/api/v3", "https://ghe.example.com/api/v3/", "http://127.0.0.1:8080", "http://127.0.0.1:8080/api/v3/"} {
		t.Run(u, func(t *testing.T) {
			c, err := NewClient(Config{AppID: "1", Signer: s, APIURL: u})
			if err != nil || c == nil {
				t.Fatalf("NewClient(%q) = %v, %v", u, c, err)
			}
		})
	}
}

func TestAPIURLPathPrefixesRequests(t *testing.T) {
	for _, suffix := range []string{"", "/"} {
		t.Run("suffix "+suffix, func(t *testing.T) {
			clock := newFakeClock()
			gh := newFakeGitHub(t, clock, "/api/v3")
			c, err := NewClient(Config{AppID: "1", Signer: newFakeSigner(t), APIURL: gh.apiURL() + suffix, Now: clock.Now})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Token(context.Background(), fakeRepo, fakeReadContents); err != nil {
				t.Fatal(err)
			}
			reqs := gh.requests()
			if len(reqs) != 2 {
				t.Fatalf("%d requests, want 2", len(reqs))
			}
			if reqs[0].Path != "/api/v3/repos/acme/payments/installation" {
				t.Errorf("lookup path = %q", reqs[0].Path)
			}
			if reqs[1].Path != "/api/v3/app/installations/4242/access_tokens" {
				t.Errorf("mint path = %q", reqs[1].Path)
			}
		})
	}
}

func TestTokenRequestShape(t *testing.T) {
	tests := []struct {
		name  string
		repo  string
		perms Permissions
		path  string
		body  string
		want  string // canonical repository
	}{
		{"contents", fakeRepo, fakeReadContents, "/repos/acme/payments/installation",
			`{"repositories":["payments"],"permissions":{"contents":"read"}}`, fakeRepo},
		{"contents and pull requests", fakeRepo, Permissions{Contents: AccessRead, PullRequests: AccessRead}, "/repos/acme/payments/installation",
			`{"repositories":["payments"],"permissions":{"contents":"read","pull_requests":"read"}}`, fakeRepo},
		{"pull requests only", fakeRepo, Permissions{PullRequests: AccessRead}, "/repos/acme/payments/installation",
			`{"repositories":["payments"],"permissions":{"pull_requests":"read"}}`, fakeRepo},
		{"case and .git kept as written", "https://GitHub.com/Acme/Payments.git", fakeReadContents, "/repos/Acme/Payments/installation",
			`{"repositories":["Payments"],"permissions":{"contents":"read"}}`, fakeRepo},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newFakeEnv(t)
			tok, err := env.client.Token(context.Background(), tc.repo, tc.perms)
			if err != nil {
				t.Fatal(err)
			}
			reqs := env.gh.requests()
			if len(reqs) != 2 {
				t.Fatalf("%d requests, want exactly 2", len(reqs))
			}
			lookup, mint := reqs[0], reqs[1]
			if lookup.Method != http.MethodGet || lookup.Path != tc.path {
				t.Errorf("lookup = %s %s, want GET %s", lookup.Method, lookup.Path, tc.path)
			}
			if mint.Method != http.MethodPost || mint.Path != "/app/installations/4242/access_tokens" {
				t.Errorf("mint = %s %s", mint.Method, mint.Path)
			}
			var got, want any
			if err := json.Unmarshal([]byte(mint.Body), &got); err != nil {
				t.Fatalf("mint body %q: %v", mint.Body, err)
			}
			_ = json.Unmarshal([]byte(tc.body), &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("mint body = %s, want %s", mint.Body, tc.body)
			}
			if ct := mint.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q", ct)
			}
			for i, r := range reqs {
				if r.Header.Get("Accept") != "application/vnd.github+json" {
					t.Errorf("request %d Accept = %q", i, r.Header.Get("Accept"))
				}
				if r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
					t.Errorf("request %d API version = %q", i, r.Header.Get("X-GitHub-Api-Version"))
				}
				if r.Header.Get("User-Agent") == "" {
					t.Errorf("request %d has no User-Agent", i)
				}
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
					t.Errorf("request %d Authorization = %q", i, r.Header.Get("Authorization"))
				}
			}
			issued := env.gh.issuedTokens()
			if tok.Value() != issued[0] {
				t.Errorf("Value = %q, want %q", tok.Value(), issued[0])
			}
			if tok.Repository != tc.want {
				t.Errorf("Repository = %q, want %q", tok.Repository, tc.want)
			}
			if want := env.clock.Now().Add(time.Hour); !tok.ExpiresAt.Equal(want) {
				t.Errorf("ExpiresAt = %v, want %v", tok.ExpiresAt, want)
			}
		})
	}
}

func TestAppJWT(t *testing.T) {
	env := newFakeEnv(t)
	if _, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents); err != nil {
		t.Fatal(err)
	}
	for i, r := range env.gh.requests() {
		j := decodeJWT(t, r.Header.Get("Authorization"))
		if !reflect.DeepEqual(j.Header, map[string]any{"alg": "RS256", "typ": "JWT"}) {
			t.Errorf("request %d header = %v", i, j.Header)
		}
		now := env.clock.Now().Unix()
		iat, ok := j.Claims["iat"].(float64)
		if !ok || int64(iat) != now-60 {
			t.Errorf("request %d iat = %v, want %d", i, j.Claims["iat"], now-60)
		}
		exp, ok := j.Claims["exp"].(float64)
		if !ok || int64(exp) != now-60+600 {
			t.Errorf("request %d exp = %v, want %d", i, j.Claims["exp"], now-60+600)
		}
		if iss, ok := j.Claims["iss"].(string); !ok || iss != "12345" {
			t.Errorf("request %d iss = %#v, want the string \"12345\"", i, j.Claims["iss"])
		}
		d := sha256.Sum256([]byte(j.Signed))
		if err := rsa.VerifyPKCS1v15(&testKey(t).PublicKey, crypto.SHA256, d[:], j.Sig); err != nil {
			t.Errorf("request %d signature does not verify: %v", i, err)
		}
	}
}

func TestRefusalsSendNothing(t *testing.T) {
	tests := []struct {
		name  string
		repo  string
		perms Permissions
	}{
		{"empty permissions", fakeRepo, Permissions{}},
		{"write contents", fakeRepo, Permissions{Contents: "write"}},
		{"admin pull requests", fakeRepo, Permissions{Contents: AccessRead, PullRequests: "admin"}},
		{"unknown level", fakeRepo, Permissions{Contents: "READ"}},
		{"empty url", "", fakeReadContents},
		{"ssh url", "git@github.com:acme/payments.git", fakeReadContents},
		{"http url", "http://github.com/acme/payments", fakeReadContents},
		{"other host", "https://gitlab.com/acme/payments", fakeReadContents},
		{"other port", "https://github.com:8443/acme/payments", fakeReadContents},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newFakeEnv(t)
			tok, err := env.client.Token(context.Background(), tc.repo, tc.perms)
			if err == nil {
				t.Fatalf("got token %v, want error", tok)
			}
			if env.gh.count() != 0 {
				t.Errorf("%d requests reached GitHub", env.gh.count())
			}
		})
	}
}

func TestSignerFailureSendsNothing(t *testing.T) {
	env := newFakeEnv(t)
	boom := errors.New("signer exploded")
	env.signer.mu.Lock()
	env.signer.err = boom
	env.signer.mu.Unlock()
	if _, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents); err == nil {
		t.Fatal("want error")
	}
	if env.gh.count() != 0 {
		t.Errorf("%d requests reached GitHub", env.gh.count())
	}
}

func TestConfiguredHost(t *testing.T) {
	clock := newFakeClock()
	gh := newFakeGitHub(t, clock, "/api/v3")
	c, err := NewClient(Config{AppID: "1", Signer: newFakeSigner(t), APIURL: gh.apiURL(), Host: "ghe.example.com:8443", Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Token(context.Background(), "https://github.com/acme/payments", fakeReadContents); err == nil {
		t.Error("default host accepted although Host is ghe.example.com:8443")
	}
	if gh.count() != 0 {
		t.Fatalf("%d requests for a refused host", gh.count())
	}
	tok, err := c.Token(context.Background(), "https://GHE.example.com:8443/acme/payments", fakeReadContents)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Repository != "https://ghe.example.com:8443/acme/payments" {
		t.Errorf("Repository = %q", tok.Repository)
	}
}

func TestErrorMapping(t *testing.T) {
	const (
		sentinelNone = iota
		notInstalled
		suspended
		rateLimited
	)
	past := "2020-01-01T00:00:00Z"
	empty := ""
	garbage := "tomorrow"
	tests := []struct {
		name     string
		setup    func(g *fakeGitHub)
		kind     int
		contains string // for "other" errors: status or defect named
		requests int
		retry    time.Duration
	}{
		{"lookup 404", func(g *fakeGitHub) { g.lookup = fakeAnswer{Status: 404, Message: "Not Found"} }, notInstalled, "", 1, 0},
		{"suspended", func(g *fakeGitHub) { g.suspendedAt = "2026-02-01T00:00:00Z" }, suspended, "", 1, 0},
		{"mint 404", func(g *fakeGitHub) { g.mint = fakeAnswer{Status: 404, Message: "Not Found"} }, notInstalled, "", 2, 0},
		{"mint 422", func(g *fakeGitHub) { g.mint = fakeAnswer{Status: 422, Message: "repository not accessible"} }, notInstalled, "", 2, 0},
		{"mint 403 suspended", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 403, Message: "This installation has been suspended"}
		}, suspended, "", 2, 0},
		{"lookup 429", func(g *fakeGitHub) { g.lookup = fakeAnswer{Status: 429, Message: "slow down"} }, rateLimited, "", 1, 60 * time.Second},
		{"lookup 403 retry-after", func(g *fakeGitHub) {
			g.lookup = fakeAnswer{Status: 403, Message: "forbidden", Header: map[string]string{"Retry-After": "30"}}
		}, rateLimited, "", 1, 30 * time.Second},
		{"mint 403 secondary", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 403, Message: "You have exceeded a secondary rate limit"}
		}, rateLimited, "", 2, 60 * time.Second},
		{"rate limit beats suspended text", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 403, Message: "suspended? rate limit", Header: map[string]string{"Retry-After": "5"}}
		}, rateLimited, "", 2, 5 * time.Second},
		{"lookup 401", func(g *fakeGitHub) { g.lookup = fakeAnswer{Status: 401, Message: "Bad credentials"} }, sentinelNone, "401", 1, 0},
		{"lookup 500", func(g *fakeGitHub) { g.lookup = fakeAnswer{Status: 500, Message: "boom"} }, sentinelNone, "500", 1, 0},
		{"mint 401", func(g *fakeGitHub) { g.mint = fakeAnswer{Status: 401, Message: "Bad credentials"} }, sentinelNone, "401", 2, 0},
		{"mint 502", func(g *fakeGitHub) { g.mint = fakeAnswer{Status: 502, Message: "bad gateway"} }, sentinelNone, "502", 2, 0},
		{"mint 403 suspended capitalized", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 403, Message: "This installation has been Suspended"}
		}, suspended, "", 2, 0},
		{"mint 200 valid body", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 200, RawBody: `{"token":"test-installation-token-x","expires_at":"2030-01-01T00:00:00Z"}`}
		}, sentinelNone, "200", 2, 0},
		{"mint 202 valid body", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 202, RawBody: `{"token":"test-installation-token-x","expires_at":"2030-01-01T00:00:00Z"}`}
		}, sentinelNone, "202", 2, 0},
		{"mint 403 other", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 403, Message: "Resource not accessible by integration"}
		}, sentinelNone, "403", 2, 0},
		{"lookup 200 not json", func(g *fakeGitHub) { g.lookup = fakeAnswer{Status: 200, RawBody: "<html>"} }, sentinelNone, "", 1, 0},
		{"mint empty token", func(g *fakeGitHub) {
			g.mint = fakeAnswer{Status: 201, RawBody: `{"token":"","expires_at":"2030-01-01T00:00:00Z"}`}
		}, sentinelNone, "token", 2, 0},
		{"mint missing expires_at", func(g *fakeGitHub) { g.expiresAt = &empty }, sentinelNone, "expires_at", 2, 0},
		{"mint invalid expires_at", func(g *fakeGitHub) { g.expiresAt = &garbage }, sentinelNone, "expires_at", 2, 0},
		{"mint past expires_at", func(g *fakeGitHub) { g.expiresAt = &past }, sentinelNone, "expires_at", 2, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newFakeEnv(t)
			env.gh.set(tc.setup)
			tok, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents)
			if err == nil {
				t.Fatalf("got token %v, want error", tok)
			}
			if tok != (Token{}) {
				t.Errorf("token %v returned alongside an error", tok)
			}
			if n := env.gh.count(); n != tc.requests {
				t.Errorf("%d requests, want %d", n, tc.requests)
			}
			var rl *RateLimitError
			isRL := errors.As(err, &rl)
			switch tc.kind {
			case notInstalled:
				if !errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrSuspended) || isRL {
					t.Errorf("err = %v, want only ErrNotInstalled", err)
				}
			case suspended:
				if !errors.Is(err, ErrSuspended) || errors.Is(err, ErrNotInstalled) || isRL {
					t.Errorf("err = %v, want only ErrSuspended", err)
				}
			case rateLimited:
				if !isRL || errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrSuspended) {
					t.Fatalf("err = %v, want only *RateLimitError", err)
				}
				if rl.RetryAfter != tc.retry {
					t.Errorf("RetryAfter = %v, want %v", rl.RetryAfter, tc.retry)
				}
			default:
				if isRL || errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrSuspended) {
					t.Errorf("err = %v, want a plain error", err)
				}
				if !strings.Contains(strings.ToLower(err.Error()), tc.contains) {
					t.Errorf("err = %q, want it to name %q", err, tc.contains)
				}
			}
			assertNoSecrets(t, env, err)
		})
	}
}

// assertNoSecrets checks err names neither a token the fake issued nor an app JWT it saw.
func assertNoSecrets(t *testing.T, env *fakeEnv, err error) {
	t.Helper()
	text := err.Error()
	for _, v := range env.gh.issuedTokens() {
		if strings.Contains(text, v) {
			t.Errorf("error contains token value %q: %q", v, text)
		}
	}
	for _, r := range env.gh.requests() {
		if jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && strings.Contains(text, jwt) {
			t.Errorf("error contains the app JWT: %q", text)
		}
	}
}

func TestErrorMessageIsCutTo200Bytes(t *testing.T) {
	env := newFakeEnv(t)
	env.gh.set(func(g *fakeGitHub) {
		g.lookup = fakeAnswer{Status: 500, Message: strings.Repeat("x", 5000)}
	})
	_, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), strings.Repeat("x", 201)) {
		t.Errorf("error carries more than 200 bytes of the message (%d bytes total)", len(err.Error()))
	}
}

func TestHugeResponseBodyIsBounded(t *testing.T) {
	env := newFakeEnv(t)
	env.gh.set(func(g *fakeGitHub) {
		g.lookup = fakeAnswer{Status: 200, RawBody: `{"id":4242,"suspended_at":null,"pad":"` + strings.Repeat("a", 3<<20) + `"}`}
	})
	// Beyond 1 MiB the body is cut, so the reply cannot be a valid lookup.
	if tok, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents); err == nil {
		t.Errorf("got %v from a 3 MiB lookup body, want an error", tok)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	for _, where := range []string{"lookup", "mint"} {
		t.Run(where, func(t *testing.T) {
			var hits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
			}))
			defer target.Close()
			env := newFakeEnv(t)
			env.gh.set(func(g *fakeGitHub) {
				a := fakeAnswer{Status: 302, Location: target.URL + "/stolen"}
				if where == "lookup" {
					g.lookup = a
				} else {
					g.mint = a
				}
			})
			_, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents)
			if err == nil {
				t.Fatal("want error")
			}
			if hits.Load() != 0 {
				t.Errorf("redirect target received %d requests", hits.Load())
			}
			if !strings.Contains(err.Error(), "302") {
				t.Errorf("err = %q, want it to name the status 302", err)
			}
			var rl *RateLimitError
			if errors.As(err, &rl) || errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrSuspended) {
				t.Errorf("err = %v, want a plain error", err)
			}
		})
	}
}

func TestCanceledContext(t *testing.T) {
	env := newFakeEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := env.client.Token(ctx, fakeRepo, fakeReadContents)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want one matching context.Canceled", err)
	}
	assertNoSecrets(t, env, err)
}

func TestContextCanceledMidRequest(t *testing.T) {
	env := newFakeEnv(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c, err := NewClient(Config{AppID: "1", Signer: env.signer, APIURL: srv.URL, Now: env.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = c.Token(ctx, fakeRepo, fakeReadContents)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want one matching context.DeadlineExceeded", err)
	}
}

func TestNewClientHostNormalization(t *testing.T) {
	for _, host := range []string{"GitHub.com", "github.com:443", "GITHUB.COM:443", ""} {
		t.Run("accepts "+host, func(t *testing.T) {
			clock := newFakeClock()
			gh := newFakeGitHub(t, clock, "")
			c, err := NewClient(Config{AppID: "1", Signer: newFakeSigner(t), APIURL: gh.apiURL(), Host: host, Now: clock.Now})
			if err != nil {
				t.Fatal(err)
			}
			tok, err := c.Token(context.Background(), "https://github.com/a/b", fakeReadContents)
			if err != nil {
				t.Fatal(err)
			}
			if tok.Repository != "https://github.com/a/b" {
				t.Errorf("Repository = %q", tok.Repository)
			}
		})
	}
	for _, host := range []string{"git hub.com", "github.com:0", "github.com:08443", "github.com:99999", "git@hub.com", "github.com/x", "github.com?x", "a%20b.com"} {
		t.Run("rejects "+host, func(t *testing.T) {
			if c, err := NewClient(Config{AppID: "1", Signer: newFakeSigner(t), Host: host}); err == nil {
				t.Errorf("NewClient accepted Host %q: %v", host, c)
			}
		})
	}
}

// fakeSpy records the Authorization header of every request that leaves the client.
type fakeSpy struct {
	mu    sync.Mutex
	auths []string
}

func (s *fakeSpy) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.auths = append(s.auths, r.Header.Get("Authorization"))
	s.mu.Unlock()
	return http.DefaultTransport.RoundTrip(r)
}

func (s *fakeSpy) jwts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, a := range s.auths {
		if j, ok := strings.CutPrefix(a, "Bearer "); ok {
			out = append(out, j)
		}
	}
	return out
}

func TestTransportFailuresLeakNoSecrets(t *testing.T) {
	hang := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	defer hanging.Close()
	defer close(hang)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	tests := []struct {
		name    string
		url     string
		timeout time.Duration
	}{
		{"connection refused", closedURL, 0},
		{"deadline mid-request", hanging.URL, 100 * time.Millisecond},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spy := &fakeSpy{}
			clock := newFakeClock()
			c, err := NewClient(Config{AppID: "1", Signer: newFakeSigner(t), APIURL: tc.url, Now: clock.Now, HTTPClient: &http.Client{Transport: spy}})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}
			_, err = c.Token(ctx, fakeRepo, fakeReadContents)
			if err == nil {
				t.Fatal("want error")
			}
			jwts := spy.jwts()
			if len(jwts) == 0 {
				t.Fatal("no request left the client")
			}
			for _, j := range jwts {
				if strings.Contains(err.Error(), j) {
					t.Errorf("error contains the app JWT: %q", err)
				}
				// A single JWT part would expose the claims or signature too.
				for _, part := range strings.Split(j, ".") {
					if strings.Contains(err.Error(), part) {
						t.Errorf("error contains a JWT part: %q", err)
					}
				}
			}
			if strings.Contains(err.Error(), "test-installation-token") {
				t.Errorf("error contains a token value: %q", err)
			}
			if tc.timeout > 0 && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err = %v, want context.DeadlineExceeded", err)
			}
		})
	}
}
