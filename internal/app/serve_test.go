package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/api/apitest"
	"github.com/Soo-de/suiro/internal/config"
)

// testServeWait bounds every wait; it is below serve's shutdown budget.
const testServeWait = 5 * time.Second

func testServeListen(t *testing.T, addr string) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("listen %s: %v", addr, err)
	}
	return ln
}

// testServeFreeAddr returns a 127.0.0.1 address nothing listens on.
func testServeFreeAddr(t *testing.T) string {
	t.Helper()
	ln := testServeListen(t, "127.0.0.1:0")
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// testServeClient never reuses a connection, so no idle one delays a shutdown.
func testServeClient() *http.Client {
	return &http.Client{Timeout: testServeWait, Transport: &http.Transport{DisableKeepAlives: true}}
}

func testServeReturn(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(testServeWait):
		t.Fatal("did not return in time")
		return nil
	}
}

// testServeDir writes the files into a new directory.
func testServeDir(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestServeAnswersAndStopsOnCancel(t *testing.T) {
	ln := testServeListen(t, "127.0.0.1:0")
	addr := ln.Addr().String()
	log := &testServerLog{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "from h") })
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, h, log.logger()) }()

	resp, err := testServeClient().Get("http://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(body) != "from h" {
		t.Errorf("body %q, error %v, want from h", body, err)
	}
	cancel()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("serve returned %v, want nil", err)
	}
	records := log.records(t, "serving")
	if len(records) != 1 || records[0]["addr"] != addr {
		t.Errorf("serving logs %v, want one with addr %s", records, addr)
	}
}

func TestServeLetsARunningRequestFinish(t *testing.T) {
	ln := testServeListen(t, "127.0.0.1:0")
	started, release := make(chan struct{}), make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "finished")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, h, (&testServerLog{}).logger()) }()

	got := make(chan string, 1)
	go func() {
		resp, err := testServeClient().Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			got <- err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			got <- err.Error()
			return
		}
		got <- string(body)
	}()
	select {
	case <-started:
	case <-time.After(testServeWait):
		t.Fatal("the request never reached h")
	}
	cancel()
	select {
	case err := <-done:
		t.Errorf("serve returned %v while a request was running", err)
		done <- err
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if body := <-got; body != "finished" {
		t.Errorf("response %q, want finished", body)
	}
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("serve returned %v, want nil", err)
	}
}

func TestServeClosedListenerIsAnError(t *testing.T) {
	ln := testServeListen(t, "127.0.0.1:0")
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serve(context.Background(), ln, http.NotFoundHandler(), (&testServerLog{}).logger())
	}()
	if err := testServeReturn(t, done); err == nil {
		t.Error("serve returned nil, want an error")
	}
}

func TestRunServerNeedsOneMode(t *testing.T) {
	live := &config.LiveMode{RegistrationsFile: "/does/not/matter.yaml", GitCollectorAddr: "x:1"}
	cases := []struct {
		name string
		cfg  config.Server
	}{
		{"neither", config.Server{}},
		{"both", config.Server{BundleDir: t.TempDir(), Live: live}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The address is held while RunServer runs: binding it would
			// report that instead of the mode error.
			taken := testServeListen(t, "127.0.0.1:0")
			c.cfg.HTTPAddr = taken.Addr().String()
			err := RunServer(t.Context(), c.cfg, (&testServerLog{}).logger())
			if !errors.Is(err, ErrServerMode) {
				t.Errorf("error %v, want ErrServerMode", err)
			}
			if err := taken.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRunServerBadFileNeverBinds(t *testing.T) {
	dir := testServeDir(t, map[string][]byte{"broken.json": []byte("{")})
	// The address is taken while RunServer runs: binding it before loading
	// would report that instead of the bad file.
	taken := testServeListen(t, "127.0.0.1:0")
	addr := taken.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), testServeWait)
	defer cancel()
	err := RunServer(ctx, config.Server{HTTPAddr: addr, BundleDir: dir}, (&testServerLog{}).logger())
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range []string{"bundle dir ", dir, "bundle broken.json: "} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not name %q", err, s)
		}
	}
	if err := taken.Close(); err != nil {
		t.Fatal(err)
	}
	if err := testServeListen(t, addr).Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunServerServesTheDirectory(t *testing.T) {
	data := testMarshal(t, testValidBundle(t))
	dir := testServeDir(t, map[string][]byte{"one.json": data, "two.json": data})
	addr := testServeFreeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- RunServer(ctx, config.Server{HTTPAddr: addr, BundleDir: dir}, (&testServerLog{}).logger())
	}()

	client := testServeClient()
	deadline := time.After(testServeWait)
	var resp *http.Response
	for resp == nil {
		r, err := client.Get("http://" + addr + "/api/v1/environments")
		if err == nil {
			resp = r
			break
		}
		select {
		case runErr := <-done:
			t.Fatalf("RunServer returned early: %v", runErr)
		case <-deadline:
			t.Fatalf("no answer: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	apitest.CheckResponse(t, "listEnvironments", resp.StatusCode, resp.Header, body)
	var l api.EnvironmentList
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	if got := testServerEnvironmentNames(l.Items); resp.StatusCode != http.StatusOK || !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("status %d, environments %v, want 200 and [one two]", resp.StatusCode, got)
	}
	cancel()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("RunServer returned %v, want nil", err)
	}
}

func TestRunServerWithDoneContext(t *testing.T) {
	dir := testServeDir(t, map[string][]byte{"one.json": testMarshal(t, testValidBundle(t))})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		done <- RunServer(ctx, config.Server{HTTPAddr: testServeFreeAddr(t), BundleDir: dir}, (&testServerLog{}).logger())
	}()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("RunServer returned %v, want nil", err)
	}
}
