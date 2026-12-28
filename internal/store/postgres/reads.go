package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

var _ store.ReadStore = (*Store)(nil)

// dataCorrupted is the SQLSTATE of a damaged page or value.
const dataCorrupted = "XX001"

// readBody is what read_bodies holds once per digest, as JSON.
type readBody struct {
	Objects  []model.Object  `json:"objects"`
	Problems []model.Problem `json:"problems"`
}

// encodedRead is what SaveRead encodes before its transaction.
type encodedRead struct {
	body []byte
	// pullRequest is nil, stored as NULL, when the snapshot has none.
	pullRequest []byte
}

// SaveRead records snap, with its times to the microsecond. When the key's
// last saved read has the same digest and contract version, only that read's
// LastCompleteReadAt is set, to snap.ReadFinishedAt; otherwise a read is added.
// The first body saved under a digest is kept while it can be read, else
// replaced, and every save counts as a use of it. It stores nothing and errors
// when an object body is not valid JSON.
func (s *Store) SaveRead(ctx context.Context, snap model.Snapshot) error {
	if err := done(ctx); err != nil {
		return err
	}
	encoded, err := encodeRead(snap)
	if err != nil {
		return fmt.Errorf("postgres: save read: %w", err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return saveRead(ctx, tx, snap, encoded, s.now())
	})
	if err != nil {
		return fail(ctx, "save read", err)
	}
	return nil
}

func encodeRead(snap model.Snapshot) (encodedRead, error) {
	var out encodedRead
	var err error
	if out.body, err = json.Marshal(readBody{snap.Objects, snap.Problems}); err != nil {
		return encodedRead{}, err
	}
	if snap.PullRequest != nil {
		if out.pullRequest, err = json.Marshal(snap.PullRequest); err != nil {
			return encodedRead{}, err
		}
	}
	return out, nil
}

