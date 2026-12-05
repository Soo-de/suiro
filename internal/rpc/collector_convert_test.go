package rpc_test

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

var testColT0 = time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.UTC)

func testColWatchSources(t *testing.T, sources []model.Source) []model.Source {
	t.Helper()
	f := newTestColFake()
	c := testColPair(t, f)
	if _, err := testColCollect(context.Background(), c, sources); err != nil {
		t.Fatalf("Watch: %v", err)
	}
	return f.lastWatch(t).sources
}

func testColStatusesThrough(t *testing.T, in []model.SourceStatus) []model.SourceStatus {
	t.Helper()
	f := newTestColFake()
	f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
		for _, s := range in {
			emit(s)
		}
		return nil
	}
	got, err := testColCollect(context.Background(), testColPair(t, f), nil)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	return got
}

func testColSnapshotThrough(t *testing.T, in model.Snapshot) model.Snapshot {
	t.Helper()
	f := newTestColFake()
	f.snapFn = func(context.Context, model.ReadKey) (model.Snapshot, error) { return in, nil }
	got, err := testColPair(t, f).GetSnapshot(context.Background(), in.Key)
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	return got
}

func testColFullSources() []model.Source {
	return []model.Source{
		{
			ID: "git:shop/web", Kind: model.SourceGit, Environment: "prod",
			KeptTagKeys: []string{"k1", "k2"},
			Git: &model.GitSource{
				RepoURL: "https://github.com/acme/shop", Path: "deploy", TargetRevision: "main",
				Render: model.RenderHelm, Namespace: "shop",
				Helm: &model.HelmSource{
					ReleaseName: "web",
					ValueFiles:  []string{"a.yaml", "b.yaml"},
					Parameters: []model.HelmParameter{
						{Name: "x", Value: "1", ForceString: true},
						{Name: "y", Value: "2"},
					},
				},
			},
		},
		{
			ID: "aws/prod", Kind: model.SourceAWS, Environment: "prod", KeptTagKeys: []string{"team", "env"},
			AWS: &model.AWSSource{Region: "eu-west-1", VPCID: "vpc-1", ClusterName: "eks-1"},
		},
		{ID: "cluster/prod", Kind: model.SourceCluster, Environment: "prod", Cluster: &model.ClusterSource{}},
		{ID: "none"},
	}
}

func TestCollectorWatchListRoundTrip(t *testing.T) {
	in := testColFullSources()
	in[0].Owner = model.Owner{Team: "shop", Application: "web"}
	got := testColWatchSources(t, in)
	want := testColFullSources() // Owner stays zero
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sources = %+v, want %+v", got, want)
	}
	if got[2].Cluster == nil {
		t.Error("cluster source lost its Cluster")
	}
	if last := got[3]; last.Git != nil || last.AWS != nil || last.Cluster != nil {
		t.Errorf("empty source = %+v, want no Git, AWS or Cluster", last)
	}
}

func TestCollectorRenderKinds(t *testing.T) {
	for _, k := range []model.RenderKind{model.RenderPlain, model.RenderKustomize, model.RenderHelm, "", "jsonnet"} {
		want := k
		if k == "jsonnet" {
			want = ""
		}
		got := testColWatchSources(t, []model.Source{{ID: "a", Kind: model.SourceGit, Git: &model.GitSource{Render: k}}})
		if got[0].Git == nil || got[0].Git.Render != want {
			t.Errorf("render %q arrived as %+v, want %q", k, got[0].Git, want)
		}
	}
}

func TestCollectorSourceKinds(t *testing.T) {
	for _, tc := range []struct{ in, want model.SourceKind }{
		{model.SourceGit, model.SourceGit}, {model.SourceAWS, model.SourceAWS},
		{model.SourceCluster, model.SourceCluster}, {"", ""}, {"terraform", ""},
	} {
		got := testColWatchSources(t, []model.Source{{ID: "a", Kind: tc.in}})
		if got[0].Kind != tc.want {
			t.Errorf("kind %q arrived as %q, want %q", tc.in, got[0].Kind, tc.want)
		}
	}
}

