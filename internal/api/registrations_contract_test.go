package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/store/memory"
)

type wantRegistrationLister struct {
	list api.RegistrationList
	err  error
}

func (l wantRegistrationLister) Registrations(context.Context) (api.RegistrationList, error) {
	return l.list, l.err
}

func wantRegistrationsHandler(t *testing.T, l api.RegistrationLister) http.Handler {
	t.Helper()
	o := handlerOptions(memory.New(time.Now), handlerLister{}, io.Discard)
	o.Registrations = l
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestContractListRegistrations(t *testing.T) {
	list := api.RegistrationList{
		FolderError: "open applications: permission denied",
		Items: []api.Registration{
			{Path: "a.yaml", State: api.RegistrationRefused, Reason: "line 9: broken"},
			{
				Path: "b.yaml", Kind: "Application", Name: "n", Team: "t", Environment: "lab",
				State: api.RegistrationRefused, Reason: "render is missing", EarlierInForce: true,
			},
			{Path: "c.yaml", Kind: "Environment", Name: "lab", Environment: "lab", State: api.RegistrationInForce},
		},
	}
	h := wantRegistrationsHandler(t, wantRegistrationLister{list: list})
	status, body, _ := handlerGet(t, h, "listRegistrations", "/api/v1/registrations")
	if status != http.StatusOK || !handlerSameJSON(t, body, list) {
		t.Errorf("response = %d %s, want 200 and the lister's list", status, body)
	}
	if strings.Contains(string(body), "null") {
		t.Errorf("body holds null: %s", body)
	}
	// Absent, not empty: a file that could not be read says nothing of itself.
	first := string(body)[strings.Index(string(body), `"a.yaml"`):strings.Index(string(body), `"b.yaml"`)]
	for _, field := range []string{`"kind"`, `"name"`, `"team"`, `"environment"`} {
		if strings.Contains(first, field) {
			t.Errorf("a.yaml has %s: %s", field, first)
		}
	}
	if !strings.Contains(first, `"earlierInForce":false`) {
		t.Errorf("a.yaml lacks earlierInForce: %s", first)
	}
}

func TestContractListRegistrationsEmpty(t *testing.T) {
	for name, l := range map[string]api.RegistrationLister{
		"no lister":  nil,
		"no files":   wantRegistrationLister{list: api.RegistrationList{Items: []api.Registration{}}},
		"nil slices": wantRegistrationLister{},
	} {
		t.Run(name, func(t *testing.T) {
			status, body, _ := handlerGet(t, wantRegistrationsHandler(t, l), "listRegistrations", "/api/v1/registrations")
			if got := strings.TrimSpace(string(body)); status != http.StatusOK || got != `{"items":[]}` {
				t.Errorf("response = %d %s, want 200 {\"items\":[]}", status, got)
			}
		})
	}
}

func TestContractListRegistrationsFails(t *testing.T) {
	h := wantRegistrationsHandler(t, wantRegistrationLister{err: handlerBackendFailure()})
	status, body, _ := handlerGet(t, h, "listRegistrations", "/api/v1/registrations")
	if status != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", status)
	}
	if strings.Contains(string(body), handlerBackendFailure().Error()) {
		t.Errorf("body repeats the backend error: %s", body)
	}
}

func TestContractListRegistrationsPost(t *testing.T) {
	rec := httptest.NewRecorder()
	wantRegistrationsHandler(t, nil).ServeHTTP(rec,
		httptest.NewRequest(http.MethodPost, "/api/v1/registrations", strings.NewReader("{}")))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", rec.Code)
	}
}

type wantCollectorSources struct{ list api.SourceList }

func (s wantCollectorSources) Sources(context.Context, string) (api.SourceList, error) {
	return s.list, nil
}

func TestContractSourcesCollectors(t *testing.T) {
	heard := time.Date(2026, 12, 8, 9, 20, 11, 0, time.UTC)
	o := handlerOptions(memory.New(time.Now), handlerLister{}, io.Discard)
	o.Sources = wantCollectorSources{list: api.SourceList{
		Items: []api.RegisteredSource{},
		Collectors: []api.Collector{
			{Name: "cloud-collector", Silent: true},
			{Name: "git-collector", LastHeardAt: heard},
		},
	}}
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ := handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
	want := `{"items":[],"collectors":[{"name":"cloud-collector","silent":true},` +
		`{"name":"git-collector","silent":false,"lastHeardAt":"2026-12-08T09:20:11Z"}]}`
	if got := strings.TrimSpace(string(body)); status != http.StatusOK || got != want {
		t.Errorf("response = %d %s, want %s", status, got, want)
	}
}
