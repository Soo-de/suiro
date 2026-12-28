package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/packed"
)

const (
	// lockSaveAnalysis is the advisory lock that serializes saves: each takes
	// its ID and reads its clock while holding it ("suiroana").
	lockSaveAnalysis int64 = 0x7375_6972_6f61_6e61
	// defaultAnalysisLimit is the page size of Analyses for a zero limit.
	defaultAnalysisLimit = 200
)

// SaveAnalysis stores a in one transaction and returns its new ID. It stores
// nothing and errors when a fails pathset.Validate, which unpacks every row, or
// has an endpoint key that is not valid UTF-8, or a Kind or Status the model does
// not define.
func (s *Store) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	if err := done(ctx); err != nil {
		return 0, err
	}
	counts, err := packed.Validate(a)
	if err != nil {
		return 0, fmt.Errorf("postgres: save analysis: %w", err)
	}
	if err := packed.CheckKeys(a.Endpoints); err != nil {
		return 0, fmt.Errorf("postgres: save analysis: %w", err)
	}
	// Before the transaction, so the lock is not held for it.
	document, err := encodeAnalysis(a)
	if err != nil {
		return 0, fmt.Errorf("postgres: save analysis: %w", err)
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		id, err = s.insertAnalysis(ctx, tx, a, document, counts)
		return err
	})
	if err != nil {
		return 0, fail(ctx, "save analysis", err)
	}
	return model.AnalysisID(id), nil
}

// encodeAnalysis returns the stored document of a, which leaves out its ID,
// CreatedAt and Paths: those have columns and rows of their own.
func encodeAnalysis(a model.Analysis) ([]byte, error) {
	a.ID, a.CreatedAt = 0, time.Time{}
	return json.Marshal(a)
}

