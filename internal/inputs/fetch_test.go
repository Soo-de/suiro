package inputs_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

var testReadsKey = model.ReadKey{Source: "prod/t/a"}

// testReadsUnread opens and runs a harness with the one unread source prod/t/a.
func testReadsUnread(t *testing.T) (*testReadsHarness, *fakeWatch) {
	t.Helper()
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	return h, h.start(t)
}

// testReadsAnnounce is a connected status of prod/t/a announcing d.
func testReadsAnnounce(d model.Digest, minute int) model.SourceStatus {
	return fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(d, minute))
}

// testReadsFetches requires n GetSnapshot calls so far, each of prod/t/a's target.
func testReadsFetches(t *testing.T, h *testReadsHarness, n int) {
	t.Helper()
	got := h.git.getCalls()
	if len(got) != n {
		t.Fatalf("GetSnapshot called %d times (%v), want %d", len(got), got, n)
	}
	for _, k := range got {
		if k != testReadsKey {
			t.Errorf("GetSnapshot(%+v), want %+v", k, testReadsKey)
		}
	}
}

// testReadsKept requires that prod/t/a holds d, both in View and in the store.
func testReadsKept(t *testing.T, h *testReadsHarness, d model.Digest) {
	t.Helper()
	if got := h.source(t, "prod", "prod/t/a").Digest; got != d {
		t.Errorf("View Digest = %q, want %q", got, d)
	}
	if got := h.store.latest(t, testReadsKey); got != d {
		t.Errorf("stored digest = %q, want %q", got, d)
	}
}

func TestReadsFetchAccepts(t *testing.T) {
	h, w := testReadsUnread(t)
	snap := fakeSnapshot(t, "prod/t/a", "a")
	snap.Revision = "rev-123"
	h.git.serve(snap)
	var seen []model.Digest
	h.changed.hook = func(env string) {
		v, err := h.r.View(env)
		if err != nil || len(v.Sources) != 1 {
			t.Errorf("View(%q) inside Changed: %+v, %v", env, v, err)
			return
		}
		seen = append(seen, v.Sources[0].Digest)
	}

	w.emit(t, testReadsAnnounce(snap.Digest, 1))

	testReadsFetches(t, h, 1)
	testReadsKept(t, h, snap.Digest)
	h.wantProblems(t, "prod", "prod/t/a")
	saves := h.store.saveCalls()
	if len(saves) != 1 || saves[0].Key != testReadsKey || saves[0].Digest != snap.Digest || saves[0].Revision != "rev-123" {
		t.Errorf("SaveRead calls = %+v, want the fetched snapshot once", saves)
	}
	// Once for the first status, once for the accepted read.
	if got := h.changed.take(); !slices.Equal(got, []string{"prod", "prod"}) {
		t.Errorf("Changed(%q), want prod twice", got)
	}
	if len(seen) == 0 || seen[len(seen)-1] != snap.Digest {
		t.Errorf("the last Changed saw digests %q, want the new one", seen)
	}
	logs := h.logs.named("read accepted")
	if len(logs) != 1 || logs[0].level != slog.LevelInfo || logs[0].attrs["source"] != "prod/t/a" ||
		logs[0].attrs["digest"] != string(snap.Digest) || logs[0].attrs["revision"] != "rev-123" {
		t.Errorf(`"read accepted" records = %v`, logs)
	}

	// A newer digest under an unchanged status changes only the read.
	next := fakeSnapshot(t, "prod/t/a", "next")
	h.git.serve(next)
	w.emit(t, testReadsAnnounce(next.Digest, 2))
	testReadsFetches(t, h, 2)
	testReadsKept(t, h, next.Digest)
	if got := h.changed.take(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Changed(%q), want prod once", got)
	}

	w.emit(t, testReadsAnnounce(next.Digest, 3))
	testReadsFetches(t, h, 2)
}

func TestReadsFetchCloud(t *testing.T) {
	h := testReadsSetup(t, fakeLayers(t, testRegistrations([]string{"prod"}), "prod", fakeAWSLayer+fakeClusterLayer))
	h.open(t).run(t)
	w := h.cloud.nextWatch(t)
	for i, id := range []model.SourceID{"aws/prod", "cluster/prod"} {
		snap := fakeSnapshot(t, id, "x")
		h.cloud.serve(snap)
		w.emit(t, fakeStatus(id, model.SourceConnected, fakeTarget(snap.Digest, 1)))
		calls := h.cloud.getCalls()
		if len(calls) != i+1 || calls[i] != (model.ReadKey{Source: id}) {
			t.Fatalf("cloud GetSnapshot calls = %+v", calls)
		}
		if got := h.source(t, "prod", id).Digest; got != snap.Digest {
			t.Errorf("%s: Digest = %q, want %q", id, got, snap.Digest)
		}
		h.wantProblems(t, "prod", id)
	}
	if n := len(h.git.getCalls()); n != 0 {
		t.Errorf("git GetSnapshot called %d times", n)
	}
}

