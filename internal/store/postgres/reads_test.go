package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

const testPGBody = `{"apiVersion":"v1","kind":"Namespace"}`

// testPGReadTime is a time in whole microseconds, which the store keeps as is.
func testPGReadTime(minutes int) time.Time {
	return time.Date(2030, 5, 6, 7, minutes, 9, 123456000, time.UTC)
}

// testPGReadOf builds a read of key with one object holding body.
func testPGReadOf(t *testing.T, key model.ReadKey, revision, body string, minutes int) model.Snapshot {
	t.Helper()
	s := model.Snapshot{
		Key:             key,
		Revision:        revision,
		ContractVersion: model.ContractVersion,
		ReadStartedAt:   testPGReadTime(minutes).Add(-time.Second),
		ReadFinishedAt:  testPGReadTime(minutes),
		Objects: []model.Object{{
			Kind:   model.KindNamespace,
			Key:    model.NewObjectKey(model.KindNamespace, "", "shop"),
			Origin: model.Origin{Source: key.Source, File: "ns.yaml", Line: 1},
			Body:   json.RawMessage(body),
		}},
		Problems: []model.Problem{{
			Reason: model.ReasonRenderFailed, Subject: string(key.Source), Message: "failed",
			Origin: &model.Origin{Source: key.Source, File: "kustomization.yaml"},
		}},
	}
	if key.PullRequest != 0 {
		s.PullRequest = &model.PullRequest{
			RepoURL: "https://github.com/example/shop", Number: key.PullRequest,
			HeadSHA: "head", MergeSHA: revision, TargetBranch: "main",
		}
	}
	d, err := model.ComputeDigest(s)
	if err != nil {
		t.Fatalf("ComputeDigest: %v", err)
	}
	s.Digest = d
	return s
}

func testPGSaveReads(t *testing.T, s *Store, snapshots ...model.Snapshot) {
	t.Helper()
	for _, snap := range snapshots {
		if err := s.SaveRead(t.Context(), snap); err != nil {
			t.Fatalf("SaveRead(%+v, revision %q): %v", snap.Key, snap.Revision, err)
		}
	}
}

func testPGRecords(t *testing.T, s *Store) []store.ReadRecord {
	t.Helper()
	records, err := s.LatestReads(t.Context())
	if err != nil {
		t.Fatalf("LatestReads: %v", err)
	}
	return records
}

func testPGRecord(t *testing.T, s *Store) store.ReadRecord {
	t.Helper()
	records := testPGRecords(t, s)
	if len(records) != 1 {
		t.Fatalf("%d records, want 1: %+v", len(records), records)
	}
	return records[0]
}

func testPGSnapshot(t *testing.T, s *Store, key model.ReadKey, d model.Digest) model.Snapshot {
	t.Helper()
	got, err := s.Snapshot(t.Context(), key, d)
	if err != nil {
		t.Fatalf("Snapshot(%+v, %s): %v", key, d, err)
	}
	return got
}

// testPGWantRead checks a returned snapshot against the saved one. Bodies are
// compared as JSON values, since a store may re-encode them.
func testPGWantRead(t *testing.T, got, want model.Snapshot) {
	t.Helper()
	if !got.ReadStartedAt.Equal(want.ReadStartedAt) || !got.ReadFinishedAt.Equal(want.ReadFinishedAt) {
		t.Errorf("read times = %v to %v, want %v to %v",
			got.ReadStartedAt, got.ReadFinishedAt, want.ReadStartedAt, want.ReadFinishedAt)
	}
	if got.Key != want.Key || got.Revision != want.Revision || got.Digest != want.Digest {
		t.Errorf("snapshot of %+v rev %q %s, want %+v rev %q %s",
			got.Key, got.Revision, got.Digest, want.Key, want.Revision, want.Digest)
	}
	if !reflect.DeepEqual(got.PullRequest, want.PullRequest) {
		t.Errorf("pull request = %+v, want %+v", got.PullRequest, want.PullRequest)
	}
	if got.ContractVersion != want.ContractVersion {
		t.Errorf("contract version = %d, want %d", got.ContractVersion, want.ContractVersion)
	}
	testPGWantSame(t, "problems", got.Problems, want.Problems)
	if len(got.Objects) != len(want.Objects) {
		t.Fatalf("%d objects, want %d", len(got.Objects), len(want.Objects))
	}
	for i, w := range want.Objects {
		g := got.Objects[i]
		if g.Kind != w.Kind || g.Key != w.Key || g.Origin != w.Origin {
			t.Errorf("object %d = %s %s %+v, want %s %s %+v", i, g.Kind, g.Key, g.Origin, w.Kind, w.Key, w.Origin)
		}
		if !reflect.DeepEqual(testPGValue(t, g.Body), testPGValue(t, w.Body)) {
			t.Errorf("object %d body = %s, want %s", i, g.Body, w.Body)
		}
	}
}

