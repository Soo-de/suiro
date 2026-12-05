package rpc_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testColMethod runs one Collector method through a client with a fake whose
// answer is fn(ctx) (the error, for snapshots with a zero snapshot).
type testColMethod struct {
	name   string
	prefix string
	set    func(f *testColFake, fn func(ctx context.Context) error)
	call   func(t *testing.T, ctx context.Context, c *rpc.CollectorClient) error
}

func testColMethods() []testColMethod {
	return []testColMethod{
		{
			name: "Watch", prefix: "rpc: watch: ",
			set: func(f *testColFake, fn func(context.Context) error) {
				f.watchFn = func(ctx context.Context, _ []model.Source, _ func(model.SourceStatus)) error { return fn(ctx) }
			},
			call: func(_ *testing.T, ctx context.Context, c *rpc.CollectorClient) error {
				return c.Watch(ctx, nil, func(model.SourceStatus) {})
			},
		},
		{
			name: "GetSnapshot", prefix: "rpc: get snapshot: ",
			set: func(f *testColFake, fn func(context.Context) error) {
				f.snapFn = func(ctx context.Context, _ model.ReadKey) (model.Snapshot, error) { return model.Snapshot{}, fn(ctx) }
			},
			call: func(t *testing.T, ctx context.Context, c *rpc.CollectorClient) error {
				t.Helper()
				snap, err := c.GetSnapshot(ctx, model.ReadKey{Source: "git:a/b"})
				if err != nil && !reflect.DeepEqual(snap, model.Snapshot{}) {
					t.Errorf("GetSnapshot returned a snapshot together with %v", err)
				}
				return err
			},
		},
		{
			name: "Refresh", prefix: "rpc: refresh: ",
			set: func(f *testColFake, fn func(context.Context) error) {
				f.refreshF = func(ctx context.Context, _ model.SourceID) error { return fn(ctx) }
			},
			call: func(_ *testing.T, ctx context.Context, c *rpc.CollectorClient) error {
				return c.Refresh(ctx, "git:a/b")
			},
		},
	}
}

func testColMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if errors.As(err, &gs) {
		return gs.GRPCStatus().Message()
	}
	return ""
}

func testColNotSentinel(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, rpc.ErrUnknownSource) || errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("error %v is a sentinel", err)
	}
}

func TestCollectorSentinelsArriveUnwrapped(t *testing.T) {
	for _, m := range testColMethods() {
		for _, sentinel := range []error{rpc.ErrUnknownSource, rpc.ErrNoCompleteRead} {
			for _, wrapped := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%v/wrapped=%v", m.name, sentinel, wrapped), func(t *testing.T) {
					f := newTestColFake()
					ret := sentinel
					if wrapped {
						ret = fmt.Errorf("detail: %w", sentinel)
					}
					m.set(f, func(context.Context) error { return ret })
					err := m.call(t, context.Background(), testColPair(t, f))
					if err != sentinel { //nolint:errorlint // the contract is identity
						t.Errorf("error = %v, want the sentinel itself", err)
					}
				})
			}
		}
	}
}

func TestCollectorOwnErrorsGetStatusCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
		msg  string
	}{
		{"invalid", errTestColInvalid, codes.InvalidArgument, "watch list rejected"},
		{"replaced", errTestColReplaced, codes.Aborted, "watch replaced by a newer one"},
		{"closed", errTestColClosed, codes.Unavailable, "collector closed"},
	}
	for _, m := range testColMethods() {
		for _, tc := range cases {
			for _, wrapped := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/wrapped=%v", m.name, tc.name, wrapped), func(t *testing.T) {
					f := newTestColFake()
					ret := tc.err
					if wrapped {
						ret = fmt.Errorf("secret detail: %w", tc.err)
					}
					m.set(f, func(context.Context) error { return ret })
					err := m.call(t, context.Background(), testColPair(t, f))
					if err == nil {
						t.Fatal("no error")
					}
					testColNotSentinel(t, err)
					if got := status.Code(err); got != tc.code {
						t.Errorf("code = %v, want %v (%v)", got, tc.code, err)
					}
					if got := testColMessage(err); got != tc.msg {
						t.Errorf("message = %q, want %q", got, tc.msg)
					}
					if !strings.HasPrefix(err.Error(), m.prefix) {
						t.Errorf("error %q lacks prefix %q", err, m.prefix)
					}
					if strings.Contains(err.Error(), "secret detail") {
						t.Errorf("collector error text crossed the wire: %v", err)
					}
				})
			}
		}
	}
}

