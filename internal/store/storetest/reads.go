package storetest

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

type readsOpener = func(t *testing.T) store.ReadStore

// TestReadStore checks what store.ReadStore documents. open must return a new,
// empty store whose retention removes nothing during the test; it is called
// for each subtest.
func TestReadStore(t *testing.T, open func(t *testing.T) store.ReadStore) {
	t.Helper()
	t.Run("empty store", func(t *testing.T) { testReadsEmpty(t, open) })
	t.Run("record of a saved read", func(t *testing.T) { testReadsRecord(t, open) })
	t.Run("snapshot of a saved read", func(t *testing.T) { testReadsRoundTrip(t, open) })
	t.Run("latest of every key", func(t *testing.T) { testReadsEveryKey(t, open) })
	t.Run("unchanged digest", func(t *testing.T) { testReadsUnchanged(t, open) })
	t.Run("shared digest", func(t *testing.T) { testReadsSharedDigest(t, open) })
	t.Run("history", func(t *testing.T) { testReadsHistory(t, open) })
	t.Run("readable body stays", func(t *testing.T) { testReadsBodyStays(t, open) })
	t.Run("not found", func(t *testing.T) { testReadsNotFound(t, open) })
}

var (
	readsTargetA = model.ReadKey{Source: "shop/a"}
	readsPullA   = model.ReadKey{Source: "shop/a", PullRequest: 7}
	readsTargetB = model.ReadKey{Source: "shop/b"}
	// A second pull request of readsPullA's source.
	readsOtherPullA = model.ReadKey{Source: "shop/a", PullRequest: 8}
)

// readsSnapshot builds a complete read of key that finished the given number of
// minutes after a fixed instant. Reads with equal content share a digest.
func readsSnapshot(t *testing.T, key model.ReadKey, revision, content string, minutes int) model.Snapshot {
	t.Helper()
	finished := time.Date(2030, 5, 6, 7, 0, 0, 0, time.UTC).Add(time.Duration(minutes) * time.Minute)
	origin := model.Origin{Source: "shop/a", File: "deploy/" + content + ".yaml", Line: 3}
	s := model.Snapshot{
		Key:             key,
		Revision:        revision,
		ContractVersion: model.ContractVersion,
		ReadStartedAt:   finished.Add(-10 * time.Second),
		ReadFinishedAt:  finished,
		Objects: []model.Object{
			{
				Kind:   model.KindNamespace,
				Key:    model.NewObjectKey(model.KindNamespace, "", content),
				Origin: origin,
				Body:   json.RawMessage(`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"` + content + `"}}`),
			},
			{
				Kind:   model.KindPod,
				Key:    model.NewObjectKey(model.KindPod, content, "web"),
				Origin: origin,
				Body:   json.RawMessage(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web","namespace":"` + content + `"}}`),
			},
		},
		Problems: []model.Problem{
			{Reason: model.ReasonRenderFailed, Subject: "shop/a", Message: "line 3 of " + content, Origin: &origin},
		},
	}
	if key.PullRequest != 0 {
		s.PullRequest = &model.PullRequest{
			RepoURL: exampleRepo, Number: key.PullRequest,
			HeadSHA: "head-" + revision, MergeSHA: revision, TargetBranch: "main",
		}
	}
	readsSetDigest(t, &s)
	return s
}

func readsSetDigest(t *testing.T, s *model.Snapshot) {
	t.Helper()
	d, err := model.ComputeDigest(*s)
	if err != nil {
		t.Fatalf("ComputeDigest: %v", err)
	}
	s.Digest = d
}

func readsSave(t *testing.T, s store.ReadStore, snapshots ...model.Snapshot) {
	t.Helper()
	for _, snap := range snapshots {
		if err := s.SaveRead(t.Context(), snap); err != nil {
			t.Fatalf("SaveRead(%+v, revision %q): %v", snap.Key, snap.Revision, err)
		}
	}
}

// readsLatest returns the latest records by key and checks that there are
// exactly count of them, one per key; their order is not checked.
func readsLatest(t *testing.T, s store.ReadStore, count int) map[model.ReadKey]store.ReadRecord {
	t.Helper()
	records, err := s.LatestReads(t.Context())
	if err != nil {
		t.Fatalf("LatestReads: %v", err)
	}
	byKey := make(map[model.ReadKey]store.ReadRecord, len(records))
	for _, r := range records {
		byKey[r.Key] = r
	}
	if len(records) != count || len(byKey) != count {
		t.Fatalf("LatestReads = %d records of %d keys, want %d of each: %+v", len(records), len(byKey), count, records)
	}
	return byKey
}

// readsWantRecord checks the fields a record takes from the read itself.
func readsWantRecord(t *testing.T, got store.ReadRecord, want model.Snapshot) {
	t.Helper()
	if got.Key != want.Key {
		t.Errorf("record key = %+v, want %+v", got.Key, want.Key)
	}
	if !reflect.DeepEqual(got.PullRequest, want.PullRequest) {
		t.Errorf("record of %+v: pull request = %+v, want %+v", want.Key, got.PullRequest, want.PullRequest)
	}
	if got.Revision != want.Revision {
		t.Errorf("record of %+v: revision = %q, want %q", want.Key, got.Revision, want.Revision)
	}
	if got.Digest != want.Digest {
		t.Errorf("record of %+v: digest = %s, want %s", want.Key, got.Digest, want.Digest)
	}
	if got.ContractVersion != want.ContractVersion {
		t.Errorf("record of %+v: contract version = %d, want %d", want.Key, got.ContractVersion, want.ContractVersion)
	}
}

// readsSameRecord checks every field but LastCompleteReadAt.
func readsSameRecord(t *testing.T, got, before store.ReadRecord) {
	t.Helper()
	if !got.ReadAt.Equal(before.ReadAt) {
		t.Errorf("record of %+v: ReadAt = %v, was %v", before.Key, got.ReadAt, before.ReadAt)
	}
	got.ReadAt, got.LastCompleteReadAt = time.Time{}, time.Time{}
	before.ReadAt, before.LastCompleteReadAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, before) {
		t.Errorf("record changed:\ngot  %+v\nwas  %+v", got, before)
	}
}