func testPGValue(t *testing.T, data json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Errorf("body %q: %v", data, err)
	}
	return v
}

// testPGWantReadRows checks how many reads and bodies the schema holds.
func testPGWantReadRows(t *testing.T, url string, reads, bodies int) {
	t.Helper()
	var r, b int
	err := pgtest.Conn(t, url).QueryRow(t.Context(),
		`SELECT (SELECT count(*) FROM reads), (SELECT count(*) FROM read_bodies)`).Scan(&r, &b)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if r != reads || b != bodies {
		t.Errorf("rows of reads, read_bodies = %d, %d; want %d, %d", r, b, reads, bodies)
	}
}

func TestReadsDoneContext(t *testing.T) {
	s, url := testOpen(t)
	saved := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev-1", testPGBody, 1)
	other := testPGReadOf(t, model.ReadKey{Source: "shop/b"}, "rev-b", `{"kind":"Other"}`, 2)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wantCanceled := func(call string, err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error = %v, want context.Canceled", call, err)
		}
		if errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: error = %v, must not be ErrNotFound", call, err)
		}
	}

	// On an empty store first, where a lookup would find nothing.
	_, err := s.LatestReads(ctx)
	wantCanceled("LatestReads of an empty store", err)
	_, err = s.Snapshot(ctx, saved.Key, saved.Digest)
	wantCanceled("Snapshot on an empty store", err)

	testPGSaveReads(t, s, saved)
	before := testPGRecords(t, s)

	wantCanceled("SaveRead of a new key and body", s.SaveRead(ctx, other))
	again := saved
	again.ReadFinishedAt = testPGReadTime(3)
	wantCanceled("SaveRead of an unchanged digest", s.SaveRead(ctx, again))
	_, err = s.LatestReads(ctx)
	wantCanceled("LatestReads", err)
	_, err = s.Snapshot(ctx, saved.Key, saved.Digest)
	wantCanceled("Snapshot", err)
	_, err = s.Snapshot(ctx, other.Key, other.Digest)
	wantCanceled("Snapshot of a miss", err)

	testPGWantSame(t, "records after cancelled saves", testPGRecords(t, s), before)
	testPGWantReadRows(t, url, 1, 1)
}

func TestReadsTimesInUTCToTheMicrosecond(t *testing.T) {
	zone := time.FixedZone("UTC+3", 3*60*60)
	started := time.Date(2030, 5, 6, 10, 0, 1, 111111999, zone)
	finished := time.Date(2030, 5, 6, 10, 0, 2, 222222501, zone)
	wantStarted := time.Date(2030, 5, 6, 7, 0, 1, 111111000, time.UTC)
	wantFinished := time.Date(2030, 5, 6, 7, 0, 2, 222222000, time.UTC)

	wantTime := func(t *testing.T, what string, got, want time.Time) {
		t.Helper()
		if !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("%s = %v (%v), want %v in UTC", what, got, got.Location(), want)
		}
	}

	for _, c := range []struct {
		name        string
		started     time.Time
		wantStarted time.Time
	}{
		{"both set", started, wantStarted},
		{"zero start", time.Time{}, time.Time{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := testOpen(t)
			snap := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", testPGBody, 1)
			snap.ReadStartedAt, snap.ReadFinishedAt = c.started, finished
			testPGSaveReads(t, s, snap)

			got := testPGSnapshot(t, s, snap.Key, snap.Digest)
			wantTime(t, "ReadFinishedAt", got.ReadFinishedAt, wantFinished)
			if c.wantStarted.IsZero() {
				if !got.ReadStartedAt.IsZero() {
					t.Errorf("ReadStartedAt = %v, want zero", got.ReadStartedAt)
				}
			} else {
				wantTime(t, "ReadStartedAt", got.ReadStartedAt, c.wantStarted)
			}

			r := testPGRecord(t, s)
			wantTime(t, "LastCompleteReadAt", r.LastCompleteReadAt, wantFinished)
			// store.ReadRecord.ReadAt of a first read is its finish time, as
			// memory's tests pin it.
			wantTime(t, "ReadAt", r.ReadAt, wantFinished)
		})
	}
}

