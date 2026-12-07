package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrSchemaTooNew is wrapped by Open when the schema holds a migration this
// build does not know.
var ErrSchemaTooNew = errors.New("postgres: the database schema is newer than this build")

// lockMigrate is the advisory lock that lets one server migrate at a time
// ("suiromig").
const lockMigrate int64 = 0x7375_6972_6f6d_6967

var migrationName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

type migration struct {
	version int
	name    string // the file name
	sql     string
}

// loadMigrations returns the .sql files of fsys sorted by version. It errors
// on a badly named one and unless the versions are exactly 1..n with n ≥ 1.
func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("postgres: migrations: %w", err)
	}
	var all []migration
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".sql" {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("postgres: migrations: %q is not named NNNN_<what>.sql", e.Name())
		}
		version, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, fmt.Errorf("postgres: migrations: %q: %w", e.Name(), err)
		}
		sql, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("postgres: migrations: %w", err)
		}
		all = append(all, migration{version: version, name: e.Name(), sql: string(sql)})
	}
	if len(all) == 0 {
		return nil, errors.New("postgres: migrations: no .sql files")
	}
	slices.SortFunc(all, func(a, b migration) int { return cmp.Compare(a.version, b.version) })
	for i, m := range all {
		if m.version != i+1 {
			return nil, fmt.Errorf("postgres: migrations: %q: expected version %04d (a gap or a duplicate)", m.name, i+1)
		}
	}
	return all, nil
}

// migrate applies what of all the schema does not hold yet, in one
// transaction: a failure leaves the schema as it was.
func migrate(ctx context.Context, pool *pgxpool.Pool, all []migration) error {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockMigrate); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version integer PRIMARY KEY,
			applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		var current int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
			return err
		}
		if current > len(all) {
			return fmt.Errorf("%w: the database is at version %d, this build knows %d", ErrSchemaTooNew, current, len(all))
		}
		for _, m := range all[current:] {
			// The simple protocol runs a file of several statements.
			if _, err := tx.Exec(ctx, m.sql, pgx.QueryExecModeSimpleProtocol); err != nil {
				return fmt.Errorf("file %s: %w", m.name, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, m.version); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrSchemaTooNew) {
		return fail(ctx, "migrate", err)
	}
	return err
}
