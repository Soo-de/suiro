package apitest_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/api/apitest"
)

func header(contentType string) http.Header {
	return http.Header{"Content-Type": []string{contentType}}
}

func problem(t *testing.T, typ, title string, status int, code string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"type": typ, "title": title, "status": status, "detail": "d", "code": code,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestCheckAcceptsEverySpecExample(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData(api.Spec)
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	seen := 0
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			for code, resp := range op.Responses.Map() {
				status, err := strconv.Atoi(code)
				if err != nil || resp.Value == nil {
					continue
				}
				for media, m := range resp.Value.Content {
					for _, name := range slices.Sorted(maps.Keys(m.Examples)) {
						ex := m.Examples[name]
						if ex == nil || ex.Value == nil {
							continue
						}
						body, err := json.Marshal(ex.Value.Value)
						if err != nil {
							t.Fatal(err)
						}
						seen++
						label := fmt.Sprintf("%s %s %s %s %s", method, path, code, media, name)
						if err := apitest.Check(op.OperationID, status, header(media), body); err != nil {
							t.Errorf("%s: %v", label, err)
						}
					}
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("the spec has no response examples")
	}
}

func TestCheckRejectsNullList(t *testing.T) {
	err := apitest.Check("listEnvironments", 200, header("application/json"), []byte(`{"items":null}`))
	if err == nil {
		t.Error("null items accepted")
	}
	if err := apitest.Check("listEnvironments", 200, header("application/json"), []byte(`{"items":[]}`)); err != nil {
		t.Errorf("empty items rejected: %v", err)
	}
}

func TestCheckContentType(t *testing.T) {
	body := []byte(`{"items":[]}`)
	if err := apitest.Check("listEnvironments", 200, header("text/plain"), body); err == nil {
		t.Error("text/plain accepted")
	}
	if err := apitest.Check("listEnvironments", 200, http.Header{}, body); err == nil {
		t.Error("missing Content-Type accepted")
	}
	if err := apitest.Check("listEnvironments", 200, header("application/json; charset=utf-8"), body); err != nil {
		t.Errorf("charset parameter rejected: %v", err)
	}
	notFound := problem(t, "about:blank", "Not Found", 404, "analysis-not-found")
	if err := apitest.Check("getAnalysis", 404, header("application/json"), notFound); err == nil {
		t.Error("application/json accepted for a problem response")
	}
}

func TestCheckErrorCode(t *testing.T) {
	h := header("application/problem+json")
	if err := apitest.Check("getAnalysis", 404, h, problem(t, "about:blank", "Not Found", 404, "endpoint-not-found")); err == nil {
		t.Error("a code of another response accepted")
	}
	if err := apitest.Check("getAnalysis", 404, h, problem(t, "about:blank", "Not Found", 404, "analysis-not-found")); err != nil {
		t.Errorf("declared code rejected: %v", err)
	}
	if err := apitest.Check("getPathDetail", 404, h, problem(t, "about:blank", "Not Found", 404, "path-not-found")); err != nil {
		t.Errorf("one of several declared codes rejected: %v", err)
	}
}

func TestCheckErrorEnvelope(t *testing.T) {
	h := header("application/problem+json")
	tests := []struct {
		name string
		body []byte
	}{
		{"status differs", problem(t, "about:blank", "Not Found", 400, "analysis-not-found")},
		{"type is not about:blank", problem(t, "https://example.com/x", "Not Found", 404, "analysis-not-found")},
		{"title is not the status text", problem(t, "about:blank", "Missing", 404, "analysis-not-found")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := apitest.Check("getAnalysis", 404, h, tt.body); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestCheckUnknownOperationAndStatus(t *testing.T) {
	h := header("application/json")
	if err := apitest.Check("listReasons", 418, h, []byte(`{"items":[]}`)); err == nil {
		t.Error("undeclared status accepted")
	}
	if err := apitest.Check("noSuchOperation", 200, h, []byte(`{"items":[]}`)); err == nil {
		t.Error("unknown operation accepted")
	}
	if err := apitest.Check("listReasons", 200, h, []byte(`{"items":[]}`)); err != nil {
		t.Errorf("valid listReasons rejected: %v", err)
	}
}

func TestCheckSharedResponse(t *testing.T) {
	body := problem(t, "about:blank", http.StatusText(500), 500, "internal-error")
	if err := apitest.Check("listReasons", 500, header("application/problem+json"), body); err != nil {
		t.Errorf("shared $ref response rejected: %v", err)
	}
}

func TestCheckBodyIsOneJSONValue(t *testing.T) {
	h := header("application/json")
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{"not JSON", "items", false},
		{"empty", "", false},
		{"two values", `{"items":[]} {}`, false},
		{"trailing garbage", `{"items":[]} x`, false},
		{"trailing whitespace", "{\"items\":[]}\n \t", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := apitest.Check("listEnvironments", 200, h, []byte(tt.body))
			if (err == nil) != tt.ok {
				t.Errorf("err = %v, want ok = %v", err, tt.ok)
			}
		})
	}
}

// recorder is a testing.TB that records Error calls instead of failing.
type recorder struct {
	testing.TB
	errors []string
}

func (r *recorder) Helper() {}

func (r *recorder) Error(args ...any) { r.errors = append(r.errors, fmt.Sprint(args...)) }

func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestCheckResponseReports(t *testing.T) {
	r := &recorder{TB: t}
	apitest.CheckResponse(r, "listEnvironments", 200, header("application/json"), []byte(`{"items":null}`))
	if len(r.errors) == 0 {
		t.Fatal("a failing response was not reported")
	}
	want := apitest.Check("listEnvironments", 200, header("application/json"), []byte(`{"items":null}`))
	if want == nil || !strings.Contains(strings.Join(r.errors, "\n"), want.Error()) {
		t.Errorf("reported %q, want Check's error %v", r.errors, want)
	}
}

func TestCheckResponseQuietWhenConforming(t *testing.T) {
	r := &recorder{TB: t}
	apitest.CheckResponse(r, "listEnvironments", 200, header("application/json"), []byte(`{"items":[]}`))
	if len(r.errors) != 0 {
		t.Errorf("reported %q for a conforming response", r.errors)
	}
}

func TestCheckBadRequestEnvelope(t *testing.T) {
	h := header("application/problem+json")
	if err := apitest.Check("getAnalysis", 400, h, problem(t, "about:blank", "Bad Request", 400, "invalid-parameter")); err != nil {
		t.Errorf("conforming 400 rejected: %v", err)
	}
	tests := []struct {
		name string
		body []byte
	}{
		{"wrong type", problem(t, "https://example.com/x", "Bad Request", 400, "invalid-parameter")},
		{"wrong title", problem(t, "about:blank", "Not Found", 400, "invalid-parameter")},
		{"wrong status", problem(t, "about:blank", "Bad Request", 404, "invalid-parameter")},
		{"wrong code", problem(t, "about:blank", "Bad Request", 400, "analysis-not-found")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := apitest.Check("getAnalysis", 400, h, tt.body); err == nil {
				t.Error("accepted")
			}
		})
	}
}
