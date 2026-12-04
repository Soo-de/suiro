package render

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Options are the renderer's limits; every limit must be above zero.
type Options struct {
	Timeout           time.Duration // one job
	MemoryLimit       int64         // bytes one job may use
	Workers           int           // jobs at once
	ObjectLimit       int           // snapshot object limit
	MessageLimit      int           // bytes; request and result
	ExpectationsLimit int           // entries in one expectations file
	TempDir           string        // parent of job directories; "" = os.TempDir()
	Logger            *slog.Logger  // nil discards
}

// Service implements rpc.Renderer.
type Service struct {
	opts       Options
	executable string        // this program, started again for every job
	slots      chan struct{} // one element per running job
}

var _ rpc.Renderer = (*Service)(nil)

// New returns a Service with opts. It errors on any limit not above zero, when
// the program's own executable cannot be found, and on a non-Unix system.
func New(opts Options) (*Service, error) {
	for _, l := range []struct {
		name string
		ok   bool
	}{
		{"Timeout", opts.Timeout > 0},
		{"MemoryLimit", opts.MemoryLimit > 0},
		{"Workers", opts.Workers > 0},
		{"ObjectLimit", opts.ObjectLimit > 0},
		{"MessageLimit", opts.MessageLimit > 0},
		{"ExpectationsLimit", opts.ExpectationsLimit > 0},
	} {
		if !l.ok {
			return nil, fmt.Errorf("render: option %s must be above zero", l.name)
		}
	}
	if err := checkPlatform(); err != nil {
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("render: find the executable: %w", err)
	}
	if opts.TempDir == "" {
		opts.TempDir = os.TempDir()
	}
	// A worker runs inside its directory, so HOME and TMPDIR must not be relative.
	if opts.TempDir, err = filepath.Abs(opts.TempDir); err != nil {
		return nil, fmt.Errorf("render: resolve TempDir: %w", err)
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{opts: opts, executable: executable, slots: make(chan struct{}, opts.Workers)}, nil
}

// Render renders one job in a worker process of its own and logs one line
// about it. The error is only for a canceled ctx; every other failure is a
// Problem in the result.
func (s *Service) Render(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error) {
	start := time.Now()
	res, stack, err := s.render(ctx, req)

	// Only fixed fields: nothing of the request's content or the worker's text.
	attrs := []slog.Attr{
		slog.String("source", string(req.Source)),
		slog.String("kind", string(req.Kind)),
		slog.Duration("duration", time.Since(start)),
		slog.String("outcome", outcome(res, err)),
	}
	if len(stack) > 0 {
		attrs = append(attrs, slog.Any("stack", stack))
	}
	s.opts.Logger.LogAttrs(context.WithoutCancel(ctx), slog.LevelInfo, "render job", attrs...)
	return res, err
}

// outcome is "ok", "canceled" or the reason code of a failed job.
func outcome(res rpc.RenderResult, err error) string {
	if err != nil {
		return "canceled"
	}
	if len(res.Objects) == 0 && len(res.Problems) == 1 {
		switch r := res.Problems[0].Reason; r {
		case model.ReasonNamespaceMismatch, model.ReasonExpectationsInvalid: // warnings
		default:
			return string(r)
		}
	}
	return "ok"
}

// render is Render without the log line; stack is a crashed worker's.
func (s *Service) render(ctx context.Context, req rpc.RenderRequest) (res rpc.RenderResult, stack []string, err error) {
	if err := ctx.Err(); err != nil {
		return rpc.RenderResult{}, nil, err
	}
	size := 0
	for _, f := range req.Files {
		size += len(f.Path) + len(f.Content)
	}
	if size > s.opts.MessageLimit {
		return failed(req.Source, fail(model.ReasonRenderLimit, msgRequestTooBig, "", 0)), nil, nil
	}

	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return rpc.RenderResult{}, nil, ctx.Err()
	}
	dir, mkErr := os.MkdirTemp(s.opts.TempDir, "suiro-render-")
	if mkErr != nil {
		if err := ctx.Err(); err != nil {
			return rpc.RenderResult{}, nil, err
		}
		return failed(req.Source, fail(model.ReasonRenderFailed, msgRendererFailed, "", 0)), nil, nil
	}
	defer func() { _ = os.RemoveAll(dir) }()

	end := s.runWorker(ctx, dir, req)
	if err := ctx.Err(); err != nil {
		return rpc.RenderResult{}, nil, err
	}
	res, f := s.classify(end)
	if f == nil {
		return res, nil, nil
	}
	if f.kind == msgRendererFailed {
		stack = stackFrames(end.stderr)
	}
	return failed(req.Source, f), stack, nil
}

