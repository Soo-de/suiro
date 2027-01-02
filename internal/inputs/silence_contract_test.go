package inputs_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

const (
	wantGitName   = "git-collector"
	wantCloudName = "cloud-collector"
	// wantSilence is three heartbeats.
	wantSilence = 3 * fakeHeartbeat
)

// wantClock is a virtual time that moves only by advance; After and Now agree.
type wantClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []wantTimer
	asked  int
}

type wantTimer struct {
	at time.Time
	c  chan time.Time
}

func wantNewClock() *wantClock { return &wantClock{now: fakeEpoch} }

func (c *wantClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, wantTimer{at: c.now.Add(d), c: ch})
	c.asked++
	return ch
}

func (c *wantClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// settle waits until no new wait has been requested for a few milliseconds,
// so the goroutines woken so far are waiting again.
func (c *wantClock) settle() {
	count := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.asked
	}
	for last, quiet := count(), 0; quiet < 3; {
		time.Sleep(2 * time.Millisecond)
		if n := count(); n == last {
			quiet++
		} else {
			last, quiet = n, 0
		}
	}
}

// advance moves time by d, releasing each wait at the moment it is due.
func (c *wantClock) advance(d time.Duration) {
	target := c.Now().Add(d)
	for {
		c.settle()
		c.mu.Lock()
		next := -1
		for i, tm := range c.timers {
			if !tm.at.After(target) && (next < 0 || tm.at.Before(c.timers[next].at)) {
				next = i
			}
		}
		if next < 0 {
			c.now = target
			c.mu.Unlock()
			c.settle()
			return
		}
		tm := c.timers[next]
		c.timers = slices.Delete(c.timers, next, next+1)
		c.now = tm.at
		tm.c <- tm.at
		c.mu.Unlock()
	}
}

// wantEventually polls cond, which another goroutine makes true.
func wantEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(fakeDeadline)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func wantStart(t *testing.T, yaml string, mods ...func(*testReadsHarness)) (*testReadsHarness, *wantClock) {
	t.Helper()
	h := testReadsSetup(t, yaml)
	c := wantNewClock()
	h.cfg.Clock, h.cfg.Now = c, c.Now
	for _, m := range mods {
		m(h)
	}
	h.open(t).run(t)
	c.settle()
	return h, c
}

func wantCollector(t *testing.T, h *testReadsHarness, name string) inputs.CollectorView {
	t.Helper()
	v := h.view(t, "prod")
	for _, c := range v.Collectors {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no collector %s in %+v", name, v.Collectors)
	return inputs.CollectorView{}
}

// wantSilent waits for name to be silent.
func wantSilent(t *testing.T, h *testReadsHarness, name string) {
	t.Helper()
	wantEventually(t, name+" to be silent", func() bool { return wantCollector(t, h, name).Silent })
}

// wantHeard requires name to be not silent and last heard at at.
func wantHeard(t *testing.T, h *testReadsHarness, name string, at time.Time) {
	t.Helper()
	got := wantCollector(t, h, name)
	if got.Silent || !got.LastHeardAt.Equal(at) {
		t.Errorf("%s = %+v, want not silent, last heard at %s", name, got, at)
	}
}

// wantSilentExactlyAfter requires name to stay heard until just before d has
// passed and to be silent when it has.
func wantSilentExactlyAfter(t *testing.T, h *testReadsHarness, c *wantClock, name string, d time.Duration) {
	t.Helper()
	c.advance(d - time.Second)
	if got := wantCollector(t, h, name); got.Silent {
		t.Fatalf("%s silent a second early: %+v", name, got)
	}
	c.advance(time.Second)
	wantSilent(t, h, name)
}

func wantClosed(w *fakeWatch) bool {
	select {
	case <-w.returned:
		return true
	default:
		return false
	}
}

// wantBoth is prod with one git application and a cluster source.
func wantBoth(t *testing.T) string {
	t.Helper()
	return fakeLayers(t, testReadsProd(fakeApp("a", "prod")), "prod", fakeClusterLayer)
}

func wantConnected() model.SourceStatus { return fakeStatus("prod/t/a", model.SourceConnected) }

func TestContractCollectorsListed(t *testing.T) {
	tests := []struct {
		name, yaml string
		want       []string
	}{
		{"application only", testReadsProd(fakeApp("a", "prod")), []string{wantGitName}},
		{"with a cluster source", wantBoth(t), []string{wantCloudName, wantGitName}},
		{"no source", testRegistrations([]string{"prod"}), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := wantStart(t, tt.yaml)
			var got []string
			for _, c := range h.view(t, "prod").Collectors {
				got = append(got, c.Name)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("collectors = %q, want %q", got, tt.want)
			}
		})
	}
}

