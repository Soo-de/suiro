package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/recent"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/packed"
)

var _ store.AnalysisStore = (*Store)(nil)

// connectTimeout bounds Open's check of the connection.
const connectTimeout = 15 * time.Second

// cachedAnalyses is how many opened analyses a Store keeps; one can hold tens of
// megabytes.
const cachedAnalyses = 4

// Store keeps results in one PostgreSQL schema. Create it with Open and end it
// with Close; it is safe for concurrent use.
type Store struct {
	pool  *pgxpool.Pool
	clock func() time.Time
	// opened serves Paths.
	opened recent.Cache[*packed.Analysis]
}

// Open connects to url, checks the connection within a connect timeout and
// applies the pending migrations in one transaction. clock gives the CreatedAt
// of saved analyses. It wraps ErrSchemaTooNew when a newer build migrated the
// schema. No error carries url or its password.
func Open(ctx context.Context, url string, clock func() time.Time) (*Store, error) {
	return open(ctx, url, clock, migrations.FS)
}

// open is Open over another migration set.
func open(ctx context.Context, url string, clock func() time.Time, fsys fs.FS) (*Store, error) {
	if err := done(ctx); err != nil {
		return nil, err
	}
	all, err := loadMigrations(fsys)
	if err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// Not wrapped: the driver's error can quote the string.
		return nil, errors.New("postgres: the connection string does not parse")
	}
	if cfg.ConnConfig.RuntimeParams["application_name"] == "" {
		cfg.ConnConfig.RuntimeParams["application_name"] = "suiro-server"
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fail(ctx, "connect", err)
	}
	if err := ping(ctx, pool); err != nil {
		pool.Close()
		return nil, fail(ctx, "connect", err)
	}
	if err := migrate(ctx, pool, all); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{
		pool: pool, clock: clock,
		opened: recent.Cache[*packed.Analysis]{Bound: cachedAnalyses},
	}, nil
}

func ping(ctx context.Context, pool *pgxpool.Pool) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	return pool.Ping(ctx)
}

// Ping reports whether the database answers before ctx is done. Its error
// carries no password, but may name the host, user and database.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fail(ctx, "ping", err)
	}
	return nil
}

// Close closes every connection, waiting for those in use. It is safe to call
// twice.
func (s *Store) Close() { s.pool.Close() }

// done returns ctx's error, wrapped, once ctx is done.
func done(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	return nil
}

// fail wraps a database error; once ctx is done it wraps ctx's error instead,
// so a cancelled call is never taken for what the driver made of it.
func fail(ctx context.Context, what string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	return fmt.Errorf("postgres: %s: %w", what, err)
}
