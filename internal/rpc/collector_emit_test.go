package rpc_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/Soo-de/suiro/internal/model"
)

// testEmitProbe counts how many SendMsg calls of the server's streams are in
// flight at once. The first send waits for a second one to arrive, so that
// emits that are not serialized overlap on every run; serialized emits never
// reach two, and that wait then ends only by its bound.
type testEmitProbe struct {
	mu       sync.Mutex
	inFlight int
	max      int
	overlap  chan struct{}
	first    sync.Once
	real     sync.Mutex // keeps the real stream safe if emits do overlap
}

func newTestEmitProbe() *testEmitProbe { return &testEmitProbe{overlap: make(chan struct{})} }

func (p *testEmitProbe) enter() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inFlight++
	if p.inFlight > p.max {
		p.max = p.inFlight
	}
	if p.max == 2 {
		select {
		case <-p.overlap:
		default:
			close(p.overlap)
		}
	}
}

func (p *testEmitProbe) leave() {
	p.mu.Lock()
	p.inFlight--
	p.mu.Unlock()
}

func (p *testEmitProbe) maxInFlight() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.max
}

type testEmitStream struct {
	grpc.ServerStream
	p *testEmitProbe
}

func (s testEmitStream) SendMsg(m any) error {
	s.p.enter()
	defer s.p.leave()
	s.p.first.Do(func() {
		select {
		case <-s.p.overlap:
		case <-time.After(300 * time.Millisecond):
		}
	})
	s.p.real.Lock()
	defer s.p.real.Unlock()
	return s.ServerStream.SendMsg(m)
}

func (p *testEmitProbe) option() grpc.ServerOption {
	return grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		return h(srv, testEmitStream{ServerStream: ss, p: p})
	})
}

// A collector that emits from several goroutines at once has its statuses
// sent one at a time, and every one of them arrives.
func TestCollectorEmitsAreSentOneAtATime(t *testing.T) {
	const goroutines, perGoroutine = 8, 10
	probe := newTestEmitProbe()
	f := newTestColFake()
	f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := range goroutines {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for range perGoroutine {
					emit(model.SourceStatus{Source: model.SourceID(fmt.Sprintf("g%d", g)), State: model.SourceConnected})
				}
			}()
		}
		close(start)
		wg.Wait()
		return nil
	}
	addr := testColServe(t, f, testColErrors(), testLimit, probe.option())
	c := testColNewClient(t, addr, testLimit)

	got, err := testColCollect(context.Background(), c, nil)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if len(got) != goroutines*perGoroutine {
		t.Errorf("received %d statuses, want %d", len(got), goroutines*perGoroutine)
	}
	perSource := map[model.SourceID]int{}
	for _, s := range got {
		perSource[s.Source]++
	}
	for g := range goroutines {
		if n := perSource[model.SourceID(fmt.Sprintf("g%d", g))]; n != perGoroutine {
			t.Errorf("source g%d: %d statuses, want %d", g, n, perGoroutine)
		}
	}
	if m := probe.maxInFlight(); m != 1 {
		t.Errorf("%d sends were in flight at once, want at most 1", m)
	}
}
