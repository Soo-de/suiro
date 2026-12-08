// Command suiro is the CLI. It analyzes a bundle file or a local manifest
// folder in process (local mode, a test and output tool; see package app) and
// prints JSON or a short table.
package main

import (
	"context"
	"io"
	"os"

	"github.com/Soo-de/suiro/internal/app"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/render"
)

func main() {
	// Local mode renders a folder in workers that re-execute this program.
	render.WorkerMain()

	os.Exit(app.ExitCode(run(os.Args[1:], os.Stdout, os.Stderr)))
}

func run(args []string, stdout, stderr io.Writer) error {
	return app.RunCLI(context.Background(), config.LoadCLI(os.LookupEnv), args, stdout, stderr)
}
