package gitcollector

import (
	"os"
	"testing"

	"github.com/Soo-de/suiro/internal/render"
)

// TestMain lets the test binary serve as the render worker the in-process
// tests start through render.Service.
func TestMain(m *testing.M) {
	render.WorkerMain()
	os.Exit(m.Run())
}
