//go:build linux

package render_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/Soo-de/suiro/internal/render"
)

func init() { testPlatformProbe = testLinuxProbe }

// testLinuxProbe starts OS threads before the guard exists, so the checks
// also show that the filter reaches threads other than the installing one.
func testLinuxProbe(tcpAddr, dir string) func() map[string]string {
	const threads = 4
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	older := make([]string, threads)
	ready.Add(threads)
	done.Add(threads)
	for i := range threads {
		go func() {
			defer done.Done()
			runtime.LockOSThread()
			ready.Done()
			<-start
			older[i] = testSocketOutcome(syscall.AF_INET)
		}()
	}
	ready.Wait()

	return func() map[string]string {
		close(start)
		done.Wait()
		r := map[string]string{
			"inet":      testSocketOutcome(syscall.AF_INET),
			"inet6":     testSocketOutcome(syscall.AF_INET6),
			"unix":      testUnixOutcome(filepath.Join(dir, "s")),
			"dial":      testDialOutcome(tcpAddr),
			"netlink":   testNetlinkOutcome(),
			"io_uring":  testIOUringOutcome(),
			"pair_unix": testSocketpairOutcome(syscall.AF_UNIX, syscall.SOCK_STREAM),
			"pair_tipc": testSocketpairOutcome(afTIPC, syscall.SOCK_RDM),
		}
		for _, o := range older {
			if o != "EACCES" {
				r["older thread"] = o
			}
		}
		status, err := os.ReadFile("/proc/self/status")
		if err != nil {
			r["status"] = err.Error()
		}
		for _, line := range strings.Split(string(status), "\n") {
			if v, ok := strings.CutPrefix(line, "NoNewPrivs:"); ok {
				r["no_new_privs"] = strings.TrimSpace(v)
			}
		}
		return r
	}
}

func testSocketOutcome(family int) string {
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM, 0)
	switch {
	case err == nil:
		_ = syscall.Close(fd)
		return "created"
	case errors.Is(err, syscall.EACCES):
		return "EACCES"
	}
	return err.Error()
}

// testNetlinkOutcome opens a raw netlink socket, which an unprivileged
// process can do without the filter.
func testNetlinkOutcome() string {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_ROUTE)
	switch {
	case err == nil:
		_ = syscall.Close(fd)
		return "created"
	case errors.Is(err, syscall.EACCES):
		return "EACCES"
	}
	return err.Error()
}

// testIOUringOutcome calls io_uring_setup with no parameters: the filter
// answers EACCES before the kernel looks at them (it would answer EFAULT).
func testIOUringOutcome() string {
	_, _, errno := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, 0, 0)
	if errno == syscall.EACCES {
		return "EACCES"
	}
	return errno.Error()
}

// afTIPC is AF_TIPC, a non-Unix family whose socket pairs the kernel creates
// where the tipc module is available; only the filter gives EACCES.
const afTIPC = 30

func testSocketpairOutcome(family, typ int) string {
	fds, err := syscall.Socketpair(family, typ, 0)
	switch {
	case err == nil:
		_ = syscall.Close(fds[0])
		_ = syscall.Close(fds[1])
		return "created"
	case errors.Is(err, syscall.EACCES):
		return "EACCES"
	}
	return err.Error()
}

func testDialOutcome(addr string) string {
	conn, err := net.Dial("tcp", addr) //nolint:gosec,noctx // loopback, expected to be refused by the filter
	switch {
	case err == nil:
		_ = conn.Close()
		return "connected"
	case errors.Is(err, syscall.EACCES):
		return "EACCES"
	}
	return err.Error()
}

// testUnixOutcome sends one byte over a Unix-domain socket.
func testUnixOutcome(path string) string {
	l, err := net.Listen("unix", path) //nolint:noctx // local socket in a temporary directory
	if err != nil {
		return err.Error()
	}
	defer func() { _ = l.Close() }()
	c, err := net.Dial("unix", path) //nolint:gosec,noctx // local socket in a temporary directory
	if err != nil {
		return err.Error()
	}
	defer func() { _ = c.Close() }()
	a, err := l.Accept()
	if err != nil {
		return err.Error()
	}
	defer func() { _ = a.Close() }()
	if _, err := c.Write([]byte{'k'}); err != nil {
		return err.Error()
	}
	if _, err := a.Read(make([]byte, 1)); err != nil {
		return err.Error()
	}
	return "ok"
}

func TestIsolationDenyNetworkSeccomp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()

	report := testProbe(t, srv.Listener.Addr().String())
	if report.DenyError != "" {
		t.Fatalf("DenyNetwork: %s", report.DenyError)
	}
	want := map[string]string{
		"inet":         "EACCES",
		"inet6":        "EACCES",
		"dial":         "EACCES",
		"netlink":      "EACCES",
		"io_uring":     "EACCES",
		"unix":         "ok",
		"pair_unix":    "created",
		"pair_tipc":    "EACCES",
		"no_new_privs": "1",
	}
	for k, v := range want {
		if got := report.Platform[k]; got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if o, ok := report.Platform["older thread"]; ok {
		t.Errorf("a thread older than the filter got %q from socket(AF_INET), want EACCES", o)
	}
}

func TestIsolationWorkerDiesWithItsParent(t *testing.T) {
	s := testIsoService(t, testIsoOptions(t))
	cmd := render.Command(s, context.Background(), t.TempDir())
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Errorf("SysProcAttr = %+v, want Pdeathsig SIGKILL", cmd.SysProcAttr)
	}
}
