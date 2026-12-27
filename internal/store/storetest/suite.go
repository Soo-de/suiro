package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

type opener = func(t *testing.T) store.AnalysisStore

// TestAnalysisStore checks the behaviour every store.AnalysisStore shares.
// open must return a new, empty store; it is called for each subtest.
func TestAnalysisStore(t *testing.T, open func(t *testing.T) store.AnalysisStore) {
	t.Helper()
	t.Run("save and read", func(t *testing.T) { testSaveAndRead(t, open) })
	t.Run("no shared memory", func(t *testing.T) { testCopies(t, open) })
	t.Run("canceled context", func(t *testing.T) { testCanceled(t, open) })
	t.Run("latest baseline", func(t *testing.T) { testLatestBaseline(t, open) })
	t.Run("latest pull request", func(t *testing.T) { testLatestPullRequest(t, open) })
	t.Run("pages", func(t *testing.T) { testPages(t, open) })
	t.Run("filters", func(t *testing.T) { testFilters(t, open) })
	t.Run("concurrency", func(t *testing.T) { testConcurrency(t, open) })
	t.Run("gaps", func(t *testing.T) { testGaps(t, open) })
	t.Run("list", func(t *testing.T) { testList(t, open) })
	t.Run("events are not read", func(t *testing.T) { testEventsAreNotRead(t, open) })
}

func save(t *testing.T, s store.AnalysisStore, a testutil.Listed) model.AnalysisID {
	t.Helper()
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	return id
}

func read(t *testing.T, s store.AnalysisStore, id model.AnalysisID) model.Analysis {
	t.Helper()
	a, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", id, err)
	}
	return a
}

func encode(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Errorf("encode: %v", err)
	}
	return string(data)
}

// allPaths reads every path of analysis id, page by page; nil when it has none.
func allPaths(t *testing.T, s store.AnalysisStore, id model.AnalysisID) []model.Path {
	t.Helper()
	var paths []model.Path
	p := store.Page{Limit: 4}
	for {
		page, err := s.Paths(t.Context(), id, store.PathFilter{}, p)
		if err != nil {
			t.Errorf("Paths(%d): %v", id, err)
			return paths
		}
		paths = append(paths, page.Paths...)
		if !page.More || len(page.Paths) == 0 {
			if page.More {
				t.Errorf("Paths(%d): an empty page with More", id)
			}
			return paths
		}
		p.After = page.Paths[len(page.Paths)-1].Key
	}
}

// storedChanges reads the changes of analysis id out of its path set.
func storedChanges(t *testing.T, s store.AnalysisStore, id model.AnalysisID) []model.Change {
	t.Helper()
	set, err := s.PathSet(t.Context(), id)
	if err != nil {
		t.Errorf("PathSet(%d): %v", id, err)
		return nil
	}
	_, changes, err := pathset.Unpack(set)
	if err != nil {
		t.Errorf("Unpack of %d: %v", id, err)
	}
	return changes
}

// wantStored checks that got, an analysis read from s, is saved as stored
// under id: without its paths, which s.Paths gives, and its changes, which
// s.PathSet gives.
func wantStored(t *testing.T, s store.AnalysisStore, read model.Analysis, saved testutil.Listed, id model.AnalysisID) {
	t.Helper()
	got := testutil.List(t, read)
	if got.Paths != nil {
		t.Errorf("read analysis has %d paths, want nil", len(got.Paths))
	}
	if got.Changes != nil {
		t.Errorf("read analysis has %d changes, want nil", len(got.Changes))
	}
	got.Paths, got.Changes = allPaths(t, s, id), storedChanges(t, s, id)
	if len(got.Paths) == 0 && len(saved.Paths) == 0 {
		got.Paths = saved.Paths
	}
	if got.CreatedAt.IsZero() {
		t.Error("createdAt is zero")
	}
	saved.ID, saved.CreatedAt = id, got.CreatedAt
	if g, w := encode(t, got), encode(t, saved); g != w {
		t.Errorf("stored analysis:\ngot  %s\nwant %s", g, w)
	}
}

