package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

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
	a, err := h.o.Analyses.Analysis(r.Context(), id)
	var edges []Edge
	if err == nil {
		edges, err = h.countEdges(r.Context(), a)
	}
	// A later page can find the analysis gone, too.
	if errors.Is(err, store.ErrNotFound) {
		h.writeProblem(w, http.StatusNotFound, codeAnalysisNotFound, "There is no analysis "+raw+".")
		return
	}
	if err != nil {
		h.readFailed(w, r, op, err)
		return
	}
	h.writeJSON(w, op, http.StatusOK, Summarize(a, edges))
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