func TestReadsFetchOnlyTarget(t *testing.T) {
	t.Run("pull request reads change", func(t *testing.T) {
		h, w, held := testReadsHeld(t)
		other := fakeSnapshot(t, "prod/t/a", "pr").Digest
		w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(held.Digest, 1), fakePRRead(7, other, 1)))
		w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(held.Digest, 1), fakePRRead(7, other, 2), fakePRRead(8, other, 2)))
		w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, fakePRRead(9, other, 3), fakeTarget(held.Digest, 1)))
		testReadsFetches(t, h, 0)
	})
	t.Run("no target read", func(t *testing.T) {
		h, w := testReadsUnread(t)
		other := fakeSnapshot(t, "prod/t/a", "pr").Digest
		w.emit(t, fakeStatus("prod/t/a", model.SourceConnecting))
		w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, fakePRRead(7, other, 1)))
		testReadsFetches(t, h, 0)
		if n := len(h.store.saveCalls()); n != 0 {
			t.Errorf("SaveRead called %d times", n)
		}
		h.wantProblems(t, "prod", "prod/t/a", model.ReasonSourceUnread)
	})
	t.Run("target listed after a pull request", func(t *testing.T) {
		h, w := testReadsUnread(t)
		snap := fakeSnapshot(t, "prod/t/a", "a")
		pr := fakeSnapshot(t, "prod/t/a", "pr").Digest
		h.git.serve(snap)
		w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, fakePRRead(7, pr, 1), fakeTarget(snap.Digest, 1)))
		testReadsFetches(t, h, 1)
		testReadsKept(t, h, snap.Digest)
	})
}

func TestReadsFetchNewerThanAnnounced(t *testing.T) {
	h, w := testReadsUnread(t)
	d2 := fakeSnapshot(t, "prod/t/a", "two").Digest
	d3 := fakeSnapshot(t, "prod/t/a", "three")
	h.git.serve(d3)

	w.emit(t, testReadsAnnounce(d2, 1))
	testReadsKept(t, h, d3.Digest)
	h.wantProblems(t, "prod", "prod/t/a")
	w.emit(t, testReadsAnnounce(d3.Digest, 2))
	testReadsFetches(t, h, 1)
}

func TestReadsFetchHeldDigestIsSavedAgain(t *testing.T) {
	h, w, held := testReadsHeld(t)
	h.git.serve(held)
	w.emit(t, testReadsAnnounce(fakeSnapshot(t, "prod/t/a", "other").Digest, 1))
	testReadsFetches(t, h, 1)
	if saves := h.store.saveCalls(); len(saves) != 1 || saves[0].Digest != held.Digest {
		t.Errorf("SaveRead calls = %+v, want one of the held digest", saves)
	}
	testReadsKept(t, h, held.Digest)
}

func TestReadsVerifyWrongKey(t *testing.T) {
	tests := map[string]func(*model.Snapshot){
		"another source": func(s *model.Snapshot) { s.Key.Source = "prod/t/other" },
		"a pull request": func(s *model.Snapshot) { s.Key.PullRequest, s.PullRequest = 7, testPR() },
	}
	for name, spoil := range tests {
		t.Run(name, func(t *testing.T) {
			h, w, held := testReadsHeld(t)
			bad := fakeSnapshot(t, "prod/t/a", "new")
			spoil(&bad)
			h.git.serve(bad)
			status := testReadsAnnounce(bad.Digest, 1)

			w.emit(t, status)
			testReadsFetches(t, h, 1)
			testReadsKept(t, h, held.Digest)
			h.wantProblems(t, "prod", "prod/t/a")
			if n := len(h.store.saveCalls()); n != 0 {
				t.Errorf("SaveRead called %d times", n)
			}
			if len(h.logs.at(slog.LevelWarn)) == 0 {
				t.Errorf("no Warn for a snapshot of another key")
			}
			w.emit(t, status)
			testReadsFetches(t, h, 2)
		})
	}
}

// testReadsSpoiled is a snapshot Reads must reject, with the problem it
// raises. message is the whole Message, or its start when prefix is set.
type testReadsSpoiled struct {
	name    string
	spoil   func(*model.Snapshot)
	reason  model.ReasonCode
	message func(announced, real model.Digest) string
	prefix  bool
}

