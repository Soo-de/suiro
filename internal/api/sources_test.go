package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
)

// fakeSourcesAsked records the environments a lister was asked for.
type fakeSourcesAsked struct {
	mu    sync.Mutex
	names []string
	items []api.RegisteredSource
}

func (f *fakeSourcesAsked) Sources(_ context.Context, env string) (api.SourceList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, env)
	return api.SourceList{Items: f.items}, nil
}

func testSourcesHandler(t *testing.T, l api.SourceLister) (http.Handler, *bytes.Buffer) {
	t.Helper()
	log := &bytes.Buffer{}
	o := handlerOptions(memory.New(time.Now), handlerLister{}, log)
	o.Sources = l
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	return h, log
}

func testSourcesItem(id, path string) api.RegisteredSource {
	return api.RegisteredSource{
		ID: model.SourceID(id), Team: "shop", Application: "app",
		RepoURL: "https://github.com/acme/lab", Path: path, TargetRevision: "main",
		Render: model.RenderPlain, Namespace: "shop",
		State: model.SourceConnected, Revision: "abc123",
		ReadAt: time.Date(2026, 12, 8, 9, 13, 52, 0, time.UTC),
	}
}

func TestListSourcesSortsByID(t *testing.T) {
	a, b := testSourcesItem("shop/storefront", "deploy/storefront"), testSourcesItem("data/orders-db", "deploy/orders-db")
	a.State, a.Reason, a.Message = model.SourceAccessError, "access-denied", "denied"
	h, _ := testSourcesHandler(t, handlerSources{items: map[string][]api.RegisteredSource{"lab": {a, b}}})
	status, body, header := handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, body)
	}
	if ct := header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !handlerSameJSON(t, body, api.SourceList{Items: []api.RegisteredSource{b, a}}) {
		t.Errorf("body = %s", body)
	}
}

func TestListSourcesEmptyIsAnEmptyList(t *testing.T) {
	for name, items := range map[string][]api.RegisteredSource{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			h, _ := testSourcesHandler(t, handlerSources{items: map[string][]api.RegisteredSource{"lab": items}})
			status, body, _ := handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			if got := strings.TrimSpace(string(body)); got != `{"items":[]}` {
				t.Errorf("body = %s", got)
			}
		})
	}
}

func TestListSourcesUnknownEnvironment(t *testing.T) {
	h, _ := testSourcesHandler(t, handlerSources{})
	status, body, header := handlerGet(t, h, "listSources", "/api/v1/environments/staging/sources")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d", status)
	}
	if ct := header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type = %q", ct)
	}
	p := handlerProblem(t, body)
	if p.Code != "environment-not-found" || p.Detail != `There is no environment "staging".` {
		t.Errorf("problem = %+v", p)
	}
}

func TestListSourcesBackendFailure(t *testing.T) {
	h, log := testSourcesHandler(t, handlerSources{err: handlerBackendFailure()})
	status, body, _ := handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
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
	if !strings.Contains(log.String(), handlerBackendFailure().Error()) || !strings.Contains(log.String(), "operation=listSources") {
		t.Errorf("log lacks the error or the operation: %s", log)
	}
}

func TestListSourcesDecodesTheEnvironment(t *testing.T) {
	f := &fakeSourcesAsked{}
	h, _ := testSourcesHandler(t, f)
	handlerGet(t, h, "listSources", "/api/v1/environments/my%20env/sources")
	if !reflect.DeepEqual(f.names, []string{"my env"}) {
		t.Errorf("asked for %q, want [my env]", f.names)
	}
}

func TestListSourcesAnswersGETOnly(t *testing.T) {
	h, _ := testSourcesHandler(t, handlerSources{items: map[string][]api.RegisteredSource{"lab": nil}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/environments/lab/sources", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestListSourcesWritesReadAtInUTC(t *testing.T) {
	it := testSourcesItem("a/b", ".")
	it.ReadAt = time.Date(2026, 12, 8, 12, 13, 52, 0, time.FixedZone("x", 3*3600))
	h, _ := testSourcesHandler(t, handlerSources{items: map[string][]api.RegisteredSource{"lab": {it}}})
	_, body, _ := handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
	if !strings.Contains(string(body), `"readAt":"2026-12-08T09:13:52Z"`) {
		t.Errorf("body = %s", body)
	}
}

func TestListSourcesOmitsEmptyReadFields(t *testing.T) {
	it := api.RegisteredSource{
		ID: "a/b", Team: "a", Application: "b", RepoURL: "https://github.com/acme/x", Path: ".",
		TargetRevision: "main", Render: model.RenderPlain, Namespace: "a",
	}
	h, _ := testSourcesHandler(t, handlerSources{items: map[string][]api.RegisteredSource{"lab": {it}}})
	_, body, _ := handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
	if strings.Contains(string(body), "null") {
		t.Errorf("body has null: %s", body)
	}
	var got struct{ Items []map[string]any }
	if err := json.Unmarshal(body, &got); err != nil || len(got.Items) != 1 {
		t.Fatalf("decode: %v, %s", err, body)
	}
	for _, k := range []string{"state", "reason", "message", "revision", "readAt"} {
		if _, ok := got.Items[0][k]; ok {
			t.Errorf("key %q present: %s", k, body)
		}
	}
}

func TestListSourcesKeepsTheListersOrder(t *testing.T) {
	items := []api.RegisteredSource{testSourcesItem("z/z", "."), testSourcesItem("a/a", ".")}
	h, _ := testSourcesHandler(t, handlerSources{items: map[string][]api.RegisteredSource{"lab": items}})
	handlerGet(t, h, "listSources", "/api/v1/environments/lab/sources")
	if items[0].ID != "z/z" || items[1].ID != "a/a" {
		t.Errorf("lister's slice was reordered: %v, %v", items[0].ID, items[1].ID)
	}
}

func TestNewHandlerNeedsSources(t *testing.T) {
	o := handlerOptions(memory.New(time.Now), handlerLister{}, &bytes.Buffer{})
	o.Sources = nil
	_, err := api.NewHandler(o)
	if err == nil || err.Error() != handlerNewErr {
		t.Errorf("error = %v", err)
	}
}

func TestNewRegisteredSourceCopiesRegistrationOnly(t *testing.T) {
	src := model.Source{
		ID: "shop/storefront", Kind: model.SourceGit, Environment: "lab",
		Owner: model.Owner{Team: "shop", Application: "storefront"},
		Git: &model.GitSource{
			RepoURL: "https://github.com/acme/lab", Path: "deploy/storefront", TargetRevision: "main",
			Render: model.RenderHelm, Namespace: "shop",
			Helm: &model.HelmSource{ReleaseName: "secret-release", ValueFiles: []string{"secret.yaml"}},
		},
	}
	got := api.NewRegisteredSource(src)
	want := api.RegisteredSource{
		ID: "shop/storefront", Team: "shop", Application: "storefront",
		RepoURL: "https://github.com/acme/lab", Path: "deploy/storefront", TargetRevision: "main",
		Render: model.RenderHelm, Namespace: "shop",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(data)), "helm") && strings.Contains(string(data), "secret") {
		t.Errorf("helm values exposed: %s", data)
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	if _, ok := m["helm"]; ok {
		t.Errorf("json has helm key: %s", data)
	}
}

func TestNewRegisteredSourceWithoutGit(t *testing.T) {
	got := api.NewRegisteredSource(model.Source{ID: "x/y", Owner: model.Owner{Team: "x", Application: "y"}})
	want := api.RegisteredSource{ID: "x/y", Team: "x", Application: "y"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}
