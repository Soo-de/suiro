package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testListRepo = "https://github.com/example/shop"

// testListSetup is a handler over a memory store holding the given analyses.
type testListSetup struct {
	h     http.Handler
	store *memory.Store
	ids   []model.AnalysisID
	log   *bytes.Buffer
}

func testListHandler(t *testing.T, analyses ...testutil.Listed) testListSetup {
	t.Helper()
	s := testListSetup{store: memory.New(time.Now), log: &bytes.Buffer{}}
	for _, a := range analyses {
		id, err := s.store.SaveAnalysis(t.Context(), a.ToModel(t))
		if err != nil {
			t.Fatal(err)
		}
		s.ids = append(s.ids, id)
	}
	h, err := api.NewHandler(handlerOptions(s.store, handlerLister{}, s.log))
	if err != nil {
		t.Fatal(err)
	}
	s.h = h
	return s
}

func testListGet(t *testing.T, h http.Handler, query string) (int, []byte) {
	t.Helper()
	target := "/api/v1/analyses"
	if query != "" {
		target += "?" + query
	}
	status, body, _ := handlerGet(t, h, "listAnalyses", target)
	return status, body
}

func testListOK(t *testing.T, h http.Handler, query string) api.AnalysisList {
	t.Helper()
	status, body := testListGet(t, h, query)
	if status != http.StatusOK {
		t.Fatalf("?%s: status = %d; body %s", query, status, body)
	}
	var l api.AnalysisList
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func testListItemIDs(l api.AnalysisList) []model.AnalysisID {
	ids := []model.AnalysisID{}
	for _, item := range l.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

func testListNext(id model.AnalysisID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(int64(id), 10)))
}

func testListPR(a testutil.Listed, number int) testutil.Listed {
	a.Kind = model.AnalysisPullRequest
	a.PullRequest = &model.PullRequest{
		RepoURL: testListRepo, Number: number, HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main",
	}
	return a
}

func testListStatus(status model.AnalysisStatus, environment string) testutil.Listed {
	a := storetest.Lab()
	if status == model.AnalysisFailed || status == model.AnalysisNoPreview {
		a = storetest.Failed()
	}
	a.Status, a.Environment = status, environment
	return a
}

func testListFindings(news ...bool) []model.Finding {
	var out []model.Finding
	for i, isNew := range news {
		out = append(out, model.Finding{
			Kind: model.FindingHygiene, Rule: fmt.Sprintf("r%d", i), Subject: "object",
			Status: model.Violated, New: isNew,
		})
	}
	return out
}

func TestListAnalysesEmptyIsAnEmptyList(t *testing.T) {
	s := testListHandler(t)
	status, body := testListGet(t, s.h, "")
	if status != http.StatusOK || !handlerSameJSON(t, body, map[string]any{"items": []any{}}) {
		t.Errorf("status = %d, body %s; want 200 and empty items alone", status, body)
	}
}

func TestListAnalysesFields(t *testing.T) {
	first := storetest.Lab()
	first.ToolVersion = "v1.2.3"
	first.Findings = testListFindings(true, true)
	failed := storetest.Failed()
	compared := testListPR(storetest.Lab(), 7)
	compared.Status, compared.Base = model.AnalysisPartial, 1
	compared.Findings = testListFindings(true, false, true)
	quiet := testListStatus(model.AnalysisDone, "staging")
	quiet.Base = 1
	quiet.Findings = testListFindings(false)
	noPreview := testListPR(testListStatus(model.AnalysisNoPreview, "lab"), 8)
	noPreview.Base = 1
	failedPR := testListPR(testListStatus(model.AnalysisFailed, "lab"), 9)

	saved := []testutil.Listed{first, failed, compared, quiet, noPreview, failedPR}
	s := testListHandler(t, saved...)

	lab := &api.VerdictCounts{Allow: 4, Deny: 2, Placement: 2, Unknown: 1}
	two, zero := 2, 0
	verdicts := []*api.VerdictCounts{lab, nil, lab, lab, nil, nil}
	newFindings := []*int{nil, nil, &two, &zero, nil, nil}

	want := api.AnalysisList{Items: []api.ListedAnalysis{}}
	for i := len(saved) - 1; i >= 0; i-- {
		a := saved[i]
		stored, err := s.store.Analysis(t.Context(), s.ids[i])
		if err != nil {
			t.Fatal(err)
		}
		item := api.ListedAnalysis{
			ID: s.ids[i], Environment: a.Environment, Kind: a.Kind, Status: a.Status,
			CreatedAt: stored.CreatedAt, ToolVersion: a.ToolVersion,
			Verdicts: verdicts[i], NewFindings: newFindings[i],
		}
		if a.PullRequest != nil {
			item.RepoURL, item.PullRequest = a.PullRequest.RepoURL, a.PullRequest.Number
		}
		want.Items = append(want.Items, item)
	}
	status, body := testListGet(t, s.h, "")
	if status != http.StatusOK || !handlerSameJSON(t, body, want) {
		data, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		t.Errorf("status = %d\n got %s\nwant %s", status, body, data)
	}
}

