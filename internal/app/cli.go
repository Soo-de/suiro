package app

import (
	"context"
	"errors"
	"fmt"
	"io"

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
  version   print the build version
  help      show this help
`)
	return err
}

// analysisExit is the exit code of a finished analysis.
func analysisExit(a model.Analysis) int {
	panic("not implemented")
}
