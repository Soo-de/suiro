package memory_test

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
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

func TestReadStoreSuite(t *testing.T) {
	storetest.TestReadStore(t, func(*testing.T) store.ReadStore { return memory.New(time.Now) })
}

const testReadBody = `{"kind":"Namespace","apiVersion":"v1"}`

// testReadTime has a nanosecond part, which memory must keep.
func testReadTime(minutes int) time.Time {
	return time.Date(2030, 5, 6, 7, minutes, 9, 123456789, time.UTC)
}

// testRead builds a read of key with one object holding body.
func testRead(t *testing.T, key model.ReadKey, revision, body string, minutes int) model.Snapshot {
	t.Helper()
	s := model.Snapshot{
		Key:             key,
		Revision:        revision,
		ContractVersion: model.ContractVersion,
		ReadStartedAt:   testReadTime(minutes).Add(-time.Second),
		ReadFinishedAt:  testReadTime(minutes),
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

func testSaveRead(t *testing.T, s *memory.Store, snapshots ...model.Snapshot) {
	t.Helper()
	for _, snap := range snapshots {
		if err := s.SaveRead(t.Context(), snap); err != nil {
			t.Fatalf("SaveRead: %v", err)
		}
	}
}

func testRecords(t *testing.T, s *memory.Store) []store.ReadRecord {
	t.Helper()
	records, err := s.LatestReads(t.Context())
	if err != nil {
		t.Fatalf("LatestReads: %v", err)
	}
	return records
}

func testRecord(t *testing.T, s *memory.Store) store.ReadRecord {
	t.Helper()
	records := testRecords(t, s)
	if len(records) != 1 {
		t.Fatalf("%d records, want 1: %+v", len(records), records)
	}
	return records[0]
}

func testSnapshot(t *testing.T, s *memory.Store, key model.ReadKey, d model.Digest) model.Snapshot {
	t.Helper()
	got, err := s.Snapshot(t.Context(), key, d)
	if err != nil {
		t.Fatalf("Snapshot(%+v, %s): %v", key, d, err)
	}
	return got
}

// testWantRead compares every field of a returned snapshot, times with Equal.
func testWantRead(t *testing.T, got, want model.Snapshot) {
	t.Helper()
	if !got.ReadStartedAt.Equal(want.ReadStartedAt) || !got.ReadFinishedAt.Equal(want.ReadFinishedAt) {
		t.Errorf("read times = %v to %v, want %v to %v",
			got.ReadStartedAt, got.ReadFinishedAt, want.ReadStartedAt, want.ReadFinishedAt)
	}
	got.ReadStartedAt, got.ReadFinishedAt = want.ReadStartedAt, want.ReadFinishedAt
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot:\ngot  %+v\nwant %+v", got, want)
	}
}

func TestReadsCanceledContext(t *testing.T) {
	s := memory.New(time.Now)
	saved := testRead(t, model.ReadKey{Source: "shop/a"}, "rev-1", testReadBody, 1)
	testSaveRead(t, s, saved)
	before := testRecords(t, s)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wantCanceled := func(call string, err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error = %v, want context.Canceled", call, err)
		}
	}

	other := testRead(t, model.ReadKey{Source: "shop/b"}, "rev-b", testReadBody, 2)
	wantCanceled("SaveRead of a new key", s.SaveRead(ctx, other))
	again := saved
	again.ReadFinishedAt = testReadTime(3)
	wantCanceled("SaveRead of an unchanged digest", s.SaveRead(ctx, again))
	_, err := s.LatestReads(ctx)
	wantCanceled("LatestReads", err)
	_, err = s.Snapshot(ctx, saved.Key, saved.Digest)
	wantCanceled("Snapshot", err)
	_, err = s.Snapshot(ctx, other.Key, other.Digest)
	wantCanceled("Snapshot of a miss", err)

	if got := testRecords(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("records after canceled saves = %+v, want %+v", got, before)
	}
}

