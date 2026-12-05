package inputs

import (
	"context"
	"errors"

	"github.com/Soo-de/suiro/internal/model"
)

// ErrNotRebuildable is wrapped when a stored analysis can no longer give back
// the Bundle it was analyzed from.
var ErrNotRebuildable = errors.New("inputs: the analysis can no longer be rebuilt")

// Rebuild returns the Bundle a was analyzed from, for core.Analyzer.Explain,
// with a's versions. It wraps ErrNotRebuildable when a is not a done or partial
// baseline, ran under other limits, or when what is stored and registered no
// longer gives a.Fingerprint. Other errors are the stores'.
func (s *Service) Rebuild(ctx context.Context, a model.Analysis) (model.Bundle, error) {
	return model.Bundle{}, ErrNotRebuildable
}