func TestCollectorUnknownErrorIsInternal(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name, func(t *testing.T) {
			f := newTestColFake()
			m.set(f, func(context.Context) error { return errors.New("boom detail") })
			err := m.call(t, context.Background(), testColPair(t, f))
			if status.Code(err) != codes.Internal || testColMessage(err) != "collector call failed" {
				t.Errorf("error = %v, want INTERNAL collector call failed", err)
			}
			if strings.Contains(err.Error(), "boom detail") {
				t.Errorf("error text crossed the wire: %v", err)
			}
			testColNotSentinel(t, err)
			if !strings.HasPrefix(err.Error(), m.prefix) {
				t.Errorf("error %q lacks prefix %q", err, m.prefix)
			}
		})
	}
}

func TestCollectorContextErrorsFromCollector(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name+"/canceled", func(t *testing.T) {
			f := newTestColFake()
			m.set(f, func(context.Context) error { return context.Canceled })
			err := m.call(t, context.Background(), testColPair(t, f))
			if status.Code(err) != codes.Canceled || testColMessage(err) != "collector call canceled" {
				t.Errorf("error = %v, want CANCELED collector call canceled", err)
			}
			if errors.Is(err, context.Canceled) {
				t.Error("a collector's Canceled must not look like the caller's")
			}
			testColNotSentinel(t, err)
		})
		t.Run(m.name+"/deadline", func(t *testing.T) {
			f := newTestColFake()
			m.set(f, func(context.Context) error { return context.DeadlineExceeded })
			err := m.call(t, context.Background(), testColPair(t, f))
			if status.Code(err) != codes.DeadlineExceeded || testColMessage(err) != "collector call deadline exceeded" {
				t.Errorf("error = %v, want DEADLINE_EXCEEDED collector call deadline exceeded", err)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				t.Error("a collector's DeadlineExceeded must not look like the caller's")
			}
		})
	}
}

func TestCollectorNilErrorsMapToInternal(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name, func(t *testing.T) {
			f := newTestColFake()
			m.set(f, func(context.Context) error { return errTestColInvalid })
			c := testColPairErrs(t, f, rpc.CollectorErrors{})
			err := m.call(t, context.Background(), c)
			if status.Code(err) != codes.Internal {
				t.Errorf("code = %v, want INTERNAL (%v)", status.Code(err), err)
			}
		})
	}
}

func testColStatusN(i int) model.SourceStatus {
	return model.SourceStatus{
		Source: model.SourceID(fmt.Sprintf("git:a/s%d", i)), State: model.SourceConnected,
		Message: fmt.Sprintf("m%d", i), LastCompleteRead: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC),
		Reads: []model.ReadVersion{{Revision: fmt.Sprintf("r%d", i), Digest: "d"}},
	}
}

