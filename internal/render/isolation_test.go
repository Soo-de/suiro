package render_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	testIsoCM  = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\n"
	testMiB    = 1 << 20
	testMsgOOM = "memory limit reached"

	// testSlowTimeout lets the 40-object job finish under -race on an
	// efficiency core, where it took 117-121 s on an M3 (about 30 s on a
	// performance core).
	testSlowTimeout = 5 * time.Minute
)

func testIsoOptions(t *testing.T) render.Options {
	t.Helper()
	return render.Options{
		Timeout:           60 * time.Second,
		MemoryLimit:       1 << 30,
		Workers:           1,
		ObjectLimit:       1000,
		MessageLimit:      128 * testMiB,
		ExpectationsLimit: 100,
		TempDir:           t.TempDir(),
	}
}

func testIsoService(t *testing.T, o render.Options) *render.Service {
	t.Helper()
	s, err := render.New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func testIsoRequest(files ...rpc.File) rpc.RenderRequest {
	return rpc.RenderRequest{Source: "git:iso", Kind: model.RenderPlain, Namespace: "default", Files: files}
}

func testSmallRequest() rpc.RenderRequest {
	return testIsoRequest(rpc.File{Path: "a.yaml", Content: []byte(testIsoCM)})
}

// testBigRequest is a plain tree of 40 ConfigMaps of about 1 MiB each.
func testBigRequest() rpc.RenderRequest {
	var files []rpc.File
	filler := strings.Repeat("x", testMiB)
	for i := range 40 {
		doc := fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm%02d\ndata:\n  a: %s\n", i, filler)
		files = append(files, rpc.File{Path: fmt.Sprintf("f%02d.yaml", i), Content: []byte(doc)})
	}
	return testIsoRequest(files...)
}

func testIsoRender(t *testing.T, s *render.Service, req rpc.RenderRequest) rpc.RenderResult {
	t.Helper()
	res, err := s.Render(context.Background(), req)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return res
}

func testWantFailure(t *testing.T, res rpc.RenderResult, reason model.ReasonCode, message string) {
	t.Helper()
	if len(res.Objects) != 0 {
		t.Errorf("objects = %d, want none", len(res.Objects))
	}
	if len(res.Problems) != 1 {
		t.Fatalf("problems = %+v, want exactly one", res.Problems)
	}
	if p := res.Problems[0]; p.Reason != reason || p.Message != message || p.Subject != "git:iso" {
		t.Errorf("problem = %+v, want reason %q, message %q, subject git:iso", p, reason, message)
	}
}

func testWantObjects(t *testing.T, res rpc.RenderResult, n int) {
	t.Helper()
	if len(res.Problems) != 0 || len(res.Objects) != n {
		t.Fatalf("result = %d objects, problems %+v; want %d objects and none", len(res.Objects), res.Problems, n)
	}
}

func testWantEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("TempDir holds %v after the job, want nothing", entries)
	}
}

// testRunningJob is one Render in the background.
type testRunningJob struct {
	res  rpc.RenderResult
	err  error
	done chan struct{}
}

func testStart(ctx context.Context, s *render.Service, req rpc.RenderRequest) *testRunningJob {
	j := &testRunningJob{done: make(chan struct{})}
	go func() {
		defer close(j.done)
		j.res, j.err = s.Render(ctx, req)
	}()
	return j
}

// testAwaitJobDir returns the first entry that appears in dir while j runs.
func testAwaitJobDir(t *testing.T, dir string, j *testRunningJob) os.FileInfo {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) > 0 {
			info, err := entries[0].Info()
			if err != nil {
				t.Fatal(err)
			}
			return info
		}
		select {
		case <-j.done:
			t.Fatal("the job ended without a job directory appearing in TempDir")
		case <-deadline:
			t.Fatal("no job directory appeared in TempDir")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestIsolationTimeout(t *testing.T) {
	o := testIsoOptions(t)
	o.Timeout = time.Millisecond
	s := testIsoService(t, o)
	start := time.Now()
	res := testIsoRender(t, s, testBigRequest())
	// Timeout plus the 2s wait delay, with room for a loaded machine.
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("job with a 1ms timeout took %v", d)
	}
	testWantFailure(t, res, model.ReasonRenderTimeout, "time limit reached")
	testWantEmptyDir(t, o.TempDir)
}