// The counts of the list are those of the summary of the same analysis.
func TestListAnalysesCountsAgreeWithTheSummary(t *testing.T) {
	compared := sumAnalysis(1234)
	compared.Base = 1
	compared.Findings = testListFindings(true, false, true, true)
	s := testListHandler(t, storetest.Lab(), sumAnalysis(12000), compared)
	for _, item := range testListOK(t, s.h, "").Items {
		status, body, _ := handlerGet(t, s.h, "getAnalysis", fmt.Sprintf("/api/v1/analyses/%d", item.ID))
		if status != http.StatusOK {
			t.Fatalf("summary of %d: status %d", item.ID, status)
		}
		var summary api.AnalysisSummary
		if err := json.Unmarshal(body, &summary); err != nil {
			t.Fatal(err)
		}
		var sum api.VerdictCounts
		for _, e := range summary.Edges {
			sum.Allow += e.Verdicts.Allow
			sum.Deny += e.Verdicts.Deny
			sum.Placement += e.Verdicts.Placement
			sum.Unknown += e.Verdicts.Unknown
		}
		if item.Verdicts == nil || *item.Verdicts != sum {
			t.Errorf("analysis %d: verdicts = %+v, summary sums to %+v", item.ID, item.Verdicts, sum)
		}
		isNew := 0
		for _, f := range summary.Findings {
			if f.New {
				isNew++
			}
		}
		if item.ID == s.ids[2] && (item.NewFindings == nil || *item.NewFindings != isNew) {
			t.Errorf("analysis %d: newFindings = %v, summary has %d", item.ID, item.NewFindings, isNew)
		}
	}
}

func testListFilterSamples() []testutil.Listed {
	return []testutil.Listed{
		testListStatus(model.AnalysisDone, "lab"),                    // 0
		testListStatus(model.AnalysisFailed, "lab"),                  // 1
		testListStatus(model.AnalysisDone, "staging"),                // 2
		testListPR(testListStatus(model.AnalysisDone, "lab"), 7),     // 3
		testListPR(testListStatus(model.AnalysisPartial, "lab"), 8),  // 4
		testListPR(testListStatus(model.AnalysisDone, "staging"), 7), // 5
	}
}

func TestListAnalysesFilters(t *testing.T) {
	s := testListHandler(t, testListFilterSamples()...)
	repo := url.QueryEscape(testListRepo)
	for _, c := range []struct {
		query string
		want  []int // indexes of the samples, newest first
	}{
		{"", []int{5, 4, 3, 2, 1, 0}},
		{"environment=lab", []int{4, 3, 1, 0}},
		{"kind=baseline", []int{2, 1, 0}},
		{"kind=pr", []int{5, 4, 3}},
		{"repoURL=" + repo, []int{5, 4, 3}},
		{"repoURL=other", nil},
		{"pullRequest=7", []int{5, 3}},
		{"pullRequest=99", nil},
		{"environment=lab&kind=pr&repoURL=" + repo + "&pullRequest=7", []int{3}},
		{"environment=lab&kind=baseline&pullRequest=7", nil},
		{"environment=deregistered", nil},
		{"environment=staging&foo=1&foo=&completed=true&analysis=1", []int{5, 2}},
		{"Kind=pr", []int{5, 4, 3, 2, 1, 0}},
	} {
		t.Run(c.query, func(t *testing.T) {
			want := []model.AnalysisID{}
			for _, i := range c.want {
				want = append(want, s.ids[i])
			}
			l := testListOK(t, s.h, c.query)
			if got := testListItemIDs(l); !slices.Equal(got, want) || l.Items == nil || l.Next != "" {
				t.Errorf("IDs = %v, next %q; want %v without next", got, l.Next, want)
			}
		})
	}
}

