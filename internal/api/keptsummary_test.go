package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime/debug"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testKeptReader serves several analyses, each as a sumReader does, and
// counts the loads and path reads of each.
type testKeptReader struct {
	mu    sync.Mutex
	byID  map[model.AnalysisID]*sumReader
	loads map[model.AnalysisID]int
	reads map[model.AnalysisID]int
	// loading and reading run before a read, outside the lock; an error they
	// give is the read's.
	loading func(id model.AnalysisID) error
	reading func(id model.AnalysisID, call int) error
}

func testKeptNewReader(list ...testutil.Listed) *testKeptReader {
	r := &testKeptReader{byID: map[model.AnalysisID]*sumReader{},
		loads: map[model.AnalysisID]int{}, reads: map[model.AnalysisID]int{}}
	for i, a := range list {
		s := newSumReader(a)
		s.header.ID = model.AnalysisID(i + 1)
		r.byID[s.header.ID] = s
	}
	return r
}

func (r *testKeptReader) Analyses(context.Context, store.AnalysisFilter, model.AnalysisID, int) (store.AnalysisPage, error) {
	return store.AnalysisPage{}, nil
}

func (r *testKeptReader) Analysis(_ context.Context, id model.AnalysisID) (model.Analysis, error) {
	r.mu.Lock()
	r.loads[id]++
	loading := r.loading
	r.mu.Unlock()
	if loading != nil {
		if err := loading(id); err != nil {
			return model.Analysis{}, err
		}
	}
	s, ok := r.byID[id]
	if !ok {
		return model.Analysis{}, store.ErrNotFound
	}
	return s.header, nil
}

func (r *testKeptReader) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter,
	p store.Page) (store.PathPage, error) {
	r.mu.Lock()
	r.reads[id]++
	call, reading := r.reads[id], r.reading
	r.mu.Unlock()
	if reading != nil {
		if err := reading(id, call); err != nil {
			return store.PathPage{}, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byID[id]
	// Its own cap on calls is for a single request.
	s.calls = nil
	return s.Paths(ctx, id, f, p)
}

func (r *testKeptReader) count(of map[model.AnalysisID]int, id model.AnalysisID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return of[id]
}

func testKeptServe(ctx context.Context, h http.Handler, w http.ResponseWriter, id model.AnalysisID) {
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/analyses/"+pathsID(id), nil))
}

// testKeptAsk asks for a summary in a goroutine and returns once everything is
// blocked.
func testKeptAsk(ctx context.Context, h http.Handler, id model.AnalysisID) <-chan *httptest.ResponseRecorder {
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		testKeptServe(ctx, h, rec, id)
		out <- rec
	}()
	synctest.Wait()
	return out
}

func wantKeptStatus(t *testing.T, h http.Handler, id model.AnalysisID, status int, code string) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	testKeptServe(t.Context(), h, rec, id)
	if rec.Code != status {
		t.Fatalf("analysis %d: status %d, want %d; %.300s", id, rec.Code, status, rec.Body)
	}
	if code != "" {
		pathsWantProblem(t, rec.Code, rec.Body.Bytes(), status, code, "")
	}
	return rec.Body.Bytes()
}

func testKeptSummaryOf(r *testKeptReader, id model.AnalysisID) api.AnalysisSummary {
	s := r.byID[id]
	return api.Summarize(s.header, sumEdges(s.paths))
}

