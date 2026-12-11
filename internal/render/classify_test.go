package render_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	testMsgTimeout   = "time limit reached"
	testMsgFailed    = "renderer failed"
	testMsgResultBig = "result over the message size limit"
	testMsgObjects   = "more objects than the snapshot object limit"
	testPlantedPanic = "PLANTEDPANICTOKEN"
)

// testValidResult renders the small request through a service and returns the
// result, so the classification rows start from a result Render itself makes.
func testValidResult(t *testing.T) rpc.RenderResult {
	t.Helper()
	res := testIsoRender(t, testIsoService(t, testIsoOptions(t)), testSmallRequest())
	testWantObjects(t, res, 1)
	return res
}

func testMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// testRuntimeFault is what the runtime prints for a fault outside any
// goroutine, such as the collector dereferencing a failed allocation.
const testRuntimeFault = "SIGSEGV: segmentation violation\nPC=0x41c78 m=0 sigcode=1 addr=0x0\n\ngoroutine 0 gp=0x4000002380 m=0 mp=0x1 [idle]:\nruntime.(*spanQueue).tryDrain(0x1)\n\t/usr/local/go/src/runtime/mgcmark.go:1 +0x10\n"

// testNilPanic is a Go panic from a nil dereference, which is a render failure.
const testNilPanic = "panic: runtime error: invalid memory address or nil pointer dereference\n" +
	"[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x41c78]\n" + testRuntimeTail

const testRuntimeTail = "\n\ngoroutine 1 [running]:\nmain.main()\n\t/src/app/main.go:7 +0x20\n"

