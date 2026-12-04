package githubapp

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	fakeKeyOnce sync.Once
	fakeKey     *rsa.PrivateKey
)

// testKey returns the package's RSA key, generated once.
func testKey(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	fakeKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		fakeKey = k
	})
	return fakeKey
}

func writePEM(t testing.TB, typ string, der []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func writePKCS1(t testing.TB) string {
	return writePEM(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(testKey(t)))
}

func writePKCS8(t testing.TB) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	return writePEM(t, "PRIVATE KEY", der)
}

func writeECPKCS8(t testing.TB) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return writePEM(t, "PRIVATE KEY", der)
}

// fakeClock is a settable clock safe for concurrent use.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// fakeReq is one request the fake GitHub received.
type fakeReq struct {
	Method string
	Path   string
	Header http.Header
	Body   string
}

// fakeAnswer is a canned reply for one endpoint; Status 0 means the success reply.
type fakeAnswer struct {
	Status   int
	Header   map[string]string
	Message  string // sent as {"message": ...} for a non-success status
	RawBody  string // when set, sent verbatim instead of the generated body
	Location string // for a redirect
}

// fakeGitHub acts as GitHub's REST API for the two calls the client makes.
type fakeGitHub struct {
	srv    *httptest.Server
	clock  *fakeClock
	prefix string // path prefix of the API, e.g. "/api/v3"

	mu          sync.Mutex
	reqs        []fakeReq
	lookup      fakeAnswer
	mint        fakeAnswer
	installID   int64
	suspendedAt string        // "" = null
	expiresIn   time.Duration // lifetime of a minted token, from the fake clock
	expiresAt   *string       // overrides expiresIn when set ("" = omit the field)
	tokenSeq    int
	tokens      []string // every token value the fake has handed out
}

func newFakeGitHub(t testing.TB, clock *fakeClock, prefix string) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{clock: clock, prefix: prefix, installID: 4242, expiresIn: time.Hour}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) apiURL() string { return g.srv.URL + g.prefix }

func (g *fakeGitHub) set(f func(g *fakeGitHub)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f(g)
}

func (g *fakeGitHub) requests() []fakeReq {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]fakeReq(nil), g.reqs...)
}

func (g *fakeGitHub) count() int { return len(g.requests()) }

func (g *fakeGitHub) issuedTokens() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.tokens...)
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reqs = append(g.reqs, fakeReq{r.Method, r.URL.Path, r.Header.Clone(), string(body)})
	path := strings.TrimPrefix(r.URL.Path, g.prefix)
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/") && strings.HasSuffix(path, "/installation"):
		if g.reply(w, g.lookup) {
			return
		}
		sus := "null"
		if g.suspendedAt != "" {
			sus = strconv.Quote(g.suspendedAt)
		}
		_, _ = fmt.Fprintf(w, `{"id":%d,"suspended_at":%s}`, g.installID, sus)
	case r.Method == http.MethodPost && path == "/app/installations/"+strconv.FormatInt(g.installID, 10)+"/access_tokens":
		if g.reply(w, g.mint) {
			return
		}
		g.tokenSeq++
		tok := fmt.Sprintf("test-installation-token-%d", g.tokenSeq)
		g.tokens = append(g.tokens, tok)
		exp := fmt.Sprintf(`,"expires_at":%q`, g.clock.Now().Add(g.expiresIn).UTC().Format(time.RFC3339))
		if g.expiresAt != nil {
			exp = ""
			if *g.expiresAt != "" {
				exp = fmt.Sprintf(`,"expires_at":%q`, *g.expiresAt)
			}
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"token":%q%s}`, tok, exp)
	default:
		http.NotFound(w, r)
	}
}

// reply sends a canned non-success answer and reports whether it did.
func (g *fakeGitHub) reply(w http.ResponseWriter, a fakeAnswer) bool {
	if a.Status == 0 {
		return false
	}
	for k, v := range a.Header {
		w.Header().Set(k, v)
	}
	if a.Location != "" {
		w.Header().Set("Location", a.Location)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(a.Status)
	if a.RawBody != "" {
		_, _ = io.WriteString(w, a.RawBody)
		return true
	}
	_, _ = fmt.Fprintf(w, `{"message":%q}`, a.Message)
	return true
}

// fakeSigner signs with the test key, counts calls and can be made to fail.
type fakeSigner struct {
	mu    sync.Mutex
	calls int
	err   error
	inner Signer
}

func newFakeSigner(t testing.TB) *fakeSigner {
	t.Helper()
	s, err := NewFileSigner(writePKCS1(t))
	if err != nil {
		t.Fatalf("NewFileSigner: %v (needed by client tests)", err)
	}
	return &fakeSigner{inner: s}
}

func (s *fakeSigner) Sign(ctx context.Context, digest []byte) ([]byte, error) {
	s.mu.Lock()
	s.calls++
	err := s.err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.inner.Sign(ctx, digest)
}

func (s *fakeSigner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// fakeEnv bundles a fake GitHub, clock, signer and a client wired to them.
type fakeEnv struct {
	gh     *fakeGitHub
	clock  *fakeClock
	signer *fakeSigner
	client *Client
}

func newFakeEnv(t testing.TB) *fakeEnv {
	t.Helper()
	clock := newFakeClock()
	gh := newFakeGitHub(t, clock, "")
	signer := newFakeSigner(t)
	c, err := NewClient(Config{AppID: "12345", Signer: signer, APIURL: gh.apiURL(), Now: clock.Now})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return &fakeEnv{gh: gh, clock: clock, signer: signer, client: c}
}

var fakeReadContents = Permissions{Contents: AccessRead}

const fakeRepo = "https://github.com/acme/payments"

// fakeJWT is a decoded app JWT.
type fakeJWT struct {
	Raw    string
	Header map[string]any
	Claims map[string]any
	Signed string // header.payload
	Sig    []byte
}

func decodeJWT(t testing.TB, authorization string) fakeJWT {
	t.Helper()
	raw, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok {
		t.Fatalf("Authorization %q is not a Bearer token", authorization)
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts", len(parts))
	}
	j := fakeJWT{Raw: raw, Signed: parts[0] + "." + parts[1]}
	for i, dst := range []*map[string]any{&j.Header, &j.Claims} {
		b, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil {
			t.Fatalf("JWT part %d is not unpadded base64url: %v", i, err)
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("JWT part %d: %v", i, err)
		}
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("JWT signature is not unpadded base64url: %v", err)
	}
	j.Sig = sig
	return j
}