func TestReadsShareNoMemory(t *testing.T) {
	s := memory.New(time.Now)
	key := model.ReadKey{Source: "shop/a", PullRequest: 7}
	build := func() model.Snapshot { return testRead(t, key, "rev", testReadBody, 1) }
	want := build()
	scribble := func(snap model.Snapshot) {
		snap.Objects[0].Body[2] = 'X'
		snap.Objects[0].Origin.File = "changed"
		snap.Problems[0].Message = "changed"
		snap.Problems[0].Origin.File = "changed"
		snap.PullRequest.HeadSHA = "changed"
	}

	saved := build()
	testSaveRead(t, s, saved)
	scribble(saved)
	got := testSnapshot(t, s, key, want.Digest)
	testWantRead(t, got, want)
	scribble(got)
	testWantRead(t, testSnapshot(t, s, key, want.Digest), want)

	testRecord(t, s).PullRequest.HeadSHA = "changed"
	if got := testRecord(t, s).PullRequest; !reflect.DeepEqual(got, want.PullRequest) {
		t.Errorf("record pull request = %+v, want %+v", got, want.PullRequest)
	}
	testWantRead(t, testSnapshot(t, s, key, want.Digest), want)
}

func TestReadsLatestAreSorted(t *testing.T) {
	s := memory.New(time.Now)
	if got := testRecords(t, s); got != nil {
		t.Errorf("LatestReads of a new store = %#v, want nil", got)
	}
	want := []model.ReadKey{
		{Source: "aws/prod"},
		{Source: "shop/a"},
		{Source: "shop/a", PullRequest: 2},
		{Source: "shop/a", PullRequest: 10},
		{Source: "shop/b"},
		{Source: "shop/b", PullRequest: 1},
	}
	for i, n := range []int{4, 2, 5, 0, 3, 1} {
		testSaveRead(t, s, testRead(t, want[n], "rev", testReadBody, i))
	}
	// Several calls, so that an order taken from a map cannot pass by chance.
	for range 20 {
		var got []model.ReadKey
		for _, r := range testRecords(t, s) {
			got = append(got, r.Key)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("keys = %+v, want %+v", got, want)
		}
	}
}

func TestReadsRecordTimes(t *testing.T) {
	s := memory.New(time.Now)
	key := model.ReadKey{Source: "shop/a"}
	first := testRead(t, key, "rev-1", testReadBody, 1)
	testSaveRead(t, s, first)
	want := func(readAt, lastComplete time.Time) {
		t.Helper()
		r := testRecord(t, s)
		if !r.ReadAt.Equal(readAt) || !r.LastCompleteReadAt.Equal(lastComplete) {
			t.Errorf("ReadAt = %v, LastCompleteReadAt = %v; want %v, %v",
				r.ReadAt, r.LastCompleteReadAt, readAt, lastComplete)
		}
	}
	want(testReadTime(1), testReadTime(1))

	second := testRead(t, key, "rev-2", testReadBody, 2)
	testSaveRead(t, s, second)
	want(testReadTime(1), testReadTime(2))
	// Only LastCompleteReadAt moved: the read itself is still the first one.
	testWantRead(t, testSnapshot(t, s, key, first.Digest), first)
	if r := testRecord(t, s); r.Revision != "rev-1" || r.ContractVersion != model.ContractVersion {
		t.Errorf("record = %+v, want revision rev-1 of contract %d", r, model.ContractVersion)
	}

	// The last value set wins, even when it is earlier.
	testSaveRead(t, s, testRead(t, key, "rev-0", testReadBody, 0))
	want(testReadTime(1), testReadTime(0))

	// The same digest of another contract version is a new read.
	other := testRead(t, key, "rev-3", testReadBody, 3)
	other.ContractVersion = 99
	testSaveRead(t, s, other)
	want(testReadTime(3), testReadTime(3))
	testWantRead(t, testSnapshot(t, s, key, first.Digest), other)
	if r := testRecord(t, s); r.Revision != "rev-3" || r.ContractVersion != 99 {
		t.Errorf("record = %+v, want revision rev-3 of contract 99", r)
	}
}

