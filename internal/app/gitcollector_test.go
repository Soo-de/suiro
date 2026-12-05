package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/gitcollector"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const testGitHeartbeat = 100 * time.Millisecond

func testGitNewService(t *testing.T, r gitcollector.SourceReader) *gitcollector.Service {
	t.Helper()
	svc, err := gitcollector.NewService(gitcollector.ServiceConfig{
		Reader: r, PollInterval: 30 * time.Second, Heartbeat: testGitHeartbeat, Workers: 2,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(svc.Close)
	return svc
}

// testGitServeService serves svc behind newGitCollectorServer and returns its address.
func testGitServeService(t *testing.T, svc *gitcollector.Service) string {
	t.Helper()
	srv, err := newGitCollectorServer(svc, testGRPCLimit)
	if err != nil {
		t.Fatalf("newGitCollectorServer: %v", err)
	}
	ln := testListen(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	logs := &testLogBuf{}
	stop := grpcStop{timeout: 10 * time.Second, release: svc.Close, cutOff: "stop cut off running calls"}
	go func() { done <- serveGRPCWith(ctx, ln, srv, stop, testNewLogger(logs)) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			_ = err
		case <-time.After(15 * time.Second):
			t.Error("serveGRPCWith did not return at cleanup")
		}
	})
	return ln.Addr().String()
}

func testGitWantCode(t *testing.T, what string, err error, code codes.Code, msg string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: nil error, want code %v", what, code)
	}
	if errors.Is(err, rpc.ErrUnknownSource) || errors.Is(err, rpc.ErrNoCompleteRead) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%s: %v is a sentinel or context error", what, err)
	}
	if got := status.Code(err); got != code {
		t.Errorf("%s: code %v (%v), want %v", what, got, err, code)
	}
	if msg != "" {
		got := ""
		var gs interface{ GRPCStatus() *status.Status }
		if errors.As(err, &gs) {
			got = gs.GRPCStatus().Message()
		}
		if got != msg {
			t.Errorf("%s: message %q, want %q", what, got, msg)
		}
	}
}

func TestGitServiceOverGRPCMatchesInProcess(t *testing.T) {
	list := []model.Source{testGitSource("shop/web"), testGitSource("shop/api")}
	ids := []model.SourceID{"shop/web", "shop/api"}
	sha := testGitSHA('a')

	svc1 := testGitNewService(t, testNewGitReader(sha, false))
	svc2 := testGitNewService(t, testNewGitReader(sha, false))
	client := testGitCollectorClient(t, testGitServeService(t, svc2))

	direct := testGitStartWatch(t, svc1, list).untilConnected(t, ids...)
	wire := testGitStartWatch(t, client, list).untilConnected(t, ids...)
	for _, id := range ids {
		if !reflect.DeepEqual(direct[id], wire[id]) {
			t.Errorf("last status of %s differs:\n in process %+v\n over gRPC  %+v", id, direct[id], wire[id])
		}
		key := model.ReadKey{Source: id}
		want, err1 := svc1.GetSnapshot(context.Background(), key)
		got, err2 := client.GetSnapshot(context.Background(), key)
		if err1 != nil || err2 != nil {
			t.Fatalf("GetSnapshot(%s): %v, %v", id, err1, err2)
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("snapshot of %s differs:\n in process %+v\n over gRPC  %+v", id, want, got)
		}
	}
}

func TestGitServiceOverGRPCSentinelsAndRefresh(t *testing.T) {
	reader := testNewGitReader(testGitSHA('b'), true)
	svc := testGitNewService(t, reader)
	client := testGitCollectorClient(t, testGitServeService(t, svc))
	ctx := context.Background()

	if _, err := client.GetSnapshot(ctx, model.ReadKey{Source: "shop/web"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot before any Watch = %v, want ErrUnknownSource", err)
	}
	w := testGitStartWatch(t, client, []model.Source{testGitSource("shop/web")})
	testGitWaitReadAt(t, reader, "shop/web")
	if _, err := client.GetSnapshot(ctx, model.ReadKey{Source: "shop/other"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot of an unwatched source = %v, want ErrUnknownSource", err)
	}
	if snap, err := client.GetSnapshot(ctx, model.ReadKey{Source: "shop/web"}); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot while ReadAt is held = %v (%+v), want ErrNoCompleteRead", err, snap)
	}
	if err := client.Refresh(ctx, "shop/other"); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("Refresh of an unknown ID = %v, want ErrUnknownSource", err)
	}
	close(reader.release)
	w.untilConnected(t, "shop/web")
	for len(reader.readAt) > 0 {
		<-reader.readAt
	}
	if err := client.Refresh(ctx, "shop/web"); err != nil {
		t.Fatalf("Refresh of a known ID = %v, want nil", err)
	}
	testGitWaitReadAt(t, reader, "shop/web")
}

