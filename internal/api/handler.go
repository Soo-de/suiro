package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// AnalysisReader reads stored analyses.
type AnalysisReader interface {
	Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error)
	Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error)
}

// EnvironmentLister lists the environments the server shows.
type EnvironmentLister interface {
	Environments(ctx context.Context) ([]Environment, error)
}

// Explainer computes the detail of one path of an analysis.
type Explainer interface {
	Explain(ctx context.Context, a model.Analysis, k model.PathKey) (model.PathDetail, error)
}

// ErrExplainUnavailable is returned by an Explainer that can no longer
// compute the detail of an analysis.
var ErrExplainUnavailable = errors.New("api: the inputs behind the analysis can no longer be used")

// Options are what NewHandler needs; every field is required.
type Options struct {
	Analyses       AnalysisReader
	Environments   EnvironmentLister
	Explainer      Explainer
	ExplainTimeout time.Duration
	Log            *slog.Logger
}

// NewHandler returns the handler of the HTTP/JSON API.
func NewHandler(o Options) (http.Handler, error) {
	panic("api: not implemented")
}
