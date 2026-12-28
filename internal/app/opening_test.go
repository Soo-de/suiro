package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testKeptRebuild is a rebuild that counts its calls, waits for release when
// one is set, and then gives what result says for the call.
type testKeptRebuild struct {
	calls   atomic.Int32
	release chan struct{}
	result  func(call int32, a model.Analysis) (model.Bundle, error)
	ctxErr  atomic.Value // the context's error when the call ended
}

func (r *testKeptRebuild) rebuild(ctx context.Context, a model.Analysis) (model.Bundle, error) {
	n := r.calls.Add(1)
	if r.release != nil {
		<-r.release
	}
	r.ctxErr.Store(fmt.Sprint(ctx.Err()))
	return r.result(n, a)
}

type testKeptOpened struct {
	b   model.Bundle
	err error
}

func testKeptOpen(ctx context.Context, open func(context.Context, model.Analysis) (model.Bundle, error),
	id model.AnalysisID) <-chan testKeptOpened {
	out := make(chan testKeptOpened, 1)
	go func() {
		b, err := open(ctx, model.Analysis{ID: id})
		out <- testKeptOpened{b, err}
	}()
	synctest.Wait()
	return out
}

func TestKeptOpeningIsSharedPerAnalysis(t *testing.T) {
	refused := fmt.Errorf("changed: %w", inputs.ErrNotRebuildable)
	for name, err := range map[string]error{"a bundle": nil, "an error": refused} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &testKeptRebuild{release: make(chan struct{}),
					result: func(_ int32, a model.Analysis) (model.Bundle, error) {
						return model.Bundle{Environment: fmt.Sprint(a.ID)}, err
					}}
				open := shareOpening(r.rebuild)
				var one []<-chan testKeptOpened
				for range 50 {
					one = append(one, testKeptOpen(t.Context(), open, 1))
				}
				two := testKeptOpen(t.Context(), open, 2)
				if n := r.calls.Load(); n != 2 {
					t.Errorf("%d rebuilds, want one per analysis", n)
				}
				close(r.release)
				for i, out := range append(one, two) {
					want := "1"
					if i == len(one) {
						want = "2"
					}
					got := <-out
					if !errors.Is(got.err, err) || err == nil && got.b.Environment != want {
						t.Errorf("caller %d: %q, %v", i, got.b.Environment, got.err)
					}
				}
				// An opening that ended is not reused.
				<-testKeptOpen(t.Context(), open, 1)
				if n := r.calls.Load(); n != 3 {
					t.Errorf("%d rebuilds, want a new one after the first ended", n)
				}
			})
		})
	}
}

func TestKeptOpeningSurvivesALeavingCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &testKeptRebuild{release: make(chan struct{}),
			result: func(int32, model.Analysis) (model.Bundle, error) { return model.Bundle{Environment: "lab"}, nil }}
		open := shareOpening(r.rebuild)
		ctx, cancel := context.WithCancel(t.Context())
		first := testKeptOpen(ctx, open, 1)
		second := testKeptOpen(t.Context(), open, 1)
		cancel()
		synctest.Wait()
		select {
		case got := <-first:
			if !errors.Is(got.err, context.Canceled) {
				t.Errorf("leaving caller: %v", got.err)
			}
		default:
			t.Error("the leaving caller still waits")
		}
		select {
		case got := <-second:
			t.Errorf("the other caller was answered early: %v", got.err)
		default:
		}
		close(r.release)
		if got := <-second; got.err != nil || got.b.Environment != "lab" {
			t.Errorf("other caller: %+v %v", got.b.Environment, got.err)
		}
		if n, ended := r.calls.Load(), r.ctxErr.Load(); n != 1 || ended != "<nil>" {
			t.Errorf("%d rebuilds, context error %v; want one, not cancelled", n, ended)
		}
	})
}

// testKeptLive is a live set over a store holding one analysis, served by a
// handler with the server's 10 s for a detail. It needs no network, so it
// works inside a synctest bubble.
type testKeptLive struct {
	set     liveSet
	handler http.Handler
	rebuild *testKeptRebuild
	store   *testKeptExpiring
	spaces  atomic.Int32
	// build, when set, runs in every newSpace call of the live analyzer.
	build  func()
	stored model.Analysis
	paths  []model.Path
}

