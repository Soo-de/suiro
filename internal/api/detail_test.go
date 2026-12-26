package api_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// detailExplainer is a fake Explainer that records its calls.
type detailExplainer struct {
	mu       sync.Mutex
	calls    int
	analysis model.Analysis
	key      model.PathKey
	fn       func(ctx context.Context) (model.PathDetail, error)
}

func (e *detailExplainer) Explain(ctx context.Context, a model.Analysis, k model.PathKey) (model.PathDetail, error) {
	e.mu.Lock()
	e.calls++
	e.analysis, e.key = a, k
	e.mu.Unlock()
	return e.fn(ctx)
}

func (e *detailExplainer) called() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// detailValue is a detail of P9 that passes the PathDetail schema.
func detailValue() model.PathDetail {
	lab := storetest.Lab()
	var web, apiEp model.Endpoint
	for _, e := range lab.Endpoints {
		switch e.Key {
		case storetest.LabWeb:
			web = e
		case storetest.LabAPI:
			apiEp = e
		}
	}
	return model.PathDetail{
		Key:     lab.Paths[8].Key,
		Verdict: model.Allow,
		Classes: []model.ClassResult{{
			Pair:    model.ClassPair{Source: web.Classes[0], Destination: apiEp.Classes[0]},
			Outcome: model.Pass,
			Gates:   []model.GateResult{},
		}},
	}
}

// detailSetup is the handler setup with the given explainer and timeout.
func detailSetup(t *testing.T, ex api.Explainer, timeout time.Duration) handlerSetup {
	t.Helper()
	s := newHandlerSetup(t, handlerLister{})
	o := handlerOptions(s.store, handlerLister{}, s.log)
	o.Explainer = ex
	o.ExplainTimeout = timeout
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	s.h = h
	return s
}

func detailGet(t *testing.T, s handlerSetup, id, query string) (int, []byte) {
	t.Helper()
	target := "/api/v1/analyses/" + id + "/paths/detail"
	if query != "" {
		target += "?" + query
	}
	status, body, _ := handlerGet(t, s.h, "getPathDetail", target)
	return status, body
}

func detailQuery(source, destination model.EndpointKey, ports string) string {
	return "source=" + url.QueryEscape(string(source)) + "&destination=" + url.QueryEscape(string(destination)) +
		"&ports=" + url.QueryEscape(ports)
}

func detailOK() *detailExplainer {
	return &detailExplainer{fn: func(context.Context) (model.PathDetail, error) { return detailValue(), nil }}
}

func TestGetPathDetailReturnsTheExplainersDetail(t *testing.T) {
	ex := detailOK()
	s := detailSetup(t, ex, time.Second)
	q := detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")
	status, body := detailGet(t, s, pathsID(s.lab), q)
	if status != http.StatusOK {
		t.Fatalf("status = %d; body %s", status, body)
	}
	if !handlerSameJSON(t, body, detailValue()) {
		t.Errorf("body = %s, want the fake's detail", body)
	}
	if ex.called() != 1 {
		t.Fatalf("Explain called %d times, want 1", ex.called())
	}
	if ex.key != storetest.Lab().Paths[8].Key {
		t.Errorf("key = %v, want P9", ex.key)
	}
	page, err := s.store.Paths(context.Background(), ex.analysis.ID, store.PathFilter{}, store.Page{})
	if err != nil {
		t.Fatal(err)
	}
	if ex.analysis.Environment != "lab" || ex.analysis.Status != model.AnalysisDone || len(page.Paths) != 9 {
		t.Errorf("explained analysis is not Lab: %+v", ex.analysis.Environment)
	}
}

func TestGetPathDetailRequiredParameters(t *testing.T) {
	ex := detailOK()
	s := detailSetup(t, ex, time.Second)
	src, dst := url.QueryEscape(string(storetest.LabWeb)), url.QueryEscape(string(storetest.LabAPI))
	tests := []struct {
		name, query, detail string
	}{
		{"no ports", "source=" + src + "&destination=" + dst, "The ports parameter is required."},
		{"no source", "destination=" + dst + "&ports=tcp/80", "The source parameter is required."},
		{"no destination", "source=" + src + "&ports=tcp/80", "The destination parameter is required."},
		{"nothing", "", ""},
		{"source twice", "source=" + src + "&source=" + src + "&destination=" + dst + "&ports=tcp/80", "The source parameter must be given once."},
		{"source empty", "source=&destination=" + dst + "&ports=tcp/80", "The source parameter must not be empty."},
		{"ports empty", "source=" + src + "&destination=" + dst + "&ports=", "The ports parameter must not be empty."},
		{"ports twice", "source=" + src + "&destination=" + dst + "&ports=tcp/80&ports=tcp/81", "The ports parameter must be given once."},
		{"ports bad", "source=" + src + "&destination=" + dst + "&ports=tcp/80-80",
			`The ports parameter must be "<tcp|udp>/<port>" or "<tcp|udp>/<from>-<to>", ports 0 to 65535 and from below to.`},
		{"ports leading zero", "source=" + src + "&destination=" + dst + "&ports=tcp/080", ""},
		{"malformed", "%zz", "The query string is malformed."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := detailGet(t, s, pathsID(s.lab), tt.query)
			pathsWantProblem(t, status, body, 400, "invalid-parameter", tt.detail)
		})
	}
	status, body := detailGet(t, s, "abc", "")
	pathsWantProblem(t, status, body, 400, "invalid-parameter", "")
	if ex.called() != 0 {
		t.Errorf("Explain called %d times on 400s", ex.called())
	}
}

