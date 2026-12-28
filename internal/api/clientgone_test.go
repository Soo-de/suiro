package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// testGoneReader fails every read with err.
type testGoneReader struct{ err error }

func (r testGoneReader) Analysis(context.Context, model.AnalysisID) (model.Analysis, error) {
	return model.Analysis{}, r.err
}

func (r testGoneReader) Paths(context.Context, model.AnalysisID, store.PathFilter, store.Page) (store.PathPage, error) {
	return store.PathPage{}, r.err
}

func (r testGoneReader) Analyses(context.Context, store.AnalysisFilter, model.AnalysisID, int) (store.AnalysisPage, error) {
	return store.AnalysisPage{}, r.err
}

// testGoneWriter records whether the handler wrote anything at all.
type testGoneWriter struct {
	header http.Header
	calls  int
	body   bytes.Buffer
}

func (w *testGoneWriter) Header() http.Header { return w.header }
func (w *testGoneWriter) WriteHeader(int)     { w.calls++ }
func (w *testGoneWriter) Write(b []byte) (int, error) {
	w.calls++
	return w.body.Write(b)
}

// testGoneHandler is a handler whose four sources of data all fail with err.
func testGoneHandler(t *testing.T, err error, log *bytes.Buffer) http.Handler {
	t.Helper()
	o := handlerOptions(testGoneReader{err}, handlerLister{err: err}, log)
	o.Sources = handlerSources{err: err}
	h, herr := api.NewHandler(o)
	if herr != nil {
		t.Fatal(herr)
	}
	return h
}

func TestClientGone(t *testing.T) {
	detail := "/api/v1/analyses/1/paths/detail?" + detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/80")
	ops := []struct{ name, target string }{
		{"getAnalysis", "/api/v1/analyses/1"},
		{"listPaths", "/api/v1/analyses/1/paths?namespace=shop"},
		{"listEnvironments", "/api/v1/environments"},
		{"listSources", "/api/v1/environments/lab/sources"},
		{"getPathDetail", detail},
	}
	tests := []struct {
		name      string
		err       error
		cancelled bool
		expired   bool // the deadline has passed
		wantGone  bool // nothing written, nothing logged
	}{
		{"canceled, request cancelled", fmt.Errorf("read: %w", context.Canceled), true, false, true},
		{"canceled, request live", fmt.Errorf("read: %w", context.Canceled), false, false, false},
		{"canceled, request deadline passed", fmt.Errorf("read: %w", context.Canceled), false, true, false},
		{"plain error, request cancelled", errors.New("backend down"), true, false, false},
		{"plain error, request live", errors.New("backend down"), false, false, false},
	}
	for _, op := range ops {
		for _, tt := range tests {
			t.Run(op.name+"/"+tt.name, func(t *testing.T) {
				log := &bytes.Buffer{}
				h := testGoneHandler(t, tt.err, log)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if tt.cancelled {
					cancel()
				}
				if tt.expired {
					var stop context.CancelFunc
					ctx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
					defer stop()
				}
				req := httptest.NewRequest(http.MethodGet, op.target, nil).WithContext(ctx)
				// A caller that has left does not wait for the shared run of
				// a summary, so it never learns of the failure.
				if tt.wantGone || op.name == "getAnalysis" && tt.name == "plain error, request cancelled" {
					w := &testGoneWriter{header: http.Header{}}
					h.ServeHTTP(w, req)
					if w.calls != 0 || w.body.Len() != 0 {
						t.Errorf("handler wrote (%d calls, body %q), want nothing", w.calls, w.body.String())
					}
					if log.Len() != 0 {
						t.Errorf("log = %q, want empty", log.String())
					}
					return
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != 500 {
					t.Fatalf("status = %d, want 500; body %s", rec.Code, rec.Body)
				}
				if e := handlerProblem(t, rec.Body.Bytes()); e.Code != "internal-error" {
					t.Errorf("code = %q, want internal-error", e.Code)
				}
				if !strings.Contains(log.String(), op.name) {
					t.Errorf("log %q does not name the operation %s", log.String(), op.name)
				}
			})
		}
	}
}
