package inputs_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testReadsReloader steps the reload loop one interval at a time.
type testReadsReloader struct {
	h  *testReadsHarness
	tm *fakeTimer
}

func testReadsReload(t *testing.T, h *testReadsHarness) *testReadsReloader {
	t.Helper()
	return &testReadsReloader{h: h, tm: h.clock.next(t, fakeReload)}
}

// tick lets one interval elapse and returns once that round is over, which
// the next requested wait shows.
func (r *testReadsReloader) tick(t *testing.T) {
	t.Helper()
	r.tm.fire()
	r.tm = r.h.clock.next(t, fakeReload)
}

func (r *testReadsReloader) write(t *testing.T, content string) {
	t.Helper()
	fakeWriteFile(t, r.h.path, content)
	r.tick(t)
}

func testReadsProd(apps ...testApp) string {
	return testRegistrations([]string{"prod"}, apps...)
}

func testReadsViewIDs(v inputs.View) []model.SourceID {
	var out []model.SourceID
	for _, s := range v.Sources {
		out = append(out, s.Source.ID)
	}
	return out
}

// testReadsUnchanged requires the file in force to be the one with t/a alone
// in prod.
func testReadsUnchanged(t *testing.T, h *testReadsHarness) {
	t.Helper()
	if got := h.r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q, want prod", got)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"t/a"}) {
		t.Errorf("View sources = %q, want t/a", got)
	}
	h.git.noWatch(t)
	if got := h.changed.all(); len(got) != 0 {
		t.Errorf("Changed(%q), want no call", got)
	}
}

func TestReadsReloadUnchanged(t *testing.T) {
	yaml := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, yaml)
	w := h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)

	r.tick(t)
	r.write(t, yaml)
	r.tick(t)

	testReadsUnchanged(t, h)
	h.cloud.noWatch(t)
	if w.ctx.Err() != nil {
		t.Errorf("the Watch was cancelled")
	}
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for an unchanged file: %v", got)
	}
}

func TestReadsReloadSameSources(t *testing.T) {
	yaml := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, yaml)
	held := fakeSnapshot(t, "t/a", "a")
	h.store.preload(t, held)
	w := h.start(t)
	w.emit(t, fakeStatus("t/a", model.SourceConnected, fakeTarget(held.Digest, 1)))
	r := testReadsReload(t, h)
	h.changed.take()

	r.write(t, "# a new comment\n"+yaml)

	if got := h.changed.take(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Changed(%q), want prod once", got)
	}
	h.git.noWatch(t)
	if got := h.source(t, "prod", "t/a"); got.Digest != held.Digest || got.State != model.SourceConnected {
		t.Errorf("t/a = %+v, want its Digest and State kept", got)
	}
	w.emit(t, fakeStatus("t/a", model.SourceReadError, fakeTarget(held.Digest, 1)))
	if got := h.source(t, "prod", "t/a").State; got != model.SourceReadError {
		t.Errorf("State = %q; the running Watch must still count", got)
	}
}

func TestReadsReloadAddsSource(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("b", "prod")))
	old := h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)

	r.write(t, testRegistrations([]string{"prod", "dev"},
		fakeApp("b", "prod"), fakeApp("a", "prod"), fakeApp("d", "dev")))

	// No heartbeat wait is released, so the new Watch comes at once.
	w := h.git.nextWatch(t)
	if want := []model.SourceID{"t/a", "t/b", "t/d"}; !slices.Equal(w.ids(), want) {
		t.Errorf("git list = %q, want %q", w.ids(), want)
	}
	fakeAwait(t, old.returned, "the replaced Watch to return")
	if w.ctx.Err() != nil {
		t.Errorf("the new Watch is already cancelled")
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"dev", "prod"}) {
		t.Errorf("Environments() = %q", got)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"t/a", "t/b"}) {
		t.Errorf("prod sources = %q", got)
	}
	h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
	h.wantProblems(t, "dev", "t/d", model.ReasonSourceUnread)
	got := h.changed.take()
	slices.Sort(got)
	if !slices.Equal(got, []string{"dev", "prod"}) {
		t.Errorf("Changed(%q), want dev and prod once each", got)
	}
	if logs := h.logs.named("registrations reloaded"); len(logs) != 1 || logs[0].level != slog.LevelInfo {
		t.Errorf(`"registrations reloaded" records = %v, want one Info`, logs)
	}
	h.cloud.noWatch(t)
}

