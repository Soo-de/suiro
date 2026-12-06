package memory_test

import (
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

func TestAttemptSuite(t *testing.T) {
	storetest.TestLatestBaselineAttempt(t, func(*testing.T) store.AnalysisStore { return memory.New(time.Now) })
}

func TestAttemptNotFoundText(t *testing.T) {
	s := memory.New(time.Now)
	_, err := s.LatestBaselineAttempt(t.Context(), "prod")
	wantText(t, err, `memory: no baseline analysis of "prod": store: not found`, store.ErrNotFound)

	testSave(t, s, storetest.Lab())
	_, err = s.LatestBaselineAttempt(t.Context(), "prod")
	wantText(t, err, `memory: no baseline analysis of "prod": store: not found`, store.ErrNotFound)
}
