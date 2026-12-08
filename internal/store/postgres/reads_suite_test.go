package postgres

import (
	"testing"

	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

func TestReadStoreSuite(t *testing.T) {
	storetest.TestReadStore(t, func(t *testing.T) store.ReadStore {
		s, _ := testOpen(t)
		return s
	})
}
