package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testRemoteRun is testRunCLI with the CLI's settings.
func testRemoteRun(t *testing.T, cfg config.CLI, args ...string) testCLIResult {
	t.Helper()
	var out, errOut bytes.Buffer
	err := RunCLI(context.Background(), cfg, args, &out, &errOut)
	var status *StatusError
	if err != nil && !errors.As(err, &status) {
		t.Fatalf("RunCLI(%q) returned %T %v, want nil or *StatusError", args, err, err)
	}
	r := testCLIResult{code: ExitCode(err), stdout: out.String(), stderr: errOut.String()}
	if r.code == ExitNoResult && r.stdout != "" {
		t.Errorf("RunCLI(%q) exits %d with stdout %q, want it empty", args, r.code, r.stdout)
	}
	return r
}

// fakeRemoteRecorder keeps every request its server gets.
type fakeRemoteRecorder struct {
	mu       sync.Mutex
	requests []*http.Request
}

func (f *fakeRemoteRecorder) all() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

func (f *fakeRemoteRecorder) paths() []string {
	out := []string{}
	for _, r := range f.all() {
		out = append(out, r.URL.Path)
	}
	return out
}

// fakeRemoteServe serves h on loopback and records its requests.
func fakeRemoteServe(t *testing.T, h http.Handler) (*httptest.Server, *fakeRemoteRecorder) {
	t.Helper()
	rec := &fakeRemoteRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.requests = append(rec.requests, r.Clone(context.Background()))
		rec.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// fakeRemoteAnswer answers every request with one fixed response.
func fakeRemoteAnswer(status int, contentType, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

// fakeRemoteRoutes answers 200 with the JSON body of the request's path.
func fakeRemoteRoutes(bodies map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
}

type fakeRemoteLister struct {
	environments []api.Environment
	err          error
}

func (l fakeRemoteLister) Environments(context.Context) ([]api.Environment, error) {
	return l.environments, l.err
}

type fakeRemoteSources struct{}

func (fakeRemoteSources) Sources(context.Context, string) (api.SourceList, error) {
	return api.SourceList{}, fmt.Errorf("%w: not served", api.ErrEnvironmentNotFound)
}

type fakeRemoteExplainer struct{}

func (fakeRemoteExplainer) Explain(context.Context, model.Analysis, model.PathKey) (model.PathDetail, error) {
	return model.PathDetail{}, api.ErrExplainUnavailable
}

// fakeRemoteCreated is the CreatedAt of every analysis fakeRemoteAPI stores.
var fakeRemoteCreated = time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC)

// fakeRemoteAPI serves the real API handler over a memory store that holds
// analyses under the ids 1, 2, ... in the order given.
func fakeRemoteAPI(t *testing.T, lister api.EnvironmentLister, analyses ...testutil.Listed) (*httptest.Server, *fakeRemoteRecorder) {
	t.Helper()
	s := memory.New(func() time.Time { return fakeRemoteCreated })
	for i, a := range analyses {
		id, err := s.SaveAnalysis(context.Background(), a.ToModel(t))
		if err != nil {
			t.Fatalf("save analysis %d: %v", i+1, err)
		}
		if id != model.AnalysisID(i+1) {
			t.Fatalf("analysis %d got id %d", i+1, id)
		}
	}
	h, err := api.NewHandler(api.Options{
		Analyses: s, Environments: lister, Sources: fakeRemoteSources{}, Explainer: fakeRemoteExplainer{},
		ExplainTimeout: time.Second, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return fakeRemoteServe(t, h)
}

// fakeRemoteDeadAddress is a loopback host:port that nothing listens on.
func fakeRemoteDeadAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// testRemoteBody is the body of a 200 answer to GET path.
func testRemoteBody(t *testing.T, srv *httptest.Server, path string) []byte {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", path, resp.StatusCode, body)
	}
	return body
}

// testRemoteWantJSON checks that stdout is body indented by two spaces and
// ended by one newline.
func testRemoteWantJSON(t *testing.T, stdout string, body []byte) {
	t.Helper()
	var want bytes.Buffer
	if err := json.Indent(&want, bytes.TrimSpace(body), "", "  "); err != nil {
		t.Fatal(err)
	}
	want.WriteByte('\n')
	if stdout != want.String() {
		t.Errorf("stdout:\n%q\nwant:\n%q", stdout, want.String())
	}
}