// testPGFirstBody and testPGSecondBody are one JSON value written with two key orders, so they
// share a digest and show which one was kept.
const testPGFirstBody, testPGSecondBody = `{"a":1,"b":2}`, `{"b":2,"a":1}`

// testPGKeyOrder returns the object's keys in the order body writes them.
func testPGKeyOrder(t *testing.T, body json.RawMessage) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(body))
	var keys []string
	if _, err := dec.Token(); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			t.Fatalf("body %q: %v", body, err)
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			t.Fatalf("body %q: %v", body, err)
		}
		keys = append(keys, key.(string))
	}
	return keys
}

func testPGWantKeyOrder(t *testing.T, s *Store, key model.ReadKey, d model.Digest, want []string) {
	t.Helper()
	got := testPGSnapshot(t, s, key, d)
	if len(got.Objects) != 1 {
		t.Fatalf("%d objects, want 1", len(got.Objects))
	}
	if order := testPGKeyOrder(t, got.Objects[0].Body); !slices.Equal(order, want) {
		t.Errorf("body of %+v = %s, want the keys in order %v", key, got.Objects[0].Body, want)
	}
}

func TestReadsBodyStoredOncePerDigest(t *testing.T) {
	// Both ways round, so that a store that sorts keys cannot pass.
	for _, c := range []struct {
		name          string
		first, second string
		want          []string
	}{
		{"a first", testPGFirstBody, testPGSecondBody, []string{"a", "b"}},
		{"b first", testPGSecondBody, testPGFirstBody, []string{"b", "a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, url := testOpen(t)
			first := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev-a", c.first, 1)
			second := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev-b", c.second, 2)
			if first.Digest != second.Digest {
				t.Fatalf("fixture digests differ: %s and %s", first.Digest, second.Digest)
			}
			// The same objects and problems, read for another key.
			second.Key.Source = "shop/b"
			testPGSaveReads(t, s, first, second)

			testPGWantReadRows(t, url, 2, 1)
			testPGWantKeyOrder(t, s, second.Key, second.Digest, c.want)
			got := testPGSnapshot(t, s, second.Key, second.Digest)
			if got.Revision != "rev-b" || got.Key != second.Key || !got.ReadFinishedAt.Equal(second.ReadFinishedAt) {
				t.Errorf("snapshot = %+v, want the second key's own read", got)
			}
		})
	}
}