func TestIsolationMemoryLimit(t *testing.T) {
	req := testBigRequest()
	for _, limit := range []int64{testMiB, 32 * testMiB} {
		t.Run(fmt.Sprintf("%d MiB", limit/testMiB), func(t *testing.T) {
			o := testIsoOptions(t)
			o.MemoryLimit = limit
			res := testIsoRender(t, testIsoService(t, o), req)
			testWantFailure(t, res, model.ReasonRenderLimit, testMsgOOM)
			testWantEmptyDir(t, o.TempDir)
		})
	}
	t.Run("large limit", func(t *testing.T) {
		o := testIsoOptions(t)
		o.MemoryLimit = 2 << 30
		o.Timeout = testSlowTimeout
		testWantObjects(t, testIsoRender(t, testIsoService(t, o), req), 40)
		testWantEmptyDir(t, o.TempDir)
	})
}

func TestIsolationTempDirAfterSuccessAndContentProblem(t *testing.T) {
	o := testIsoOptions(t)
	s := testIsoService(t, o)
	testWantObjects(t, testIsoRender(t, s, testSmallRequest()), 1)
	testWantEmptyDir(t, o.TempDir)

	res := testIsoRender(t, s, testIsoRequest(rpc.File{Path: "a.yaml", Content: []byte("a: b: c\n")}))
	testWantFailure(t, res, model.ReasonRenderFailed, "invalid YAML in a.yaml:1")
	testWantEmptyDir(t, o.TempDir)
}

func TestIsolationCancelMidJob(t *testing.T) {
	o := testIsoOptions(t)
	s := testIsoService(t, o)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	j := testStart(ctx, s, testBigRequest())

	info := testAwaitJobDir(t, o.TempDir, j)
	if !info.IsDir() || info.Mode().Perm() != 0o700 || !strings.HasPrefix(info.Name(), "suiro-render-") {
		t.Errorf("job directory %q mode %v, want a 0700 directory named suiro-render-*", info.Name(), info.Mode())
	}
	cancel()
	select {
	case <-j.done:
	case <-time.After(10 * time.Second):
		t.Fatal("Render did not return after its context was canceled")
	}
	if !errors.Is(j.err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", j.err)
	}
	if !reflect.DeepEqual(j.res, rpc.RenderResult{}) {
		t.Errorf("result = %d objects, problems %+v; want the zero result", len(j.res.Objects), j.res.Problems)
	}
	testWantEmptyDir(t, o.TempDir)

	// The slot of the canceled job is free again.
	testWantObjects(t, testIsoRender(t, s, testSmallRequest()), 1)
}

func TestIsolationWaitingForASlotHonoursContext(t *testing.T) {
	o := testIsoOptions(t)
	o.Timeout = testSlowTimeout
	s := testIsoService(t, o)
	req := testBigRequest()
	first := testStart(context.Background(), s, req)
	testAwaitJobDir(t, o.TempDir, first)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	res, err := s.Render(ctx, req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded", err)
	}
	if !reflect.DeepEqual(res, rpc.RenderResult{}) {
		t.Errorf("result has %d objects, problems %+v; want the zero result", len(res.Objects), res.Problems)
	}
	<-first.done
	if first.err != nil {
		t.Fatalf("first job: %v", first.err)
	}
	testWantObjects(t, first.res, 40)
	testWantEmptyDir(t, o.TempDir)
}

func TestIsolationOneWorkerTwoConcurrentJobs(t *testing.T) {
	o := testIsoOptions(t)
	s := testIsoService(t, o)
	names := []string{"first", "second"}
	var jobs []*testRunningJob
	for _, n := range names {
		doc := strings.Replace(testIsoCM, "name: cm", "name: "+n, 1)
		req := testIsoRequest(rpc.File{Path: n + ".yaml", Content: []byte(doc)})
		jobs = append(jobs, testStart(context.Background(), s, req))
	}
	for i, j := range jobs {
		<-j.done
		if j.err != nil {
			t.Fatalf("job %s: %v", names[i], j.err)
		}
		testWantObjects(t, j.res, 1)
		if want := model.NewObjectKey("k8s:core/ConfigMap", "default", names[i]); j.res.Objects[0].Key != want {
			t.Errorf("job %s key = %s, want %s", names[i], j.res.Objects[0].Key, want)
		}
	}
	testWantEmptyDir(t, o.TempDir)
}

