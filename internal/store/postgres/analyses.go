package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

const (
	defaultPageLimit = 200
	// lockSaveAnalysis is the advisory lock that serializes saves: each takes
	// its ID and reads its clock while holding it ("suiroana").
	lockSaveAnalysis int64 = 0x7375_6972_6f61_6e61
)

// analysisRows is what SaveAnalysis encodes before its transaction.
type analysisRows struct {
	document []byte
	// endpoints and paths lack the analysis ID, which the insert returns.
	endpoints [][]any
	paths     [][]any
}

// SaveAnalysis stores a in one transaction and returns its new ID. It stores
// nothing and errors when a fails a.Validate or has a Kind or Status the model
// does not define.
func (s *Store) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	if err := done(ctx); err != nil {
		return 0, err
	}
	if err := a.Validate(); err != nil {
		return 0, fmt.Errorf("postgres: save analysis: %w", err)
	}
	rows, err := encodeAnalysis(a)
	if err != nil {
		return 0, fmt.Errorf("postgres: save analysis: %w", err)
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		id, err = s.insertAnalysis(ctx, tx, a, rows)
		return err
	})
	if err != nil {
		return 0, fail(ctx, "save analysis", err)
	}
	return model.AnalysisID(id), nil
}

// encodeAnalysis does the encoding before the transaction, so the lock is not
// held for it.
func encodeAnalysis(a model.Analysis) (analysisRows, error) {
	var out analysisRows
	for _, e := range a.Endpoints {
		out.endpoints = append(out.endpoints, endpointRow(e))
	}
	for _, p := range a.Paths {
		row, err := pathRow(p)
		if err != nil {
			return analysisRows{}, err
		}
		out.paths = append(out.paths, row)
	}

	a.ID, a.CreatedAt = 0, time.Time{}
	// The paths have rows of their own; the document only keeps null apart
	// from an empty list.
	if a.Paths != nil {
		a.Paths = []model.Path{}
	}
	var err error
	out.document, err = json.Marshal(a)
	return out, err
}

// endpointColumns names the values of an endpointRow, in order.
var endpointColumns = []string{"key", "namespace", "node_groups"}

// endpointRow is what a PathFilter asks about one endpoint.
func endpointRow(e model.Endpoint) []any {
	var namespace any
	if e.Kind == model.EndpointKindWorkload && e.Namespace != "" {
		namespace = []byte(e.Namespace)
	}
	var groups []string
	for _, c := range e.Classes {
		if c.NodeGroup != "" {
			groups = append(groups, c.NodeGroup)
		}
	}
	return []any{[]byte(e.Key), namespace, byteStrings(groups)}
}

// pathColumns names the values of a pathRow, in order.
var pathColumns = []string{"source", "destination", "protocol", "port_from", "port_to", "verdict", "path"}

// pathRow is one path's key and verdict, and the whole path as JSON.
func pathRow(p model.Path) ([]any, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return []any{
		[]byte(p.Key.Source), []byte(p.Key.Destination), []byte(p.Key.Ports.Protocol),
		int32(p.Key.Ports.From), int32(p.Key.Ports.To), string(p.Verdict), data,
	}, nil
}

// byteStrings is values as a bytea[] argument: empty, never NULL.
func byteStrings(values []string) [][]byte {
	out := make([][]byte, len(values))
	for i, v := range values {
		out[i] = []byte(v)
	}
	return out
}

// insertAnalysis writes rows and returns the new ID.
func (s *Store) insertAnalysis(ctx context.Context, tx pgx.Tx, a model.Analysis, rows analysisRows) (int64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockSaveAnalysis); err != nil {
		return 0, err
	}
	// Read under the lock, so CreatedAt follows ID order.
	created := s.clock().UTC().Truncate(time.Microsecond)

	var repoURL, number any
	if pr := a.PullRequest; pr != nil {
		repoURL, number = []byte(pr.RepoURL), int64(pr.Number)
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO analyses
		(environment, kind, status, fingerprint, pr_repo_url, pr_number, created_at, document)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		[]byte(a.Environment), string(a.Kind), string(a.Status), []byte(a.Fingerprint),
		repoURL, number, created, rows.document).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := copyRows(ctx, tx, id, "analysis_endpoints", endpointColumns, rows.endpoints); err != nil {
		return 0, err
	}
	return id, copyRows(ctx, tx, id, "analysis_paths", pathColumns, rows.paths)
}