func TestIsolationClassify(t *testing.T) {
	valid := testValidResult(t)
	good := testMarshal(t, valid)
	twoObjects := testMarshal(t, rpc.RenderResult{Objects: append(slices.Clone(valid.Objects), valid.Objects...)})

	const (
		messageLimit = 1 << 20
		memoryLimit  = 100 * testMiB
	)
	o := testIsoOptions(t)
	o.MessageLimit = messageLimit
	o.MemoryLimit = memoryLimit
	o.ObjectLimit = 1
	s := testIsoService(t, o)
	req := testSmallRequest()

	padded := append(slices.Clone(good), bytes.Repeat([]byte(" "), messageLimit-len(good))...)
	over := bytes.Repeat([]byte(" "), messageLimit+1)
	panicReport := []byte("panic: boom" + testRuntimeTail)

	type want struct {
		result  bool
		reason  model.ReasonCode
		message string
	}
	ok := want{result: true}
	failed := want{reason: model.ReasonRenderFailed, message: testMsgFailed}
	timeout := want{reason: model.ReasonRenderTimeout, message: testMsgTimeout}
	memory := want{reason: model.ReasonRenderLimit, message: testMsgOOM}
	tooBig := want{reason: model.ReasonRenderLimit, message: testMsgResultBig}

	cases := []struct {
		name string
		end  render.WorkerEnd
		want want
	}{
		{"exit 0 and a valid result", render.WorkerEnd{Stdout: good}, ok},
		{"exit 0, deadline passed and a valid result", render.WorkerEnd{Stdout: good, TimedOut: true}, ok},
		{"exit 0 and too many objects", render.WorkerEnd{Stdout: twoObjects},
			want{reason: model.ReasonRenderLimit, message: testMsgObjects}},
		{"exit 0 and an unknown field", render.WorkerEnd{Stdout: []byte(`{"Objects":null,"Problems":null,"Extra":1}`)}, failed},
		{"exit 0 and two values", render.WorkerEnd{Stdout: slices.Concat(good, good)}, failed},
		{"exit 0 and trailing data", render.WorkerEnd{Stdout: slices.Concat(good, []byte("x"))}, failed},
		{"exit 0 and not JSON", render.WorkerEnd{Stdout: []byte("not json at all")}, failed},
		{"exit 0 and a result padded to the limit", render.WorkerEnd{Stdout: padded}, ok},

		{"deadline passed", render.WorkerEnd{ExitCode: -1, TimedOut: true}, timeout},
		{"exit 5", render.WorkerEnd{ExitCode: 5}, timeout},
		{"deadline passed with output over the limit", render.WorkerEnd{ExitCode: -1, TimedOut: true, Stdout: over}, timeout},
		{"output over the limit, exit 0", render.WorkerEnd{Stdout: over}, tooBig},
		{"output over the limit, exit 3", render.WorkerEnd{ExitCode: 3, Stdout: over}, tooBig},

		{"exit 3", render.WorkerEnd{ExitCode: 3}, memory},
		{"exit 2, runtime out of memory", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("fatal error: runtime: out of memory" + testRuntimeTail)}, memory},
		{"exit 2, out of memory", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("fatal error: out of memory" + testRuntimeTail)}, memory},
		{"exit 2, out of memory in stackalloc", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("fatal error: out of memory (stackalloc)" + testRuntimeTail)}, memory},
		{"exit 2, runtime cannot allocate memory", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("fatal error: runtime: cannot allocate memory" + testRuntimeTail)}, memory},
		{"exit 2, out of memory allocating heap arena metadata", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("fatal error: out of memory allocating heap arena metadata" + testRuntimeTail)}, memory},
		{"exit 2, runtime fault outside any goroutine", render.WorkerEnd{ExitCode: 2, Stderr: []byte(testRuntimeFault)}, memory},
		{"exit 2, cgo thread creation EAGAIN", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime/cgo: pthread_create failed: Resource temporarily unavailable\nSIGABRT: abort\nPC=0x7075488ae0cc m=3 sigcode=18446744073709551610\n" + testRuntimeTail)}, memory},
		{"exit 2, cgo thread creation EAGAIN reported twice", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime/cgo: pthread_create failed: Resource temporarily unavailable\nruntime/cgo: pthread_create failed: Resource temporarily unavailable\nSIGABRT: abort\n" + testRuntimeTail)}, memory},
		{"exit 2, cgo thread creation ENOMEM", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime/cgo: pthread_create failed: Cannot allocate memory\nSIGABRT: abort\n" + testRuntimeTail)}, memory},
		{"exit 2, cgo out of memory in thread_start", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime/cgo: out of memory in thread_start\nSIGABRT: abort\n" + testRuntimeTail)}, memory},
		{"exit 2, cgo thread creation not permitted", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime/cgo: pthread_create failed: Operation not permitted\nSIGABRT: abort\n" + testRuntimeTail)}, failed},
		{"exit 2, indented cgo thread creation line", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("panic: first line\n\truntime/cgo: pthread_create failed: Resource temporarily unavailable\n" + testRuntimeTail)}, failed},
		{"exit 2, panic message with a cgo thread creation line", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("panic: runtime/cgo: pthread_create failed: Resource temporarily unavailable" + testRuntimeTail)}, failed},
		{"exit 2, thread creation errno 11", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime: failed to create new OS thread (have 5 already; errno=11)\nruntime: may need to increase max user processes (ulimit -u)\nfatal error: newosproc\n" + testRuntimeTail)}, memory},
		{"exit 2, thread creation errno 12", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime: failed to create new OS thread (have 5 already; errno=12)\nfatal error: newosproc\n" + testRuntimeTail)}, memory},
		{"exit 2, thread creation errno 1", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("runtime: failed to create new OS thread (have 5 already; errno=1)\nfatal error: newosproc\n" + testRuntimeTail)}, failed},
		{"exit 2, a panic that says out of memory", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("panic: out of memory" + testRuntimeTail)}, failed},
		{"exit 2, nil dereference panic", render.WorkerEnd{ExitCode: 2, Stderr: []byte(testNilPanic)}, failed},
		{"exit 2, panic message with an indented SIGSEGV line", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("panic: first line\n\tSIGSEGV: segmentation violation" + testRuntimeTail)}, failed},
		{"exit 2, panic message with an indented out of memory line", render.WorkerEnd{ExitCode: 2,
			Stderr: []byte("panic: first line\n\tfatal error: runtime: out of memory" + testRuntimeTail)}, failed},
		{"exit 2, plain panic", render.WorkerEnd{ExitCode: 2, Stderr: panicReport}, failed},
		{"SIGKILL", render.WorkerEnd{ExitCode: -1, SIGKILL: true}, memory},

		{"exit 1", render.WorkerEnd{ExitCode: 1}, failed},
		{"exit 4", render.WorkerEnd{ExitCode: 4}, failed},
		{"exit -1 without a reason", render.WorkerEnd{ExitCode: -1}, failed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := render.Classify(s, req, c.end)
			if c.want.result {
				if !reflect.DeepEqual(res, valid) {
					t.Errorf("result = %d objects, problems %+v; want the worker's result", len(res.Objects), res.Problems)
				}
				return
			}
			testWantFailure(t, res, c.want.reason, c.want.message)
			if len(res.Problems) == 1 && res.Problems[0].Subject != string(req.Source) {
				t.Errorf("subject = %q, want %q", res.Problems[0].Subject, req.Source)
			}
		})
	}
}