// readsWantSnapshot loads want's key and digest and compares the result with
// want. ContractVersion is not compared: Snapshot's doc does not name it.
func readsWantSnapshot(t *testing.T, s store.ReadStore, want model.Snapshot) {
	t.Helper()
	got, err := s.Snapshot(t.Context(), want.Key, want.Digest)
	if err != nil {
		t.Fatalf("Snapshot(%+v, %s): %v", want.Key, want.Digest, err)
	}
	if got.Key != want.Key {
		t.Errorf("key = %+v, want %+v", got.Key, want.Key)
	}
	if !reflect.DeepEqual(got.PullRequest, want.PullRequest) {
		t.Errorf("pull request = %+v, want %+v", got.PullRequest, want.PullRequest)
	}
	if got.Revision != want.Revision {
		t.Errorf("revision = %q, want %q", got.Revision, want.Revision)
	}
	if !got.ReadStartedAt.Equal(want.ReadStartedAt) {
		t.Errorf("ReadStartedAt = %v, want %v", got.ReadStartedAt, want.ReadStartedAt)
	}
	if !got.ReadFinishedAt.Equal(want.ReadFinishedAt) {
		t.Errorf("ReadFinishedAt = %v, want %v", got.ReadFinishedAt, want.ReadFinishedAt)
	}
	if got.Digest != want.Digest {
		t.Errorf("digest = %s, want %s", got.Digest, want.Digest)
	}
	readsWantObjects(t, got.Objects, want.Objects)
	sameProblem := func(a, b model.Problem) bool { return reflect.DeepEqual(a, b) }
	if !slices.EqualFunc(got.Problems, want.Problems, sameProblem) {
		t.Errorf("problems = %s, want %s", encode(t, got.Problems), encode(t, want.Problems))
	}
	if d, err := model.ComputeDigest(got); err != nil || d != want.Digest {
		t.Errorf("ComputeDigest of the result = %s, %v; want %s", d, err, want.Digest)
	}
}

// readsWantObjects compares bodies as JSON values, since a store may
// re-encode them.
func readsWantObjects(t *testing.T, got, want []model.Object) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%d objects, want %d", len(got), len(want))
		return
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != w.Kind || g.Key != w.Key || g.Origin != w.Origin {
			t.Errorf("object %d = %s %s %+v, want %s %s %+v", i, g.Kind, g.Key, g.Origin, w.Kind, w.Key, w.Origin)
		}
		if !reflect.DeepEqual(readsJSON(t, g.Body), readsJSON(t, w.Body)) {
			t.Errorf("object %d body = %s, want %s", i, g.Body, w.Body)
		}
	}
}

func readsJSON(t *testing.T, data json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Errorf("body %q: %v", data, err)
	}
	return v
}

// ReadStore.LatestReads: "returns the latest record of every ReadKey"; a new
// store has no key.
func testReadsEmpty(t *testing.T, open readsOpener) {
	records, err := open(t).LatestReads(t.Context())
	if err != nil || len(records) != 0 {
		t.Errorf("LatestReads = %+v, %v; want no records and no error", records, err)
	}
}

