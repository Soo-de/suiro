package gitcollector

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
)

// Sources: githubapp.Config.APIURL rules; GitHub REST "Get a commit" (media
// type application/vnd.github.sha; statuses 404, 409, 422), "Get a tree",
// "Download a repository archive (tar)", "Rate limits for the REST API";
// "Authenticating as a GitHub App installation".

// testApp is a small repository whose Path "app" renders.
func testApp() *fakeTree {
	return fakeNewTree().
		file("app/np.yaml", "kind: NetworkPolicy\n").
		file("app/svc.yaml", "kind: Service\n").
		file("README.md", "# payments\n")
}

// fakeTransport records the hosts a client asked for.
type fakeTransport struct {
	mu    sync.Mutex
	hosts []string
}

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.hosts = append(f.hosts, r.URL.Host)
	f.mu.Unlock()
	return http.DefaultTransport.RoundTrip(r)
}

func (f *fakeTransport) asked(host string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.hosts {
		if h == host {
			return true
		}
	}
	return false
}

// fakeSink counts the requests that reach it.
func fakeSink(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n.Add(1) }))
	t.Cleanup(s.Close)
	return s, &n
}

func testNoRenderer(t *testing.T, e *testEnv) {
	t.Helper()
	if n := len(e.renderer.requests()); n != 0 {
		t.Errorf("the renderer was called %d times", n)
	}
}

func TestNewReaderRejectsBadConfig(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*ReaderConfig)
	}{
		{"nil Tokens", func(c *ReaderConfig) { c.Tokens = nil }},
		{"nil Renderer", func(c *ReaderConfig) { c.Renderer = nil }},
		{"MessageLimit 0", func(c *ReaderConfig) { c.MessageLimit = 0 }},
		{"MessageLimit negative", func(c *ReaderConfig) { c.MessageLimit = -1 }},
		{"ObjectLimit 0", func(c *ReaderConfig) { c.ObjectLimit = 0 }},
		{"FileLimit 0", func(c *ReaderConfig) { c.FileLimit = 0 }},
		{"ArchiveLimit 0", func(c *ReaderConfig) { c.ArchiveLimit = 0 }},
		{"ArchiveLimit negative", func(c *ReaderConfig) { c.ArchiveLimit = -5 }},
		{"ReadTimeout 0", func(c *ReaderConfig) { c.ReadTimeout = 0 }},
		{"ReadTimeout negative", func(c *ReaderConfig) { c.ReadTimeout = -time.Second }},
		{"ReadTimeout 5m", func(c *ReaderConfig) { c.ReadTimeout = 5 * time.Minute }},
		{"ReadTimeout 6m", func(c *ReaderConfig) { c.ReadTimeout = 6 * time.Minute }},
		{"APIURL http on a public host", func(c *ReaderConfig) { c.APIURL = "http://api.example.com" }},
		{"APIURL ftp", func(c *ReaderConfig) { c.APIURL = "ftp://x" }},
		{"APIURL query", func(c *ReaderConfig) { c.APIURL = "https://api.example.com/api/v3?x=1" }},
		{"APIURL fragment", func(c *ReaderConfig) { c.APIURL = "https://api.example.com/api/v3#x" }},
		{"APIURL user info", func(c *ReaderConfig) { c.APIURL = "https://user:pw@api.example.com" }},
		{"APIURL without a host", func(c *ReaderConfig) { c.APIURL = "https://" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, nil)
			cfg := e.cfg
			cfg.APIURL = e.gh.apiURL()
			tc.mod(&cfg)
			if r, err := NewReader(cfg); err == nil {
				t.Errorf("NewReader accepted the config: %+v", r)
			}
		})
	}
}

func TestNewReaderAcceptsGoodConfig(t *testing.T) {
	tests := []struct {
		name string
		mod  func(e *testEnv, c *ReaderConfig)
	}{
		{"ReadTimeout just under 5m", func(_ *testEnv, c *ReaderConfig) { c.ReadTimeout = 4*time.Minute + 59*time.Second }},
		{"loopback http", func(e *testEnv, c *ReaderConfig) { c.APIURL = e.gh.API.URL }},
		{"default API URL", func(_ *testEnv, c *ReaderConfig) { c.APIURL = "" }},
		{"GHES with a trailing slash", func(_ *testEnv, c *ReaderConfig) { c.APIURL = "https://ghe.example.com/api/v3/" }},
		{"nil clock", func(_ *testEnv, c *ReaderConfig) { c.Now = nil }},
		{"own HTTP client", func(_ *testEnv, c *ReaderConfig) { c.HTTPClient = &http.Client{} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, nil)
			cfg := e.cfg
			cfg.APIURL = e.gh.apiURL()
			tc.mod(e, &cfg)
			if _, err := NewReader(cfg); err != nil {
				t.Errorf("NewReader: %v", err)
			}
		})
	}
}