func TestGitServiceOverGRPCRejectsForeignKindList(t *testing.T) {
	svc := testGitNewService(t, testNewGitReader(testGitSHA('c'), false))
	addr := testGitServeService(t, svc)
	first := testGitStartWatch(t, testGitCollectorClient(t, addr), []model.Source{testGitSource("shop/web")})
	first.next(t)

	foreign := model.Source{ID: "aws/dev", Kind: model.SourceAWS, AWS: &model.AWSSource{Region: "eu-west-1", VPCID: "vpc-1"}}
	second := testGitStartWatch(t, testGitCollectorClient(t, addr), []model.Source{testGitSource("shop/api"), foreign})
	testGitWantCode(t, "Watch with an aws source", second.result(t), codes.InvalidArgument, "watch list rejected")
	if len(second.statuses) != 0 {
		t.Errorf("the rejected Watch emitted %d statuses", len(second.statuses))
	}
	// The first Watch is untouched: heartbeats keep coming.
	for range 3 {
		first.next(t)
	}
	select {
	case err := <-first.done:
		t.Errorf("first Watch ended with %v", err)
	default:
	}
}

func TestGitServiceOverGRPCSecondWatchReplacesFirst(t *testing.T) {
	svc := testGitNewService(t, testNewGitReader(testGitSHA('d'), false))
	addr := testGitServeService(t, svc)
	first := testGitStartWatch(t, testGitCollectorClient(t, addr), []model.Source{testGitSource("shop/web")})
	first.next(t)
	second := testGitStartWatch(t, testGitCollectorClient(t, addr), []model.Source{testGitSource("shop/api")})
	second.next(t)
	testGitWantCode(t, "replaced Watch", first.result(t), codes.Aborted, "watch replaced by a newer one")
	second.next(t)
	select {
	case err := <-second.done:
		t.Errorf("second Watch ended with %v", err)
	default:
	}
}

func TestGitServiceOverGRPCClose(t *testing.T) {
	svc := testGitNewService(t, testNewGitReader(testGitSHA('e'), false))
	client := testGitCollectorClient(t, testGitServeService(t, svc))
	w := testGitStartWatch(t, client, []model.Source{testGitSource("shop/web")})
	w.next(t)

	svc.Close()
	testGitWantCode(t, "Watch after Close", w.result(t), codes.Unavailable, "collector closed")
	_, err := client.GetSnapshot(context.Background(), model.ReadKey{Source: "shop/web"})
	testGitWantCode(t, "GetSnapshot after Close", err, codes.Unavailable, "collector closed")
	testGitWantCode(t, "Refresh after Close", client.Refresh(context.Background(), "shop/web"), codes.Unavailable, "collector closed")
}

// testGitBlocked is an rpc.Collector whose Watch ignores both its ctx and
// any release: it returns only when unblock is closed.
type testGitBlocked struct {
	entered chan struct{}
	unblock chan struct{}
}

func (b *testGitBlocked) Watch(context.Context, []model.Source, func(model.SourceStatus)) error {
	close(b.entered)
	<-b.unblock
	return nil
}

func (b *testGitBlocked) GetSnapshot(context.Context, model.ReadKey) (model.Snapshot, error) {
	return model.Snapshot{}, rpc.ErrUnknownSource
}

func (b *testGitBlocked) Refresh(context.Context, model.SourceID) error { return rpc.ErrUnknownSource }

