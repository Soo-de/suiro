package storetest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testOtherRepo = "https://github.com/example/other"

// testList holds the cases of AnalysisStore.Analyses.
func testList(t *testing.T, open opener) {
	t.Run("nothing to list", func(t *testing.T) { testListNothing(t, open) })
	t.Run("newest first and filters", func(t *testing.T) { testListFilters(t, open) })
	t.Run("pages", func(t *testing.T) { testListPages(t, open) })
	t.Run("a save between pages", func(t *testing.T) { testListSaveBetweenPages(t, open) })
	t.Run("default limit", func(t *testing.T) { testListDefaultLimit(t, open) })
	t.Run("records", func(t *testing.T) { testListRecords(t, open) })
	t.Run("strings of any bytes", func(t *testing.T) { testListBytes(t, open) })
	t.Run("refused saves", func(t *testing.T) { testListRefused(t, open) })
	t.Run("no shared memory", func(t *testing.T) { testListCopies(t, open) })
	t.Run("concurrency", func(t *testing.T) { testListConcurrency(t, open) })
}

func testListOf(t *testing.T, s store.AnalysisStore, f store.AnalysisFilter, before model.AnalysisID,
	limit int,
) store.AnalysisPage {
	t.Helper()
	page, err := s.Analyses(t.Context(), f, before, limit)
	if err != nil {
		// %#v quotes the strings, which may hold any byte.
		t.Fatalf("Analyses(%#v, %d, %d): %v", f, before, limit, err)
	}
	return page
}

func testListIDs(records []store.AnalysisRecord) []model.AnalysisID {
	ids := make([]model.AnalysisID, len(records))
	for i, r := range records {
		ids[i] = r.ID
	}
	return ids
}

func wantListPage(t *testing.T, page store.AnalysisPage, more bool, ids ...model.AnalysisID) {
	t.Helper()
	if got := testListIDs(page.Records); !slices.Equal(got, ids) {
		t.Errorf("IDs = %v, want %v", got, ids)
	}
	if page.More != more {
		t.Errorf("More = %t, want %t", page.More, more)
	}
}

func testListNothing(t *testing.T, open opener) {
	s := open(t)
	wantListPage(t, testListOf(t, s, store.AnalysisFilter{}, 0, 0), false)
	wantListPage(t, testListOf(t, s, store.AnalysisFilter{Environment: "lab"}, 0, 1), false)
	for _, limit := range []int{-1, -200} {
		_, err := s.Analyses(t.Context(), store.AnalysisFilter{}, 0, limit)
		if err == nil || errors.Is(err, store.ErrNotFound) {
			t.Errorf("limit %d: error = %v, want one that is not ErrNotFound", limit, err)
		}
	}
	wantCanceled := func(call string) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := s.Analyses(ctx, store.AnalysisFilter{}, 0, 0)
		if !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: error = %v, want context.Canceled", call, err)
		}
	}
	wantCanceled("canceled, empty store")

	id := save(t, s, Lab())
	wantCanceled("canceled, one analysis")
	if _, err := s.Analyses(t.Context(), store.AnalysisFilter{}, 0, -1); err == nil {
		t.Error("limit -1 with one analysis: no error")
	}
	wantListPage(t, testListOf(t, s, store.AnalysisFilter{Environment: "prod"}, 0, 0), false)
	wantListPage(t, testListOf(t, s, store.AnalysisFilter{}, id, 0), false)
}

// testListSamples are analyses that differ in every field a filter reads.
func testListSamples() []testutil.Listed {
	nameless := baseline("lab", "test", model.AnalysisDone)
	nameless.Kind = model.AnalysisPullRequest
	return []testutil.Listed{
		baseline("lab", "test", model.AnalysisDone),                 // 0
		baseline("lab", "test", model.AnalysisPartial),              // 1
		baseline("lab", "test", model.AnalysisFailed),               // 2
		baseline("lab", "test", model.AnalysisNoPreview),            // 3
		baseline("staging", "test", model.AnalysisDone),             // 4
		pullRequest("lab", exampleRepo, 7, model.AnalysisDone),      // 5
		pullRequest("lab", exampleRepo, 8, model.AnalysisPartial),   // 6
		pullRequest("lab", testOtherRepo, 7, model.AnalysisFailed),  // 7
		pullRequest("staging", exampleRepo, 7, model.AnalysisDone),  // 8
		pullRequest("lab", exampleRepo, 7, model.AnalysisNoPreview), // 9
		nameless, // 10
	}
}