func TestKeptFiftySummariesShareOneRun(t *testing.T) {
	for name, tt := range map[string]struct {
		err    error
		status int
	}{
		"answered": {nil, http.StatusOK},
		"failed":   {errors.New("backend down"), http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := testKeptNewReader(sumAnalysis(12000))
				release := make(chan struct{})
				r.loading = func(model.AnalysisID) error { <-release; return tt.err }
				h := sumHandler(t, r, &bytes.Buffer{})
				var all []<-chan *httptest.ResponseRecorder
				for range 50 {
					all = append(all, testKeptAsk(t.Context(), h, 1))
				}
				close(release)
				var first []byte
				for i, out := range all {
					rec := <-out
					if rec.Code != tt.status {
						t.Fatalf("caller %d: status %d; %.300s", i, rec.Code, rec.Body)
					}
					if first == nil {
						first = rec.Body.Bytes()
					} else if !bytes.Equal(first, rec.Body.Bytes()) {
						t.Errorf("caller %d got another body", i)
					}
				}
				loads, reads := r.count(r.loads, 1), r.count(r.reads, 1)
				if tt.err != nil {
					if loads != 1 || reads != 0 {
						t.Errorf("%d loads, %d path reads; want one failed load", loads, reads)
					}
					return
				}
				if loads != 1 || reads != 3 {
					t.Errorf("%d loads, %d path reads; want 1 and the 3 pages of one count", loads, reads)
				}
				if !handlerSameJSON(t, first, testKeptSummaryOf(r, 1)) {
					t.Errorf("body %.500s", first)
				}
				// A later summary loads again and does not read the paths.
				again := wantKeptStatus(t, h, 1, http.StatusOK, "")
				if !bytes.Equal(again, first) {
					t.Error("the later body differs")
				}
				if loads, reads := r.count(r.loads, 1), r.count(r.reads, 1); loads != 2 || reads != 3 {
					t.Errorf("after a later summary: %d loads, %d path reads; want 2 and 3", loads, reads)
				}
			})
		})
	}
}

// The kept counts are no substitute for asking the store about the analysis.
func TestKeptSummaryStillAsksTheStore(t *testing.T) {
	for name, tt := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"map removed": {store.ErrMapExpired, http.StatusGone, "map-expired"},
		"gone":        {store.ErrNotFound, http.StatusNotFound, "analysis-not-found"},
	} {
		t.Run(name, func(t *testing.T) {
			r := testKeptNewReader(storetest.Lab())
			h := sumHandler(t, r, &bytes.Buffer{})
			wantKeptStatus(t, h, 1, http.StatusOK, "")
			r.loading = func(model.AnalysisID) error { return fmt.Errorf("read: %w", tt.err) }
			wantKeptStatus(t, h, 1, tt.status, tt.code)
		})
	}
}

func TestKeptFailedCountIsNotKept(t *testing.T) {
	r := testKeptNewReader(sumAnalysis(12000))
	r.reading = func(_ model.AnalysisID, call int) error {
		if call == 2 {
			return handlerBackendFailure()
		}
		return nil
	}
	h := sumHandler(t, r, &bytes.Buffer{})
	wantKeptStatus(t, h, 1, http.StatusInternalServerError, "internal-error")
	body := wantKeptStatus(t, h, 1, http.StatusOK, "")
	if !handlerSameJSON(t, body, testKeptSummaryOf(r, 1)) {
		t.Errorf("body %.500s", body)
	}
	// Two reads before the failure, then all three pages again.
	if n := r.count(r.reads, 1); n != 5 {
		t.Errorf("%d path reads, want 5", n)
	}
}

func TestKeptSummaryWithoutPaths(t *testing.T) {
	r := testKeptNewReader(sumAnalysis(0))
	h := sumHandler(t, r, &bytes.Buffer{})
	for range 2 {
		body := wantKeptStatus(t, h, 1, http.StatusOK, "")
		var got map[string]json.RawMessage
		if err := json.Unmarshal(body, &got); err != nil || string(got["edges"]) != "[]" {
			t.Errorf("edges %s, %v; want []", got["edges"], err)
		}
	}
	if n := r.count(r.reads, 1); n != 1 {
		t.Errorf("%d path reads, want 1", n)
	}
}

