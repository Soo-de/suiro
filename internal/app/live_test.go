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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/api/apitest"
	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testLiveAnalysis is a baseline or pull request analysis of env with status.
func testLiveAnalysis(env string, status model.AnalysisStatus, pullRequest bool) testutil.Listed {
	a := storetest.Lab()
	if status == model.AnalysisFailed || status == model.AnalysisNoPreview {
		a = storetest.Failed()
	}
	a.Environment, a.Status = env, status
	if pullRequest {
		a.Kind = model.AnalysisPullRequest
		a.PullRequest = &model.PullRequest{
			RepoURL: "https://github.com/acme/payments", Number: 7, HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main",
		}
	}
	return a
}

func testLiveSave(t *testing.T, s store.AnalysisStore, a testutil.Listed) model.AnalysisID {
	t.Helper()
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	return id
}

// testLiveRef is the ref the stored analysis id must give.
func testLiveRef(t *testing.T, s store.AnalysisStore, id model.AnalysisID) api.AnalysisRef {
	t.Helper()
	a, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", id, err)
	}
	return api.AnalysisRef{ID: id, Status: a.Status, CreatedAt: a.CreatedAt}
}

func testLiveSetOf(s store.AnalysisStore, names ...string) liveSet {
	return liveSet{environments: func() []string { return names }, analyses: s}
}

func testLiveEnvByName(t *testing.T, list []api.Environment, name string) api.Environment {
	t.Helper()
	var found []api.Environment
	for _, e := range list {
		if e.Name == name {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		t.Fatalf("environment %q listed %d times in %+v", name, len(found), list)
	}
	return found[0]
}

func testLiveWantRef(t *testing.T, what string, got *api.AnalysisRef, want *api.AnalysisRef) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil || want == nil:
		t.Errorf("%s = %+v, want %+v", what, got, want)
	case !got.CreatedAt.Equal(want.CreatedAt) || got.ID != want.ID || got.Status != want.Status:
		t.Errorf("%s = %+v, want %+v", what, *got, *want)
	}
}

func TestLiveEnvironmentsNames(t *testing.T) {
	set := testLiveSetOf(memory.New(time.Now), "lab", "prod", "staging")
	got, err := set.Environments(t.Context())
	if err != nil {
		t.Fatalf("Environments: %v", err)
	}
	var names []string
	for _, e := range got {
		names = append(names, e.Name)
		if e.Baseline != nil || e.LatestAttempt != nil {
			t.Errorf("%s has refs %+v without any analysis", e.Name, e)
		}
	}
	slices.Sort(names)
	if want := []string{"lab", "prod", "staging"}; !slices.Equal(names, want) {
		t.Errorf("names %v, want %v", names, want)
	}
}

func TestLiveEnvironmentsNoEnvironments(t *testing.T) {
	got, err := testLiveSetOf(memory.New(time.Now)).Environments(t.Context())
	if err != nil || len(got) != 0 {
		t.Errorf("Environments = %+v, %v, want none", got, err)
	}
}

func TestLiveEnvironmentsRefs(t *testing.T) {
	type step struct {
		env    string
		status model.AnalysisStatus
		pr     bool
	}
	done, failed, partial, noPreview := model.AnalysisDone, model.AnalysisFailed, model.AnalysisPartial, model.AnalysisNoPreview
	cases := []struct {
		name  string
		steps []step
		// baseline and attempt are the 1-based indexes of the saved
		// analyses expected as the refs; 0 = none.
		baseline, attempt int
	}{
		{"done only", []step{{"lab", done, false}}, 1, 0},
		{"done then failed", []step{{"lab", done, false}, {"lab", failed, false}}, 1, 2},
		{"only failed", []step{{"lab", failed, false}}, 0, 1},
		{"failed then done", []step{{"lab", failed, false}, {"lab", done, false}}, 2, 0},
		{"partial is a baseline", []step{{"lab", partial, false}}, 1, 0},
		{"no_preview is an attempt", []step{{"lab", noPreview, false}}, 0, 1},
		{"done then no_preview", []step{{"lab", done, false}, {"lab", noPreview, false}}, 1, 2},
		{"done, failed, done", []step{{"lab", done, false}, {"lab", failed, false}, {"lab", done, false}}, 3, 0},
		{"pull requests are ignored", []step{
			{"lab", done, false}, {"lab", failed, true}, {"lab", done, true}, {"lab", failed, true},
		}, 1, 0},
		{"pull request before the first baseline", []step{{"lab", failed, true}, {"lab", done, false}}, 2, 0},
		{"another environment does not count", []step{{"lab", done, false}, {"prod", failed, false}}, 1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := memory.New(time.Now)
			ids := make([]model.AnalysisID, len(c.steps))
			for i, st := range c.steps {
				ids[i] = testLiveSave(t, s, testLiveAnalysis(st.env, st.status, st.pr))
			}
			got, err := testLiveSetOf(s, "lab").Environments(t.Context())
			if err != nil {
				t.Fatalf("Environments: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("Environments = %+v, want only lab", got)
			}
			var wantBaseline, wantAttempt *api.AnalysisRef
			if c.baseline > 0 {
				r := testLiveRef(t, s, ids[c.baseline-1])
				wantBaseline = &r
			}
			if c.attempt > 0 {
				r := testLiveRef(t, s, ids[c.attempt-1])
				wantAttempt = &r
			}
			testLiveWantRef(t, "baseline", got[0].Baseline, wantBaseline)
			testLiveWantRef(t, "latestAttempt", got[0].LatestAttempt, wantAttempt)
		})
	}
}

