package rpc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Soo-de/suiro/internal/rpc"
)

// A deadline in the past with a Done that never closes still reads as
// DeadlineExceeded (testColPastDeadline is in collector_transport_test.go).
func TestRendererPastDeadlineWithOpenDone(t *testing.T) {
	f := &testFake{fn: func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
		<-ctx.Done()
		return rpc.RenderResult{}, ctx.Err()
	}}
	c := testPair(t, f)
	for i := range 20 {
		ctx := testColPastDeadline{Context: context.Background(), never: make(chan struct{})}
		if _, err := c.Render(ctx, testPlainRequest()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("run %d: error = %v, want context.DeadlineExceeded", i, err)
		}
	}
}
