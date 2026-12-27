package api_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// sumPageLimit is the contract's page size for a summary.
const sumPageLimit = 5000

// sumPairs are the pairs of the generated analysis, in canonical order, each
// with the index of its edge in sumEdges.
var sumPairs = []struct {
	source, destination model.EndpointKey
	edge                int
}{
	{model.EndpointInternet, storetest.LabDB, 4},
	{model.EndpointInternet, storetest.LabWeb, 5},
	{storetest.LabDB, storetest.LabAPI, 0},
	{storetest.LabAPI, model.EndpointInternet, 3},
	{storetest.LabAPI, storetest.LabDB, 1},
	{storetest.LabAPI, storetest.LabWeb, 2},
	{storetest.LabWeb, storetest.LabDB, 1},
	{storetest.LabWeb, storetest.LabAPI, 2},
}

// sumAnalysis is Lab with n paths spread evenly over sumPairs.
func sumAnalysis(n int) testutil.Listed {
	a := storetest.Lab()
	a.Paths = make([]model.Path, 0, n)
	for i, p := range sumPairs {
		count := n / len(sumPairs)
		if i < n%len(sumPairs) {
			count++
		}
		for j := range count {
			port := uint16(j + 1)
			path := model.Path{Key: model.PathKey{
				Source: p.source, Destination: p.destination,
				Ports: model.PortRange{Protocol: model.ProtocolTCP, From: port, To: port},
			}}
			switch len(a.Paths) % 7 {
			case 0, 1, 2:
				path.Verdict = model.Allow
			case 3, 4:
				path.Verdict = model.Deny
			default:
				path.Verdict, path.Reasons = model.Unknown, []model.ReasonCode{model.ReasonIPBlockPodMatchUnknown}
			}
			a.Paths = append(a.Paths, path)
		}
	}
	return a
}

// sumEdges counts paths into edges by hand, in the documented order.
func sumEdges(paths []model.Path) []api.Edge {
	const internet = model.EndpointInternet
	all := []api.Edge{
		summaryEdge(summaryNS("data"), summaryNS("shop"), 0, 0, 0, 0),
		summaryEdge(summaryNS("shop"), summaryNS("data"), 0, 0, 0, 0),
		summaryEdge(summaryNS("shop"), summaryNS("shop"), 0, 0, 0, 0),
		summaryEdge(summaryNS("shop"), summaryEP(internet), 0, 0, 0, 0),
		summaryEdge(summaryEP(internet), summaryNS("data"), 0, 0, 0, 0),
		summaryEdge(summaryEP(internet), summaryNS("shop"), 0, 0, 0, 0),
	}
	type ends struct{ s, d model.EndpointKey }
	index := map[ends]int{}
	for _, p := range sumPairs {
		index[ends{p.source, p.destination}] = p.edge
	}
	used := make([]bool, len(all))
	for _, p := range paths {
		i := index[ends{p.Key.Source, p.Key.Destination}]
		used[i] = true
		switch p.Verdict {
		case model.Allow:
			all[i].Verdicts.Allow++
		case model.Deny:
			all[i].Verdicts.Deny++
		default:
			all[i].Verdicts.Unknown++
		}
	}
	edges := []api.Edge{}
	for i, e := range all {
		if used[i] {
			edges = append(edges, e)
		}
	}
	return edges
}

type sumCall struct {
	filter store.PathFilter
	page   store.Page
}

// sumReader serves one analysis with page boundaries and failures set by the
// test. A page holds at most sizes[call] paths, else as many as asked for.
type sumReader struct {
	header   model.Analysis
	paths    []model.Path
	at       map[model.PathKey]int
	sizes    []int
	onCall   func(call int) (store.PathPage, error, bool)
	analyses int
	calls    []sumCall
}

func newSumReader(a testutil.Listed) *sumReader {
	r := &sumReader{paths: a.Paths, at: map[model.PathKey]int{}}
	for i, p := range a.Paths {
		r.at[p.Key] = i + 1
	}
	r.header = a.Analysis
	r.header.ID = 1
	r.header.CreatedAt = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	return r
}

func (r *sumReader) Analyses(context.Context, store.AnalysisFilter, model.AnalysisID, int) (store.AnalysisPage, error) {
	return store.AnalysisPage{}, nil
}

func (r *sumReader) Analysis(context.Context, model.AnalysisID) (model.Analysis, error) {
	r.analyses++
	return r.header, nil
}

func (r *sumReader) Paths(_ context.Context, _ model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	r.calls = append(r.calls, sumCall{f, p})
	call := len(r.calls)
	// Ends a handler that never stops asking.
	if call > 100 {
		return store.PathPage{}, nil
	}
	if r.onCall != nil {
		if page, err, ok := r.onCall(call); ok {
			return page, err
		}
	}
	start := 0
	if p.After != (model.PathKey{}) {
		start = r.at[p.After]
	}
	n := p.Limit
	if n <= 0 {
		n = 200
	}
	if call <= len(r.sizes) {
		n = min(n, r.sizes[call-1])
	}
	end := min(start+n, len(r.paths))
	return store.PathPage{Paths: append([]model.Path(nil), r.paths[start:end]...), More: end < len(r.paths)}, nil
}