// insertAnalysis writes a, with document as its JSON, its short record with
// counts and its events, and returns the new ID.
func (s *Store) insertAnalysis(ctx context.Context, tx pgx.Tx, a model.Analysis, document []byte,
	counts store.AnalysisCounts,
) (int64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockSaveAnalysis); err != nil {
		return 0, err
	}
	// Read under the lock, so CreatedAt follows ID order.
	created := s.now()

	var repoURL, number any
	if pr := a.PullRequest; pr != nil {
		repoURL, number = []byte(pr.RepoURL), int64(pr.Number)
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO analyses
		(environment, kind, status, fingerprint, pr_repo_url, pr_number, created_at, document,
		path_format, path_dictionary)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
		[]byte(a.Environment), string(a.Kind), string(a.Status), []byte(a.Fingerprint),
		repoURL, number, created, document, a.Paths.Format, a.Paths.Dictionary).Scan(&id)
	if err != nil {
		return 0, err
	}
	packets := a.Paths.Packets
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"analysis_path_sets"}, []string{"analysis_id", "source", "body"},
		pgx.CopyFromSlice(len(packets), func(i int) ([]any, error) {
			return []any{id, []byte(packets[i].Source), packets[i].Data}, nil
		}))
	if err != nil {
		return 0, err
	}
	if err := insertInputs(ctx, tx, id, a.Inputs); err != nil {
		return 0, err
	}
	var previous any
	if t := a.Transition; t != nil && t.From != 0 {
		previous = int64(t.From)
	}
	_, err = tx.Exec(ctx, `INSERT INTO analysis_records
		(id, environment, kind, status, pr_repo_url, pr_number, created_at, tool_version, compared,
		paths_allow, paths_deny, paths_placement, paths_unknown, new_findings, previous_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		id, []byte(a.Environment), string(a.Kind), string(a.Status), repoURL, number, created,
		[]byte(a.ToolVersion), a.Base != 0,
		counts.Allow, counts.Deny, counts.Placement, counts.Unknown, counts.NewFindings, previous)
	if err != nil {
		return 0, err
	}
	return id, insertEvents(ctx, tx, id, created, a)
}

// insertInputs writes the reads analysis id rests on, whose bodies are kept as
// long as the analysis is.
func insertInputs(ctx context.Context, tx pgx.Tx, id int64, inputs []model.SnapshotRef) error {
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"analysis_inputs"},
		[]string{"analysis_id", "source", "pull_request", "digest"},
		pgx.CopyFromSlice(len(inputs), func(i int) ([]any, error) {
			in := inputs[i]
			return []any{id, []byte(in.Key.Source), int64(in.Key.PullRequest), []byte(in.Digest)}, nil
		}))
	return err
}

// selectAnalysis reads one analysis without its paths and changes.
const selectAnalysis = `SELECT a.id, a.created_at, a.document FROM analyses a `

// Analysis returns the analysis with this ID, without its paths and changes. It
// errors with store.ErrMapExpired when retention removed its map and with
// store.ErrNotFound on an unknown ID. It costs one query of one row. The Latest
// methods leave the paths and changes out too.
func (s *Store) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	a, err := s.load(ctx, selectAnalysis+`WHERE a.id = $1`, int64(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Analysis{}, fail(ctx, "load analysis", noMap(ctx, s.pool, id))
	}
	return a, err
}

// LatestBaseline returns the environment's newest done or partial baseline,
// or store.ErrNotFound. It costs as much as Analysis.
func (s *Store) LatestBaseline(ctx context.Context, environment string) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	a, err := s.load(ctx, selectAnalysis+`WHERE a.environment = $1 AND a.kind = 'baseline'
		AND a.status IN ('done', 'partial') ORDER BY a.id DESC LIMIT 1`, []byte(environment))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Analysis{}, fmt.Errorf("postgres: no baseline of %q: %w", environment, store.ErrNotFound)
	}
	return a, err
}

// LatestBaselineAttempt returns the environment's newest baseline analysis,
// whatever its status, or store.ErrNotFound.
func (s *Store) LatestBaselineAttempt(ctx context.Context, environment string) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	a, err := s.load(ctx, selectAnalysis+`WHERE a.environment = $1 AND a.kind = 'baseline'
		ORDER BY a.id DESC LIMIT 1`, []byte(environment))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Analysis{}, fmt.Errorf("postgres: no baseline analysis of %q: %w", environment, store.ErrNotFound)
	}
	return a, err
}

// LatestPullRequest returns the newest analysis of one pull request in
// environment, whatever its status, or store.ErrNotFound.
func (s *Store) LatestPullRequest(ctx context.Context, environment, repoURL string, number int) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	a, err := s.load(ctx, selectAnalysis+`WHERE a.environment = $1 AND a.kind = 'pr'
		AND a.pr_repo_url = $2 AND a.pr_number = $3 ORDER BY a.id DESC LIMIT 1`,
		[]byte(environment), []byte(repoURL), int64(number))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Analysis{}, fmt.Errorf("postgres: no analysis of pull request %s#%d in %q: %w",
			repoURL, number, environment, store.ErrNotFound)
	}
	return a, err
}

// selectRecords lists short records; a NULL parameter filters nothing.
const selectRecords = `SELECT id, created_at, environment, kind, status, pr_repo_url, pr_number,
		tool_version, compared,
		paths_allow, paths_deny, paths_placement, paths_unknown, new_findings
	FROM analysis_records
	WHERE ($1::bigint IS NULL OR id < $1)
		AND ($2::bytea IS NULL OR environment = $2)
		AND ($3::text IS NULL OR kind = $3)
		AND ($4::bytea IS NULL OR pr_repo_url = $4)
		AND ($5::bigint IS NULL OR pr_number = $5)
		AND (NOT $6 OR status IN ('done', 'partial'))
	ORDER BY id DESC LIMIT $7`

// Analyses returns the short records f keeps, newest first, below before; 0
// starts at the newest. A zero limit means 200, and a negative one is an error.
// It costs one query of analysis_records alone.
func (s *Store) Analyses(ctx context.Context, f store.AnalysisFilter, before model.AnalysisID, limit int) (store.AnalysisPage, error) {
	if err := done(ctx); err != nil {
		return store.AnalysisPage{}, err
	}
	if limit < 0 {
		return store.AnalysisPage{}, errors.New("postgres: negative analysis limit")
	}
	limit = cmp.Or(limit, defaultAnalysisLimit)

	var below, environment, kind, repoURL, number any
	if before != 0 {
		below = int64(before)
	}
	if f.Environment != "" {
		environment = []byte(f.Environment)
	}
	if f.Kind != "" {
		kind = string(f.Kind)
	}
	if f.RepoURL != "" {
		repoURL = []byte(f.RepoURL)
	}
	if f.PullRequest != 0 {
		number = int64(f.PullRequest)
	}
	// One row more than asked for says whether more follow.
	fetch := int64(min(limit, math.MaxInt-1)) + 1
	// A failed query reports its error through the rows.
	rows, _ := s.pool.Query(ctx, selectRecords, below, environment, kind, repoURL, number, f.Completed, fetch)
	records, err := pgx.CollectRows(rows, scanListed)
	if err != nil {
		return store.AnalysisPage{}, fail(ctx, "list analyses", err)
	}
	page := store.AnalysisPage{Records: records}
	if len(records) > limit {
		page.Records, page.More = records[:limit], true
	}
	return page, nil
}

// scanListed reads one row of selectRecords.
func scanListed(row pgx.CollectableRow) (store.AnalysisRecord, error) {
	var (
		r                                 store.AnalysisRecord
		id                                int64
		environment, repoURL, toolVersion []byte
		kind, status                      string
		number                            *int64
	)
	err := row.Scan(&id, &r.CreatedAt, &environment, &kind, &status, &repoURL, &number,
		&toolVersion, &r.Compared, &r.Allow, &r.Deny, &r.Placement, &r.Unknown, &r.NewFindings)
	r.ID, r.CreatedAt = model.AnalysisID(id), r.CreatedAt.UTC()
	r.Environment, r.Kind, r.Status = string(environment), model.AnalysisKind(kind), model.AnalysisStatus(status)
	r.RepoURL, r.ToolVersion = string(repoURL), string(toolVersion)
	if number != nil {
		r.PullRequest = int(*number)
	}
	return r, err
}

// load runs a selectAnalysis query. It returns pgx.ErrNoRows bare, for the
// caller to name what was not found, and only while ctx is live.
func (s *Store) load(ctx context.Context, query string, args ...any) (model.Analysis, error) {
	var (
		id       int64
		created  time.Time
		document []byte
	)
	err := s.pool.QueryRow(ctx, query, args...).Scan(&id, &created, &document)
	if errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
		return model.Analysis{}, pgx.ErrNoRows
	}
	if err != nil {
		return model.Analysis{}, fail(ctx, "load analysis", err)
	}
	var a model.Analysis
	if err := json.Unmarshal(document, &a); err != nil {
		// Only what the columns hold is known.
		return model.Analysis{ID: model.AnalysisID(id), CreatedAt: created.UTC()},
			fmt.Errorf("postgres: analysis %d: %w: %w", id, store.ErrUnreadable, err)
	}
	a.ID, a.CreatedAt = model.AnalysisID(id), created.UTC()
	return a, nil
}

// Paths returns one page of the paths of analysis id that f keeps, in
// canonical order, after p.After. A zero p.Limit means 200. It errors on a
// negative limit, with store.ErrMapExpired or store.ErrNotFound as Analysis
// does, and on any missing, damaged or foreign packet or dictionary that the
// page needs.
//
// An analysis not among the four opened last costs one query of its row and
// opening its dictionary, which grows with the analysis. The page then costs one
// query per batch of packets and decoding them (see packed.Analysis.Page), and
// an empty page asks once whether the analysis still exists.
func (s *Store) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	if err := done(ctx); err != nil {
		return store.PathPage{}, err
	}
	if p.Limit < 0 {
		return store.PathPage{}, errors.New("postgres: negative page limit")
	}
	key := strconv.FormatInt(int64(id), 10)
	a, err := s.opened.Get(ctx, key, func(ctx context.Context) (*packed.Analysis, error) {
		return s.openAnalysis(ctx, id)
	})
	if err != nil {
		return store.PathPage{}, fail(ctx, "paths", err)
	}

	// Kept apart, so that a failed query is returned as it is.
	var queryErr error
	page, err := a.Page(f, p, func(sources []model.EndpointKey) ([]model.PathPacket, error) {
		var packets []model.PathPacket
		packets, queryErr = s.packets(ctx, id, sources)
		return packets, queryErr
	})
	switch {
	case queryErr != nil:
		return store.PathPage{}, queryErr
	case err != nil:
		// The kept dictionary may be the wrong half of the mismatch.
		s.opened.Drop(key)
		return store.PathPage{}, fmt.Errorf("postgres: analysis %d: %w", id, unreadable(err))
	}
	// The dictionary may outlive the analysis.
	if len(page.Paths) == 0 {
		if err := s.mustExist(ctx, id); err != nil {
			return store.PathPage{}, err
		}
	}
	return page, nil
}

// PathSet returns the paths and changes of analysis id in packed form. It errors
// with store.ErrMapExpired or store.ErrNotFound as Analysis does, and when a
// packet is missing, altered or not of this analysis. It reads the whole set in one snapshot, opens the
// dictionary and checks every packet against it, decoding no rows.
func (s *Store) PathSet(ctx context.Context, id model.AnalysisID) (model.PathSet, error) {
	if err := done(ctx); err != nil {
		return model.PathSet{}, err
	}
	var set model.PathSet
	// One snapshot, so that a concurrent delete cannot look like damage.
	snapshot := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, s.pool, snapshot, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT path_format, path_dictionary FROM analyses WHERE id = $1`, int64(id)).
			Scan(&set.Format, &set.Dictionary)
		if errors.Is(err, pgx.ErrNoRows) {
			return noMap(ctx, tx, id)
		}
		if err != nil {
			return err
		}
		// A failed query reports its error through the rows.
		rows, _ := tx.Query(ctx,
			`SELECT source, body FROM analysis_path_sets WHERE analysis_id = $1 ORDER BY source`, int64(id))
		set.Packets, err = pgx.CollectRows(rows, scanPacket)
		return err
	})
	if err != nil {
		return model.PathSet{}, fail(ctx, "path set", err)
	}
	dictionary, err := pathset.Open(set.Format, set.Dictionary)
	if err == nil {
		err = dictionary.Verify(set.Packets)
	}
	if err != nil {
		return model.PathSet{}, fmt.Errorf("postgres: analysis %d: %w", id, unreadable(err))
	}
	return set, nil
}