func wantNotFound(t *testing.T, call string, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("%s: error = %v, want store.ErrNotFound", call, err)
	}
}

func testSaveAndRead(t *testing.T, open opener) {
	t.Run("round trip", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Lab())
		if id < 1 {
			t.Errorf("ID = %d, want at least 1", id)
		}
		wantStored(t, s, read(t, s, id), Lab(), id)
	})
	t.Run("failed analysis round trip", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Failed())
		wantStored(t, s, read(t, s, id), Failed(), id)
	})
	t.Run("changes round trip", func(t *testing.T) {
		s := open(t)
		a := Lab()
		// One change beside paths, and one of a source that has none.
		gone := a.Paths[0].Key
		gone.Source = "k8s:apps/Deployment/zz/gone"
		a.Changes = []model.Change{
			{Key: a.Paths[1].Key, Before: model.Deny, After: model.Allow},
			{Key: gone, Before: model.Allow},
		}
		id := save(t, s, a)
		wantStored(t, s, read(t, s, id), a, id)
	})
	t.Run("IDs increase", func(t *testing.T) {
		s := open(t)
		last := save(t, s, Lab())
		for range 3 {
			id := save(t, s, Lab())
			if id <= last {
				t.Errorf("ID %d after %d, want a larger one", id, last)
			}
			last = id
		}
	})
	t.Run("createdAt", func(t *testing.T) {
		s := open(t)
		var last time.Time
		for range 3 {
			before := time.Now().Truncate(time.Microsecond)
			id := save(t, s, Lab())
			after := time.Now().Round(0)
			created := read(t, s, id).CreatedAt
			if created.Location() != time.UTC {
				t.Errorf("createdAt location = %v, want UTC", created.Location())
			}
			if created.Before(before) || created.After(after) {
				t.Errorf("createdAt = %v, want between %v and %v", created, before, after)
			}
			if created.Before(last) {
				t.Errorf("createdAt = %v is before the earlier save's %v", created, last)
			}
			last = created
		}
	})
	t.Run("caller's ID and createdAt are ignored", func(t *testing.T) {
		s := open(t)
		const mine = model.AnalysisID(1 << 40)
		old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		a := Lab()
		a.ID, a.CreatedAt = mine, old
		id := save(t, s, a)
		if id == mine {
			t.Errorf("ID = %d, the caller's", id)
		}
		got := read(t, s, id)
		if got.CreatedAt.Equal(old) {
			t.Errorf("createdAt = %v, the caller's", got.CreatedAt)
		}
		wantStored(t, s, got, Lab(), id)
		_, err := s.Analysis(t.Context(), mine)
		wantNotFound(t, "Analysis(1<<40)", err)
	})
	t.Run("unknown ID", func(t *testing.T) {
		s := open(t)
		_, err := s.Analysis(t.Context(), 1)
		wantNotFound(t, "Analysis(1) on an empty store", err)
		last := save(t, s, Lab())
		for _, id := range []model.AnalysisID{0, -1, last + 1000} {
			_, err := s.Analysis(t.Context(), id)
			wantNotFound(t, "Analysis", err)
			_, err = s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
			wantNotFound(t, "Paths", err)
			_, err = s.PathSet(t.Context(), id)
			wantNotFound(t, "PathSet", err)
		}
	})
	t.Run("invalid analysis", func(t *testing.T) {
		s := open(t)
		_, err := s.SaveAnalysis(t.Context(), sourcesOutOfOrder().ToModel(t))
		if err == nil || errors.Is(err, store.ErrNotFound) {
			t.Errorf("SaveAnalysis of sources out of order: error = %v, want one that is not ErrNotFound", err)
		}
		_, err = s.LatestBaseline(t.Context(), "lab")
		wantNotFound(t, "LatestBaseline after a rejected save", err)
	})
}

// copySample is a pull request analysis that holds a pointer, a map, slices
// and nested slices, so that a shallow copy shows.
func copySample() testutil.Listed {
	a := pullRequest("lab", exampleRepo, 7, model.AnalysisDone)
	a.Profile.NamespaceLabels = map[string]map[string]string{"shop": {"team": "shop"}}
	a.Problems = []model.Problem{{
		Reason: model.ReasonAnalysisTimeout, Subject: "lab", Origin: &model.Origin{Source: "s", File: "f.yaml"},
	}}
	return a
}

