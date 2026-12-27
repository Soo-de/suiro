package api_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

func TestGetAnalysisServesTheSummary(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, id := range []model.AnalysisID{s.lab, s.failed} {
		res, err := s.store.Analysis(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		page, err := s.store.Paths(context.Background(), id, store.PathFilter{}, store.Page{})
		if err != nil || page.More {
			t.Fatalf("Paths(%d): More = %t, error = %v", id, page.More, err)
		}
		stored := testutil.List(t, res)
		stored.Paths = page.Paths
		status, body, header := handlerGet(t, s.h, "getAnalysis", fmt.Sprintf("/api/v1/analyses/%d", id))
		if status != http.StatusOK {
			t.Fatalf("id %d: status = %d", id, status)
		}
		if ct := header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("id %d: Content-Type = %q", id, ct)
		}
		if !handlerSameJSON(t, body, summarizeWhole(stored)) {
			t.Errorf("id %d: body differs from Summarize: %s", id, body)
		}
	}
}

func TestGetAnalysisFailedHasNoEndpointsAndOneProblem(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	_, body, _ := handlerGet(t, s.h, "getAnalysis", fmt.Sprintf("/api/v1/analyses/%d", s.failed))
	for _, want := range []string{`"status":"failed"`, `"endpoints":[]`, `"edges":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("body lacks %s: %s", want, body)
		}
	}
	if strings.Contains(string(body), "null") {
		t.Errorf("body holds null: %s", body)
	}
	if n := strings.Count(string(body), string(model.ReasonAnalysisTimeout)); n < 1 {
		t.Errorf("body lacks the problem: %s", body)
	}
}

func TestGetAnalysisRejectsMalformedIDs(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, id := range []string{"0", "-1", "01", "abc", "1.5", "9223372036854775808"} {
		t.Run(id, func(t *testing.T) {
			status, body, _ := handlerGet(t, s.h, "getAnalysis", "/api/v1/analyses/"+id)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d", status)
			}
			p := handlerProblem(t, body)
			if p.Code != "invalid-parameter" || p.Detail != "The analysis id must be a positive integer." {
				t.Errorf("problem = %+v", p)
			}
		})
	}
}

func TestGetAnalysisUnknownIDIs404(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	unassigned := fmt.Sprint(max(s.lab, s.failed) + 1000)
	for _, id := range []string{unassigned, "9223372036854775807"} {
		t.Run(id, func(t *testing.T) {
			status, body, _ := handlerGet(t, s.h, "getAnalysis", "/api/v1/analyses/"+id)
			if status != http.StatusNotFound {
				t.Fatalf("status = %d", status)
			}
			p := handlerProblem(t, body)
			if p.Code != "analysis-not-found" || p.Detail != "There is no analysis "+id+"." {
				t.Errorf("problem = %+v", p)
			}
		})
	}
}

func TestGetAnalysisReaderErrorIs500(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	log := &strings.Builder{}
	opts := handlerOptions(handlerFailingReader{err: handlerBackendFailure()}, handlerLister{}, log)
	h, err := api.NewHandler(opts)
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ := handlerGet(t, h, "getAnalysis", fmt.Sprintf("/api/v1/analyses/%d", s.lab))
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d", status)
	}
	p := handlerProblem(t, body)
	if p.Code != "internal-error" || p.Detail != "The request failed unexpectedly." {
		t.Errorf("problem = %+v", p)
	}
	if strings.Contains(string(body), handlerBackendFailure().Error()) {
		t.Errorf("body leaks the error: %s", body)
	}
	if !strings.Contains(log.String(), handlerBackendFailure().Error()) || !strings.Contains(log.String(), "operation=getAnalysis") {
		t.Errorf("log = %q", log.String())
	}
}

// handlerFailingReader is an AnalysisReader whose Analysis always fails.
type handlerFailingReader struct {
	store.Store
	err error
}

func (r handlerFailingReader) Analysis(context.Context, model.AnalysisID) (model.Analysis, error) {
	return model.Analysis{}, r.err
}

func TestGetAnalysisDoesNotEscapeHTML(t *testing.T) {
	const name = "a<b>&c"
	a := storetest.Lab()
	a.Endpoints = append([]model.Endpoint(nil), a.Endpoints...)
	a.Endpoints[0].Name = name
	s := memory.New(time.Now)
	id, err := s.SaveAnalysis(context.Background(), a.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	h, err := api.NewHandler(handlerOptions(s, handlerLister{}, io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := handlerGet(t, h, "getAnalysis", fmt.Sprintf("/api/v1/analyses/%d", id))
	if !strings.Contains(string(body), name) {
		t.Errorf("body lacks %q unescaped: %s", name, body)
	}
	if strings.Contains(string(body), "\\u003c") || strings.Contains(string(body), "\\u0026") {
		t.Errorf("body holds HTML escapes: %s", body)
	}
}
