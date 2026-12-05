package rpc_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testColWait bounds a channel wait only to fail a hung test.
const testColWait = 10 * time.Second

var (
	errTestColInvalid  = errors.New("test: invalid sources")
	errTestColReplaced = errors.New("test: watch replaced")
	errTestColClosed   = errors.New("test: closed")
)

func testColErrors() rpc.CollectorErrors {
	return rpc.CollectorErrors{InvalidSources: errTestColInvalid, WatchReplaced: errTestColReplaced, Closed: errTestColClosed}
}

type testColWatchCall struct {
	sources []model.Source
	ctx     context.Context
}

type testColSnapCall struct {
	key model.ReadKey
	ctx context.Context
}

type testColRefreshCall struct {
	id  model.SourceID
	ctx context.Context
}

// testColFake is a recording rpc.Collector. Each call is recorded and
// signalled on entered before the answer function runs.
type testColFake struct {
	mu       sync.Mutex
	watches  []testColWatchCall
	snaps    []testColSnapCall
	refresh  []testColRefreshCall
	entered  chan struct{}
	watchFn  func(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error
	snapFn   func(ctx context.Context, key model.ReadKey) (model.Snapshot, error)
	refreshF func(ctx context.Context, id model.SourceID) error
}

func newTestColFake() *testColFake {
	return &testColFake{entered: make(chan struct{}, 256)}
}

func (f *testColFake) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	f.mu.Lock()
	f.watches = append(f.watches, testColWatchCall{sources, ctx})
	fn := f.watchFn
	f.mu.Unlock()
	f.entered <- struct{}{}
	if fn == nil {
		return nil
	}
	return fn(ctx, sources, emit)
}

func (f *testColFake) GetSnapshot(ctx context.Context, key model.ReadKey) (model.Snapshot, error) {
	f.mu.Lock()
	f.snaps = append(f.snaps, testColSnapCall{key, ctx})
	fn := f.snapFn
	f.mu.Unlock()
	f.entered <- struct{}{}
	if fn == nil {
		return model.Snapshot{}, nil
	}
	return fn(ctx, key)
}

func (f *testColFake) Refresh(ctx context.Context, id model.SourceID) error {
	f.mu.Lock()
	f.refresh = append(f.refresh, testColRefreshCall{id, ctx})
	fn := f.refreshF
	f.mu.Unlock()
	f.entered <- struct{}{}
	if fn == nil {
		return nil
	}
	return fn(ctx, id)
}

// waitEntered blocks until one more call has reached the fake.
func (f *testColFake) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-f.entered:
	case <-time.After(testColWait):
		t.Fatal("the collector was not called")
	}
}

// callCount is the number of calls of every method that reached the fake.
func (f *testColFake) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.watches) + len(f.snaps) + len(f.refresh)
}

func (f *testColFake) lastWatch(t *testing.T) testColWatchCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.watches) == 0 {
		t.Fatal("Watch was not called")
	}
	return f.watches[len(f.watches)-1]
}

func (f *testColFake) lastSnap(t *testing.T) testColSnapCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.snaps) == 0 {
		t.Fatal("GetSnapshot was not called")
	}
	return f.snaps[len(f.snaps)-1]
}

func (f *testColFake) lastRefresh(t *testing.T) testColRefreshCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.refresh) == 0 {
		t.Fatal("Refresh was not called")
	}
	return f.refresh[len(f.refresh)-1]
}

// testColServe serves c with NewCollectorServer on a loopback port; the
// server stops with the test.
func testColServe(t *testing.T, c rpc.Collector, errs rpc.CollectorErrors, limit int, opts ...grpc.ServerOption) string {
	t.Helper()
	srv, err := rpc.NewCollectorServer(c, errs, limit, opts...)
	if err != nil {
		t.Fatalf("NewCollectorServer: %v", err)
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

func testColNewClient(t *testing.T, addr string, limit int) *rpc.CollectorClient {
	t.Helper()
	c, err := rpc.NewCollectorClient(addr, limit)
	if err != nil {
		t.Fatalf("NewCollectorClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// testColPair serves f with the test CollectorErrors and returns a client,
// both with testLimit.
func testColPair(t *testing.T, f *testColFake) *rpc.CollectorClient {
	t.Helper()
	return testColNewClient(t, testColServe(t, f, testColErrors(), testLimit), testLimit)
}

// testColPairErrs is testColPair with other CollectorErrors.
func testColPairErrs(t *testing.T, f *testColFake, errs rpc.CollectorErrors) *rpc.CollectorClient {
	t.Helper()
	return testColNewClient(t, testColServe(t, f, errs, testLimit), testLimit)
}

// testColRaw returns a raw generated client of a server for f, and its address.
func testColRaw(t *testing.T, f *testColFake, opts ...grpc.DialOption) (suirov1.CollectorServiceClient, string) {
	t.Helper()
	addr := testColServe(t, f, testColErrors(), testLimit)
	return suirov1.NewCollectorServiceClient(testRawConn(t, addr, opts...)), addr
}

// testColCollect runs Watch and returns the emitted statuses and the error.
func testColCollect(ctx context.Context, c rpc.Collector, sources []model.Source) ([]model.SourceStatus, error) {
	var got []model.SourceStatus
	err := c.Watch(ctx, sources, func(s model.SourceStatus) { got = append(got, s) })
	return got, err
}
