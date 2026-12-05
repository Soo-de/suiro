package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	testMsgLimit = 64 << 20
	// testAppID appears nowhere else, so any output holding it leaks the App ID.
	testAppID = "app-id-7e-marker"
)

var (
	testBinOnce sync.Once
	testBinPath string
	testBinErr  error
)

// testBinary builds the program once per test binary.
func testBinary(t *testing.T) string {
	t.Helper()
	testBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "git-collector-bin")
		if err != nil {
			testBinErr = err
			return
		}
		testBinPath = filepath.Join(dir, "git-collector")
		cmd := exec.Command("go", "build", "-trimpath", "-o", testBinPath, ".") //nolint:gosec // output path is a temp dir
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			testBinErr = errors.New("go build: " + err.Error() + "\n" + string(out))
		}
	})
	if testBinErr != nil {
		t.Fatal(testBinErr)
	}
	return testBinPath
}

// testKey writes a generated key 0600 and returns its path and lines.
func testKey(t *testing.T) (string, []string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	path := filepath.Join(t.TempDir(), "app-key")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return path, lines
}

// safeBuf is an output sink that is safe to read while the program writes.
type safeBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// line returns the first JSON line with message msg.
func (b *safeBuf) line(msg string) map[string]any {
	for _, l := range strings.Split(b.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["msg"] == msg {
			return m
		}
	}
	return nil
}

func freeAddr(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestProgramServesAndStopsOnSIGTERM(t *testing.T) {
	bin := testBinary(t)
	keyPath, keyLines := testKey(t)
	var stdout, stderr safeBuf
	cmd := exec.Command(bin) //nolint:gosec // the binary this test just built
	cmd.Env = []string{
		"SUIRO_GRPC_ADDR=127.0.0.1:0",
		"SUIRO_GITHUB_APP_ID=" + testAppID,
		"SUIRO_GITHUB_APP_KEY_FILE=" + keyPath,
		"SUIRO_RENDERER_ADDR=" + freeAddr(t),
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case err := <-exited:
			_ = err
		case <-time.After(5 * time.Second):
		}
	})

	var addr string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if l := stdout.line("serving"); l != nil {
			addr, _ = l["addr"].(string)
			break
		}
		select {
		case err := <-exited:
			t.Fatalf("program exited early: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") || addr == "127.0.0.1:0" {
		t.Fatalf("serving addr = %q, want a bound 127.0.0.1 address", addr)
	}

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, svc := range []string{"", "suiro.v1.CollectorService"} {
		resp, err := grpc_health_v1.NewHealthClient(conn).Check(context.Background(), &grpc_health_v1.HealthCheckRequest{Service: svc})
		if err != nil || resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			t.Errorf("health %q = %v, %v, want SERVING", svc, resp.GetStatus(), err)
		}
	}

	client, err := rpc.NewCollectorClient(addr, testMsgLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	emitted := make(chan model.SourceStatus, 8)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- client.Watch(context.Background(), nil, func(s model.SourceStatus) { emitted <- s })
	}()

	ctx := context.Background()
	if _, err := client.GetSnapshot(ctx, model.ReadKey{Source: "shop/web"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot = %v, want ErrUnknownSource", err)
	}
	if err := client.Refresh(ctx, "shop/web"); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("Refresh = %v, want ErrUnknownSource", err)
	}
	select {
	case err := <-watchDone:
		t.Fatalf("Watch with an empty list ended with %v", err)
	case s := <-emitted:
		t.Fatalf("Watch with an empty list emitted %+v", s)
	default:
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("program exit: %v, want status 0\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("program did not exit within 15s of SIGTERM")
	}
	select {
	case err := <-watchDone:
		if status.Code(err) != codes.Unavailable ||
			errors.Is(err, rpc.ErrUnknownSource) || errors.Is(err, rpc.ErrNoCompleteRead) ||
			errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Watch = %v, want an UNAVAILABLE error that is no sentinel or context error", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("Watch did not return after the program exited")
	}
	if strings.Contains(stdout.String(), "stop cut off running calls") {
		t.Error("stdout has a cut-off line")
	}
	for _, out := range []string{stdout.String(), stderr.String()} {
		if strings.Contains(out, testAppID) {
			t.Error("program output holds the App ID")
		}
		for _, l := range keyLines {
			if strings.Contains(out, l) {
				t.Error("program output holds a line of the key file")
				break
			}
		}
	}
}

func TestProgramWithoutKeyFileExitsWithTwo(t *testing.T) {
	bin := testBinary(t)
	var stdout, stderr safeBuf
	cmd := exec.Command(bin) //nolint:gosec // the binary this test just built
	cmd.Env = []string{
		"SUIRO_GRPC_ADDR=127.0.0.1:0",
		"SUIRO_GITHUB_APP_ID=" + testAppID,
		"SUIRO_RENDERER_ADDR=" + freeAddr(t),
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("exit = %v, want status 2", err)
	}
	if !strings.Contains(stderr.String(), "SUIRO_GITHUB_APP_KEY_FILE") {
		t.Errorf("stderr %q does not name SUIRO_GITHUB_APP_KEY_FILE", stderr.String())
	}
}

func TestProgramTakesTheConfiguredMessageLimit(t *testing.T) {
	bin := testBinary(t)
	keyPath, _ := testKey(t)
	var stdout, stderr safeBuf
	cmd := exec.Command(bin) //nolint:gosec // the binary this test just built
	cmd.Env = []string{
		"SUIRO_GRPC_ADDR=127.0.0.1:0",
		"SUIRO_GITHUB_APP_ID=" + testAppID,
		"SUIRO_GITHUB_APP_KEY_FILE=" + keyPath,
		"SUIRO_RENDERER_ADDR=" + freeAddr(t),
		"SUIRO_MESSAGE_LIMIT_MIB=4",
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case err := <-exited:
			_ = err
		case <-time.After(5 * time.Second):
		}
	})

	var addr string
	deadline := time.Now().Add(15 * time.Second)
	for addr == "" && time.Now().Before(deadline) {
		if l := stdout.line("serving"); l != nil {
			addr, _ = l["addr"].(string)
			break
		}
		select {
		case err := <-exited:
			t.Fatalf("program exited early: %v\nstderr: %s", err, stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if addr == "" {
		t.Fatal("program never logged serving")
	}

	// Three 1 MiB keys: over W of a 1 MiB limit, under W of 4 MiB.
	src := model.Source{
		ID: "shop/web", Kind: model.SourceGit, Environment: "dev",
		Git: &model.GitSource{RepoURL: "https://github.com/acme/web", Path: "deploy", TargetRevision: "main", Render: model.RenderPlain},
	}
	for _, c := range "abc" {
		src.KeptTagKeys = append(src.KeptTagKeys, strings.Repeat(string(c), 1<<20))
	}
	client, err := rpc.NewCollectorClient(addr, testMsgLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	emitted := make(chan model.SourceStatus, 8)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- client.Watch(ctx, []model.Source{src}, func(s model.SourceStatus) { emitted <- s })
	}()
	select {
	case s := <-emitted:
		if s.Source != src.ID || s.State != model.SourceConnecting {
			t.Errorf("first status = %+v, want connecting for %s", s, src.ID)
		}
	case err := <-watchDone:
		t.Fatalf("Watch ended with %v, want the list accepted", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no status within 10s")
	}
	cancel()
	watchErr := <-watchDone
	_ = watchErr

	if strings.Contains(stdout.String()+stderr.String(), testAppID) {
		t.Error("program output holds the App ID")
	}
}
