package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/postgres"
)

// liveStore is what live mode keeps its reads and analyses in.
type liveStore interface {
	store.ReadStore
	store.AnalysisStore
}

// Only a store that pings gates readiness.
var _ pinger = (*postgres.Store)(nil)

// openLiveStore returns the store live.DatabaseURL selects and the function
// that closes it: PostgreSQL, opened and migrated, or an in-memory store when
// the URL is empty. Neither its error nor its log lines quote the URL.
func openLiveStore(ctx context.Context, live config.LiveMode, log *slog.Logger) (liveStore, func(), error) {
	if live.DatabaseURL == "" {
		log.WarnContext(ctx, "no SUIRO_DATABASE_URL; results are kept in memory and lost on restart")
		return memory.New(time.Now), func() {}, nil
	}
	pg, err := postgres.Open(ctx, live.DatabaseURL, time.Now)
	if err != nil {
		return nil, nil, fmt.Errorf("SUIRO_DATABASE_URL: %w", err)
	}
	log.InfoContext(ctx, "results are stored in PostgreSQL")
	return pg, pg.Close, nil
}
