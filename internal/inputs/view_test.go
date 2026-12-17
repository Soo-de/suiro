package inputs_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

var (
	testViewT1 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	testViewT2 = time.Date(2026, 3, 5, 6, 7, 8, 0, time.UTC)
)

// testViewSnapshot is a complete read of prod/t/a with a commit and finish time.
func testViewSnapshot(t *testing.T, ns, revision string, finished time.Time) model.Snapshot {
	t.Helper()
	s := fakeSnapshot(t, "prod/t/a", ns)
	s.Revision, s.ReadFinishedAt = revision, finished
	return s
}

func testViewWant(t *testing.T, got inputs.SourceView, revision string, readAt time.Time) {
	t.Helper()
	if got.Revision != revision || !got.ReadAt.Equal(readAt) {
		t.Errorf("Revision, ReadAt = %q, %v; want %q, %v", got.Revision, got.ReadAt, revision, readAt)
	}
}

func TestViewStoredRead(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	snap := testViewSnapshot(t, "a", "R", testViewT1)
	h.store.preload(t, snap)
	h.open(t)

	got := h.source(t, "prod", "prod/t/a")
	if got.Digest != snap.Digest {
		t.Errorf("Digest = %q, want %q", got.Digest, snap.Digest)
	}
	testViewWant(t, got, "R", testViewT1)
	if got.State != "" || got.Reason != "" || got.Message != "" {
		t.Errorf("State, Reason, Message = %q, %q, %q, want all empty", got.State, got.Reason, got.Message)
	}
}

func TestViewStatusFields(t *testing.T) {
	h, w := testReadsUnread(t)
	w.emit(t, fakeError("prod/t/a", model.SourceAccessError, model.ReasonAccessDenied, "M"))
	got := h.source(t, "prod", "prod/t/a")
	if got.State != model.SourceAccessError || got.Reason != model.ReasonAccessDenied || got.Message != "M" {
		t.Errorf("view = %+v, want access-error, access-denied, M", got)
	}

	w.emit(t, fakeStatus("prod/t/a", model.SourceConnected))
	got = h.source(t, "prod", "prod/t/a")
	if got.State != model.SourceConnected || got.Reason != "" || got.Message != "" {
		t.Errorf("view = %+v, want connected with Reason and Message cleared", got)
	}
}

func TestViewAcceptedRead(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	h.store.preload(t, testViewSnapshot(t, "a", "R1", testViewT1))
	w := h.start(t)

	next := testViewSnapshot(t, "next", "R2", testViewT2)
	h.git.serve(next)
	w.emit(t, testReadsAnnounce(next.Digest, 1))
	testViewWant(t, h.source(t, "prod", "prod/t/a"), "R2", testViewT2)

	// The same content announced from another commit moves nothing.
	again := fakeTarget(next.Digest, 2)
	again.Revision = "R3"
	w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, again))
	testViewWant(t, h.source(t, "prod", "prod/t/a"), "R2", testViewT2)
}

func TestViewRejectedRead(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	h.store.preload(t, testViewSnapshot(t, "a", "R1", testViewT1))
	w := h.start(t)

	bad := testViewSnapshot(t, "bad", "R2", testViewT2)
	announced := bad.Digest
	bad.Digest = "sha256:wrong"
	h.git.serve(bad)
	w.emit(t, testReadsAnnounce(announced, 1))
	testViewWant(t, h.source(t, "prod", "prod/t/a"), "R1", testViewT1)
}

func TestViewReloadRedefinesSource(t *testing.T) {
	yaml := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, yaml)
	h.store.preload(t, testViewSnapshot(t, "a", "R1", testViewT1))
	w := h.start(t)
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, model.ReasonAccessDenied, "M"))
	got := h.source(t, "prod", "prod/t/a")
	testViewWant(t, got, "R1", testViewT1)

	r := testReadsReload(t, h)
	w.lingering.Store(true)
	r.write(t, testReplace(t, yaml, `path: "a"`, `path: "moved"`))
	fakeAwait(t, w.ctx.Done(), "the replaced Watch to be cancelled")

	got = h.source(t, "prod", "prod/t/a")
	testViewWant(t, got, "", time.Time{})
	if got.State != "" || got.Reason != "" || got.Message != "" {
		t.Errorf("view = %+v, want no State, Reason, Message", got)
	}
}

func TestViewServiceUnknownEnvironment(t *testing.T) {
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	svc := h.open(t)
	if _, err := svc.View("nowhere"); !errors.Is(err, inputs.ErrUnknownEnvironment) {
		t.Errorf("View(nowhere) error = %v, want ErrUnknownEnvironment", err)
	}
}

func TestViewServiceEqualsReadsView(t *testing.T) {
	yaml := testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod"))
	h := testServiceSetup(t, yaml)
	svc := h.open(t)
	got, err := svc.View("prod")
	if err != nil {
		t.Fatalf("Service.View: %v", err)
	}

	rh := testReadsSetup(t, yaml)
	r, err := inputs.NewReads(context.Background(), rh.cfg)
	if err != nil {
		t.Fatalf("NewReads: %v", err)
	}
	want, err := r.View("prod")
	if err != nil {
		t.Fatalf("Reads.View: %v", err)
	}
	if len(got.Sources) != 2 || !reflect.DeepEqual(got, want) {
		t.Errorf("Service.View = %+v, want %+v", got, want)
	}
}
