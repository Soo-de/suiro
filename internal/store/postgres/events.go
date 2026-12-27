package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// insertEvents writes what a, saved as id at created, changed according to its
// Transition.
func insertEvents(ctx context.Context, tx pgx.Tx, id int64, created time.Time, a model.Analysis) error {
	t := a.Transition
	if t == nil {
		return nil
	}
	causes, err := encodeCauses(t.Causes)
	if err != nil {
		return err
	}
	environment := []byte(a.Environment)
	// Only a status other than the previous baseline's is a change.
	_, err = tx.Exec(ctx, `INSERT INTO events (at, environment, kind, analysis_id, before, after, causes)
		SELECT $1, $2, 'analysis', $3, p.status, $4, $5
		FROM (SELECT (SELECT status FROM analysis_records
			WHERE environment = $2 AND kind = 'baseline' AND id < $3
			ORDER BY id DESC LIMIT 1) AS status) p
		WHERE p.status IS DISTINCT FROM $4`,
		created, environment, id, string(a.Status), causes)
	if err != nil {
		return err
	}
	return insertPathsEvent(ctx, tx, id, created, environment, causes, t)
}

// insertPathsEvent writes the endpoints t added and the verdicts it changed, or
// that they could not be compared; nothing when there is neither.
func insertPathsEvent(ctx context.Context, tx pgx.Tx, id int64, created time.Time, environment, causes []byte,
	t *model.Transition,
) error {
	// added stays NULL when nothing was compared; a compared event has an
	// array even when empty, so the two never look alike.
	var added [][]byte
	var format, dictionary any
	var packets []model.PathPacket
	if !t.Incomparable {
		if len(t.Added) == 0 && len(t.Verdicts.Packets) == 0 {
			return nil
		}
		added = make([][]byte, len(t.Added))
		for i, key := range t.Added {
			added[i] = []byte(key)
		}
		if len(t.Verdicts.Packets) > 0 {
			format, dictionary, packets = t.Verdicts.Format, t.Verdicts.Dictionary, t.Verdicts.Packets
		}
	}
	var event int64
	err := tx.QueryRow(ctx, `INSERT INTO events
		(at, environment, kind, analysis_id, causes, path_format, path_dictionary, added)
		VALUES ($1, $2, 'paths', $3, $4, $5, $6, $7) RETURNING id`,
		created, environment, id, causes, format, dictionary, added).Scan(&event)
	if err != nil {
		return err
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"event_path_sets"}, []string{"event_id", "source", "body"},
		pgx.CopyFromSlice(len(packets), func(i int) ([]any, error) {
			return []any{event, []byte(packets[i].Source), packets[i].Data}, nil
		}))
	return err
}

// encodeCauses returns the JSON array of causes, empty rather than null.
func encodeCauses(causes []model.Cause) ([]byte, error) {
	if len(causes) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal(causes)
}

// insertSourceEvents compares the given states ($3, $4, $5, one row each) with
// the last event of every source of the environment; a source only that side
// has is no longer registered.
const insertSourceEvents = `WITH last AS (
		SELECT DISTINCT ON (source) source, after FROM events
		WHERE kind = 'source' AND environment = $2 ORDER BY source, id DESC
	), now AS (
		SELECT * FROM unnest($3::bytea[], $4::text[], $5::json[]) AS n (source, state, causes)
	)
	INSERT INTO events (at, environment, kind, source, before, after, causes)
	SELECT $1, $2, 'source', coalesce(n.source, l.source), l.after, n.state,
		coalesce(n.causes, '[{"kind":"registration"}]')
	FROM now n FULL JOIN last l ON l.source = n.source
	WHERE l.after IS DISTINCT FROM n.state AND n.state IS DISTINCT FROM ''
	ORDER BY 4`

// SaveSourceStates records, in one statement, an event for every source whose
// state differs from its last event. It takes the lock of the saves, so event
// IDs follow their times.
func (s *Store) SaveSourceStates(ctx context.Context, environment string, states []store.SourceStatus) error {
	if err := done(ctx); err != nil {
		return err
	}
	sources := make([][]byte, len(states))
	values := make([]string, len(states))
	causes := make([][]byte, len(states))
	for i, st := range states {
		var err error
		sources[i], values[i] = []byte(st.Source), string(st.State)
		if causes[i], err = encodeCauses([]model.Cause{st.Cause}); err != nil {
			return fmt.Errorf("postgres: save source states: %w", err)
		}
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockSaveAnalysis); err != nil {
			return err
		}
		at := s.clock().UTC().Truncate(time.Microsecond)
		_, err := tx.Exec(ctx, insertSourceEvents, at, []byte(environment), sources, values, causes)
		return err
	})
	if err != nil {
		return fail(ctx, "save source states", err)
	}
	return nil
}
