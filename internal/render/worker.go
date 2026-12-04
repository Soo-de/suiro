package render

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"time"

	"github.com/Soo-de/suiro/internal/rpc"
)

// workerMarker is the argument that starts this executable as a render worker.
const workerMarker = "__suiro_render_worker"

// Exit codes of a worker; any other code is a crash.
const (
	exitOK      = 0 // result written
	exitWrite   = 1 // the result could not be written
	exitMemory  = 3 // memory watchdog
	exitSetup   = 4 // bad envelope, or a guard could not be installed
	exitTimeout = 5 // the worker's own timer
)

const (
	// waitDelay bounds the wait for a killed worker's pipes.
	waitDelay = 2 * time.Second
	// selfTimeoutGrace lets the parent end a late job first.
	selfTimeoutGrace = 5 * time.Second
)

// settings is the first gob value on a worker's stdin, ahead of the
// rpc.RenderRequest, so the limits apply before the request is decoded.
type settings struct {
	Timeout           time.Duration
	MemoryLimit       int64
	ObjectLimit       int
	MessageLimit      int
	ExpectationsLimit int
	Dir               string
}

// WorkerMain runs a render worker and exits when the program was started as
// one; otherwise it returns at once. Every program that builds a Service, and
// the TestMain of tests that render, call it first.
func WorkerMain() {
	if len(os.Args) < 2 || os.Args[1] != workerMarker {
		return
	}
	os.Exit(worker(os.Stdin, os.Stdout))
}

// worker runs one job from stdin, writes its rpc.RenderResult as JSON to
// stdout and returns the exit code. It shuts the process off from the network
// and limits it for good.
func worker(stdin io.Reader, stdout io.Writer) int {
	// stderr is left to the runtime: library logs could carry file content.
	log.SetOutput(io.Discard)
	slog.SetDefault(slog.New(slog.DiscardHandler))

	dec := gob.NewDecoder(stdin)
	var s settings
	if err := dec.Decode(&s); err != nil || s.Timeout <= 0 || s.MemoryLimit <= 0 {
		return exitSetup
	}
	if err := denyNetwork(); err != nil {
		return exitSetup
	}
	if err := limitMemory(s.MemoryLimit); err != nil {
		return exitSetup
	}
	time.AfterFunc(s.Timeout+selfTimeoutGrace, func() { os.Exit(exitTimeout) })

	var req rpc.RenderRequest
	if err := dec.Decode(&req); err != nil {
		return exitSetup
	}
	res := run(req, limits{objects: s.ObjectLimit, message: s.MessageLimit, expectations: s.ExpectationsLimit})

	// HTML escaping would rewrite the bytes of object bodies.
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		return exitWrite
	}
	if _, err := stdout.Write(bytes.TrimSuffix(out.Bytes(), []byte("\n"))); err != nil {
		return exitWrite
	}
	return exitOK
}

// command returns the worker process for one job whose directory is dir. Its
// environment holds nothing of the parent's, and canceling ctx kills its
// process group.
func (s *Service) command(ctx context.Context, dir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, s.executable, workerMarker) //nolint:gosec // this program itself
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir}
	if raceEnabled {
		// The race runtime sleeps a second at every exit, and every job is a process.
		cmd.Env = append(cmd.Env, "GORACE=atexit_sleep_ms=0")
	}
	cmd.Dir = dir
	cmd.SysProcAttr = sysProcAttr()
	cmd.Cancel = func() error {
		if err := killGroup(cmd.Process.Pid); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = waitDelay
	return cmd
}