// scribble changes a in place, through every kind of reference its header and its
// listed paths hold.
func scribble(a testutil.Listed) {
	a.PullRequest.Number = 99
	a.Profile.NamespaceLabels["shop"]["team"] = "changed"
	a.Problems[0].Origin.File = "changed.yaml"
	a.Endpoints[1].Name = "changed"
	a.Endpoints[3].Classes[1].NodeGroup = "changed"
	a.Endpoints[1].Classes[0].Addresses[0] = netip.MustParsePrefix("192.0.2.0/24")
	a.Paths[0].Verdict = model.Allow
	a.Paths[5].Reasons[0] = model.ReasonAnalysisTimeout
}

func testCopies(t *testing.T, open opener) {
	t.Run("the saved value", func(t *testing.T) {
		s := open(t)
		// The header of saved shares its memory with a, and its packed rows are
		// its own.
		a := copySample()
		saved := a.ToModel(t)
		id, err := s.SaveAnalysis(t.Context(), saved)
		if err != nil {
			t.Fatalf("SaveAnalysis: %v", err)
		}
		scribble(a)
		ScribbleSet(saved.Paths)
		wantStored(t, s, read(t, s, id), copySample(), id)
	})

	reads := map[string]func(context.Context, store.AnalysisStore, model.AnalysisID) (model.Analysis, error){
		"Analysis": func(ctx context.Context, s store.AnalysisStore, id model.AnalysisID) (model.Analysis, error) {
			return s.Analysis(ctx, id)
		},
		"LatestPullRequest": func(ctx context.Context, s store.AnalysisStore, _ model.AnalysisID) (model.Analysis, error) {
			return s.LatestPullRequest(ctx, "lab", exampleRepo, 7)
		},
	}
	for name, get := range reads {
		t.Run("the result of "+name, func(t *testing.T) {
			s := open(t)
			id := save(t, s, copySample())
			res, err := get(t.Context(), s, id)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got := testutil.List(t, res)
			got.Paths = allPaths(t, s, id)
			scribble(got)
			wantStored(t, s, read(t, s, id), copySample(), id)
		})
	}

	t.Run("the result of LatestBaseline", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Lab())
		res, err := s.LatestBaseline(t.Context(), "lab")
		if err != nil {
			t.Fatalf("LatestBaseline: %v", err)
		}
		got := testutil.List(t, res)
		got.Endpoints[1].Name = "changed"
		got.Paths = allPaths(t, s, id)
		got.Paths[5].Reasons[0] = model.ReasonAnalysisTimeout
		wantStored(t, s, read(t, s, id), Lab(), id)
	})
	t.Run("the result of Paths", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Lab())
		page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{Limit: 100})
		if err != nil || len(page.Paths) != 9 {
			t.Fatalf("Paths = %d paths, %v; want 9", len(page.Paths), err)
		}
		page.Paths[0].Verdict = model.Allow
		page.Paths[5].Reasons[0] = model.ReasonAnalysisTimeout
		wantStored(t, s, read(t, s, id), Lab(), id)
		again, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{Limit: 100})
		if err != nil {
			t.Fatalf("Paths: %v", err)
		}
		wantPaths(t, again.Paths, Lab().Paths)
	})
	t.Run("the result of PathSet", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Lab())
		set, err := s.PathSet(t.Context(), id)
		if err != nil {
			t.Fatalf("PathSet: %v", err)
		}
		ScribbleSet(set)
		wantStored(t, s, read(t, s, id), Lab(), id)
	})
}