func TestReadsUnchangedDigestMovesOnlyLastComplete(t *testing.T) {
	s, url := testOpen(t)
	key := model.ReadKey{Source: "shop/a"}
	first := testPGReadOf(t, key, "rev-1", testPGFirstBody, 10)
	testPGSaveReads(t, s, first)

	want := func(lastComplete time.Time) {
		t.Helper()
		r := testPGRecord(t, s)
		if !r.ReadAt.Equal(testPGReadTime(10)) || !r.LastCompleteReadAt.Equal(lastComplete) {
			t.Errorf("ReadAt = %v, LastCompleteReadAt = %v; want %v, %v",
				r.ReadAt, r.LastCompleteReadAt, testPGReadTime(10), lastComplete)
		}
		if r.Revision != "rev-1" || r.ContractVersion != model.ContractVersion {
			t.Errorf("record = %+v, want revision rev-1 of contract %d", r, model.ContractVersion)
		}
		testPGWantRead(t, testPGSnapshot(t, s, key, first.Digest), first)
		testPGWantKeyOrder(t, s, key, first.Digest, []string{"a", "b"})
		testPGWantReadRows(t, url, 1, 1)
	}
	want(testPGReadTime(10))

	later := testPGReadOf(t, key, "rev-2", testPGSecondBody, 20)
	testPGSaveReads(t, s, later)
	want(testPGReadTime(20))

	// Set, not max: an earlier finish time replaces a later one.
	testPGSaveReads(t, s, testPGReadOf(t, key, "rev-0", testPGSecondBody, 5))
	want(testPGReadTime(5))

	// The same digest of another contract version is a new read over the one body.
	other := testPGReadOf(t, key, "rev-3", testPGSecondBody, 30)
	other.ContractVersion = 99
	testPGSaveReads(t, s, other)
	again := testPGReadOf(t, key, "rev-4", testPGSecondBody, 40)
	again.ContractVersion = 99
	testPGSaveReads(t, s, again)
	r := testPGRecord(t, s)
	if r.Revision != "rev-3" || r.ContractVersion != 99 || r.Digest != first.Digest ||
		!r.ReadAt.Equal(testPGReadTime(30)) || !r.LastCompleteReadAt.Equal(testPGReadTime(40)) {
		t.Errorf("latest = %+v, want rev-3 of contract 99, read at 30 and last complete at 40", r)
	}
	got := testPGSnapshot(t, s, key, first.Digest)
	if got.Revision != "rev-3" || got.ContractVersion != 99 {
		t.Errorf("snapshot = rev %q of contract %d, want rev-3 of 99", got.Revision, got.ContractVersion)
	}
	testPGWantKeyOrder(t, s, key, first.Digest, []string{"a", "b"})
	testPGWantReadRows(t, url, 2, 1)
}

func TestReadsSaveRepairsTheBody(t *testing.T) {
	for name, damage := range map[string]string{
		"damaged": `UPDATE read_bodies SET body = '[]'`,
		"emptied": `UPDATE read_bodies SET body = ''`,
		"deleted": `DELETE FROM read_bodies`,
	} {
		for saver, source := range map[string]model.SourceID{"the same key": "shop/a", "another key": "shop/b"} {
			t.Run(name+", saved by "+saver, func(t *testing.T) {
				s, url := testOpen(t)
				first := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", testPGBody, 1)
				testPGSaveReads(t, s, first)
				packetsExec(t, pgtest.Conn(t, url), damage)

				again := first
				again.Key.Source = source
				testPGSaveReads(t, s, again)

				testPGWantRead(t, testPGSnapshot(t, s, first.Key, first.Digest), first)
				testPGWantRead(t, testPGSnapshot(t, s, again.Key, again.Digest), again)
				reads := 1
				if again.Key != first.Key {
					reads = 2
				}
				testPGWantReadRows(t, url, reads, 1)
			})
		}
	}
}

// A digest that comes back after another one adds a read, over the body its
// first read left.
func TestReadsSaveRepairsTheBodyOfAnEarlierRead(t *testing.T) {
	s, url := testOpen(t)
	key := model.ReadKey{Source: "shop/a"}
	a := testPGReadOf(t, key, "rev-a", testPGBody, 1)
	b := testPGReadOf(t, key, "rev-b", `{"kind":"Other"}`, 2)
	testPGSaveReads(t, s, a, b)
	if _, err := pgtest.Conn(t, url).Exec(t.Context(), `UPDATE read_bodies SET body = '[]' WHERE digest = $1`,
		[]byte(a.Digest)); err != nil {
		t.Fatalf("damage the body: %v", err)
	}

	testPGSaveReads(t, s, a)
	testPGWantRead(t, testPGSnapshot(t, s, key, a.Digest), a)
}

func TestReadsLatestInByteOrder(t *testing.T) {
	s, _ := testOpen(t)
	if got := testPGRecords(t, s); len(got) != 0 {
		t.Errorf("LatestReads of a new store = %+v, want none", got)
	}
	// Byte order: '-' < '/' < '_', and 'B' < 'a'.
	var want []model.ReadKey
	for _, source := range []model.SourceID{"shop-x", "shop/B", "shop/a", "shop_x"} {
		for _, number := range []int{0, 2, 10} {
			want = append(want, model.ReadKey{Source: source, PullRequest: number})
		}
	}
	for i := range want {
		// 5 is coprime with 12, so this visits every key out of order.
		testPGSaveReads(t, s, testPGReadOf(t, want[(i*5+3)%len(want)], "rev", testPGBody, i))
	}
	var got []model.ReadKey
	for _, r := range testPGRecords(t, s) {
		got = append(got, r.Key)
	}
	if !slices.Equal(got, want) {
		t.Errorf("keys = %+v, want %+v", got, want)
	}
}

