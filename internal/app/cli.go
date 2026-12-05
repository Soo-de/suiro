package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/version"
)

// Exit codes of the suiro CLI.
const (
	// ExitOK: the analysis is done and no finding stops a pull request.
	ExitOK = 0
	// ExitBlocked: a new finding of a block-mode rule is violated or unverifiable.
	ExitBlocked = 1
	// ExitNoResult: a usage error, or nothing analyzed.
	ExitNoResult = 2
	// ExitPartial: the analysis is not done, so it is not a clean result.
	ExitPartial = 3
	// ExitPending is reserved for the server path; local mode never returns it.
	ExitPending = 4
)

// StatusError carries the exit code of a run whose messages are already written.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// ExitCode maps RunCLI's result to the process exit code: ExitOK for nil, the
// code of a StatusError, and ExitNoResult for any other error.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var status *StatusError
	if errors.As(err, &status) {
		return status.Code
	}
	return ExitNoResult
}

// RunCLI runs one suiro command line. It returns nil or a *StatusError, having
// already written every message; under ExitNoResult stdout holds nothing.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		// The exit code is what the caller acts on; a failed write to stderr adds nothing.
		_ = usage(stderr)
		return &StatusError{Code: ExitNoResult}
	}
	switch args[0] {
	case "analyze":
		return analyze(ctx, args[1:], stdout, stderr)
	case "version":
		if _, err := fmt.Fprintln(stdout, version.Version); err != nil {
			return fail(stderr, err)
		}
		return nil
	case "help", "-h", "--help":
		if err := usage(stdout); err != nil {
			return fail(stderr, err)
		}
		return nil
	default:
		_ = usage(stderr)
		return fail(stderr, fmt.Errorf("unknown command %q", args[0]))
	}
}

// fail reports why there is no result.
func fail(stderr io.Writer, err error) error {
	_, _ = fmt.Fprintln(stderr, "suiro:", err)
	return &StatusError{Code: ExitNoResult}
}

func usage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Usage: suiro <command>

Commands:
  analyze   analyze a bundle file in process (local mode); see suiro analyze -h
  version   print the build version
  help      show this help
`)
	return err
}

// localNote is the table's "local mode" row without a --profile.
const localNote = "no cluster profile, rule set or before side (see suiro analyze -h)"

// The values of --format.
const (
	formatTable = "table"
	formatJSON  = "json"
)

const analyzeHelp = `Usage: suiro analyze --bundle <file> [--format table|json] [--explain <path key>]

Analyzes a bundle file (the JSON of one model.Bundle) in process with the
Kubernetes adapters and prints the analysis. Local mode is a test and output
tool; asking the server is the real path. From a source checkout,
"make bundles" writes one bundle per conformance scenario into bin/bundles/.

Local mode knows no cluster profile, rule set or before side and ignores
those the bundle carries: a NetworkPolicy step that would block is
undetermined (policy-enforcement-unknown), so no path is denied, no
forbidden or hygiene rule is checked and every finding is new. Sources of
kind aws are not read.

Flags:
  --bundle <file>       bundle to analyze (required)
  --format table|json   output format (default table)
  --explain <path key>  print one path's chains instead of the analysis:
                        "<source> → <destination> : <protocol>/<ports>" from a
                        row of the paths table ("->" is accepted for "→")

Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the bundle cannot be read, is invalid or
     cannot be analyzed
  3  the analysis is partial: some input was unusable, so it is not clean