// wantSlowLoad is a store whose load of the stored reads takes as long as load.
type wantSlowLoad struct {
	*fakeStore
	load func()
}

func (s wantSlowLoad) LatestReads(ctx context.Context) ([]store.ReadRecord, error) {
	s.load()
	return s.fakeStore.LatestReads(ctx)
}

// The count starts when Run waits for news, not while the stored reads load.
func TestContractSlowStartIsNotSilence(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.store.preload(t, fakeSnapshot(t, "prod/t/a", "a"))
	c := wantNewClock()
	h.cfg.Clock, h.cfg.Now = c, c.Now
	h.cfg.Store = wantSlowLoad{h.store, func() { c.advance(10 * fakeHeartbeat) }}
	h.open(t)
	if c.Now().Sub(fakeEpoch) <= wantSilence {
		t.Fatalf("the load took %s, want more than %s", c.Now().Sub(fakeEpoch), wantSilence)
	}
	check := func(when string) {
		t.Helper()
		if got := wantCollector(t, h, wantGitName); got.Silent || !got.LastHeardAt.IsZero() {
			t.Errorf("%s: %+v, want not silent, nothing heard", when, got)
		}
	}
	check("before Run")

	h.run(t)
	c.settle()
	check("right after Run")
	c.advance(wantSilence - time.Second)
	check("before three heartbeats of waiting")
	c.advance(time.Second)
	wantSilent(t, h, wantGitName)
}

func TestContractSilentFromStart(t *testing.T) {
	h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")))
	c.advance(wantSilence - time.Second)
	if got := wantCollector(t, h, wantGitName); got.Silent || !got.LastHeardAt.IsZero() {
		t.Errorf("before three heartbeats: %+v", got)
	}
	c.advance(time.Second)
	wantSilent(t, h, wantGitName)
	if got := wantCollector(t, h, wantGitName); !got.LastHeardAt.IsZero() {
		t.Errorf("LastHeardAt = %s with nothing heard", got.LastHeardAt)
	}
}

// A report counts, also one about a source that is not registered; a gap
// under three heartbeats is never silent, and three after the last report is.
func TestContractReportsKeepACollectorHeard(t *testing.T) {
	h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")))
	w := h.git.nextWatch(t)
	c.advance(5 * time.Second)
	for i := range 4 {
		status := wantConnected()
		if i%2 == 1 {
			status = fakeStatus("prod/t/gone", model.SourceConnected)
		}
		w.emit(t, status)
		wantHeard(t, h, wantGitName, c.Now())
		at := c.Now()
		c.advance(wantSilence - time.Second)
		wantHeard(t, h, wantGitName, at)
		if wantClosed(w) {
			t.Fatal("the Watch was closed after a gap under three heartbeats")
		}
	}
	w.emit(t, wantConnected())
	at := c.Now()
	wantSilentExactlyAfter(t, h, c, wantGitName, wantSilence)
	if got := wantCollector(t, h, wantGitName).LastHeardAt; !got.Equal(at) {
		t.Errorf("LastHeardAt = %s, want the last report's %s", got, at)
	}
	if got := h.logs.named("collector watch ended"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
}

// A collector that keeps its connection and says nothing has its Watch closed
// and opened again at once, quietly, and warned of once however long it lasts.
func TestContractSilentWatchIsReopened(t *testing.T) {
	held := fakeSnapshot(t, "prod/t/a", "a")
	h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")), func(h *testReadsHarness) { h.store.preload(t, held) })
	w := h.git.nextWatch(t)
	status := fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(held.Digest, 1))
	w.emit(t, status)
	heard := c.Now()
	before := h.view(t, "prod")
	h.changed.take()

	c.advance(wantSilence)
	wantSilent(t, h, wantGitName)
	// No time passes here: the next Watch does not wait a heartbeat.
	next := h.git.nextWatch(t)
	wantEventually(t, "the silent Watch to close", func() bool { return wantClosed(w) })
	if !slices.Equal(next.ids(), w.ids()) {
		t.Errorf("list = %q, want %q", next.ids(), w.ids())
	}

	last := next
	for range 20 {
		c.advance(fakeHeartbeat)
		for len(h.git.watches) > 0 {
			last = h.git.nextWatch(t)
		}
		got := wantCollector(t, h, wantGitName)
		if !got.Silent || !got.LastHeardAt.Equal(heard) {
			t.Fatalf("while quiet: %+v, want silent, last heard at %s: an opened Watch is not news", got, heard)
		}
	}
	after := h.view(t, "prod")
	if after.Sources[0].State != before.Sources[0].State || after.Sources[0].Digest != held.Digest ||
		!slices.Equal(after.Problems, before.Problems) {
		t.Errorf("silence changed the source: %+v, was %+v", after, before)
	}
	if n := len(h.git.getCalls()); n != 0 {
		t.Errorf("GetSnapshot called %d times", n)
	}

	// The Watch open now is the one that hears it again.
	wantEventually(t, "an open Watch", func() bool {
		for len(h.git.watches) > 0 {
			last = h.git.nextWatch(t)
		}
		return !wantClosed(last)
	})
	last.emit(t, status)
	wantHeard(t, h, wantGitName, c.Now())
	c.settle()

	warns := h.logs.named("collector silent")
	if len(warns) != 1 || warns[0].level != slog.LevelWarn || warns[0].attrs["collector"] != "git" ||
		warns[0].attrs["after"] == "" {
		t.Errorf(`"collector silent" records = %v, want one Warn with collector git and after`, warns)
	}
	again := h.logs.named("collector heard again")
	if len(again) != 1 || again[0].level != slog.LevelInfo {
		t.Errorf(`"collector heard again" records = %v, want one Info`, again)
	}
	if got := h.logs.named("collector watch ended"); len(got) != 0 {
		t.Errorf("a closed silent Watch logged %v", got)
	}
}

