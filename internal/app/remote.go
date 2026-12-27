package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
)

// The flag descriptions the server commands share.
const (
	remoteServerFlags = `  --server <url>          the server: http://<host>[:<port>] or https://...
                          (default SUIRO_SERVER_URL, else http://localhost:8080)
  --format table|json     output format (default table); json prints the
                          server's answer as it is, indented
`
	remoteSelectFlags = `  --environment <name>    environment to read (see suiro environments)
  --analysis <id>         analysis to read, by its id
`
)

const environmentsHelp = `Usage: suiro environments [--server <url>] [--format table|json]

Lists the environments of a running server, each with its baseline
analysis in force and, when a newer baseline attempt did not succeed, that
attempt. An environment the server has not analyzed yet has neither.

Flags:
` + remoteServerFlags + `
Exit codes:
  0  the list is printed
  2  usage error, or no result: the server cannot be reached or answers
     with an error
`

const summaryHelp = `Usage: suiro summary (--environment <name> | --analysis <id>)
                     [--server <url>] [--format table|json]

Prints an analysis a running server has stored: its status, its paths
counted by verdict and by pair of groups (the workloads of a namespace, or
one endpoint), its findings and its problems.

--environment reads the environment's baseline in force, or its newest
attempt when it has no baseline yet. When a newer attempt did not succeed,
stderr names it, and the baseline is then not a clean result.

Flags:
` + remoteSelectFlags + remoteServerFlags + `
Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the server cannot be reached, answers with
     an error, or has no such environment or analysis
  3  the analysis is partial or failed, or a newer attempt of the
     environment did not succeed, so it is not clean
  4  pending: the environment has no analysis yet, so it is not clean
`

const pathsHelp = `Usage: suiro paths (--environment <name> | --analysis <id>) <scope> [<filters>]
                   [--limit <n>] [--cursor <next>] [--server <url>]
                   [--format table|json]

Lists one page of the paths of an analysis a running server has stored, in
the order and with the columns of the paths table of suiro analyze. The
scope is one or more of --namespace, --endpoint, --source and
--destination; --ports and --verdict filter it further, and every flag
given must hold. When more paths follow, stderr says how to read the next
page.

--environment reads the environment's baseline in force, or its newest
attempt when it has no baseline yet. When a newer attempt did not succeed,
stderr names it.

Flags:
` + remoteSelectFlags + `  --namespace <name>      a workload end of the path is in this namespace;
                          may be given more than once
  --endpoint <key>        either end of the path is this endpoint
  --source <key>          the source is this endpoint
  --destination <key>     the destination is this endpoint
  --ports <ports>         the path's ports overlap these: tcp/5432, udp/53
                          or tcp/30000-32767
  --verdict <verdict>     allow, deny, placement or unknown; may be given
                          more than once
  --limit <n>             paths per page, 1 to 1000 (default 200)
  --cursor <next>         the next page, as stderr gave it; the other flags
                          must stay the same
` + remoteServerFlags + `
Exit codes:
  0  the page is printed
  2  usage error, or no result: the server cannot be reached, answers with
     an error, or has no such environment, analysis or endpoint
  3  the analysis failed, so it has no paths and is not clean
  4  pending: the environment has no analysis yet, so it is not clean
`

const explainHelp = `Usage: suiro explain (--environment <name> | --analysis <id>) --path <path key>
                     [--server <url>] [--format table|json]

Prints one path's chains as a running server computes them from the inputs
of its analysis, as suiro analyze --explain prints them in local mode.

--environment reads the environment's baseline in force, or its newest
attempt when it has no baseline yet. When a newer attempt did not succeed,
stderr names it.

When the analysis is partial, stderr says so and lists its problems that carry a reason of the path.

Flags:
` + remoteSelectFlags + `  --path <path key>       "<source> → <destination> : <protocol>/<ports>"
                          from a row of suiro paths ("->" is accepted for "→")
` + remoteServerFlags + `
Exit codes:
  0  the path is printed
  2  usage error, or no result: the server cannot be reached, answers with
     an error (no such path, or its detail cannot be computed now), or has
     no such environment or analysis
  3  the analysis failed, so it has no paths and is not clean
  4  pending: the environment has no analysis yet, so it is not clean
`

