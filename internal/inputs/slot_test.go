package inputs

import (
	"context"
	"testing"
)

// The state a waiter is in when a stop has not reached its ctx yet, which
// Service.Run cannot be made to hold from outside.
func TestTakeSlotRefusesOnceTheServiceStops(t *testing.T) {
	s := &Service{slot: make(chan struct{}, 1)}
	if s.takeSlot(t.Context(), func() error { return context.Canceled }) {
		t.Error("takeSlot = true while the Service stops")
	}
	if n := len(s.slot); n != 0 {
		t.Errorf("%d slots held after a refusal", n)
	}
}