// copyRows copies rows into table, each led by the analysis ID.
func copyRows(ctx context.Context, tx pgx.Tx, id int64, table string, columns []string, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	source := pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
		return append([]any{id}, rows[i]...), nil
	})
	_, err := tx.CopyFrom(ctx, pgx.Identifier{table}, append([]string{"analysis_id"}, columns...), source)
	return err
}

// selectAnalysis reads one analysis and its paths in one statement, so a
// reader never sees one without the other.
const selectAnalysis = `SELECT a.id, a.created_at, a.document,
	(SELECT json_agg(p.path ORDER BY p.source, p.destination, p.protocol, p.port_from)
	 FROM analysis_paths p WHERE p.analysis_id = a.id)
	FROM analyses a `

// Analysis returns the analysis with this ID, or store.ErrNotFound. It costs
// one query: the document plus every path row.
func (s *Store) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	a, err := s.load(ctx, selectAnalysis+`WHERE a.id = $1`, int64(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Analysis{}, fmt.Errorf("postgres: analysis %d: %w", id, store.ErrNotFound)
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

// load runs a selectAnalysis query. It returns pgx.ErrNoRows bare, for the
// caller to name what was not found, and only while ctx is live.
func (s *Store) load(ctx context.Context, query string, args ...any) (model.Analysis, error) {
	var (
		id              int64
		created         time.Time
		document, paths []byte
	)
	err := s.pool.QueryRow(ctx, query, args...).Scan(&id, &created, &document, &paths)
	if errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
		return model.Analysis{}, pgx.ErrNoRows
	}
	if err != nil {
		return model.Analysis{}, fail(ctx, "load analysis", err)
	}
	var a model.Analysis
	if err := json.Unmarshal(document, &a); err != nil {
		return model.Analysis{}, fmt.Errorf("postgres: analysis %d: %w", id, err)
	}
	// NULL means no path rows: the document's null or [] stands.
	if paths != nil {
		if err := json.Unmarshal(paths, &a.Paths); err != nil {
			return model.Analysis{}, fmt.Errorf("postgres: analysis %d: paths: %w", id, err)
		}
	}
	a.ID, a.CreatedAt = model.AnalysisID(id), created.UTC()
	return a, nil
}

// Paths returns one page of the paths of analysis id that f keeps, in
// canonical order, after p.After. A zero p.Limit means 200. It errors on a
// negative limit, and with store.ErrNotFound on an unknown ID.
//
// It reads path rows in key order from the page start and stops after limit+1
// kept ones. A namespace filter and a node-group filter each add two sets of
// the analysis's matching endpoints, one for the source test and one for the
// destination test; PostgreSQL hashes a set while it fits work_mem and scans
// it per path row beyond that. An empty page asks once whether the analysis
// exists.
func (s *Store) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	if err := done(ctx); err != nil {
		return store.PathPage{}, err
	}
	if p.Limit < 0 {
		return store.PathPage{}, errors.New("postgres: negative page limit")
	}
	limit := cmp.Or(p.Limit, defaultPageLimit)
	// One row past the page tells whether more follow.
	fetch := limit
	if fetch < math.MaxInt {
		fetch++
	}

	query, args := pathsQuery(id, f, p.After, fetch)
	// A failed query reports its error through the rows.
	rows, _ := s.pool.Query(ctx, query, args...)
	paths, err := pgx.CollectRows(rows, scanPath)
	if err != nil {
		return store.PathPage{}, fail(ctx, "paths", err)
	}
	if len(paths) == 0 {
		if err := s.mustExist(ctx, id); err != nil {
			return store.PathPage{}, err
		}
		return store.PathPage{Paths: []model.Path{}}, nil
	}
	if len(paths) > limit {
		return store.PathPage{Paths: paths[:limit], More: true}, nil
	}
	return store.PathPage{Paths: paths}, nil
}

func scanPath(row pgx.CollectableRow) (model.Path, error) {
	var (
		data []byte
		path model.Path
	)
	if err := row.Scan(&data); err != nil {
		return path, err
	}
	err := json.Unmarshal(data, &path)
	return path, err
}

