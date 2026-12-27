package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Soo-de/suiro/internal/store/postgres"
)

// retentionInterval is how often expired results are deleted.
const retentionInterval = 24 * time.Hour

// expirer deletes old results; the in-memory store is none.
type expirer interface {
	DeleteExpired(ctx context.Context, keep postgres.Retention) (postgres.Deleted, error)
}

var _ expirer = (*postgres.Store)(nil)

// runRetention deletes expired results now and then every retentionInterval,
// until ctx is done. A failure is logged and left to the next run.
func runRetention(ctx context.Context, st expirer, keep postgres.Retention, log *slog.Logger) {
	for {
		got, err := st.DeleteExpired(ctx, keep)
		if ctx.Err() != nil {
			return
		}
		counts := []any{"maps", got.Maps, "records", got.Records, "source_events", got.SourceEvents, "bodies", got.Bodies}
		if err != nil {
			log.ErrorContext(ctx, "deleting expired results failed", append([]any{"err", err}, counts...)...)
		} else {
			log.InfoContext(ctx, "expired results deleted", counts...)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retentionInterval):
		}
	}
}
