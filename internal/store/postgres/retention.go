package postgres

import (
	"context"
	"time"
)

const (
	// bodyGrace is how long a body is kept after its last use, for a run that
	// has loaded or saved it and not stored its analysis yet.
	bodyGrace = 24 * time.Hour
	// bodyTouch is how old a body's last use must be for a load to record a
	// new one.
	bodyTouch = time.Hour
	// deleteBatch is the most rows one delete statement takes.
	deleteBatch = 50
)

// Each delete takes a cutoff and a batch size and returns how many rows it
// removed. It skips the rows another transaction has locked.
const (
	// deleteMaps removes the baselines older than both the newest completed one
	// that precedes the cutoff and the tenth newest completed one, per
	// environment. Without both, an environment loses nothing.
	deleteMaps = `
WITH kept AS (
    SELECT e.environment, replaced.id AS replaced, tenth.id AS tenth
    FROM (SELECT DISTINCT environment FROM analyses WHERE kind = 'baseline') e
    CROSS JOIN LATERAL (
        SELECT id FROM analyses WHERE environment = e.environment AND kind = 'baseline'
            AND status IN ('done', 'partial') AND created_at < $1
        ORDER BY id DESC LIMIT 1) replaced
    CROSS JOIN LATERAL (
        SELECT id FROM analyses WHERE environment = e.environment AND kind = 'baseline'
            AND status IN ('done', 'partial')
        ORDER BY id DESC OFFSET 9 LIMIT 1) tenth
), expired AS (
    SELECT a.id FROM analyses a JOIN kept k ON k.environment = a.environment
    WHERE a.kind = 'baseline' AND a.id < least(k.replaced, k.tenth)
    ORDER BY a.id LIMIT $2
    FOR UPDATE OF a SKIP LOCKED
), gone AS (
    DELETE FROM analyses USING expired WHERE analyses.id = expired.id RETURNING 1
)
SELECT count(*) FROM gone`

	// deleteRecords keeps a record while its map is there. Its analysis and
	// paths events go by cascade.
	deleteRecords = `
WITH expired AS (
    SELECT r.id FROM analysis_records r
    WHERE r.created_at < $1 AND NOT EXISTS (SELECT 1 FROM analyses a WHERE a.id = r.id)
    ORDER BY r.id LIMIT $2
    FOR UPDATE OF r SKIP LOCKED
), gone AS (
    DELETE FROM analysis_records r USING expired WHERE r.id = expired.id RETURNING 1
)
SELECT count(*) FROM gone`

	// deleteSourceEvents keeps the newest event of each source, with which the
	// next state is compared.
	deleteSourceEvents = `
WITH expired AS (
    SELECT e.id FROM events e
    WHERE e.kind = 'source' AND e.at < $1 AND EXISTS (SELECT 1 FROM events n WHERE n.kind = 'source'
        AND n.environment = e.environment AND n.source = e.source AND n.id > e.id)
    ORDER BY e.id LIMIT $2
    FOR UPDATE OF e SKIP LOCKED
), gone AS (
    DELETE FROM events USING expired WHERE events.id = expired.id RETURNING 1
)
SELECT count(*) FROM gone`

	// deleteBodies removes unused bodies with their reads and counts the
	// bodies. A save or load that used a body meanwhile has moved its
	// last_used_at, which the row lock checks again.
	deleteBodies = `
WITH latest AS (
    SELECT DISTINCT ON (source, pull_request) digest FROM reads
    ORDER BY source, pull_request, id DESC
), unused AS (
    SELECT b.digest FROM read_bodies b
    WHERE b.last_used_at < $1
      AND NOT EXISTS (SELECT 1 FROM analysis_inputs i WHERE i.digest = b.digest)
      AND NOT EXISTS (SELECT 1 FROM latest WHERE latest.digest = b.digest)
    LIMIT $2
    FOR UPDATE OF b SKIP LOCKED
), gone AS (
    DELETE FROM read_bodies USING unused WHERE read_bodies.digest = unused.digest
    RETURNING read_bodies.digest
), history AS (
    DELETE FROM reads USING gone WHERE reads.digest = gone.digest
)
SELECT count(*) FROM gone`
)

// now is the store's clock at the precision timestamps are stored with, so
// that stored times and cutoffs compare exactly.
func (s *Store) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

// Retention says how long results are kept; 0 keeps that part for good.
type Retention struct {
	// Maps counts from when a newer completed baseline replaced the map.
	Maps time.Duration
	// Events is the age at which records and events go. A record stays while
	// its map does.
	Events time.Duration
}

// Deleted counts what DeleteExpired removed.
type Deleted struct{ Maps, Records, SourceEvents, Bodies int64 }

// DeleteExpired removes the maps, then the records with their events, then old
// source events, then the read bodies nothing needs. Each batch commits on its
// own, so an error leaves earlier batches deleted; the counts say how much is
// gone. Any number of servers may run it at once, beside saves and loads.
func (s *Store) DeleteExpired(ctx context.Context, keep Retention) (Deleted, error) {
	var out Deleted
	if err := done(ctx); err != nil {
		return out, err
	}
	now := s.now()
	// In this order: a record stays while its map does, and a body while a map
	// rests on it.
	for _, step := range []struct {
		what   string
		run    bool
		query  string
		cutoff time.Time
		count  *int64
	}{
		{"maps", keep.Maps > 0, deleteMaps, now.Add(-keep.Maps), &out.Maps},
		{"records", keep.Events > 0, deleteRecords, now.Add(-keep.Events), &out.Records},
		{"source events", keep.Events > 0, deleteSourceEvents, now.Add(-keep.Events), &out.SourceEvents},
		{"read bodies", keep.Maps > 0, deleteBodies, now.Add(-bodyGrace), &out.Bodies},
	} {
		if !step.run {
			continue
		}
		if err := s.deleteInBatches(ctx, step.query, step.cutoff, step.count); err != nil {
			return out, fail(ctx, "delete expired "+step.what, err)
		}
	}
	return out, nil
}

// deleteInBatches runs one of the delete statements until a batch is not full,
// adding what each committed batch removed to count.
func (s *Store) deleteInBatches(ctx context.Context, query string, cutoff time.Time, count *int64) error {
	for {
		var n int64
		if err := s.pool.QueryRow(ctx, query, cutoff, deleteBatch).Scan(&n); err != nil {
			return err
		}
		*count += n
		if n < deleteBatch {
			return nil
		}
	}
}
