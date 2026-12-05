package gitcollector

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Sources: model.Snapshot and ComputeDigest docs; model/doc.go canonical
// order of problems; ReasonSnapshotLimit; rpc/doc.go "empty lists arrive as
// nil".

// testEnvelope checks what every published snapshot has: its key, revision,
// contract version, a recomputable digest and ordered UTC read times.
func testEnvelope(t *testing.T, snap model.Snapshot, revision string) {
	t.Helper()
	if snap.Key != (model.ReadKey{Source: testSourceID}) {
		t.Errorf("Key = %+v", snap.Key)
	}
	if snap.PullRequest != nil {
		t.Errorf("PullRequest = %+v, want nil", snap.PullRequest)
	}
	if snap.Revision != revision {
		t.Errorf("Revision = %q, want %q", snap.Revision, revision)
	}
	if snap.ContractVersion != model.ContractVersion {
		t.Errorf("ContractVersion = %d", snap.ContractVersion)
	}
	want, err := model.ComputeDigest(snap)
	if err != nil {
		t.Fatalf("ComputeDigest: %v", err)
	}
	if snap.Digest != want {
		t.Errorf("Digest = %q, want %q", snap.Digest, want)
	}
	if snap.ReadStartedAt.After(snap.ReadFinishedAt) {
		t.Errorf("ReadStartedAt %v is after ReadFinishedAt %v", snap.ReadStartedAt, snap.ReadFinishedAt)
	}
	if snap.ReadStartedAt.Location() != time.UTC || snap.ReadFinishedAt.Location() != time.UTC {
		t.Errorf("read times are not UTC: %v, %v", snap.ReadStartedAt.Location(), snap.ReadFinishedAt.Location())
	}
	if !slices.IsSortedFunc(snap.Objects, func(a, b model.Object) int { return testCompareKeys(a.Key, b.Key) }) {
		t.Error("Objects are not sorted by Key")
	}
}

func testCompareKeys(a, b model.ObjectKey) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func TestReadBuildsTheRenderRequest(t *testing.T) {
	e := testNewEnv(t, fakeNewTree().
		file("charts/web/Chart.yaml", "name: web\n").
		file("charts/web/values.yaml", "a: 1\n").
		file("README.md", "r\n"))
	src := testSource("charts/web")
	src.Git.Render = model.RenderHelm
	src.Git.Namespace = "payments"
	src.Git.Helm = &model.HelmSource{ReleaseName: "pay", ValueFiles: []string{"values.yaml"}}
	e.mustRead(src)
	req := testRendered(t, e)
	if req.Source != testSourceID || req.Kind != model.RenderHelm || req.Path != "charts/web" || req.Namespace != "payments" {
		t.Errorf("request = %+v", req)
	}
	if req.Helm == nil || req.Helm.ReleaseName != "pay" || len(req.Helm.ValueFiles) != 1 {
		t.Errorf("Helm = %+v", req.Helm)
	}
	testSameFiles(t, req.Files, []rpc.File{
		wantSent("README.md", "r\n"),
		wantSent("charts/web/Chart.yaml", "name: web\n"),
		wantSent("charts/web/values.yaml", "a: 1\n"),
	})
}

func TestReadPassesPlainSourceFieldsThrough(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.mustRead(testSource("app"))
	req := testRendered(t, e)
	if req.Kind != model.RenderPlain || req.Helm != nil || req.Namespace != "default" || req.Path != "app" {
		t.Errorf("request = %+v", req)
	}
}

func TestReadSnapshotEnvelope(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.refs["main"] = testSHA(7)
	// The renderer answers out of order.
	e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("c"), testObject("a"), testObject("b")}}
	snap := e.mustRead(testSource("app"))
	testEnvelope(t, snap, testSHA(7))
	if len(snap.Objects) != 3 || snap.Objects[0].Key != testObject("a").Key || snap.Objects[2].Key != testObject("c").Key {
		t.Errorf("objects = %+v", snap.Objects)
	}
	if snap.Problems != nil {
		t.Errorf("Problems = %+v, want nil", snap.Problems)
	}
}

func TestReadWithNoObjectsAndNoProblemsHasNilLists(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.renderer.result = rpc.RenderResult{Objects: []model.Object{}, Problems: []model.Problem{}}
	snap := e.mustRead(testSource("app"))
	if snap.Objects != nil || snap.Problems != nil {
		t.Errorf("Objects = %#v, Problems = %#v, want both nil", snap.Objects, snap.Problems)
	}
	testEnvelope(t, snap, e.gh.sha)
}