func testListFilters(t *testing.T, open opener) {
	s := open(t)
	var ids []model.AnalysisID
	for _, a := range testListSamples() {
		ids = append(ids, save(t, s, a))
	}
	const base, pr = model.AnalysisBaseline, model.AnalysisPullRequest
	type f = store.AnalysisFilter
	for _, c := range []struct {
		name   string
		filter f
		want   []int // indexes of the samples, newest first
	}{
		{"none", f{}, []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0}},
		{"environment lab", f{Environment: "lab"}, []int{10, 9, 7, 6, 5, 3, 2, 1, 0}},
		{"environment staging", f{Environment: "staging"}, []int{8, 4}},
		{"environment prefix", f{Environment: "la"}, nil},
		{"baseline", f{Kind: base}, []int{4, 3, 2, 1, 0}},
		{"pr", f{Kind: pr}, []int{10, 9, 8, 7, 6, 5}},
		{"repository", f{RepoURL: exampleRepo}, []int{9, 8, 6, 5}},
		{"other repository", f{RepoURL: testOtherRepo}, []int{7}},
		{"number", f{PullRequest: 7}, []int{9, 8, 7, 5}},
		{"repository and number", f{RepoURL: exampleRepo, PullRequest: 7}, []int{9, 8, 5}},
		{"completed", f{Completed: true}, []int{10, 8, 6, 5, 4, 1, 0}},
		{"baseline in force", f{Environment: "lab", Kind: base, Completed: true}, []int{1, 0}},
		{"newest baseline", f{Environment: "lab", Kind: base}, []int{3, 2, 1, 0}},
		{"all fields", f{
			Environment: "lab", Kind: pr, RepoURL: exampleRepo, PullRequest: 7, Completed: true,
		}, []int{5}},
		{"baseline with a number", f{Kind: base, PullRequest: 7}, nil},
		{"unknown environment", f{Environment: "prod"}, nil},
		{"unknown kind", f{Kind: "other"}, nil},
		{"unknown number", f{PullRequest: 99}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var want []model.AnalysisID
			for _, i := range c.want {
				want = append(want, ids[i])
			}
			wantListPage(t, testListOf(t, s, c.filter, 0, 0), false, want...)
			for limit := 1; limit <= len(ids)+1; limit++ {
				wantListChain(t, s, c.filter, limit, want)
			}
		})
	}
}

// wantListChain reads page after page of limit records and checks that
// together they give want, with More false on the last page only.
func wantListChain(t *testing.T, s store.AnalysisStore, f store.AnalysisFilter, limit int,
	want []model.AnalysisID,
) {
	t.Helper()
	var got []model.AnalysisID
	var before model.AnalysisID
	for {
		page := testListOf(t, s, f, before, limit)
		if len(page.Records) > limit {
			t.Fatalf("limit %d: a page of %d records", limit, len(page.Records))
		}
		got = append(got, testListIDs(page.Records)...)
		if page.More != (len(got) < len(want)) {
			t.Fatalf("limit %d: More = %t after %d of %d records", limit, page.More, len(got), len(want))
		}
		if !page.More {
			break
		}
		if len(page.Records) == 0 {
			t.Fatalf("limit %d: an empty page with More", limit)
		}
		before = got[len(got)-1]
	}
	if !slices.Equal(got, want) {
		t.Errorf("limit %d: IDs = %v, want %v", limit, got, want)
	}
}

func testListPages(t *testing.T, open opener) {
	s := open(t)
	first := save(t, s, Lab())
	other := save(t, s, baseline("staging", "test", model.AnalysisDone))
	last := save(t, s, Lab())
	all := store.AnalysisFilter{}

	// before need not be the ID of an analysis the filter keeps.
	lab := store.AnalysisFilter{Environment: "lab"}
	wantListPage(t, testListOf(t, s, lab, other, 0), false, first)
	wantListPage(t, testListOf(t, s, all, last+1000, 0), false, last, other, first)
	wantListPage(t, testListOf(t, s, all, last+1, 1), true, last)
	wantListPage(t, testListOf(t, s, all, last, 2), false, other, first)
	wantListPage(t, testListOf(t, s, all, first, 0), false)
}

