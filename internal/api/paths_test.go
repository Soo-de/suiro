package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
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
		"The path list needs a scope: namespace, sourceNamespace, destinationNamespace, endpoint, source or destination.")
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

// pathsReader wraps a reader, records what Paths was asked and can fail or
// return a nil list on demand.
type pathsReader struct {
	api.AnalysisReader
	analysisErr error
	pathsErr    error
	nilPaths    bool

	mu     sync.Mutex
	filter store.PathFilter
	page   store.Page
	calls  int
}

func (r *pathsReader) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	if r.analysisErr != nil {
		return model.Analysis{}, r.analysisErr
	}
	return r.AnalysisReader.Analysis(ctx, id)
}

func (r *pathsReader) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	r.mu.Lock()
	r.filter, r.page = f, p
	r.calls++
	r.mu.Unlock()
	if r.pathsErr != nil {
		return store.PathPage{}, r.pathsErr
	}
	if r.nilPaths {
		return store.PathPage{Paths: nil}, nil
	}
	return r.AnalysisReader.Paths(ctx, id, f, p)
}

// pathsWrapped returns a handler over a reader wrapping the setup's store.
func pathsWrapped(t *testing.T, s handlerSetup, r *pathsReader, ex api.Explainer) http.Handler {
	t.Helper()
	r.AnalysisReader = s.store
	o := handlerOptions(r, handlerLister{}, s.log)
	if ex != nil {
		o.Explainer = ex
	}
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestListPathsReaderErrors(t *testing.T) {
	tests := []struct {
		name       string
		reader     *pathsReader
		query      string
		wantStatus int
		wantCode   string
	}{
		{"paths not found", &pathsReader{pathsErr: fmt.Errorf("read: %w", store.ErrNotFound)}, "data", 404, "analysis-not-found"},
		{"paths plain error", &pathsReader{pathsErr: handlerBackendFailure()}, "data", 500, ""},
		// The analysis is read only for an empty page.
		{"analysis plain error", &pathsReader{analysisErr: handlerBackendFailure()}, "empty-namespace", 500, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newHandlerSetup(t, handlerLister{})
			h := pathsWrapped(t, s, tt.reader, nil)
			status, body, _ := handlerGet(t, h, "listPaths", "/api/v1/analyses/"+pathsID(s.lab)+"/paths?namespace="+tt.query)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", status, tt.wantStatus, body)
			}
			if tt.wantCode != "" && handlerProblem(t, body).Code != tt.wantCode {
				t.Errorf("code = %q, want %q", handlerProblem(t, body).Code, tt.wantCode)
			}
			if bytes.Contains(body, []byte("secret-backend-failure")) {
				t.Errorf("body carries the internal error: %s", body)
			}
		})
	}
}

func TestListPathsNilPathsGivesEmptyArray(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	h := pathsWrapped(t, s, &pathsReader{nilPaths: true}, nil)
	status, body, _ := handlerGet(t, h, "listPaths", "/api/v1/analyses/"+pathsID(s.lab)+"/paths?namespace=data")
	if status != http.StatusOK {
		t.Fatalf("status = %d; body %s", status, body)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["items"]) != "[]" {
		t.Errorf("items = %s, want []", raw["items"])
	}
}

func TestListPathsDefaultLimitReachesTheStore(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	r := &pathsReader{}
	h := pathsWrapped(t, s, r, nil)
	handlerGet(t, h, "listPaths", "/api/v1/analyses/"+pathsID(s.lab)+"/paths?namespace=data")
	if r.page.Limit != 200 {
		t.Errorf("Limit = %d, want 200", r.page.Limit)
	}
	if r.page.After != (model.PathKey{}) {
		t.Errorf("After = %v, want the zero key", r.page.After)
	}
}

func TestListPathsFilterReachesTheStore(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	r := &pathsReader{}
	h := pathsWrapped(t, s, r, nil)
	after := storetest.Lab().Paths[2].Key
	q := "namespace=data&namespace=shop&endpoint=" + pathsQ(storetest.LabAPI) +
		"&source=" + pathsQ(storetest.LabAPI) + "&destination=" + pathsQ(storetest.LabDB) +
		"&ports=tcp/5432&verdict=allow&verdict=deny&limit=7&cursor=" + pathsCursor(after)
	handlerGet(t, h, "listPaths", "/api/v1/analyses/"+pathsID(s.lab)+"/paths?"+q)
	if r.calls != 1 {
		t.Fatalf("Paths called %d times, want 1", r.calls)
	}
	f := r.filter
	if !reflect.DeepEqual(f.Namespaces, []string{"data", "shop"}) {
		t.Errorf("Namespaces = %v", f.Namespaces)
	}
	if f.Endpoint != storetest.LabAPI || f.Source != storetest.LabAPI || f.Destination != storetest.LabDB {
		t.Errorf("endpoint, source, destination = %q, %q, %q", f.Endpoint, f.Source, f.Destination)
	}
	if f.Ports == nil || *f.Ports != (model.PortRange{Protocol: model.ProtocolTCP, From: 5432, To: 5432}) {
		t.Errorf("Ports = %v", f.Ports)
	}
	if !reflect.DeepEqual(f.Verdicts, []model.Verdict{model.Allow, model.Deny}) {
		t.Errorf("Verdicts = %v", f.Verdicts)
	}
	if r.page.After != after {
		t.Errorf("After = %v, want %v", r.page.After, after)
	}
	if r.page.Limit != 7 {
		t.Errorf("Limit = %d, want 7", r.page.Limit)
	}
}

func TestListPathsParameterOrder(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	// Each is invalid on its own, in the contract's order.
	bad := []struct{ name, q string }{
		{"namespace", "namespace="},
		{"endpoint", "endpoint="},
		{"source", "source="},
		{"destination", "destination="},
		{"ports", "ports=tcp/70000"},
		{"verdict", "verdict=maybe"},
		{"limit", "limit=0"},
		{"cursor", "cursor=!!!"},
	}
	detail := make([]string, len(bad))
	for i, b := range bad {
		status, body := pathsGet(t, s, pathsID(s.lab), b.q)
		pathsWantProblem(t, status, body, 400, "invalid-parameter", "")
		detail[i] = handlerProblem(t, body).Detail
	}
	for i := 0; i+1 < len(bad); i++ {
		if detail[i] == detail[i+1] {
			t.Fatalf("%s and %s share the text %q; the pair cannot show the order", bad[i].name, bad[i+1].name, detail[i])
		}
		t.Run(bad[i].name+" before "+bad[i+1].name, func(t *testing.T) {
			// The later parameter is written first to rule out query order.
			status, body := pathsGet(t, s, pathsID(s.lab), bad[i+1].q+"&"+bad[i].q)
			pathsWantProblem(t, status, body, 400, "invalid-parameter", detail[i])
		})
	}
}

func TestListPathsValuesAreLowerCase(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, q := range []string{"namespace=data&ports=TCP/80", "namespace=data&verdict=ALLOW"} {
		t.Run(q, func(t *testing.T) {
			status, body := pathsGet(t, s, pathsID(s.lab), q)
			pathsWantProblem(t, status, body, 400, "invalid-parameter", "")
		})
	}
}
