package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	testSource = model.SourceID("git:shop/web")
	// testDefaultMessageLimit is SUIRO_MESSAGE_LIMIT_MIB's default of 64 MiB.
	testDefaultMessageLimit = 64 << 20
)

// testGoCommand finds the go command the way the running toolchain does:
// go test puts its own GOROOT/bin first in PATH.
func testGoCommand(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("no go command in PATH: %v", err)
	}
	return path
}

// testProgram is the built renderer, started.
type testProgram struct {
	cmd    *exec.Cmd
	addr   string
	tmpDir string
	exited chan error
}

func testBuildRenderer(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "renderer")
	build := exec.CommandContext( //nolint:gosec // the go command found by testGoCommand, fixed arguments
		context.Background(), testGoCommand(t), "build", "-trimpath", "-ldflags", "-s -w", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// testStartRenderer starts the program on a loopback port with TMPDIR in a
// test directory and waits for its "serving" line.
func testStartRenderer(t *testing.T, bin string) *testProgram {
	t.Helper()
	p := &testProgram{tmpDir: t.TempDir(), exited: make(chan error, 1)}
	p.cmd = exec.CommandContext(context.Background(), bin)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SUIRO_") && !strings.HasPrefix(kv, "TMPDIR=") {
			env = append(env, kv)
		}
	}
	p.cmd.Env = append(env, "SUIRO_GRPC_ADDR=127.0.0.1:0", "TMPDIR="+p.tmpDir)
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	var stderr strings.Builder
	var stderrMu sync.Mutex
	p.cmd.Stderr = writerFunc(func(b []byte) (int, error) {
		stderrMu.Lock()
		defer stderrMu.Unlock()
		return stderr.Write(b)
	})
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	serving := make(chan string, 1)
	var logMu sync.Mutex
	var logText strings.Builder
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			logMu.Lock()
			logText.WriteString(sc.Text() + "\n")
			logMu.Unlock()
			var line map[string]any
			if json.Unmarshal(sc.Bytes(), &line) == nil && line["msg"] == "serving" {
				if addr, ok := line["addr"].(string); ok {
					select {
					case serving <- addr:
					default:
					}
				}
			}
		}
		p.exited <- p.cmd.Wait()
	}()
	// Killing a process that already exited is a harmless error.
	t.Cleanup(func() { _ = p.cmd.Process.Kill() })

	select {
	case p.addr = <-serving:
	case err := <-p.exited:
		stderrMu.Lock()
		defer stderrMu.Unlock()
		logMu.Lock()
		defer logMu.Unlock()
		t.Fatalf("the program exited before serving: %v\nstdout:\n%s\nstderr:\n%s", err, logText.String(), stderr.String())
	case <-time.After(30 * time.Second):
		t.Fatal("no \"serving\" line within 30s")
	}
	if !strings.HasPrefix(p.addr, "127.0.0.1:") || strings.HasSuffix(p.addr, ":0") {
		t.Fatalf("serving addr = %q, want the real 127.0.0.1 address", p.addr)
	}
	return p
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func TestRendererProgram(t *testing.T) {
	bin := testBuildRenderer(t)
	p := testStartRenderer(t, bin)

	select {
	case err := <-p.exited:
		t.Fatalf("the program exited after serving: %v", err)
	default:
	}

	client, err := rpc.NewRendererClient(p.addr, testDefaultMessageLimit)
	if err != nil {
		t.Fatalf("NewRendererClient: %v", err)
	}
	defer func() { _ = client.Close() }()

	t.Run("plain", func(t *testing.T) {
		const policy = "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: deny-all\nspec:\n  podSelector: {}\n  policyTypes: [Ingress]\n"
		res, err := client.Render(context.Background(), rpc.RenderRequest{
			Source: testSource, Kind: model.RenderPlain, Path: "app", Namespace: "shop",
			Files: []rpc.File{{Path: "app/netpol.yaml", Content: []byte(policy)}},
		})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		wantNetworkPolicy(t, res, "deny-all", "app/netpol.yaml")
	})

	t.Run("helm", func(t *testing.T) {
		const chart = "apiVersion: v2\nname: shop\nversion: 0.1.0\n"
		const tmpl = "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: {{ .Release.Name }}-deny\nspec:\n  podSelector: {}\n  policyTypes: [Ingress]\n"
		res, err := client.Render(context.Background(), rpc.RenderRequest{
			Source: testSource, Kind: model.RenderHelm, Path: "chart", Namespace: "shop",
			Helm: &model.HelmSource{ReleaseName: "web"},
			Files: []rpc.File{
				{Path: "chart/Chart.yaml", Content: []byte(chart)},
				{Path: "chart/templates/netpol.yaml", Content: []byte(tmpl)},
			},
		})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		wantNetworkPolicy(t, res, "web-deny", "chart/templates/netpol.yaml")
	})

	t.Run("health", func(t *testing.T) {
		cc, err := grpc.NewClient(p.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatalf("grpc.NewClient: %v", err)
		}
		defer func() { _ = cc.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		resp, err := grpc_health_v1.NewHealthClient(cc).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		if resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			t.Errorf("health = %v, want SERVING", resp.GetStatus())
		}
	})

	t.Run("SIGTERM", func(t *testing.T) {
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("SIGTERM: %v", err)
		}
		select {
		case err := <-p.exited:
			var exitErr *exec.ExitError
			if err != nil {
				if errors.As(err, &exitErr) {
					t.Fatalf("exit status %d, want 0", exitErr.ExitCode())
				}
				t.Fatalf("wait: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the program did not exit within 15s of SIGTERM")
		}
		left, err := filepath.Glob(filepath.Join(p.tmpDir, "suiro-render-*"))
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if len(left) != 0 {
			t.Errorf("job directories left in TMPDIR: %v", left)
		}
	})
}

// wantNetworkPolicy checks a result of exactly one NetworkPolicy named name
// in namespace shop that came from file.
func wantNetworkPolicy(t *testing.T, res rpc.RenderResult, name, file string) {
	t.Helper()
	if len(res.Problems) != 0 {
		t.Errorf("problems = %+v, want none", res.Problems)
	}
	if len(res.Objects) != 1 {
		t.Fatalf("objects = %+v, want exactly one", res.Objects)
	}
	obj := res.Objects[0]
	if obj.Kind != model.KindNetworkPolicy {
		t.Errorf("Kind = %q, want %q", obj.Kind, model.KindNetworkPolicy)
	}
	if want := model.NewObjectKey(model.KindNetworkPolicy, "shop", name); obj.Key != want {
		t.Errorf("Key = %q, want %q", obj.Key, want)
	}
	if obj.Origin.File != file || obj.Origin.Source != testSource {
		t.Errorf("Origin = %+v, want file %q of %s", obj.Origin, file, testSource)
	}
	var body struct {
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(obj.Body, &body); err != nil {
		t.Fatalf("Body is not JSON: %v", err)
	}
	if !reflect.DeepEqual([2]string{body.Metadata.Name, body.Metadata.Namespace}, [2]string{name, "shop"}) {
		t.Errorf("Body metadata = %+v, want %s in shop", body.Metadata, name)
	}
}
