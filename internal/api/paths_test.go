package api_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// pathsPick returns the Lab paths with the given 1-based numbers (P1..P9).
func pathsPick(nums ...int) []model.Path {
	lab := storetest.Lab().Paths
	out := []model.Path{}
	for _, n := range nums {
		out = append(out, lab[n-1])
	}
	return out
}

func pathsID(id model.AnalysisID) string { return fmt.Sprint(int64(id)) }

func pathsCursor(k model.PathKey) string {
	return base64.RawURLEncoding.EncodeToString([]byte(k.String()))
}

func pathsQ(k model.EndpointKey) string { return url.QueryEscape(string(k)) }

func pathsJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// pathsGet serves a listPaths request with a raw query.
func pathsGet(t *testing.T, s handlerSetup, id, query string) (int, []byte) {
	t.Helper()
	target := "/api/v1/analyses/" + id + "/paths"
	if query != "" {
		target += "?" + query
	}
	status, body, _ := handlerGet(t, s.h, "listPaths", target)
	return status, body
}

// pathsWantProblem checks status, code and, when non-empty, detail.
func pathsWantProblem(t *testing.T, status int, body []byte, wantStatus int, code, detail string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %d, want %d; body %s", status, wantStatus, body)
	}
	e := handlerProblem(t, body)
	if e.Code != code {
		t.Errorf("code = %q, want %q", e.Code, code)
	}
	if detail != "" && e.Detail != detail {
		t.Errorf("detail = %q, want %q", e.Detail, detail)
	}
}

func pathsList(t *testing.T, status int, body []byte) api.PathList {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("status = %d; body %s", status, body)
	}
	var l api.PathList
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func pathsWantItems(t *testing.T, status int, body []byte, want []model.Path, wantNext bool) api.PathList {
	t.Helper()
	l := pathsList(t, status, body)
	if want == nil {
		want = []model.Path{}
	}
	if !handlerSameJSON(t, pathsJSON(t, l.Items), want) {
		t.Fatalf("items = %s, want %s", pathsJSON(t, l.Items), pathsJSON(t, want))
	}
	if wantNext != (l.Next != "") {
		t.Fatalf("next = %q, want present=%v", l.Next, wantNext)
	}
	return l
}

func TestListPathsScopeRequired(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	status, body := pathsGet(t, s, pathsID(s.lab), "verdict=allow&ports=tcp/80")
	pathsWantProblem(t, status, body, 400, "scope-required",
		"The path list needs a scope: namespace, endpoint, source or destination.")
	status, body = pathsGet(t, s, pathsID(s.lab), "")
	pathsWantProblem(t, status, body, 400, "scope-required", "")
}

func TestListPathsCheckOrder(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	status, body := pathsGet(t, s, "abc", "")
	pathsWantProblem(t, status, body, 400, "invalid-parameter", "")

	unassigned := pathsID(s.failed + s.lab + 100)
	status, body = pathsGet(t, s, unassigned, "")
	pathsWantProblem(t, status, body, 400, "scope-required", "")

	status, body = pathsGet(t, s, unassigned, "namespace=shop")
	pathsWantProblem(t, status, body, 404, "analysis-not-found", fmt.Sprintf("There is no analysis %s.", unassigned))

	// A bad parameter is reported before the analysis is looked up.
	status, body = pathsGet(t, s, unassigned, "namespace=shop&limit=0")
	pathsWantProblem(t, status, body, 400, "invalid-parameter", "limit must be between 1 and 1000.")

	// Parameters are checked in order: namespace before limit.
	status, body = pathsGet(t, s, pathsID(s.lab), "namespace=&limit=0")
	pathsWantProblem(t, status, body, 400, "invalid-parameter", "The namespace parameter must not be empty.")

	// The failed check comes before the endpoint check.
	status, body = pathsGet(t, s, pathsID(s.failed), "endpoint=nope")
	pathsWantProblem(t, status, body, 409, "analysis-failed", "")
}

func TestListPathsFailedAnalysis(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	status, body := pathsGet(t, s, pathsID(s.failed), "endpoint="+pathsQ(storetest.LabAPI))
	pathsWantProblem(t, status, body, 409, "analysis-failed",
		fmt.Sprintf("Analysis %d failed; it has no paths.", s.failed))
}

