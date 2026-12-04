package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/telemetry"
)

const testGRPCLimit = 1 << 20

// testLogBuf is a log sink that is safe to read while the program writes.
type testLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *testLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// lines returns the JSON log lines decoded.
func (b *testLogBuf) lines(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	text := b.buf.String()
	b.mu.Unlock()
	var out []map[string]any
	for _, l := range strings.Split(text, "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line %q is not JSON: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

// find returns the first line with message msg.
func (b *testLogBuf) find(t *testing.T, msg string) map[string]any {
	t.Helper()
	for _, m := range b.lines(t) {
		if m["msg"] == msg {
			return m
		}
	}
	return nil
}

// waitFor polls the log for a line with message msg.
func (b *testLogBuf) waitFor(t *testing.T, msg string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := b.find(t, msg); m != nil {
			return m
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %q log line within 10s", msg)
	return nil
}

func testNewLogger(buf *testLogBuf) *slog.Logger {
	return telemetry.NewLogger(buf, slog.LevelDebug, "renderer-test")
}

// testGRPCFake is a rpc.Renderer whose answer a test provides.
type testGRPCFake struct {
	fn func(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error)
}

func (f testGRPCFake) Render(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error) {
	if f.fn == nil {
		return rpc.RenderResult{}, nil
	}
	return f.fn(ctx, req)
}

func testGRPCConfig(workers int) config.Renderer {
	return config.Renderer{
		Limits:            config.Limits{ObjectLimit: 1000, MessageLimit: testGRPCLimit},
		GRPCAddr:          "127.0.0.1:0",
		RenderTimeout:     10 * time.Second,
		RenderMemory:      1 << 30,
		RenderWorkers:     workers,
		ExpectationsLimit: 100,
	}
}

func testListen(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// testServing is a running serveGRPC.
type testServing struct {
	addr   string
	cancel context.CancelFunc
	done   chan error
	logs   *testLogBuf
}

// testStartServing runs serveGRPC for r with the given workers and stop timeout.
func testStartServing(t *testing.T, r rpc.Renderer, workers int, stopTimeout time.Duration) *testServing {
	t.Helper()
	srv, err := newRendererServer(r, testGRPCConfig(workers))
	if err != nil {
		t.Fatalf("newRendererServer: %v", err)
	}
	ln := testListen(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := &testServing{addr: ln.Addr().String(), cancel: cancel, done: make(chan error, 1), logs: &testLogBuf{}}
	go func() { s.done <- serveGRPC(ctx, ln, srv, stopTimeout, testNewLogger(s.logs)) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-s.done:
			_ = err // the tests that care read it through wait
		case <-time.After(15 * time.Second):
			t.Error("serveGRPC did not return at cleanup")
		}
	})
	return s
}

// wait returns serveGRPC's result, failing the test after limit.
func (s *testServing) wait(t *testing.T, limit time.Duration) error {
	t.Helper()
	select {
	case err := <-s.done:
		s.done <- err
		return err
	case <-time.After(limit):
		t.Fatalf("serveGRPC did not return within %v", limit)
		return nil
	}
}

func testGRPCClient(t *testing.T, addr string) *rpc.RendererClient {
	t.Helper()
	c, err := rpc.NewRendererClient(addr, testGRPCLimit)
	if err != nil {
		t.Fatalf("NewRendererClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func testGRPCRequest() rpc.RenderRequest {
	return rpc.RenderRequest{Source: "git:shop/web", Kind: model.RenderPlain, Path: "a"}
}

func testResultOf(name string) rpc.RenderResult {
	return rpc.RenderResult{Problems: []model.Problem{{Reason: model.ReasonRenderFailed, Subject: name}}}
}

func wantRefused(t *testing.T, addr string) {
	t.Helper()
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(context.Background(), "tcp", addr)
	if err == nil {
		_ = conn.Close()
		t.Errorf("connection to %s succeeded, want it refused", addr)
	}
}

func TestServeGRPCServesAndStopsWithoutCalls(t *testing.T) {
	s := testStartServing(t, testGRPCFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
		return testResultOf("ok"), nil
	}}, 2, 5*time.Second)

	res, err := testGRPCClient(t, s.addr).Render(context.Background(), testGRPCRequest())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !reflect.DeepEqual(res, testResultOf("ok")) {
		t.Errorf("result = %+v", res)
	}

	start := time.Now()
	s.cancel()
	if err := s.wait(t, 3*time.Second); err != nil {
		t.Errorf("serveGRPC = %v, want nil", err)
	}
	if d := time.Since(start); d > time.Second+500*time.Millisecond {
		t.Errorf("stop took %v, want about 1s at most", d)
	}
	wantRefused(t, s.addr)
}

func TestServeGRPCFinishesRunningCall(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	s := testStartServing(t, testGRPCFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
		close(started)
		<-release
		return testResultOf("late"), nil
	}}, 2, 10*time.Second)

	type outcome struct {
		res rpc.RenderResult
		err error
	}
	got := make(chan outcome, 1)
	c := testGRPCClient(t, s.addr)
	go func() {
		res, err := c.Render(context.Background(), testGRPCRequest())
		got <- outcome{res, err}
	}()
	<-started
	s.cancel()

	select {
	case err := <-s.done:
		t.Fatalf("serveGRPC returned %v while a call was running", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	o := <-got
	if o.err != nil || !reflect.DeepEqual(o.res, testResultOf("late")) {
		t.Errorf("call = %+v, %v, want the full result", o.res, o.err)
	}
	if err := s.wait(t, 5*time.Second); err != nil {
		t.Errorf("serveGRPC = %v, want nil", err)
	}
	if s.logs.find(t, "stop cut off running renders") != nil {
		t.Error("warning logged though the call finished in time")
	}
}

func TestServeGRPCCutsOffCallPastStopTimeout(t *testing.T) {
	const stopTimeout = 400 * time.Millisecond
	started := make(chan struct{})
	var canceledAt atomic.Int64
	var returned atomic.Bool
	s := testStartServing(t, testGRPCFake{fn: func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
		close(started)
		<-ctx.Done()
		canceledAt.Store(time.Now().UnixNano())
		time.Sleep(200 * time.Millisecond) // cleanup the handler still has to do
		returned.Store(true)
		return rpc.RenderResult{}, ctx.Err()
	}}, 2, stopTimeout)

	errc := make(chan error, 1)
	c := testGRPCClient(t, s.addr)
	go func() {
		_, err := c.Render(context.Background(), testGRPCRequest())
		errc <- err
	}()
	<-started
	cancelled := time.Now()
	s.cancel()

	if err := s.wait(t, 10*time.Second); err != nil {
		t.Errorf("serveGRPC = %v, want nil", err)
	}
	if !returned.Load() {
		t.Error("serveGRPC returned before the running Render did")
	}
	at := time.Unix(0, canceledAt.Load())
	if d := at.Sub(cancelled); d < stopTimeout-50*time.Millisecond || d > stopTimeout+3*time.Second {
		t.Errorf("the call's ctx ended %v after the cancel, want about %v", d, stopTimeout)
	}
	if s.logs.find(t, "stop cut off running renders") == nil {
		t.Error("no \"stop cut off running renders\" line in the log")
	} else if lvl := s.logs.find(t, "stop cut off running renders")["level"]; lvl != "WARN" {
		t.Errorf("level = %v, want WARN", lvl)
	}
	select {
	case err := <-errc:
		if err == nil {
			t.Error("the cut-off call succeeded, want an error")
		}
	case <-time.After(5 * time.Second):
		t.Error("the cut-off call never returned")
	}
}

func TestServeGRPCClosedListener(t *testing.T) {
	srv, err := newRendererServer(testGRPCFake{}, testGRPCConfig(1))
	if err != nil {
		t.Fatalf("newRendererServer: %v", err)
	}
	ln := testListen(t)
	_ = ln.Close()
	errc := make(chan error, 1)
	go func() {
		errc <- serveGRPC(context.Background(), ln, srv, time.Second, testNewLogger(&testLogBuf{}))
	}()
	select {
	case err := <-errc:
		if err == nil {
			t.Error("serveGRPC = nil on a closed listener")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serveGRPC did not return on a closed listener")
	}
}

// testFailingListener accepts until fail is closed, then fails every Accept.
type testFailingListener struct {
	net.Listener
	fail  chan struct{}
	conns chan net.Conn
	err   error
}

func testNewFailingListener(t *testing.T, err error) *testFailingListener {
	t.Helper()
	l := &testFailingListener{Listener: testListen(t), fail: make(chan struct{}), conns: make(chan net.Conn), err: err}
	go func() {
		for {
			c, aerr := l.Listener.Accept()
			if aerr != nil {
				return
			}
			select {
			case l.conns <- c:
			case <-l.fail:
				_ = c.Close()
				return
			}
		}
	}()
	return l
}

func (l *testFailingListener) Accept() (net.Conn, error) {
	select {
	case <-l.fail:
		return nil, l.err
	default:
	}
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.fail:
		return nil, l.err
	}
}

func TestServeGRPCDrainsHandlersWhenServingFails(t *testing.T) {
	errAccept := errors.New("accept failed permanently")
	started := make(chan struct{})
	release := make(chan struct{})
	var returned atomic.Bool
	srv, err := newRendererServer(testGRPCFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
		close(started)
		<-release
		returned.Store(true)
		return testResultOf("late"), nil
	}}, testGRPCConfig(2))
	if err != nil {
		t.Fatalf("newRendererServer: %v", err)
	}
	ln := testNewFailingListener(t, errAccept)
	done := make(chan error, 1)
	go func() {
		done <- serveGRPC(context.Background(), ln, srv, 10*time.Second, testNewLogger(&testLogBuf{}))
	}()

	c := testGRPCClient(t, ln.Addr().String())
	callErr := make(chan error, 1)
	go func() {
		_, err := c.Render(context.Background(), testGRPCRequest())
		callErr <- err
	}()
	<-started
	close(ln.fail)

	select {
	case err := <-done:
		t.Fatalf("serveGRPC returned %v while a call was running", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)

	select {
	case err := <-done:
		if !errors.Is(err, errAccept) {
			t.Errorf("serveGRPC = %v, want the accept error", err)
		}
		if !returned.Load() {
			t.Error("serveGRPC returned before the running Render did")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveGRPC did not return after the call finished")
	}
	if err := <-callErr; err != nil {
		t.Logf("call ended with %v", err)
	}
}

func TestServeGRPCLogsServingAddress(t *testing.T) {
	s := testStartServing(t, testGRPCFake{}, 1, time.Second)
	line := s.logs.waitFor(t, "serving")
	if line["addr"] != s.addr {
		t.Errorf("addr = %v, want %s", line["addr"], s.addr)
	}
	if !strings.HasPrefix(s.addr, "127.0.0.1:") || strings.HasSuffix(s.addr, ":0") {
		t.Errorf("fixture address %q is not a real address", s.addr)
	}
}

func TestRendererServerConcurrency(t *testing.T) {
	// run starts two concurrent calls that block in the renderer and
	// returns the most calls the renderer saw at once.
	run := func(t *testing.T, workers int, wantBoth bool) int32 {
		t.Helper()
		var running, peak atomic.Int32
		release := make(chan struct{})
		var warm atomic.Bool
		s := testStartServing(t, testGRPCFake{fn: func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
			if !warm.Load() {
				return rpc.RenderResult{}, nil
			}
			n := running.Add(1)
			defer running.Add(-1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return rpc.RenderResult{}, nil
		}}, workers, 5*time.Second)
		c := testGRPCClient(t, s.addr)
		// A finished call lets the client learn the server's stream limit.
		if _, err := c.Render(context.Background(), testGRPCRequest()); err != nil {
			t.Fatalf("warm-up Render: %v", err)
		}
		warm.Store(true)

		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := c.Render(context.Background(), testGRPCRequest()); err != nil {
					t.Errorf("Render: %v", err)
				}
			}()
		}
		if wantBoth {
			deadline := time.Now().Add(5 * time.Second)
			for running.Load() < 2 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
		} else {
			time.Sleep(500 * time.Millisecond)
		}
		inside := running.Load()
		close(release)
		wg.Wait()
		return inside
	}

	t.Run("one worker serializes", func(t *testing.T) {
		if inside := run(t, 1, false); inside != 1 {
			t.Errorf("%d calls inside the renderer at once, want 1", inside)
		}
	})
	t.Run("two workers overlap", func(t *testing.T) {
		if inside := run(t, 2, true); inside != 2 {
			t.Errorf("%d calls inside the renderer at once, want 2", inside)
		}
	})
}