func TestListAnalysesPages(t *testing.T) {
	s := testListHandler(t, testListFilterSamples()...)
	for _, filter := range []string{"", "environment=lab&", "kind=pr&"} {
		all := testListItemIDs(testListOK(t, s.h, strings.TrimSuffix(filter, "&")))
		for limit := 1; limit <= len(all)+1; limit++ {
			var got []model.AnalysisID
			query := fmt.Sprintf("%slimit=%d", filter, limit)
			for range len(all) + 1 {
				l := testListOK(t, s.h, query)
				ids := testListItemIDs(l)
				got = append(got, ids...)
				if (l.Next != "") != (len(got) < len(all)) || len(ids) > limit {
					t.Fatalf("?%s: %d items, next %q after %d of %d", query, len(ids), l.Next, len(got), len(all))
				}
				if l.Next == "" {
					break
				}
				if want := testListNext(ids[len(ids)-1]); l.Next != want {
					t.Errorf("next = %q, want %q", l.Next, want)
				}
				query = fmt.Sprintf("%slimit=%d&cursor=%s", filter, limit, url.QueryEscape(l.Next))
			}
			if !slices.Equal(got, all) {
				t.Errorf("filter %q limit %d: IDs = %v, want %v", filter, limit, got, all)
			}
		}
	}
}

func TestListAnalysesSaveBetweenPages(t *testing.T) {
	s := testListHandler(t, storetest.Lab(), storetest.Lab(), storetest.Lab())
	first := testListOK(t, s.h, "limit=2")
	if _, err := s.store.SaveAnalysis(t.Context(), storetest.Lab().ToModel(t)); err != nil {
		t.Fatal(err)
	}
	second := testListOK(t, s.h, "limit=2&cursor="+first.Next)
	if got := testListItemIDs(second); !slices.Equal(got, s.ids[:1]) || second.Next != "" {
		t.Errorf("IDs = %v, next %q; want %v alone", got, second.Next, s.ids[:1])
	}
}

func TestListAnalysesDefaultAndBoundaryLimits(t *testing.T) {
	analyses := make([]testutil.Listed, 201)
	for i := range analyses {
		analyses[i] = storetest.Failed()
	}
	s := testListHandler(t, analyses...)
	for query, want := range map[string]int{"": 200, "limit=1": 1, "limit=201": 201, "limit=1000": 201} {
		l := testListOK(t, s.h, query)
		if len(l.Items) != want || (l.Next != "") != (want < 201) {
			t.Errorf("?%s: %d items, next %q; want %d", query, len(l.Items), l.Next, want)
		}
	}
	// A cursor past the newest starts at the newest.
	l := testListOK(t, s.h, "limit=1&cursor="+testListNext(1_000_000))
	if got := testListItemIDs(l); !slices.Equal(got, s.ids[200:]) {
		t.Errorf("IDs = %v, want the newest", got)
	}
}

func TestListAnalysesParameterErrors(t *testing.T) {
	s := testListHandler(t, storetest.Lab())
	const (
		kindMsg   = "kind must be baseline or pr."
		prMsg     = "pullRequest must be a positive integer."
		limitMsg  = "limit must be between 1 and 1000."
		cursorMsg = "cursor is not the next of an earlier page."
	)
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	type bad struct{ query, detail string }
	cases := []bad{
		{"kind=other", kindMsg},
		{"kind=Baseline", kindMsg},
		{"pullRequest=0", prMsg},
		{"pullRequest=x", prMsg},
		{"pullRequest=%2B1", prMsg},
		{"pullRequest=-1", prMsg},
		{"pullRequest=01", prMsg},
		{"pullRequest=1.5", prMsg},
		{"pullRequest=1x", prMsg},
		{"limit=0", limitMsg},
		{"limit=1001", limitMsg},
		{"limit=-1", limitMsg},
		{"limit=abc", limitMsg},
		{"cursor=!!!", cursorMsg},
		{"cursor=" + testListNext(s.ids[0]) + "!", cursorMsg},
		{"cursor=" + url.QueryEscape(base64.URLEncoding.EncodeToString([]byte("42"))), cursorMsg},
		{"cursor=42", cursorMsg},
		{"cursor=" + enc("0"), cursorMsg},
		{"cursor=" + enc("-1"), cursorMsg},
		{"cursor=" + enc("+1"), cursorMsg},
		{"cursor=" + enc("01"), cursorMsg},
		{"cursor=" + enc("x"), cursorMsg},
		{"cursor=" + enc("1 "), cursorMsg},
		{"cursor=" + url.QueryEscape(enc("3")+"\n"), cursorMsg},
		{"cursor=" + url.QueryEscape("\r"+enc("3")), cursorMsg},
		{"environment=%zz", "The query string is malformed."},
		{"%zz", "The query string is malformed."},
	}
	for name, value := range map[string]string{
		"environment": "lab", "kind": "pr", "repoURL": "r", "pullRequest": "1", "limit": "1", "cursor": enc("1"),
	} {
		cases = append(cases,
			bad{name + "=" + value + "&" + name + "=" + value, "The " + name + " parameter must be given once."},
			bad{name + "=", "The " + name + " parameter must not be empty."})
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			status, body := testListGet(t, s.h, c.query)
			pathsWantProblem(t, status, body, http.StatusBadRequest, "invalid-parameter", c.detail)
		})
	}
}