func TestLiveEnvironmentsEachOwnRefs(t *testing.T) {
	s := memory.New(time.Now)
	labDone := testLiveSave(t, s, testLiveAnalysis("lab", model.AnalysisDone, false))
	prodFailed := testLiveSave(t, s, testLiveAnalysis("prod", model.AnalysisFailed, false))
	got, err := testLiveSetOf(s, "lab", "prod", "empty").Environments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lab, prod, empty := testLiveEnvByName(t, got, "lab"), testLiveEnvByName(t, got, "prod"), testLiveEnvByName(t, got, "empty")
	wantLab := testLiveRef(t, s, labDone)
	wantProd := testLiveRef(t, s, prodFailed)
	testLiveWantRef(t, "lab baseline", lab.Baseline, &wantLab)
	testLiveWantRef(t, "lab attempt", lab.LatestAttempt, nil)
	testLiveWantRef(t, "prod baseline", prod.Baseline, nil)
	testLiveWantRef(t, "prod attempt", prod.LatestAttempt, &wantProd)
	if empty.Baseline != nil || empty.LatestAttempt != nil {
		t.Errorf("empty = %+v, want name only", empty)
	}
}

func TestLiveEnvironmentsLeavesOutUnlisted(t *testing.T) {
	s := memory.New(time.Now)
	testLiveSave(t, s, testLiveAnalysis("old", model.AnalysisDone, false))
	testLiveSave(t, s, testLiveAnalysis("lab", model.AnalysisDone, false))
	got, err := testLiveSetOf(s, "lab").Environments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "lab" {
		t.Errorf("Environments = %+v, want only lab", got)
	}
}

func TestLiveEnvironmentsStoreErrors(t *testing.T) {
	boom := errors.New("storage is down")
	cases := []struct {
		name string
		s    fakeLiveAnalyses
	}{
		{"LatestBaseline", fakeLiveAnalyses{baselineErr: boom}},
		{"LatestBaselineAttempt", fakeLiveAnalyses{attemptErr: boom}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.s.AnalysisStore = memory.New(time.Now)
			testLiveSave(t, c.s, testLiveAnalysis("lab", model.AnalysisDone, false))
			set := testLiveSetOf(c.s, "lab")
			if got, err := set.Environments(t.Context()); err == nil || !errors.Is(err, boom) {
				t.Fatalf("Environments = %+v, %v, want an error wrapping the store's", got, err)
			} else if !strings.Contains(err.Error(), `"lab"`) {
				t.Errorf("error %q does not name the environment", err)
			}
			h, err := api.NewHandler(api.Options{
				Analyses: c.s, Environments: set, Sources: set, Explainer: set, ExplainTimeout: time.Second,
				Log: (&testServerLog{}).logger(),
			})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			defer srv.Close()
			status, hdr, body := fakeLiveGet(t, srv.Client(), srv.URL+"/api/v1/environments")
			if status != http.StatusInternalServerError {
				t.Errorf("status %d, want 500: %s", status, body)
			}
			apitest.CheckResponse(t, "listEnvironments", status, hdr, body)
		})
	}
}

func TestLiveEnvironmentsNotFoundIsNone(t *testing.T) {
	s := fakeLiveAnalyses{
		AnalysisStore: memory.New(time.Now),
		baselineErr:   fmt.Errorf("lookup: %w", store.ErrNotFound),
		attemptErr:    fmt.Errorf("lookup: %w", store.ErrNotFound),
	}
	got, err := testLiveSetOf(s, "lab").Environments(t.Context())
	if err != nil || len(got) != 1 || got[0].Name != "lab" || got[0].Baseline != nil || got[0].LatestAttempt != nil {
		t.Errorf("Environments = %+v, %v, want lab with no refs", got, err)
	}
}

// testLiveExplained is a live set over a store holding one done analysis of
// the valid bundle, with a handler that serves it.
type testLiveExplained struct {
	set    liveSet
	bundle model.Bundle
	a      testutil.Listed
	id     model.AnalysisID
	srv    *httptest.Server
}