func TestReadsLatestMeansLastSaved(t *testing.T) {
	s, _ := testOpen(t)
	key := model.ReadKey{Source: "shop/a"}
	later := testPGReadOf(t, key, "rev-later", testPGBody, 30)
	earlier := testPGReadOf(t, key, "rev-earlier", `{"kind":"Other"}`, 10)
	testPGSaveReads(t, s, later, earlier)

	r := testPGRecord(t, s)
	if r.Revision != "rev-earlier" || r.Digest != earlier.Digest || !r.ReadAt.Equal(testPGReadTime(10)) {
		t.Errorf("latest = %+v, want the last saved read", r)
	}
	testPGWantRead(t, testPGSnapshot(t, s, key, later.Digest), later)
	testPGWantRead(t, testPGSnapshot(t, s, key, earlier.Digest), earlier)

	// A digest saved again after another one is a new read, and the newest of
	// its digest.
	back := testPGReadOf(t, key, "rev-back", testPGBody, 5)
	testPGSaveReads(t, s, back)
	if r := testPGRecord(t, s); r.Revision != "rev-back" {
		t.Errorf("latest = %+v, want rev-back", r)
	}
	testPGWantRead(t, testPGSnapshot(t, s, key, back.Digest), back)
}

func TestReadsKeptAsGiven(t *testing.T) {
	s, _ := testOpen(t)
	snap := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", testPGBody, 1)
	snap.ContractVersion = 99
	snap.Digest = "not-a-digest"
	testPGSaveReads(t, s, snap)

	testPGWantRead(t, testPGSnapshot(t, s, snap.Key, snap.Digest), snap)
	if r := testPGRecord(t, s); r.ContractVersion != 99 || r.Digest != snap.Digest {
		t.Errorf("record = %+v, want contract 99 and digest %q", r, snap.Digest)
	}
}

// The version stored is the read's own, not this build's; the same digest under
// another version is a read of its own, and the newest of its digest.
func TestReadsSnapshotKeepsContractVersion(t *testing.T) {
	s, _ := testOpen(t)
	key := model.ReadKey{Source: "shop/a"}
	older := testPGReadOf(t, key, "rev-1", testPGBody, 1)
	older.ContractVersion = 99
	testPGSaveReads(t, s, older)
	testPGWantRead(t, testPGSnapshot(t, s, key, older.Digest), older)

	// An unchanged digest, read under this build's version.
	current := testPGReadOf(t, key, "rev-2", testPGBody, 2)
	testPGSaveReads(t, s, current)
	testPGWantRead(t, testPGSnapshot(t, s, key, older.Digest), current)

	newer := testPGReadOf(t, key, "rev-3", `{"kind":"Other"}`, 3)
	testPGSaveReads(t, s, newer)
	testPGWantRead(t, testPGSnapshot(t, s, key, older.Digest), current)
	testPGWantRead(t, testPGSnapshot(t, s, key, newer.Digest), newer)
}

func TestReadsInvalidBodyStoresNothing(t *testing.T) {
	s, url := testOpen(t)
	for name, body := range map[string]string{
		"truncated": `{"kind":`,
		"not JSON":  `kind: Namespace`,
		"two":       `{} {}`,
	} {
		snap := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", testPGBody, 1)
		snap.Objects[0].Body = json.RawMessage(body)
		err := s.SaveRead(t.Context(), snap)
		if err == nil {
			t.Errorf("%s: SaveRead of body %q: no error", name, body)
		}
		if errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: error = %v, must not be ErrNotFound", name, err)
		}
	}
	if got := testPGRecords(t, s); len(got) != 0 {
		t.Errorf("LatestReads = %+v, want none", got)
	}
	testPGWantReadRows(t, url, 0, 0)
}