func TestReadsReloadDuringHeartbeatWait(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	old := h.start(t)
	r := testReadsReload(t, h)
	old.end <- errors.New("stream broke")
	h.clock.next(t, fakeHeartbeat)

	r.write(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))

	w := h.git.nextWatch(t)
	if want := []model.SourceID{"t/a", "t/b"}; !slices.Equal(w.ids(), want) {
		t.Errorf("git list = %q, want %q", w.ids(), want)
	}
	h.git.noWatch(t)
	if w.ctx.Err() != nil {
		t.Errorf("the new Watch is cancelled")
	}
}

func TestReadsReloadRemovesSource(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	old := h.start(t)
	r := testReadsReload(t, h)
	old.lingering.Store(true)

	r.write(t, testReadsProd(fakeApp("a", "prod")))
	fakeAwait(t, old.ctx.Done(), "the replaced Watch to be cancelled")
	h.changed.take()

	snap := fakeSnapshot(t, "t/b", "b")
	h.git.serve(snap)
	old.emit(t, fakeStatus("t/b", model.SourceConnected, fakeTarget(snap.Digest, 1)))
	// Not even a source that stays listens to the replaced Watch.
	old.emit(t, fakeStatus("t/a", model.SourceReadError, fakeTarget(snap.Digest, 1)))

	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q) from a replaced Watch", got)
	}
	if n := len(h.git.getCalls()); n != 0 {
		t.Errorf("GetSnapshot called %d times", n)
	}
	v := h.view(t, "prod")
	if got := testReadsViewIDs(v); !slices.Equal(got, []model.SourceID{"t/a"}) {
		t.Errorf("sources = %q, want t/a", got)
	}
	if v.Sources[0].State != "" {
		t.Errorf("State = %q, want none", v.Sources[0].State)
	}
	want := []testProblemID{{model.ReasonSourceUnread, "t/a"}}
	if got := testProblemIDs(v.Problems); !slices.Equal(got, want) {
		t.Errorf("Problems = %v, want %v", got, want)
	}

	old.end <- nil
	if got := h.git.nextWatch(t).ids(); !slices.Equal(got, []model.SourceID{"t/a"}) {
		t.Errorf("git list = %q, want t/a", got)
	}
}

func TestReadsReloadRedefinedSource(t *testing.T) {
	yaml := testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod"))
	h := testReadsSetup(t, yaml)
	heldA, heldB := fakeSnapshot(t, "t/a", "a"), fakeSnapshot(t, "t/b", "b")
	h.store.preload(t, heldA, heldB)
	old := h.start(t)
	old.emit(t, fakeStatus("t/a", model.SourceConnected, fakeTarget(heldA.Digest, 1)))
	old.emit(t, fakeStatus("t/b", model.SourceConnected, fakeTarget(heldB.Digest, 1)))
	// t/a also has a pending rejection, which goes with the definition.
	bad := fakeSnapshot(t, "t/a", "bad")
	bad.ContractVersion = model.ContractVersion + 1
	h.git.serve(bad)
	old.emit(t, fakeStatus("t/a", model.SourceConnected, fakeTarget(bad.Digest, 2)))
	h.wantProblems(t, "prod", "t/a", model.ReasonContractVersionUnknown)

	r := testReadsReload(t, h)
	old.lingering.Store(true)
	r.write(t, testReplace(t, yaml, `path: "a"`, `path: "moved"`))
	fakeAwait(t, old.ctx.Done(), "the replaced Watch to be cancelled")

	fresh := fakeSnapshot(t, "t/a", "fresh")
	h.git.serve(fresh)
	h.changed.take()
	old.emit(t, fakeStatus("t/a", model.SourceReadError, fakeTarget(fresh.Digest, 3)))

	if got := h.source(t, "prod", "t/a"); got.Digest != "" || got.State != "" || got.Source.Git.Path != "moved" {
		t.Errorf("t/a = %+v, want the new definition with no read and no State", got)
	}
	p := h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
	fakeContains(t, p[0].Message, "no status from the collector yet")
	if got := h.store.latest(t, model.ReadKey{Source: "t/a"}); got != heldA.Digest {
		t.Errorf("stored digest = %q, want the old read %q", got, heldA.Digest)
	}
	if got := h.source(t, "prod", "t/b"); got.Digest != heldB.Digest || got.State != model.SourceConnected {
		t.Errorf("t/b = %+v, want its Digest and State kept", got)
	}
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q) from a replaced Watch", got)
	}
	if n := len(h.git.getCalls()); n != 1 {
		t.Errorf("GetSnapshot called %d times, want the one before the reload", n)
	}

	old.end <- nil
	w := h.git.nextWatch(t)
	for _, s := range w.sources {
		if s.ID == "t/a" && s.Git.Path != "moved" {
			t.Errorf("Watch list holds path %q", s.Git.Path)
		}
	}
	w.emit(t, fakeStatus("t/a", model.SourceConnected, fakeTarget(fresh.Digest, 3)))
	if got := h.source(t, "prod", "t/a").Digest; got != fresh.Digest {
		t.Errorf("Digest = %q, want %q", got, fresh.Digest)
	}
	h.wantProblems(t, "prod", "t/a")
}

