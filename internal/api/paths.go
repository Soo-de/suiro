package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// listPaths answers one page of paths. It makes one paged store read; the
// analysis is read in addition only when the page is empty, because a failed
// analysis has no paths and every endpoint named in the filter is an end of a
// returned path.
func (h *handler) listPaths(w http.ResponseWriter, r *http.Request) {
	const op = "listPaths"
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	pq, err := parsePathQuery(r.URL.RawQuery)
	if err != nil {
		h.writeProblem(w, http.StatusBadRequest, codeInvalidParameter, err.Error())
		return
	}
	if len(pq.namespaces) == 0 && len(pq.srcNS) == 0 && len(pq.dstNS) == 0 && pq.endpoint == "" && pq.source == "" && pq.destination == "" {
		h.writeProblem(w, http.StatusBadRequest, codeScopeRequired,
			"The path list needs a scope: namespace, sourceNamespace, destinationNamespace, endpoint, source or destination.")
		return
	}
	f := store.PathFilter{
		Namespaces:            pq.namespaces,
		SourceNamespaces:      pq.srcNS,
		DestinationNamespaces: pq.dstNS,
		Endpoint:              pq.endpoint,
		Source:                pq.source,
		Destination:           pq.destination,
		Ports:                 pq.ports,
		Verdicts:              pq.verdicts,
	}
	page, err := h.o.Analyses.Paths(r.Context(), id, f, store.Page{After: pq.after, Limit: pq.limit})
	if errors.Is(err, store.ErrNotFound) {
		h.analysisNotFound(w, id)
		return
	}
	if err != nil {
		h.analysisReadFailed(w, r, op, err)
		return
	}
	if len(page.Paths) == 0 {
		// Only an empty page needs the analysis: it tells a failed analysis
		// or an unknown endpoint from a filter that matches no path.
		a, ok := h.loadAnalysis(w, r, op, id)
		if !ok {
			return
		}
		if !h.requireEndpoints(w, a, id, pq.endpoint, pq.source, pq.destination) {
			return
		}
	}
	list := PathList{Items: page.Paths}
	if list.Items == nil {
		list.Items = []model.Path{}
	}
	if page.More && len(list.Items) > 0 {
		list.Next = encodeCursor(list.Items[len(list.Items)-1].Key)
	}
	h.writeJSON(w, op, http.StatusOK, list)
}

// pathID parses the {id} of the request, answering 400 when it is not an id.
func (h *handler) pathID(w http.ResponseWriter, r *http.Request) (model.AnalysisID, bool) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		h.writeProblem(w, http.StatusBadRequest, codeInvalidParameter, "The analysis id must be a positive integer.")
	}
	return id, ok
}

func (h *handler) analysisNotFound(w http.ResponseWriter, id model.AnalysisID) {
	h.writeProblem(w, http.StatusNotFound, codeAnalysisNotFound, fmt.Sprintf("There is no analysis %d.", id))
}

// loadAnalysis reads analysis id and answers 404, 410, 500 or 409 (failed)
// itself; ok is false when it did.
func (h *handler) loadAnalysis(w http.ResponseWriter, r *http.Request, op string, id model.AnalysisID) (model.Analysis, bool) {
	a, err := h.o.Analyses.Analysis(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		h.analysisNotFound(w, id)
		return a, false
	}
	if err != nil {
		h.analysisReadFailed(w, r, op, err)
		return a, false
	}
	// A failed analysis has no endpoints, so this must precede endpoint checks.
	if a.Status == model.AnalysisFailed {
		h.writeProblem(w, http.StatusConflict, codeAnalysisFailed,
			fmt.Sprintf("Analysis %d failed; it has no paths.", id))
		return a, false
	}
	return a, true
}

// requireEndpoints answers 404 for the first non-empty key that is not an
// endpoint of a; Endpoints are sorted by Key.
func (h *handler) requireEndpoints(w http.ResponseWriter, a model.Analysis, id model.AnalysisID, keys ...model.EndpointKey) bool {
	for _, k := range keys {
		if k == "" {
			continue
		}
		_, found := slices.BinarySearchFunc(a.Endpoints, k, func(e model.Endpoint, k model.EndpointKey) int {
			return strings.Compare(string(e.Key), string(k))
		})
		if !found {
			h.writeProblem(w, http.StatusNotFound, codeEndpointNotFound,
				fmt.Sprintf("Analysis %d has no endpoint %s.", id, k))
			return false
		}
	}
	return true
}