func TestIsolationRequestOverMessageLimitStartsNoJob(t *testing.T) {
	o := testIsoOptions(t)
	req := testSmallRequest()
	o.MessageLimit = len(req.Files[0].Path) + len(req.Files[0].Content) - 1
	// No job directory can be made here, so only a check made before it
	// answers with the Problem.
	o.TempDir += "/missing"
	res := testIsoRender(t, testIsoService(t, o), req)
	testWantFailure(t, res, model.ReasonRenderLimit, "request over the message size limit")
}

// testSyncBuffer collects log output written from any goroutine.
type testSyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *testSyncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *testSyncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func TestIsolationLogsOneLinePerJobWithoutSecrets(t *testing.T) {
	const (
		inContent = "PLANTEDCONTENTTOKEN"
		inField   = "plantedfieldtoken"
		inEnv     = "PLANTEDENVTOKEN"
	)
	t.Setenv("SUIRO_PLANTED_SECRET", inEnv)

	secretCM := testIsoCM + "data:\n  password: " + inContent + "\n"
	request := func(content string) rpc.RenderRequest {
		return testIsoRequest(rpc.File{Path: inField + ".yaml", Content: []byte(content)})
	}
	withNamespace := request("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm}\ndata: {a: " + inContent + "}\n")
	withNamespace.Namespace = inField
	missingPath := request(secretCM)
	missingPath.Path = inField

	big := testBigRequest()
	big.Files[0].Content = append(big.Files[0].Content, []byte("  b: "+inContent+"\n")...)

	cases := []struct {
		name string
		mod  func(*render.Options)
		req  rpc.RenderRequest
	}{
		{"success", nil, request(secretCM)},
		{"namespace field", nil, withNamespace},
		{"invalid YAML", nil, request("password: " + inContent + ": " + inContent + "\n")},
		{"not an object", nil, request(inContent + "\n")},
		{"missing path", nil, missingPath},
		{"timeout", func(o *render.Options) { o.Timeout = time.Millisecond }, request(secretCM)},
		{"memory limit", func(o *render.Options) { o.MemoryLimit = 32 * testMiB }, big},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs testSyncBuffer
			o := testIsoOptions(t)
			o.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			if c.mod != nil {
				c.mod(&o)
			}
			res := testIsoRender(t, testIsoService(t, o), c.req)

			out := logs.String()
			if n := strings.Count(out, "\n"); n != 1 {
				t.Errorf("log lines = %d, want 1:\n%.2000s", n, out)
			}
			for _, token := range []string{inContent, inField, inEnv} {
				if strings.Contains(out, token) {
					t.Errorf("log holds the planted token %s:\n%.2000s", token, out)
				}
			}
			for _, want := range []string{"git:iso", string(model.RenderPlain)} {
				if !strings.Contains(out, want) {
					t.Errorf("log line lacks %q: %.2000s", want, out)
				}
			}
			for _, p := range res.Problems {
				if strings.Contains(p.Message, inContent) || strings.Contains(p.Message, inEnv) {
					t.Errorf("problem message holds a planted token: %q", p.Message)
				}
			}
		})
	}
}

func TestIsolationWorkerCommand(t *testing.T) {
	t.Setenv("SUIRO_PLANTED_SECRET", "PLANTEDENVTOKEN")
	s := testIsoService(t, testIsoOptions(t))
	dir := t.TempDir()
	cmd := render.Command(s, context.Background(), dir)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != exe {
		t.Errorf("Path = %q, want %q", cmd.Path, exe)
	}
	if len(cmd.Args) != 2 || cmd.Args[1] != testWorkerMarker {
		t.Errorf("Args = %q, want the executable and %s", cmd.Args, testWorkerMarker)
	}
	env := slices.Clone(cmd.Env)
	slices.Sort(env)
	want := []string{"HOME=" + dir, "TMPDIR=" + dir}
	if render.RaceEnabled {
		want = []string{"GORACE=atexit_sleep_ms=0", "HOME=" + dir, "TMPDIR=" + dir}
	}
	if !slices.Equal(env, want) {
		t.Errorf("Env = %q, want %q", env, want)
	}
	if cmd.Dir != dir {
		t.Errorf("Dir = %q, want %q", cmd.Dir, dir)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Errorf("SysProcAttr = %+v, want Setpgid", cmd.SysProcAttr)
	}
	if cmd.Cancel == nil {
		t.Error("Cancel is not set")
	}
	if cmd.WaitDelay != 2*time.Second {
		t.Errorf("WaitDelay = %v, want 2s", cmd.WaitDelay)
	}
}

