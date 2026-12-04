package rpc_test

import (
	"context"
	"net"
	"sync"
	"testing"

	"google.golang.org/grpc"

	"github.com/Soo-de/suiro/internal/rpc"
)

const testLimit = 1 << 20

// testFake is a recording rpc.Renderer.
type testFake struct {
	mu    sync.Mutex
	calls int
	reqs  []rpc.RenderRequest
	ctxs  []context.Context
	// fn answers a call; nil returns an empty result.
	fn func(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error)
}

func (f *testFake) Render(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error) {
	f.mu.Lock()
	f.calls++
	f.reqs = append(f.reqs, req)
	f.ctxs = append(f.ctxs, ctx)
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return rpc.RenderResult{}, nil
	}
	return fn(ctx, req)
}

func (f *testFake) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *testFake) lastRequest(t *testing.T) rpc.RenderRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("the renderer was not called")
	}
	return f.reqs[len(f.reqs)-1]
}

func (f *testFake) lastCtx(t *testing.T) context.Context {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ctxs) == 0 {
		t.Fatal("the renderer was not called")
	}
	return f.ctxs[len(f.ctxs)-1]
}

// testServe serves r with NewRendererServer on a loopback port and returns
// its address; the server stops with the test.
func testServe(t *testing.T, r rpc.Renderer, limit int, opts ...grpc.ServerOption) string {
	t.Helper()
	srv, err := rpc.NewRendererServer(r, limit, opts...)
	if err != nil {
		t.Fatalf("NewRendererServer: %v", err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	return ln.Addr().String()
}

func testNewClient(t *testing.T, addr string, limit int) *rpc.RendererClient {
	t.Helper()
	c, err := rpc.NewRendererClient(addr, limit)
	if err != nil {
		t.Fatalf("NewRendererClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// testPair serves f and returns a client for it, both with testLimit.
func testPair(t *testing.T, f *testFake) *rpc.RendererClient {
	t.Helper()
	return testNewClient(t, testServe(t, f, testLimit), testLimit)
}