func testCanceled(t *testing.T, open opener) {
	canceled := func(t *testing.T) context.Context {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		return ctx
	}
	wantCanceled := func(t *testing.T, call string, err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error = %v, want context.Canceled", call, err)
		}
	}

	t.Run("every method", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Lab())
		save(t, s, pullRequest("lab", exampleRepo, 7, model.AnalysisDone))
		ctx := canceled(t)
		_, err := s.SaveAnalysis(ctx, Lab().ToModel(t))
		wantCanceled(t, "SaveAnalysis", err)
		_, err = s.Analysis(ctx, id)
		wantCanceled(t, "Analysis", err)
		_, err = s.LatestBaseline(ctx, "lab")
		wantCanceled(t, "LatestBaseline", err)
		_, err = s.LatestPullRequest(ctx, "lab", exampleRepo, 7)
		wantCanceled(t, "LatestPullRequest", err)
		_, err = s.Paths(ctx, id, store.PathFilter{}, store.Page{})
		wantCanceled(t, "Paths", err)
		_, err = s.PathSet(ctx, id)
		wantCanceled(t, "PathSet", err)
		_, err = s.Analyses(ctx, store.AnalysisFilter{}, 0, 0)
		wantCanceled(t, "Analyses", err)
		wantCanceled(t, "SaveSourceStates", s.SaveSourceStates(ctx, "lab", sourceStates()))
		wantCanceled(t, "SaveSourceStates of none", s.SaveSourceStates(ctx, "lab", nil))
	})
	t.Run("a canceled save stores nothing", func(t *testing.T) {
		s := open(t)
		_, err := s.SaveAnalysis(canceled(t), Lab().ToModel(t))
		wantCanceled(t, "SaveAnalysis", err)
		_, err = s.LatestBaseline(t.Context(), "lab")
		wantNotFound(t, "LatestBaseline", err)
	})
}

func sourceStates() []store.SourceStatus {
	return []store.SourceStatus{{Source: "shop/a", State: model.SourceConnected,
		Cause: model.Cause{Kind: model.CauseCollector, Subject: "shop/a"}}}
}

// Source states and a Transition are for the events: saving them succeeds and
// no read gives the Transition back.
func testEventsAreNotRead(t *testing.T, open opener) {
	s := open(t)
	for _, states := range [][]store.SourceStatus{sourceStates(), sourceStates(), nil} {
		if err := s.SaveSourceStates(t.Context(), "lab", states); err != nil {
			t.Errorf("SaveSourceStates: %v", err)
		}
	}
	a := Lab()
	a.Transition = &model.Transition{Incomparable: true, Causes: []model.Cause{{Kind: model.CauseUnknown}}}
	id := save(t, s, a)
	if got := read(t, s, id); got.Transition != nil {
		t.Errorf("Analysis gives a Transition: %+v", got.Transition)
	}
	latest, err := s.LatestBaseline(t.Context(), "lab")
	if err != nil || latest.Transition != nil {
		t.Errorf("LatestBaseline: Transition %+v, %v", latest.Transition, err)
	}
}

const exampleRepo = "https://github.com/example/shop"

// baseline is Lab in environment with status; tool tells saved values apart.
func baseline(environment, tool string, status model.AnalysisStatus) testutil.Listed {
	a := Lab()
	if status == model.AnalysisFailed || status == model.AnalysisNoPreview {
		a = Failed()
	}
	a.Environment, a.ToolVersion, a.Status = environment, tool, status
	return a
}

// pullRequest is an analysis of one pull request with status.
func pullRequest(environment, repoURL string, number int, status model.AnalysisStatus) testutil.Listed {
	a := baseline(environment, "test", status)
	a.Kind = model.AnalysisPullRequest
	a.PullRequest = &model.PullRequest{
		RepoURL: repoURL, Number: number, HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main",
	}
	return a
}

