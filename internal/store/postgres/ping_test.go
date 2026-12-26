package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

func TestPing(t *testing.T) {
	s := testPGOpenClock(t, pgtest.URL(t), testPGFixedClock)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	tests := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"answers", context.Background(), nil},
		{"context done", canceled, context.Canceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Ping(tc.ctx); !errors.Is(err, tc.want) {
				t.Errorf("Ping = %v, want %v", err, tc.want)
			}
		})
	}
	s.Close()
	if err := s.Ping(context.Background()); err == nil {
		t.Error("Ping on a closed store = nil, want an error")
	}
}