func TestListPathsEndpointNotFound(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, param := range []string{"endpoint", "source", "destination"} {
		t.Run(param, func(t *testing.T) {
			const missing = "k8s:apps/Deployment/shop/nope"
			status, body := pathsGet(t, s, pathsID(s.lab), param+"="+url.QueryEscape(missing))
			pathsWantProblem(t, status, body, 404, "endpoint-not-found",
				fmt.Sprintf("Analysis %d has no endpoint %s.", s.lab, missing))
		})
	}
}

func TestListPathsEmptyItemsIsArray(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	status, body := pathsGet(t, s, pathsID(s.lab), "namespace=ops")
	pathsList(t, status, body)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["items"]) != "[]" {
		t.Fatalf("items = %s, want []", raw["items"])
	}
	if _, ok := raw["next"]; ok {
		t.Errorf("next present on an empty list")
	}
}

func TestListPathsFilters(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	apiKey, web, db := pathsQ(storetest.LabAPI), pathsQ(storetest.LabWeb), pathsQ(storetest.LabDB)
	tests := []struct {
		name  string
		query string
		want  []model.Path
	}{
		{"namespace data", "namespace=data", pathsPick(1, 3, 5, 6, 8)},
		{"namespace shop allow 8080", "namespace=shop&verdict=allow&ports=tcp/8080", pathsPick(2)},
		{"endpoint", "endpoint=" + apiKey, pathsPick(3, 4, 5, 6, 7, 9)},
		{"limit equal to count", "endpoint=" + apiKey + "&limit=6", pathsPick(3, 4, 5, 6, 7, 9)},
		{"source and destination same", "source=" + apiKey + "&destination=" + apiKey, nil},
		{"source", "source=" + web, pathsPick(8, 9)},
		{"destination", "destination=" + db, pathsPick(1, 5, 6, 8)},
		{"two verdicts", "verdict=deny&verdict=unknown&namespace=data", pathsPick(1, 3, 6)},
		{"placement", "namespace=shop&verdict=placement", pathsPick(7, 8)},
		{"ports overlap", "endpoint=" + apiKey + "&ports=tcp/31000", pathsPick(9)},
		{"unknown namespace", "namespace=ops", nil},
		{"two namespaces", "namespace=data&namespace=shop", pathsPick(1, 2, 3, 4, 5, 6, 7, 8, 9)},
		{"unknown parameter ignored", "namespace=data&foo=bar", pathsPick(1, 3, 5, 6, 8)},
		{"percent-encoded key, lower-case hex", "endpoint=" + strings.ReplaceAll(apiKey, "%3A", "%3a"), pathsPick(3, 4, 5, 6, 7, 9)},
		{"percent-encoded namespace", "namespace=%64ata", pathsPick(1, 3, 5, 6, 8)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := pathsGet(t, s, pathsID(s.lab), tt.query)
			pathsWantItems(t, status, body, tt.want, false)
		})
	}
}

func TestListPathsPaging(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	q := "endpoint=" + pathsQ(storetest.LabAPI)
	status, body := pathsGet(t, s, pathsID(s.lab), q+"&limit=4")
	l := pathsWantItems(t, status, body, pathsPick(3, 4, 5, 6), true)
	if want := pathsCursor(storetest.Lab().Paths[5].Key); l.Next != want {
		t.Errorf("next = %q, want the cursor of P6 %q", l.Next, want)
	}
	status, body = pathsGet(t, s, pathsID(s.lab), q+"&limit=4&cursor="+l.Next)
	pathsWantItems(t, status, body, pathsPick(7, 9), false)
}

func TestListPathsFollowingNextVisitsEveryPathOnce(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	q := "endpoint=" + pathsQ(storetest.LabAPI)
	for limit := 1; limit <= 7; limit++ {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			got := []model.Path{}
			query := fmt.Sprintf("%s&limit=%d", q, limit)
			for range 20 {
				status, body := pathsGet(t, s, pathsID(s.lab), query)
				l := pathsList(t, status, body)
				got = append(got, l.Items...)
				if l.Next == "" {
					break
				}
				query = fmt.Sprintf("%s&limit=%d&cursor=%s", q, limit, l.Next)
			}
			if !handlerSameJSON(t, pathsJSON(t, got), pathsPick(3, 4, 5, 6, 7, 9)) {
				t.Fatalf("paths = %s", pathsJSON(t, got))
			}
		})
	}
}