func TestReadsReloadCloudOnly(t *testing.T) {
	yaml := fakeLayers(t, testReadsProd(fakeApp("a", "prod")), "prod", fakeAWSLayer)
	h := testReadsSetup(t, yaml)
	git := h.start(t)
	cloud := h.cloud.nextWatch(t)
	r := testReadsReload(t, h)

	r.write(t, testReplace(t, yaml, "eu-central-1", "eu-west-1"))

	w := h.cloud.nextWatch(t)
	if len(w.sources) != 1 || w.sources[0].AWS == nil || w.sources[0].AWS.Region != "eu-west-1" {
		t.Errorf("cloud list = %+v", w.sources)
	}
	fakeAwait(t, cloud.returned, "the replaced cloud Watch to return")
	h.git.noWatch(t)
	if git.ctx.Err() != nil {
		t.Errorf("the git Watch was cancelled")
	}
	git.emit(t, fakeStatus("t/a", model.SourceConnecting))
	if got := h.source(t, "prod", "t/a").State; got != model.SourceConnecting {
		t.Errorf("State = %q; the git Watch must still count", got)
	}
}

func TestReadsReloadRemovesEnvironment(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"dev", "prod"}, fakeApp("a", "prod"), fakeApp("d", "dev")))
	h.start(t)
	r := testReadsReload(t, h)

	r.write(t, testReadsProd(fakeApp("a", "prod")))

	if _, err := h.r.View("dev"); !errors.Is(err, inputs.ErrUnknownEnvironment) {
		t.Errorf("View(dev) error = %v, want ErrUnknownEnvironment", err)
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q", got)
	}
	got := h.changed.take()
	slices.Sort(got)
	if !slices.Equal(got, []string{"dev", "prod"}) {
		t.Errorf("Changed(%q), want dev and prod once each", got)
	}
}

// testReadsRefused requires one more refusal, logged with its reason.
func testReadsRefused(t *testing.T, h *testReadsHarness, n int, reason string) {
	t.Helper()
	got := h.logs.named("registrations file refused")
	if len(got) != n || len(h.logs.at(slog.LevelError)) != n {
		t.Fatalf("refusals logged: %v, Errors: %v, want %d", got, h.logs.at(slog.LevelError), n)
	}
	last := got[n-1]
	if last.level != slog.LevelError || last.attrs["file"] != h.path {
		t.Errorf("record = %v, want an Error naming %s", last, h.path)
	}
	fakeContains(t, last.attrs["err"], reason)
}

