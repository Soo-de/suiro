package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

func (h *handler) getPathDetail(w http.ResponseWriter, r *http.Request) {
	const op = "getPathDetail"
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	key, err := parseDetailQuery(r.URL.RawQuery)
	if err != nil {
		h.writeProblem(w, http.StatusBadRequest, codeInvalidParameter, err.Error())
		return
	}
	a, ok := h.loadAnalysis(w, r, op, id)
	if !ok {
		return
	}
	if !h.requireEndpoints(w, a, id, key.Source, key.Destination) {
		return
	}
	// The Explainer does not get these, and a request that waits in it must not
	// hold them.
	a.Endpoints, a.Findings = nil, nil
	found, err := h.hasPath(r.Context(), id, key)
	if errors.Is(err, store.ErrNotFound) {
		h.analysisNotFound(w, id)
		return
	}
	if err != nil {
		h.analysisReadFailed(w, r, op, err)
		return
	}
	if !found {
		h.writeProblem(w, http.StatusNotFound, codePathNotFound,
			fmt.Sprintf("Analysis %d has no path with exactly this source, destination and port range.", id))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.o.ExplainTimeout)
	defer cancel()
	detail, err := h.o.Explainer.Explain(ctx, a, key)
	switch {
	case err == nil:
		h.writeJSON(w, op, http.StatusOK, detail)
	case errors.Is(err, ErrExplainUnavailable):
		h.writeProblem(w, http.StatusGone, codeExplainGone,
			fmt.Sprintf("The detail of analysis %d can no longer be computed.", id))
	case errors.Is(err, context.DeadlineExceeded):
		h.writeProblem(w, http.StatusServiceUnavailable, codeExplainTimeout,
			"Computing the path detail ran past its time budget; try again.")
	case clientGone(r, err):
		// The client has gone; there is nobody to answer.
	default:
		h.internalError(w, op, err)
	}
}

// hasPath reports whether analysis id has a path whose key equals k exactly.
func (h *handler) hasPath(ctx context.Context, id model.AnalysisID, k model.PathKey) (bool, error) {
	// The filter keeps paths that overlap its ports, so the first port of k
	// finds k's own path and the comparison rules out any other.
	ports := model.PortRange{Protocol: k.Ports.Protocol, From: k.Ports.From, To: k.Ports.From}
	page, err := h.o.Analyses.Paths(ctx, id,
		store.PathFilter{Source: k.Source, Destination: k.Destination, Ports: &ports},
		store.Page{Limit: summaryPage})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(page.Paths, func(p model.Path) bool { return p.Key == k }), nil
}