func TestCollectorRawKindNumbers(t *testing.T) {
	for _, n := range []suirov1.SourceKind{0, 99} {
		f := newTestColFake()
		raw, _ := testColRaw(t, f)
		stream, err := raw.Watch(context.Background(), &suirov1.WatchRequest{Sources: []*suirov1.Source{{Id: "a", Kind: n}}})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, err := stream.Recv(); err != nil {
				break
			}
		}
		if got := f.lastWatch(t).sources[0].Kind; got != "" {
			t.Errorf("raw kind %d arrived as %q, want empty", n, got)
		}
	}
}

func TestCollectorEmptyListsArriveNil(t *testing.T) {
	got := testColWatchSources(t, []model.Source{{
		ID: "a", Kind: model.SourceGit, KeptTagKeys: []string{},
		Git: &model.GitSource{Helm: &model.HelmSource{ValueFiles: []string{}, Parameters: []model.HelmParameter{}}},
	}, {
		ID: "b", Kind: model.SourceGit, Git: &model.GitSource{Helm: &model.HelmSource{}},
	}})
	if got[0].KeptTagKeys != nil || got[0].Git.Helm.ValueFiles != nil || got[0].Git.Helm.Parameters != nil {
		t.Errorf("empty lists = %+v, want nil", got[0])
	}
	if got[1].Git.Helm == nil {
		t.Error("&HelmSource{} arrived nil")
	}

	st := testColStatusesThrough(t, []model.SourceStatus{{Source: "a", State: model.SourceConnected, Reads: []model.ReadVersion{}}})
	if st[0].Reads != nil {
		t.Errorf("Reads = %#v, want nil", st[0].Reads)
	}
	snap := testColSnapshotThrough(t, model.Snapshot{Key: model.ReadKey{Source: "a"}, Objects: []model.Object{}, Problems: []model.Problem{}})
	if snap.Objects != nil || snap.Problems != nil {
		t.Errorf("snapshot lists = %#v %#v, want nil", snap.Objects, snap.Problems)
	}
}

func TestCollectorStatusRoundTrip(t *testing.T) {
	pr := &model.PullRequest{RepoURL: "https://github.com/acme/shop", Number: 42, HeadSHA: strings.Repeat("a", 40), MergeSHA: strings.Repeat("b", 40), TargetBranch: "main"}
	in := model.SourceStatus{
		Source: "git:shop/web", State: model.SourceReadError, Reason: model.ReasonSnapshotLimit, Message: "too big",
		LastCompleteRead: testColT0,
		Reads: []model.ReadVersion{
			{Revision: strings.Repeat("c", 40), Digest: "sha256:abc", CompletedAt: testColT0},
			{PullRequest: pr, Revision: strings.Repeat("b", 40), Digest: "sha256:def", CompletedAt: testColT0.Add(time.Minute)},
		},
	}
	got := testColStatusesThrough(t, []model.SourceStatus{in})
	if len(got) != 1 || !reflect.DeepEqual(got[0], in) {
		t.Fatalf("status = %+v, want %+v", got, in)
	}
	if got[0].Reads[0].PullRequest != nil {
		t.Error("target-branch read gained a PullRequest")
	}
}

func TestCollectorStates(t *testing.T) {
	var in []model.SourceStatus
	for _, s := range []model.SourceState{model.SourceConnecting, model.SourceConnected, model.SourceAccessError, model.SourceReadError, "", "paused"} {
		in = append(in, model.SourceStatus{Source: "a", State: s})
	}
	got := testColStatusesThrough(t, in)
	want := []model.SourceState{model.SourceConnecting, model.SourceConnected, model.SourceAccessError, model.SourceReadError, "", ""}
	if len(got) != len(want) {
		t.Fatalf("got %d statuses, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].State != want[i] {
			t.Errorf("state %q arrived as %q, want %q", in[i].State, got[i].State, want[i])
		}
	}
}

// testColRawServer is a hand-written CollectorService sending fixed responses.
type testColRawServer struct {
	suirov1.UnimplementedCollectorServiceServer
	resps []*suirov1.WatchResponse
}