// testKeptExpiring is the store after the map's removal once expired is set.
type testKeptExpiring struct {
	store.AnalysisStore
	expired atomic.Bool
}

func (s *testKeptExpiring) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	if s.expired.Load() {
		return model.Analysis{}, fmt.Errorf("read: %w", store.ErrMapExpired)
	}
	return s.AnalysisStore.Analysis(ctx, id)
}

func testKeptLiveSetup(t *testing.T) *testKeptLive {
	t.Helper()
	limits := model.Limits{Endpoints: 300, Rules: 2000, PrefixesPerEndpoint: 64, PortRangesPerPair: 64,
		Evaluations: 5000000}
	bundle := testValidBundle(t)
	res, err := fakeLiveAnalyzer(t, limits).Analyze(t.Context(), bundle)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	a := testutil.List(t, res)
	x := &testKeptLive{paths: a.Paths}
	x.store = &testKeptExpiring{AnalysisStore: memory.New(time.Now)}
	id := testLiveSave(t, x.store, a)
	if x.stored, err = x.store.Analysis(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	x.rebuild = &testKeptRebuild{result: func(int32, model.Analysis) (model.Bundle, error) { return bundle, nil }}
	analyzer, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, func() sets.Space {
		x.spaces.Add(1)
		if x.build != nil {
			x.build()
		}
		return sets.NewIntervalSpace()
	}, core.Options{Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	x.set = liveSet{
		environments: func() []string { return []string{"lab"} },
		rebuild:      shareOpening(x.rebuild.rebuild),
		analyses:     x.store,
		analyzer:     analyzer,
	}
	x.handler, err = api.NewHandler(api.Options{
		Analyses: x.store, Environments: x.set, Sources: x.set, Explainer: x.set, ExplainTimeout: 10 * time.Second,
		Log: (&testServerLog{}).logger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// get asks for the detail of path i in a goroutine and returns once
// everything is blocked.
func (x *testKeptLive) get(ctx context.Context, i int) <-chan *httptest.ResponseRecorder {
	k := x.paths[i%len(x.paths)].Key
	_, ports, _ := strings.Cut(k.String(), " : ")
	q := url.Values{"source": {string(k.Source)}, "destination": {string(k.Destination)}, "ports": {ports}}
	target := fmt.Sprintf("/api/v1/analyses/%d/paths/detail?%s", x.stored.ID, q.Encode())
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		x.handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
		out <- rec
	}()
	synctest.Wait()
	return out
}

func wantKeptResponse(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d; %s", rec.Code, status, rec.Body)
	}
	if code == "" {
		return
	}
	var e api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Code != code {
		t.Errorf("problem %s, want %s", rec.Body, code)
	}
	if code == "explain-timeout" && e.Detail != "Computing the path detail ran past its time budget; try again." {
		t.Errorf("detail %q", e.Detail)
	}
}

func TestKeptFiftyDetailsOfOneAnalysis(t *testing.T) {
	for name, tt := range map[string]struct {
		err    error
		status int
		code   string
		spaces int32
	}{
		"answered": {nil, http.StatusOK, "", 1},
		"refused": {fmt.Errorf("changed: %w", inputs.ErrNotRebuildable), http.StatusGone,
			"explain-unavailable", 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := testKeptLiveSetup(t)
				bundle, _ := x.rebuild.result(0, model.Analysis{})
				x.rebuild.result = func(int32, model.Analysis) (model.Bundle, error) { return bundle, tt.err }
				x.rebuild.release = make(chan struct{})
				var all []<-chan *httptest.ResponseRecorder
				for i := range 50 {
					all = append(all, x.get(t.Context(), i))
				}
				if n := x.rebuild.calls.Load(); n != 1 {
					t.Errorf("%d rebuilds while the first runs, want 1", n)
				}
				close(x.rebuild.release)
				for i, out := range all {
					rec := <-out
					wantKeptResponse(t, rec, tt.status, tt.code)
					if tt.err != nil {
						continue
					}
					// Each caller gets the path it asked for.
					var d model.PathDetail
					if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.Key != x.paths[i%len(x.paths)].Key {
						t.Errorf("caller %d got %s, %v", i, d.Key, err)
					}
				}
				if n, s := x.rebuild.calls.Load(), x.spaces.Load(); n != 1 || s != tt.spaces {
					t.Errorf("%d rebuilds and %d builds, want 1 and %d", n, s, tt.spaces)
				}
			})
		})
	}
}

func TestKeptDetailTimesOutDuringTheBuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := testKeptLiveSetup(t)
		release := make(chan struct{})
		x.build = func() { <-release }
		start := time.Now()
		rec := <-x.get(t.Context(), 0)
		wantKeptResponse(t, rec, http.StatusServiceUnavailable, "explain-timeout")
		if d := time.Since(start); d != 10*time.Second {
			t.Errorf("answered after %v, want 10s", d)
		}
		close(release)
		synctest.Wait()
		wantKeptResponse(t, <-x.get(t.Context(), 0), http.StatusOK, "")
		if n := x.spaces.Load(); n != 1 {
			t.Errorf("%d builds, want the abandoned one to serve the later request", n)
		}
	})
}

func TestKeptDetailTimesOutDuringTheRebuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := testKeptLiveSetup(t)
		x.rebuild.release = make(chan struct{})
		first := x.get(t.Context(), 0)
		time.Sleep(5 * time.Second)
		second := x.get(t.Context(), 1)
		wantKeptResponse(t, <-first, http.StatusServiceUnavailable, "explain-timeout")
		// The second joined the opening and has time left.
		close(x.rebuild.release)
		wantKeptResponse(t, <-second, http.StatusOK, "")
		if n, ended := x.rebuild.calls.Load(), x.rebuild.ctxErr.Load(); n != 1 || ended != "<nil>" {
			t.Errorf("%d rebuilds, context error %v; want one, not cancelled", n, ended)
		}
	})
}

func TestKeptDetailRebuildsForEveryLaterRequest(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*testKeptLive)
		status int
		code   string
	}{
		"nothing changed": {func(*testKeptLive) {}, http.StatusOK, ""},
		"rebuild refuses": {func(x *testKeptLive) {
			x.rebuild.result = func(int32, model.Analysis) (model.Bundle, error) {
				return model.Bundle{}, fmt.Errorf("changed: %w", inputs.ErrNotRebuildable)
			}
		}, http.StatusGone, "explain-unavailable"},
		"map removed": {func(x *testKeptLive) { x.store.expired.Store(true) }, http.StatusGone, "map-expired"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := testKeptLiveSetup(t)
				wantKeptResponse(t, <-x.get(t.Context(), 0), http.StatusOK, "")
				tt.change(x)
				wantKeptResponse(t, <-x.get(t.Context(), 0), tt.status, tt.code)
				rebuilds := int32(2)
				if tt.code == "map-expired" {
					rebuilds = 1
				}
				if n, s := x.rebuild.calls.Load(), x.spaces.Load(); n != rebuilds || s != 1 {
					t.Errorf("%d rebuilds and %d builds, want %d and 1", n, s, rebuilds)
				}
			})
		})
	}
}

// Each caller runs its own Explain with its own key, and no other.
func TestKeptEveryCallerExplainsItsOwnKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := testKeptLiveSetup(t)
		var mu sync.Mutex
		var keys []model.PathKey
		x.set.analyzer = fakeLiveExplainer{Analyzer: x.set.analyzer,
			explain: func(_ context.Context, _ model.Bundle, k model.PathKey) (model.PathDetail, error) {
				mu.Lock()
				defer mu.Unlock()
				keys = append(keys, k)
				return model.PathDetail{Key: k}, nil
			}}
		x.rebuild.release = make(chan struct{})
		done := make(chan model.PathDetail, 2)
		for i := range 2 {
			go func() {
				d, err := x.set.Explain(t.Context(), x.stored, x.paths[i].Key)
				if err != nil {
					t.Errorf("Explain: %v", err)
				}
				done <- d
			}()
		}
		synctest.Wait()
		close(x.rebuild.release)
		got := map[model.PathKey]bool{(<-done).Key: true, (<-done).Key: true}
		want := map[model.PathKey]bool{x.paths[0].Key: true, x.paths[1].Key: true}
		if len(keys) != 2 || !reflect.DeepEqual(got, want) {
			t.Errorf("explained %v and answered %v, want each caller's key once", keys, got)
		}
	})
}