func TestCollectorWatchStream(t *testing.T) {
	t.Run("three statuses then replaced", func(t *testing.T) {
		f := newTestColFake()
		f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
			for i := range 3 {
				emit(testColStatusN(i))
			}
			return errTestColReplaced
		}
		got, err := testColCollect(context.Background(), testColPair(t, f), nil)
		want := []model.SourceStatus{testColStatusN(0), testColStatusN(1), testColStatusN(2)}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("statuses = %+v, want %+v", got, want)
		}
		if status.Code(err) != codes.Aborted {
			t.Errorf("error = %v, want ABORTED", err)
		}
	})
	t.Run("two statuses then nil", func(t *testing.T) {
		f := newTestColFake()
		f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
			emit(testColStatusN(0))
			emit(testColStatusN(1))
			return nil
		}
		got, err := testColCollect(context.Background(), testColPair(t, f), nil)
		if err != nil || len(got) != 2 {
			t.Errorf("got %d statuses, error %v; want 2 and nil", len(got), err)
		}
	})
	t.Run("emit is serial and stops with Watch", func(t *testing.T) {
		const n = 200
		f := newTestColFake()
		f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
			for i := range n {
				emit(testColStatusN(i))
			}
			return nil
		}
		c := testColPair(t, f)
		var inflight, overlaps, count atomic.Int32
		var returned atomic.Bool
		var late atomic.Int32
		err := c.Watch(context.Background(), nil, func(model.SourceStatus) {
			if inflight.Add(1) != 1 {
				overlaps.Add(1)
			}
			if returned.Load() {
				late.Add(1)
			}
			count.Add(1)
			inflight.Add(-1)
		})
		returned.Store(true)
		if err != nil {
			t.Fatalf("Watch: %v", err)
		}
		time.Sleep(50 * time.Millisecond) // lets a stray late emit show itself
		if overlaps.Load() != 0 || late.Load() != 0 || count.Load() != n {
			t.Errorf("overlaps=%d late=%d count=%d, want 0 0 %d", overlaps.Load(), late.Load(), count.Load(), n)
		}
	})
	t.Run("caller cancels after the first status", func(t *testing.T) {
		f := newTestColFake()
		done := make(chan struct{})
		f.watchFn = func(ctx context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
			emit(testColStatusN(0))
			<-ctx.Done()
			close(done)
			return ctx.Err()
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		first := make(chan struct{})
		var once sync.Once
		errc := make(chan error, 1)
		go func() {
			errc <- testColPair(t, f).Watch(ctx, nil, func(model.SourceStatus) { once.Do(func() { close(first) }) })
		}()
		select {
		case <-first:
		case <-time.After(testColWait):
			t.Fatal("no first status")
		}
		cancel()
		select {
		case err := <-errc:
			if err != context.Canceled { //nolint:errorlint // identity
				t.Errorf("error = %v, want context.Canceled", err)
			}
		case <-time.After(testColWait):
			t.Fatal("Watch did not return")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the collector's ctx was not done")
		}
	})
	t.Run("emit kept past Watch", func(t *testing.T) {
		f := newTestColFake()
		kept := make(chan func(model.SourceStatus), 1)
		f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
			emit(testColStatusN(0))
			kept <- emit
			return nil
		}
		var count atomic.Int32
		err := testColPair(t, f).Watch(context.Background(), nil, func(model.SourceStatus) { count.Add(1) })
		if err != nil || count.Load() != 1 {
			t.Fatalf("Watch = %v with %d statuses", err, count.Load())
		}
		emit := <-kept
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 20 {
					emit(testColStatusN(i))
				}
			}()
		}
		wg.Wait()
		time.Sleep(50 * time.Millisecond)
		if count.Load() != 1 {
			t.Errorf("%d statuses reached the client, want 1", count.Load())
		}
	})
}

func TestCollectorDoneContextMakesNoCall(t *testing.T) {
	for _, m := range testColMethods() {
		for name, mk := range map[string]func() (context.Context, error){
			"canceled": func() (context.Context, error) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, context.Canceled
			},
			"deadline": func() (context.Context, error) {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				cancel()
				return ctx, context.DeadlineExceeded
			},
		} {
			t.Run(m.name+"/"+name, func(t *testing.T) {
				f := newTestColFake()
				ctx, want := mk()
				err := m.call(t, ctx, testColPair(t, f))
				if err != ctx.Err() { //nolint:errorlint // identity
					t.Errorf("error = %v, want exactly ctx.Err() = %v", err, ctx.Err())
				}
				if !errors.Is(err, want) && name == "deadline" {
					t.Errorf("error = %v, want %v", err, want)
				}
				if f.callCount() != 0 {
					t.Errorf("the collector was called %d times", f.callCount())
				}
			})
		}
	}
}

func TestCollectorCancelWhileBlocked(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name, func(t *testing.T) {
			f := newTestColFake()
			done := make(chan struct{})
			m.set(f, func(ctx context.Context) error {
				<-ctx.Done()
				close(done)
				return ctx.Err()
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := testColPair(t, f)
			errc := make(chan error, 1)
			go func() { errc <- m.call(t, ctx, c) }()
			f.waitEntered(t)
			cancel()
			select {
			case err := <-errc:
				if err != context.Canceled { //nolint:errorlint // identity
					t.Errorf("error = %v, want context.Canceled", err)
				}
			case <-time.After(testColWait):
				t.Fatal("call did not return")
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the collector's ctx was not done")
			}
		})
	}
}

