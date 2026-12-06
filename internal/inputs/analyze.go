package inputs

import (
	"context"

	"github.com/Soo-de/suiro/internal/model"
)

// analyze runs the analyzer on b under the Service's one slot and the
// analysis deadline. It returns ctx.Err() when ctx ends while waiting for the
// slot; the deadline starts only once the slot is taken.
func (s *Service) analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	select {
	case s.slot <- struct{}{}:
	case <-ctx.Done():
		return model.Analysis{}, ctx.Err()
	}
	defer func() { <-s.slot }()
	actx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.analyzer.Analyze(actx, b)
}