func testLatestBaseline(t *testing.T, open opener) {
	t.Run("empty store", func(t *testing.T) {
		_, err := open(t).LatestBaseline(t.Context(), "lab")
		wantNotFound(t, "LatestBaseline", err)
	})
	t.Run("newest done or partial baseline of the environment", func(t *testing.T) {
		s := open(t)
		save(t, s, baseline("lab", "A", model.AnalysisDone))
		b := baseline("lab", "B", model.AnalysisPartial)
		bID := save(t, s, b)
		save(t, s, baseline("lab", "C", model.AnalysisFailed))
		d := baseline("staging", "D", model.AnalysisDone)
		dID := save(t, s, d)
		save(t, s, pullRequest("lab", exampleRepo, 7, model.AnalysisDone))

		got, err := s.LatestBaseline(t.Context(), "lab")
		if err != nil {
			t.Fatalf("LatestBaseline(lab): %v", err)
		}
		wantStored(t, s, got, b, bID)
		got, err = s.LatestBaseline(t.Context(), "staging")
		if err != nil {
			t.Fatalf("LatestBaseline(staging): %v", err)
		}
		wantStored(t, s, got, d, dID)
		_, err = s.LatestBaseline(t.Context(), "prod")
		wantNotFound(t, "LatestBaseline(prod)", err)
	})
	t.Run("failed, no_preview and pull request analyses are none", func(t *testing.T) {
		s := open(t)
		save(t, s, baseline("lab", "failed", model.AnalysisFailed))
		save(t, s, baseline("lab", "no preview", model.AnalysisNoPreview))
		save(t, s, pullRequest("lab", exampleRepo, 7, model.AnalysisDone))
		_, err := s.LatestBaseline(t.Context(), "lab")
		wantNotFound(t, "LatestBaseline", err)
	})
}

func testLatestPullRequest(t *testing.T, open opener) {
	t.Run("newest of the pull request, whatever its status", func(t *testing.T) {
		s := open(t)
		saved := []testutil.Listed{
			pullRequest("lab", exampleRepo, 7, model.AnalysisDone),
			pullRequest("lab", exampleRepo, 7, model.AnalysisFailed),
			pullRequest("lab", exampleRepo, 8, model.AnalysisDone),
			pullRequest("staging", exampleRepo, 7, model.AnalysisDone),
		}
		ids := make([]model.AnalysisID, len(saved))
		for i, a := range saved {
			ids[i] = save(t, s, a)
		}
		save(t, s, Lab())

		for _, c := range []struct {
			environment string
			number      int
			want        int
		}{{"lab", 7, 1}, {"lab", 8, 2}, {"staging", 7, 3}} {
			got, err := s.LatestPullRequest(t.Context(), c.environment, exampleRepo, c.number)
			if err != nil {
				t.Fatalf("LatestPullRequest(%s, %d): %v", c.environment, c.number, err)
			}
			wantStored(t, s, got, saved[c.want], ids[c.want])
		}
		_, err := s.LatestPullRequest(t.Context(), "lab", "https://github.com/example/other", 7)
		wantNotFound(t, "LatestPullRequest of another repository", err)
		_, err = s.LatestPullRequest(t.Context(), "lab", exampleRepo, 9)
		wantNotFound(t, "LatestPullRequest of another number", err)
		_, err = s.LatestPullRequest(t.Context(), "prod", exampleRepo, 7)
		wantNotFound(t, "LatestPullRequest of another environment", err)
	})
	t.Run("empty store", func(t *testing.T) {
		_, err := open(t).LatestPullRequest(t.Context(), "lab", exampleRepo, 7)
		wantNotFound(t, "LatestPullRequest", err)
	})
}

// labPaths returns Lab's paths with the given numbers, P1 being 1.
func labPaths(numbers ...int) []model.Path {
	all := Lab().Paths
	out := make([]model.Path, len(numbers))
	for i, n := range numbers {
		out[i] = all[n-1]
	}
	return out
}

// wantPage reads one page and checks its paths, by number, and More.
func wantPage(t *testing.T, s store.AnalysisStore, id model.AnalysisID, f store.PathFilter, p store.Page,
	more bool, numbers ...int,
) {
	t.Helper()
	page, err := s.Paths(t.Context(), id, f, p)
	if err != nil {
		t.Fatalf("Paths: %v", err)
	}
	wantPaths(t, page.Paths, labPaths(numbers...))
	if page.More != more {
		t.Errorf("More = %t, want %t", page.More, more)
	}
}