func TestCollectorDeadlinePassesWhileBlocked(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name, func(t *testing.T) {
			f := newTestColFake()
			m.set(f, func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			})
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			err := m.call(t, ctx, testColPair(t, f))
			if err != context.DeadlineExceeded { //nolint:errorlint // identity
				t.Errorf("error = %v, want context.DeadlineExceeded", err)
			}
		})
	}
}

// testColPastDeadline has a deadline in the past and a Done that never closes.
type testColPastDeadline struct {
	context.Context
	never chan struct{}
}

func (c testColPastDeadline) Deadline() (time.Time, bool) { return time.Now().Add(-time.Minute), true }
func (c testColPastDeadline) Done() <-chan struct{}       { return c.never }
func (c testColPastDeadline) Err() error                  { return nil }

func TestCollectorPastDeadlineWithOpenDone(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name, func(t *testing.T) {
			f := newTestColFake()
			m.set(f, func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			})
			c := testColPair(t, f)
			for i := range 20 {
				ctx := testColPastDeadline{Context: context.Background(), never: make(chan struct{})}
				if err := m.call(t, ctx, c); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("run %d: error = %v, want context.DeadlineExceeded", i, err)
				}
			}
		})
	}
}

func TestCollectorNoDeadlineReachesCollector(t *testing.T) {
	for _, m := range testColMethods() {
		t.Run(m.name, func(t *testing.T) {
			f := newTestColFake()
			got := make(chan bool, 1)
			m.set(f, func(ctx context.Context) error {
				_, has := ctx.Deadline()
				got <- has
				return nil
			})
			if err := m.call(t, context.Background(), testColPair(t, f)); err != nil {
				t.Fatalf("call: %v", err)
			}
			if <-got {
				t.Error("the collector's ctx has a deadline")
			}
		})
	}
}

// testColRawCall makes one raw call of a method and returns its error.
func testColRawCall(t *testing.T, raw suirov1.CollectorServiceClient, method string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testColWait)
	defer cancel()
	switch method {
	case "Watch":
		st, err := raw.Watch(ctx, &suirov1.WatchRequest{})
		if err != nil {
			return err
		}
		for {
			if _, err := st.Recv(); err != nil {
				return err
			}
		}
	case "GetSnapshot":
		_, err := raw.GetSnapshot(ctx, &suirov1.GetSnapshotRequest{Key: &suirov1.ReadKey{SourceId: "git:a/b"}})
		return err
	default:
		_, err := raw.Refresh(ctx, &suirov1.RefreshRequest{SourceId: "git:a/b"})
		return err
	}
}

func TestCollectorSentinelMessagesAreFixed(t *testing.T) {
	cases := []struct {
		sentinel error
		code     codes.Code
		msg      string
	}{
		{rpc.ErrUnknownSource, codes.NotFound, "source is not watched"},
		{rpc.ErrNoCompleteRead, codes.FailedPrecondition, "no complete read of the key"},
	}
	for _, m := range testColMethods() {
		for _, tc := range cases {
			t.Run(m.name+"/"+tc.code.String(), func(t *testing.T) {
				f := newTestColFake()
				ret := fmt.Errorf("%w: detail-7e", tc.sentinel)
				m.set(f, func(context.Context) error { return ret })
				raw, _ := testColRaw(t, f)
				err := testColRawCall(t, raw, m.name)
				st, ok := status.FromError(err)
				if !ok || st.Code() != tc.code || st.Message() != tc.msg {
					t.Errorf("error = %v, want %v %q", err, tc.code, tc.msg)
				}
				if strings.Contains(fmt.Sprint(err), "detail-7e") {
					t.Errorf("detail crossed the wire: %v", err)
				}
			})
		}
	}
}

func TestCollectorCheckOrder(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
	}{
		{"unknown source before closed", errors.Join(rpc.ErrUnknownSource, errTestColClosed), codes.NotFound},
		{"canceled before closed", errors.Join(context.Canceled, errTestColClosed), codes.Canceled},
		{"invalid before closed", errors.Join(errTestColInvalid, errTestColClosed), codes.InvalidArgument},
	}
	for _, m := range testColMethods() {
		for _, tc := range cases {
			t.Run(m.name+"/"+tc.name, func(t *testing.T) {
				f := newTestColFake()
				m.set(f, func(context.Context) error { return tc.err })
				raw, _ := testColRaw(t, f)
				if got := status.Code(testColRawCall(t, raw, m.name)); got != tc.code {
					t.Errorf("code = %v, want %v", got, tc.code)
				}
			})
		}
	}
}