func TestReadsReloadInvalid(t *testing.T) {
	good := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, good)
	h.start(t)
	r := testReadsReload(t, h)
	loadError := func(content string) string {
		_, err := inputs.LoadRegistrations([]byte(content))
		if !errors.Is(err, inputs.ErrInvalidRegistrations) {
			t.Fatalf("fixture is not invalid: %v", err)
		}
		return err.Error()
	}
	bad := testReplace(t, good, "render: plain", "render: jsonnet")

	r.write(t, bad)
	testReadsRefused(t, h, 1, loadError(bad))
	r.tick(t)
	r.write(t, bad)
	testReadsRefused(t, h, 1, loadError(bad))
	testReadsUnchanged(t, h)

	// The content in force again is nothing new.
	r.write(t, good)
	testReadsUnchanged(t, h)

	other := "kind: Nonsense\n"
	r.write(t, other)
	testReadsRefused(t, h, 2, loadError(other))
	testReadsUnchanged(t, h)

	r.write(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	if got := h.git.nextWatch(t).ids(); !slices.Equal(got, []model.SourceID{"t/a", "t/b"}) {
		t.Errorf("git list = %q", got)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"t/a", "t/b"}) {
		t.Errorf("View sources = %q", got)
	}
}

func TestReadsReloadNoCollector(t *testing.T) {
	good := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, good)
	h.cfg.Cloud = nil
	h.start(t)
	r := testReadsReload(t, h)
	withAWS := fakeLayers(t, testRegistrations([]string{"prod", "net"}, fakeApp("a", "prod")), "net", fakeAWSLayer)

	r.write(t, withAWS)
	testReadsRefused(t, h, 1, inputs.ErrNoCollector.Error())
	r.tick(t)
	testReadsRefused(t, h, 1, "aws/net")
	testReadsUnchanged(t, h)
	h.cloud.noWatch(t)
}

func TestReadsReloadUnreadable(t *testing.T) {
	good := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, good)
	h.start(t)
	r := testReadsReload(t, h)
	remove := func() {
		t.Helper()
		if err := os.Remove(h.path); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		r.tick(t)
		r.tick(t)
	}
	warned := func(n int) {
		t.Helper()
		got := h.logs.named("registrations file unreadable")
		if len(got) != n {
			t.Fatalf("unreadable records = %v, want %d", got, n)
		}
		for _, rec := range got {
			if rec.level != slog.LevelWarn || rec.attrs["file"] != h.path || rec.attrs["err"] == "" {
				t.Errorf("record = %v, want a Warn with file and err", rec)
			}
		}
	}

	remove()
	warned(1)
	testReadsUnchanged(t, h)

	// Readable again clears the report, even with the same content.
	r.write(t, good)
	testReadsUnchanged(t, h)
	remove()
	warned(2)

	r.write(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	if got := h.git.nextWatch(t).ids(); !slices.Equal(got, []model.SourceID{"t/a", "t/b"}) {
		t.Errorf("git list = %q", got)
	}
	warned(2)
}

func TestReadsReloadStops(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	r := testReadsReload(t, h)
	h.stop(t)
	fakeWriteFile(t, h.path, testReadsProd(fakeApp("b", "prod")))
	r.tm.fire()
	h.git.noWatch(t)
	if got := h.changed.all(); len(got) != 0 {
		t.Errorf("Changed(%q) after Run returned", got)
	}
}

// testReadsCloudFile is prod with one git source, an aws source and a cluster
// source.
func testReadsCloudFile(t *testing.T) string {
	t.Helper()
	return fakeLayers(t, testReadsProd(fakeApp("a", "prod")), "prod", fakeAWSLayer+fakeClusterLayer)
}

// testReadsHeldAll preloads a read for each source of testReadsCloudFile,
// starts Run and returns the digests by source.
func testReadsHeldAll(t *testing.T, h *testReadsHarness) map[model.SourceID]model.Digest {
	t.Helper()
	held := map[model.SourceID]model.Digest{}
	for _, id := range []model.SourceID{"t/a", "aws/prod", "cluster/prod"} {
		snap := fakeSnapshot(t, id, "x")
		h.store.preload(t, snap)
		held[id] = snap.Digest
	}
	h.start(t)
	h.cloud.nextWatch(t)
	return held
}