// wantRefuse advances by d while every Watch ends at once with an error.
func wantRefuse(h *testReadsHarness, c *wantClock, first *fakeWatch, d time.Duration) {
	if first != nil {
		first.end <- errors.New("connection refused")
	}
	for passed := time.Duration(0); passed < d; passed += time.Second {
		c.advance(time.Second)
		for len(h.git.watches) > 0 {
			(<-h.git.watches).end <- errors.New("connection refused")
		}
	}
}

func TestContractStoppedCollectorAndBack(t *testing.T) {
	h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")))
	w := h.git.nextWatch(t)
	w.emit(t, wantConnected())
	heard := c.Now()

	wantRefuse(h, c, w, wantSilence-time.Second)
	wantHeard(t, h, wantGitName, heard)
	wantRefuse(h, c, nil, time.Second)
	wantSilent(t, h, wantGitName)
	wantRefuse(h, c, nil, 10*fakeHeartbeat)
	if got := wantCollector(t, h, wantGitName); !got.Silent || !got.LastHeardAt.Equal(heard) {
		t.Errorf("still refused: %+v, want silent, last heard at %s", got, heard)
	}

	// Started again: the next Watch stays.
	c.advance(fakeHeartbeat)
	var open *fakeWatch
	wantEventually(t, "a Watch after the restart", func() bool {
		for len(h.git.watches) > 0 {
			open = h.git.nextWatch(t)
		}
		return open != nil && !wantClosed(open)
	})
	open.emit(t, wantConnected())
	wantHeard(t, h, wantGitName, c.Now())
}

func TestContractCollectorsAreIndependent(t *testing.T) {
	h, c := wantStart(t, wantBoth(t))
	git := h.git.nextWatch(t)
	cloud := h.cloud.nextWatch(t)
	git.emit(t, wantConnected())
	for range 8 {
		c.advance(fakeHeartbeat)
		cloud.emit(t, fakeStatus("cluster/prod", model.SourceConnected))
	}
	wantSilent(t, h, wantGitName)
	wantHeard(t, h, wantCloudName, c.Now())
	if wantClosed(cloud) {
		t.Error("the heard collector's Watch was closed")
	}
	h.cloud.noWatch(t)
}