// wantPaths compares as JSON, and takes a nil list for an empty one.
func wantPaths(t *testing.T, got, want []model.Path) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if g, w := encode(t, got), encode(t, want); g != w {
		t.Errorf("paths:\ngot  %s\nwant %s", g, w)
	}
}

func testPages(t *testing.T, open opener) {
	saved := func(t *testing.T) (store.AnalysisStore, model.AnalysisID) {
		t.Helper()
		s := open(t)
		return s, save(t, s, Lab())
	}
	after := func(number, limit int) store.Page {
		return store.Page{After: labPaths(number)[0].Key, Limit: limit}
	}
	none := store.PathFilter{}

	t.Run("unknown ID", func(t *testing.T) {
		_, err := open(t).Paths(t.Context(), 1, none, store.Page{})
		wantNotFound(t, "Paths", err)
	})
	t.Run("failed analysis", func(t *testing.T) {
		s := open(t)
		id := save(t, s, Failed())
		wantPage(t, s, id, none, store.Page{}, false)
	})
	t.Run("default limit", func(t *testing.T) {
		s, id := saved(t)
		page, err := s.Paths(t.Context(), id, none, store.Page{})
		if err != nil {
			t.Fatalf("Paths: %v", err)
		}
		n, all := len(page.Paths), Lab().Paths
		if n == 0 || n > len(all) {
			t.Fatalf("%d paths, want 1 to %d", n, len(all))
		}
		wantPaths(t, page.Paths, all[:n])
		if page.More != (n < len(all)) {
			t.Errorf("More = %t with %d of %d paths", page.More, n, len(all))
		}
	})
	t.Run("limit holds every path", func(t *testing.T) {
		s, id := saved(t)
		for _, limit := range []int{9, 10, 1000} {
			wantPage(t, s, id, none, store.Page{Limit: limit}, false, 1, 2, 3, 4, 5, 6, 7, 8, 9)
		}
	})
	t.Run("negative limit", func(t *testing.T) {
		s, id := saved(t)
		_, err := s.Paths(t.Context(), id, none, store.Page{Limit: -1})
		if err == nil || errors.Is(err, store.ErrNotFound) {
			t.Errorf("error = %v, want one that is not ErrNotFound", err)
		}
	})
	t.Run("page by page", func(t *testing.T) {
		s, id := saved(t)
		wantPage(t, s, id, none, store.Page{Limit: 4}, true, 1, 2, 3, 4)
		wantPage(t, s, id, none, after(4, 4), true, 5, 6, 7, 8)
		wantPage(t, s, id, none, after(8, 4), false, 9)
		wantPage(t, s, id, none, after(9, 4), false)
	})
	t.Run("after a key that is no path", func(t *testing.T) {
		s, id := saved(t)
		p := store.Page{After: key(LabAPI, LabDB, tcp(6000)), Limit: 100}
		wantPage(t, s, id, none, p, false, 6, 7, 8, 9)
	})
	t.Run("after a path the filter drops", func(t *testing.T) {
		s, id := saved(t)
		f := store.PathFilter{Verdicts: []model.Verdict{model.PlacementDependent}}
		wantPage(t, s, id, f, after(2, 1), true, 7)
		wantPage(t, s, id, f, after(7, 1), false, 8)
	})
}

type filterCase struct {
	name   string
	filter store.PathFilter
	want   []int
}