func TestListAnalysesParameterOrder(t *testing.T) {
	s := testListHandler(t)
	ordered := []struct{ query, detail string }{
		{"environment=", "The environment parameter must not be empty."},
		{"kind=other", "kind must be baseline or pr."},
		{"repoURL=", "The repoURL parameter must not be empty."},
		{"pullRequest=0", "pullRequest must be a positive integer."},
		{"limit=0", "limit must be between 1 and 1000."},
		{"cursor=!!!", "cursor is not the next of an earlier page."},
	}
	for i := range ordered[:len(ordered)-1] {
		// The later parameter is written first, so that the query's order
		// does not decide.
		query := ordered[i+1].query + "&" + ordered[i].query
		t.Run(query, func(t *testing.T) {
			status, body := testListGet(t, s.h, query)
			pathsWantProblem(t, status, body, http.StatusBadRequest, "invalid-parameter", ordered[i].detail)
		})
	}
}

// testListReader records what the handler asks for and fails with err.
type testListReader struct {
	testGoneReader
	filters []store.AnalysisFilter
	befores []model.AnalysisID
	limits  []int
}

func (r *testListReader) Analyses(_ context.Context, f store.AnalysisFilter, before model.AnalysisID,
	limit int,
) (store.AnalysisPage, error) {
	r.filters, r.befores, r.limits = append(r.filters, f), append(r.befores, before), append(r.limits, limit)
	return store.AnalysisPage{}, r.err
}

func testListOver(t *testing.T, r *testListReader, log *bytes.Buffer) http.Handler {
	t.Helper()
	h, err := api.NewHandler(handlerOptions(r, handlerLister{}, log))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestListAnalysesAsksTheReader(t *testing.T) {
	r := &testListReader{}
	h := testListOver(t, r, &bytes.Buffer{})
	if l := testListOK(t, h, ""); l.Items == nil || len(l.Items) != 0 || l.Next != "" {
		t.Errorf("list = %+v, want empty items", l)
	}
	testListOK(t, h, "environment=lab&kind=pr&repoURL=r&pullRequest=12&limit=5&cursor="+testListNext(42))
	want := []store.AnalysisFilter{{}, {Environment: "lab", Kind: model.AnalysisPullRequest, RepoURL: "r", PullRequest: 12}}
	if !slices.Equal(r.filters, want) {
		t.Errorf("filters = %+v, want %+v", r.filters, want)
	}
	if !slices.Equal(r.befores, []model.AnalysisID{0, 42}) {
		t.Errorf("befores = %v, want [0 42]", r.befores)
	}
	// 0 is the store's default, which is 200 as well.
	if len(r.limits) != 2 || (r.limits[0] != 200 && r.limits[0] != 0) || r.limits[1] != 5 {
		t.Errorf("limits = %v, want the default then 5", r.limits)
	}
}

func TestListAnalysesReaderErrorIs500(t *testing.T) {
	for name, err := range map[string]error{
		"backend":            handlerBackendFailure(),
		"unreadable":         fmt.Errorf("secret-backend-failure: %w", store.ErrUnreadable),
		"canceled elsewhere": fmt.Errorf("secret-backend-failure: %w", context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			log := &bytes.Buffer{}
			h := testListOver(t, &testListReader{testGoneReader: testGoneReader{err}}, log)
			status, body := testListGet(t, h, "")
			pathsWantProblem(t, status, body, http.StatusInternalServerError, "internal-error", "")
			if strings.Contains(string(body), "secret-backend-failure") {
				t.Errorf("body leaks the error: %s", body)
			}
			if !strings.Contains(log.String(), "listAnalyses") {
				t.Errorf("log %q does not name the operation", log.String())
			}
		})
	}
}