// testKeptTwoTurns is a handler with the two turns of a server without a
// memory limit.
func testKeptTwoTurns(t *testing.T, r api.AnalysisReader) http.Handler {
	t.Helper()
	previous := debug.SetMemoryLimit(math.MaxInt64)
	defer debug.SetMemoryLimit(previous)
	o := handlerOptions(r, handlerLister{}, &bytes.Buffer{})
	o.Explainer = detailOK()
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// testKeptHeld makes the loads of the held analyses wait; each send on release
// lets one of them go.
func testKeptHeld(r *testKeptReader, held ...model.AnalysisID) (release chan struct{}) {
	release = make(chan struct{})
	r.loading = func(id model.AnalysisID) error {
		for _, h := range held {
			if id == h {
				<-release
			}
		}
		return nil
	}
	return release
}

func TestKeptSummariesWaitForATurn(t *testing.T) {
	lab := storetest.Lab()
	synctest.Test(t, func(t *testing.T) {
		r := testKeptNewReader(lab, lab, lab, lab)
		release := testKeptHeld(r, 1, 2, 3)
		h := testKeptTwoTurns(t, r)
		var all []<-chan *httptest.ResponseRecorder
		for id := range model.AnalysisID(3) {
			all = append(all, testKeptAsk(t.Context(), h, id+1))
		}
		loaded := func() int { return r.count(r.loads, 1) + r.count(r.loads, 2) + r.count(r.loads, 3) }
		if n := loaded(); n != 2 {
			t.Fatalf("%d analyses loaded with 2 turns, want 2", n)
		}
		// A path detail takes no turn.
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/api/v1/analyses/4/paths/detail?"+detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767"), nil))
		if rec.Code != http.StatusOK {
			t.Errorf("path detail with no turn free: %d %s", rec.Code, rec.Body)
		}
		release <- struct{}{}
		synctest.Wait()
		if n := loaded(); n != 3 {
			t.Errorf("%d analyses loaded after a turn was given back, want 3", n)
		}
		close(release)
		for i, out := range all {
			if rec := <-out; rec.Code != http.StatusOK {
				t.Errorf("summary %d: %d %s", i+1, rec.Code, rec.Body)
			}
		}
	})
}

// After any outcome, twice over, two loads can still run at once.
func TestKeptTurnIsGivenBackAfterEveryOutcome(t *testing.T) {
	lab := storetest.Lab()
	for name, tt := range map[string]struct {
		loading error
		reading func() error
		leaving bool
		status  int
	}{
		"answered":    {status: http.StatusOK},
		"not found":   {loading: store.ErrNotFound, status: http.StatusNotFound},
		"expired":     {loading: store.ErrMapExpired, status: http.StatusGone},
		"load failed": {loading: errors.New("down"), status: http.StatusInternalServerError},
		"read failed": {reading: func() error { return errors.New("down") }, status: http.StatusInternalServerError},
		"read panicked": {reading: func() error { panic("testKeptBoom") },
			status: http.StatusInternalServerError},
		"caller left": {leaving: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := testKeptNewReader(lab, lab, lab, lab, lab, lab)
				r.loading = func(id model.AnalysisID) error {
					if tt.loading != nil {
						return fmt.Errorf("read: %w", tt.loading)
					}
					return nil
				}
				if tt.reading != nil {
					r.reading = func(model.AnalysisID, int) error { return tt.reading() }
				}
				h := testKeptTwoTurns(t, r)
				for id := range model.AnalysisID(4) {
					ctx, cancel := context.WithCancel(t.Context())
					if tt.leaving {
						cancel()
					}
					rec := <-testKeptAsk(ctx, h, id+1)
					cancel()
					if !tt.leaving && rec.Code != tt.status {
						t.Errorf("analysis %d: status %d, want %d; %s", id+1, rec.Code, tt.status, rec.Body)
					}
				}
				r.reading = nil
				release := testKeptHeld(r, 5, 6)
				first, second := testKeptAsk(t.Context(), h, 5), testKeptAsk(t.Context(), h, 6)
				if n := r.count(r.loads, 5) + r.count(r.loads, 6); n != 2 {
					t.Errorf("%d of two loads started: a turn was not given back", n)
				}
				close(release)
				<-first
				<-second
			})
		})
	}
}