func scanPacket(row pgx.CollectableRow) (model.PathPacket, error) {
	var source, body []byte
	err := row.Scan(&source, &body)
	return model.PathPacket{Source: model.EndpointKey(source), Data: body}, err
}

// unreadable adds store.ErrUnreadable to an error about stored path bytes that
// this build cannot read; any other error is returned as it is.
func unreadable(err error) error {
	if errors.Is(err, pathset.ErrDamaged) || errors.Is(err, pathset.ErrUnknownFormat) {
		return fmt.Errorf("%w: %w", store.ErrUnreadable, err)
	}
	return err
}

// openAnalysis loads and opens the dictionary of analysis id.
func (s *Store) openAnalysis(ctx context.Context, id model.AnalysisID) (*packed.Analysis, error) {
	var (
		document []byte
		set      model.PathSet
		stored   [][]byte
	)
	// One statement, so that the sources are those of the same snapshot.
	err := s.pool.QueryRow(ctx, `SELECT document, path_format, path_dictionary,
		ARRAY(SELECT p.source FROM analysis_path_sets p WHERE p.analysis_id = a.id)
		FROM analyses a WHERE a.id = $1`,
		int64(id)).Scan(&document, &set.Format, &set.Dictionary, &stored)
	if errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
		return nil, noMap(ctx, s.pool, id)
	}
	if err != nil {
		return nil, err
	}
	// The whole document, so that Paths refuses what Analysis refuses.
	var a model.Analysis
	if err := json.Unmarshal(document, &a); err != nil {
		return nil, fmt.Errorf("analysis %d: %w: %w", id, store.ErrUnreadable, err)
	}
	opened, err := packed.Open(a.Endpoints, set)
	if err != nil {
		return nil, fmt.Errorf("analysis %d: %w", id, unreadable(err))
	}
	sources := make([]model.EndpointKey, len(stored))
	for i, source := range stored {
		sources[i] = model.EndpointKey(source)
	}
	if err := opened.CheckSources(sources); err != nil {
		return nil, fmt.Errorf("analysis %d: %w", id, unreadable(err))
	}
	return opened, nil
}

