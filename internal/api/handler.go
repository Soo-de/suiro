package api

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/recent"
	"github.com/Soo-de/suiro/internal/store"
)

// AnalysisReader reads stored analyses. Analysis and Paths return an error
// wrapping store.ErrNotFound for an unknown id, which the handlers answer
// with 404, and one wrapping store.ErrMapExpired for a map removed because of
// its age, answered with 410; any other error is a 500, except a cancellation
// of the request's own context, which is answered with nothing. Analyses
// returns neither: nothing to list is an empty page.
type AnalysisReader interface {
	Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error)
	Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error)
	Analyses(ctx context.Context, f store.AnalysisFilter, before model.AnalysisID, limit int) (store.AnalysisPage, error)
}

// EnvironmentLister lists the environments the server shows.
type EnvironmentLister interface {
	Environments(ctx context.Context) ([]Environment, error)
}

// SourceLister lists the registered git applications of an environment and the
// collectors behind its sources. It returns an error wrapping ErrEnvironmentNotFound for an environment it does
// not know, answered with 404; any other error is a 500, except a cancellation
// of the request's own context, which is answered with nothing.
type SourceLister interface {
	Sources(ctx context.Context, environment string) (SourceList, error)
}

// ErrEnvironmentNotFound is wrapped by a SourceLister's error for an unknown
// environment.
var ErrEnvironmentNotFound = errors.New("api: no such environment")

// RegistrationLister lists the registration files. An error is a 500, except a
// cancellation of the request's own context, which is answered with nothing.
type RegistrationLister interface {
	Registrations(ctx context.Context) (RegistrationList, error)
}

// Explainer computes the detail of one path of an analysis. The a it receives
// has nil Endpoints and nil Findings.
type Explainer interface {
	Explain(ctx context.Context, a model.Analysis, k model.PathKey) (model.PathDetail, error)
}

// ErrExplainUnavailable is returned by an Explainer that can no longer
// compute the detail of an analysis.
var ErrExplainUnavailable = errors.New("api: the inputs behind the analysis can no longer be used")

// Options are what NewHandler needs; every field but Registrations is required.
type Options struct {
	// Analyses is where analyses and their paths are read from.
	Analyses AnalysisReader
	// Environments supplies the list listEnvironments returns.
	Environments EnvironmentLister
	// Sources supplies the list listSources returns.
	Sources SourceLister
	// Registrations supplies what listRegistrations returns; nil means there is
	// no registrations folder, so the list is empty.
	Registrations RegistrationLister
	// Explainer computes the detail getPathDetail returns.
	Explainer Explainer
	// ExplainTimeout bounds one Explain call; it must be positive.
	ExplainTimeout time.Duration
	// Log receives the errors behind 500 responses.
	Log *slog.Logger
}

// NewHandler returns the handler of the HTTP/JSON API: one ServeMux behind a
// small router, so a later middleware wraps the whole API at this single
// point. Every request the mux does not match is answered with a problem body:
// 404 route-not-found for an unknown or unclean path (never a redirect), 405
// method-not-allowed with "Allow: GET, HEAD" for another method on a known path.
func NewHandler(o Options) (http.Handler, error) {
	if o.Analyses == nil || o.Environments == nil || o.Sources == nil || o.Explainer == nil || o.Log == nil || o.ExplainTimeout <= 0 {
		return nil, errors.New("api: Analyses, Environments, Sources, Explainer and Log are required and ExplainTimeout must be positive")
	}
	h := &handler{
		o:     o,
		edges: recent.Cache[[]Edge]{Bound: keptEdges, Size: func(edges []Edge) int { return 1 + len(edges) }},
		turns: make(turns, summaryTurns(debug.SetMemoryLimit(-1), runtime.GOMAXPROCS(0))),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/reasons", h.listReasons)
	mux.HandleFunc("GET /api/v1/environments", h.listEnvironments)
	mux.HandleFunc("GET /api/v1/environments/{environment}/sources", h.listSources)
	mux.HandleFunc("GET /api/v1/registrations", h.listRegistrations)
	mux.HandleFunc("GET /api/v1/analyses", h.listAnalyses)
	mux.HandleFunc("GET /api/v1/analyses/{id}", h.getAnalysis)
	mux.HandleFunc("GET /api/v1/analyses/{id}/paths", h.listPaths)
	mux.HandleFunc("GET /api/v1/analyses/{id}/paths/detail", h.getPathDetail)
	return &router{mux: mux, h: h}, nil
}

type handler struct {
	o Options
	// summaries shares one getAnalysis run per analysis, turns bounds how many
	// work at once, and edges keeps what they counted: a stored analysis never
	// changes.
	summaries recent.Runs[[]byte]
	turns     turns
	edges     recent.Cache[[]Edge]
}

// router puts problem bodies on what the mux would answer with text/plain or
// a redirect.
type router struct {
	mux *http.ServeMux
	h   *handler
}

func (rt *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The escaped path: an escaped %2E or %2F is a value, not a segment.
	p := r.URL.EscapedPath()
	if c := path.Clean(p); c != p && c+"/" != p {
		rt.h.routeNotFound(w)
		return
	}
	if _, pattern := rt.mux.Handler(r); pattern == "" {
		rt.unmatched(w, r)
		return
	}
	rt.mux.ServeHTTP(w, r)
}

// unmatched answers 405 when the path is a route for GET, else 404.
func (rt *router) unmatched(w http.ResponseWriter, r *http.Request) {
	get := r.Clone(r.Context())
	get.Method = http.MethodGet
	if _, pattern := rt.mux.Handler(get); pattern != "" {
		w.Header().Set("Allow", "GET, HEAD")
		rt.h.writeProblem(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "This path answers GET and HEAD only.")
		return
	}
	rt.h.routeNotFound(w)
}

func (h *handler) routeNotFound(w http.ResponseWriter) {
	h.writeProblem(w, http.StatusNotFound, codeRouteNotFound, "No API operation has this path.")
}

func (h *handler) listReasons(w http.ResponseWriter, r *http.Request) {
	h.writeJSON(w, "listReasons", http.StatusOK, Reasons())
}

func (h *handler) listEnvironments(w http.ResponseWriter, r *http.Request) {
	const op = "listEnvironments"
	envs, err := h.o.Environments.Environments(r.Context())
	if err != nil {
		h.readFailed(w, r, op, err)
		return
	}
	items := slices.Clone(envs)
	if items == nil {
		items = []Environment{}
	}
	slices.SortFunc(items, func(a, b Environment) int { return cmp.Compare(a.Name, b.Name) })
	h.writeJSON(w, op, http.StatusOK, EnvironmentList{Items: items})
}