// testReadsKeeps requires every source of prod except dropped to keep its
// held digest, and dropped to have none and a source-unread.
func testReadsKeeps(t *testing.T, h *testReadsHarness, held map[model.SourceID]model.Digest, dropped model.SourceID) {
	t.Helper()
	for id, d := range held {
		got := h.source(t, "prod", id).Digest
		if id == dropped {
			if got != "" {
				t.Errorf("%s: Digest = %q, want none after the redefinition", id, got)
			}
			h.wantProblems(t, "prod", id, model.ReasonSourceUnread)
			continue
		}
		if got != d {
			t.Errorf("%s: Digest = %q, want %q kept", id, got, d)
		}
		h.wantProblems(t, "prod", id)
	}
}

func TestReadsReloadRedefinedAWS(t *testing.T) {
	yaml := testReadsCloudFile(t)
	h := testReadsSetup(t, yaml)
	held := testReadsHeldAll(t, h)
	r := testReadsReload(t, h)

	r.write(t, testReplace(t, yaml, "vpc-1", "vpc-2"))

	testReadsKeeps(t, h, held, "aws/prod")
	if got := h.store.latest(t, model.ReadKey{Source: "aws/prod"}); got != held["aws/prod"] {
		t.Errorf("stored digest = %q, want the old read kept", got)
	}
}

func TestReadsReloadStopsSilently(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	r := testReadsReload(t, h)
	h.stop(t)
	h.logs.mu.Lock()
	logged := len(h.logs.records)
	h.logs.mu.Unlock()
	h.changed.take()

	fakeWriteFile(t, h.path, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	r.tm.fire()
	h.git.noWatch(t)

	if got := h.changed.all(); len(got) != 0 {
		t.Errorf("Changed(%q) after Run returned", got)
	}
	h.logs.mu.Lock()
	after := slices.Clone(h.logs.records[logged:])
	h.logs.mu.Unlock()
	if len(after) != 0 {
		t.Errorf("records logged after Run returned: %v", after)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"t/a"}) {
		t.Errorf("View sources = %q; no reload may happen after Run returned", got)
	}
}

func TestReadsReloadRefusedAgainAfterAnotherContent(t *testing.T) {
	good := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, good)
	h.start(t)
	r := testReadsReload(t, h)
	bad := testReplace(t, good, "render: plain", "render: jsonnet")
	next := testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod"))

	r.write(t, bad)
	testReadsRefused(t, h, 1, "")
	r.write(t, next)
	h.git.nextWatch(t)
	r.write(t, bad)

	testReadsRefused(t, h, 2, "")
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"t/a", "t/b"}) {
		t.Errorf("View sources = %q, want the applied content kept", got)
	}
}

func TestReadsReloadDuringFetchLogsNothing(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	old := h.start(t)
	old.lingering.Store(true)
	snap := fakeSnapshot(t, "t/a", "a")
	h.git.serve(snap)
	saved, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.store.setAfterSave(func() {
		once.Do(func() { close(saved) })
		<-release // ignores ctx on purpose: the window after SaveRead returns
	})
	emitted := old.emitAsync(t, testReadsAnnounce(snap.Digest, 1))
	fakeAwait(t, saved, "SaveRead to finish")
	r := testReadsReload(t, h)

	// The reload re-Watches the collector before the result is applied.
	r.write(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	fakeAwait(t, old.ctx.Done(), "the replaced Watch to be cancelled")
	h.changed.take()
	close(release)
	fakeAwait(t, emitted, "the stale emit to return")
	old.end <- nil

	if got := h.logs.named("read accepted"); len(got) != 0 {
		t.Errorf(`"read accepted" logged for a stale fetch: %v`, got)
	}
	if got := h.logs.named("read rejected"); len(got) != 0 {
		t.Errorf(`"read rejected" logged for a stale fetch: %v`, got)
	}
	if got := h.source(t, "prod", "t/a"); got.Digest != "" {
		t.Errorf("t/a Digest = %q, want none", got.Digest)
	}
	h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)

	// The new Watch's status fetches again and is accepted.
	w := h.git.nextWatch(t)
	w.emit(t, testReadsAnnounce(snap.Digest, 1))
	if got := h.source(t, "prod", "t/a").Digest; got != snap.Digest {
		t.Errorf("t/a Digest = %q, want %q", got, snap.Digest)
	}
	if got := h.logs.named("read accepted"); len(got) != 1 {
		t.Errorf(`"read accepted" records = %v, want one`, got)
	}
}

