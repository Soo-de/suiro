package api

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// AnalysisReader reads stored analyses. Analysis and Paths return an error
// wrapping store.ErrNotFound for an unknown id, which the handlers answer
// with 404; any other error is a 500.
type AnalysisReader interface {
	Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error)
	Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error)
}

// EnvironmentLister lists the environments the server shows.
type EnvironmentLister interface {
	Environments(ctx context.Context) ([]Environment, error)
}

// SourceLister lists the registered git applications of an environment. It
// returns an error wrapping ErrEnvironmentNotFound for an environment it does
// not know, answered with 404; any other error is a 500.
type SourceLister interface {
	Sources(ctx context.Context, environment string) ([]RegisteredSource, error)
}

// ErrEnvironmentNotFound is wrapped by a SourceLister's error for an unknown
// environment.
var ErrEnvironmentNotFound = errors.New("api: no such environment")

// Explainer computes the detail of one path of an analysis.
type Explainer interface {
	Explain(ctx context.Context, a model.Analysis, k model.PathKey) (model.PathDetail, error)
}

// ErrExplainUnavailable is returned by an Explainer that can no longer
// compute the detail of an analysis.
var ErrExplainUnavailable = errors.New("api: the inputs behind the analysis can no longer be used")

// Options are what NewHandler needs; every field is required.
type Options struct {
	// Analyses is where analyses and their paths are read from.
	Analyses AnalysisReader
	// Environments supplies the list listEnvironments returns.
	Environments EnvironmentLister
	// Sources supplies the list listSources returns.
	Sources SourceLister
	// Explainer computes the detail getPathDetail returns.
	Explainer Explainer
	// ExplainTimeout bounds one Explain call; it must be positive.
	ExplainTimeout time.Duration
	// Log receives the errors behind 500 responses.
	Log *slog.Logger
}

// NewHandler returns the handler of the HTTP/JSON API. It is one ServeMux, so
// a later middleware wraps the whole API at this single point.
func NewHandler(o Options) (http.Handler, error) {
	if o.Analyses == nil || o.Environments == nil || o.Sources == nil || o.Explainer == nil || o.Log == nil || o.ExplainTimeout <= 0 {
		return nil, errors.New("api: Analyses, Environments, Sources, Explainer and Log are required and ExplainTimeout must be positive")
	}
	h := &handler{o: o}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/reasons", h.listReasons)
	mux.HandleFunc("GET /api/v1/environments", h.listEnvironments)
	mux.HandleFunc("GET /api/v1/environments/{environment}/sources", h.listSources)
	mux.HandleFunc("GET /api/v1/analyses/{id}", h.getAnalysis)
	mux.HandleFunc("GET /api/v1/analyses/{id}/paths", h.listPaths)
	mux.HandleFunc("GET /api/v1/analyses/{id}/paths/detail", h.getPathDetail)
	return mux, nil
}

type handler struct{ o Options }

func (h *handler) listReasons(w http.ResponseWriter, r *http.Request) {
	h.writeJSON(w, "listReasons", http.StatusOK, Reasons())
}

func (h *handler) listEnvironments(w http.ResponseWriter, r *http.Request) {
	const op = "listEnvironments"
	envs, err := h.o.Environments.Environments(r.Context())
	if err != nil {
		h.internalError(w, op, err)
		return
	}
	items := slices.Clone(envs)
	if items == nil {
		items = []Environment{}
	}
	slices.SortFunc(items, func(a, b Environment) int { return cmp.Compare(a.Name, b.Name) })
	h.writeJSON(w, op, http.StatusOK, EnvironmentList{Items: items})
}