func testLiveExplainSetup(t *testing.T, analyzer func(core.Analyzer) core.Analyzer, rebuild func(context.Context, model.Analysis) (model.Bundle, error)) *testLiveExplained {
	t.Helper()
	real := fakeLiveAnalyzer(t, model.Limits{Endpoints: 300, Rules: 2000, PrefixesPerEndpoint: 64, PortRangesPerPair: 64, Evaluations: 5000000})
	bundle := testValidBundle(t)
	res, err := real.Analyze(t.Context(), bundle)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	a := testutil.List(t, res)
	s := memory.New(time.Now)
	id := testLiveSave(t, s, a)
	header, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{Limit: len(a.Paths)})
	if err != nil || page.More {
		t.Fatalf("Paths: More = %t, error = %v", page.More, err)
	}
	stored := testutil.List(t, header)
	stored.Paths = page.Paths
	if len(stored.Paths) == 0 {
		t.Fatal("the fixture analysis has no paths")
	}
	x := &testLiveExplained{bundle: bundle, a: stored, id: id}
	x.set = liveSet{
		environments: func() []string { return []string{"lab"} },
		rebuild:      rebuild,
		analyses:     s,
		analyzer:     analyzer(real),
	}
	h, err := api.NewHandler(api.Options{
		Analyses: s, Environments: x.set, Sources: x.set, Explainer: x.set, ExplainTimeout: 2 * time.Second,
		Log: (&testServerLog{}).logger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	x.srv = httptest.NewServer(h)
	t.Cleanup(x.srv.Close)
	return x
}

func (x *testLiveExplained) detailURL() string {
	k := x.a.Paths[0].Key
	_, ports, _ := strings.Cut(k.String(), " : ")
	q := url.Values{"source": {string(k.Source)}, "destination": {string(k.Destination)}, "ports": {ports}}
	return fmt.Sprintf("%s/api/v1/analyses/%d/paths/detail?%s", x.srv.URL, x.id, q.Encode())
}

func (x *testLiveExplained) status(t *testing.T) int {
	t.Helper()
	status, hdr, body := fakeLiveGet(t, x.srv.Client(), x.detailURL())
	apitest.CheckResponse(t, "getPathDetail", status, hdr, body)
	return status
}

func testLiveSame(core.Analyzer) func(core.Analyzer) core.Analyzer {
	return func(a core.Analyzer) core.Analyzer { return a }
}

func TestLiveExplainNotRebuildable(t *testing.T) {
	cause := fmt.Errorf("registration changed: %w", inputs.ErrNotRebuildable)
	x := testLiveExplainSetup(t, testLiveSame(nil), func(context.Context, model.Analysis) (model.Bundle, error) {
		return model.Bundle{}, cause
	})
	_, err := x.set.Explain(t.Context(), x.a.ToModel(t), x.a.Paths[0].Key)
	if !errors.Is(err, api.ErrExplainUnavailable) || !errors.Is(err, inputs.ErrNotRebuildable) || !errors.Is(err, cause) {
		t.Errorf("Explain error %v, want it to wrap ErrExplainUnavailable and the original", err)
	}
	if got := x.status(t); got != http.StatusGone {
		t.Errorf("status %d, want 410", got)
	}
}

func TestLiveExplainVersionError(t *testing.T) {
	versionErr := fmt.Errorf("core: explain: %w", core.ErrVersion)
	x := testLiveExplainSetup(t,
		func(real core.Analyzer) core.Analyzer {
			return fakeLiveExplainer{Analyzer: real, explain: func(context.Context, model.Bundle, model.PathKey) (model.PathDetail, error) {
				return model.PathDetail{}, versionErr
			}}
		},
		func(context.Context, model.Analysis) (model.Bundle, error) { return testValidBundle(t), nil })
	_, err := x.set.Explain(t.Context(), x.a.ToModel(t), x.a.Paths[0].Key)
	if !errors.Is(err, api.ErrExplainUnavailable) || !errors.Is(err, core.ErrVersion) {
		t.Errorf("Explain error %v, want it to wrap ErrExplainUnavailable and ErrVersion", err)
	}
	if got := x.status(t); got != http.StatusGone {
		t.Errorf("status %d, want 410", got)
	}
}

func TestLiveExplainOtherRebuildError(t *testing.T) {
	boom := errors.New("read store failed")
	x := testLiveExplainSetup(t, testLiveSame(nil), func(context.Context, model.Analysis) (model.Bundle, error) {
		return model.Bundle{}, boom
	})
	_, err := x.set.Explain(t.Context(), x.a.ToModel(t), x.a.Paths[0].Key)
	if !errors.Is(err, boom) || errors.Is(err, api.ErrExplainUnavailable) {
		t.Errorf("Explain error %v, want the original and not ErrExplainUnavailable", err)
	}
	if got := x.status(t); got != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", got)
	}
}

