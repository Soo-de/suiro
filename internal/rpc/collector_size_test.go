package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testColKeys returns tag keys of about total bytes, in pieces under 64 KiB.
func testColKeys(total int) []string {
	var keys []string
	for total > 0 {
		n := min(total, 60<<10)
		keys = append(keys, strings.Repeat("k", n))
		total -= n
	}
	return keys
}

func TestCollectorWatchListSizes(t *testing.T) {
	t.Run("under W arrives intact", func(t *testing.T) {
		f := newTestColFake()
		in := []model.Source{{ID: "aws/p", Kind: model.SourceAWS, KeptTagKeys: testColKeys(2*testLimit - 4096)}}
		if _, err := testColCollect(context.Background(), testColPair(t, f), in); err != nil {
			t.Fatalf("Watch: %v", err)
		}
		if got := f.lastWatch(t).sources; !reflect.DeepEqual(got, in) {
			t.Errorf("the list did not arrive intact (%d sources)", len(got))
		}
	})
	t.Run("over W fails before any call", func(t *testing.T) {
		f := newTestColFake()
		keys := testColKeys(2*testLimit + 1)
		in := []model.Source{{ID: "aws/p", Kind: model.SourceAWS, KeptTagKeys: keys}}
		got, err := testColCollect(context.Background(), testColPair(t, f), in)
		if status.Code(err) != codes.ResourceExhausted {
			t.Errorf("error = %v, want RESOURCE_EXHAUSTED", err)
		}
		testColNotSentinel(t, err)
		if len(got) != 0 || f.callCount() != 0 {
			t.Errorf("emitted %d, collector called %d times; want 0 and 0", len(got), f.callCount())
		}
	})
	t.Run("raw client over W is refused by the server", func(t *testing.T) {
		f := newTestColFake()
		raw, _ := testColRaw(t, f, grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(8*testLimit)))
		stream, err := raw.Watch(context.Background(), &suirov1.WatchRequest{
			Sources: []*suirov1.Source{{Id: "aws/p", KeptTagKeys: testColKeys(2*testLimit + 1)}},
		})
		if err == nil {
			_, err = stream.Recv()
		}
		if status.Code(err) != codes.ResourceExhausted {
			t.Errorf("error = %v, want RESOURCE_EXHAUSTED", err)
		}
		if f.callCount() != 0 {
			t.Errorf("the collector was called %d times", f.callCount())
		}
	})
	t.Run("invalid UTF-8 fails before any call", func(t *testing.T) {
		f := newTestColFake()
		got, err := testColCollect(context.Background(), testColPair(t, f), []model.Source{{ID: "a", Environment: "bad\xff"}})
		if err == nil {
			t.Fatal("Watch with a non-UTF-8 Environment = nil error")
		}
		if len(got) != 0 || f.callCount() != 0 {
			t.Errorf("emitted %d, collector called %d times; want 0 and 0", len(got), f.callCount())
		}
	})
}

func TestCollectorSnapshotSizes(t *testing.T) {
	snapWith := func(bodyLen int) model.Snapshot {
		body := json.RawMessage(`"` + strings.Repeat("x", bodyLen-2) + `"`)
		return model.Snapshot{
			Key: model.ReadKey{Source: "git:a/b"}, ContractVersion: 1, Digest: "d",
			Objects: []model.Object{{Kind: "k8s:core/Service", Key: "k8s:core/Service/a/b", Body: body}},
		}
	}
	t.Run("body of L bytes arrives", func(t *testing.T) {
		in := snapWith(testLimit)
		f := newTestColFake()
		f.snapFn = func(context.Context, model.ReadKey) (model.Snapshot, error) { return in, nil }
		got, err := testColPair(t, f).GetSnapshot(context.Background(), in.Key)
		if err != nil || !reflect.DeepEqual(got, in) {
			t.Fatalf("GetSnapshot: err %v, equal %v", err, reflect.DeepEqual(got, in))
		}
	})
	t.Run("body over W fails", func(t *testing.T) {
		in := snapWith(2*testLimit + 1)
		f := newTestColFake()
		f.snapFn = func(context.Context, model.ReadKey) (model.Snapshot, error) { return in, nil }
		got, err := testColPair(t, f).GetSnapshot(context.Background(), in.Key)
		if status.Code(err) != codes.ResourceExhausted {
			t.Errorf("error = %v, want RESOURCE_EXHAUSTED", err)
		}
		testColNotSentinel(t, err)
		if !reflect.DeepEqual(got, model.Snapshot{}) {
			t.Error("a snapshot came with the error")
		}
	})
	t.Run("invalid UTF-8 problem message is INTERNAL", func(t *testing.T) {
		in := model.Snapshot{
			Key:      model.ReadKey{Source: "git:a/b"},
			Problems: []model.Problem{{Reason: model.ReasonSnapshotLimit, Subject: "s", Message: "bad\xffmsg"}},
		}
		f := newTestColFake()
		f.snapFn = func(context.Context, model.ReadKey) (model.Snapshot, error) { return in, nil }
		got, err := testColPair(t, f).GetSnapshot(context.Background(), in.Key)
		if status.Code(err) != codes.Internal {
			t.Errorf("error = %v, want INTERNAL", err)
		}
		testColNotSentinel(t, err)
		if !reflect.DeepEqual(got, model.Snapshot{}) {
			t.Error("a snapshot came with the error")
		}
	})
}