func TestNewReaderLeavesTheCallersClientAlone(t *testing.T) {
	e := testNewEnv(t, testApp())
	client := &http.Client{Timeout: 7 * time.Second}
	e.cfg.HTTPClient = client
	e.mustRead(testSource("app"))
	if client.CheckRedirect != nil || client.Timeout != 7*time.Second {
		t.Errorf("the caller's client was changed: %+v", client)
	}
}

func TestAPIURLPathIsKept(t *testing.T) {
	e := testNewEnv(t, nil)
	e.gh.prefix = "/api/v3"
	e.cfg.APIURL = e.gh.API.URL + "/api/v3/"
	if _, err := e.reader().Resolve(context.Background(), testSource("app")); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	reqs := e.gh.requests()
	if len(reqs) != 1 || reqs[0].Path != "/api/v3/repos/acme/payments/commits/main" {
		t.Errorf("requests = %+v", reqs)
	}
}

func TestEntryPointsRejectBadInputWithoutACall(t *testing.T) {
	good := testSource("app")
	kindAWS := good
	kindAWS.Kind = model.SourceAWS
	noGit := good
	noGit.Git = nil
	badURL := func(u string) model.Source {
		s := good
		g := *good.Git
		g.RepoURL = u
		s.Git = &g
		return s
	}
	sources := []struct {
		name string
		src  model.Source
	}{
		{"kind aws", kindAWS},
		{"Git nil", noGit},
		{"unparseable RepoURL", badURL("not a url")},
		{"http RepoURL", badURL("http://github.com/acme/payments")},
		{"RepoURL with a path", badURL("https://github.com/acme/payments/tree/main")},
		{"empty RepoURL", badURL("")},
	}
	sha := testSHA(3)
	for _, tc := range sources {
		for _, ep := range []string{"Read", "Resolve", "ReadAt"} {
			t.Run(tc.name+"/"+ep, func(t *testing.T) {
				e := testNewEnv(t, testApp())
				r := e.reader()
				var err error
				switch ep {
				case "Read":
					_, err = r.Read(context.Background(), tc.src)
				case "Resolve":
					_, err = r.Resolve(context.Background(), tc.src)
				case "ReadAt":
					_, err = r.ReadAt(context.Background(), tc.src, sha)
				}
				if err == nil {
					t.Fatal("want an error")
				}
				if n := len(e.gh.requests()); n != 0 {
					t.Errorf("%d requests reached the fake", n)
				}
				if n := len(e.tokens.tokenCalls()); n != 0 {
					t.Errorf("%d token requests", n)
				}
				testNoRenderer(t, e)
			})
		}
	}
}

func TestReadAtRejectsRevisionsThatAreNotFullSHAs(t *testing.T) {
	for _, rev := range []string{
		"main", "", "HEAD", testSHA(1)[:39], testSHA(1) + "0", strings.ToUpper(testSHA(1)), "c0de" + strings.Repeat("g", 36), " " + testSHA(1)[1:],
	} {
		t.Run(rev, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			if _, err := e.reader().ReadAt(context.Background(), testSource("app"), rev); err == nil {
				t.Fatal("want an error")
			}
			if len(e.gh.requests()) != 0 || len(e.tokens.tokenCalls()) != 0 {
				t.Errorf("a call was made: requests %d, tokens %d", len(e.gh.requests()), len(e.tokens.tokenCalls()))
			}
			testNoRenderer(t, e)
		})
	}
}

func TestResolveRequest(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.refs["main"] = testSHA(9)
	sha, err := e.reader().Resolve(context.Background(), testSource("app"))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if sha != testSHA(9) {
		t.Errorf("sha = %q, want %q", sha, testSHA(9))
	}
	reqs := e.gh.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v, want one", reqs)
	}
	r := reqs[0]
	if r.Method != http.MethodGet || r.Path != "/repos/acme/payments/commits/main" || r.Query != "" {
		t.Errorf("request = %s %s?%s", r.Method, r.Path, r.Query)
	}
	for k, want := range map[string]string{
		"Accept":               "application/vnd.github.sha",
		"Authorization":        "Bearer test-installation-token-1",
		"X-Github-Api-Version": "2022-11-28",
	} {
		if got := r.Header.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if r.Header.Get("User-Agent") == "" {
		t.Error("no User-Agent")
	}
	calls := e.tokens.tokenCalls()
	if len(calls) != 1 || calls[0].RepoURL != testRepoURL || calls[0].Perms != (githubapp.Permissions{Contents: githubapp.AccessRead}) {
		t.Errorf("token calls = %+v", calls)
	}
}