const analysesHelp = `Usage: suiro analyses [--environment <name>] [--kind baseline|pr] [--repo <url>]
                      [--pull-request <n>] [--limit <n>] [--cursor <next>]
                      [--server <url>] [--format table|json]

Lists the analyses a running server has stored, newest first, one short row
each: its paths counted by verdict and its new findings. Every filter given
must hold. When more analyses follow, stderr says how to read the next page.

The counts are "-" for an analysis that is neither done nor partial, which
is never clean. NEW FINDINGS is "not compared" when there was no previous
result to compare with.

Flags:
  --environment <name>    analyses of this environment
  --kind baseline|pr      analyses of this kind
  --repo <url>            analyses of pull requests on this repository
  --pull-request <n>      analyses of pull requests with this number
  --limit <n>             analyses per page, 1 to 1000 (default 200)
  --cursor <next>         the next page, as stderr gave it; the other flags
                          must stay the same
` + remoteServerFlags + `
Exit codes:
  0  the list is printed
  2  usage error, or no result: the server cannot be reached or answers
     with an error
`

type remoteFlags struct {
	server, format        string
	environment, analysis string           // as given
	id                    model.AnalysisID // --analysis parsed; 0 with --environment

	// The scope, filters and page of paths, as given.
	namespaces, verdicts                                stringsFlag
	endpoint, source, destination, ports, limit, cursor string
	// The filters of analyses that are its own, as given.
	kind, repo, pullRequest string

	path string        // explain's --path as given
	key  model.PathKey // path parsed
}

// stringsFlag is a flag that may be given more than once.
type stringsFlag []string

func (s *stringsFlag) String() string { return strings.Join(*s, ",") }

func (s *stringsFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// parseRemoteFlags parses server command name's flags; more registers the
// command's own, and selects adds --environment and --analysis. It returns
// flag.ErrHelp for -h.
func parseRemoteFlags(name string, args []string, selects bool, more func(*flag.FlagSet, *remoteFlags)) (remoteFlags, error) {
	var f remoteFlags
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&f.server, "server", "", "")
	set.StringVar(&f.format, "format", formatTable, "")
	if selects {
		set.StringVar(&f.environment, "environment", "", "")
		set.StringVar(&f.analysis, "analysis", "", "")
	}
	if more != nil {
		more(set, &f)
	}
	if err := set.Parse(args); err != nil {
		return f, err
	}
	if set.NArg() > 0 {
		return f, fmt.Errorf("unexpected argument %q", set.Arg(0))
	}
	if err := checkValues(set); err != nil {
		return f, err
	}
	if selects {
		if err := checkSelectors(&f); err != nil {
			return f, err
		}
	}
	return f, checkFormat(f.format)
}

// checkValues rejects an empty value, which is not an absent flag (see
// checkInputFlags). --format has its own message.
func checkValues(set *flag.FlagSet) error {
	var empty error
	set.Visit(func(given *flag.Flag) {
		list, repeated := given.Value.(*stringsFlag)
		if given.Name != "format" && (given.Value.String() == "" || repeated && slices.Contains(*list, "")) {
			empty = fmt.Errorf("--%s needs a value", given.Name)
		}
	})
	return empty
}