func TestCollectorStatusOverLimitEndsStream(t *testing.T) {
	f := newTestColFake()
	done := make(chan struct{})
	f.watchFn = func(ctx context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
		emit(testColStatusN(0))
		emit(model.SourceStatus{Source: "a", State: model.SourceReadError, Message: strings.Repeat("m", 2*testLimit+1)})
		<-ctx.Done()
		close(done)
		return ctx.Err()
	}
	got, err := testColCollect(context.Background(), testColPair(t, f), nil)
	if len(got) != 1 || !reflect.DeepEqual(got[0], testColStatusN(0)) {
		t.Errorf("statuses = %+v, want only the first", got)
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("error = %v, want RESOURCE_EXHAUSTED", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the collector's ctx was not done")
	}
}

func TestCollectorInvalidIDMakesNoCall(t *testing.T) {
	f := newTestColFake()
	c := testColPair(t, f)
	_, err := c.GetSnapshot(context.Background(), model.ReadKey{Source: "git:\xff"})
	if err != rpc.ErrUnknownSource { //nolint:errorlint // identity
		t.Errorf("GetSnapshot error = %v, want ErrUnknownSource", err)
	}
	if err := c.Refresh(context.Background(), "git:\xff"); err != rpc.ErrUnknownSource { //nolint:errorlint // identity
		t.Errorf("Refresh error = %v, want ErrUnknownSource", err)
	}
	if f.callCount() != 0 {
		t.Errorf("the collector was called %d times", f.callCount())
	}
}

func TestCollectorHealthAndNoReflection(t *testing.T) {
	f := newTestColFake()
	cc := testRawConn(t, testColServe(t, f, testColErrors(), testLimit))
	for _, name := range []string{"", "suiro.v1.CollectorService"} {
		resp, err := grpc_health_v1.NewHealthClient(cc).Check(context.Background(), &grpc_health_v1.HealthCheckRequest{Service: name})
		if err != nil {
			t.Errorf("Check(%q): %v", name, err)
			continue
		}
		if resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			t.Errorf("Check(%q) = %v, want SERVING", name, resp.GetStatus())
		}
	}
	for _, method := range []string{
		"/grpc.reflection.v1.ServerReflection/ServerReflectionInfo",
		"/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		desc := &grpc.StreamDesc{StreamName: "ServerReflectionInfo", ServerStreams: true, ClientStreams: true}
		stream, err := cc.NewStream(ctx, desc, method)
		if err == nil {
			err = stream.RecvMsg(&grpc_health_v1.HealthCheckResponse{})
		}
		cancel()
		if got := status.Code(err); got != codes.Unimplemented {
			t.Errorf("%s: code = %v (%v), want Unimplemented", method, got, err)
		}
	}
}

func TestCollectorConstructors(t *testing.T) {
	if _, err := rpc.NewCollectorServer(nil, testColErrors(), testLimit); err == nil {
		t.Error("NewCollectorServer(nil) = nil error")
	}
	for _, limit := range []int{0, -1} {
		if _, err := rpc.NewCollectorServer(newTestColFake(), testColErrors(), limit); err == nil {
			t.Errorf("NewCollectorServer(limit %d) = nil error", limit)
		}
	}
	if _, err := rpc.NewCollectorClient("127.0.0.1:1", 0); err == nil {
		t.Error("NewCollectorClient(limit 0) = nil error")
	}
}

func testColCheckFailure(t *testing.T, c *rpc.CollectorClient) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testColWait)
	defer cancel()
	check := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s = nil error", what)
			return
		}
		testColNotSentinel(t, err)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: error %v is a context error", what, err)
		}
	}
	check("Watch", c.Watch(ctx, nil, func(model.SourceStatus) {}))
	snap, err := c.GetSnapshot(ctx, model.ReadKey{Source: "git:a/b"})
	check("GetSnapshot", err)
	if !reflect.DeepEqual(snap, model.Snapshot{}) {
		t.Error("GetSnapshot returned a snapshot with the error")
	}
	check("Refresh", c.Refresh(ctx, "git:a/b"))
}

func TestCollectorClientAfterClose(t *testing.T) {
	f := newTestColFake()
	c, err := rpc.NewCollectorClient(testColServe(t, f, testColErrors(), testLimit), testLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	testColCheckFailure(t, c)
	if f.callCount() != 0 {
		t.Errorf("the collector was called %d times", f.callCount())
	}
}

func TestCollectorNothingListening(t *testing.T) {
	c := testColNewClient(t, "127.0.0.1:1", testLimit)
	testColCheckFailure(t, c)
}