func TestResolveRefSpellings(t *testing.T) {
	tests := []struct {
		name     string
		revision string
		repoURL  string
		wantPath string
	}{
		{"empty is HEAD", "", testRepoURL, "/repos/acme/payments/commits/HEAD"},
		{"slash in a branch name", "feature/x", testRepoURL, "/repos/acme/payments/commits/feature/x"},
		{"repository spelling is kept", "main", "https://GitHub.com/Acme/Payments.git", "/repos/Acme/Payments/commits/main"},
		{"trailing slash and .git", "main", "https://github.com/acme/payments.git/", "/repos/acme/payments/commits/main"},
		{"space is escaped", "rel 1", testRepoURL, "/repos/acme/payments/commits/rel%201"},
		{"question mark is escaped", "a?b", testRepoURL, "/repos/acme/payments/commits/a%3Fb"},
		{"hash is escaped", "v1#2", testRepoURL, "/repos/acme/payments/commits/v1%232"},
		{"percent is escaped", "a%2Fb", testRepoURL, "/repos/acme/payments/commits/a%252Fb"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, nil)
			src := testSource("app")
			src.Git.TargetRevision, src.Git.RepoURL = tc.revision, tc.repoURL
			if _, err := e.reader().Resolve(context.Background(), src); err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			reqs := e.gh.requests()
			if len(reqs) != 1 || reqs[0].Path != tc.wantPath || reqs[0].Query != "" {
				t.Errorf("requests = %+v, want path %s", reqs, tc.wantPath)
			}
		})
	}
}

func TestResolveRefsThatCannotBeAddressedMakeNoRequest(t *testing.T) {
	for _, rev := range []string{"../x", "a//b", ".", "..", "a/./b", "a/../b", "/main", "main/", "x/.."} {
		t.Run(rev, func(t *testing.T) {
			e := testNewEnv(t, nil)
			src := testSource("app")
			src.Git.TargetRevision = rev
			_, err := e.reader().Resolve(context.Background(), src)
			if !errors.Is(err, ErrRevisionNotFound) {
				t.Errorf("err = %v, want ErrRevisionNotFound", err)
			}
			if n := len(e.gh.requests()); n != 0 {
				t.Errorf("%d requests were made", n)
			}
		})
	}
}

func TestResolveRevisionNotFoundStatuses(t *testing.T) {
	for _, status := range []int{http.StatusUnprocessableEntity, http.StatusConflict} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			e := testNewEnv(t, nil)
			src := testSource("app")
			src.Git.TargetRevision = "release-9"
			e.gh.reply(fakeEndpointCommits, fakeReply{Status: status, Body: `{"message":"No commit found for the ref release-9"}`})
			_, err := e.reader().Resolve(context.Background(), src)
			if !errors.Is(err, ErrRevisionNotFound) {
				t.Fatalf("err = %v, want ErrRevisionNotFound", err)
			}
			if !strings.Contains(err.Error(), "release-9") {
				t.Errorf("the error does not name the revision: %v", err)
			}
			if n := len(e.gh.requests()); n != 1 {
				t.Errorf("%d requests, want 1 (no retry)", n)
			}
			testNoLeak(t, err)
		})
	}
}

func TestResolveSecond404IsRevisionNotFound(t *testing.T) {
	e := testNewEnv(t, nil)
	e.gh.reply(fakeEndpointCommits, fakeReply{Status: 404}, fakeReply{Status: 404})
	_, err := e.reader().Resolve(context.Background(), testSource("app"))
	if !errors.Is(err, ErrRevisionNotFound) {
		t.Fatalf("err = %v, want ErrRevisionNotFound", err)
	}
	testNoLeak(t, err)
	reqs := e.gh.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2", len(reqs))
	}
	if inv := e.tokens.invalidations(); len(inv) != 1 || inv[0] != testRepoURL {
		t.Errorf("invalidations = %v", inv)
	}
	for i, want := range []string{"Bearer test-installation-token-1", "Bearer test-installation-token-2"} {
		if got := reqs[i].Header.Get("Authorization"); got != want {
			t.Errorf("request %d Authorization = %q, want %q", i, got, want)
		}
	}
}