// checkSelectors requires one of --environment and --analysis, and sets f.id.
func checkSelectors(f *remoteFlags) error {
	switch {
	case f.environment == "" && f.analysis == "":
		return errors.New("--environment or --analysis is required")
	case f.environment != "" && f.analysis != "":
		return errors.New("--environment and --analysis exclude each other")
	case f.analysis == "":
		return nil
	}
	// Only the plain decimal form, so the ID in the request is the one typed.
	n, err := strconv.ParseInt(f.analysis, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != f.analysis {
		return fmt.Errorf("--analysis %q is not an analysis id (a positive whole number)", f.analysis)
	}
	f.id = model.AnalysisID(n)
	return nil
}

// remoteCommand is a command that reads a server's results.
type remoteCommand struct {
	help  string
	parse func(args []string) (remoteFlags, error)
	run   func(ctx context.Context, c *serverClient, f remoteFlags, stdout, stderr io.Writer) error
}

var environmentsCommand = remoteCommand{
	help: environmentsHelp,
	parse: func(args []string) (remoteFlags, error) {
		return parseRemoteFlags("environments", args, false, nil)
	},
	run: runEnvironments,
}

var summaryCommand = remoteCommand{
	help: summaryHelp,
	parse: func(args []string) (remoteFlags, error) {
		return parseRemoteFlags("summary", args, true, nil)
	},
	run: runSummary,
}

var pathsCommand = remoteCommand{
	help:  pathsHelp,
	parse: parsePathsFlags,
	run:   runPaths,
}

var explainCommand = remoteCommand{
	help:  explainHelp,
	parse: parseExplainFlags,
	run:   runExplain,
}

var analysesCommand = remoteCommand{
	help:  analysesHelp,
	parse: parseAnalysesFlags,
	run:   runAnalyses,
}

// parseAnalysesFlags leaves every value to the server, as parsePathsFlags does.
func parseAnalysesFlags(args []string) (remoteFlags, error) {
	return parseRemoteFlags("analyses", args, false, func(set *flag.FlagSet, f *remoteFlags) {
		set.StringVar(&f.environment, "environment", "", "")
		set.StringVar(&f.kind, "kind", "", "")
		set.StringVar(&f.repo, "repo", "", "")
		set.StringVar(&f.pullRequest, "pull-request", "", "")
		set.StringVar(&f.limit, "limit", "", "")
		set.StringVar(&f.cursor, "cursor", "", "")
	})
}

// parsePathsFlags requires a scope. The server checks the values of the
// filters and the page, and its answer says what is wrong with them.
func parsePathsFlags(args []string) (remoteFlags, error) {
	f, err := parseRemoteFlags("paths", args, true, func(set *flag.FlagSet, f *remoteFlags) {
		set.Var(&f.namespaces, "namespace", "")
		set.Var(&f.verdicts, "verdict", "")
		set.StringVar(&f.endpoint, "endpoint", "", "")
		set.StringVar(&f.source, "source", "", "")
		set.StringVar(&f.destination, "destination", "", "")
		set.StringVar(&f.ports, "ports", "", "")
		set.StringVar(&f.limit, "limit", "", "")
		set.StringVar(&f.cursor, "cursor", "", "")
	})
	if err != nil {
		return f, err
	}
	if len(f.namespaces) == 0 && f.endpoint == "" && f.source == "" && f.destination == "" {
		return f, errors.New("paths needs a scope: --namespace, --endpoint, --source or --destination")
	}
	return f, nil
}

func parseExplainFlags(args []string) (remoteFlags, error) {
	f, err := parseRemoteFlags("explain", args, true, func(set *flag.FlagSet, f *remoteFlags) {
		set.StringVar(&f.path, "path", "", "")
	})
	if err != nil {
		return f, err
	}
	if f.path == "" {
		return f, errors.New("--path is required")
	}
	if f.key, err = parsePathKey(f.path); err != nil {
		return f, fmt.Errorf("--path: %w", err)
	}
	return f, nil
}

// runRemote runs cmd. No request is sent unless the flags and the server
// address are valid.
func runRemote(ctx context.Context, cfg config.CLI, cmd remoteCommand, args []string, stdout, stderr io.Writer) error {
	f, err := cmd.parse(args)
	if err != nil {
		return stopAtFlags(err, cmd.help, stdout, stderr)
	}
	base, err := serverAddress(cfg, f.server)
	if err != nil {
		return fail(stderr, err)
	}
	c := newServerClient(base)
	defer c.hc.CloseIdleConnections()
	return cmd.run(ctx, c, f, stdout, stderr)
}

// resolveAnalysis returns the analysis f names: --analysis as is, or
// --environment's baseline in force, else its newest attempt. newer is set when
// a newer attempt exists beside the baseline. For an environment whose newest
// attempt is not its baseline, a note on stderr names that attempt. An
// environment with neither is a *pendingError.
func resolveAnalysis(ctx context.Context, c *serverClient, f remoteFlags, stderr io.Writer) (id model.AnalysisID, newer bool, err error) {
	if f.environment == "" {
		return f.id, false, nil
	}
	// The API gives this list no cursor parameter, so it is one page.
	list, _, err := fetch[api.EnvironmentList](ctx, c, nil, "environments")
	if err != nil {
		return 0, false, err
	}
	i := slices.IndexFunc(list.Items, func(e api.Environment) bool { return e.Name == f.environment })
	if i < 0 {
		return 0, false, fmt.Errorf("the server has no environment %q; suiro environments lists them", f.environment)
	}
	baseline, attempt := list.Items[i].Baseline, list.Items[i].LatestAttempt
	// A lost note does not change the result; the exit code still tells.
	switch {
	case baseline != nil && attempt != nil:
		_, _ = fmt.Fprintf(stderr, "suiro: environment %q: its newest attempt, analysis %d, is %s; analysis %d is its baseline in force\n",
			f.environment, attempt.ID, plain(string(attempt.Status)), baseline.ID)
		return baseline.ID, true, nil
	case baseline != nil:
		return baseline.ID, false, nil
	case attempt != nil:
		_, _ = fmt.Fprintf(stderr, "suiro: environment %q has no baseline yet; analysis %d is its newest attempt, which is %s\n",
			f.environment, attempt.ID, plain(string(attempt.Status)))
		return attempt.ID, false, nil
	}
	return 0, false, &pendingError{environment: f.environment}
}

// pendingError says an environment has no analysis yet.
type pendingError struct{ environment string }

func (e *pendingError) Error() string {
	return fmt.Sprintf("environment %q has no analysis yet (pending), so there is no result and it is not clean", e.environment)
}

// serverFail reports why a server command printed nothing.
func serverFail(stderr io.Writer, err error) error {
	var pending *pendingError
	if errors.As(err, &pending) {
		return exitWith(ExitPending, err.Error(), stderr)
	}
	var answered *serverError
	if errors.As(err, &answered) && answered.code == codeAnalysisFailed {
		return exitWith(ExitPartial, err.Error(), stderr)
	}
	return fail(stderr, err)
}

// summaryExit is the exit code of a printed summary and why it is not ExitOK.
// newer is resolveAnalysis's.
func summaryExit(s api.AnalysisSummary, newer bool) (code int, why string) {
	code = analysisExit(model.Analysis{Status: s.Status, Findings: s.Findings})
	switch {
	case code == ExitBlocked:
		return code, whyBlocked
	case s.Status == model.AnalysisPartial:
		return code, whyPartial
	case s.Status == model.AnalysisFailed && !slices.ContainsFunc(s.Problems, analysisLevelProblem):
		return code, "the analysis failed and its cause is only in the server log"
	case s.Status != model.AnalysisDone:
		return code, fmt.Sprintf("the analysis status is %s, so it is not a clean result; see its problems", plain(string(s.Status)))
	case newer:
		return ExitPartial, "a newer attempt of the environment did not succeed, so its baseline is not a clean result"
	}
	return ExitOK, ""
}

// analysisLevelProblem reports whether p names why a whole analysis failed.
func analysisLevelProblem(p model.Problem) bool {
	return p.Reason == model.ReasonAnalysisTimeout || p.Reason == model.ReasonAnalysisLimit
}

// writeAnswer prints a server's answer: body itself as JSON, else the table.
func writeAnswer(w io.Writer, format string, body []byte, table func(io.Writer) error) error {
	if format == formatJSON {
		return writeBody(w, body)
	}
	return table(w)
}

func runEnvironments(ctx context.Context, c *serverClient, f remoteFlags, stdout, stderr io.Writer) error {
	list, body, err := fetch[api.EnvironmentList](ctx, c, nil, "environments")
	if err != nil {
		return serverFail(stderr, err)
	}
	err = writeAnswer(stdout, f.format, body, func(w io.Writer) error { return writeEnvironmentTable(w, list.Items) })
	if err != nil {
		return fail(stderr, err)
	}
	return nil
}

func runSummary(ctx context.Context, c *serverClient, f remoteFlags, stdout, stderr io.Writer) error {
	id, newer, err := resolveAnalysis(ctx, c, f, stderr)
	if err != nil {
		return serverFail(stderr, err)
	}
	s, body, err := fetch[api.AnalysisSummary](ctx, c, nil, "analyses", analysisSegment(id))
	if err != nil {
		return serverFail(stderr, err)
	}
	err = writeAnswer(stdout, f.format, body, func(w io.Writer) error { return writeSummaryTable(w, s) })
	if err != nil {
		return fail(stderr, err)
	}
	code, why := summaryExit(s, newer)
	return exitWith(code, why, stderr)
}

// pathsQuery is f's scope, filters and page as listPaths takes them.
func pathsQuery(f remoteFlags) url.Values {
	q := url.Values{}
	for _, namespace := range f.namespaces {
		q.Add("namespace", namespace)
	}
	for _, verdict := range f.verdicts {
		q.Add("verdict", verdict)
	}
	for name, value := range map[string]string{
		"endpoint": f.endpoint, "source": f.source, "destination": f.destination,
		"ports": f.ports, "limit": f.limit, "cursor": f.cursor,
	} {
		if value != "" {
			q.Set(name, value)
		}
	}
	return q
}

func runPaths(ctx context.Context, c *serverClient, f remoteFlags, stdout, stderr io.Writer) error {
	id, _, err := resolveAnalysis(ctx, c, f, stderr)
	if err != nil {
		return serverFail(stderr, err)
	}
	list, body, err := fetch[api.PathList](ctx, c, pathsQuery(f), "analyses", analysisSegment(id), "paths")
	if err != nil {
		return serverFail(stderr, err)
	}
	err = writeAnswer(stdout, f.format, body, func(w io.Writer) error { return writePathTable(w, list.Items) })
	if err != nil {
		return fail(stderr, err)
	}
	if list.Next != "" {
		// By ID, so the next page reads this analysis even if the baseline moves on.
		_, _ = fmt.Fprintf(stderr, "suiro: more paths follow; for the next page use --analysis %d --cursor %s with the same other flags\n",
			id, plain(list.Next))
	}
	return nil
}

func runExplain(ctx context.Context, c *serverClient, f remoteFlags, stdout, stderr io.Writer) error {
	id, _, err := resolveAnalysis(ctx, c, f, stderr)
	if err != nil {
		return serverFail(stderr, err)
	}
	query := url.Values{
		"source":      {string(f.key.Source)},
		"destination": {string(f.key.Destination)},
		"ports":       {portsOf(f.key)},
	}
	d, body, err := fetch[model.PathDetail](ctx, c, query, "analyses", analysisSegment(id), "paths", "detail")
	if err != nil {
		return serverFail(stderr, err)
	}
	s, _, err := fetch[api.AnalysisSummary](ctx, c, nil, "analyses", analysisSegment(id))
	if err != nil {
		return serverFail(stderr, err)
	}
	err = writeAnswer(stdout, f.format, body, func(w io.Writer) error { return writeDetailTable(w, d) })
	if err != nil {
		return fail(stderr, err)
	}
	writePartialNote(stderr, s.Status, s.Problems, d.Reasons)
	return nil
}

func runAnalyses(ctx context.Context, c *serverClient, f remoteFlags, stdout, stderr io.Writer) error {
	q := url.Values{}
	for name, value := range map[string]string{
		"environment": f.environment, "kind": f.kind, "repoURL": f.repo, "pullRequest": f.pullRequest,
		"limit": f.limit, "cursor": f.cursor,
	} {
		if value != "" {
			q.Set(name, value)
		}
	}
	list, body, err := fetch[api.AnalysisList](ctx, c, q, "analyses")
	if err != nil {
		return serverFail(stderr, err)
	}
	err = writeAnswer(stdout, f.format, body, func(w io.Writer) error { return writeAnalysesTable(w, list.Items) })
	if err != nil {
		return fail(stderr, err)
	}
	if list.Next != "" {
		_, _ = fmt.Fprintf(stderr, "suiro: more analyses follow; for the next page use --cursor %s with the same other flags\n",
			plain(list.Next))
	}
	return nil
}

func analysisSegment(id model.AnalysisID) string {
	return strconv.FormatInt(int64(id), 10)
}