func filterCases() []filterCase {
	ports := func(p model.Protocol, from, to uint16) *model.PortRange {
		return &model.PortRange{Protocol: p, From: from, To: to}
	}
	all := []int{1, 2, 3, 4, 5, 6, 7, 8, 9}
	type f = store.PathFilter
	const tcpP, udpP = model.ProtocolTCP, model.ProtocolUDP
	return []filterCase{
		{"none", f{}, all},
		{"namespace data", f{Namespaces: []string{"data"}}, []int{1, 3, 5, 6, 8}},
		{"namespace shop", f{Namespaces: []string{"shop"}}, []int{2, 3, 4, 5, 6, 7, 8, 9}},
		{"namespace ops", f{Namespaces: []string{"ops"}}, nil},
		{"namespaces data and shop", f{Namespaces: []string{"data", "shop"}}, all},
		{"node group b", f{NodeGroups: []string{"b"}}, []int{2, 7, 8, 9}},
		{"node group a", f{NodeGroups: []string{"a"}}, all},
		{"node group c", f{NodeGroups: []string{"c"}}, nil},
		{"endpoint api", f{Endpoint: LabAPI}, []int{3, 4, 5, 6, 7, 9}},
		{"endpoint internet", f{Endpoint: model.EndpointInternet}, []int{1, 2, 4}},
		{"source api", f{Source: LabAPI}, []int{4, 5, 6, 7}},
		{"destination db", f{Destination: LabDB}, []int{1, 5, 6, 8}},
		{"ports tcp 5432", f{Ports: ports(tcpP, 5432, 5432)}, []int{1, 5, 8}},
		{"ports tcp 8000-8443", f{Ports: ports(tcpP, 8000, 8443)}, []int{2, 3, 7}},
		{"ports tcp 32767", f{Ports: ports(tcpP, 32767, 32767)}, []int{9}},
		{"ports tcp 32768", f{Ports: ports(tcpP, 32768, 32768)}, nil},
		{"ports udp all", f{Ports: ports(udpP, 0, 65535)}, []int{6}},
		{"ports all protocols 53", f{Ports: ports(model.ProtocolAll, 53, 53)}, []int{6}},
		{"verdict placement", f{Verdicts: []model.Verdict{model.PlacementDependent}}, []int{7, 8}},
		{"verdicts deny and unknown", f{Verdicts: []model.Verdict{model.Deny, model.Unknown}}, []int{1, 3, 6}},
		{"namespace, verdict and ports", f{
			Namespaces: []string{"shop"}, Verdicts: []model.Verdict{model.Allow}, Ports: ports(tcpP, 8080, 8080),
		}, []int{2}},
		{"source, destination and ports", f{
			Source: LabWeb, Destination: LabDB, Ports: ports(tcpP, 5432, 5432),
		}, []int{8}},
		{"endpoint and source", f{Endpoint: LabWeb, Source: LabAPI}, []int{7}},
		{"source and namespace", f{Source: model.EndpointInternet, Namespaces: []string{"data"}}, []int{1}},
		{"source namespace data", f{SourceNamespaces: []string{"data"}}, []int{3}},
		{"source namespace shop", f{SourceNamespaces: []string{"shop"}}, []int{4, 5, 6, 7, 8, 9}},
		{"source namespace ops", f{SourceNamespaces: []string{"ops"}}, nil},
		{"source namespaces data and shop", f{SourceNamespaces: []string{"data", "shop"}}, []int{3, 4, 5, 6, 7, 8, 9}},
		{"source namespace repeated", f{SourceNamespaces: []string{"shop", "shop"}}, []int{4, 5, 6, 7, 8, 9}},
		{"destination namespace data", f{DestinationNamespaces: []string{"data"}}, []int{1, 5, 6, 8}},
		{"destination namespace shop", f{DestinationNamespaces: []string{"shop"}}, []int{2, 3, 7, 9}},
		{"destination namespace ops", f{DestinationNamespaces: []string{"ops"}}, nil},
		{"destination namespaces data and shop", f{DestinationNamespaces: []string{"data", "shop"}}, []int{1, 2, 3, 5, 6, 7, 8, 9}},
		{"destination namespace repeated", f{DestinationNamespaces: []string{"data", "data"}}, []int{1, 5, 6, 8}},
		{"shop to data", f{SourceNamespaces: []string{"shop"}, DestinationNamespaces: []string{"data"}}, []int{5, 6, 8}},
		{"data to shop", f{SourceNamespaces: []string{"data"}, DestinationNamespaces: []string{"shop"}}, []int{3}},
		{"shop to shop", f{SourceNamespaces: []string{"shop"}, DestinationNamespaces: []string{"shop"}}, []int{7, 9}},
		{"data to data", f{SourceNamespaces: []string{"data"}, DestinationNamespaces: []string{"data"}}, nil},
		{"shop to data and shop", f{
			SourceNamespaces: []string{"shop"}, DestinationNamespaces: []string{"data", "shop"},
		}, []int{5, 6, 7, 8, 9}},
		{"source shop and namespace data", f{
			SourceNamespaces: []string{"shop"}, Namespaces: []string{"data"},
		}, []int{5, 6, 8}},
		{"shop to data and verdict", f{
			SourceNamespaces: []string{"shop"}, DestinationNamespaces: []string{"data"},
			Verdicts: []model.Verdict{model.PlacementDependent},
		}, []int{8}},
		{"source shop and verdict allow", f{
			SourceNamespaces: []string{"shop"}, Verdicts: []model.Verdict{model.Allow},
		}, []int{4, 5, 9}},
		{"shop to data and ports", f{
			SourceNamespaces: []string{"shop"}, DestinationNamespaces: []string{"data"}, Ports: ports(tcpP, 5432, 5432),
		}, []int{5, 8}},
		{"destination shop and endpoint web", f{DestinationNamespaces: []string{"shop"}, Endpoint: LabWeb}, []int{2, 7, 9}},
		{"source shop and source api and destination data", f{
			SourceNamespaces: []string{"shop"}, Source: LabAPI, DestinationNamespaces: []string{"data"},
		}, []int{5, 6}},
		{"source data and source api", f{SourceNamespaces: []string{"data"}, Source: LabAPI}, nil},
	}
}

