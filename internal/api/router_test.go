package api_test

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
)

const (
	testRouterNotFoundDetail = "No API operation has this path."
	testRouterMethodDetail   = "This path answers GET and HEAD only."
)

// testRouterReply is the status and headers of a response.
type testRouterReply struct {
	StatusCode int
	Header     http.Header
}

// testRouterServe serves one request and returns the response and its body.
func testRouterServe(t *testing.T, s handlerSetup, method, target string) (testRouterReply, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return testRouterReply{StatusCode: rec.Code, Header: rec.Header()}, rec.Body.Bytes()
}

func TestRouterUnmatchedRequestsAnswerAProblem(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantCode   string
		wantDetail string
		wantAllow  string
	}{
		{"unknown path", "GET", "/api/v1/nope", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"api root", "GET", "/api", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"unknown path, POST", "POST", "/api/v1/nope", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"POST on reasons", "POST", "/api/v1/reasons", 405, "method-not-allowed", testRouterMethodDetail, "GET, HEAD"},
		{"PUT on environments", "PUT", "/api/v1/environments", 405, "method-not-allowed", testRouterMethodDetail, "GET, HEAD"},
		{"DELETE on an analysis", "DELETE", "/api/v1/analyses/1", 405, "method-not-allowed", testRouterMethodDetail, "GET, HEAD"},
		{"PATCH on paths", "PATCH", "/api/v1/analyses/1/paths", 405, "method-not-allowed", testRouterMethodDetail, "GET, HEAD"},
		{"POST on path detail", "POST", "/api/v1/analyses/1/paths/detail", 405, "method-not-allowed", testRouterMethodDetail, "GET, HEAD"},
		{"POST on sources", "POST", "/api/v1/environments/lab/sources", 405, "method-not-allowed", testRouterMethodDetail, "GET, HEAD"},
		{"double slash", "GET", "/api//v1/reasons", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"dot-dot segment", "GET", "/api/v1/../v1/reasons", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"dot segment", "GET", "/api/v1/./reasons", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"empty segment inside", "GET", "/api/v1/environments//sources", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"trailing slash on environments", "GET", "/api/v1/environments/", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"trailing slash on reasons", "GET", "/api/v1/reasons/", 404, "route-not-found", testRouterNotFoundDetail, ""},
		{"trailing slash on paths", "GET", "/api/v1/analyses/1/paths/", 404, "route-not-found", testRouterNotFoundDetail, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newHandlerSetup(t, handlerLister{})
			res, body := testRouterServe(t, s, tt.method, tt.target)
			if res.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %q", res.StatusCode, tt.wantStatus, body)
			}
			if media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); media != "application/problem+json" {
				t.Errorf("Content-Type = %q, want application/problem+json", res.Header.Get("Content-Type"))
			}
			if loc := res.Header.Get("Location"); loc != "" {
				t.Errorf("Location = %q, want none", loc)
			}
			if got := res.Header.Get("Allow"); got != tt.wantAllow {
				t.Errorf("Allow = %q, want %q", got, tt.wantAllow)
			}
			e := handlerProblem(t, body)
			if e.Code != tt.wantCode || e.Detail != tt.wantDetail || e.Status != tt.wantStatus || e.Title == "" {
				t.Errorf("problem = %+v, want code %q detail %q status %d and a title", e, tt.wantCode, tt.wantDetail, tt.wantStatus)
			}
		})
	}
}

func TestRouterMatchedRoutesAreUnchanged(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	status, body, _ := handlerGet(t, s.h, "listReasons", "/api/v1/reasons")
	if status != 200 || !handlerSameJSON(t, body, api.Reasons()) {
		t.Errorf("reasons: status %d, body %s", status, body)
	}
	status, body, _ = handlerGet(t, s.h, "listEnvironments", "/api/v1/environments")
	if status != 200 || !handlerSameJSON(t, body, api.EnvironmentList{Items: []api.Environment{}}) {
		t.Errorf("environments: status %d, body %s", status, body)
	}
	status, body, _ = handlerGet(t, s.h, "getAnalysis", "/api/v1/analyses/"+pathsID(s.lab+s.failed+100))
	if status != 404 || handlerProblem(t, body).Code != "analysis-not-found" {
		t.Errorf("unknown analysis: status %d, body %s", status, body)
	}
}

func TestRouterHeadOnAGETRouteIsAnswered(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, target := range []string{"/api/v1/reasons", "/api/v1/environments", "/api/v1/analyses/" + pathsID(s.lab)} {
		res, _ := testRouterServe(t, s, http.MethodHead, target)
		if res.StatusCode != 200 {
			t.Errorf("HEAD %s: status = %d, want 200", target, res.StatusCode)
		}
	}
}

func TestRouterEscapedPathValuesMatchAndUnescapedDotsDoNot(t *testing.T) {
	mk := func(env string) handlerSetup {
		s := newHandlerSetup(t, handlerLister{})
		o := handlerOptions(s.store, handlerLister{}, s.log)
		o.Sources = handlerSources{items: map[string][]api.RegisteredSource{env: {}}}
		h, err := api.NewHandler(o)
		if err != nil {
			t.Fatal(err)
		}
		s.h = h
		return s
	}
	escaped := []struct{ name, env, segment string }{
		{"escaped dot-dot", "..", "%2E%2E"},
		{"escaped dot", ".", "%2E"},
		{"escaped slashes", "a//b", "a%2F%2Fb"},
		{"escaped space", "a b", "a%20b"},
	}
	for _, tt := range escaped {
		t.Run(tt.name, func(t *testing.T) {
			res, body := testRouterServe(t, mk(tt.env), http.MethodGet, "/api/v1/environments/"+tt.segment+"/sources")
			if res.StatusCode != 200 {
				t.Errorf("status = %d, want 200; body %s", res.StatusCode, body)
			}
		})
	}
	unescaped := []struct{ name, env, segment string }{
		{"dot-dot", "..", ".."},
		{"dot", ".", "."},
		{"double slash", "a//b", "a//b"},
	}
	for _, tt := range unescaped {
		t.Run(tt.name, func(t *testing.T) {
			res, body := testRouterServe(t, mk(tt.env), http.MethodGet, "/api/v1/environments/"+tt.segment+"/sources")
			if res.StatusCode != 404 {
				t.Fatalf("status = %d, want 404; body %s", res.StatusCode, body)
			}
			if e := handlerProblem(t, body); e.Code != "route-not-found" {
				t.Errorf("code = %q, want route-not-found", e.Code)
			}
			if loc := res.Header.Get("Location"); loc != "" {
				t.Errorf("Location = %q, want none", loc)
			}
		})
	}
}

func TestRouterSpecListsTheNewCodes(t *testing.T) {
	for _, code := range []string{"route-not-found", "method-not-allowed"} {
		if !strings.Contains(string(api.Spec), code) {
			t.Errorf("openapi.yaml does not list the error code %q", code)
		}
	}
}