// packets returns the stored packets of sources in analysis id, leaving out
// those there are none of. When some are because the map is gone, it returns
// the error of mustExist instead.
func (s *Store) packets(ctx context.Context, id model.AnalysisID, sources []model.EndpointKey) ([]model.PathPacket, error) {
	keys := make([][]byte, len(sources))
	for i, source := range sources {
		keys[i] = []byte(source)
	}
	// A failed query reports its error through the rows.
	rows, _ := s.pool.Query(ctx,
		`SELECT source, body FROM analysis_path_sets WHERE analysis_id = $1 AND source = ANY($2)`, int64(id), keys)
	packets, err := pgx.CollectRows(rows, scanPacket)
	if err != nil {
		return nil, fail(ctx, "paths", err)
	}
	if len(packets) < len(sources) {
		if err := s.mustExist(ctx, id); err != nil {
			return nil, err
		}
	}
	return packets, nil
}

// mustExist errors when there is no map of analysis id: with
// store.ErrMapExpired or store.ErrNotFound, as whyNoMap tells.
func (s *Store) mustExist(ctx context.Context, id model.AnalysisID) error {
	if err := whyNoMap(ctx, s.pool, id); err != nil {
		return fail(ctx, fmt.Sprintf("analysis %d", id), err)
	}
	return nil
}

// rowQuerier is the pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// whyNoMap returns nil when analysis id has its map, store.ErrMapExpired when
// only its record is left and store.ErrNotFound when neither is. One statement
// sees both tables, so a save committing meanwhile is never taken for expired.
func whyNoMap(ctx context.Context, q rowQuerier, id model.AnalysisID) error {
	var mapped, recorded bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM analyses WHERE id = $1),
		EXISTS (SELECT 1 FROM analysis_records WHERE id = $1)`, int64(id)).Scan(&mapped, &recorded)
	switch {
	case err != nil:
		return err
	case mapped:
		return nil
	case recorded:
		return store.ErrMapExpired
	}
	return store.ErrNotFound
}

// noMap is the error for an analysis whose row a query did not find. A save may
// have committed since, which makes it not found, as it was for that query.
func noMap(ctx context.Context, q rowQuerier, id model.AnalysisID) error {
	return fmt.Errorf("analysis %d: %w", id, cmp.Or(whyNoMap(ctx, q, id), store.ErrNotFound))
}