func TestLiveExplainDeadlinePassesThrough(t *testing.T) {
	x := testLiveExplainSetup(t, testLiveSame(nil), func(context.Context, model.Analysis) (model.Bundle, error) {
		return model.Bundle{}, fmt.Errorf("rebuild: %w", context.DeadlineExceeded)
	})
	_, err := x.set.Explain(t.Context(), x.a.ToModel(t), x.a.Paths[0].Key)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, api.ErrExplainUnavailable) {
		t.Errorf("Explain error %v, want DeadlineExceeded and not ErrExplainUnavailable", err)
	}
	if got := x.status(t); got != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", got)
	}
}

func TestLiveExplainAnalyzerErrorUnchanged(t *testing.T) {
	boom := errors.New("explain failed")
	x := testLiveExplainSetup(t,
		func(real core.Analyzer) core.Analyzer {
			return fakeLiveExplainer{Analyzer: real, explain: func(context.Context, model.Bundle, model.PathKey) (model.PathDetail, error) {
				return model.PathDetail{}, boom
			}}
		},
		func(context.Context, model.Analysis) (model.Bundle, error) { return testValidBundle(t), nil })
	_, err := x.set.Explain(t.Context(), x.a.ToModel(t), x.a.Paths[0].Key)
	if !errors.Is(err, boom) || errors.Is(err, api.ErrExplainUnavailable) {
		t.Errorf("Explain error %v, want the original and not ErrExplainUnavailable", err)
	}
}

func TestLiveExplainSuccess(t *testing.T) {
	var rebuilt []model.Analysis
	var x *testLiveExplained
	x = testLiveExplainSetup(t, testLiveSame(nil), func(_ context.Context, a model.Analysis) (model.Bundle, error) {
		rebuilt = append(rebuilt, a)
		return x.bundle, nil
	})
	key := x.a.Paths[0].Key
	want, err := x.set.analyzer.Explain(t.Context(), x.bundle, key)
	if err != nil {
		t.Fatalf("analyzer.Explain: %v", err)
	}
	got, err := x.set.Explain(t.Context(), x.a.ToModel(t), key)
	if err != nil {
		t.Fatalf("Explain: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("detail %+v, want %+v", got, want)
	}
	if len(rebuilt) != 1 || rebuilt[0].ID != x.a.ID {
		t.Errorf("rebuild called with %d analyses, want the one explained", len(rebuilt))
	}
	status, hdr, body := fakeLiveGet(t, x.srv.Client(), x.detailURL())
	apitest.CheckResponse(t, "getPathDetail", status, hdr, body)
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, body)
	}
	var detail model.PathDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Key != key || detail.Verdict != want.Verdict {
		t.Errorf("HTTP detail %s %s, want %s %s", detail.Key, detail.Verdict, key, want.Verdict)
	}
}

func TestLiveEnvironmentsContextErrors(t *testing.T) {
	for _, cerr := range []error{context.Canceled, context.DeadlineExceeded, fmt.Errorf("read: %w", context.Canceled)} {
		cases := []struct {
			name string
			s    fakeLiveAnalyses
		}{
			{"LatestBaseline", fakeLiveAnalyses{baselineErr: cerr}},
			{"LatestBaselineAttempt", fakeLiveAnalyses{attemptErr: cerr}},
		}
		for _, c := range cases {
			t.Run(c.name+" "+cerr.Error(), func(t *testing.T) {
				c.s.AnalysisStore = memory.New(time.Now)
				got, err := testLiveSetOf(c.s, "lab").Environments(t.Context())
				if err == nil || !errors.Is(err, cerr) {
					t.Errorf("Environments = %+v, %v, want an error wrapping %v", got, err, cerr)
				}
			})
		}
	}
}

func TestLiveExplainAnalyzerDeadlinePassesThrough(t *testing.T) {
	x := testLiveExplainSetup(t,
		func(real core.Analyzer) core.Analyzer {
			return fakeLiveExplainer{Analyzer: real, explain: func(context.Context, model.Bundle, model.PathKey) (model.PathDetail, error) {
				return model.PathDetail{}, fmt.Errorf("explain: %w", context.DeadlineExceeded)
			}}
		},
		func(context.Context, model.Analysis) (model.Bundle, error) { return testValidBundle(t), nil })
	_, err := x.set.Explain(t.Context(), x.a.ToModel(t), x.a.Paths[0].Key)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, api.ErrExplainUnavailable) {
		t.Errorf("Explain error %v, want DeadlineExceeded and not ErrExplainUnavailable", err)
	}
	if got := x.status(t); got != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", got)
	}
}