func testReadsRejections() []testReadsSpoiled {
	wrong := model.Digest("sha256:" + strings.Repeat("0", 64))
	version := func(announced, _ model.Digest) string {
		return fmt.Sprintf("snapshot %s has contract version %d; this build accepts %d",
			announced, model.ContractVersion+1, model.ContractVersion)
	}
	return []testReadsSpoiled{
		{
			name:   "contract version",
			spoil:  func(s *model.Snapshot) { s.ContractVersion = model.ContractVersion + 1 },
			reason: model.ReasonContractVersionUnknown, message: version,
		},
		{
			name:   "wrong digest",
			spoil:  func(s *model.Snapshot) { s.Digest = wrong },
			reason: model.ReasonDigestMismatch,
			message: func(announced, real model.Digest) string {
				return fmt.Sprintf("snapshot announced as %s hashes to %s", announced, real)
			},
		},
		{
			name: "unhashable body",
			spoil: func(s *model.Snapshot) {
				s.Objects = slices.Clone(s.Objects)
				s.Objects[0].Body = json.RawMessage("{")
			},
			reason: model.ReasonDigestMismatch, prefix: true,
			message: func(announced, _ model.Digest) string {
				return fmt.Sprintf("snapshot announced as %s cannot be hashed: ", announced)
			},
		},
		{
			name: "version and digest both wrong",
			spoil: func(s *model.Snapshot) {
				s.ContractVersion = model.ContractVersion + 1
				s.Digest = wrong
			},
			reason: model.ReasonContractVersionUnknown, message: version,
		},
	}
}

func TestReadsVerifyRejects(t *testing.T) {
	for _, tt := range testReadsRejections() {
		for _, held := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, held %t", tt.name, held), func(t *testing.T) {
				h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
				var before model.Digest
				if held {
					old := fakeSnapshot(t, "prod/t/a", "old")
					h.store.preload(t, old)
					before = old.Digest
				}
				w := h.start(t)
				bad := fakeSnapshot(t, "prod/t/a", "new")
				real := bad.Digest
				tt.spoil(&bad)
				h.git.serve(bad)
				w.emit(t, testReadsAnnounce(bad.Digest, 1))

				testReadsFetches(t, h, 1)
				testReadsKept(t, h, before)
				if n := len(h.store.saveCalls()); n != 0 {
					t.Errorf("SaveRead called %d times", n)
				}
				reasons := []model.ReasonCode{tt.reason}
				if !held {
					reasons = append(reasons, model.ReasonSourceUnread)
				}
				p := h.wantProblems(t, "prod", "prod/t/a", reasons...)[0]
				want := tt.message(bad.Digest, real)
				if tt.prefix && (!strings.HasPrefix(p.Message, want) || len(p.Message) == len(want)) {
					t.Errorf("Message = %q, want %q and the error", p.Message, want)
				}
				if !tt.prefix && p.Message != want {
					t.Errorf("Message = %q, want %q", p.Message, want)
				}
				// Once for the first status, once for the rejection.
				if got := h.changed.take(); !slices.Equal(got, []string{"prod", "prod"}) {
					t.Errorf("Changed(%q), want prod twice", got)
				}
				if got := h.logs.named("read rejected"); len(got) != 1 || got[0].level != slog.LevelWarn {
					t.Errorf(`"read rejected" records = %v, want one Warn`, got)
				}
			})
		}
	}
}

func TestReadsVerifyAfterRejection(t *testing.T) {
	h, w, held := testReadsHeld(t)
	bad := fakeSnapshot(t, "prod/t/a", "bad")
	bad.ContractVersion = model.ContractVersion + 1
	h.git.serve(bad)
	// The announced digest differs from the one the collector then returns.
	announced := fakeSnapshot(t, "prod/t/a", "announced").Digest

	w.emit(t, testReadsAnnounce(announced, 1))
	testReadsFetches(t, h, 1)
	h.changed.take()

	w.emit(t, testReadsAnnounce(announced, 1))
	zoned := testReadsAnnounce(announced, 1)
	zoned.Reads[0].CompletedAt = zoned.Reads[0].CompletedAt.In(time.FixedZone("x", 3600))
	w.emit(t, zoned)
	testReadsFetches(t, h, 1)
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q) on repeated heartbeats", got)
	}
	h.wantProblems(t, "prod", "prod/t/a", model.ReasonContractVersionUnknown)

	// A changed State is no reason to fetch, and the problem stays.
	w.emit(t, fakeStatus("prod/t/a", model.SourceReadError, fakeTarget(announced, 1)))
	testReadsFetches(t, h, 1)
	h.wantProblems(t, "prod", "prod/t/a", model.ReasonContractVersionUnknown, model.ReasonSourceStale)

	// A later read of the same digest is fetched again; its rejection
	// replaces the earlier one.
	other := fakeSnapshot(t, "prod/t/a", "other")
	other.Digest = announced
	h.git.serve(other)
	w.emit(t, testReadsAnnounce(announced, 2))
	testReadsFetches(t, h, 2)
	h.wantProblems(t, "prod", "prod/t/a", model.ReasonDigestMismatch)
	testReadsKept(t, h, held.Digest)

	// A fetch that fails, or answers for another key, leaves the problem.
	next := fakeSnapshot(t, "prod/t/a", "next")
	h.git.fail(errors.New("unavailable"))
	w.emit(t, testReadsAnnounce(next.Digest, 3))
	h.wantProblems(t, "prod", "prod/t/a", model.ReasonDigestMismatch)

	h.git.serve(next)
	w.emit(t, testReadsAnnounce(next.Digest, 3))
	testReadsFetches(t, h, 4)
	testReadsKept(t, h, next.Digest)
	h.wantProblems(t, "prod", "prod/t/a")
}