// saveRead is SaveRead inside its transaction.
func saveRead(ctx context.Context, tx pgx.Tx, snap model.Snapshot, encoded encodedRead, now time.Time) error {
	source, number := []byte(snap.Key.Source), int64(snap.Key.PullRequest)
	// One save per key at a time, so "the last read" holds until the commit.
	// The hash takes text, so it hashes the source's hex form.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), $2))`,
		source, number); err != nil {
		return err
	}
	if err := keepBody(ctx, tx, snap.Digest, encoded.body, now); err != nil {
		return err
	}
	var (
		last    int64
		digest  []byte
		version int
	)
	err := tx.QueryRow(ctx, `SELECT id, digest, contract_version FROM reads WHERE source = $1 AND pull_request = $2
		ORDER BY id DESC LIMIT 1`, source, number).Scan(&last, &digest, &version)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	finished := snap.ReadFinishedAt.Truncate(time.Microsecond)
	if err == nil && string(digest) == string(snap.Digest) && version == snap.ContractVersion {
		_, err = tx.Exec(ctx, `UPDATE reads SET last_complete_at = $2 WHERE id = $1`, last, finished)
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO reads (source, pull_request, pull_request_info, revision, digest,
		contract_version, read_started_at, read_finished_at, last_complete_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`,
		source, number, encoded.pullRequest, []byte(snap.Revision), []byte(snap.Digest),
		snap.ContractVersion, snap.ReadStartedAt.Truncate(time.Microsecond), finished)
	return err
}

// keepBody stores body under d, or records a use of the one there. A stored
// body that can be read is never replaced: saved analyses are rebuilt from its
// bytes, and bodies of one digest need not be equal byte for byte. The row lock
// keeps retention from deleting the body before the commit.
func keepBody(ctx context.Context, tx pgx.Tx, d model.Digest, body []byte, now time.Time) error {
	var other []byte // the stored body, when it is not body
	err := tx.QueryRow(ctx, `INSERT INTO read_bodies (digest, body, last_used_at) VALUES ($1, $2, $3)
		ON CONFLICT (digest) DO UPDATE SET last_used_at = excluded.last_used_at
		RETURNING CASE WHEN body = $2 THEN NULL ELSE body END`, []byte(d), body, now).Scan(&other)
	if err != nil || other == nil {
		return err
	}
	if _, err := decodeBody(other); err == nil {
		return nil
	}
	_, err = tx.Exec(ctx, `UPDATE read_bodies SET body = $2 WHERE digest = $1`, []byte(d), body)
	return err
}

// decodeBody reads a stored body. One it cannot read is replaced by the next
// save of its digest.
func decodeBody(data []byte) (readBody, error) {
	var content readBody
	err := json.Unmarshal(data, &content)
	return content, err
}

// LatestReads returns the last saved read of every key, sorted by Key.Source
// then Key.PullRequest; nil when nothing is saved. ReadAt is that read's
// ReadFinishedAt. It costs one pass over the stored reads, their history
// included.
func (s *Store) LatestReads(ctx context.Context) ([]store.ReadRecord, error) {
	if err := done(ctx); err != nil {
		return nil, err
	}
	// A failed query reports its error through the rows.
	rows, _ := s.pool.Query(ctx, `SELECT DISTINCT ON (source, pull_request) source, pull_request,
		pull_request_info, revision, digest, contract_version, read_finished_at, last_complete_at
		FROM reads ORDER BY source, pull_request, id DESC`)
	records, err := pgx.AppendRows([]store.ReadRecord(nil), rows, scanRecord)
	if err != nil {
		return nil, fail(ctx, "latest reads", err)
	}
	return records, nil
}

func scanRecord(row pgx.CollectableRow) (store.ReadRecord, error) {
	var (
		r                                     store.ReadRecord
		source, revision, digest, pullRequest []byte
	)
	err := row.Scan(&source, &r.Key.PullRequest, &pullRequest, &revision, &digest,
		&r.ContractVersion, &r.ReadAt, &r.LastCompleteReadAt)
	if err != nil {
		return store.ReadRecord{}, err
	}
	r.Key.Source, r.Revision, r.Digest = model.SourceID(source), string(revision), model.Digest(digest)
	r.ReadAt, r.LastCompleteReadAt = r.ReadAt.UTC(), r.LastCompleteReadAt.UTC()
	r.PullRequest, err = decodePullRequest(pullRequest)
	return r, err
}

// decodePullRequest returns nil for a NULL column.
func decodePullRequest(data []byte) (*model.PullRequest, error) {
	if data == nil {
		return nil, nil
	}
	var pr model.PullRequest
	if err := json.Unmarshal(data, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// Snapshot returns the last saved read of key whose digest is d, with Objects
// and Problems from the body kept for d; bodies are equal as JSON values, not
// byte for byte. It wraps store.ErrNotFound when key has no read with digest d
// or its body is gone, and store.ErrUnreadable when that read does not decode or
// PostgreSQL reports it corrupted.
// It costs one indexed row plus the size of the body, and at most once an hour
// an update that records the body as used, which keeps it from being deleted.
func (s *Store) Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	if err := done(ctx); err != nil {
		return model.Snapshot{}, err
	}
	// A statement of its own, before the read: it waits for a delete under way,
	// and the read then finds the body gone.
	now := s.now()
	if _, err := s.pool.Exec(ctx, `UPDATE read_bodies SET last_used_at = $2 WHERE digest = $1 AND last_used_at < $3`,
		[]byte(d), now, now.Add(-bodyTouch)); err != nil {
		return model.Snapshot{}, snapshotFailed(ctx, err)
	}
	snap := model.Snapshot{Key: key, Digest: d}
	var pullRequest, revision, body []byte
	err := s.pool.QueryRow(ctx, `SELECT r.pull_request_info, r.revision, r.contract_version,
		r.read_started_at, r.read_finished_at, b.body
		FROM reads r JOIN read_bodies b ON b.digest = r.digest
		WHERE r.source = $1 AND r.pull_request = $2 AND r.digest = $3
		ORDER BY r.id DESC LIMIT 1`, []byte(key.Source), int64(key.PullRequest), []byte(d)).
		Scan(&pullRequest, &revision, &snap.ContractVersion, &snap.ReadStartedAt, &snap.ReadFinishedAt, &body)
	if errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
		return model.Snapshot{}, fmt.Errorf("postgres: no read of %q (pull request %d) with digest %s: %w",
			key.Source, key.PullRequest, d, store.ErrNotFound)
	}
	if err != nil {
		return model.Snapshot{}, snapshotFailed(ctx, err)
	}
	snap.Revision = string(revision)
	snap.ReadStartedAt, snap.ReadFinishedAt = snap.ReadStartedAt.UTC(), snap.ReadFinishedAt.UTC()
	if snap.PullRequest, err = decodePullRequest(pullRequest); err != nil {
		return model.Snapshot{}, fmt.Errorf("postgres: snapshot: pull request of %s: %w: %w", d, store.ErrUnreadable, err)
	}
	content, err := decodeBody(body)
	if err != nil {
		return model.Snapshot{}, fmt.Errorf("postgres: snapshot: body of %s: %w: %w", d, store.ErrUnreadable, err)
	}
	snap.Objects, snap.Problems = content.Objects, content.Problems
	return snap, nil
}

// snapshotFailed is fail for a statement of Snapshot, which also meets damage
// that PostgreSQL itself finds.
func snapshotFailed(ctx context.Context, err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == dataCorrupted {
		err = fmt.Errorf("%w: %w", store.ErrUnreadable, err)
	}
	return fail(ctx, "snapshot", err)
}