func sumHandler(t *testing.T, r api.AnalysisReader, log *bytes.Buffer) http.Handler {
	t.Helper()
	h, err := api.NewHandler(handlerOptions(r, handlerLister{}, log))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// sumWant checks the body against the summary of the whole list, and the
// reads against the contract: the analysis once, then page after page.
func sumWant(t *testing.T, r *sumReader, status int, body []byte) {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("status = %d; body %.300s", status, body)
	}
	want := api.Summarize(r.header, sumEdges(r.paths))
	if !handlerSameJSON(t, body, want) {
		t.Errorf("body differs from the summary of the whole list:\ngot  %.1500s\nwant %.1500s", body, pathsJSON(t, want))
	}
	if r.analyses != 1 {
		t.Errorf("Analysis read %d times, want 1", r.analyses)
	}
	if len(r.calls) == 0 {
		t.Fatal("Paths was not read")
	}
	served := 0
	var after model.PathKey
	for i, c := range r.calls {
		if !reflect.DeepEqual(c.filter, store.PathFilter{}) {
			t.Errorf("call %d: filter %+v, want zero", i+1, c.filter)
		}
		if c.page.Limit != sumPageLimit {
			t.Errorf("call %d: limit %d, want %d", i+1, c.page.Limit, sumPageLimit)
		}
		if c.page.After != after {
			t.Errorf("call %d: after %v, want %v", i+1, c.page.After, after)
		}
		n := sumPageLimit
		if i < len(r.sizes) {
			n = r.sizes[i]
		}
		served = min(served+n, len(r.paths))
		if served > 0 {
			after = r.paths[served-1].Key
		}
	}
	if served != len(r.paths) {
		t.Errorf("%d calls read %d of %d paths", len(r.calls), served, len(r.paths))
	}
}

func TestGetAnalysisPagedSummary(t *testing.T) {
	tests := []struct {
		name  string
		paths int
		sizes []int
		calls int
	}{
		{"no paths", 0, nil, 1},
		{"exactly one full page", sumPageLimit, nil, 1},
		{"one past a full page", sumPageLimit + 1, nil, 2},
		{"more than two pages", 12000, nil, 3},
		{"boundaries inside and between pairs", 80, []int{1, 4, 5, 10, 13, 1, 46}, 7},
		{"short pages", 24, []int{5, 5, 5, 5, 4}, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newSumReader(sumAnalysis(tt.paths))
			r.sizes = tt.sizes
			status, body, _ := handlerGet(t, sumHandler(t, r, &bytes.Buffer{}), "getAnalysis", "/api/v1/analyses/1")
			sumWant(t, r, status, body)
			if len(r.calls) != tt.calls {
				t.Errorf("%d page reads, want %d", len(r.calls), tt.calls)
			}
		})
	}
}

// The same over the real memory store, with more than two pages.
func TestGetAnalysisSummaryOverTheStore(t *testing.T) {
	a := sumAnalysis(10001)
	s := memory.New(time.Now)
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ := handlerGet(t, sumHandler(t, s, &bytes.Buffer{}), "getAnalysis", "/api/v1/analyses/"+pathsID(id))
	header, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusOK || !handlerSameJSON(t, body, api.Summarize(header, sumEdges(a.Paths))) {
		t.Errorf("status %d, body %.1500s", status, body)
	}
}

func TestEdgeCounterTakesPathsInAnyGrouping(t *testing.T) {
	a := sumAnalysis(100)
	c := api.NewEdgeCounter(a.Endpoints)
	c.Add(nil)
	// Back to front, in uneven pieces.
	for end := len(a.Paths); end > 0; end -= 7 {
		c.Add(a.Paths[max(end-7, 0):end])
	}
	c.Add([]model.Path{})
	if got, want := c.Edges(), sumEdges(a.Paths); !reflect.DeepEqual(got, want) {
		t.Errorf("edges = %+v\nwant   %+v", got, want)
	}
	if got := api.NewEdgeCounter(a.Endpoints).Edges(); got == nil || len(got) != 0 {
		t.Errorf("edges of nothing = %#v, want empty and non-nil", got)
	}
}