func TestListAnalysesClientGone(t *testing.T) {
	log := &bytes.Buffer{}
	err := fmt.Errorf("read: %w", context.Canceled)
	h := testListOver(t, &testListReader{testGoneReader: testGoneReader{err}}, log)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := &testGoneWriter{header: http.Header{}}
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/analyses", nil).WithContext(ctx))
	if w.calls != 0 || w.body.Len() != 0 || log.Len() != 0 {
		t.Errorf("wrote %d times (%q), log %q; want nothing", w.calls, w.body.String(), log.String())
	}
}

func TestListAnalysesAnswersGETOnly(t *testing.T) {
	s := testListHandler(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/analyses", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s status = %d, want 405", method, rec.Code)
		}
	}
}

func TestSpecListAnalyses(t *testing.T) {
	doc := loadSpec(t)
	all := contracts()
	c := all[len(all)-1]
	_, op := operationOf(t, doc, c)
	words := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if got, want := words(op.Summary), "Stored analyses, newest first, filtered and paged"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	const description = "Short records without endpoints, paths or findings. All given parameters must hold; " +
		"one that matches nothing gives an empty list. An analysis stored or removed between two pages moves " +
		"no other. Old analyses may be removed."
	if got := words(op.Description); got != description {
		t.Errorf("description = %q, want %q", got, description)
	}

	limit := parameterSchema(t, doc, c, "limit")
	if limit.Default == nil || compact(limit.Default) != "200" {
		t.Errorf("limit default = %v, want 200", limit.Default)
	}
	checkValues(t, "limit", limit, []any{1.0, 200.0, 1000.0}, []any{0.0, 1001.0, 1.5})
	checkValues(t, "pullRequest", parameterSchema(t, doc, c, "pullRequest"), []any{1.0, 12345.0}, []any{0.0, -1.0})
	checkValues(t, "kind", parameterSchema(t, doc, c, "kind"), []any{"baseline", "pr"}, []any{"other", ""})
	for _, ref := range op.Parameters {
		switch p := ref.Value; p.Name {
		case "kind":
			if p.Schema.Ref != schemaPrefix+"AnalysisKind" {
				t.Errorf("kind schema = %q, want a $ref to AnalysisKind", p.Schema.Ref)
			}
		case "cursor":
			const want = "The previous response's next, unchanged, with the same filter parameters. Opaque."
			if got := words(p.Description); got != want {
				t.Errorf("cursor description = %q, want %q", got, want)
			}
		}
	}

	bad := op.Responses.Status(http.StatusBadRequest)
	if bad == nil || bad.Value.Content[mediaProblem] == nil {
		t.Fatal("400 has no problem body")
	}
	const example = "#/components/examples/LimitOutOfRange"
	if ex := bad.Value.Content[mediaProblem].Examples["invalidParameter"]; ex == nil || ex.Ref != example {
		t.Errorf("400 example invalidParameter = %+v, want a $ref to %s", ex, example)
	}
}

// The 200 example is a failed and a partial analysis of lab, and a next.
func TestSpecListAnalysesExample(t *testing.T) {
	for _, e := range responseExamples(t, loadSpec(t)) {
		if e.op.id != "listAnalyses" || e.status != http.StatusOK || e.name != "lab" {
			continue
		}
		var l api.AnalysisList
		if err := json.Unmarshal([]byte(compact(e.value)), &l); err != nil {
			t.Fatal(err)
		}
		if len(l.Items) != 2 || l.Next == "" {
			t.Fatalf("example = %d items, next %q; want 2 and a next", len(l.Items), l.Next)
		}
		failed, partial := l.Items[0], l.Items[1]
		if failed.ID != 43 || failed.Status != model.AnalysisFailed || failed.Environment != "lab" ||
			failed.Verdicts != nil || failed.NewFindings != nil {
			t.Errorf("first item = %+v, want the failed analysis 43 of lab without counts", failed)
		}
		if partial.ID != 42 || partial.Status != model.AnalysisPartial || partial.Environment != "lab" ||
			partial.Verdicts == nil {
			t.Errorf("second item = %+v, want the partial analysis 42 of lab with verdicts", partial)
		}
		return
	}
	t.Fatal("listAnalyses has no 200 example named lab")
}
