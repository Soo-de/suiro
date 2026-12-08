package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"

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

type remoteFlags struct {
	server, format        string
	environment, analysis string           // as given
	id                    model.AnalysisID // --analysis parsed; 0 with --environment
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
		if given.Name != "format" && given.Value.String() == "" {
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
	case s.Status != model.AnalysisDone:
		return code, fmt.Sprintf("the analysis status is %s, so it is not a clean result; see its problems", plain(string(s.Status)))
	case newer:
		return ExitPartial, "a newer attempt of the environment did not succeed, so its baseline is not a clean result"
	}
	return ExitOK, ""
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

func analysisSegment(id model.AnalysisID) string {
	return strconv.FormatInt(int64(id), 10)
}