func testListSaveBetweenPages(t *testing.T, open opener) {
	s := open(t)
	var ids []model.AnalysisID
	for range 4 {
		ids = append(ids, save(t, s, Lab()))
	}
	all := store.AnalysisFilter{}
	wantListPage(t, testListOf(t, s, all, 0, 2), true, ids[3], ids[2])
	added := save(t, s, Lab())
	wantListPage(t, testListOf(t, s, all, ids[2], 2), false, ids[1], ids[0])
	wantListPage(t, testListOf(t, s, all, 0, 2), true, added, ids[3])
}

func testListDefaultLimit(t *testing.T, open opener) {
	s := open(t)
	var newestFirst []model.AnalysisID
	add := func(n int) {
		t.Helper()
		for range n {
			newestFirst = slices.Insert(newestFirst, 0, save(t, s, Failed()))
		}
	}
	all := store.AnalysisFilter{}
	add(200)
	wantListPage(t, testListOf(t, s, all, 0, 0), false, newestFirst...)
	add(1)
	wantListPage(t, testListOf(t, s, all, 0, 0), true, newestFirst[:200]...)
	wantListPage(t, testListOf(t, s, all, newestFirst[199], 0), false, newestFirst[200])
	wantListPage(t, testListOf(t, s, all, 0, 201), false, newestFirst...)
	wantListPage(t, testListOf(t, s, all, 0, 1000), false, newestFirst...)
}

// testListFindings are three findings in canonical order, two of them new.
func testListFindings() []model.Finding {
	finding := func(rule string, isNew bool) model.Finding {
		return model.Finding{
			Kind: model.FindingHygiene, Rule: rule, Subject: "object", Status: model.Violated, New: isNew,
		}
	}
	return []model.Finding{finding("r1", true), finding("r2", false), finding("r3", true)}
}

// wantListRecord checks r, the record of the analysis saved as a under id.
func wantListRecord(t *testing.T, s store.AnalysisStore, r store.AnalysisRecord, id model.AnalysisID,
	a testutil.Listed, counts store.AnalysisCounts,
) {
	t.Helper()
	want := store.AnalysisRecord{
		ID: id, Environment: a.Environment, Kind: a.Kind, Status: a.Status, ToolVersion: a.ToolVersion,
		Compared: a.Base != 0, AnalysisCounts: counts,
	}
	if a.PullRequest != nil {
		want.RepoURL, want.PullRequest = a.PullRequest.RepoURL, a.PullRequest.Number
	}
	created := read(t, s, id).CreatedAt
	if !r.CreatedAt.Equal(created) || r.CreatedAt.Location() != time.UTC {
		t.Errorf("analysis %d: CreatedAt = %v, want %v", id, r.CreatedAt, created)
	}
	r.CreatedAt = time.Time{}
	if r != want {
		t.Errorf("record:\ngot  %+v\nwant %+v", r, want)
	}
}

func testListRecords(t *testing.T, open opener) {
	s := open(t)
	// Lab has, by hand: allow P2, P4, P5, P9; deny P1, P3; placement P7, P8;
	// unknown P6.
	lab := store.AnalysisCounts{Allow: 4, Deny: 2, Placement: 2, Unknown: 1}
	found := Lab()
	found.Findings = testListFindings()
	found.ToolVersion = "v1.2.3"
	compared := pullRequest("lab", exampleRepo, 7, model.AnalysisPartial)
	compared.Base = 1
	compared.Findings = testListFindings()
	quiet := Lab()
	quiet.Base = 1
	fewer := Lab()
	fewer.Paths = fewer.Paths[:3]
	empty := Lab()
	empty.Paths = []model.Path{}

	withNew := lab
	withNew.NewFindings = 2
	samples := []struct {
		a      testutil.Listed
		counts store.AnalysisCounts
	}{
		{Lab(), lab},
		{found, withNew},
		{compared, withNew},
		{quiet, lab},
		{fewer, store.AnalysisCounts{Allow: 1, Deny: 2}},
		{empty, store.AnalysisCounts{}},
		{Failed(), store.AnalysisCounts{}},
		{baseline("staging", "v9", model.AnalysisNoPreview), store.AnalysisCounts{}},
		{pullRequest("staging", testOtherRepo, 12345, model.AnalysisFailed), store.AnalysisCounts{}},
	}
	ids := make([]model.AnalysisID, len(samples))
	for i, c := range samples {
		ids[i] = save(t, s, c.a)
	}
	page := testListOf(t, s, store.AnalysisFilter{}, 0, 0)
	if len(page.Records) != len(samples) {
		t.Fatalf("%d records, want %d", len(page.Records), len(samples))
	}
	for i, c := range samples {
		wantListRecord(t, s, page.Records[len(samples)-1-i], ids[i], c.a, c.counts)
	}
}