func TestReadsLatestMeansLastSaved(t *testing.T) {
	s := memory.New(time.Now)
	key := model.ReadKey{Source: "shop/a"}
	const otherBody = `{"kind":"Namespace","apiVersion":"v2"}`
	later := testRead(t, key, "rev-later", testReadBody, 30)
	between := testRead(t, key, "rev-between", otherBody, 20)
	earlier := testRead(t, key, "rev-earlier", testReadBody, 10)

	testSaveRead(t, s, later, between)
	if r := testRecord(t, s); r.Revision != "rev-between" {
		t.Errorf("latest revision = %q, want rev-between", r.Revision)
	}
	testSaveRead(t, s, earlier)
	if r := testRecord(t, s); r.Revision != "rev-earlier" || !r.ReadAt.Equal(testReadTime(10)) {
		t.Errorf("record = %+v, want the last saved read", r)
	}
	testWantRead(t, testSnapshot(t, s, key, earlier.Digest), earlier)
	testWantRead(t, testSnapshot(t, s, key, between.Digest), between)
}

func TestReadsKeptAsGiven(t *testing.T) {
	s := memory.New(time.Now)
	snap := testRead(t, model.ReadKey{Source: "shop/a"}, "rev", testReadBody, 1)
	zone := time.FixedZone("UTC+3", 3*60*60)
	snap.ReadStartedAt, snap.ReadFinishedAt = snap.ReadStartedAt.In(zone), snap.ReadFinishedAt.In(zone)
	// Neither is valid, and memory does not validate.
	snap.ContractVersion = 99
	snap.Digest = "not-a-digest"
	testSaveRead(t, s, snap)

	testWantRead(t, testSnapshot(t, s, snap.Key, snap.Digest), snap)
	if r := testRecord(t, s); r.ContractVersion != 99 || r.Digest != snap.Digest {
		t.Errorf("record = %+v, want contract 99 and digest %q", r, snap.Digest)
	}
}

func TestReadsBodyBytes(t *testing.T) {
	s := memory.New(time.Now)
	const body = "{ \"b\": \"<a & b>\",\n\t\"a\": 1.0 }"
	snap := testRead(t, model.ReadKey{Source: "shop/a"}, "rev", body, 1)
	testSaveRead(t, s, snap)
	got := testSnapshot(t, s, snap.Key, snap.Digest)
	if len(got.Objects) != 1 || !bytes.Equal(got.Objects[0].Body, []byte(body)) {
		t.Errorf("objects = %+v, want one with body %q", got.Objects, body)
	}
}

func TestReadsFirstBodyOfADigestIsKept(t *testing.T) {
	s := memory.New(time.Now)
	// The same JSON value written two ways, so one digest.
	const firstBody, secondBody = `{"a":1,"b":2}`, `{ "b": 2, "a": 1 }`
	first := testRead(t, model.ReadKey{Source: "shop/a"}, "rev-a", firstBody, 1)
	second := testRead(t, model.ReadKey{Source: "shop/a"}, "rev-b", secondBody, 2)
	if first.Digest != second.Digest {
		t.Fatalf("fixture digests differ: %s and %s", first.Digest, second.Digest)
	}
	second.Key.Source = "shop/b"
	testSaveRead(t, s, first, second)

	want := second
	want.Objects = first.Objects
	testWantRead(t, testSnapshot(t, s, second.Key, second.Digest), want)
}

// testSameValueReads builds two reads of one key and one digest whose bodies
// write the same JSON value differently.
func testSameValueReads(t *testing.T) (first, second model.Snapshot) {
	t.Helper()
	key := model.ReadKey{Source: "shop/a"}
	first = testRead(t, key, "rev-a", `{"a":1,"b":2}`, 1)
	second = testRead(t, key, "rev-b", `{ "b": 2, "a": 1 }`, 2)
	if first.Digest != second.Digest {
		t.Fatalf("fixture digests differ: %s and %s", first.Digest, second.Digest)
	}
	return first, second
}