func TestReadsBodyAsJSONValue(t *testing.T) {
	s, _ := testOpen(t)
	const body = "{ \"b\": \"<a & b>\",\n\t\"a\": 1.0 }"
	snap := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", body, 1)
	testPGSaveReads(t, s, snap)

	got := testPGSnapshot(t, s, snap.Key, snap.Digest)
	testPGWantRead(t, got, snap)
	if d, err := model.ComputeDigest(got); err != nil || d != snap.Digest {
		t.Errorf("ComputeDigest of the result = %s, %v; want %s", d, err, snap.Digest)
	}
}

func TestReadsShareNoMemory(t *testing.T) {
	s, _ := testOpen(t)
	key := model.ReadKey{Source: "shop/a", PullRequest: 7}
	build := func() model.Snapshot { return testPGReadOf(t, key, "rev", testPGBody, 1) }
	want := build()
	scribble := func(snap model.Snapshot) {
		snap.Objects[0].Body[2] = 'X'
		snap.Objects[0].Origin.File = "changed"
		snap.Problems[0].Message = "changed"
		snap.Problems[0].Origin.File = "changed"
		snap.PullRequest.HeadSHA = "changed"
	}

	saved := build()
	testPGSaveReads(t, s, saved)
	scribble(saved)
	got := testPGSnapshot(t, s, key, want.Digest)
	testPGWantRead(t, got, want)
	scribble(got)
	testPGWantRead(t, testPGSnapshot(t, s, key, want.Digest), want)

	testPGRecord(t, s).PullRequest.HeadSHA = "changed"
	if got := testPGRecord(t, s).PullRequest; !reflect.DeepEqual(got, want.PullRequest) {
		t.Errorf("record pull request = %+v, want %+v", got, want.PullRequest)
	}
	testPGWantRead(t, testPGSnapshot(t, s, key, want.Digest), want)
}

func TestReadsConcurrent(t *testing.T) {
	s, _ := testOpen(t)
	const workers, rounds = 4, 15
	sharedKey := model.ReadKey{Source: "shop/shared"}
	first := testPGReadOf(t, sharedKey, "rev-first", testPGBody, 0)
	testPGSaveReads(t, s, first)

	// own[i] and shared[i] are the reads worker i saves, each of its own
	// digest, so that every save writes a row and a body.
	var own, shared [workers][rounds]model.Snapshot
	saved := map[model.ReadKey]map[model.Digest]bool{sharedKey: {first.Digest: true}}
	for i := range workers {
		key := model.ReadKey{Source: "shop/own", PullRequest: i + 1}
		saved[key] = map[model.Digest]bool{}
		for j := range rounds {
			n := strconv.Itoa(i) + `,"round":` + strconv.Itoa(j)
			own[i][j] = testPGReadOf(t, key, "rev", `{"own":`+n+`}`, j)
			shared[i][j] = testPGReadOf(t, sharedKey, "rev", `{"shared":`+n+`}`, j)
			saved[key][own[i][j].Digest] = true
			saved[sharedKey][shared[i][j].Digest] = true
		}
	}

	ctx := t.Context()
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			for j := range rounds {
				for _, snap := range []model.Snapshot{own[i][j], shared[i][j]} {
					if err := s.SaveRead(ctx, snap); err != nil {
						t.Errorf("SaveRead: %v", err)
						return
					}
					if _, err := s.Snapshot(ctx, snap.Key, snap.Digest); err != nil {
						t.Errorf("Snapshot: %v", err)
					}
				}
				if _, err := s.LatestReads(ctx); err != nil {
					t.Errorf("LatestReads: %v", err)
				}
			}
		})
	}
	wg.Wait()

	records := testPGRecords(t, s)
	if len(records) != workers+1 {
		t.Fatalf("%d records, want %d", len(records), workers+1)
	}
	for _, r := range records {
		if !saved[r.Key][r.Digest] {
			t.Errorf("latest of %+v has digest %s, which was never saved for it", r.Key, r.Digest)
		}
	}
}