// testSettings mirrors the settings message of the worker protocol; gob
// matches fields by name.
type testSettings struct {
	Timeout           time.Duration
	MemoryLimit       int64
	ObjectLimit       int
	MessageLimit      int
	ExpectationsLimit int
	Dir               string
}

// testWorker is a job's worker command with generous settings for it.
func testWorker(t *testing.T) (*exec.Cmd, testSettings) {
	t.Helper()
	s := testIsoService(t, testIsoOptions(t))
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return render.Command(s, ctx, dir), testSettings{
		Timeout:           30 * time.Second,
		MemoryLimit:       1 << 30,
		ObjectLimit:       1000,
		MessageLimit:      testMiB,
		ExpectationsLimit: 100,
		Dir:               dir,
	}
}

func testWantExit(t *testing.T, err error, code int) {
	t.Helper()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != code {
		t.Errorf("worker ended with %v, want exit status %d", err, code)
	}
}

func TestIsolationWorkerProtocol(t *testing.T) {
	t.Run("result", func(t *testing.T) {
		cmd, settings := testWorker(t)
		var in, out, errOut bytes.Buffer
		enc := gob.NewEncoder(&in)
		if err := enc.Encode(settings); err != nil {
			t.Fatal(err)
		}
		if err := enc.Encode(testSmallRequest()); err != nil {
			t.Fatal(err)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = &in, &out, &errOut
		if err := cmd.Run(); err != nil {
			t.Fatalf("worker: %v (stderr %.2000s)", err, errOut.String())
		}
		if errOut.Len() != 0 {
			t.Errorf("stderr = %.2000s, want nothing", errOut.String())
		}
		dec := json.NewDecoder(&out)
		dec.DisallowUnknownFields()
		var res rpc.RenderResult
		if err := dec.Decode(&res); err != nil {
			t.Fatalf("stdout is not a result: %v", err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			t.Errorf("stdout holds more than one value: %v", err)
		}
		testWantObjects(t, res, 1)
	})
	t.Run("bad settings", func(t *testing.T) {
		cmd, _ := testWorker(t)
		var out bytes.Buffer
		cmd.Stdin, cmd.Stdout = strings.NewReader("this is not gob"), &out
		testWantExit(t, cmd.Run(), 4)
		if out.Len() != 0 {
			t.Errorf("stdout = %.200q, want nothing", out.String())
		}
	})
	t.Run("no request", func(t *testing.T) {
		cmd, settings := testWorker(t)
		var in bytes.Buffer
		if err := gob.NewEncoder(&in).Encode(settings); err != nil {
			t.Fatal(err)
		}
		cmd.Stdin = &in
		testWantExit(t, cmd.Run(), 4)
	})
	t.Run("self-timeout", func(t *testing.T) {
		// The request never arrives and stdin stays open, so only the
		// worker's own timer (Timeout plus 5s) can end it.
		cmd, settings := testWorker(t)
		settings.Timeout = time.Millisecond
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if err := gob.NewEncoder(stdin).Encode(settings); err != nil {
			t.Error(err)
		}
		testWantExit(t, cmd.Wait(), 5)
	})
}

func TestIsolationDenyNetwork(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer srv.Close()

	report := testProbe(t, srv.Listener.Addr().String())
	if report.DenyError != "" {
		t.Fatalf("DenyNetwork: %s", report.DenyError)
	}
	wantErr := render.ErrNoNetwork.Error()
	if report.HTTPError == "" {
		t.Error("http.Get succeeded after DenyNetwork")
	} else if !strings.Contains(report.HTTPError, wantErr) {
		t.Errorf("http.Get error = %q, want it to contain %q", report.HTTPError, wantErr)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("server saw %d requests, want none", n)
	}
	if report.LookupError == "" {
		t.Error("net.LookupHost succeeded after DenyNetwork")
	} else if !strings.Contains(report.LookupError, wantErr) {
		t.Errorf("net.LookupHost error = %q, want it to contain %q", report.LookupError, wantErr)
	}
}

// testProbe re-executes the test binary as the network probe (see TestMain).
func testProbe(t *testing.T, tcpAddr string) testProbeReport {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A short directory: Unix socket paths have a small length limit.
	dir, err := os.MkdirTemp("", "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, testProbeMarker, tcpAddr, dir) //nolint:gosec // the test binary itself
	cmd.Env = []string{}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe: %v\n%.4000s", err, errOut.String())
	}
	var r testProbeReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("probe output %q: %v", out.String(), err)
	}
	return r
}
