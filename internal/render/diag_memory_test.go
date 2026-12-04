//go:build linux && !race

package render

import (
	"context"
	"encoding/gob"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	diagMemRuns  = 100
	diagMemMiB   = 1 << 20
	diagMemHead  = 30
	diagMemPref  = "DIAGMEM "
	diagMemStart = "diag memory scenarios started"
)

type diagMemScenario struct {
	name  string
	limit int64
	// extra is the planted tail the log-outcome test appends to the first file.
	extra string
}

type diagMemOutcome struct {
	class, form string
}

type diagMemResult struct {
	name     string
	outcomes []diagMemOutcome
	lines    []string
}

var (
	diagMemWG      sync.WaitGroup
	diagMemMu      sync.Mutex
	diagMemResults []diagMemResult
)

func diagMemRequest(extra string) rpc.RenderRequest {
	var files []rpc.File
	filler := strings.Repeat("x", diagMemMiB)
	for i := range 40 {
		doc := fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm%02d\ndata:\n  a: %s\n", i, filler)
		if i == 0 {
			doc += extra
		}
		files = append(files, rpc.File{Path: fmt.Sprintf("f%02d.yaml", i), Content: []byte(doc)})
	}
	return rpc.RenderRequest{Source: "git:iso", Kind: model.RenderPlain, Namespace: "default", Files: files}
}

func diagMemForm(stderr []byte) string {
	for l := range strings.SplitSeq(string(stderr), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l[:min(len(l), 100)]
		}
	}
	return "(empty stderr)"
}

// diagMemRun starts one worker the way runWorker does and records how it ended.
func diagMemRun(sc diagMemScenario, req rpc.RenderRequest) (diagMemOutcome, []string, error) {
	tmp, err := os.MkdirTemp("", "diagmem-")
	if err != nil {
		return diagMemOutcome{}, nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	s, err := New(Options{
		Timeout: 60 * time.Second, MemoryLimit: sc.limit, Workers: 1, ObjectLimit: 1000,
		MessageLimit: 128 * diagMemMiB, ExpectationsLimit: 100, TempDir: tmp,
	})
	if err != nil {
		return diagMemOutcome{}, nil, err
	}
	dir, err := os.MkdirTemp(tmp, "suiro-render-")
	if err != nil {
		return diagMemOutcome{}, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.opts.Timeout)
	defer cancel()

	cmd := s.command(ctx, dir)
	stdout := &headBuffer{limit: s.opts.MessageLimit + 1}
	stderr := &headBuffer{limit: stderrLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return diagMemOutcome{}, nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		return diagMemOutcome{class: "start-error", form: err.Error()}, nil, nil
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		defer func() { _ = stdin.Close() }()
		enc := gob.NewEncoder(stdin)
		if enc.Encode(s.settings(dir)) == nil {
			_ = enc.Encode(req)
		}
	}()
	_ = cmd.Wait()
	timedOut := ctx.Err() == context.DeadlineExceeded
	_ = killGroup(cmd.Process.Pid)
	<-sent

	st := cmd.ProcessState
	end := workerEnd{exitCode: -1, timedOut: timedOut, stdout: stdout.b.Bytes(), stderr: stderr.b.Bytes()}
	sig := "none"
	if st != nil {
		end.exitCode, end.sigkill = st.ExitCode(), killedBySIGKILL(st)
		if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			sig = ws.Signal().String()
		}
	}
	_, f := s.classify(end)
	class := "ok"
	if f != nil {
		class = string(f.reason) + "/" + f.kind
	}
	o := diagMemOutcome{class: class, form: fmt.Sprintf("exit=%d signal=%s: %s", end.exitCode, sig, diagMemForm(end.stderr))}
	if class == string(model.ReasonRenderLimit)+"/"+msgMemoryLimit {
		return o, nil, nil
	}
	lines := strings.Split(string(end.stderr), "\n")
	lines = lines[:min(len(lines), diagMemHead)]
	head := fmt.Sprintf("class=%s exit=%d signal=%s stdoutlen=%d stderrlen=%d", class, end.exitCode, sig, len(end.stdout), len(end.stderr))
	return o, append([]string{head}, lines...), nil
}

// TestDiagMemoryStart starts both scenarios in the background, so they overlap
// with the tests that run after it; TestDiagMemoryReport collects them.
func TestDiagMemoryStart(t *testing.T) {
	t.Log(diagMemStart)
	scenarios := []diagMemScenario{
		// TestIsolationMemoryLimit/1_MiB
		{name: "MemoryLimit/1MiB", limit: 1 * diagMemMiB},
		// TestIsolationLogOutcomes/memory_limit
		{name: "LogOutcomes/memory_limit", limit: 32 * diagMemMiB, extra: "  b: diagmemextra\n"},
	}
	for _, sc := range scenarios {
		diagMemWG.Add(1)
		go func() {
			defer diagMemWG.Done()
			req := diagMemRequest(sc.extra)
			r := diagMemResult{name: sc.name}
			for i := range diagMemRuns {
				o, lines, err := diagMemRun(sc, req)
				if err != nil {
					o = diagMemOutcome{class: "harness-error", form: err.Error()}
				}
				r.outcomes = append(r.outcomes, o)
				if lines != nil {
					r.lines = append(r.lines, fmt.Sprintf("--- %s run %d: %s", sc.name, i, strings.Join(lines, "\n")))
				}
			}
			diagMemMu.Lock()
			diagMemResults = append(diagMemResults, r)
			diagMemMu.Unlock()
		}()
	}
}

// TestDiagMemoryReport runs after the sequential tests and always fails, so
// that the summary reaches the log of a run without -v.
func TestDiagMemoryReport(t *testing.T) {
	t.Parallel()
	diagMemWG.Wait()
	var b strings.Builder
	fmt.Fprintf(&b, "\n%sNumCPU=%d GOMAXPROCS=%d GOARCH=%s\n", diagMemPref, runtime.NumCPU(), runtime.GOMAXPROCS(0), runtime.GOARCH)
	diagMemMu.Lock()
	results := slices.Clone(diagMemResults)
	diagMemMu.Unlock()
	sort.Slice(results, func(i, j int) bool { return results[i].name < results[j].name })
	for _, r := range results {
		classes, forms := map[string]int{}, map[string]int{}
		for _, o := range r.outcomes {
			classes[o.class]++
			forms[o.class+" | "+o.form]++
		}
		fmt.Fprintf(&b, "%sSUMMARY %s runs=%d\n", diagMemPref, r.name, len(r.outcomes))
		for _, k := range diagMemKeys(classes) {
			fmt.Fprintf(&b, "%s  class %-45s %d\n", diagMemPref, k, classes[k])
		}
		for _, k := range diagMemKeys(forms) {
			fmt.Fprintf(&b, "%s  form  %-45.200s x%d\n", diagMemPref, k, forms[k])
		}
	}
	for _, r := range results {
		for _, l := range r.lines {
			b.WriteString(l)
			b.WriteString("\n")
		}
	}
	t.Fatal(b.String())
}

func diagMemKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