const (
	msgTimeLimit   = "time limit reached"
	msgMemoryLimit = "memory limit reached"

	stderrLimit = 64 << 10
	// exitCrash is the exit code of a Go program that died of a runtime crash.
	exitCrash = 2
)

// workerEnd is how one worker process ended.
type workerEnd struct {
	exitCode int    // -1 if it never ran or a signal ended it
	sigkill  bool   // a SIGKILL ended it
	timedOut bool   // the job's deadline passed
	stdout   []byte // at most MessageLimit+1 bytes
	stderr   []byte // at most stderrLimit bytes
}

// runWorker runs one worker in dir to its end, with its process group killed.
func (s *Service) runWorker(ctx context.Context, dir string, req rpc.RenderRequest) workerEnd {
	jobCtx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()

	cmd := s.command(jobCtx, dir)
	stdout := &headBuffer{limit: s.opts.MessageLimit + 1}
	stderr := &headBuffer{limit: stderrLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return workerEnd{exitCode: -1}
	}

	// Pdeathsig fires when the starting thread ends, so keep it until Wait.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		return workerEnd{exitCode: -1, timedOut: errors.Is(jobCtx.Err(), context.DeadlineExceeded)}
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		defer func() { _ = stdin.Close() }()
		// A worker that ends early breaks the pipe; its exit says why.
		enc := gob.NewEncoder(stdin)
		if enc.Encode(s.settings(dir)) == nil {
			_ = enc.Encode(req)
		}
	}()
	_ = cmd.Wait() // ProcessState and the output tell how it ended
	timedOut := errors.Is(jobCtx.Err(), context.DeadlineExceeded)
	_ = killGroup(cmd.Process.Pid) // whatever the worker left behind
	<-sent                         // req must not be read after Render returns

	// Wait can fail before a state exists; that end is exit -1, no signal.
	state := cmd.ProcessState
	if state == nil {
		return workerEnd{exitCode: -1, timedOut: timedOut, stdout: stdout.b.Bytes(), stderr: stderr.b.Bytes()}
	}
	return workerEnd{
		exitCode: state.ExitCode(),
		sigkill:  killedBySIGKILL(state),
		timedOut: timedOut,
		stdout:   stdout.b.Bytes(),
		stderr:   stderr.b.Bytes(),
	}
}

func (s *Service) settings(dir string) settings {
	return settings{
		Timeout:           s.opts.Timeout,
		MemoryLimit:       s.opts.MemoryLimit,
		ObjectLimit:       s.opts.ObjectLimit,
		MessageLimit:      s.opts.MessageLimit,
		ExpectationsLimit: s.opts.ExpectationsLimit,
		Dir:               dir,
	}
}

// classify gives the worker's result, or why there is none. The order of the
// checks matters: one end can show several causes.
func (s *Service) classify(end workerEnd) (rpc.RenderResult, *failure) {
	limit := func(kind string) (rpc.RenderResult, *failure) {
		return rpc.RenderResult{}, fail(model.ReasonRenderLimit, kind, "", 0)
	}
	fits := len(end.stdout) <= s.opts.MessageLimit
	if end.exitCode == exitOK && fits {
		if res, ok := decodeResult(end.stdout); ok {
			if len(res.Objects) > s.opts.ObjectLimit {
				return limit(msgTooManyObjects)
			}
			return res, nil
		}
	}
	switch {
	case end.timedOut || end.exitCode == exitTimeout:
		return rpc.RenderResult{}, fail(model.ReasonRenderTimeout, msgTimeLimit, "", 0)
	case !fits:
		return limit(msgResultTooBig)
	case end.exitCode == exitMemory, end.sigkill, // a SIGKILL not sent by the parent is the OOM killer's
		end.exitCode == exitCrash && s.crashedOnMemory(end):
		return limit(msgMemoryLimit)
	}
	return rpc.RenderResult{}, fail(model.ReasonRenderFailed, msgRendererFailed, "", 0)
}