func TestReadsSameNewDigestFromTwoStores(t *testing.T) {
	first, url := testOpen(t)
	second := testPGOpenClock(t, url, time.Now)
	stores := []*Store{first, second}
	conn := pgtest.Conn(t, url)

	// Several keys, each a new chance for the two saves to overlap.
	const keys = 25
	ctx := t.Context()
	for i := range keys {
		key := model.ReadKey{Source: "shop/a", PullRequest: i + 1}
		snap := testPGReadOf(t, key, "rev", `{"n":`+strconv.Itoa(i)+`}`, i)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, s := range stores {
			wg.Go(func() {
				<-start
				if err := s.SaveRead(ctx, snap); err != nil {
					t.Errorf("SaveRead: %v", err)
				}
			})
		}
		close(start)
		wg.Wait()

		var rows int
		err := conn.QueryRow(ctx, `SELECT count(*) FROM reads WHERE source = $1 AND pull_request = $2`,
			string(key.Source), key.PullRequest).Scan(&rows)
		if err != nil {
			t.Fatalf("count: %v", err)
		}
		if rows != 1 {
			t.Fatalf("%d read rows of %+v, want 1", rows, key)
		}
	}
	testPGWantReadRows(t, url, keys, keys)
}

func TestReadsReopened(t *testing.T) {
	s, url := testOpen(t)
	target := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev-1", testPGBody, 1)
	changed := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev-2", `{"kind":"Other"}`, 2)
	pull := testPGReadOf(t, model.ReadKey{Source: "shop/a", PullRequest: 7}, "rev-pull", testPGBody, 3)
	testPGSaveReads(t, s, target, changed, pull)
	before := testPGRecords(t, s)
	s.Close()

	again := testPGOpenClock(t, url, time.Now)
	after := testPGRecords(t, again)
	if !reflect.DeepEqual(after, before) {
		t.Errorf("records after reopening = %+v, want %+v", after, before)
	}
	for _, want := range []model.Snapshot{target, changed, pull} {
		testPGWantRead(t, testPGSnapshot(t, again, want.Key, want.Digest), want)
	}
}

func TestReadsBytesNULRoundTrips(t *testing.T) {
	for _, c := range []struct {
		name     string
		key      model.ReadKey
		revision string
		digest   model.Digest // "" keeps the computed one
	}{
		{name: "source", key: model.ReadKey{Source: "shop/\x00a"}, revision: "rev"},
		{name: "source of a pull request", key: model.ReadKey{Source: "shop/a\x00", PullRequest: 7}, revision: "rev"},
		{name: "revision", key: model.ReadKey{Source: "shop/a"}, revision: "\x00rev\x00"},
		{name: "digest", key: model.ReadKey{Source: "shop/a"}, revision: "rev", digest: "sha256:\x00tail"},
		{name: "all", key: model.ReadKey{Source: "\x00"}, revision: "\x00", digest: "\x00"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, url := testOpen(t)
			snap := testPGReadOf(t, c.key, c.revision, testPGBody, 1)
			if c.digest != "" {
				snap.Digest = c.digest
			}
			testPGSaveReads(t, s, snap)

			testPGWantRead(t, testPGSnapshot(t, s, snap.Key, snap.Digest), snap)
			r := testPGRecord(t, s)
			if r.Key != snap.Key || r.Revision != snap.Revision || r.Digest != snap.Digest {
				t.Errorf("record = %q rev %q %q, want %q rev %q %q",
					r.Key.Source, r.Revision, r.Digest, snap.Key.Source, snap.Revision, snap.Digest)
			}
			if !reflect.DeepEqual(r.PullRequest, snap.PullRequest) {
				t.Errorf("record pull request = %+v, want %+v", r.PullRequest, snap.PullRequest)
			}

			// The same digest again is recognized as unchanged.
			again := snap
			again.ReadFinishedAt = testPGReadTime(2)
			testPGSaveReads(t, s, again)
			r = testPGRecord(t, s)
			if !r.ReadAt.Equal(testPGReadTime(1)) || !r.LastCompleteReadAt.Equal(testPGReadTime(2)) {
				t.Errorf("ReadAt = %v, LastCompleteReadAt = %v; want %v, %v",
					r.ReadAt, r.LastCompleteReadAt, testPGReadTime(1), testPGReadTime(2))
			}
			testPGWantReadRows(t, url, 1, 1)
		})
	}
}