// ReadRecord: "a stored read without its body".
func testReadsRecord(t *testing.T, open readsOpener) {
	s := open(t)
	target := readsSnapshot(t, readsTargetA, "rev-target", "one", 1)
	pull := readsSnapshot(t, readsPullA, "rev-pull", "two", 2)
	readsSave(t, s, target, pull)

	records := readsLatest(t, s, 2)
	readsWantRecord(t, records[target.Key], target)
	readsWantRecord(t, records[pull.Key], pull)
}

// ReadStore.Snapshot: "its own Key, PullRequest, Revision and read times, with
// Objects and Problems from the body".
func testReadsRoundTrip(t *testing.T, open readsOpener) {
	for _, c := range []struct {
		name   string
		key    model.ReadKey
		change func(s *model.Snapshot)
	}{
		{"target branch", readsTargetA, func(*model.Snapshot) {}},
		{"pull request", readsPullA, func(*model.Snapshot) {}},
		{"no revision", readsTargetB, func(s *model.Snapshot) { s.Revision = "" }},
		{"no problems", readsTargetA, func(s *model.Snapshot) { s.Problems = nil }},
		{"problems only", readsTargetA, func(s *model.Snapshot) { s.Objects = nil }},
		{"nothing read", readsTargetA, func(s *model.Snapshot) {
			s.Objects, s.Problems = []model.Object{}, []model.Problem{}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			snap := readsSnapshot(t, c.key, "rev", "one", 1)
			c.change(&snap)
			readsSetDigest(t, &snap)
			readsSave(t, s, snap)
			readsWantSnapshot(t, s, snap)
		})
	}
}

// ReadStore.LatestReads: "the latest record of every ReadKey".
func testReadsEveryKey(t *testing.T, open readsOpener) {
	s := open(t)
	first := readsSnapshot(t, readsTargetA, "rev-1", "one", 1)
	pull := readsSnapshot(t, readsPullA, "rev-pull", "two", 2)
	other := readsSnapshot(t, readsTargetB, "rev-b", "three", 3)
	otherPull := readsSnapshot(t, readsOtherPullA, "rev-pull-8", "five", 3)
	readsSave(t, s, first, pull, other, otherPull)
	before := readsLatest(t, s, 4)
	readsWantRecord(t, before[readsPullA], pull)
	readsWantRecord(t, before[readsOtherPullA], otherPull)

	next := readsSnapshot(t, readsTargetA, "rev-2", "four", 4)
	readsSave(t, s, next)
	after := readsLatest(t, s, 4)
	readsWantRecord(t, after[readsTargetA], next)
	readsWantSnapshot(t, s, pull)
	readsWantSnapshot(t, s, otherPull)
	for _, key := range []model.ReadKey{readsPullA, readsOtherPullA, readsTargetB} {
		readsSameRecord(t, after[key], before[key])
		if !after[key].LastCompleteReadAt.Equal(before[key].LastCompleteReadAt) {
			t.Errorf("record of %+v: LastCompleteReadAt = %v, was %v",
				key, after[key].LastCompleteReadAt, before[key].LastCompleteReadAt)
		}
	}
}

// ReadStore.SaveRead: "When the latest read of the same key has the same digest
// and contract version, only its LastCompleteReadAt moves."
func testReadsUnchanged(t *testing.T, open readsOpener) {
	for _, c := range []struct {
		name string
		key  model.ReadKey
	}{
		{"target branch", readsTargetA},
		{"pull request", readsPullA},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			first := readsSnapshot(t, c.key, "rev-1", "one", 1)
			readsSave(t, s, first)
			before := readsLatest(t, s, 1)[c.key]

			second := readsSnapshot(t, c.key, "rev-2", "one", 2)
			if second.Digest != first.Digest {
				t.Fatalf("fixture digests differ: %s and %s", first.Digest, second.Digest)
			}
			readsSave(t, s, second)
			after := readsLatest(t, s, 1)[c.key]
			readsSameRecord(t, after, before)
			if after.LastCompleteReadAt.Equal(before.LastCompleteReadAt) {
				t.Errorf("record of %+v: LastCompleteReadAt stayed %v", c.key, after.LastCompleteReadAt)
			}
		})
	}
}

