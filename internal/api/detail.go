package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Soo-de/suiro/internal/model"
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
	if !hasPath(a, key) {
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
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// The client has gone; there is nobody to answer.
	default:
		h.internalError(w, op, err)
	}
}

// hasPath reports whether a has a path whose key equals k exactly.
func hasPath(a model.Analysis, k model.PathKey) bool {
	for _, p := range a.Paths {
		if p.Key == k {
			return true
		}
	}
	return false
}