func TestIsolationStackFrames(t *testing.T) {
	const header = "goroutine 1 [running]:\n"
	report := "panic: " + testPlantedPanic + "\n" +
		"\tmore text " + testPlantedPanic + "\n" +
		"\t/fake/before.go:1 +0x1\n" +
		"\n" + header +
		"main.work(0xc000012345, {0x1234, 0x5})\n" +
		"\t/src/app/work.go:12 +0x1d\n" +
		"main.main()\n" +
		"\t/src/app/main.go:7 +0x20\n" +
		"created by main.spawn in goroutine 1\n" +
		"\t/src/app/spawn.go:20 +0x30\n"

	t.Run("frames only", func(t *testing.T) {
		got := render.StackFrames([]byte(report))
		want := []string{"main.work /src/app/work.go:12", "main.main /src/app/main.go:7", "main.spawn /src/app/spawn.go:20"}
		if !slices.Equal(got, want) {
			t.Errorf("frames = %q, want %q", got, want)
		}
		for _, f := range got {
			if strings.Contains(f, testPlantedPanic) || strings.Contains(f, "+0x") || strings.Contains(f, "(") {
				t.Errorf("frame %q holds the token, an offset or arguments", f)
			}
		}
	})
	t.Run("no goroutine header", func(t *testing.T) {
		if got := render.StackFrames([]byte("panic: " + testPlantedPanic + "\n\tmain.main()\n\t/src/app/main.go:7 +0x20\n")); len(got) != 0 {
			t.Errorf("frames = %q, want none", got)
		}
	})
	t.Run("at most 32 frames", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("panic: " + testPlantedPanic + "\n\n" + header)
		var want []string
		for i := range 40 {
			fmt.Fprintf(&b, "main.f%02d(...)\n\t/src/app/f%02d.go:%d +0x1\n", i, i, i+1)
			if i < 32 {
				want = append(want, fmt.Sprintf("main.f%02d /src/app/f%02d.go:%d", i, i, i+1))
			}
		}
		got := render.StackFrames([]byte(b.String()))
		if !slices.Equal(got, want) {
			t.Errorf("frames = %d (%q), want the first 32", len(got), got)
		}
	})
}

// testStandIn writes a shell script that the service starts as its worker.
// Its environment holds only HOME and TMPDIR, so paths in it are absolute.
func testStandIn(t *testing.T, s *render.Service, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o700); err != nil { //nolint:gosec // a test script that must be executable
		t.Fatal(err)
	}
	render.SetExecutable(s, path)
}