func TestGitStopEndsAnOpenWatchWithoutCutOff(t *testing.T) {
	svc := testGitNewService(t, testNewGitReader(testGitSHA('f'), false))
	srv, err := newGitCollectorServer(svc, testGRPCLimit)
	if err != nil {
		t.Fatal(err)
	}
	ln := testListen(t)
	addr := ln.Addr().String()
	var released atomic.Int32
	stop := grpcStop{
		timeout: 10 * time.Second,
		release: func() { released.Add(1); svc.Close() },
		cutOff:  "stop cut off running calls",
	}
	logs := &testLogBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveGRPCWith(ctx, ln, srv, stop, testNewLogger(logs)) }()

	w := testGitStartWatch(t, testGitCollectorClient(t, addr), []model.Source{testGitSource("shop/web")})
	w.next(t)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serveGRPCWith = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveGRPCWith did not return within 5s")
	}
	testGitWantCode(t, "Watch at stop", w.result(t), codes.Unavailable, "")
	if n := released.Load(); n != 1 {
		t.Errorf("release ran %d times, want 1", n)
	}
	if logs.find(t, "stop cut off running calls") != nil {
		t.Error("the stop was cut off")
	}
	wantRefused(t, addr)
}

func TestGitStopCutsOffACollectorThatIgnoresRelease(t *testing.T) {
	blocked := &testGitBlocked{entered: make(chan struct{}), unblock: make(chan struct{})}
	t.Cleanup(func() { close(blocked.unblock) })
	srv, err := newGitCollectorServer(blocked, testGRPCLimit)
	if err != nil {
		t.Fatal(err)
	}
	ln := testListen(t)
	logs := &testLogBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	stop := grpcStop{timeout: time.Second, release: func() {}, cutOff: "stop cut off running calls"}
	go func() { done <- serveGRPCWith(ctx, ln, srv, stop, testNewLogger(logs)) }()

	testGitStartWatch(t, testGitCollectorClient(t, ln.Addr().String()), nil)
	select {
	case <-blocked.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the Collector's Watch was never entered")
	}
	began := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serveGRPCWith = %v, want nil", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("serveGRPCWith did not return")
	}
	if d := time.Since(began); d < 900*time.Millisecond || d > 5*time.Second {
		t.Errorf("stop took %v, want about 1s", d)
	}
	line := logs.find(t, "stop cut off running calls")
	if line == nil {
		t.Fatal("no cut-off warning logged")
	}
	if line["level"] != "WARN" {
		t.Errorf("cut-off line level = %v, want WARN", line["level"])
	}
}

// testGitAppID appears nowhere else, so any output holding it leaks the App ID.
const testGitAppID = "app-id-7e-marker"

func testGitConfig(t *testing.T) config.GitCollector {
	t.Helper()
	return config.GitCollector{
		Limits:           config.Limits{ObjectLimit: 1000, MessageLimit: testGRPCLimit},
		GRPCAddr:         "127.0.0.1:0",
		RendererAddr:     testGitFreeAddr(t),
		GitHubAppID:      testGitAppID,
		GitHubAppKeyFile: testGitKeyFile(t),
		FileLimit:        1 << 20,
		ArchiveLimit:     1 << 24,
		ReadTimeout:      10 * time.Second,
		PollInterval:     30 * time.Second,
		Heartbeat:        time.Second,
		ReadWorkers:      1,
	}
}

