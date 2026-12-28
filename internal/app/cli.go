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
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/version"
)

// Exit codes of the suiro CLI.
const (
	// ExitOK: the analysis is done and no finding stops a pull request; a
	// command that prints no analysis printed its answer.
	ExitOK = 0
	// ExitBlocked: a new finding of a block-mode rule is violated or unverifiable.
	ExitBlocked = 1
	// ExitNoResult: a usage error, or nothing to show: the input cannot be
	// analyzed, or the server cannot be reached or answers with an error.
	ExitNoResult = 2
	// ExitPartial: the analysis is not done (partial or failed), or a newer
	// baseline attempt did not succeed, so it is not a clean result.
	ExitPartial = 3
	// ExitPending: the server has no analysis yet for what was asked, so it is
	// not a clean result; local mode never returns it.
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
// cfg holds the CLI's settings (config.LoadCLI); local mode ignores them.
func RunCLI(ctx context.Context, cfg config.CLI, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		// The exit code is what the caller acts on; a failed write to stderr adds nothing.
		_ = usage(stderr)
		return &StatusError{Code: ExitNoResult}
	}
	switch args[0] {
	case "analyze":
		return analyze(ctx, args[1:], stdout, stderr)
	case "environments":
		return runRemote(ctx, cfg, environmentsCommand, args[1:], stdout, stderr)
	case "summary":
		return runRemote(ctx, cfg, summaryCommand, args[1:], stdout, stderr)
	case "paths":
		return runRemote(ctx, cfg, pathsCommand, args[1:], stdout, stderr)
	case "explain":
		return runRemote(ctx, cfg, explainCommand, args[1:], stdout, stderr)
	case "analyses":
		return runRemote(ctx, cfg, analysesCommand, args[1:], stdout, stderr)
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
  analyze   analyze a bundle file or a folder in process (local mode); see suiro analyze -h
  version   print the build version
  help      show this help

Commands that read a running server's results (see suiro <command> -h):
  environments  list the environments and their analyses
  summary       print an analysis: status, path counts, findings, problems
  paths         list one page of an analysis's paths in a scope
  explain       print one path's chains
  analyses      list the stored analyses, newest first
`)
	return err
}

// The table's "local mode" row: without a profile, with --profile's and with
// the registration's.
const (
	localNote        = "no cluster profile, rule set or before side (see suiro analyze -h)"
	localProfileNote = "cluster profile from --profile; no rule set or before side (see suiro analyze -h)"
	localOwnNote     = "cluster profile from the environment's registration; no rule set or before side (see suiro analyze -h)"
)

// The values of --format.
const (
	formatTable = "table"
	formatJSON  = "json"
)

const analyzeHelp = `Usage: suiro analyze --bundle <file> [--profile <file>] [--format table|json]
                     [--explain <path key>]
       suiro analyze --dir <folder> --registrations <folder>
                     [--environment <name>] [--profile <file>] [--format table|json]
                     [--explain <path key>]

Analyzes a bundle file (the JSON of one model.Bundle), or the applications
of a registrations folder, read from a working tree, in process with the
Kubernetes adapters and prints the analysis. Local mode is a test and output
tool; asking the server is the real path. From a source checkout, "make
bundles" writes one bundle per conformance scenario into bin/bundles/.

With --dir the folder is read as one repository's working tree, files git
would ignore included, and every application the registrations folder lists
for the environment is rendered from it at its path, as git-collector
renders it from git. Every file of the registrations folder must load and
be in force, and the applications must be on one repository. Sources of
kind aws are not read, nor, with --dir, the cluster source.

Local mode knows no rule set or before side and ignores those a bundle
carries: no forbidden or hygiene rule is checked and every finding is new.
It knows a cluster profile only from --profile, which replaces any profile
a bundle carries, and with --dir from the environment's registration, which
is used instead of --profile; without one a NetworkPolicy step that would
block is undetermined (policy-enforcement-unknown), so no path is denied.

Flags:
  --bundle <file>         bundle to analyze
  --dir <folder>          folder to read instead of a bundle
  --registrations <folder>
                          registrations folder: one YAML file per environment
                          and per application (with --dir)
  --environment <name>    environment to analyze (with --dir; required when
                          the folder declares more than one)
  --profile <file>        cluster profile: YAML with the fields of the
                          server's cluster profile, as the Helm values hold it
  --format table|json     output format (default table)
  --explain <path key>    print one path's chains instead of the analysis:
                          "<source> → <destination> : <protocol>/<ports>" from a
                          row of the paths table ("->" is accepted for "→")

Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the input cannot be read, is invalid or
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
	set.StringVar(&f.dir, "dir", "", "")
	set.StringVar(&f.registrations, "registrations", "", "")
	set.StringVar(&f.environment, "environment", "", "")
	set.StringVar(&f.profile, "profile", "", "")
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
	if err := checkInputFlags(set, f); err != nil {
		return f, err
	}
	return f, checkFormat(f.format)
}

func checkFormat(format string) error {
	if format != formatTable && format != formatJSON {
		return fmt.Errorf("--format %q is neither %s nor %s", format, formatTable, formatJSON)
	}
	return nil
}

// stopAtFlags ends a command whose flags did not parse, err saying why: for
// flag.ErrHelp help goes to stdout, else the error and then help to stderr.
func stopAtFlags(err error, help string, stdout, stderr io.Writer) error {
	if errors.Is(err, flag.ErrHelp) {
		if _, err := io.WriteString(stdout, help); err != nil {
			return fail(stderr, err)
		}
		return nil
	}
	failed := fail(stderr, err)
	_, _ = io.WriteString(stderr, help)
	return failed
}

// checkInputFlags requires exactly one of --bundle and --dir with the flags
// that belong to it.
func checkInputFlags(set *flag.FlagSet, f analyzeFlags) error {
	// An empty value, as an unset shell variable gives, is not an absent flag.
	var empty error
	set.Visit(func(given *flag.Flag) {
		switch given.Name {
		case "bundle", "dir", "registrations", "environment", "profile":
			if given.Value.String() == "" {
				empty = fmt.Errorf("--%s needs a value", given.Name)
			}
		}
	})
	switch {
	case empty != nil:
		return empty
	case f.bundle == "" && f.dir == "":
		return errors.New("--bundle or --dir is required")
	case f.bundle != "" && f.dir != "":
		return errors.New("--bundle and --dir exclude each other")
	case f.dir != "" && f.registrations == "":
		return errors.New("--dir needs --registrations")
	case f.bundle != "" && f.registrations != "":
		return errors.New("--registrations goes with --dir only")
	case f.bundle != "" && f.environment != "":
		return errors.New("--environment goes with --dir only")
	}
	return nil
}

func analyze(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags, err := parseAnalyzeFlags(args)
	if err != nil {
		return stopAtFlags(err, analyzeHelp, stdout, stderr)
	}
	// Read before either input, so that a bad profile costs no render.
	profile, note, err := loadProfile(flags.profile)
	if err != nil {
		return fail(stderr, err)
	}
	var b model.Bundle
	if flags.dir != "" {
		var own bool
		b, own, err = loadFolder(ctx, flags, profile, stderr)
		if own {
			note = localOwnNote
		}
	} else {
		b, err = loadBundle(flags.bundle, profile, stderr)
	}
	if err != nil {
		return fail(stderr, err)
	}
	analyzer, err := localAnalyzer()
	if err != nil {
		return fail(stderr, err)
	}
	if flags.explain != nil {
		return explainLocal(ctx, analyzer, b, *flags.explain, flags.format, stdout, stderr)
	}
	a, err := analyzer.Analyze(ctx, b)
	if err != nil {
		return fail(stderr, err)
	}
	document, err := newAnalysisDocument(a)
	if err != nil {
		return fail(stderr, err)
	}
	if flags.format == formatJSON {
		err = writeJSON(stdout, document)
	} else {
		err = writeAnalysisTable(stdout, document, note)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return finish(analysisExit(a), stderr)
}

// parsePathKey is model.ParsePathKey that also accepts "->" for the arrow.
func parsePathKey(key string) (model.PathKey, error) {
	return model.ParsePathKey(strings.Replace(key, " -> ", " → ", 1))
}

// explainLocal prints the chains of the one path of b that key names, then
// the partial note of b's analysis on stderr. Its exit code is 0 either way.
func explainLocal(ctx context.Context, analyzer core.Analyzer, b model.Bundle, key, format string, stdout, stderr io.Writer) error {
	k, err := parsePathKey(key)
	if err != nil {
		return fail(stderr, err)
	}
	d, err := analyzer.Explain(ctx, b, k)
	if err != nil {
		return fail(stderr, err)
	}
	a, err := analyzer.Analyze(ctx, b)
	if err != nil {
		return fail(stderr, err)
	}
	if format == formatJSON {
		err = writeJSON(stdout, d)
	} else {
		err = writeDetailTable(stdout, d)
	}
	if err != nil {
		return fail(stderr, err)
	}
	writePartialNote(stderr, a.Status, a.Problems, d.Reasons)
	return nil
}

// writePartialNote says on w that a partial analysis may not hold for a path,
// then lists the problems whose reason is one of the path's, in the problems'
// order. A done or failed analysis gets no note; write errors are ignored.
func writePartialNote(w io.Writer, status model.AnalysisStatus, problems []model.Problem, reasons []model.ReasonCode) {
	if status != model.AnalysisPartial {
		return
	}
	var buf strings.Builder
	buf.WriteString("suiro: the analysis is partial: some input was unusable, so this path's verdict may not hold\n")
	for _, p := range problems {
		if !slices.Contains(reasons, p.Reason) {
			continue
		}
		line := "suiro:   " + string(p.Reason) + " " + p.Subject
		if p.Message != "" {
			line += ": " + p.Message
		}
		if o := p.Origin; o != nil && o.File != "" {
			line += " (" + o.File
			if o.Line > 0 {
				line += ":" + strconv.Itoa(o.Line)
			}
			line += ")"
		}
		buf.WriteString(plain(line) + "\n")
	}
	_, _ = io.WriteString(w, buf.String())
}

// loadBundle reads file as local mode analyzes it, with profile in place of
// the file's, and says on stderr when the file carries what is left out.
func loadBundle(file string, profile *model.ClusterProfile, stderr io.Writer) (model.Bundle, error) {
	data, err := os.ReadFile(file) //nolint:gosec // the user names the file to read
	if err != nil {
		return model.Bundle{}, err
	}
	read, hadBefore, err := readBundle(bytes.NewReader(data))
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%s: %w", file, err)
	}
	local, ignored, err := localBundle(read, localLimits, profile)
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%s: %w", file, err)
	}
	if ignored || hadBefore {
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

// Why an analysis's exit code is not ExitOK.
const (
	whyBlocked = "a new finding of a block-mode rule fails"
	whyPartial = "the analysis is partial, so it is not a clean result; see its problems"
)

// finish returns the exit code of a printed analysis as RunCLI's result, and
// says on stderr why it is not ExitOK.
func finish(code int, stderr io.Writer) error {
	var why string
	switch code {
	case ExitBlocked:
		why = whyBlocked
	case ExitPartial:
		why = whyPartial
	}
	return exitWith(code, why, stderr)
}

// exitWith returns nil for ExitOK, else says why on stderr and returns a
// *StatusError.
func exitWith(code int, why string, stderr io.Writer) error {
	if code == ExitOK {
		return nil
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