func TestListPathsCursorFromAnotherFilter(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	// P4 is not in namespace data; the new filter still positions after it.
	cur := pathsCursor(storetest.Lab().Paths[3].Key)
	status, body := pathsGet(t, s, pathsID(s.lab), "namespace=data&cursor="+cur)
	pathsWantItems(t, status, body, pathsPick(5, 6, 8), false)
}

func TestListPathsParameterErrors(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	const limitMsg = "limit must be between 1 and 1000."
	const portsMsg = `The ports parameter must be "<tcp|udp>/<port>" or "<tcp|udp>/<from>-<to>", ports 0 to 65535 and from below to.`
	const cursorMsg = "cursor is not the next of an earlier page."
	bad := []struct{ name, query, detail string }{
		{"verdict", "namespace=data&verdict=maybe", "verdict must be allow, deny, placement or unknown."},
		{"empty verdict", "namespace=data&verdict=", ""},
		{"limit 0", "namespace=data&limit=0", limitMsg},
		{"limit 1001", "namespace=data&limit=1001", limitMsg},
		{"limit -1", "namespace=data&limit=-1", limitMsg},
		{"limit abc", "namespace=data&limit=abc", limitMsg},
		{"ports 70000", "namespace=data&ports=tcp/70000", portsMsg},
		{"ports 80-80", "namespace=data&ports=tcp/80-80", portsMsg},
		{"ports 90-80", "namespace=data&ports=tcp/90-80", portsMsg},
		{"ports sctp", "namespace=data&ports=sctp/80", portsMsg},
		{"ports leading zero", "namespace=data&ports=tcp/080", portsMsg},
		{"ports no number", "namespace=data&ports=tcp/", portsMsg},
		{"ports no slash", "namespace=data&ports=tcp", portsMsg},
		{"ports sign", "namespace=data&ports=tcp/%2B80", portsMsg},
		{"ports range too high", "namespace=data&ports=tcp/80-70000", portsMsg},
		{"cursor garbage", "namespace=data&cursor=!!!", cursorMsg},
		{"cursor not a key", "namespace=data&cursor=" + base64.RawURLEncoding.EncodeToString([]byte("foo")), cursorMsg},
		{"cursor padded", "namespace=data&cursor=" + url.QueryEscape(base64.URLEncoding.EncodeToString([]byte("foo"))), cursorMsg},
		{"endpoint twice", "endpoint=a&endpoint=b", "The endpoint parameter must be given once."},
		{"source twice", "source=a&source=b", "The source parameter must be given once."},
		{"limit twice", "namespace=data&limit=1&limit=2", "The limit parameter must be given once."},
		{"namespace empty", "namespace=", "The namespace parameter must not be empty."},
		{"endpoint empty", "endpoint=", "The endpoint parameter must not be empty."},
		{"ports empty", "namespace=data&ports=", "The ports parameter must not be empty."},
		{"cursor empty", "namespace=data&cursor=", "The cursor parameter must not be empty."},
		{"malformed query", "%zz", "The query string is malformed."},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			status, body := pathsGet(t, s, pathsID(s.lab), tt.query)
			pathsWantProblem(t, status, body, 400, "invalid-parameter", tt.detail)
		})
	}
}

func TestListPathsParameterBoundariesAccepted(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, q := range []string{
		"namespace=data&limit=1", "namespace=data&limit=1000",
		"namespace=data&ports=tcp/0", "namespace=data&ports=udp/53",
		"namespace=data&ports=tcp/30000-32767", "namespace=data&ports=tcp/0-65535",
		"namespace=data&ports=tcp/65535",
	} {
		t.Run(q, func(t *testing.T) {
			status, body := pathsGet(t, s, pathsID(s.lab), q)
			pathsList(t, status, body)
		})
	}
}