// testGitFreeAddr returns a loopback address nothing listens on.
func testGitFreeAddr(t *testing.T) string {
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

func TestRunGitCollectorServesAndStops(t *testing.T) {
	cfg := testGitConfig(t)
	logs := &testLogBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunGitCollector(ctx, cfg, testNewLogger(logs)) }()

	if line := logs.waitFor(t, "starting"); line["grpc_addr"] != "127.0.0.1:0" {
		t.Errorf("starting line grpc_addr = %v, want 127.0.0.1:0", line["grpc_addr"])
	}
	addr, _ := logs.waitFor(t, "serving")["addr"].(string)
	if !strings.HasPrefix(addr, "127.0.0.1:") || addr == "127.0.0.1:0" {
		t.Fatalf("serving addr = %q, want a bound loopback address", addr)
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
	client := testGitCollectorClient(t, addr)
	if _, err := client.GetSnapshot(context.Background(), model.ReadKey{Source: "shop/web"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot = %v, want ErrUnknownSource", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("RunGitCollector = %v, want nil", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunGitCollector did not return")
	}
	wantRefused(t, addr)
	var all strings.Builder
	for _, l := range logs.lines(t) {
		fmt.Fprint(&all, l)
	}
	testGitNoKey(t, "the log", all.String())
	if strings.Contains(all.String(), testGitAppID) {
		t.Error("the log holds the App ID")
	}
}

func TestRunGitCollectorStartupErrors(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalECPrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "MARKERWORD"
	missing := filepath.Join(t.TempDir(), "absent-key")
	cases := []struct {
		name   string
		mod    func(*config.GitCollector)
		prefix string
		has    string
		lacks  string
	}{
		{"missing key file", func(c *config.GitCollector) { c.GitHubAppKeyFile = missing }, "github app key: ", missing, ""},
		{"plain text key file", func(c *config.GitCollector) {
			c.GitHubAppKeyFile = testGitWriteFile(t, []byte("this is "+marker+" and not a key\n"))
		}, "github app key: ", "", marker},
		{"EC key file", func(c *config.GitCollector) {
			c.GitHubAppKeyFile = testGitWriteFile(t, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER}))
		}, "github app key: ", "", ""},
		{"empty app ID", func(c *config.GitCollector) { c.GitHubAppID = "" }, "github app: ", "", ""},
		{"bad host", func(c *config.GitCollector) { c.GitHubHost = "bad host" }, "github app: githubapp: Config.Host: ", "", ""},
		{"plain http API URL", func(c *config.GitCollector) { c.GitHubAPIURL = "http://example.com" }, "github app: ", "", ""},
		{"zero message limit", func(c *config.GitCollector) { c.MessageLimit = 0 }, "renderer client: ", "", ""},
		{"read timeout 5m", func(c *config.GitCollector) { c.ReadTimeout = 5 * time.Minute }, "git reader: ", "", ""},
		{"poll interval 10s", func(c *config.GitCollector) { c.PollInterval = 10 * time.Second }, "git collector service: ", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := testGitConfig(t)
			// A held address: an early bind would fail with address in use, not the expected prefix.
			cfg.GRPCAddr = testListen(t).Addr().String()
			c.mod(&cfg)
			logs := &testLogBuf{}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := RunGitCollector(ctx, cfg, testNewLogger(logs))
			if err == nil {
				t.Fatal("RunGitCollector returned nil")
			}
			if !strings.HasPrefix(err.Error(), c.prefix) {
				t.Errorf("error %q does not start with %q", err, c.prefix)
			}
			if c.has != "" && !strings.Contains(err.Error(), c.has) {
				t.Errorf("error %q does not contain %q", err, c.has)
			}
			if c.lacks != "" && strings.Contains(err.Error(), c.lacks) {
				t.Errorf("error %q contains %q", err, c.lacks)
			}
			testGitNoKey(t, "the error", err.Error())
			if logs.find(t, "serving") != nil {
				t.Error("the program logged serving")
			}
		})
	}
}

func TestRunGitCollectorAddressInUse(t *testing.T) {
	cfg := testGitConfig(t)
	taken := testListen(t)
	cfg.GRPCAddr = taken.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	logs := &testLogBuf{}
	if err := RunGitCollector(ctx, cfg, testNewLogger(logs)); err == nil {
		t.Error("RunGitCollector returned nil on an address in use")
	} else {
		testGitNoKey(t, "the error", err.Error())
	}
}

func TestRunGitCollectorTakesTheConfiguredMessageLimit(t *testing.T) {
	cfg := testGitConfig(t)
	cfg.MessageLimit = 4 << 20
	logs := &testLogBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunGitCollector(ctx, cfg, testNewLogger(logs)) }()
	addr, _ := logs.waitFor(t, "serving")["addr"].(string)

	// Three 1 MiB keys: over W of a 1 MiB limit, under W of 4 MiB.
	src := testGitSource("shop/web")
	for _, c := range "abc" {
		src.KeptTagKeys = append(src.KeptTagKeys, strings.Repeat(string(c), 1<<20))
	}
	client, err := rpc.NewCollectorClient(addr, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	w := testGitStartWatch(t, client, []model.Source{src})
	if s := w.next(t); s.Source != src.ID || s.State != model.SourceConnecting {
		t.Errorf("first status = %+v, want connecting for %s", s, src.ID)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("RunGitCollector = %v, want nil", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunGitCollector did not return")
	}
}