func TestReadEmptyTargetRevisionIsHEAD(t *testing.T) {
	e := testNewEnv(t, testApp())
	src := testSource("app")
	src.Git.TargetRevision = ""
	e.mustRead(src)
	if reqs := e.gh.requestsTo(fakeEndpointCommits); len(reqs) != 1 || reqs[0].Path != "/repos/acme/payments/commits/HEAD" {
		t.Errorf("commit requests = %+v", reqs)
	}
}

func TestReadAtUsesTheGivenCommit(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a")}}
	snap, err := e.reader().ReadAt(context.Background(), testSource("app"), testSHA(6))
	if err != nil {
		t.Fatalf("ReadAt: %v", err)
	}
	if n := len(e.gh.requestsTo(fakeEndpointCommits)); n != 0 {
		t.Errorf("%d commit requests, want none", n)
	}
	if got := e.gh.requestsTo(fakeEndpointTree); len(got) != 1 || got[0].Path != "/repos/acme/payments/git/trees/"+testSHA(6) {
		t.Errorf("tree requests = %+v", got)
	}
	if snap.Key != (model.ReadKey{Source: testSourceID}) || snap.Revision != testSHA(6) || snap.PullRequest != nil {
		t.Errorf("snapshot = %+v", snap)
	}
	testEnvelope(t, snap, testSHA(6))
}

func TestResolveThenReadAtEqualsRead(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a")}}
	r := e.reader()
	read, err := r.Read(context.Background(), testSource("app"))
	if err != nil {
		t.Fatal(err)
	}
	sha, err := r.Resolve(context.Background(), testSource("app"))
	if err != nil {
		t.Fatal(err)
	}
	at, err := r.ReadAt(context.Background(), testSource("app"), sha)
	if err != nil {
		t.Fatal(err)
	}
	if read.Revision != sha || at.Revision != sha || read.Digest != at.Digest {
		t.Errorf("Read %q/%q, ReadAt %q/%q", read.Revision, read.Digest, at.Revision, at.Digest)
	}
}

func TestReadClock(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 9, 0, 0, 0, time.FixedZone("UTC+3", 3*3600))
	t1 := t0.Add(5 * time.Second)
	t2 := t0.Add(9 * time.Second)
	t.Run("start and finish are the first and last clock reads of interest", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.clock.Set(t0)
		e.gh.onFirst = func() { e.clock.Set(t1) }
		e.renderer.fn = func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
			e.clock.Set(t2)
			return rpc.RenderResult{}, nil
		}
		snap := e.mustRead(testSource("app"))
		if !snap.ReadStartedAt.Equal(t0.UTC()) || snap.ReadStartedAt.Location() != time.UTC {
			t.Errorf("ReadStartedAt = %v, want %v", snap.ReadStartedAt, t0.UTC())
		}
		if !snap.ReadFinishedAt.Equal(t2.UTC()) || snap.ReadFinishedAt.Location() != time.UTC {
			t.Errorf("ReadFinishedAt = %v, want %v", snap.ReadFinishedAt, t2.UTC())
		}
	})
	t.Run("a clock that steps backwards", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.clock.Set(t0)
		e.renderer.fn = func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
			e.clock.Set(t0.Add(-time.Hour))
			return rpc.RenderResult{}, nil
		}
		snap := e.mustRead(testSource("app"))
		if !snap.ReadFinishedAt.Equal(snap.ReadStartedAt) || !snap.ReadStartedAt.Equal(t0.UTC()) {
			t.Errorf("started %v, finished %v", snap.ReadStartedAt, snap.ReadFinishedAt)
		}
	})
	t.Run("a published problem snapshot has times too", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.clock.Set(t0)
		e.gh.treeEdit = func(a *fakeTreeAnswer) { a.Truncated = true }
		e.gh.onFirst = func() { e.clock.Set(t1) }
		snap := e.mustRead(testSource("app"))
		if !snap.ReadStartedAt.Equal(t0.UTC()) || snap.ReadFinishedAt.Before(snap.ReadStartedAt) {
			t.Errorf("started %v, finished %v", snap.ReadStartedAt, snap.ReadFinishedAt)
		}
	})
}

