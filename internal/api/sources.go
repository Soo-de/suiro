package api

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

func (h *handler) listSources(w http.ResponseWriter, r *http.Request) {
	const op = "listSources"
	name := r.PathValue("environment")
	got, err := h.o.Sources.Sources(r.Context(), name)
	if errors.Is(err, ErrEnvironmentNotFound) {
		h.writeProblem(w, http.StatusNotFound, codeEnvironmentNotFound, fmt.Sprintf("There is no environment %q.", name))
		return
	}
	if err != nil {
		h.internalError(w, op, err)
		return
	}
	// Cloned so the lister's slice is neither reordered nor shared, and never nil,
	// so an empty list is written as [].
	items := append([]RegisteredSource{}, got...)
	for i := range items {
		items[i].ReadAt = items[i].ReadAt.UTC()
	}
	slices.SortFunc(items, func(a, b RegisteredSource) int { return cmp.Compare(a.ID, b.ID) })
	h.writeJSON(w, op, http.StatusOK, SourceList{Items: items})
}

// NewRegisteredSource returns the registration fields of src. The read fields
// are left empty and Helm values are never copied; a source without Git
// yields only ID, Team and Application.
func NewRegisteredSource(src model.Source) RegisteredSource {
	rs := RegisteredSource{ID: src.ID, Team: src.Owner.Team, Application: src.Owner.Application}
	if g := src.Git; g != nil {
		rs.RepoURL, rs.Path, rs.TargetRevision = g.RepoURL, g.Path, g.TargetRevision
		rs.Render, rs.Namespace = g.Render, g.Namespace
	}
	return rs
}
