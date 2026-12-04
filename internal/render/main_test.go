package render_test

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/render"
)

const (
	testWorkerMarker = "__suiro_render_worker"
	testProbeMarker  = "__suiro_test_network_probe"
)

// testProbeReport is what the network probe process saw after DenyNetwork.
type testProbeReport struct {
	DenyError   string
	HTTPError   string
	LookupError string // empty if the lookup succeeded
	Platform    map[string]string
}

// testPlatformProbe prepares checks before the guard is installed and returns
// the function that runs them afterwards. Only Linux sets it.
var testPlatformProbe func(tcpAddr, dir string) func() map[string]string

// TestMain lets the test binary serve as the render worker, and as the child
// process of the network guard test, because the guard cannot be undone.
func TestMain(m *testing.M) {
	render.WorkerMain()
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case testWorkerMarker:
			// WorkerMain did not take over; running the tests here would
			// start workers without end.
			os.Exit(1)
		case testProbeMarker:
			testRunProbe(os.Args[2], os.Args[3])
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// testRunProbe installs the guard, tries the network and prints a report.
func testRunProbe(tcpAddr, dir string) {
	var platform func() map[string]string
	if testPlatformProbe != nil {
		platform = testPlatformProbe(tcpAddr, dir)
	}
	var r testProbeReport
	if err := render.DenyNetwork(); err != nil {
		r.DenyError = err.Error()
	}
	http.DefaultClient.Timeout = 5 * time.Second
	resp, err := http.Get("http://" + tcpAddr + "/") //nolint:gosec,noctx // loopback address of the parent test
	if err != nil {
		r.HTTPError = err.Error()
	} else {
		_ = resp.Body.Close()
	}
	if _, err := net.LookupHost("example.com"); err != nil { //nolint:noctx // the default resolver is under test
		r.LookupError = err.Error()
	}
	if platform != nil {
		r.Platform = platform()
	}
	_ = json.NewEncoder(os.Stdout).Encode(r)
}
