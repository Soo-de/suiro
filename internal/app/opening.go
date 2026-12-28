package app

import (
	"context"
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/recent"
)

// shareOpening makes callers that ask for one analysis while its rebuild runs
// share that run, its Bundle and its error; nothing is kept once it has ended.
// The run does not end with its callers (see recent.Runs); a caller whose
// context ends leaves with that context's error.
func shareOpening(
	rebuild func(context.Context, model.Analysis) (model.Bundle, error),
) func(context.Context, model.Analysis) (model.Bundle, error) {
	var openings recent.Runs[model.Bundle]
	return func(ctx context.Context, a model.Analysis) (model.Bundle, error) {
		return openings.Do(ctx, strconv.FormatInt(int64(a.ID), 10), func(ctx context.Context) (model.Bundle, error) {
			return rebuild(ctx, a)
		})
	}
}
