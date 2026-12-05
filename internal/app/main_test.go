package app

import (
	"os"
	"testing"

	"github.com/Soo-de/suiro/internal/render"
)

// TestMain lets the test binary serve as the render worker that local folder
// mode starts through render.Service.
func TestMain(m *testing.M) {
	render.WorkerMain()
	os.Exit(m.Run())
}
