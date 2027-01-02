package api

import (
	"net/http"
	"slices"
	"strings"
)

func (h *handler) listRegistrations(w http.ResponseWriter, r *http.Request) {
	const op = "listRegistrations"
	var got RegistrationList
	if h.o.Registrations != nil {
		var err error
		if got, err = h.o.Registrations.Registrations(r.Context()); err != nil {
			h.readFailed(w, r, op, err)
			return
		}
	}
	// Cloned so the lister's slice is neither reordered nor shared, and never nil.
	got.Items = append([]Registration{}, got.Items...)
	slices.SortFunc(got.Items, func(a, b Registration) int { return strings.Compare(a.Path, b.Path) })
	h.writeJSON(w, op, http.StatusOK, got)
}
