package memory_test

import (
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// The shared suite of the list runs in TestStore.
func TestListCreatedAtIsTheClock(t *testing.T) {
	zone := time.FixedZone("UTC+3", 3*60*60)
	s := memory.New(func() time.Time { return time.Date(2030, 5, 6, 10, 8, 9, 123456789, zone) })
	want := time.Date(2030, 5, 6, 7, 8, 9, 123456000, time.UTC)
	testSave(t, s, storetest.Lab())

	page, err := s.Analyses(t.Context(), store.AnalysisFilter{}, 0, 0)
	if err != nil {
		t.Fatalf("Analyses: %v", err)
	}
	if len(page.Records) != 1 || !page.Records[0].CreatedAt.Equal(want) ||
		page.Records[0].CreatedAt.Location() != time.UTC {
		t.Errorf("records = %+v, want one created at %v", page.Records, want)
	}
}