// testResultFile writes res as JSON and returns its path.
func testResultFile(t *testing.T, res rpc.RenderResult) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(path, testMarshal(t, res), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// testLogLines parses the JSON log lines in out.
func testLogLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line %q: %v", l, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func testLoggedService(t *testing.T, mod func(*render.Options)) (*render.Service, *testSyncBuffer, string) {
	t.Helper()
	var logs testSyncBuffer
	o := testIsoOptions(t)
	o.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if mod != nil {
		mod(&o)
	}
	return testIsoService(t, o), &logs, o.TempDir
}

func TestIsolationStandInCrashReport(t *testing.T) {
	t.Run("crash with a stack", func(t *testing.T) {
		s, logs, _ := testLoggedService(t, nil)
		testStandIn(t, s, "cat >&2 <<'EOF'\n"+
			"panic: "+testPlantedPanic+"\n\n"+
			"goroutine 1 [running]:\n"+
			"main.work(0xc000012345)\n"+
			"\t/src/app/work.go:12 +0x1d\n"+
			"main.main()\n"+
			"\t/src/app/main.go:7 +0x20\n"+
			"EOF\nexit 2\n")
		testWantFailure(t, testIsoRender(t, s, testSmallRequest()), model.ReasonRenderFailed, testMsgFailed)

		out := logs.String()
		if strings.Contains(out, testPlantedPanic) {
			t.Errorf("log holds the panic message:\n%.2000s", out)
		}
		lines := testLogLines(t, out)
		if len(lines) != 1 {
			t.Fatalf("log lines = %d, want 1:\n%.2000s", len(lines), out)
		}
		stack, ok := lines[0]["stack"]
		if !ok {
			t.Fatalf("log line has no stack attribute: %.2000s", out)
		}
		text := fmt.Sprint(stack)
		for _, frame := range []string{"main.work /src/app/work.go:12", "main.main /src/app/main.go:7"} {
			if !strings.Contains(text, frame) {
				t.Errorf("stack %q lacks the frame %q", text, frame)
			}
		}
	})
	t.Run("out of memory", func(t *testing.T) {
		s, logs, _ := testLoggedService(t, nil)
		testStandIn(t, s, "echo 'fatal error: runtime: out of memory' >&2\nexit 2\n")
		testWantFailure(t, testIsoRender(t, s, testSmallRequest()), model.ReasonRenderLimit, testMsgOOM)

		lines := testLogLines(t, logs.String())
		if len(lines) != 1 {
			t.Fatalf("log lines = %d, want 1:\n%.2000s", len(lines), logs.String())
		}
		if _, ok := lines[0]["stack"]; ok {
			t.Errorf("log line has a stack attribute on a memory limit: %.2000s", logs.String())
		}
	})
	t.Run("runtime fault", func(t *testing.T) {
		s, logs, _ := testLoggedService(t, nil)
		testStandIn(t, s, "cat >&2 <<'EOF'\n"+testRuntimeFault+"EOF\nexit 2\n")
		testWantFailure(t, testIsoRender(t, s, testSmallRequest()), model.ReasonRenderLimit, testMsgOOM)

		lines := testLogLines(t, logs.String())
		if len(lines) != 1 {
			t.Fatalf("log lines = %d, want 1:\n%.2000s", len(lines), logs.String())
		}
		if _, ok := lines[0]["stack"]; ok {
			t.Errorf("log line has a stack attribute on a memory limit: %.2000s", logs.String())
		}
	})
}

