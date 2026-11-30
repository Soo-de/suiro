// Command suiro is the CLI. It analyzes a bundle file in process (local mode,
// a test and output tool; see package app) and prints JSON or a short table.
package main

import (
	"context"
	"io"
	"os"

	"github.com/Soo-de/suiro/internal/app"
)

func main() {
	os.Exit(app.ExitCode(run(os.Args[1:], os.Stdout, os.Stderr)))
}

func run(args []string, stdout, stderr io.Writer) error {
	return app.RunCLI(context.Background(), args, stdout, stderr)
}
