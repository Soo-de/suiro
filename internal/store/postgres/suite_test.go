package postgres

import (
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// testOpen returns a Store on a fresh schema, and that schema's URL.
func testOpen(t *testing.T) (*Store, string) {
	t.Helper()
	url := pgtest.URL(t)
	s, err := Open(t.Context(), url, time.Now)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Runs before the cleanup that drops the schema.
	t.Cleanup(s.Close)
	return s, url
}

func testPGAnalysisStore(t *testing.T) store.AnalysisStore {
	s, _ := testOpen(t)
	return s
}

func TestAnalysisStoreSuite(t *testing.T) {
	storetest.TestAnalysisStore(t, testPGAnalysisStore)
}

func TestLatestBaselineAttemptSuite(t *testing.T) {
	storetest.TestLatestBaselineAttempt(t, testPGAnalysisStore)
}