func TestReadProblemsAreInCanonicalOrder(t *testing.T) {
	mismatch := model.Problem{Reason: model.ReasonNamespaceMismatch, Subject: "k8s:core/ConfigMap/other/x", Message: "z"}
	mismatchA := model.Problem{Reason: model.ReasonNamespaceMismatch, Subject: "k8s:core/ConfigMap/other/a", Message: "z"}
	withOrigin := model.Problem{Reason: model.ReasonNamespaceMismatch, Subject: "k8s:core/ConfigMap/other/a", Message: "z", Origin: &model.Origin{Source: testSourceID, File: "app/a.yaml"}}
	withLine := model.Problem{Reason: model.ReasonNamespaceMismatch, Subject: "k8s:core/ConfigMap/other/a", Message: "z", Origin: &model.Origin{Source: testSourceID, File: "app/a.yaml", Line: 3}}
	laterMessage := model.Problem{Reason: model.ReasonNamespaceMismatch, Subject: "k8s:core/ConfigMap/other/a", Message: "zz"}
	e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "a").link("docs/b", "/x").link("docs/a", "/x"))
	e.renderer.result = rpc.RenderResult{Problems: []model.Problem{withLine, mismatch, laterMessage, withOrigin, mismatchA}}
	snap := e.mustRead(testSource("app"))
	testEnvelope(t, snap, e.gh.sha)
	testWantProblems(t, snap.Problems,
		mismatchA, laterMessage, withOrigin, withLine, mismatch,
		wantSkipped("docs/a"), wantSkipped("docs/b"))
}

func TestReadKeepsARenderFailureAndTheWarnings(t *testing.T) {
	failed := model.Problem{Reason: model.ReasonRenderFailed, Subject: string(testSourceID), Message: "template error"}
	e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "a").link("docs/l", "/x"))
	e.renderer.result = rpc.RenderResult{Problems: []model.Problem{failed}}
	snap := e.mustRead(testSource("app"))
	if snap.Objects != nil {
		t.Errorf("Objects = %+v", snap.Objects)
	}
	testWantProblems(t, snap.Problems, failed, wantSkipped("docs/l"))
	testEnvelope(t, snap, e.gh.sha)
}

func TestReadObjectLimit(t *testing.T) {
	t.Run("over the limit", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.cfg.ObjectLimit = 2
		e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a"), testObject("b"), testObject("c")}}
		snap := e.mustRead(testSource("app"))
		if snap.Objects != nil {
			t.Errorf("Objects = %d, want nil", len(snap.Objects))
		}
		testWantProblems(t, snap.Problems, model.Problem{
			Reason: model.ReasonSnapshotLimit, Subject: string(testSourceID), Message: "more objects than the snapshot object limit",
		})
		testEnvelope(t, snap, e.gh.sha)
	})
	t.Run("exactly the limit", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.cfg.ObjectLimit = 3
		e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a"), testObject("b"), testObject("c")}}
		snap := e.mustRead(testSource("app"))
		if len(snap.Objects) != 3 || len(snap.Problems) != 0 {
			t.Errorf("objects %d, problems %s", len(snap.Objects), testFmtProblems(snap.Problems))
		}
	})
}

func TestReadSnapshotOverTheMessageLimit(t *testing.T) {
	objs := []model.Object{testObject("a"), testObject("b"), testObject("c")}
	// Measure the snapshot once with room to spare.
	probe := testNewEnv(t, testApp())
	probe.renderer.result = rpc.RenderResult{Objects: objs}
	full := probe.mustRead(testSource("app"))
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	size := len(raw)
	t.Run("exactly the limit", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.cfg.MessageLimit = size
		e.renderer.result = rpc.RenderResult{Objects: objs}
		snap := e.mustRead(testSource("app"))
		if len(snap.Objects) != 3 || len(snap.Problems) != 0 {
			t.Errorf("objects %d, problems %s", len(snap.Objects), testFmtProblems(snap.Problems))
		}
	})
	t.Run("one byte over", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.cfg.MessageLimit = size - 1
		e.renderer.result = rpc.RenderResult{Objects: objs, Problems: []model.Problem{{Reason: model.ReasonNamespaceMismatch, Subject: "s", Message: "m"}}}
		snap := e.mustRead(testSource("app"))
		if snap.Objects != nil {
			t.Errorf("Objects = %d, want nil", len(snap.Objects))
		}
		testWantProblems(t, snap.Problems, model.Problem{
			Reason: model.ReasonSnapshotLimit, Subject: string(testSourceID), Message: "snapshot over the message size limit",
		})
		testEnvelope(t, snap, e.gh.sha)
	})
}