func TestGetPathDetailNotFoundAndFailed(t *testing.T) {
	ex := detailOK()
	s := detailSetup(t, ex, time.Second)
	good := detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")

	status, body := detailGet(t, s, pathsID(s.failed), good)
	pathsWantProblem(t, status, body, 409, "analysis-failed", fmt.Sprintf("Analysis %d failed; it has no paths.", s.failed))

	unassigned := pathsID(s.failed + s.lab + 100)
	status, body = detailGet(t, s, unassigned, good)
	pathsWantProblem(t, status, body, 404, "analysis-not-found", fmt.Sprintf("There is no analysis %s.", unassigned))

	const missing = "k8s:apps/Deployment/shop/nope"
	status, body = detailGet(t, s, pathsID(s.lab), detailQuery(missing, storetest.LabAPI, "tcp/80"))
	pathsWantProblem(t, status, body, 404, "endpoint-not-found", fmt.Sprintf("Analysis %d has no endpoint %s.", s.lab, missing))
	status, body = detailGet(t, s, pathsID(s.lab), detailQuery(storetest.LabWeb, missing, "tcp/80"))
	pathsWantProblem(t, status, body, 404, "endpoint-not-found", fmt.Sprintf("Analysis %d has no endpoint %s.", s.lab, missing))

	pathMissing := fmt.Sprintf("Analysis %d has no path with exactly this source, destination and port range.", s.lab)
	for name, q := range map[string]string{
		"overlap, not exact": detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000"),
		"other protocol":     detailQuery(model.EndpointInternet, storetest.LabDB, "udp/5432"),
		"no such pair":       detailQuery(storetest.LabDB, storetest.LabWeb, "tcp/80"),
		"wider range":        detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-40000"),
	} {
		t.Run(name, func(t *testing.T) {
			status, body := detailGet(t, s, pathsID(s.lab), q)
			pathsWantProblem(t, status, body, 404, "path-not-found", pathMissing)
		})
	}
	if ex.called() != 0 {
		t.Errorf("Explain called %d times on 404/409", ex.called())
	}
}

func TestGetPathDetailExplainErrors(t *testing.T) {
	q := detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")

	t.Run("unavailable", func(t *testing.T) {
		ex := &detailExplainer{fn: func(context.Context) (model.PathDetail, error) {
			return model.PathDetail{}, fmt.Errorf("lost: %w", api.ErrExplainUnavailable)
		}}
		s := detailSetup(t, ex, time.Second)
		status, body := detailGet(t, s, pathsID(s.lab), q)
		pathsWantProblem(t, status, body, 410, "explain-unavailable",
			fmt.Sprintf("The detail of analysis %d can no longer be computed.", s.lab))
	})

	t.Run("timeout", func(t *testing.T) {
		ex := &detailExplainer{fn: func(ctx context.Context) (model.PathDetail, error) {
			<-ctx.Done()
			return model.PathDetail{}, ctx.Err()
		}}
		s := detailSetup(t, ex, 20*time.Millisecond)
		start := time.Now()
		status, body := detailGet(t, s, pathsID(s.lab), q)
		if d := time.Since(start); d > time.Second {
			t.Errorf("took %v, want well under 1s", d)
		}
		pathsWantProblem(t, status, body, 503, "explain-timeout",
			"Computing the path detail ran past its time budget; try again.")
	})

	t.Run("other error", func(t *testing.T) {
		ex := &detailExplainer{fn: func(context.Context) (model.PathDetail, error) {
			return model.PathDetail{}, handlerBackendFailure()
		}}
		s := detailSetup(t, ex, time.Second)
		status, body := detailGet(t, s, pathsID(s.lab), q)
		pathsWantProblem(t, status, body, 500, "internal-error", "")
		if strings.Contains(string(body), "secret-backend-failure") {
			t.Errorf("body leaks the error: %s", body)
		}
	})

	t.Run("canceled but not by the client", func(t *testing.T) {
		ex := &detailExplainer{fn: func(context.Context) (model.PathDetail, error) {
			return model.PathDetail{}, context.Canceled
		}}
		s := detailSetup(t, ex, time.Second)
		status, body := detailGet(t, s, pathsID(s.lab), q)
		pathsWantProblem(t, status, body, 500, "internal-error", "")
	})
}