// ReadStore.Snapshot: "Reads of other keys that share the digest never leak
// into the result."
func testReadsSharedDigest(t *testing.T, open readsOpener) {
	s := open(t)
	reads := []model.Snapshot{
		readsSnapshot(t, readsTargetA, "rev-target", "one", 1),
		readsSnapshot(t, readsPullA, "rev-pull", "one", 2),
		readsSnapshot(t, readsTargetB, "rev-b", "one", 3),
		readsSnapshot(t, readsOtherPullA, "rev-pull-8", "one", 4),
	}
	for _, r := range reads[1:] {
		if r.Digest != reads[0].Digest {
			t.Fatalf("fixture digests differ: %s and %s", reads[0].Digest, r.Digest)
		}
	}
	readsSave(t, s, reads...)
	records := readsLatest(t, s, len(reads))
	for _, r := range reads {
		readsWantSnapshot(t, s, r)
		readsWantRecord(t, records[r.Key], r)
	}
}

// ReadStore.Snapshot: "the newest stored read of key whose digest is d"; and
// ReadStore: "history comes from here".
func testReadsHistory(t *testing.T, open readsOpener) {
	s := open(t)
	a := readsSnapshot(t, readsPullA, "rev-a", "one", 1)
	b := readsSnapshot(t, readsPullA, "rev-b", "two", 2)
	c := readsSnapshot(t, readsPullA, "rev-c", "one", 3)
	readsSave(t, s, a, b, c)

	readsWantSnapshot(t, s, c)
	readsWantSnapshot(t, s, b)
	readsWantRecord(t, readsLatest(t, s, 1)[readsPullA], c)
}

// ReadStore.SaveRead: "the body stored for the digest stays as it is while it
// can be read".
func testReadsBodyStays(t *testing.T, open readsOpener) {
	for _, c := range []struct {
		name string
		key  model.ReadKey
	}{
		{"unchanged read", readsTargetA},
		{"new read", readsTargetB},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			first := readsSnapshot(t, readsTargetA, "rev-1", "one", 1)
			readsSave(t, s, first)
			kept := readsBodies(t, s, first.Key, first.Digest)

			second := readsSnapshot(t, c.key, "rev-2", "one", 2)
			// The same JSON value in other bytes.
			second.Objects[0].Body = json.RawMessage(`{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"one"}}`)
			readsSetDigest(t, &second)
			if second.Digest != first.Digest {
				t.Fatalf("fixture digests differ: %s and %s", first.Digest, second.Digest)
			}
			readsSave(t, s, second)

			for _, key := range []model.ReadKey{first.Key, second.Key} {
				if got := readsBodies(t, s, key, first.Digest); !slices.Equal(got, kept) {
					t.Errorf("bodies of %+v = %q, want the first ones %q", key, got, kept)
				}
			}
		})
	}
}

// readsBodies loads the object bodies of a read, byte for byte.
func readsBodies(t *testing.T, s store.ReadStore, key model.ReadKey, d model.Digest) []string {
	t.Helper()
	got, err := s.Snapshot(t.Context(), key, d)
	if err != nil {
		t.Fatalf("Snapshot(%+v, %s): %v", key, d, err)
	}
	bodies := make([]string, len(got.Objects))
	for i, o := range got.Objects {
		bodies[i] = string(o.Body)
	}
	return bodies
}

// ReadStore.Snapshot: "It returns ErrNotFound when key has no read with digest d
// or its body is gone".
func testReadsNotFound(t *testing.T, open readsOpener) {
	s := open(t)
	mine := readsSnapshot(t, readsTargetA, "rev-a", "one", 1)
	theirs := readsSnapshot(t, readsTargetB, "rev-b", "two", 2)
	unknown := readsSnapshot(t, readsTargetA, "rev-x", "never-saved", 3)

	_, err := s.Snapshot(t.Context(), mine.Key, mine.Digest)
	wantNotFound(t, "Snapshot on an empty store", err)

	pull := readsSnapshot(t, readsPullA, "rev-pull", "three", 4)
	otherPull := readsSnapshot(t, readsOtherPullA, "rev-pull-8", "four", 5)
	readsSave(t, s, mine, theirs, pull)
	_, err = s.Snapshot(t.Context(), otherPull.Key, pull.Digest)
	wantNotFound(t, "Snapshot: pull request never saved, digest of another one", err)

	readsSave(t, s, otherPull)
	for _, c := range []struct {
		name   string
		key    model.ReadKey
		digest model.Digest
	}{
		{"source never saved", model.ReadKey{Source: "shop/c"}, mine.Digest},
		{"pull request never saved", model.ReadKey{Source: "shop/b", PullRequest: 7}, pull.Digest},
		{"digest of a later pull request", pull.Key, otherPull.Digest},
		{"digest of an earlier pull request", otherPull.Key, pull.Digest},
		{"unknown digest", mine.Key, unknown.Digest},
		{"digest of another key", mine.Key, theirs.Digest},
	} {
		_, err := s.Snapshot(t.Context(), c.key, c.digest)
		wantNotFound(t, "Snapshot: "+c.name, err)
	}
}