// A collector gets three full heartbeats from its first source, however long
// ago it was last heard.
func TestContractFirstSourceStartsTheCount(t *testing.T) {
	gitOnly := testReadsProd(fakeApp("a", "prod"))
	h, c := wantStart(t, wantBoth(t))
	cloud := h.cloud.nextWatch(t)
	cloud.emit(t, fakeStatus("cluster/prod", model.SourceConnected))
	heard := c.Now()

	// reload rewrites the folder and moves on until it is in force.
	reload := func(yaml string, collectors int) {
		t.Helper()
		fakeWriteRegistrations(t, h.path, yaml)
		for range 2 * int(fakeReload/time.Second) {
			c.advance(time.Second)
			if len(h.view(t, "prod").Collectors) == collectors {
				return
			}
		}
		t.Fatalf("the folder did not come into force: %+v", h.view(t, "prod"))
	}
	reload(gitOnly, 1)
	c.advance(10 * fakeHeartbeat)
	if got := h.logs.named("collector silent"); slices.ContainsFunc(got, func(r fakeRecord) bool {
		return r.attrs["collector"] == "cloud"
	}) {
		t.Errorf("a collector without sources was reported silent: %v", got)
	}

	reload(wantBoth(t), 2)
	// The source came into force within the last second.
	c.advance(wantSilence - 2*time.Second)
	wantHeard(t, h, wantCloudName, heard)
	c.advance(2 * time.Second)
	wantSilent(t, h, wantCloudName)
}

func TestContractListChangeWhileSilent(t *testing.T) {
	h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")))
	c.advance(wantSilence)
	wantSilent(t, h, wantGitName)

	fakeWriteRegistrations(t, h.path, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	var w *fakeWatch
	for range 2 * int(fakeReload/time.Second) {
		c.advance(time.Second)
		for len(h.git.watches) > 0 {
			w = h.git.nextWatch(t)
		}
		if w != nil && len(w.sources) == 2 {
			break
		}
	}
	if w == nil || len(w.sources) != 2 {
		t.Fatal("no Watch over the new list")
	}
	if got := wantCollector(t, h, wantGitName); !got.Silent {
		t.Errorf("after the list changed: %+v, want still silent", got)
	}
	w.emit(t, wantConnected())
	wantHeard(t, h, wantGitName, c.Now())
}

// wantSlow starts a harness whose GetSnapshot or SaveRead of prod/t/a blocks
// until release, and emits the status that starts it.
func wantSlow(t *testing.T, slowSave bool, fetchErr error) (
	h *testReadsHarness, c *wantClock, w *fakeWatch, snap model.Snapshot, handled <-chan struct{}, release func(),
) {
	t.Helper()
	snap = fakeSnapshot(t, "prod/t/a", "a")
	h, c = wantStart(t, testReadsProd(fakeApp("a", "prod")))
	gate, entered := make(chan struct{}), make(chan struct{}, 10)
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	h.git.setGet(func(ctx context.Context, _ model.ReadKey) (model.Snapshot, error) {
		if !slowSave {
			entered <- struct{}{}
			select {
			case <-gate:
			case <-ctx.Done():
				return model.Snapshot{}, ctx.Err()
			}
		}
		return snap, fetchErr
	})
	if slowSave {
		h.store.setAfterSave(func() {
			entered <- struct{}{}
			<-gate
		})
	}
	w = h.git.nextWatch(t)
	handled = w.emitAsync(t, fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(snap.Digest, 1)))
	fakeAwait(t, entered, "the slow call")
	c.settle()
	return h, c, w, snap, handled, release
}

func TestContractSlowReadIsNotSilence(t *testing.T) {
	failure := errors.New("fetch failed")
	tests := []struct {
		name     string
		slowSave bool
		fetchErr error
	}{
		{"slow fetch", false, nil},
		{"slow save", true, nil},
		{"slow fetch that fails", false, failure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, c, w, snap, handled, release := wantSlow(t, tt.slowSave, tt.fetchErr)
			arrived := c.Now()
			for range 10 {
				c.advance(fakeHeartbeat)
				if got := wantCollector(t, h, wantGitName); got.Silent {
					t.Fatalf("silent during the read: %+v", got)
				}
				if wantClosed(w) {
					t.Fatal("the Watch was closed during the read")
				}
			}
			release()
			fakeAwait(t, handled, "emit to return")
			end := c.Now()
			c.settle()

			got := wantCollector(t, h, wantGitName)
			if got.Silent || got.LastHeardAt.Before(arrived) {
				t.Errorf("after the read: %+v, want not silent, heard since %s", got, arrived)
			}
			// A snapshot that is returned is news; an error is not.
			if tt.fetchErr == nil && !tt.slowSave && !got.LastHeardAt.Equal(end) {
				t.Errorf("LastHeardAt = %s, want the snapshot's return %s", got.LastHeardAt, end)
			}
			if tt.fetchErr != nil && !got.LastHeardAt.Equal(arrived) {
				t.Errorf("LastHeardAt = %s, want the status's %s", got.LastHeardAt, arrived)
			}
			want := snap.Digest
			if tt.fetchErr != nil {
				want = ""
			}
			if d := h.source(t, "prod", "prod/t/a").Digest; d != want {
				t.Errorf("held digest = %q, want %q", d, want)
			}
			wantSilentExactlyAfter(t, h, c, wantGitName, wantSilence)
			if got := h.logs.named("collector silent"); len(got) != 1 {
				t.Errorf(`"collector silent" records = %v, want one`, got)
			}
		})
	}
}

