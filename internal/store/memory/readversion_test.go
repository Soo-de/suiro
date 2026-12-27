package memory_test

import (
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
)

// The same digest saved with another contract version is a new latest read, in
// either direction; the body stays the first one of the digest.
func TestReadsOtherContractVersionIsANewRead(t *testing.T) {
	s := memory.New(time.Now)
	key := model.ReadKey{Source: "shop/a"}
	first, second := testSameValueReads(t)
	first.ContractVersion = model.ContractVersion - 1
	testSaveRead(t, s, first)

	for _, next := range []model.Snapshot{second, testRead(t, key, "rev-c", `{"a":1,"b":2}`, 3)} {
		if next.Revision == "rev-c" {
			next.ContractVersion = first.ContractVersion
		}
		testSaveRead(t, s, next)
		r := testRecord(t, s)
		if r.Revision != next.Revision || r.ContractVersion != next.ContractVersion || r.Digest != first.Digest ||
			!r.ReadAt.Equal(next.ReadFinishedAt) || !r.LastCompleteReadAt.Equal(next.ReadFinishedAt) {
			t.Errorf("latest = %+v, want %s of contract %d", r, next.Revision, next.ContractVersion)
		}
		want := next
		want.Objects = first.Objects
		testWantRead(t, testSnapshot(t, s, key, first.Digest), want)
	}
}