func TestRunRendererAddressInUse(t *testing.T) {
	ln := testListen(t)
	cfg := testGRPCConfig(1)
	cfg.GRPCAddr = ln.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := RunRenderer(ctx, cfg, testNewLogger(&testLogBuf{})); err == nil {
		t.Error("RunRenderer = nil with the address in use")
	}
}

func TestRunRendererBadServiceOptions(t *testing.T) {
	ln := testListen(t)
	addr := ln.Addr().String()
	_ = ln.Close()
	cfg := testGRPCConfig(1)
	cfg.GRPCAddr = addr
	cfg.RenderTimeout = 0
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := RunRenderer(ctx, cfg, testNewLogger(&testLogBuf{}))
	if err == nil {
		t.Fatal("RunRenderer = nil with RenderTimeout 0")
	}
	if !strings.HasPrefix(err.Error(), "render service: ") {
		t.Errorf("error = %q, want prefix \"render service: \"", err)
	}
	wantRefused(t, addr)
}

func TestRunRendererServesAndStops(t *testing.T) {
	cfg := testGRPCConfig(2)
	logs := &testLogBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunRenderer(ctx, cfg, testNewLogger(logs)) }()

	if logs.waitFor(t, "starting") == nil {
		t.Fatal("no starting line")
	}
	addr, _ := logs.waitFor(t, "serving")["addr"].(string)
	if addr == "" || strings.HasSuffix(addr, ":0") {
		t.Fatalf("serving addr = %q, want the real address", addr)
	}
	cc, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	defer func() { _ = cc.Close() }()
	hctx, hcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer hcancel()
	resp, err := grpc_health_v1.NewHealthClient(cc).Check(hctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health Check: %v", err)
	}
	if resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
		t.Errorf("health = %v, want SERVING", resp.GetStatus())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("RunRenderer = %v, want nil after the cancel", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunRenderer did not return after the cancel")
	}
}

func TestNewRendererServerRejectsBadInput(t *testing.T) {
	if _, err := newRendererServer(nil, testGRPCConfig(1)); err == nil {
		t.Error("newRendererServer(nil) = nil error")
	}
	cfg := testGRPCConfig(1)
	cfg.MessageLimit = 0
	if _, err := newRendererServer(testGRPCFake{}, cfg); err == nil {
		t.Error("newRendererServer with MessageLimit 0 = nil error")
	}
}