`

type analyzeFlags struct {
	bundle string
	// dir, registrations and environment select the folder input.
	dir           string
	registrations string
	environment   string
	profile       string
	format        string
	// explain is the path key as given; nil without --explain.
	explain *string
}

// parseAnalyzeFlags returns flag.ErrHelp when help is asked for.
func parseAnalyzeFlags(args []string) (analyzeFlags, error) {
	var f analyzeFlags
	set := flag.NewFlagSet("analyze", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&f.bundle, "bundle", "", "")
	set.StringVar(&f.format, "format", formatTable, "")
	set.Func("explain", "", func(key string) error {
		f.explain = &key
		return nil
	})
	if err := set.Parse(args); err != nil {
		return f, err
	}
	if set.NArg() > 0 {
		return f, fmt.Errorf("unexpected argument %q", set.Arg(0))
	}
	if f.bundle == "" {
		return f, errors.New("--bundle is required")
	}
	if f.format != formatTable && f.format != formatJSON {
		return f, fmt.Errorf("--format %q is neither %s nor %s", f.format, formatTable, formatJSON)
	}
	return f, nil
}

func analyze(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags, err := parseAnalyzeFlags(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		if _, err := io.WriteString(stdout, analyzeHelp); err != nil {
			return fail(stderr, err)
		}
		return nil
	case err != nil:
		failed := fail(stderr, err)
		_, _ = io.WriteString(stderr, analyzeHelp)
		return failed
	}
	b, err := loadBundle(flags.bundle, stderr)
	if err != nil {
		return fail(stderr, err)
	}
	analyzer, err := localAnalyzer()
	if err != nil {
		return fail(stderr, err)
	}
	if flags.explain != nil {
		if err := explain(ctx, analyzer, b, *flags.explain, flags.format, stdout); err != nil {
			return fail(stderr, err)
		}
		return nil
	}
	a, err := analyzer.Analyze(ctx, b)
	if err != nil {
		return fail(stderr, err)
	}
	if flags.format == formatJSON {
		err = writeJSON(stdout, a)
	} else {
		err = writeAnalysisTable(stdout, a, localNote)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return finish(analysisExit(a), stderr)
}

// explain prints the chains of the one path of b that key names; "->" may
// stand for the arrow of model.PathKey's written form.
func explain(ctx context.Context, analyzer core.Analyzer, b model.Bundle, key, format string, stdout io.Writer) error {
	k, err := model.ParsePathKey(strings.Replace(key, " -> ", " → ", 1))
	if err != nil {
		return err
	}
	d, err := analyzer.Explain(ctx, b, k)
	if err != nil {
		return err
	}
	if format == formatJSON {
		return writeJSON(stdout, d)
	}
	return writeDetailTable(stdout, d)
}

// loadBundle reads file as local mode analyzes it, and says on stderr when
// that leaves part of it out.
func loadBundle(file string, stderr io.Writer) (model.Bundle, error) {
	data, err := os.ReadFile(file) //nolint:gosec // the user names the file to read
	if err != nil {
		return model.Bundle{}, err
	}
	read, err := readBundle(bytes.NewReader(data))
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%s: %w", file, err)
	}
	local, ignored, err := localBundle(read, localLimits, nil)
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%s: %w", file, err)
	}
	if ignored {
		// A lost notice does not change the result.
		_, _ = fmt.Fprintln(stderr, "suiro: local mode ignores the bundle's cluster profile, rule set and before side")
	}
	return local, nil
}

// writeJSON writes v indented, followed by a newline. Nothing is written when
// v cannot be encoded.
func writeJSON(w io.Writer, v any) error {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// finish returns the exit code of a printed analysis as RunCLI's result, and
// says on stderr why it is not ExitOK.
func finish(code int, stderr io.Writer) error {
	var why string
	switch code {
	case ExitOK:
		return nil
	case ExitBlocked:
		why = "a new finding of a block-mode rule fails"
	case ExitPartial:
		why = "the analysis is partial, so it is not a clean result; see its problems"
	}
	// The exit code is what the caller acts on; a failed write to stderr adds nothing.
	_, _ = fmt.Fprintln(stderr, "suiro:", why)
	return &StatusError{Code: code}
}

// analysisExit is the exit code of a finished analysis: ExitBlocked when a
// finding stops a pull request, else ExitPartial unless the analysis is done,
// else ExitOK.
func analysisExit(a model.Analysis) int {
	blocks := func(f model.Finding) bool {
		return f.New && f.Mode == model.ModeBlock && (f.Status == model.Violated || f.Status == model.Unverifiable)
	}
	switch {
	case slices.ContainsFunc(a.Findings, blocks):
		return ExitBlocked
	case a.Status != model.AnalysisDone:
		return ExitPartial
	}
	return ExitOK
}