func TestResolve404ThenTheTokenSourceFails(t *testing.T) {
	e := testNewEnv(t, nil)
	e.tokens.errAfterInvalidate = githubapp.ErrNotInstalled
	e.gh.reply(fakeEndpointCommits, fakeReply{Status: 404})
	_, err := e.reader().Resolve(context.Background(), testSource("app"))
	if !errors.Is(err, githubapp.ErrNotInstalled) {
		t.Errorf("err = %v, want ErrNotInstalled", err)
	}
	if n := len(e.gh.requests()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

func TestResolveBodyMustBeALowercaseSHA(t *testing.T) {
	t.Run("whitespace is trimmed", func(t *testing.T) {
		e := testNewEnv(t, nil)
		e.gh.reply(fakeEndpointCommits, fakeReply{Status: 200, Body: "\n " + testSHA(4) + "\r\n"})
		sha, err := e.reader().Resolve(context.Background(), testSource("app"))
		if err != nil || sha != testSHA(4) {
			t.Errorf("sha = %q, err = %v", sha, err)
		}
	})
	bodies := map[string]string{
		"a branch name":   "main",
		"uppercase":       strings.ToUpper(testSHA(4)),
		"39 hex":          testSHA(4)[:39],
		"41 hex":          testSHA(4) + "0",
		"empty":           "",
		"JSON":            `{"sha":"` + testSHA(4) + `"}`,
		"two lines":       testSHA(4) + "\n" + testSHA(5),
		"over 1 MiB":      testSHA(4) + strings.Repeat(" ", 1<<20+1),
		"non-hex of 40":   strings.Repeat("g", 40),
		"inner space":     testSHA(4)[:20] + " " + testSHA(4)[21:],
		"0x prefix of 40": "0x" + testSHA(4)[2:],
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			e := testNewEnv(t, nil)
			e.gh.reply(fakeEndpointCommits, fakeReply{Status: 200, Body: body})
			sha, err := e.reader().Resolve(context.Background(), testSource("app"))
			if err == nil {
				t.Fatalf("accepted %q", sha)
			}
			for _, s := range []error{ErrAccessDenied, ErrRevisionNotFound, ErrReadTimeout} {
				if errors.Is(err, s) {
					t.Errorf("err %v is the sentinel %v", err, s)
				}
			}
			testNoLeak(t, err)
		})
	}
}

// testEndpoints are the three GitHub API calls of a read, in order.
var testEndpoints = []string{fakeEndpointCommits, fakeEndpointTree, fakeEndpointTarball}

func TestAPICallsCarryTheRequiredHeaders(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.mustRead(testSource("app"))
	wantAccept := map[string]string{
		fakeEndpointCommits: "application/vnd.github.sha",
		fakeEndpointTree:    "application/vnd.github+json",
		fakeEndpointTarball: "application/vnd.github+json",
	}
	for _, ep := range testEndpoints {
		reqs := e.gh.requestsTo(ep)
		if len(reqs) != 1 {
			t.Fatalf("%s: %d requests, want 1", ep, len(reqs))
		}
		h := reqs[0].Header
		if reqs[0].Method != http.MethodGet {
			t.Errorf("%s: method %s", ep, reqs[0].Method)
		}
		if got := h.Get("Authorization"); got != "Bearer test-installation-token-1" {
			t.Errorf("%s: Authorization = %q", ep, got)
		}
		if got := h.Get("X-Github-Api-Version"); got != "2022-11-28" {
			t.Errorf("%s: X-GitHub-Api-Version = %q", ep, got)
		}
		if h.Get("User-Agent") == "" {
			t.Errorf("%s: no User-Agent", ep)
		}
		if got := h.Get("Accept"); got != wantAccept[ep] {
			t.Errorf("%s: Accept = %q, want %q", ep, got, wantAccept[ep])
		}
	}
	if got := e.gh.requestsTo(fakeEndpointTarball)[0].Header.Get("Accept-Encoding"); got != "identity" {
		t.Errorf("tarball Accept-Encoding = %q, want identity", got)
	}
}

func TestA401IsRetriedOnceWithAFreshToken(t *testing.T) {
	for _, ep := range testEndpoints {
		t.Run(ep, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{Status: 401, Body: `{"message":"Bad credentials"}`})
			e.mustRead(testSource("app"))
			if inv := e.tokens.invalidations(); len(inv) != 1 || inv[0] != testRepoURL {
				t.Errorf("invalidations = %v, want one for %s", inv, testRepoURL)
			}
			var api []fakeRequest
			for _, r := range e.gh.requests() {
				if r.Server == "api" {
					api = append(api, r)
				}
			}
			first := -1
			for i, r := range api {
				if r.Endpoint == ep {
					first = i
					break
				}
			}
			for i, r := range api {
				want := "Bearer test-installation-token-2"
				if i <= first {
					want = "Bearer test-installation-token-1"
				}
				if got := r.Header.Get("Authorization"); got != want {
					t.Errorf("api request %d (%s) Authorization = %q, want %q", i, r.Endpoint, got, want)
				}
			}
			if n := len(e.gh.requestsTo(ep)); n != 2 {
				t.Errorf("%s: %d requests, want 2", ep, n)
			}
		})
	}
}