// testKeptStuck is a client that does not read its response until release.
type testKeptStuck struct {
	*httptest.ResponseRecorder
	release <-chan struct{}
}

func (w testKeptStuck) Write(b []byte) (int, error) {
	<-w.release
	return w.ResponseRecorder.Write(b)
}

func TestKeptClientThatNeverReadsHoldsNoTurn(t *testing.T) {
	lab := storetest.Lab()
	synctest.Test(t, func(t *testing.T) {
		r := testKeptNewReader(lab, lab, lab)
		h := testKeptTwoTurns(t, r)
		release := make(chan struct{})
		var wg sync.WaitGroup
		for id := range model.AnalysisID(2) {
			wg.Go(func() {
				testKeptServe(t.Context(), h, testKeptStuck{httptest.NewRecorder(), release}, id+1)
			})
		}
		synctest.Wait()
		select {
		case rec := <-testKeptAsk(t.Context(), h, 3):
			if rec.Code != http.StatusOK {
				t.Errorf("status %d; %s", rec.Code, rec.Body)
			}
		default:
			t.Error("a later summary waits for clients that do not read")
		}
		close(release)
		wg.Wait()
	})
}

func TestKeptSummaryOfACallerThatLeftIsStillCounted(t *testing.T) {
	lab := storetest.Lab()
	for name, tt := range map[string]struct {
		// waiting holds both turns, so that the caller leaves before its load.
		waiting bool
	}{"while its paths are read": {false}, "while it waits for a turn": {true}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := testKeptNewReader(lab, lab, lab)
				release := make(chan struct{})
				if tt.waiting {
					r.loading = func(id model.AnalysisID) error {
						if id != 1 {
							<-release
						}
						return nil
					}
				} else {
					r.reading = func(model.AnalysisID, int) error { <-release; return nil }
				}
				log := &bytes.Buffer{}
				previous := debug.SetMemoryLimit(math.MaxInt64)
				h := sumHandler(t, r, log)
				debug.SetMemoryLimit(previous)
				var others []<-chan *httptest.ResponseRecorder
				if tt.waiting {
					others = append(others, testKeptAsk(t.Context(), h, 2), testKeptAsk(t.Context(), h, 3))
				}
				ctx, cancel := context.WithCancel(t.Context())
				w := &testGoneWriter{header: http.Header{}}
				done := make(chan struct{})
				go func() {
					defer close(done)
					testKeptServe(ctx, h, w, 1)
				}()
				synctest.Wait()
				cancel()
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("the request still waits after its caller left")
				}
				if w.calls != 0 || log.Len() != 0 {
					t.Errorf("wrote %q, logged %q; want nothing", w.body.String(), log)
				}
				close(release)
				for _, out := range others {
					<-out
				}
				synctest.Wait()
				if n := r.count(r.reads, 1); n != 1 {
					t.Fatalf("%d path reads of the abandoned summary, want 1", n)
				}
				wantKeptStatus(t, h, 1, http.StatusOK, "")
				if n := r.count(r.reads, 1); n != 1 {
					t.Errorf("%d path reads, want the counts kept", n)
				}
			})
		})
	}
}

// A failure that comes after the caller left is neither written nor logged;
// the next caller learns of it.
func TestKeptFailureAfterTheCallerLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testKeptNewReader(storetest.Lab())
		release := make(chan struct{})
		r.loading = func(model.AnalysisID) error { <-release; return handlerBackendFailure() }
		log := &bytes.Buffer{}
		h := sumHandler(t, r, log)
		ctx, cancel := context.WithCancel(t.Context())
		w := &testGoneWriter{header: http.Header{}}
		done := make(chan struct{})
		go func() {
			defer close(done)
			testKeptServe(ctx, h, w, 1)
		}()
		synctest.Wait()
		cancel()
		<-done
		close(release)
		synctest.Wait()
		if w.calls != 0 || log.Len() != 0 {
			t.Errorf("wrote %q, logged %q; want nothing", w.body.String(), log)
		}
		wantKeptStatus(t, h, 1, http.StatusInternalServerError, "internal-error")
		if n := r.count(r.loads, 1); n != 2 {
			t.Errorf("%d loads, want a new one for the next caller", n)
		}
	})
}