func (s *testColRawServer) Watch(_ *suirov1.WatchRequest, st grpc.ServerStreamingServer[suirov1.WatchResponse]) error {
	for _, r := range s.resps {
		if err := st.Send(r); err != nil {
			return err
		}
	}
	return nil
}

func testColServeRaw(t *testing.T, s suirov1.CollectorServiceServer) string {
	t.Helper()
	srv := grpc.NewServer()
	suirov1.RegisterCollectorServiceServer(srv, s)
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	return ln.Addr().String()
}

func TestCollectorRawStateNumbers(t *testing.T) {
	rs := &testColRawServer{}
	for _, n := range []suirov1.SourceState{0, 99, suirov1.SourceState_SOURCE_STATE_CONNECTED} {
		rs.resps = append(rs.resps, &suirov1.WatchResponse{Status: &suirov1.SourceStatus{SourceId: "a", State: n}})
	}
	c := testColNewClient(t, testColServeRaw(t, rs), testLimit)
	got, err := testColCollect(context.Background(), c, nil)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	want := []model.SourceState{"", "", model.SourceConnected}
	if len(got) != 3 {
		t.Fatalf("got %d statuses", len(got))
	}
	for i := range want {
		if got[i].State != want[i] {
			t.Errorf("raw state %d arrived as %q, want %q", i, got[i].State, want[i])
		}
	}
}

func TestCollectorTimes(t *testing.T) {
	t.Run("zero stays zero and unset on the wire", func(t *testing.T) {
		in := model.SourceStatus{Source: "a", State: model.SourceConnecting, Reads: []model.ReadVersion{{Digest: "d"}}}
		got := testColStatusesThrough(t, []model.SourceStatus{in})
		if !reflect.DeepEqual(got[0].LastCompleteRead, time.Time{}) || !reflect.DeepEqual(got[0].Reads[0].CompletedAt, time.Time{}) {
			t.Errorf("zero times arrived as %v, %v", got[0].LastCompleteRead, got[0].Reads[0].CompletedAt)
		}

		f := newTestColFake()
		f.watchFn = func(_ context.Context, _ []model.Source, emit func(model.SourceStatus)) error {
			emit(in)
			return nil
		}
		raw, _ := testColRaw(t, f)
		stream, err := raw.Watch(context.Background(), &suirov1.WatchRequest{})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetStatus().GetLastCompleteRead() != nil || resp.GetStatus().GetReads()[0].GetCompletedAt() != nil {
			t.Error("zero time was sent as a set field")
		}
	})
	t.Run("non-UTC location arrives in UTC", func(t *testing.T) {
		loc := time.FixedZone("x", 3*3600+1800)
		in := time.Date(2026, 1, 2, 3, 4, 5, 987654321, loc)
		got := testColStatusesThrough(t, []model.SourceStatus{{Source: "a", LastCompleteRead: in}})
		g := got[0].LastCompleteRead
		if !g.Equal(in) || g.Nanosecond() != 987654321 || g.Location() != time.UTC {
			t.Errorf("time = %v (%v), want the instant of %v in UTC", g, g.Location(), in)
		}
	})
	t.Run("raw timestamp arrives as the same UTC instant", func(t *testing.T) {
		rs := &testColRawServer{resps: []*suirov1.WatchResponse{{Status: &suirov1.SourceStatus{SourceId: "a", LastCompleteRead: timestamppb.New(testColT0)}}}}
		c := testColNewClient(t, testColServeRaw(t, rs), testLimit)
		got, err := testColCollect(context.Background(), c, nil)
		if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].LastCompleteRead, testColT0) {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
}

func testColFullSnapshot() model.Snapshot {
	return model.Snapshot{
		Key:             model.ReadKey{Source: "git:shop/web", PullRequest: 7},
		PullRequest:     &model.PullRequest{RepoURL: "https://github.com/acme/shop", Number: 7, HeadSHA: strings.Repeat("a", 40), MergeSHA: strings.Repeat("b", 40), TargetBranch: "main"},
		Revision:        strings.Repeat("b", 40),
		ContractVersion: model.ContractVersion,
		Digest:          "sha256:0123",
		ReadStartedAt:   testColT0,
		ReadFinishedAt:  testColT0.Add(2 * time.Second),
		Objects: []model.Object{
			{Kind: "k8s:apps/Deployment", Key: "k8s:apps/Deployment/shop/web",
				Origin: model.Origin{Source: "git:shop/web", File: "d.yaml", Line: 12, Resource: "web", Locator: "spec"},
				Body:   json.RawMessage(`{"a":[1,2,{"b":null}],"c":"é"}`)},
			{Kind: "k8s:core/Service", Key: "k8s:core/Service/shop/web", Body: json.RawMessage(`{}`)},
		},
		Problems: []model.Problem{
			{Reason: model.ReasonSnapshotLimit, Subject: "x", Message: "m", Origin: &model.Origin{Source: "git:shop/web", File: "f", Line: 3}},
			{Reason: model.ReasonSnapshotLimit, Subject: "y"},
		},
	}
}

func TestCollectorSnapshotRoundTrip(t *testing.T) {
	in := testColFullSnapshot()
	if got := testColSnapshotThrough(t, in); !reflect.DeepEqual(got, in) {
		t.Fatalf("snapshot = %+v, want %+v", got, in)
	}
	in.PullRequest = nil
	in.Key.PullRequest = 0
	if got := testColSnapshotThrough(t, in); got.PullRequest != nil || !reflect.DeepEqual(got, in) {
		t.Fatalf("snapshot with nil PullRequest = %+v", got)
	}
}

func TestCollectorKeyAndIDReachCollector(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{0, 0}, {7, 7}, {-3, -3}, {1 << 40, -1}, {-(1 << 40), -1}, {math.MaxInt32, math.MaxInt32}, {math.MaxInt32 + 1, -1},
	} {
		f := newTestColFake()
		c := testColPair(t, f)
		if _, err := c.GetSnapshot(context.Background(), model.ReadKey{Source: "git:a/b", PullRequest: tc.in}); err != nil {
			t.Fatal(err)
		}
		want := model.ReadKey{Source: "git:a/b", PullRequest: tc.want}
		if got := f.lastSnap(t).key; got != want {
			t.Errorf("key with PR %d arrived as %+v, want %+v", tc.in, got, want)
		}
	}
	f := newTestColFake()
	if err := testColPair(t, f).Refresh(context.Background(), "git:a/b"); err != nil {
		t.Fatal(err)
	}
	if got := f.lastRefresh(t).id; got != "git:a/b" {
		t.Errorf("refresh id = %q", got)
	}
}