func testFilters(t *testing.T, open opener) {
	for _, c := range filterCases() {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			id := save(t, s, Lab())
			wantPage(t, s, id, c.filter, store.Page{Limit: 100}, false, c.want...)
			for limit := 1; limit <= 10; limit++ {
				wantChain(t, s, id, c.filter, limit, labPaths(c.want...))
			}
		})
	}
}

// wantChain reads page after page of limit paths and checks that together
// they give want, with More false on the last page only.
func wantChain(t *testing.T, s store.AnalysisStore, id model.AnalysisID, f store.PathFilter, limit int,
	want []model.Path,
) {
	t.Helper()
	var got []model.Path
	p := store.Page{Limit: limit}
	for {
		page, err := s.Paths(t.Context(), id, f, p)
		if err != nil {
			t.Fatalf("limit %d: Paths: %v", limit, err)
		}
		if len(page.Paths) > limit {
			t.Fatalf("limit %d: a page of %d paths", limit, len(page.Paths))
		}
		got = append(got, page.Paths...)
		if page.More != (len(got) < len(want)) {
			t.Fatalf("limit %d: More = %t after %d of %d paths", limit, page.More, len(got), len(want))
		}
		if !page.More {
			break
		}
		// An empty page that promises more would never end the chain.
		if len(page.Paths) == 0 {
			t.Fatalf("limit %d: an empty page with More", limit)
		}
		p.After = page.Paths[len(page.Paths)-1].Key
	}
	wantPaths(t, got, want)
}

func testConcurrency(t *testing.T, open opener) {
	const writers = 16
	s := open(t)
	ctx := t.Context()
	ids := make([]model.AnalysisID, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Go(func() {
			<-start
			id, err := s.SaveAnalysis(ctx, Lab().ToModel(t))
			if err != nil {
				t.Errorf("SaveAnalysis: %v", err)
				return
			}
			ids[i] = id
			got, err := s.Analysis(ctx, id)
			if err != nil {
				t.Errorf("Analysis(%d): %v", id, err)
				return
			}
			wantStored(t, s, got, Lab(), id)
			page, err := s.Paths(ctx, id, store.PathFilter{}, store.Page{Limit: 100})
			if err != nil {
				t.Errorf("Paths(%d): %v", id, err)
				return
			}
			wantPaths(t, page.Paths, Lab().Paths)
			if page.More {
				t.Errorf("Paths(%d): More = true", id)
			}
		})
	}
	close(start)
	wg.Wait()

	seen := make(map[model.AnalysisID]bool, writers)
	for _, id := range ids {
		seen[id] = true
	}
	if len(seen) != writers {
		t.Errorf("IDs = %v, want %d distinct", ids, writers)
	}
}