func TestContractListChangeAbandonsALongFetch(t *testing.T) {
	h, c, w, _, handled, _ := wantSlow(t, false, nil)
	c.advance(10 * fakeHeartbeat)
	fakeWriteRegistrations(t, h.path, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	c.advance(2 * fakeReload)
	fakeAwait(t, handled, "the abandoned fetch to return")
	next := h.git.nextWatch(t)
	wantEventually(t, "the old Watch to close", func() bool { return wantClosed(w) })
	if len(next.sources) != 2 {
		t.Errorf("new list = %q, want both applications", next.ids())
	}
}

// Stopping during a fetch or while silent leaves nothing behind.
func TestContractStopIsQuiet(t *testing.T) {
	check := func(t *testing.T, h *testReadsHarness, c *wantClock) {
		t.Helper()
		h.stop(t)
		for len(h.git.watches) > 0 {
			<-h.git.watches
		}
		logged := len(fakeAllRecords(h.logs))
		c.advance(10 * fakeHeartbeat)
		h.git.noWatch(t)
		if got := fakeAllRecords(h.logs); len(got) != logged {
			t.Errorf("logged after the stop: %v", got[logged:])
		}
	}
	t.Run("during a fetch", func(t *testing.T) {
		h, c, _, _, handled, _ := wantSlow(t, false, nil)
		c.advance(2 * fakeHeartbeat)
		check(t, h, c)
		fakeAwait(t, handled, "emit to return")
		if got := append(h.logs.at(slog.LevelWarn), h.logs.at(slog.LevelError)...); len(got) != 0 {
			t.Errorf("a stopped fetch logged %v", got)
		}
	})
	t.Run("while waiting for silence", func(t *testing.T) {
		h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")))
		c.advance(2 * fakeHeartbeat)
		check(t, h, c)
		if got := h.logs.named("collector silent"); len(got) != 0 {
			t.Errorf("logged %v", got)
		}
	})
	t.Run("while silent", func(t *testing.T) {
		h, c := wantStart(t, testReadsProd(fakeApp("a", "prod")))
		c.advance(wantSilence)
		wantSilent(t, h, wantGitName)
		c.settle()
		check(t, h, c)
	})
}

// Neither silence nor the re-opened Watch starts an analysis, and an unchanged
// report afterwards starts none either.
func TestContractSilenceStartsNoAnalysis(t *testing.T) {
	h := testServiceSetup(t, testReadsProd(fakeApp("a", "prod")))
	snap := fakeSnapshot(t, "prod/t/a", "a")
	h.git.serve(snap)
	c := wantNewClock()
	svc := h.open(t, func(cfg *inputs.Config) { cfg.Clock, cfg.Now = c, c.Now })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		h.git.shutdown()
		if err := fakeAwait(t, done, "Run to return"); err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	})
	silent := func() bool {
		v, err := svc.View("prod")
		if err != nil || len(v.Collectors) != 1 {
			t.Fatalf("View = %+v, %v", v, err)
		}
		return v.Collectors[0].Silent
	}

	w := h.git.nextWatch(t)
	status := fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(snap.Digest, 1))
	beat := func(n int) {
		t.Helper()
		for range n {
			w.emit(t, status)
			c.advance(fakeHeartbeat)
		}
	}
	for i := 0; i < 100 && h.analyses.saved() == 0; i++ {
		beat(1)
	}
	beat(20)
	saved := h.analyses.saved()
	if saved == 0 {
		t.Fatal("no first analysis")
	}
	w.emit(t, status)

	c.advance(wantSilence)
	wantEventually(t, "silence", silent)
	c.advance(20 * fakeHeartbeat)
	wantEventually(t, "an open Watch", func() bool {
		for len(h.git.watches) > 0 {
			w = h.git.nextWatch(t)
		}
		return !wantClosed(w)
	})
	beat(20)
	if silent() {
		t.Error("still silent after reports")
	}
	fakeNever(t, make(chan struct{}), "signal")
	if got := h.analyses.saved(); got != saved {
		t.Errorf("analyses = %d, want still %d", got, saved)
	}
}
