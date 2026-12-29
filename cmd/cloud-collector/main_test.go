package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	testMsgLimit = 64 << 20
	// testRoleMarker is in every role value, so any output holding it leaks one.
	testRoleMarker = "role-marker-7e"
	testAccount    = "123456789012"
)

var (
	testBinOnce sync.Once
	testBinDir  string
	testBinPath string
	testBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if testBinDir != "" {
		_ = os.RemoveAll(testBinDir)
	}
	os.Exit(code)
}

// testBinary builds the program once per test binary.
func testBinary(t *testing.T) string {
	t.Helper()
	testBinOnce.Do(func() {
		testBinDir, testBinErr = os.MkdirTemp("", "cloud-collector-bin")
		if testBinErr != nil {
			return
		}
		testBinPath = filepath.Join(testBinDir, "cloud-collector")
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

// testBuf is an output sink that is safe to read while the program writes.
type testBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *testBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *testBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *testBuf) records() []map[string]any {
	var out []map[string]any
	for _, l := range strings.Split(b.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// testCommand runs the program with env only, outside any cluster and with no
// AWS files or instance metadata of the machine in reach.
func testCommand(t *testing.T, env ...string) (*exec.Cmd, *testBuf, *testBuf) {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(testBinary(t)) //nolint:gosec // the binary this test just built
	cmd.Env = append([]string{
		"HOME=" + home,
		"AWS_CONFIG_FILE=" + filepath.Join(home, "no-config"),
		"AWS_SHARED_CREDENTIALS_FILE=" + filepath.Join(home, "no-credentials"),
		"AWS_EC2_METADATA_DISABLED=true",
		"SUIRO_GRPC_ADDR=127.0.0.1:0",
	}, env...)
	stdout, stderr := &testBuf{}, &testBuf{}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd, stdout, stderr
}

type testProgram struct {
	cmd            *exec.Cmd
	addr           string
	stdout, stderr *testBuf
	exited         chan error
}

// testStart runs the program and returns once it logs "serving".
func testStart(t *testing.T, env ...string) *testProgram {
	t.Helper()
	cmd, stdout, stderr := testCommand(t, env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &testProgram{cmd: cmd, stdout: stdout, stderr: stderr, exited: make(chan error, 1)}
	go func() {
		p.exited <- cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case err := <-p.exited:
			_ = err
		case <-time.After(5 * time.Second):
		}
	})
	deadline := time.After(15 * time.Second)
	for {
		for _, r := range stdout.records() {
			if r["msg"] == "serving" {
				p.addr, _ = r["addr"].(string)
				return p
			}
		}
		select {
		case err := <-p.exited:
			t.Fatalf("program exited early: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		case <-deadline:
			t.Fatalf("program never logged serving\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// stop sends SIGTERM and wants exit status 0.
func (p *testProgram) stop(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.exited:
		if err != nil {
			t.Errorf("program exit: %v, want status 0\nstdout: %s\nstderr: %s", err, p.stdout.String(), p.stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("program did not exit within 15s of SIGTERM")
	}
}

// testFails runs the program and returns its exit status and output; it fails
// the test if the program keeps running or exits 0.
func testFails(t *testing.T, env ...string) (int, string) {
	t.Helper()
	cmd, stdout, stderr := testCommand(t, env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("exit = %v, want a non-zero status", err)
		}
		return exit.ExitCode(), stdout.String() + stderr.String()
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		waitErr := <-done
		_ = waitErr
		t.Fatalf("program kept running, want a failed start\nstdout: %s", stdout.String())
		return 0, ""
	}
}

func testRolesFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roles.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Criterion 39.
func TestProgramServesOutsideAClusterAndStopsOnSIGTERM(t *testing.T) {
	p := testStart(t)
	if !strings.HasPrefix(p.addr, "127.0.0.1:") || p.addr == "127.0.0.1:0" {
		t.Fatalf("serving addr = %q, want a bound 127.0.0.1 address", p.addr)
	}
	warned := false
	for _, r := range p.stdout.records() {
		warned = warned || r["level"] == "WARN"
	}
	if !warned {
		t.Errorf("no warning outside a cluster: %s", p.stdout.String())
	}

	conn, err := grpc.NewClient(p.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, svc := range []string{"", "suiro.v1.CollectorService"} {
		resp, err := grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{Service: svc})
		if err != nil || resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			t.Errorf("health %q = %v, %v, want SERVING", svc, resp.GetStatus(), err)
		}
	}

	client, err := rpc.NewCollectorClient(p.addr, testMsgLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	emitted := make(chan model.SourceStatus, 8)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- client.Watch(ctx, nil, func(s model.SourceStatus) { emitted <- s })
	}()
	if _, err := client.GetSnapshot(ctx, model.ReadKey{Source: "cluster/lab"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot = %v, want ErrUnknownSource", err)
	}
	if err := client.Refresh(ctx, "cluster/lab"); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("Refresh = %v, want ErrUnknownSource", err)
	}
	select {
	case err := <-watchDone:
		t.Fatalf("Watch with an empty list ended with %v", err)
	case s := <-emitted:
		t.Fatalf("Watch with an empty list emitted %+v", s)
	case <-time.After(200 * time.Millisecond):
	}
	p.stop(t)
	select {
	case err := <-watchDone:
		_ = err
	case <-time.After(10 * time.Second):
		t.Error("Watch did not return after the program exited")
	}
}

// Criterion 39: a cluster source cannot be read outside a cluster.
func TestProgramOutsideAClusterFailsTheClusterSource(t *testing.T) {
	p := testStart(t)
	client, err := rpc.NewCollectorClient(p.addr, testMsgLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	src := model.Source{ID: "cluster/lab", Kind: model.SourceCluster, Environment: "lab", Cluster: &model.ClusterSource{}}
	statuses := make(chan model.SourceStatus, 64)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- client.Watch(ctx, []model.Source{src}, func(s model.SourceStatus) {
			select {
			case statuses <- s:
			default:
			}
		})
	}()
	for {
		select {
		case s := <-statuses:
			if s.State == model.SourceConnecting {
				continue
			}
			if s.State != model.SourceReadError || s.Reason != "" ||
				s.Message != "cloudcollector: not running in a Kubernetes cluster" {
				t.Errorf("status = %+v, want read-error, not running in a cluster", s)
			}
			p.stop(t)
			return
		case err := <-watchDone:
			t.Fatalf("Watch ended with %v", err)
		}
	}
}

// Criteria 39 and 40.
func TestProgramBadSettingExitsWithTwo(t *testing.T) {
	for _, c := range []struct{ key, value string }{
		{"SUIRO_CLOUD_POLL_INTERVAL", "29s"},
		{"SUIRO_CLOUD_READ_TIMEOUT", "0s"},
		{"SUIRO_CLOUD_READ_WORKERS", "0"},
	} {
		t.Run(c.key, func(t *testing.T) {
			code, out := testFails(t, c.key+"="+c.value)
			if code != 2 || !strings.Contains(out, c.key) {
				t.Errorf("exit %d, output %q, want 2 and the key", code, out)
			}
		})
	}
}

// Criterion 22 at program start.
func TestProgramBadRolesFileFailsTheStart(t *testing.T) {
	good := "arn:aws:iam::" + testAccount + ":role/" + testRoleMarker
	for _, c := range []struct {
		name, data string
		env        bool // the error may name the environment instead of the file
	}{
		{"bad ARN", "prod: arn:aws:iam::" + testAccount + ":user/" + testRoleMarker + "\n", true},
		{"a list", "- " + good + "\n", false},
		{"a nested map", "prod: {role: " + good + "}\n", true},
		{"duplicate key", "prod: " + good + "\nprod: " + good + "\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := testRolesFile(t, c.data)
			_, out := testFails(t, "AWS_REGION=eu-central-1", "SUIRO_AWS_ROLES_FILE="+path)
			if !strings.Contains(out, path) && (!c.env || !strings.Contains(out, "prod")) {
				t.Errorf("output %q names neither the environment nor the file", out)
			}
			if strings.Contains(out, testRoleMarker) || strings.Contains(out, testAccount) {
				t.Errorf("output %q holds a value of the file", out)
			}
		})
	}
	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "absent.yaml")
		_, out := testFails(t, "SUIRO_AWS_ROLES_FILE="+path)
		if !strings.Contains(out, path) {
			t.Errorf("output %q does not name the file", out)
		}
	})
}

// Criterion 24 at program start.
func TestProgramRolesWithoutRegionFailsTheStart(t *testing.T) {
	path := testRolesFile(t, "prod: arn:aws:iam::"+testAccount+":role/"+testRoleMarker+"\n")
	_, out := testFails(t, "SUIRO_AWS_ROLES_FILE="+path)
	if !strings.Contains(out, "AWS_REGION") {
		t.Errorf("output %q does not name AWS_REGION", out)
	}
	if strings.Contains(out, testRoleMarker) || strings.Contains(out, testAccount) {
		t.Errorf("output %q holds a value of the file", out)
	}
}

// Criteria 22 and 24: the accepted cases start.
func TestProgramStartsWithAGoodRolesFile(t *testing.T) {
	t.Run("a role and a region", func(t *testing.T) {
		path := testRolesFile(t, "prod: arn:aws:iam::"+testAccount+":role/"+testRoleMarker+"\n")
		p := testStart(t, "AWS_REGION=eu-central-1", "SUIRO_AWS_ROLES_FILE="+path)
		p.stop(t)
		if out := p.stdout.String() + p.stderr.String(); strings.Contains(out, testRoleMarker) || strings.Contains(out, testAccount) {
			t.Errorf("output %q holds a role", out)
		}
	})
	t.Run("empty file, no region", func(t *testing.T) {
		testStart(t, "SUIRO_AWS_ROLES_FILE="+testRolesFile(t, "")).stop(t)
	})
}