// detailWriter records what a handler writes.
type detailWriter struct {
	header  http.Header
	status  int
	written int
}

func (w *detailWriter) Header() http.Header  { return w.header }
func (w *detailWriter) WriteHeader(code int) { w.status = code }
func (w *detailWriter) Write(b []byte) (int, error) {
	w.written += len(b)
	return len(b), nil
}

func TestGetPathDetailClientGoneWritesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The client goes away while Explain runs, after the analysis was read.
	ex := &detailExplainer{fn: func(ectx context.Context) (model.PathDetail, error) {
		cancel()
		return model.PathDetail{}, ectx.Err()
	}}
	s := detailSetup(t, ex, time.Second)
	target := "/api/v1/analyses/" + pathsID(s.lab) + "/paths/detail?" +
		detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")
	req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
	w := &detailWriter{header: http.Header{}}
	s.h.ServeHTTP(w, req)
	if ex.called() != 1 {
		t.Fatalf("Explain called %d times, want 1", ex.called())
	}
	if w.status != 0 || w.written != 0 || len(w.header) != 0 {
		t.Errorf("handler wrote status %d, %d bytes, header %v; want nothing", w.status, w.written, w.header)
	}
	if s.log.Len() != 0 {
		t.Errorf("log = %q, want empty", s.log.String())
	}
}

func TestGetPathDetailExplainerSeesTheBoundedContext(t *testing.T) {
	var hasDeadline bool
	var left time.Duration
	ex := &detailExplainer{}
	ex.fn = func(ctx context.Context) (model.PathDetail, error) {
		d, ok := ctx.Deadline()
		hasDeadline, left = ok, time.Until(d)
		return detailValue(), nil
	}
	s := detailSetup(t, ex, 5*time.Second)
	status, body := detailGet(t, s, pathsID(s.lab), detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767"))
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	if !hasDeadline || left > 5*time.Second {
		t.Errorf("deadline = %v within %v, want one of at most ExplainTimeout", hasDeadline, left)
	}
}

func TestGetPathDetailKeyMustMatchExactly(t *testing.T) {
	// Each query differs from P9 (LabWeb → LabAPI tcp/30000-32767) in one field.
	tests := []struct {
		name  string
		query string
	}{
		{"source only", detailQuery(model.EndpointInternet, storetest.LabAPI, "tcp/30000-32767")},
		{"destination only", detailQuery(storetest.LabWeb, storetest.LabDB, "tcp/30000-32767")},
		{"lower port only", detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/31000-32767")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := detailOK()
			s := detailSetup(t, ex, time.Second)
			status, body := detailGet(t, s, pathsID(s.lab), tt.query)
			pathsWantProblem(t, status, body, 404, "path-not-found", "")
			if ex.called() != 0 {
				t.Errorf("Explain called %d times", ex.called())
			}
		})
	}
}

func TestGetPathDetailReaderErrors(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	ex := detailOK()
	h := pathsWrapped(t, s, &pathsReader{analysisErr: handlerBackendFailure()}, ex)
	target := "/api/v1/analyses/" + pathsID(s.lab) + "/paths/detail?" +
		detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")
	status, body, _ := handlerGet(t, h, "getPathDetail", target)
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d; body %s", status, body)
	}
	if bytes.Contains(body, []byte("secret-backend-failure")) {
		t.Errorf("body carries the internal error: %s", body)
	}
	if ex.called() != 0 {
		t.Errorf("Explain called %d times", ex.called())
	}
}

func TestGetPathDetailAnalysisNotFoundFromReader(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	h := pathsWrapped(t, s, &pathsReader{analysisErr: fmt.Errorf("read: %w", store.ErrNotFound)}, detailOK())
	target := "/api/v1/analyses/" + pathsID(s.lab) + "/paths/detail?" +
		detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")
	status, body, _ := handlerGet(t, h, "getPathDetail", target)
	pathsWantProblem(t, status, body, 404, "analysis-not-found", "")
}

func TestGetPathDetailParametersBeforeAnalysis(t *testing.T) {
	s := detailSetup(t, detailOK(), time.Second)
	unassigned := pathsID(s.lab + s.failed + 1000)
	src, dst := url.QueryEscape(string(storetest.LabWeb)), url.QueryEscape(string(storetest.LabAPI))
	for _, q := range []string{
		"source=" + src + "&destination=" + dst,
		"source=" + src + "&destination=" + dst + "&ports=tcp/70000",
		"source=" + src + "&destination=" + dst + "&ports=TCP/80",
	} {
		t.Run(q, func(t *testing.T) {
			status, body := detailGet(t, s, unassigned, q)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body %s", status, body)
			}
		})
	}
}
