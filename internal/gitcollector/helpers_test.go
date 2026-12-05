package gitcollector

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha1" //nolint:gosec // git object IDs are SHA-1; integrity, not security
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	testSourceID model.SourceID = "acme/payments"
	testRepoURL  string         = "https://github.com/acme/payments"
)

// testBlobID is git's object ID of a blob: SHA-1 of "blob <size>\0<content>".
func testBlobID(content []byte) string {
	h := sha1.New() //nolint:gosec // see the import
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// testSHA is a 40-hex commit ID that differs per n.
func testSHA(n int) string { return fmt.Sprintf("c0de%036x", n) }

// testSource is a plain git source of the demo repository.
func testSource(path string) model.Source {
	return model.Source{
		ID:   testSourceID,
		Kind: model.SourceGit,
		Git: &model.GitSource{
			RepoURL:        testRepoURL,
			Path:           path,
			TargetRevision: "main",
			Render:         model.RenderPlain,
			Namespace:      "default",
		},
	}
}

// testObject is a ConfigMap object as a renderer would return it.
func testObject(name string) model.Object {
	const kind model.ObjectKind = "k8s:core/ConfigMap"
	return model.Object{
		Kind:   kind,
		Key:    model.NewObjectKey(kind, "default", name),
		Origin: model.Origin{Source: testSourceID, File: "app/" + name + ".yaml"},
		Body:   []byte(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"` + name + `","namespace":"default"}}`),
	}
}

// fakeClock is a settable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func fakeNewClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.FixedZone("UTC+3", 3*3600))}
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

// fakeTokenCall is one Token request.
type fakeTokenCall struct {
	RepoURL string
	Perms   githubapp.Permissions
}

// fakeTokens is a githubapp.TokenSource that mints test-installation-token-<n>
// and keeps it until Invalidate, like the real cache.
type fakeTokens struct {
	mu          sync.Mutex
	clock       *fakeClock
	mints       int
	cached      *githubapp.Token
	calls       []fakeTokenCall
	invalidated []string

	err                error // returned by every Token call
	errAfterInvalidate error // returned by Token once the cache was dropped
}

var _ githubapp.TokenSource = (*fakeTokens)(nil)

func (f *fakeTokens) Token(_ context.Context, repoURL string, perms githubapp.Permissions) (githubapp.Token, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeTokenCall{repoURL, perms})
	if f.err != nil {
		return githubapp.Token{}, f.err
	}
	if f.cached == nil {
		if f.errAfterInvalidate != nil && len(f.invalidated) > 0 {
			return githubapp.Token{}, f.errAfterInvalidate
		}
		f.mints++
		canonical := repoURL
		if repo, err := githubapp.ParseRepoURL(repoURL); err == nil {
			canonical = repo.URL()
		}
		tok := githubapp.NewToken(fmt.Sprintf("test-installation-token-%d", f.mints), canonical, f.clock.Now().Add(time.Hour))
		f.cached = &tok
	}
	return *f.cached, nil
}

func (f *fakeTokens) Invalidate(repoURL string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invalidated = append(f.invalidated, repoURL)
	f.cached = nil
}

func (f *fakeTokens) tokenCalls() []fakeTokenCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeTokenCall(nil), f.calls...)
}

func (f *fakeTokens) invalidations() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.invalidated...)
}

// fakeRenderer records requests and answers with result and err, or with fn.
type fakeRenderer struct {
	mu     sync.Mutex
	reqs   []rpc.RenderRequest
	result rpc.RenderResult
	err    error
	fn     func(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error)
}

var _ rpc.Renderer = (*fakeRenderer)(nil)

func (f *fakeRenderer) Render(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	fn, res, err := f.fn, f.result, f.err
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return res, err
}

func (f *fakeRenderer) requests() []rpc.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rpc.RenderRequest(nil), f.reqs...)
}

// testEnv wires a fake GitHub, tokens, renderer and clock to a Reader.
// Tests change cfg and the fakes before the first call to reader or read.
type testEnv struct {
	t        *testing.T
	gh       *fakeGitHub
	tokens   *fakeTokens
	renderer *fakeRenderer
	clock    *fakeClock
	cfg      ReaderConfig
	built    *Reader
}

func testNewEnv(t *testing.T, tree *fakeTree) *testEnv {
	t.Helper()
	if tree == nil {
		tree = fakeNewTree()
	}
	e := &testEnv{t: t, gh: fakeNewGitHub(tree), clock: fakeNewClock(), renderer: &fakeRenderer{}}
	t.Cleanup(e.gh.close)
	e.tokens = &fakeTokens{clock: e.clock}
	e.cfg = ReaderConfig{
		Tokens:       e.tokens,
		Renderer:     e.renderer,
		APIURL:       "", // set from the fake when the reader is built
		MessageLimit: 1 << 20,
		ObjectLimit:  100,
		FileLimit:    1 << 20,
		ArchiveLimit: 1 << 30,
		ReadTimeout:  10 * time.Second,
		Now:          e.clock.Now,
	}
	return e
}

// reader builds the Reader once; a config that cannot build fails the test.
func (e *testEnv) reader() *Reader {
	e.t.Helper()
	if e.built != nil {
		return e.built
	}
	if e.cfg.APIURL == "" {
		e.cfg.APIURL = e.gh.apiURL()
	}
	r, err := NewReader(e.cfg)
	if err != nil {
		e.t.Fatalf("NewReader: %v", err)
	}
	e.built = r
	return r
}

func (e *testEnv) read(src model.Source) (model.Snapshot, error) {
	e.t.Helper()
	return e.reader().Read(context.Background(), src)
}

// mustRead reads and fails the test on an error.
func (e *testEnv) mustRead(src model.Source) model.Snapshot {
	e.t.Helper()
	snap, err := e.read(src)
	if err != nil {
		e.t.Fatalf("Read: %v", err)
	}
	return snap
}

// testNoLeak fails when err's text holds a URL, a query string or a token.
func testNoLeak(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, bad := range []string{"://", "?token=", "test-installation-token", "test-codeload-token"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error text %q holds %q", err.Error(), bad)
		}
	}
}

// testWantProblems compares problems exactly, in order.
func testWantProblems(t *testing.T, got []model.Problem, want ...model.Problem) {
	t.Helper()
	if len(want) == 0 {
		want = nil
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("problems:\n got %s\nwant %s", testFmtProblems(got), testFmtProblems(want))
	}
}

func testFmtProblems(ps []model.Problem) string {
	var parts []string
	for _, p := range ps {
		s := fmt.Sprintf("{%s %q %q", p.Reason, p.Subject, p.Message)
		if p.Origin != nil {
			s += fmt.Sprintf(" %+v", *p.Origin)
		}
		parts = append(parts, s+"}")
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// testPathProblem is a problem about one repository path, as Files makes it.
func testPathProblem(reason model.ReasonCode, text, path string) model.Problem {
	return model.Problem{
		Reason:  reason,
		Subject: string(testSourceID),
		Message: text + " in " + path,
		Origin:  &model.Origin{Source: testSourceID, File: path},
	}
}

// testSourceProblem is an input-level problem about the source as a whole.
func testSourceProblem(reason model.ReasonCode, text string) model.Problem {
	return model.Problem{Reason: reason, Subject: string(testSourceID), Message: text}
}

// testRenderService starts the real renderer for the in-process tests.
func testRenderService(t *testing.T) *render.Service {
	t.Helper()
	s, err := render.New(render.Options{
		Timeout:           60 * time.Second,
		MemoryLimit:       1 << 30,
		Workers:           1,
		ObjectLimit:       1000,
		MessageLimit:      64 << 20,
		ExpectationsLimit: 100,
		TempDir:           t.TempDir(),
	})
	if err != nil {
		t.Fatalf("render.New: %v", err)
	}
	return s
}

// The tests below pin the harness itself against outside sources.

// Pro Git 10.2 "Git Objects": echo 'test content' | git hash-object --stdin.
func TestHarnessBlobIDMatchesProGit(t *testing.T) {
	if got, want := testBlobID([]byte("test content\n")), "d670460b4b4aece5915caf5c68d12f560a9fe3e4"; got != want {
		t.Errorf("testBlobID = %s, want %s", got, want)
	}
	// git hash-object of the empty blob.
	if got, want := testBlobID(nil), "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"; got != want {
		t.Errorf("empty blob = %s, want %s", got, want)
	}
}

// git-archive(1): a pax global header with the commit, a prefix directory,
// then the entries beneath it.
func TestHarnessTarballLayout(t *testing.T) {
	tree := fakeNewTree().file("a/x.yaml", "k: v\n").exec("run.sh", "#!/bin/sh\n").link("a/l", "x.yaml").gitlink("vendor/lib")
	gh := fakeNewGitHub(tree)
	t.Cleanup(gh.close)
	sha := testSHA(7)
	zr, err := gzip.NewReader(testBytesReader(gh.archive(sha)))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var got []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%c %s %o", h.Typeflag, h.Name, h.Mode))
		if h.Typeflag == tar.TypeXGlobalHeader && h.PAXRecords["comment"] != sha {
			t.Errorf("global header comment = %q, want %s", h.PAXRecords["comment"], sha)
		}
	}
	want := []string{
		"g pax_global_header 0",
		"5 acme-payments-c0de000/ 755",
		"5 acme-payments-c0de000/a/ 755",
		"2 acme-payments-c0de000/a/l 777",
		"0 acme-payments-c0de000/a/x.yaml 644",
		"0 acme-payments-c0de000/run.sh 755",
		"5 acme-payments-c0de000/vendor/ 755",
		"5 acme-payments-c0de000/vendor/lib/ 755",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entries:\n got %q\nwant %q", got, want)
	}
}

func testBytesReader(b []byte) io.Reader { return strings.NewReader(string(b)) }

// The archive edits the tests rely on must survive archive/tar's writer.
func TestHarnessTarballOddEntries(t *testing.T) {
	sha := testSHA(1)
	prefix := "acme-payments-" + sha[:7]
	es := []testTarEntry{
		{Type: tar.TypeXGlobalHeader},
		{Type: tar.TypeDir},
		{Name: prefix + "/app/b\xffd.yaml", Type: tar.TypeReg, Content: []byte("x")},
		{Path: "app/hard", Type: tar.TypeLink, Linkname: prefix + "/app/np.yaml"},
		{Path: "app/null", Type: tar.TypeChar},
		{Name: "stray.txt", Type: tar.TypeReg, Content: []byte("x")},
	}
	for _, opts := range []testTarOpts{{}, {noTarFooter: true}, {noGzipClose: true}, {noTarFooter: true, noGzipClose: true}} {
		zr, err := gzip.NewReader(testBytesReader(testTarball(es, prefix, sha, opts)))
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(zr)
		var names []string
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			names = append(names, h.Name)
		}
		if len(names) != len(es) || names[2] != prefix+"/app/b\xffd.yaml" {
			t.Errorf("opts %+v: names = %q", opts, names)
		}
	}
}

func TestHarnessFakeGitHubRedirectsToCodeload(t *testing.T) {
	gh := fakeNewGitHub(fakeNewTree().file("a.yaml", "k: v\n"))
	t.Cleanup(gh.close)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	sha := testSHA(1)
	resp, err := client.Get(gh.apiURL() + "/repos/Acme/Payments/tarball/" + sha) //nolint:noctx // loopback fake
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || !strings.HasSuffix(loc, "?token="+testCodeloadToken) {
		t.Fatalf("status %d, location %q", resp.StatusCode, loc)
	}
	resp, err = client.Get(loc) //nolint:noctx // loopback fake
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("codeload status %d", resp.StatusCode)
	}
	if n := len(gh.requestsTo(fakeEndpointCodeload)); n != 1 {
		t.Errorf("codeload requests = %d, want 1", n)
	}
}