func TestA404IsRetriedLikeA401(t *testing.T) {
	for _, ep := range []string{fakeEndpointTree, fakeEndpointTarball} {
		t.Run(ep, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{Status: 404})
			e.mustRead(testSource("app"))
			if inv := e.tokens.invalidations(); len(inv) != 1 {
				t.Errorf("invalidations = %v", inv)
			}
			if n := len(e.gh.requestsTo(ep)); n != 2 {
				t.Errorf("%d requests, want 2", n)
			}
		})
	}
}

func TestASecond404OnTreeOrTarballIsAPlainError(t *testing.T) {
	for _, ep := range []string{fakeEndpointTree, fakeEndpointTarball} {
		t.Run(ep, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{Status: 404}, fakeReply{Status: 404})
			_, err := e.read(testSource("app"))
			if err == nil {
				t.Fatal("want an error")
			}
			for _, s := range []error{ErrAccessDenied, ErrRevisionNotFound, ErrReadTimeout} {
				if errors.Is(err, s) {
					t.Errorf("err %v is the sentinel %v", err, s)
				}
			}
			if !strings.Contains(err.Error(), "404") {
				t.Errorf("the error does not name the status: %v", err)
			}
			testNoLeak(t, err)
			testNoRenderer(t, e)
		})
	}
}

func TestATwo401sAreAccessDenied(t *testing.T) {
	for _, ep := range testEndpoints {
		t.Run(ep, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{Status: 401}, fakeReply{Status: 401})
			_, err := e.read(testSource("app"))
			if !errors.Is(err, ErrAccessDenied) {
				t.Fatalf("err = %v, want ErrAccessDenied", err)
			}
			testNoLeak(t, err)
			if n := len(e.gh.requestsTo(ep)); n != 2 {
				t.Errorf("%d requests to %s, want 2", n, ep)
			}
			testNoRenderer(t, e)
		})
	}
}

func TestA403ThatIsNotARateLimitIsAccessDenied(t *testing.T) {
	for _, ep := range testEndpoints {
		t.Run(ep, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{
				Status: 403,
				Header: http.Header{"X-Ratelimit-Remaining": {"4999"}},
				Body:   `{"message":"Resource not accessible by integration"}`,
			})
			_, err := e.read(testSource("app"))
			if !errors.Is(err, ErrAccessDenied) {
				t.Fatalf("err = %v, want ErrAccessDenied", err)
			}
			testNoLeak(t, err)
			if n := len(e.gh.requestsTo(ep)); n != 1 {
				t.Errorf("%d requests to %s, want 1 (no retry)", n, ep)
			}
			if inv := e.tokens.invalidations(); len(inv) != 0 {
				t.Errorf("invalidations = %v, want none", inv)
			}
			testNoRenderer(t, e)
		})
	}
}

func TestRateLimitAnswers(t *testing.T) {
	for _, ep := range testEndpoints {
		t.Run(ep+"/403 with reset", func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{
				Status: 403,
				Header: http.Header{
					"X-Ratelimit-Remaining": {"0"},
					"X-Ratelimit-Reset":     {testItoa(e.clock.Now().Unix() + 90)},
				},
				Body: `{"message":"API rate limit exceeded"}`,
			})
			_, err := e.read(testSource("app"))
			var rl *githubapp.RateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("err = %v, want a *RateLimitError", err)
			}
			if rl.RetryAfter != 90*time.Second {
				t.Errorf("RetryAfter = %v, want 90s", rl.RetryAfter)
			}
			testNoLeak(t, err)
			if n := len(e.gh.requestsTo(ep)); n != 1 {
				t.Errorf("%d requests to %s, want 1 (no retry)", n, ep)
			}
			testNoRenderer(t, e)
		})
		t.Run(ep+"/429 without headers", func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(ep, fakeReply{Status: 429})
			_, err := e.read(testSource("app"))
			var rl *githubapp.RateLimitError
			if !errors.As(err, &rl) || rl.RetryAfter != 60*time.Second {
				t.Errorf("err = %v, want a *RateLimitError of 60s", err)
			}
		})
	}
	t.Run("Retry-After header", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.gh.reply(fakeEndpointCommits, fakeReply{Status: 429, Header: http.Header{"Retry-After": {"17"}}})
		_, err := e.read(testSource("app"))
		var rl *githubapp.RateLimitError
		if !errors.As(err, &rl) || rl.RetryAfter != 17*time.Second {
			t.Errorf("err = %v, want a *RateLimitError of 17s", err)
		}
	})
}

func testItoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestTokenSourceErrorsPassThroughWithoutACall(t *testing.T) {
	rl := &githubapp.RateLimitError{RetryAfter: 30 * time.Second}
	tests := []struct {
		name string
		err  error
		is   func(error) bool
	}{
		{"not installed", githubapp.ErrNotInstalled, func(err error) bool { return errors.Is(err, githubapp.ErrNotInstalled) }},
		{"suspended", githubapp.ErrSuspended, func(err error) bool { return errors.Is(err, githubapp.ErrSuspended) }},
		{"rate limit", rl, func(err error) bool {
			var got *githubapp.RateLimitError
			return errors.As(err, &got) && got.RetryAfter == 30*time.Second
		}},
	}
	for _, tc := range tests {
		for _, ep := range []string{"Read", "Resolve", "ReadAt"} {
			t.Run(tc.name+"/"+ep, func(t *testing.T) {
				e := testNewEnv(t, testApp())
				e.tokens.err = tc.err
				r := e.reader()
				var err error
				switch ep {
				case "Read":
					_, err = r.Read(context.Background(), testSource("app"))
				case "Resolve":
					_, err = r.Resolve(context.Background(), testSource("app"))
				case "ReadAt":
					_, err = r.ReadAt(context.Background(), testSource("app"), testSHA(1))
				}
				if err == nil || !tc.is(err) {
					t.Fatalf("err = %v", err)
				}
				if n := len(e.gh.requests()); n != 0 {
					t.Errorf("%d requests reached the fake", n)
				}
				testNoRenderer(t, e)
			})
		}
	}
}

func TestServerErrorsNameTheStatus(t *testing.T) {
	for _, status := range []int{500, 503} {
		for _, ep := range testEndpoints {
			t.Run(testItoa(int64(status))+"/"+ep, func(t *testing.T) {
				e := testNewEnv(t, testApp())
				e.gh.reply(ep, fakeReply{Status: status, Body: `{"message":"Server Error"}`})
				_, err := e.read(testSource("app"))
				if err == nil {
					t.Fatal("want an error")
				}
				if !strings.Contains(err.Error(), testItoa(int64(status))) {
					t.Errorf("the error does not name the status: %v", err)
				}
				for _, s := range []error{ErrAccessDenied, ErrRevisionNotFound, ErrReadTimeout} {
					if errors.Is(err, s) {
						t.Errorf("err %v is the sentinel %v", err, s)
					}
				}
				testNoLeak(t, err)
				testNoRenderer(t, e)
				if n := len(e.gh.requestsTo(ep)); n != 1 {
					t.Errorf("%d requests to %s, want 1", n, ep)
				}
			})
		}
	}
}

func TestLongErrorMessagesAreCut(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.reply(fakeEndpointCommits, fakeReply{Status: 500, Body: `{"message":"` + strings.Repeat("x", 5000) + `"}`})
	_, err := e.read(testSource("app"))
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), strings.Repeat("x", 201)) {
		t.Errorf("the GitHub message is not cut at 200 bytes: %d bytes of error", len(err.Error()))
	}
}

func TestRedirectsOnAPICallsAreErrors(t *testing.T) {
	// The tarball call is left out: its redirect is followed once by design.
	for _, ep := range []string{fakeEndpointCommits, fakeEndpointTree} {
		for _, status := range []int{301, 307} {
			t.Run(testItoa(int64(status))+"/"+ep, func(t *testing.T) {
				e := testNewEnv(t, testApp())
				sink, hits := fakeSink(t)
				e.gh.reply(ep, fakeReply{Status: status, Header: http.Header{"Location": {sink.URL + "/elsewhere?token=x"}}})
				_, err := e.read(testSource("app"))
				if err == nil {
					t.Fatal("want an error")
				}
				testNoLeak(t, err)
				if hits.Load() != 0 {
					t.Errorf("the Location target received %d requests", hits.Load())
				}
				testNoRenderer(t, e)
			})
		}
	}
}

func TestTarballRedirectDropsTheToken(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.mustRead(testSource("app"))
	api := e.gh.requestsTo(fakeEndpointTarball)
	if len(api) != 1 || api[0].Header.Get("Authorization") != "Bearer test-installation-token-1" {
		t.Fatalf("API tarball requests = %+v", api)
	}
	if api[0].Path != "/repos/acme/payments/tarball/"+e.gh.sha {
		t.Errorf("tarball path = %s", api[0].Path)
	}
	cl := e.gh.requestsTo(fakeEndpointCodeload)
	if len(cl) != 1 {
		t.Fatalf("codeload requests = %d, want exactly 1", len(cl))
	}
	h := cl[0].Header
	if cl[0].Method != http.MethodGet {
		t.Errorf("codeload method = %s", cl[0].Method)
	}
	for _, k := range []string{"Authorization", "X-Github-Api-Version", "Accept", "Cookie", "Referer"} {
		if v := h.Get(k); v != "" {
			t.Errorf("codeload request carries %s: %q", k, v)
		}
	}
	if h.Get("User-Agent") == "" {
		t.Error("codeload request has no User-Agent")
	}
	if got := h.Get("Accept-Encoding"); got != "identity" {
		t.Errorf("codeload Accept-Encoding = %q, want identity", got)
	}
	if cl[0].Query != "token="+testCodeloadToken {
		t.Errorf("codeload query = %q, want it intact", cl[0].Query)
	}
}

