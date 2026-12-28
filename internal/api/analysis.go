package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// summaryPage is how many paths getAnalysis holds at once.
const summaryPage = 5000

func (h *handler) getAnalysis(w http.ResponseWriter, r *http.Request) {
	const op = "getAnalysis"
	raw := r.PathValue("id")
	id, ok := parseID(raw)
	if !ok {
		h.writeProblem(w, http.StatusBadRequest, codeInvalidParameter, "The analysis id must be a positive integer.")
		return
	}
	key := strconv.FormatInt(int64(id), 10)
	body, err := h.summaries.Do(r.Context(), key, func(ctx context.Context) ([]byte, error) {
		return h.summary(ctx, id, key)
	})
	// A later page can find the analysis gone, too.
	if errors.Is(err, store.ErrNotFound) {
		h.writeProblem(w, http.StatusNotFound, codeAnalysisNotFound, "There is no analysis "+raw+".")
		return
	}
	if err != nil {
		h.analysisReadFailed(w, r, op, err)
		return
	}
	h.sendJSON(w, http.StatusOK, body)
}

// summary is the encoded body of getAnalysis for analysis id; key is id in
// decimal. It holds a turn while it works, so it sends nothing itself. The
// store is asked for the analysis every time, for the paths only when their
// counts are not kept.
func (h *handler) summary(ctx context.Context, id model.AnalysisID, key string) ([]byte, error) {
	if err := h.turns.take(ctx); err != nil {
		return nil, err
	}
	defer h.turns.give()
	a, err := h.o.Analyses.Analysis(ctx, id)
	if err != nil {
		return nil, err
	}
	// Without cancel: leaving a count that goes on would free the turn under it.
	// The count has its own limit (see recent.Cache).
	edges, err := h.edges.Get(context.WithoutCancel(ctx), key, func(ctx context.Context) ([]Edge, error) {
		return h.countEdges(ctx, a)
	})
	if err != nil {
		return nil, err
	}
	return encodeJSON(Summarize(a, edges))
}

func (h *handler) listAnalyses(w http.ResponseWriter, r *http.Request) {
	const op = "listAnalyses"
	q, err := parseAnalysesQuery(r.URL.RawQuery)
	if err != nil {
		h.writeProblem(w, http.StatusBadRequest, codeInvalidParameter, err.Error())
		return
	}
	page, err := h.o.Analyses.Analyses(r.Context(), q.filter, q.before, q.limit)
	if err != nil {
		h.readFailed(w, r, op, err)
		return
	}
	list := AnalysisList{Items: make([]ListedAnalysis, len(page.Records))}
	for i, rec := range page.Records {
		list.Items[i] = listed(rec)
	}
	if page.More && len(list.Items) > 0 {
		list.Next = encodeAnalysisCursor(list.Items[len(list.Items)-1].ID)
	}
	h.writeJSON(w, op, http.StatusOK, list)
}

// listed is the API form of r. Counts are given only for a done or partial
// analysis, so that no other one reads as clean.
func listed(r store.AnalysisRecord) ListedAnalysis {
	a := ListedAnalysis{
		ID: r.ID, Environment: r.Environment, Kind: r.Kind, Status: r.Status, CreatedAt: r.CreatedAt,
		RepoURL: r.RepoURL, PullRequest: r.PullRequest, ToolVersion: r.ToolVersion,
	}
	if r.Status != model.AnalysisDone && r.Status != model.AnalysisPartial {
		return a
	}
	a.Verdicts = &VerdictCounts{Allow: r.Allow, Deny: r.Deny, Placement: r.Placement, Unknown: r.Unknown}
	if r.Compared {
		a.NewFindings = &r.NewFindings
	}
	return a
}

// countEdges counts the stored paths of a, one page at a time. It never
// returns the counts of only part of them.
func (h *handler) countEdges(ctx context.Context, a model.Analysis) ([]Edge, error) {
	counter := NewEdgeCounter(a.Endpoints)
	page := store.Page{Limit: summaryPage}
	for {
		got, err := h.o.Analyses.Paths(ctx, a.ID, store.PathFilter{}, page)
		if err != nil {
			return nil, err
		}
		counter.Add(got.Paths)
		if !got.More {
			return counter.Edges(), nil
		}
		if len(got.Paths) == 0 {
			return nil, fmt.Errorf("api: analysis %d: a page of no paths says more follow", a.ID)
		}
		page.After = got.Paths[len(got.Paths)-1].Key
	}
}
