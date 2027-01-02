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
		h.readFailed(w, r, op, err)
		return
	}
	// Cloned so the lister's slices are neither reordered nor shared. Items is
	// never nil, so an empty list is written as [].
	got.Items = append([]RegisteredSource{}, got.Items...)
	for i := range got.Items {
		got.Items[i].ReadAt = got.Items[i].ReadAt.UTC()
	}
	slices.SortFunc(got.Items, func(a, b RegisteredSource) int { return cmp.Compare(a.ID, b.ID) })
	got.Collectors = slices.Clone(got.Collectors)
	for i := range got.Collectors {
		got.Collectors[i].LastHeardAt = got.Collectors[i].LastHeardAt.UTC()
	}
	slices.SortFunc(got.Collectors, func(a, b Collector) int { return cmp.Compare(a.Name, b.Name) })
	h.writeJSON(w, op, http.StatusOK, got)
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