func TestTarballAnsweredDirectly(t *testing.T) {
	viaCodeload := testNewEnv(t, testApp())
	viaCodeload.mustRead(testSource("app"))
	direct := testNewEnv(t, testApp())
	direct.gh.tarballDirect = true
	direct.mustRead(testSource("app"))
	if n := len(direct.gh.requestsTo(fakeEndpointCodeload)); n != 0 {
		t.Errorf("%d codeload requests, want none", n)
	}
	a, b := viaCodeload.renderer.requests(), direct.renderer.requests()
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("render calls: %d and %d", len(a), len(b))
	}
	testSameFiles(t, b[0].Files, a[0].Files)
}

func TestBadRedirectsFetchNothing(t *testing.T) {
	t.Run("Location to a public http host", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		tr := &fakeTransport{}
		e.cfg.HTTPClient = &http.Client{Transport: tr}
		e.gh.location = "http://example.invalid/x"
		_, err := e.read(testSource("app"))
		if err == nil {
			t.Fatal("want an error")
		}
		testNoLeak(t, err)
		if tr.asked("example.invalid") {
			t.Error("the redirect target was fetched")
		}
		testNoRenderer(t, e)
	})
	t.Run("302 without Location", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.gh.noLocation = true
		_, err := e.read(testSource("app"))
		if err == nil {
			t.Fatal("want an error")
		}
		testNoLeak(t, err)
		testNoRenderer(t, e)
	})
	t.Run("codeload redirects again", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		sink, hits := fakeSink(t)
		e.gh.reply(fakeEndpointCodeload, fakeReply{Status: 302, Header: http.Header{"Location": {sink.URL + "/again"}}})
		_, err := e.read(testSource("app"))
		if err == nil {
			t.Fatal("want an error")
		}
		testNoLeak(t, err)
		if hits.Load() != 0 {
			t.Errorf("the second redirect target received %d requests", hits.Load())
		}
		testNoRenderer(t, e)
	})
}

func TestCodeloadNon200IsAPlainError(t *testing.T) {
	for _, status := range []int{401, 403, 404, 500} {
		t.Run(testItoa(int64(status)), func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(fakeEndpointCodeload, fakeReply{Status: status})
			_, err := e.read(testSource("app"))
			if err == nil {
				t.Fatal("want an error")
			}
			if errors.Is(err, ErrAccessDenied) {
				t.Errorf("a codeload %d must not be ErrAccessDenied: %v", status, err)
			}
			if !strings.Contains(err.Error(), testItoa(int64(status))) {
				t.Errorf("the error does not name the status: %v", err)
			}
			testNoLeak(t, err)
			if inv := e.tokens.invalidations(); len(inv) != 0 {
				t.Errorf("invalidations = %v, a codeload answer says nothing about the token", inv)
			}
			if n := len(e.gh.requestsTo(fakeEndpointCodeload)); n != 1 {
				t.Errorf("%d codeload requests, want 1", n)
			}
			testNoRenderer(t, e)
		})
	}
}

func TestReadTimeoutBoundsTheGitHubCalls(t *testing.T) {
	for _, ep := range append(testEndpoints, fakeEndpointCodeload) {
		t.Run(ep, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.cfg.ReadTimeout = 200 * time.Millisecond
			e.gh.reply(ep, fakeReply{Hang: true})
			start := time.Now()
			_, err := e.read(testSource("app"))
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Errorf("took %v", elapsed)
			}
			if !errors.Is(err, ErrReadTimeout) {
				t.Fatalf("err = %v, want ErrReadTimeout", err)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err %v also is context.DeadlineExceeded", err)
			}
			testNoLeak(t, err)
			testNoRenderer(t, e)
		})
	}
}

func TestResolveTimesOut(t *testing.T) {
	e := testNewEnv(t, nil)
	e.cfg.ReadTimeout = 200 * time.Millisecond
	e.gh.reply(fakeEndpointCommits, fakeReply{Hang: true})
	_, err := e.reader().Resolve(context.Background(), testSource("app"))
	if !errors.Is(err, ErrReadTimeout) || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

func TestACallersDeadlineIsNotAReadTimeout(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.reply(fakeEndpointTree, fakeReply{Hang: true})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := e.reader().Read(ctx, testSource("app"))
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrReadTimeout) {
		t.Errorf("err = %v, want the caller's deadline", err)
	}
}