// testWantGone polls until the process pid in pidFile no longer exists.
func testWantGone(t *testing.T, pidFile string) {
	t.Helper()
	raw, err := os.ReadFile(pidFile) //nolint:gosec // a file of this test
	if err != nil {
		t.Fatalf("the stand-in worker wrote no pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("background process %d is still alive 5s after Render returned", pid)
}

func TestIsolationStandInKillsTheProcessGroup(t *testing.T) {
	valid := testValidResult(t)
	t.Run("normal exit", func(t *testing.T) {
		s := testIsoService(t, testIsoOptions(t))
		pidFile := filepath.Join(t.TempDir(), "pid")
		testStandIn(t, s, "sleep 300 </dev/null >/dev/null 2>&1 &\necho $! > "+pidFile+"\ncat "+testResultFile(t, valid)+"\nexit 0\n")
		res := testIsoRender(t, s, testSmallRequest())
		if !reflect.DeepEqual(res, valid) {
			t.Errorf("result = %d objects, problems %+v; want the worker's result", len(res.Objects), res.Problems)
		}
		testWantGone(t, pidFile)
	})
	t.Run("past the timeout", func(t *testing.T) {
		o := testIsoOptions(t)
		// The timer starts before the worker does, and the first exec of a new
		// script costs up to ~0.6s on macOS; the timeout must leave room for the
		// script to write its pid first.
		o.Timeout = 4 * time.Second
		s := testIsoService(t, o)
		pidFile := filepath.Join(t.TempDir(), "pid")
		testStandIn(t, s, "sleep 300 </dev/null >/dev/null 2>&1 &\necho $! > "+pidFile+"\ncat "+testResultFile(t, valid)+"\nsleep 30\n")
		start := time.Now()
		res := testIsoRender(t, s, testSmallRequest())
		if d := time.Since(start); d > o.Timeout+2*time.Second+3*time.Second {
			t.Errorf("Render took %v with a timeout of %v", d, o.Timeout)
		}
		testWantFailure(t, res, model.ReasonRenderTimeout, testMsgTimeout)
		testWantGone(t, pidFile)
	})
}

func TestIsolationStandInSlots(t *testing.T) {
	valid := testValidResult(t)
	script := "sleep 1\ncat " + testResultFile(t, valid) + "\n"

	t.Run("one job at a time", func(t *testing.T) {
		o := testIsoOptions(t)
		s := testIsoService(t, o)
		testStandIn(t, s, script)
		jobs := []*testRunningJob{
			testStart(context.Background(), s, testSmallRequest()),
			testStart(context.Background(), s, testSmallRequest()),
		}
		var finished sync.WaitGroup
		finished.Add(len(jobs))
		for _, j := range jobs {
			go func() { <-j.done; finished.Done() }()
		}
		all := make(chan struct{})
		go func() { finished.Wait(); close(all) }()

		most := 0
		for done := false; !done; {
			entries, err := os.ReadDir(o.TempDir)
			if err != nil {
				t.Fatal(err)
			}
			most = max(most, len(entries))
			select {
			case <-all:
				done = true
			case <-time.After(5 * time.Millisecond):
			}
		}
		if most != 1 {
			t.Errorf("most job directories at once = %d, want 1 with a single worker slot", most)
		}
		for i, j := range jobs {
			if j.err != nil || !reflect.DeepEqual(j.res, valid) {
				t.Errorf("job %d: error %v, result %d objects, problems %+v; want the worker's result", i, j.err, len(j.res.Objects), j.res.Problems)
			}
		}
	})
	t.Run("canceled while waiting", func(t *testing.T) {
		o := testIsoOptions(t)
		s := testIsoService(t, o)
		testStandIn(t, s, script)
		first := testStart(context.Background(), s, testSmallRequest())
		testAwaitJobDir(t, o.TempDir, first)

		ctx, cancel := context.WithCancel(context.Background())
		second := testStart(ctx, s, testSmallRequest())
		time.Sleep(50 * time.Millisecond)
		cancel()
		select {
		case <-second.done:
		case <-time.After(10 * time.Second):
			t.Fatal("Render did not return after its context was canceled")
		}
		select {
		case <-first.done:
			t.Fatal("the first job ended before the canceled call returned; the test proves nothing")
		default:
		}
		if !errors.Is(second.err, context.Canceled) || !reflect.DeepEqual(second.res, rpc.RenderResult{}) {
			t.Errorf("canceled call: error %v, result %+v; want context.Canceled and the zero result", second.err, second.res)
		}
		<-first.done
		if first.err != nil || !reflect.DeepEqual(first.res, valid) {
			t.Errorf("first job: error %v, result %+v", first.err, first.res)
		}
	})
}

func TestIsolationLogOutcomes(t *testing.T) {
	run := func(t *testing.T, mod func(*render.Options), req rpc.RenderRequest) string {
		t.Helper()
		s, logs, _ := testLoggedService(t, mod)
		testIsoRender(t, s, req)
		return logs.String()
	}
	wantOutcome := func(t *testing.T, out string, want string) {
		t.Helper()
		lines := testLogLines(t, out)
		if len(lines) != 1 {
			t.Fatalf("log lines = %d, want 1:\n%.2000s", len(lines), out)
		}
		if got := lines[0]["outcome"]; got != want {
			t.Errorf("outcome = %v, want %q", got, want)
		}
	}

	t.Run("success", func(t *testing.T) {
		wantOutcome(t, run(t, nil, testSmallRequest()), "ok")
	})
	t.Run("invalid YAML", func(t *testing.T) {
		req := testIsoRequest(rpc.File{Path: "a.yaml", Content: []byte("a: b: c\n")})
		wantOutcome(t, run(t, nil, req), string(model.ReasonRenderFailed))
	})
	t.Run("timeout", func(t *testing.T) {
		wantOutcome(t, run(t, func(o *render.Options) { o.Timeout = time.Millisecond }, testBigRequest()), string(model.ReasonRenderTimeout))
	})
	t.Run("memory limit", func(t *testing.T) {
		wantOutcome(t, run(t, func(o *render.Options) { o.MemoryLimit = 32 * testMiB }, testBigRequest()), string(model.ReasonRenderLimit))
	})
	t.Run("oversized request", func(t *testing.T) {
		req := testSmallRequest()
		mod := func(o *render.Options) { o.MessageLimit = len(req.Files[0].Path) + len(req.Files[0].Content) - 1 }
		wantOutcome(t, run(t, mod, req), string(model.ReasonRenderLimit))
	})
	t.Run("canceled mid-job", func(t *testing.T) {
		s, logs, dir := testLoggedService(t, nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		j := testStart(ctx, s, testBigRequest())
		testAwaitJobDir(t, dir, j)
		cancel()
		<-j.done
		if !errors.Is(j.err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", j.err)
		}
		wantOutcome(t, logs.String(), "canceled")
	})
	t.Run("canceled while waiting for a slot", func(t *testing.T) {
		s, logs, dir := testLoggedService(t, nil)
		testStandIn(t, s, "sleep 2\n")
		first := testStart(context.Background(), s, testSmallRequest())
		testAwaitJobDir(t, dir, first)

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, err := s.Render(ctx, testSmallRequest()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		wantOutcome(t, logs.String(), "canceled")
		<-first.done
	})
}

func TestIsolationBodiesByteForByte(t *testing.T) {
	if _, ok := model.KeptFields(model.KindService); !ok {
		t.Fatal("Service has no kept fields; the case needs another kind")
	}
	const selector = "a<b>&c"
	doc := "apiVersion: v1\nkind: Service\nmetadata:\n  name: svc\n  namespace: default\nspec:\n  selector:\n    app: \"" + selector + "\"\n"
	res := testIsoRender(t, testIsoService(t, testIsoOptions(t)), testIsoRequest(rpc.File{Path: "svc.yaml", Content: []byte(doc)}))
	testWantObjects(t, res, 1)
	body := res.Objects[0].Body
	if !bytes.Contains(body, []byte(selector)) {
		t.Errorf("body = %s, want the bytes %q unchanged", body, selector)
	}
	if bytes.Contains(body, []byte("\\u"+"003c")) || bytes.Contains(body, []byte("\\u"+"0026")) {
		t.Errorf("body = %s, holds an escaped <, > or &", body)
	}
}