// Keys and digests compare byte by byte, whatever the bytes: no two of these are one key or body,
// and LatestReads lists them in Go's string order.
func TestReadsBytesKeysStayApart(t *testing.T) {
	s, url := testOpen(t)
	// In byte order. `\x41` and `a\000` are literal backslashes, not escapes.
	sources := []model.SourceID{
		"A", `\x41`, "a", "a\x00", "a\x00b", "a\x01", `a\000`, "a�", "a\xfe", "a\xff",
	}
	saved := make([]model.Snapshot, len(sources))
	for i, source := range sources {
		saved[i] = testPGReadOf(t, model.ReadKey{Source: source}, "rev-"+string(source), testPGBody, i)
		saved[i].Digest = model.Digest("digest-" + string(source))
	}
	for i := range saved {
		// 3 is coprime with 10, so this saves every key out of order.
		testPGSaveReads(t, s, saved[(i*3+1)%len(saved)])
	}
	testPGWantReadRows(t, url, len(saved), len(saved))

	records := testPGRecords(t, s)
	if len(records) != len(saved) {
		t.Fatalf("%d records, want %d", len(records), len(saved))
	}
	for i, want := range saved {
		r := records[i]
		if r.Key != want.Key || r.Revision != want.Revision || r.Digest != want.Digest {
			t.Errorf("record %d = %q rev %q %q, want %q rev %q %q",
				i, r.Key.Source, r.Revision, r.Digest, want.Key.Source, want.Revision, want.Digest)
		}
		// Only the columns: invalid UTF-8 inside the stored documents is not kept.
		got := testPGSnapshot(t, s, want.Key, want.Digest)
		if got.Key != want.Key || got.Revision != want.Revision || got.Digest != want.Digest {
			t.Errorf("snapshot %d = %q rev %q %q, want %q rev %q %q",
				i, got.Key.Source, got.Revision, got.Digest, want.Key.Source, want.Revision, want.Digest)
		}
	}
}

func TestReadsBytesInvalidUTF8Saves(t *testing.T) {
	for _, c := range []struct {
		name     string
		key      model.ReadKey
		revision string
		digest   model.Digest
	}{
		{"source", model.ReadKey{Source: "shop/\xff"}, "rev", "digest"},
		{"source of a pull request", model.ReadKey{Source: "shop/\xff", PullRequest: 7}, "rev", "digest"},
		{"revision", model.ReadKey{Source: "shop/a"}, "rev\xff", "digest"},
		{"digest", model.ReadKey{Source: "shop/a"}, "rev", "digest\xff"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, url := testOpen(t)
			snap := testPGReadOf(t, c.key, c.revision, testPGBody, 1)
			snap.Digest = c.digest
			// Twice: the second is an unchanged read.
			testPGSaveReads(t, s, snap, snap)
			testPGWantReadRows(t, url, 1, 1)
		})
	}
}

func TestReadsBytesNeverSavedIsNotFound(t *testing.T) {
	s, _ := testOpen(t)
	wantNotFound := func(key model.ReadKey, d model.Digest) {
		t.Helper()
		if _, err := s.Snapshot(t.Context(), key, d); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Snapshot(%q, %q): error = %v, want ErrNotFound", key.Source, d, err)
		}
	}
	bad := []string{"\x00", "shop/a\x00", "shop/a\x00b", "\xff", "shop/a\xff", `shop/a\`, `\x73686f702f61`}
	check := func(savedKey model.ReadKey, savedDigest model.Digest) {
		t.Helper()
		for _, v := range bad {
			wantNotFound(model.ReadKey{Source: model.SourceID(v)}, savedDigest)
			wantNotFound(savedKey, model.Digest(v))
			wantNotFound(model.ReadKey{Source: model.SourceID(v), PullRequest: 7}, model.Digest(v))
		}
	}

	key := model.ReadKey{Source: "shop/a"}
	check(key, "digest") // an empty store

	snap := testPGReadOf(t, key, "rev", testPGBody, 1)
	testPGSaveReads(t, s, snap)
	check(key, snap.Digest)
	// A saved digest with such bytes appended is another digest.
	wantNotFound(key, snap.Digest+"\x00")
	wantNotFound(key, snap.Digest+"\xff")
}