func TestReadsCanceledSaveKeepsNoBody(t *testing.T) {
	s := memory.New(time.Now)
	canceled, saved := testSameValueReads(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.SaveRead(ctx, canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("SaveRead: error = %v, want context.Canceled", err)
	}

	testSaveRead(t, s, saved)
	testWantRead(t, testSnapshot(t, s, saved.Key, saved.Digest), saved)
}

func TestReadsUnchangedSaveKeepsFirstBody(t *testing.T) {
	s := memory.New(time.Now)
	first, second := testSameValueReads(t)
	testSaveRead(t, s, first, second)
	testWantRead(t, testSnapshot(t, s, first.Key, first.Digest), first)
}

func TestReadsNotFoundText(t *testing.T) {
	s := memory.New(time.Now)
	saved := testRead(t, model.ReadKey{Source: "shop/a"}, "rev", testReadBody, 1)
	testSaveRead(t, s, saved)
	const unknown = model.Digest("sha256:0000")
	for _, c := range []struct {
		key    model.ReadKey
		digest model.Digest
	}{
		{model.ReadKey{Source: "shop/a"}, unknown},
		{model.ReadKey{Source: "shop/a", PullRequest: 7}, saved.Digest},
		{model.ReadKey{Source: "shop/b"}, saved.Digest},
	} {
		_, err := s.Snapshot(t.Context(), c.key, c.digest)
		wantText(t, err, `memory: no read of "`+string(c.key.Source)+`" (pull request `+
			strconv.Itoa(c.key.PullRequest)+`) with digest `+string(c.digest)+`: store: not found`, store.ErrNotFound)
	}
}

func TestReadsConcurrent(t *testing.T) {
	s := memory.New(time.Now)
	shared := testRead(t, model.ReadKey{Source: "shop/shared"}, "rev", testReadBody, 1)
	testSaveRead(t, s, shared)
	const workers, rounds = 8, 25
	reads := make([]model.Snapshot, workers)
	// fresh holds a digest of its own per save, so that new bodies keep being
	// written while others read.
	var fresh [workers][rounds]model.Snapshot
	for i := range reads {
		reads[i] = testRead(t, model.ReadKey{Source: "shop/own", PullRequest: i + 1}, "rev", testReadBody, i)
		for j := range rounds {
			body := `{"worker":` + strconv.Itoa(i) + `,"round":` + strconv.Itoa(j) + `}`
			fresh[i][j] = testRead(t, model.ReadKey{Source: "shop/fresh", PullRequest: i + 1}, "rev", body, j)
		}
	}

	var wg sync.WaitGroup
	for i, own := range reads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, next := range fresh[i] {
				if err := s.SaveRead(t.Context(), next); err != nil {
					t.Errorf("SaveRead of a new body: %v", err)
				}
				if _, err := s.Snapshot(t.Context(), next.Key, next.Digest); err != nil {
					t.Errorf("Snapshot of a new body: %v", err)
				}
				if err := s.SaveRead(t.Context(), own); err != nil {
					t.Errorf("SaveRead: %v", err)
				}
				if err := s.SaveRead(t.Context(), shared); err != nil {
					t.Errorf("SaveRead of the shared key: %v", err)
				}
				if _, err := s.LatestReads(t.Context()); err != nil {
					t.Errorf("LatestReads: %v", err)
				}
				if _, err := s.Snapshot(t.Context(), shared.Key, shared.Digest); err != nil {
					t.Errorf("Snapshot: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	// The shared key, and an own and a fresh key per worker.
	if got := len(testRecords(t, s)); got != 2*workers+1 {
		t.Errorf("%d records, want %d", got, 2*workers+1)
	}
}
