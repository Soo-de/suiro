// Package memory is an in-process store.AnalysisStore.
package memory

import (
	"context"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// Store keeps analyses in memory.
type Store struct{}

var _ store.AnalysisStore = (*Store)(nil)

// New returns an empty store whose CreatedAt times come from clock.
func New(clock func() time.Time) *Store { panic("memory: not implemented") }

// SaveAnalysis stores a and returns its new ID.
func (s *Store) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	panic("memory: not implemented")
}

// Analysis returns the analysis with this ID.
func (s *Store) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	panic("memory: not implemented")
}

// LatestBaseline returns the environment's newest done or partial baseline.
func (s *Store) LatestBaseline(ctx context.Context, environment string) (model.Analysis, error) {
	panic("memory: not implemented")
}

// LatestPullRequest returns the newest analysis of one pull request.
func (s *Store) LatestPullRequest(ctx context.Context, environment, repoURL string, number int) (model.Analysis, error) {
	panic("memory: not implemented")
}

// Paths returns one page of the paths of analysis id that f keeps.
func (s *Store) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	panic("memory: not implemented")
}