// testKeptEdgesOf is an analysis with exactly n edges: a source that is not
// among the endpoints is a group of its own.
func testKeptEdgesOf(n int) testutil.Listed {
	a := storetest.Lab()
	a.Paths = make([]model.Path, n)
	for i := range a.Paths {
		a.Paths[i] = model.Path{
			Key: model.PathKey{Source: model.EndpointKey(fmt.Sprintf("x%06d", i)), Destination: storetest.LabDB,
				Ports: model.PortRange{Protocol: model.ProtocolTCP, From: 80, To: 80}},
			Verdict: model.Allow,
		}
	}
	return a
}

// An entry counts 1 + its edges, and 100,000 are kept: three analyses of
// 33,332 edges and one of none fill it exactly.
func TestKeptEdgeCountsStayWithinTheirBound(t *testing.T) {
	big, empty := testKeptEdgesOf(33_332), testKeptEdgesOf(0)
	r := testKeptNewReader(big, big, big, empty, empty)
	h := sumHandler(t, r, &bytes.Buffer{})
	// counted asks for the summary and reports whether it read the paths.
	counted := func(id model.AnalysisID) bool {
		t.Helper()
		before := r.count(r.reads, id)
		body := wantKeptStatus(t, h, id, http.StatusOK, "")
		var got api.AnalysisSummary
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if want := len(r.byID[id].paths); len(got.Edges) != want {
			t.Fatalf("analysis %d: %d edges, want %d", id, len(got.Edges), want)
		}
		return r.count(r.reads, id) > before
	}
	steps := []struct {
		id      model.AnalysisID
		counted bool
	}{
		{1, true}, {2, true}, {3, true}, {4, true},
		// All four fit, and 1 is now used more recently than 2.
		{2, false}, {3, false}, {4, false}, {1, false},
		// One more entry pushes out 2, the least recently used, only.
		{5, true},
		{3, false}, {4, false}, {1, false}, {5, false},
		{2, true},
	}
	var got, want []bool
	for _, step := range steps {
		got, want = append(got, counted(step.id)), append(want, step.counted)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("counted %v\n   want %v", got, want)
	}
}

// The Explainer works from the analysis's header: the stored endpoints and
// findings stay behind, and the body is the Explainer's detail all the same.
func TestKeptDetailAnalysisHasNoEndpointsOrFindings(t *testing.T) {
	ex := detailOK()
	s := detailSetup(t, ex, time.Second)
	lab := storetest.Lab()
	lab.Findings = testListFindings(true, false)
	ctx := context.Background()
	id, err := s.store.SaveAnalysis(ctx, lab.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.store.Analysis(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Endpoints) == 0 || len(stored.Findings) == 0 {
		t.Fatalf("stored analysis has %d endpoints and %d findings, want both",
			len(stored.Endpoints), len(stored.Findings))
	}

	status, body := detailGet(t, s, pathsID(id),
		detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767"))
	if status != http.StatusOK || !handlerSameJSON(t, body, detailValue()) {
		t.Fatalf("status = %d, body %s; want 200 and the Explainer's detail", status, body)
	}
	if ex.analysis.Endpoints != nil || ex.analysis.Findings != nil {
		t.Errorf("Explain got endpoints %+v and findings %+v, want nil", ex.analysis.Endpoints, ex.analysis.Findings)
	}
	if ex.analysis.ID != id || ex.analysis.Environment != stored.Environment ||
		ex.analysis.Fingerprint != stored.Fingerprint {
		t.Errorf("Explain got analysis %d of %q, %s; want the stored one",
			ex.analysis.ID, ex.analysis.Environment, ex.analysis.Fingerprint)
	}
}