func TestReadRendererFailuresAreErrors(t *testing.T) {
	boom := errors.New("renderer unreachable")
	dup := testObject("a")
	badBody := testObject("b")
	badBody.Body = []byte(`{"kind": `)
	tests := []struct {
		name   string
		result rpc.RenderResult
		err    error
	}{
		{"two objects with one key", rpc.RenderResult{Objects: []model.Object{dup, dup}}, nil},
		{"an object whose Body is not JSON", rpc.RenderResult{Objects: []model.Object{badBody}}, nil},
		{"an object with an empty Body", rpc.RenderResult{Objects: []model.Object{{Kind: dup.Kind, Key: dup.Key}}}, nil},
		{"the call fails", rpc.RenderResult{}, boom},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.renderer.result, e.renderer.err = tc.result, tc.err
			snap, err := e.read(testSource("app"))
			if err == nil {
				t.Fatalf("want an error, got %+v", snap)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Errorf("err = %v, want it to wrap %v", err, tc.err)
			}
			if snap.Digest != "" || snap.Objects != nil || snap.Problems != nil {
				t.Errorf("an error comes with the zero snapshot, got %+v", snap)
			}
		})
	}
}

func TestReadTimeoutDoesNotCoverTheRender(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.cfg.ReadTimeout = 200 * time.Millisecond
	e.renderer.fn = func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
		time.Sleep(500 * time.Millisecond)
		return rpc.RenderResult{Objects: []model.Object{testObject("a")}}, nil
	}
	snap, err := e.read(testSource("app"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(snap.Objects) != 1 {
		t.Errorf("objects = %d", len(snap.Objects))
	}
}

func TestRenderSeesTheCallersContext(t *testing.T) {
	e := testNewEnv(t, testApp())
	ctx, cancel := context.WithCancel(context.Background())
	e.renderer.fn = func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
		cancel()
		<-ctx.Done()
		return rpc.RenderResult{}, ctx.Err()
	}
	_, err := e.reader().Read(ctx, testSource("app"))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestDigestStability(t *testing.T) {
	t.Run("two reads of one commit", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("b"), testObject("a")}}
		a, b := e.mustRead(testSource("app")), e.mustRead(testSource("app"))
		if a.Digest != b.Digest || a.Revision != b.Revision {
			t.Errorf("digests %q and %q", a.Digest, b.Digest)
		}
	})
	t.Run("two commits with the same files", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a")}}
		first := e.mustRead(testSource("app"))
		e.gh.sha = testSHA(2)
		second := e.mustRead(testSource("app"))
		if first.Digest != second.Digest {
			t.Errorf("digests differ: %q vs %q", first.Digest, second.Digest)
		}
		if first.Revision == second.Revision || second.Revision != testSHA(2) {
			t.Errorf("revisions %q and %q", first.Revision, second.Revision)
		}
	})
	t.Run("problems enter the digest", func(t *testing.T) {
		e := testNewEnv(t, testApp())
		clean := e.mustRead(testSource("app"))
		e.gh.treeEdit = func(a *fakeTreeAnswer) { a.Truncated = true }
		limited := e.mustRead(testSource("app"))
		if clean.Digest == limited.Digest {
			t.Error("a published problem left the digest unchanged")
		}
	})
}

func TestConcurrentReads(t *testing.T) {
	e := testNewEnv(t, testApp().link("app/l.yaml", "np.yaml"))
	e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a")}}
	r := e.reader()
	var wg sync.WaitGroup
	errs := make([]error, 8)
	digests := make([]model.Digest, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snap, err := r.Read(context.Background(), testSource("app"))
			errs[i], digests[i] = err, snap.Digest
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("read %d: %v", i, err)
		}
		if digests[i] != digests[0] {
			t.Errorf("digest %d = %q, want %q", i, digests[i], digests[0])
		}
	}
}

func TestOneRequestToTheRendererAndNeverOverTheLimit(t *testing.T) {
	e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "0123456789"))
	e.cfg.MessageLimit = 1000
	e.mustRead(testSource("app"))
	req := testRendered(t, e)
	size := 0
	for _, f := range req.Files {
		size += len(f.Path) + len(f.Content)
	}
	if size > e.cfg.MessageLimit {
		t.Errorf("request is %d bytes, over the limit %d", size, e.cfg.MessageLimit)
	}
}

// The read timeout bounds the GitHub calls only: a render slower than it must
// still see a live context.
func TestSlowRenderIsNotCutByTheReadTimeout(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.cfg.ReadTimeout = 200 * time.Millisecond
	e.renderer.fn = func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
		select {
		case <-time.After(600 * time.Millisecond):
			return rpc.RenderResult{Objects: []model.Object{testObject("a")}}, nil
		case <-ctx.Done():
			return rpc.RenderResult{}, ctx.Err()
		}
	}
	snap, err := e.read(testSource("app"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(snap.Objects) != 1 {
		t.Errorf("objects = %d, want 1", len(snap.Objects))
	}
}