// threadCreateFailed matches the Go runtime's report of a refused clone with
// EAGAIN or ENOMEM, which a cgo-free build prints before "fatal error: newosproc".
var threadCreateFailed = regexp.MustCompile(`^runtime: failed to create new OS thread \(have \d+ already; errno=(?:11|12)\)$`)

// crashedOnMemory reports whether a crashed worker ran into the memory limit.
// It accepts a runtime out-of-memory fatal error, a fault outside any goroutine
// (a failed allocation inside the garbage collector), and a failure to create
// an OS thread with EAGAIN or ENOMEM, as the cgo runtime (pthread_create, or
// thread_start out of memory) and a cgo-free runtime (newosproc) print it.
// EAGAIN can also mean a thread-count limit, but the worker is bound only by
// the memory limits, so it is read as one. A Go panic prints the signal inside
// brackets and indents further message lines, so it matches none of these.
func (s *Service) crashedOnMemory(end workerEnd) bool {
	for l := range strings.SplitSeq(string(end.stderr), "\n") {
		if l == "SIGSEGV: segmentation violation" ||
			l == "runtime/cgo: pthread_create failed: Resource temporarily unavailable" ||
			l == "runtime/cgo: pthread_create failed: Cannot allocate memory" ||
			l == "runtime/cgo: out of memory in thread_start" ||
			threadCreateFailed.MatchString(l) ||
			strings.HasPrefix(l, "fatal error:") &&
				(strings.Contains(l, "out of memory") || strings.Contains(l, "cannot allocate memory")) {
			return true
		}
	}
	return false
}

// decodeResult reads b as exactly one result without unknown fields.
func decodeResult(b []byte) (rpc.RenderResult, bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var res rpc.RenderResult
	if err := dec.Decode(&res); err != nil {
		return rpc.RenderResult{}, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return rpc.RenderResult{}, false
	}
	return res, true
}

var (
	goroutineHeader = regexp.MustCompile(`^goroutine \d+ .*\[.*\]:$`)
	// The function's name, without the argument values after it.
	frameFunc = regexp.MustCompile(`^(?:created by )?([\w./*()\[\]-]+?)(?:\([^()]*\)| in goroutine \d+)$`)
	frameFile = regexp.MustCompile(`^\t(\S+\.(?:go|s):\d+)(?: .*)?$`)
)

const maxFrames = 32

// stackFrames picks "function file:line" frames out of a Go crash report. It
// skips all text before the first goroutine header, where the panic message
// is; the runtime indents that message's further lines, so none can pass for
// a header.
func stackFrames(stderr []byte) []string {
	var frames []string
	inTrace, function := false, ""
	for l := range strings.SplitSeq(string(stderr), "\n") {
		if goroutineHeader.MatchString(l) {
			inTrace = true
			continue
		}
		if !inTrace || len(frames) == maxFrames {
			continue
		}
		if m := frameFile.FindStringSubmatch(l); m != nil && function != "" {
			frames = append(frames, function+" "+m[1])
		}
		function = ""
		if m := frameFunc.FindStringSubmatch(l); m != nil {
			function = m[1]
		}
	}
	return frames
}

// headBuffer keeps the first limit bytes written to it and drops the rest, so
// the writer never blocks.
type headBuffer struct {
	b     bytes.Buffer
	limit int
}

func (h *headBuffer) Write(p []byte) (int, error) {
	h.b.Write(p[:min(len(p), h.limit-h.b.Len())])
	return len(p), nil
}