func testListBytes(t *testing.T, open opener) {
	s := open(t)
	a := pullRequest("e\x00nv", "re\x00po", 7, model.AnalysisDone)
	a.ToolVersion = "v\x00é"
	id := save(t, s, a)
	save(t, s, pullRequest("e", "re", 7, model.AnalysisDone))
	page := testListOf(t, s, store.AnalysisFilter{Environment: a.Environment, RepoURL: "re\x00po"}, 0, 0)
	wantListPage(t, page, false, id)
	if len(page.Records) == 1 {
		wantListRecord(t, s, page.Records[0], id, a,
			store.AnalysisCounts{Allow: 4, Deny: 2, Placement: 2, Unknown: 1})
	}
}

func testListRefused(t *testing.T, open opener) {
	s := open(t)
	if _, err := s.SaveAnalysis(t.Context(), sourcesOutOfOrder().ToModel(t)); err == nil {
		t.Error("SaveAnalysis of sources out of order: no error")
	}
	unsorted := Lab()
	unsorted.Findings = testListFindings()
	slices.Reverse(unsorted.Findings)
	if _, err := s.SaveAnalysis(t.Context(), unsorted.ToModel(t)); err == nil {
		t.Error("SaveAnalysis of findings out of order: no error")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.SaveAnalysis(ctx, Lab().ToModel(t)); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled SaveAnalysis: error = %v", err)
	}
	wantListPage(t, testListOf(t, s, store.AnalysisFilter{}, 0, 0), false)
}

func testListCopies(t *testing.T, open opener) {
	s := open(t)
	a := pullRequest("lab", exampleRepo, 7, model.AnalysisDone)
	saved := a.ToModel(t)
	id, err := s.SaveAnalysis(t.Context(), saved)
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	saved.PullRequest.Number, saved.PullRequest.RepoURL = 99, "changed"
	page := testListOf(t, s, store.AnalysisFilter{}, 0, 0)
	if len(page.Records) != 1 {
		t.Fatalf("%d records, want 1", len(page.Records))
	}
	page.Records[0].Environment = "changed"
	page.Records[0].Allow = 100
	again := testListOf(t, s, store.AnalysisFilter{}, 0, 0)
	if len(again.Records) != 1 {
		t.Fatalf("%d records, want 1", len(again.Records))
	}
	wantListRecord(t, s, again.Records[0], id, pullRequest("lab", exampleRepo, 7, model.AnalysisDone),
		store.AnalysisCounts{Allow: 4, Deny: 2, Placement: 2, Unknown: 1})
}

func testListConcurrency(t *testing.T, open opener) {
	const writers = 8
	s := open(t)
	var wg sync.WaitGroup
	for range writers {
		a := Lab().ToModel(t)
		wg.Go(func() {
			if _, err := s.SaveAnalysis(t.Context(), a); err != nil {
				t.Errorf("SaveAnalysis: %v", err)
			}
		})
		wg.Go(func() {
			page, err := s.Analyses(t.Context(), store.AnalysisFilter{}, 0, 0)
			if err != nil {
				t.Errorf("Analyses: %v", err)
				return
			}
			for _, r := range page.Records {
				if r.Allow != 4 || r.Deny != 2 {
					t.Errorf("a half made record: %+v", r)
				}
			}
		})
	}
	wg.Wait()
	if n := len(testListOf(t, s, store.AnalysisFilter{}, 0, 0).Records); n != writers {
		t.Errorf("%d records, want %d", n, writers)
	}
}
