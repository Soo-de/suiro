package app

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

// testHealthWant requires the health handler's own answer: the UI fallback
// sends neither this body nor no-store.
func testHealthWant(t *testing.T, url string, status int, body string) {
	t.Helper()
	gotStatus, hdr, got := fakeLiveGet(t, testServeClient(), url)
	if gotStatus != status || string(got) != body || hdr.Get("Cache-Control") != "no-store" {
		t.Errorf("GET %s: %d %q (Cache-Control %q), want %d %q and no-store",
			url, gotStatus, got, hdr.Get("Cache-Control"), status, body)
	}
}

func TestHealthServedInBundleMode(t *testing.T) {
	dir := testServeDir(t, map[string][]byte{"one.json": testMarshal(t, testValidBundle(t))})
	cfg := config.Server{HTTPAddr: testServeFreeAddr(t), BundleDir: dir}
	log := &testServerLog{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunServer(ctx, cfg, log.logger()) }()
	deadline := time.After(testServeWait)
	for len(log.records(t, "serving")) == 0 {
		select {
		case err := <-done:
			t.Fatalf("RunServer returned early: %v", err)
		case <-deadline:
			t.Fatal("RunServer never started serving")
		case <-time.After(5 * time.Millisecond):
		}
	}

	for _, path := range []string{"/livez", "/readyz"} {
		testHealthWant(t, "http://"+cfg.HTTPAddr+path, http.StatusOK, "ok\n")
	}
	cancel()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("RunServer returned %v, want nil", err)
	}
}

func TestHealthServedInLiveMode(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	for _, path := range []string{"/livez", "/readyz"} {
		testHealthWant(t, r.base+path, http.StatusOK, "ok\n")
	}
}

// testHealthProxy forwards TCP connections to the database until cut, so one
// server loses its database while the other tests keep theirs.
type testHealthProxy struct {
	ln net.Listener

	mu    sync.Mutex
	conns []net.Conn
	down  bool
}

// testHealthProxied starts a proxy to the database of databaseURL and returns
// the URL that goes through it.
func testHealthProxied(t *testing.T, databaseURL string) (string, *testHealthProxy) {
	t.Helper()
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	network, address := pgconn.NetworkAddress(cfg.Host, cfg.Port)
	p := &testHealthProxy{ln: testServeListen(t, "127.0.0.1:0")}
	t.Cleanup(p.cut)
	go p.accept(network, address)

	u.Host = p.ln.Addr().String()
	q := u.Query()
	// Either one would override the host above.
	q.Del("host")
	q.Del("port")
	u.RawQuery = q.Encode()
	return u.String(), p
}

func (p *testHealthProxy) accept(network, address string) {
	var d net.Dialer
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		server, err := d.DialContext(context.Background(), network, address)
		if err != nil {
			_ = client.Close()
			continue
		}
		p.mu.Lock()
		if p.down {
			_ = client.Close()
			_ = server.Close()
		} else {
			p.conns = append(p.conns, client, server)
			go testHealthPipe(client, server)
			go testHealthPipe(server, client)
		}
		p.mu.Unlock()
	}
}

func testHealthPipe(dst, src net.Conn) {
	// A cut connection ends the copy with an error, which is the point.
	_, _ = io.Copy(dst, src)
	_ = dst.Close()
}

// cut refuses new connections and closes the open ones.
func (p *testHealthProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	_ = p.ln.Close()
	for _, c := range p.conns {
		_ = c.Close()
	}
}

func TestHealthReadinessFollowsPostgres(t *testing.T) {
	databaseURL, proxy := testHealthProxied(t, pgtest.URL(t))
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.DatabaseURL = databaseURL
	r := testLiveStart(t, cfg)

	testHealthWant(t, r.base+"/readyz", http.StatusOK, "ok\n")
	proxy.cut()
	testHealthWant(t, r.base+"/readyz", http.StatusServiceUnavailable, "database unavailable\n")
	testHealthWant(t, r.base+"/livez", http.StatusOK, "ok\n")
}
