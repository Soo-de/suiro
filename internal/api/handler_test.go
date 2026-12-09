package api_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
)

const handlerNewErr = "api: Analyses, Environments, Sources, Explainer and Log are required and ExplainTimeout must be positive"

func TestNewHandlerRequiresEveryOption(t *testing.T) {
	valid := func() api.Options {
		return handlerOptions(memory.New(time.Now), handlerLister{}, &bytes.Buffer{})
	}
	tests := []struct {
		name   string
		mutate func(*api.Options)
		ok     bool
	}{
		{"all set", func(*api.Options) {}, true},
		{"no analyses", func(o *api.Options) { o.Analyses = nil }, false},
		{"no environments", func(o *api.Options) { o.Environments = nil }, false},
		{"no sources", func(o *api.Options) { o.Sources = nil }, false},
		{"no explainer", func(o *api.Options) { o.Explainer = nil }, false},
		{"no log", func(o *api.Options) { o.Log = nil }, false},
		{"zero timeout", func(o *api.Options) { o.ExplainTimeout = 0 }, false},
		{"negative timeout", func(o *api.Options) { o.ExplainTimeout = -time.Second }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := valid()
			tt.mutate(&o)
			h, err := api.NewHandler(o)
			if tt.ok {
				if err != nil || h == nil {
					t.Fatalf("NewHandler = %v, %v; want a handler", h, err)
				}
				return
			}
			if err == nil || err.Error() != handlerNewErr {
				t.Fatalf("error = %v, want %q", err, handlerNewErr)
			}
		})
	}
}

func TestListReasonsServesTheReasonList(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	status, body, header := handlerGet(t, s.h, "listReasons", "/api/v1/reasons")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if ct := header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !handlerSameJSON(t, body, api.Reasons()) {
		t.Error("body differs from api.Reasons()")
	}
}

func TestListEnvironmentsSortsByName(t *testing.T) {
	ref := api.AnalysisRef{ID: 1, Status: model.AnalysisDone, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	staging := api.NewEnvironment("staging", nil)
	lab := api.NewEnvironment("lab", []api.AnalysisRef{ref})
	s := newHandlerSetup(t, handlerLister{envs: []api.Environment{staging, lab}})

	status, body, _ := handlerGet(t, s.h, "listEnvironments", "/api/v1/environments")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	want := api.EnvironmentList{Items: []api.Environment{lab, staging}}
	if !handlerSameJSON(t, body, want) {
		t.Errorf("body = %s", body)
	}
	if strings.Contains(string(body), `"next"`) {
		t.Errorf("body has next: %s", body)
	}
}

func TestListEnvironmentsEmptyIsAnEmptyList(t *testing.T) {
	for _, envs := range [][]api.Environment{nil, {}} {
		s := newHandlerSetup(t, handlerLister{envs: envs})
		status, body, _ := handlerGet(t, s.h, "listEnvironments", "/api/v1/environments")
		if status != http.StatusOK {
			t.Fatalf("status = %d", status)
		}
		if got := strings.TrimSpace(string(body)); got != `{"items":[]}` {
			t.Errorf("body = %s", got)
		}
	}
}

func TestListEnvironmentsListerErrorIs500(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{err: handlerBackendFailure()})
	status, body, _ := handlerGet(t, s.h, "listEnvironments", "/api/v1/environments")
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
	log := s.log.String()
	if !strings.Contains(log, handlerBackendFailure().Error()) || !strings.Contains(log, "operation=listEnvironments") {
		t.Errorf("log = %q", log)
	}
}

func TestListEnvironmentsLeavesListerDataAlone(t *testing.T) {
	envs := []api.Environment{{Name: "staging"}, {Name: "lab"}, {Name: "prod"}}
	s := newHandlerSetup(t, handlerLister{envs: envs})
	handlerGet(t, s.h, "listEnvironments", "/api/v1/environments")
	for i, want := range []string{"staging", "lab", "prod"} {
		if envs[i].Name != want {
			t.Errorf("lister slice reordered: index %d = %q, want %q", i, envs[i].Name, want)
		}
	}
}

func TestHandlerRoutesAnswerGETOnly(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, target := range []string{"/api/v1/reasons", "/api/v1/environments", fmt.Sprintf("/api/v1/analyses/%d", s.lab)} {
		t.Run(target, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("POST status = %d, want 405", rec.Code)
			}
		})
	}
}