func TestSummarizeReadsNoPaths(t *testing.T) {
	a := storetest.Lab()
	edges := []api.Edge{summaryEdge(summaryNS("data"), summaryNS("shop"), 4, 3, 2, 1)}
	whole := a.ToModel(t)
	with := api.Summarize(whole, edges)
	a.Paths = nil
	without := api.Summarize(a.ToModel(t), edges)
	// Paths that no one can read make no difference either.
	storetest.ScribbleSet(whole.Paths)
	damaged := api.Summarize(whole, edges)
	if !reflect.DeepEqual(with, without) || !reflect.DeepEqual(with, damaged) || !reflect.DeepEqual(with.Edges, edges) {
		t.Errorf("with paths %+v\nwithout %+v\ndamaged %+v", with.Edges, without.Edges, damaged.Edges)
	}
}

// When a page is asked for, the pages before the previous one are garbage.
func TestGetAnalysisHoldsOnePageAtATime(t *testing.T) {
	a := sumAnalysis(64)
	r := newSumReader(a)
	var served []weak.Pointer[model.ReasonCode]
	var held []int
	next := 0
	r.onCall = func(int) (store.PathPage, error, bool) {
		runtime.GC()
		for i := range max(len(served)-1, 0) {
			if served[i].Value() != nil {
				held = append(held, i+1)
			}
		}
		page := make([]model.Path, 8)
		copy(page, a.Paths[next:next+8])
		next += 8
		// A marker of this page's own, reachable only through its paths.
		marker := []model.ReasonCode{model.ReasonIPBlockPodMatchUnknown}
		page[0].Reasons = marker
		served = append(served, weak.Make(&marker[0]))
		return store.PathPage{Paths: page, More: next < len(a.Paths)}, nil, true
	}
	status, body, _ := handlerGet(t, sumHandler(t, r, &bytes.Buffer{}), "getAnalysis", "/api/v1/analyses/1")
	if status != http.StatusOK || len(r.calls) != 8 {
		t.Fatalf("status %d after %d reads; body %.300s", status, len(r.calls), body)
	}
	if len(held) != 0 {
		t.Errorf("pages still held when a later one was read: %v", held)
	}
}

func TestGetAnalysisPageErrors(t *testing.T) {
	a := sumAnalysis(30)
	tests := []struct {
		name   string
		at     int
		page   store.PathPage
		err    error
		status int
		code   string
	}{
		{"error on the first page", 1, store.PathPage{}, handlerBackendFailure(), 500, "internal-error"},
		{"error on the second page", 2, store.PathPage{}, handlerBackendFailure(), 500, "internal-error"},
		{"error on the last page", 3, store.PathPage{}, handlerBackendFailure(), 500, "internal-error"},
		{"gone on the second page", 2, store.PathPage{}, fmt.Errorf("read: %w", store.ErrNotFound), 404, "analysis-not-found"},
		{"gone on the last page", 3, store.PathPage{}, fmt.Errorf("read: %w", store.ErrNotFound), 404, "analysis-not-found"},
		{"empty first page with More", 1, store.PathPage{More: true}, nil, 500, "internal-error"},
		{"empty later page with More", 2, store.PathPage{Paths: []model.Path{}, More: true}, nil, 500, "internal-error"},
		{"canceled, request live", 2, store.PathPage{}, context.Canceled, 500, "internal-error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newSumReader(a)
			r.sizes = []int{10, 10, 10}
			r.onCall = func(call int) (store.PathPage, error, bool) {
				return tt.page, tt.err, call == tt.at
			}
			log := &bytes.Buffer{}
			status, body, _ := handlerGet(t, sumHandler(t, r, log), "getAnalysis", "/api/v1/analyses/1")
			// handlerGet checks the body against the schema of the status, and
			// handlerProblem that nothing else precedes or follows it.
			pathsWantProblem(t, status, body, tt.status, tt.code, "")
			if bytes.Contains(body, []byte("secret-backend-failure")) || bytes.Contains(body, []byte(`"edges"`)) {
				t.Errorf("body = %s", body)
			}
			if len(r.calls) != tt.at {
				t.Errorf("%d page reads, want %d", len(r.calls), tt.at)
			}
			if tt.status == 500 && !strings.Contains(log.String(), "getAnalysis") {
				t.Errorf("log %q does not name getAnalysis", log)
			}
		})
	}
}

func TestGetAnalysisCanceledBetweenPagesWritesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := newSumReader(sumAnalysis(30))
	r.sizes = []int{10, 10, 10}
	r.onCall = func(call int) (store.PathPage, error, bool) {
		if call != 2 {
			return store.PathPage{}, nil, false
		}
		cancel()
		return store.PathPage{}, fmt.Errorf("read: %w", context.Canceled), true
	}
	log := &bytes.Buffer{}
	w := &testGoneWriter{header: http.Header{}}
	sumHandler(t, r, log).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/analyses/1", nil).WithContext(ctx))
	if w.calls != 0 || w.body.Len() != 0 || log.Len() != 0 {
		t.Errorf("wrote %d calls, body %q, log %q; want nothing", w.calls, w.body.String(), log)
	}
	if len(r.calls) != 2 {
		t.Errorf("%d page reads, want 2", len(r.calls))
	}
}
