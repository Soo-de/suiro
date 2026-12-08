// Command suiro is the CLI. Its server commands read a running server's
// results; its local mode analyzes a bundle file or a manifest folder in
// process, a test and output tool (see package app). It prints JSON or a short
// table.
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
