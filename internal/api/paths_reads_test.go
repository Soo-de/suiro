package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// testReadsSpy counts the reads of a wrapped reader and can fail either.
type testReadsSpy struct {
	api.AnalysisReader
	analysisErr, pathsErr error
	analysis, paths       atomic.Int32
}

func (r *testReadsSpy) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	r.analysis.Add(1)
	if r.analysisErr != nil {
		return model.Analysis{}, r.analysisErr
	}
	return r.AnalysisReader.Analysis(ctx, id)
}

func (r *testReadsSpy) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	r.paths.Add(1)
	if r.pathsErr != nil {
		return store.PathPage{}, r.pathsErr
	}
	return r.AnalysisReader.Paths(ctx, id, f, p)
}

// testReadsServe serves a listPaths request through a spy over the setup's
// store and returns status, body and the log.
func testReadsServe(t *testing.T, s handlerSetup, spy *testReadsSpy, id model.AnalysisID, query string) (int, []byte, string) {
	t.Helper()
	spy.AnalysisReader = s.store
	log := &bytes.Buffer{}
	h, err := api.NewHandler(handlerOptions(spy, handlerLister{}, log))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analyses/"+pathsID(id)+"/paths?"+query, nil))
	return rec.Code, rec.Body.Bytes(), log.String()
}

func TestListPathsNonEmptyPageDoesNotReadTheAnalysis(t *testing.T) {
	queries := map[string]string{
		"namespace":   "namespace=data",
		"endpoint":    "endpoint=" + pathsQ(storetest.LabAPI),
		"source":      "source=" + pathsQ(storetest.LabWeb),
		"destination": "destination=" + pathsQ(storetest.LabDB),
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			s := newHandlerSetup(t, handlerLister{})
			spy := &testReadsSpy{}
			status, body, _ := testReadsServe(t, s, spy, s.lab, q)
			if l := pathsList(t, status, body); len(l.Items) == 0 {
				t.Fatalf("query %q gave an empty page; the test needs a non-empty one", q)
			}
			if n := spy.analysis.Load(); n != 0 {
				t.Errorf("Analysis read %d times, want 0", n)
			}
			if n := spy.paths.Load(); n == 0 {
				t.Errorf("Paths was not read")
			}
			// The same query through the plain store gives the same bytes.
			_, plain := pathsGet(t, s, pathsID(s.lab), q)
			if !bytes.Equal(body, plain) {
				t.Errorf("body through the spy differs:\n%s\n%s", body, plain)
			}
		})
	}
}

func TestListPathsEmptyPageChecksTheAnalysis(t *testing.T) {
	missing := "k8s:apps/Deployment/shop/nope"
	tests := []struct {
		name       string
		failed     bool
		query      string
		wantStatus int
		wantCode   string
	}{
		{"known endpoint, no paths", false, "source=" + pathsQ(storetest.LabAPI) + "&destination=" + pathsQ(storetest.LabAPI), 200, ""},
		{"namespace without paths", false, "namespace=ops", 200, ""},
		{"unknown endpoint", false, "endpoint=" + url.QueryEscape(missing), 404, "endpoint-not-found"},
		{"unknown source", false, "source=" + url.QueryEscape(missing), 404, "endpoint-not-found"},
		{"failed analysis", true, "endpoint=" + pathsQ(storetest.LabAPI), 409, "analysis-failed"},
		{"failed analysis, unknown endpoint", true, "endpoint=" + url.QueryEscape(missing), 409, "analysis-failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newHandlerSetup(t, handlerLister{})
			id := s.lab
			if tt.failed {
				id = s.failed
			}
			spy := &testReadsSpy{}
			status, body, _ := testReadsServe(t, s, spy, id, tt.query)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", status, tt.wantStatus, body)
			}
			if tt.wantCode != "" {
				if e := handlerProblem(t, body); e.Code != tt.wantCode {
					t.Errorf("code = %q, want %q", e.Code, tt.wantCode)
				}
			} else if l := pathsList(t, status, body); len(l.Items) != 0 || !strings.Contains(string(body), "[]") {
				t.Errorf("body = %s, want an empty items array", body)
			}
			if n := spy.analysis.Load(); n == 0 {
				t.Errorf("Analysis was not read for an empty page")
			}
		})
	}
}

func TestListPathsUnknownAnalysisWithEmptyPage(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	spy := &testReadsSpy{}
	status, body, _ := testReadsServe(t, s, spy, s.lab+s.failed+100, "namespace=ops")
	pathsWantProblem(t, status, body, 404, "analysis-not-found", "")
}

func TestListPathsReadErrorsOnThePagedRead(t *testing.T) {
	tests := []struct {
		name       string
		spy        *testReadsSpy
		wantStatus int
		wantCode   string
		wantLogged bool
	}{
		{"paged read, not found", &testReadsSpy{pathsErr: fmt.Errorf("read: %w", store.ErrNotFound)}, 404, "analysis-not-found", false},
		{"paged read, plain error", &testReadsSpy{pathsErr: errors.New("secret-backend-failure")}, 500, "internal-error", true},
		{"whole read, empty page, plain error", &testReadsSpy{analysisErr: errors.New("secret-backend-failure")}, 500, "internal-error", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newHandlerSetup(t, handlerLister{})
			q := "namespace=data"
			if tt.spy.analysisErr != nil {
				q = "namespace=ops"
			}
			status, body, log := testReadsServe(t, s, tt.spy, s.lab, q)
			pathsWantProblem(t, status, body, tt.wantStatus, tt.wantCode, "")
			if bytes.Contains(body, []byte("secret-backend-failure")) {
				t.Errorf("body carries the internal error: %s", body)
			}
			if tt.wantLogged && !strings.Contains(log, "listPaths") {
				t.Errorf("log %q does not name listPaths", log)
			}
		})
	}
}