func TestReadsReloadWatchListMutated(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	held := fakeSnapshot(t, "t/a", "a")
	h.store.preload(t, held)
	h.git.scribble = true // set before Run starts
	h.start(t)
	h.git.mu.Lock()
	h.git.scribble = false // only the first Watch scribbles
	h.git.mu.Unlock()
	r := testReadsReload(t, h)

	r.write(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod"), fakeApp("c", "prod")))
	next := h.git.nextWatch(t)
	if want := []model.SourceID{"t/a", "t/b", "t/c"}; !slices.Equal(next.ids(), want) {
		t.Errorf("next list = %q, want %q", next.ids(), want)
	}
	for _, s := range next.sources {
		if s.Git == nil || s.Git.Path == "scribbled" || s.Environment != "prod" {
			t.Errorf("source %s = %+v changed by the collector", s.ID, s)
		}
	}
	v := h.view(t, "prod")
	if got := testReadsViewIDs(v); !slices.Equal(got, []model.SourceID{"t/a", "t/b", "t/c"}) {
		t.Errorf("View sources = %q", got)
	}
	for _, s := range v.Sources {
		if s.Source.Git.Path == "scribbled" {
			t.Errorf("View source %s shows the collector's change", s.Source.ID)
		}
	}
	if got := h.source(t, "prod", "t/a").Digest; got != held.Digest {
		t.Errorf("Digest = %q, want %q", got, held.Digest)
	}
}

func TestReadsReloadInFlightJoinedByRun(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	r := testReadsReload(t, h)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.changed.mu.Lock()
	h.changed.hook = func(string) {
		once.Do(func() { close(entered) })
		<-release
	}
	h.changed.mu.Unlock()

	fakeWriteFile(t, h.path, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	r.tm.fire()
	fakeAwait(t, entered, "Changed of the applied reload")
	h.cancel()

	// The reload goroutine is still inside Changed, so Run must wait for it.
	fakeNever(t, h.done, "Run to return while a reload is in flight")
	h.logs.mu.Lock()
	logged := len(h.logs.records)
	h.logs.mu.Unlock()
	calls := len(h.changed.all())
	close(release)
	if err := fakeAwait(t, h.done, "Run to return after Changed returned"); err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
	h.stopped = true

	h.git.shutdown()
	r.tm.fire()
	if got := len(h.changed.all()); got != calls {
		t.Errorf("Changed called %d times after Run returned, want %d", got, calls)
	}
	h.logs.mu.Lock()
	after := slices.Clone(h.logs.records[logged:])
	h.logs.mu.Unlock()
	if len(after) != 0 {
		t.Errorf("records logged after release: %v", after)
	}
}

func TestReadsReloadDuringFetchRejectedLogsNothing(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	old := h.start(t)
	old.lingering.Store(true)
	snap := fakeSnapshot(t, "t/a", "a")
	bad := snap
	bad.Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	fetching, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.git.setGet(func(context.Context, model.ReadKey) (model.Snapshot, error) {
		once.Do(func() { close(fetching) })
		<-release // ignores ctx on purpose
		return bad, nil
	})
	emitted := old.emitAsync(t, testReadsAnnounce(snap.Digest, 1))
	fakeAwait(t, fetching, "GetSnapshot to start")
	r := testReadsReload(t, h)

	r.write(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	fakeAwait(t, old.ctx.Done(), "the replaced Watch to be cancelled")
	h.changed.take()
	close(release)
	fakeAwait(t, emitted, "the stale emit to return")
	old.end <- nil

	if got := h.logs.named("read rejected"); len(got) != 0 {
		t.Errorf(`"read rejected" logged for a stale fetch: %v`, got)
	}
	if got := h.logs.named("read accepted"); len(got) != 0 {
		t.Errorf(`"read accepted" logged for a stale fetch: %v`, got)
	}
	h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q) for a stale rejection, want none", got)
	}
}