func TestCollectorConcurrentEmits(t *testing.T) {
	const goroutines, each = 16, 200
	f := newTestColFake()
	f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for g := range goroutines {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for i := range each {
					emit(model.SourceStatus{Source: model.SourceID(fmt.Sprintf("g%d", g)), Message: fmt.Sprint(i)})
				}
			}()
		}
		close(start)
		wg.Wait()
		return nil
	}
	c := testColPair(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), testColWait)
	defer cancel()
	got, err := testColCollect(ctx, c, nil)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if len(got) != goroutines*each {
		t.Fatalf("got %d statuses, want %d", len(got), goroutines*each)
	}
	// Per goroutine, the emits stay in order.
	next := map[model.SourceID]int{}
	for _, s := range got {
		if s.Message != fmt.Sprint(next[s.Source]) {
			t.Fatalf("source %s: message %q out of order, want %d", s.Source, s.Message, next[s.Source])
		}
		next[s.Source]++
	}
}

// testColSpyStream records each SendMsg and whether the handler had returned.
type testColSpyStream struct {
	grpc.ServerStream
	returned *atomic.Bool
	late     *atomic.Int32
	sent     *atomic.Int32
}

func (s testColSpyStream) SendMsg(m any) error {
	s.sent.Add(1)
	if s.returned.Load() {
		s.late.Add(1)
	}
	return s.ServerStream.SendMsg(m)
}

func TestCollectorNoSendAfterWatchReturned(t *testing.T) {
	var returned atomic.Bool
	var late, sent atomic.Int32
	handlerDone := make(chan struct{})
	intercept := grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		if info.FullMethod != suirov1.CollectorService_Watch_FullMethodName {
			return h(srv, ss)
		}
		err := h(srv, testColSpyStream{ss, &returned, &late, &sent})
		returned.Store(true)
		close(handlerDone)
		return err
	})
	lateDone := make(chan struct{})
	f := newTestColFake()
	f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
		emit(model.SourceStatus{Source: "first"})
		go func() {
			<-handlerDone
			emit(model.SourceStatus{Source: "late"})
			close(lateDone)
		}()
		return nil
	}
	c := testColNewClient(t, testColServe(t, f, testColErrors(), testLimit, intercept), testLimit)
	got, err := testColCollect(context.Background(), c, nil)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	select {
	case <-lateDone:
	case <-time.After(testColWait):
		t.Fatal("the late emit did not return")
	}
	if len(got) != 1 || got[0].Source != "first" {
		t.Errorf("client got %+v, want only the first status", got)
	}
	if late.Load() != 0 || sent.Load() != 1 {
		t.Errorf("SendMsg calls = %d (%d after the handler returned), want 1 and 0", sent.Load(), late.Load())
	}
}

// testColEmptyServer answers every GetSnapshot with an empty response.
type testColEmptyServer struct {
	suirov1.UnimplementedCollectorServiceServer
}

func (testColEmptyServer) GetSnapshot(context.Context, *suirov1.GetSnapshotRequest) (*suirov1.GetSnapshotResponse, error) {
	return &suirov1.GetSnapshotResponse{}, nil
}

func TestCollectorMissingMessages(t *testing.T) {
	t.Run("response without snapshot", func(t *testing.T) {
		c := testColNewClient(t, testColServeRaw(t, testColEmptyServer{}), testLimit)
		snap, err := c.GetSnapshot(context.Background(), model.ReadKey{Source: "git:a/b"})
		if err != nil || !reflect.DeepEqual(snap, model.Snapshot{}) {
			t.Errorf("got %+v, %v, want zero snapshot and nil", snap, err)
		}
	})
	t.Run("request without key", func(t *testing.T) {
		f := newTestColFake()
		raw, _ := testColRaw(t, f)
		if _, err := raw.GetSnapshot(context.Background(), &suirov1.GetSnapshotRequest{}); err != nil {
			t.Fatalf("GetSnapshot: %v", err)
		}
		if got := f.lastSnap(t).key; got != (model.ReadKey{}) {
			t.Errorf("key = %+v, want zero", got)
		}
	})
}
