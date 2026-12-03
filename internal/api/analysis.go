package api

import (
	"errors"
	"net/http"

	"github.com/Soo-de/suiro/internal/store"
)

func (h *handler) getAnalysis(w http.ResponseWriter, r *http.Request) {
	const op = "getAnalysis"
	raw := r.PathValue("id")
	id, ok := parseID(raw)
	if !ok {
		h.writeProblem(w, http.StatusBadRequest, codeInvalidParameter, "The analysis id must be a positive integer.")
		return
	}
	a, err := h.o.Analyses.Analysis(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		h.writeProblem(w, http.StatusNotFound, codeAnalysisNotFound, "There is no analysis "+raw+".")
		return
	}
	if err != nil {
		h.internalError(w, op, err)
		return
	}
	h.writeJSON(w, op, http.StatusOK, Summarize(a))
}