func TestCanceledContext(t *testing.T) {
	t.Run("canceled while a call hangs", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.gh.reply(fakeEndpointTree, fakeReply{Hang: true})
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for len(e.gh.requestsTo(fakeEndpointTree)) == 0 {
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
		}()
		_, err := e.reader().Read(ctx, testSource("app"))
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrReadTimeout) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		testNoLeak(t, err)
		testNoRenderer(t, e)
	})
	t.Run("canceled before the call", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := e.reader().Read(ctx, testSource("app")); !errors.Is(err, context.Canceled) {
			t.Errorf("Read err = %v, want context.Canceled", err)
		}
		if _, err := e.reader().Resolve(ctx, testSource("app")); !errors.Is(err, context.Canceled) {
			t.Errorf("Resolve err = %v, want context.Canceled", err)
		}
	})
}

func TestCutArchiveStreams(t *testing.T) {
	tests := []struct {
		name string
		mod  func(g *fakeGitHub)
	}{
		{"closed after half the gzip bytes", func(g *fakeGitHub) { g.codeloadCut = 0.5 }},
		{"closed after a few bytes", func(g *fakeGitHub) { g.codeloadCut = 0.02 }},
		{"closed just before the end", func(g *fakeGitHub) { g.codeloadCut = 0.97 }},
		// The served bytes stop after a flushed, complete tar entry: no tar
		// end blocks and no gzip trailer.
		{"cut exactly after a complete tar entry", func(g *fakeGitHub) { g.archiveOpts = testTarOpts{noTarFooter: true, noGzipClose: true} }},
		// A complete gzip stream whose tar lacks its end-of-archive blocks.
		{"closed gzip without the tar end blocks", func(g *fakeGitHub) { g.archiveOpts = testTarOpts{noTarFooter: true} }},
		{"without the gzip trailer", func(g *fakeGitHub) { g.archiveOpts = testTarOpts{noGzipClose: true} }},
		{"not gzip at all", func(g *fakeGitHub) {
			g.archiveRaw = func([]byte) []byte { return []byte("<html>not an archive</html>") }
		}},
		{"empty body", func(g *fakeGitHub) { g.archiveRaw = func([]byte) []byte { return nil } }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			tc.mod(e.gh)
			snap, err := e.read(testSource("app"))
			if err == nil {
				t.Fatalf("want an error, got a snapshot with %d problems", len(snap.Problems))
			}
			if snap.Digest != "" || snap.Objects != nil || snap.Problems != nil {
				t.Errorf("an error comes with the zero snapshot, got %+v", snap)
			}
			testNoLeak(t, err)
			testNoRenderer(t, e)
		})
	}
}

func TestClosedListenersLeakNothing(t *testing.T) {
	t.Run("API", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.reader()
		e.gh.API.Close()
		_, err := e.read(testSource("app"))
		if err == nil {
			t.Fatal("want an error")
		}
		testNoLeak(t, err)
		if _, err := e.reader().Resolve(context.Background(), testSource("app")); err == nil {
			t.Error("Resolve: want an error")
		} else {
			testNoLeak(t, err)
		}
	})
	t.Run("codeload", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.gh.Codeload.Close()
		_, err := e.read(testSource("app"))
		if err == nil {
			t.Fatal("want an error")
		}
		testNoLeak(t, err)
		testNoRenderer(t, e)
	})
}

// GitHub may echo the credential in an error answer's message; the returned
// error must never carry it.
func TestErrorAnswerEchoingTheTokenIsNotQuoted(t *testing.T) {
	echo := fakeReply{Status: 500, Body: `{"message":"bad credential test-installation-token-1 test-installation-token-2 test-codeload-token-1"}`}
	echo404 := fakeReply{Status: 404, Body: echo.Body}
	tests := []struct {
		name     string
		endpoint string
		replies  []fakeReply
		resolve  bool
	}{
		{"resolve 500", fakeEndpointCommits, []fakeReply{echo}, true},
		{"resolve 422", fakeEndpointCommits, []fakeReply{{Status: 422, Body: echo.Body}}, true},
		{"resolve 404 twice", fakeEndpointCommits, []fakeReply{echo404, echo404}, true},
		{"tree 500", fakeEndpointTree, []fakeReply{echo}, false},
		{"tree 404 twice", fakeEndpointTree, []fakeReply{echo404, echo404}, false},
		{"tarball 500", fakeEndpointTarball, []fakeReply{echo}, false},
		{"tarball 404 twice", fakeEndpointTarball, []fakeReply{echo404, echo404}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.reply(tc.endpoint, tc.replies...)
			var err error
			if tc.resolve {
				_, err = e.reader().Resolve(context.Background(), testSource("app"))
			} else {
				_, err = e.read(testSource("app"))
			}
			if err == nil {
				t.Fatal("want an error")
			}
			testNoLeak(t, err)
			testNoRenderer(t, e)
		})
	}
}
