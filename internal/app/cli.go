package app

import (
	"context"
	"fmt"
	"io"

	"github.com/Soo-de/suiro/internal/model"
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

// ExitCode maps RunCLI's result to the process exit code.
func ExitCode(err error) int {
	panic("not implemented")
}

// RunCLI runs one suiro command line.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	panic("not implemented")
}

// analysisExit is the exit code of a finished analysis.
func analysisExit(a model.Analysis) int {
	panic("not implemented")
}