func TestCollectorReturnedNumbersOutsideInt32(t *testing.T) {
	big := int(1) << 40
	snap := model.Snapshot{
		Key: model.ReadKey{Source: "a", PullRequest: big}, ContractVersion: big,
		PullRequest: &model.PullRequest{Number: -big},
	}
	got := testColSnapshotThrough(t, snap)
	if got.Key.PullRequest != -1 || got.ContractVersion != -1 || got.PullRequest.Number != -1 {
		t.Errorf("snapshot numbers = %d %d %d, want -1 each", got.Key.PullRequest, got.ContractVersion, got.PullRequest.Number)
	}
	st := testColStatusesThrough(t, []model.SourceStatus{{Source: "a", Reads: []model.ReadVersion{{PullRequest: &model.PullRequest{Number: big}}}}})
	if st[0].Reads[0].PullRequest.Number != -1 {
		t.Errorf("status PR number = %d, want -1", st[0].Reads[0].PullRequest.Number)
	}
}

func TestCollectorBadMessageDoesNotEndStream(t *testing.T) {
	got := testColStatusesThrough(t, []model.SourceStatus{
		{Source: "a", State: model.SourceReadError, Message: "bad\xffmsg"},
		{Source: "b", State: model.SourceConnected},
	})
	if len(got) != 2 || got[0].Message != "bad�msg" || got[1].Source != "b" {
		t.Fatalf("statuses = %+v", got)
	}
}