func TestReadsFetchErrors(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		level slog.Level
	}{
		{"no complete read", fmt.Errorf("wrapped: %w", rpc.ErrNoCompleteRead), slog.LevelDebug},
		{"unknown source", fmt.Errorf("wrapped: %w", rpc.ErrUnknownSource), slog.LevelDebug},
		{"other", errors.New("unavailable"), slog.LevelWarn},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, w := testReadsUnread(t)
			h.git.fail(tt.err)
			snap := fakeSnapshot(t, "prod/t/a", "a")
			status := testReadsAnnounce(snap.Digest, 1)
			w.emit(t, status)

			testReadsFetches(t, h, 1)
			testReadsKept(t, h, "")
			h.wantProblems(t, "prod", "prod/t/a", model.ReasonSourceUnread)
			if n := len(h.store.saveCalls()); n != 0 {
				t.Errorf("SaveRead called %d times", n)
			}
			if got := h.changed.take(); !slices.Equal(got, []string{"prod"}) {
				t.Errorf("Changed(%q), want only the first status's", got)
			}
			if len(h.logs.at(tt.level)) == 0 {
				t.Errorf("nothing logged at %s", tt.level)
			}
			failed := h.logs.named("snapshot fetch failed")
			if tt.level == slog.LevelWarn && (len(failed) != 1 || failed[0].level != slog.LevelWarn) {
				t.Errorf(`"snapshot fetch failed" records = %v, want one Warn`, failed)
			}
			if tt.level == slog.LevelDebug && len(h.logs.at(slog.LevelWarn)) != 0 {
				t.Errorf("an expected answer logged %v", h.logs.at(slog.LevelWarn))
			}

			// Time alone retries nothing.
			for range 3 {
				h.clock.next(t, fakeReload).fire()
			}
			h.clock.next(t, fakeReload)
			testReadsFetches(t, h, 1)

			h.git.serve(snap)
			w.emit(t, status)
			testReadsFetches(t, h, 2)
			testReadsKept(t, h, snap.Digest)
		})
	}
}

func TestReadsFetchSaveFails(t *testing.T) {
	h, w, held := testReadsHeld(t)
	snap := fakeSnapshot(t, "prod/t/a", "new", model.Problem{Reason: "future-code", Subject: "x"})
	h.git.serve(snap)
	h.store.setSaveErr(errors.New("database down"))
	status := testReadsAnnounce(snap.Digest, 1)

	w.emit(t, status)
	testReadsFetches(t, h, 1)
	testReadsKept(t, h, held.Digest)
	h.wantProblems(t, "prod", "prod/t/a")
	if got := h.changed.take(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Changed(%q), want only the first status's", got)
	}
	if got := h.logs.named("saving a read failed"); len(got) != 1 || got[0].level != slog.LevelError {
		t.Errorf(`"saving a read failed" records = %v, want one Error`, got)
	}

	h.store.setSaveErr(nil)
	w.emit(t, status)
	testReadsFetches(t, h, 2)
	testReadsKept(t, h, snap.Digest)
	h.wantProblems(t, "prod", "prod/t/a", model.ReasonCodeUnknown)
}

func TestReadsFetchUnknownReasonCode(t *testing.T) {
	h, w := testReadsUnread(t)
	with := fakeSnapshot(t, "prod/t/a", "a", model.Problem{Reason: "future-code", Subject: "x"})
	h.git.serve(with)
	w.emit(t, testReadsAnnounce(with.Digest, 1))
	p := h.wantProblems(t, "prod", "prod/t/a", model.ReasonCodeUnknown)
	if want := `reason code "future-code" is not known to this build`; p[0].Message != want {
		t.Errorf("Message = %q, want %q", p[0].Message, want)
	}

	without := fakeSnapshot(t, "prod/t/a", "a", model.Problem{Reason: model.ReasonKindUnrecognized, Subject: "k"})
	h.git.serve(without)
	w.emit(t, testReadsAnnounce(without.Digest, 2))
	testReadsKept(t, h, without.Digest)
	h.wantProblems(t, "prod", "prod/t/a")
}