// mustExist errors with store.ErrNotFound when there is no analysis id.
func (s *Store) mustExist(ctx context.Context, id model.AnalysisID) error {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM analyses WHERE id = $1)`, int64(id)).Scan(&exists)
	if err != nil {
		return fail(ctx, "paths", err)
	}
	if !exists {
		return fmt.Errorf("postgres: analysis %d: %w", id, store.ErrNotFound)
	}
	return nil
}

// query is SQL built from constant fragments; every value is a bind parameter.
type query struct {
	sql  strings.Builder
	args []any
}

// bind adds value as a parameter and returns its placeholder.
func (q *query) bind(value any) string {
	q.args = append(q.args, value)
	return "$" + strconv.Itoa(len(q.args))
}

func (q *query) add(fragment string) {
	q.sql.WriteString(fragment)
}

// endsWhere keeps paths with an end among the endpoints of analysis id (a
// placeholder) for which condition holds.
func (q *query) endsWhere(id, condition string) {
	ends := `(SELECT e.key FROM analysis_endpoints e WHERE e.analysis_id = ` + id + ` AND ` + condition + `)`
	q.add(` AND (p.source IN ` + ends + ` OR p.destination IN ` + ends + `)`)
}

// endWhere keeps paths whose end column (p.source or p.destination) is among
// the endpoints of analysis id (a placeholder) for which condition holds.
func (q *query) endWhere(column, id, condition string) {
	q.add(` AND ` + column + ` IN (SELECT e.key FROM analysis_endpoints e WHERE e.analysis_id = ` + id + ` AND ` + condition + `)`)
}

// pathsQuery selects at most fetch paths of analysis id that f keeps, after
// the key after.
func pathsQuery(id model.AnalysisID, f store.PathFilter, after model.PathKey, fetch int) (string, []any) {
	q := &query{}
	analysis := q.bind(int64(id))
	q.add(`SELECT p.path FROM analysis_paths p WHERE p.analysis_id = ` + analysis)
	// The zero key sorts before every path.
	source, destination := q.bind([]byte(after.Source)), q.bind([]byte(after.Destination))
	protocol, port := q.bind([]byte(after.Ports.Protocol)), q.bind(int32(after.Ports.From))
	q.add(` AND (p.source, p.destination, p.protocol, p.port_from) > (` +
		source + `, ` + destination + `, ` + protocol + `, ` + port + `)`)
	if len(f.Namespaces) > 0 {
		q.endsWhere(analysis, `e.namespace = ANY(`+q.bind(byteStrings(f.Namespaces))+`)`)
	}
	if len(f.SourceNamespaces) > 0 {
		q.endWhere(`p.source`, analysis, `e.namespace = ANY(`+q.bind(byteStrings(f.SourceNamespaces))+`)`)
	}
	if len(f.DestinationNamespaces) > 0 {
		q.endWhere(`p.destination`, analysis, `e.namespace = ANY(`+q.bind(byteStrings(f.DestinationNamespaces))+`)`)
	}
	if len(f.NodeGroups) > 0 {
		q.endsWhere(analysis, `e.node_groups && `+q.bind(byteStrings(f.NodeGroups)))
	}
	if f.Endpoint != "" {
		end := q.bind([]byte(f.Endpoint))
		q.add(` AND (p.source = ` + end + ` OR p.destination = ` + end + `)`)
	}
	if f.Source != "" {
		q.add(` AND p.source = ` + q.bind([]byte(f.Source)))
	}
	if f.Destination != "" {
		q.add(` AND p.destination = ` + q.bind([]byte(f.Destination)))
	}
	if r := f.Ports; r != nil {
		q.add(` AND p.port_from <= ` + q.bind(int32(r.To)))
		q.add(` AND p.port_to >= ` + q.bind(int32(r.From)))
		if r.Protocol != model.ProtocolAll {
			q.add(` AND p.protocol = ` + q.bind([]byte(r.Protocol)))
		}
	}
	if len(f.Verdicts) > 0 {
		verdicts := make([]string, len(f.Verdicts))
		for i, v := range f.Verdicts {
			verdicts[i] = string(v)
		}
		// Compared as bytes: a filter value need not be valid text.
		q.add(` AND convert_to(p.verdict, 'UTF8') = ANY(` + q.bind(byteStrings(verdicts)) + `)`)
	}
	q.add(` ORDER BY p.source, p.destination, p.protocol, p.port_from LIMIT ` + q.bind(fetch))
	return q.sql.String(), q.args
}
