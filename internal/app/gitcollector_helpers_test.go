package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testGitKeyPEM is an RSA key generated once per test binary.
var (
	testGitKeyOnce sync.Once
	testGitKeyData []byte
)

func testGitKeyBytes(t testing.TB) []byte {
	t.Helper()
	testGitKeyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		testGitKeyData = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	})
	return testGitKeyData
}

// testGitKeyFile writes the generated key 0600 under a temp dir.
func testGitKeyFile(t *testing.T) string {
	t.Helper()
	return testGitWriteFile(t, testGitKeyBytes(t))
}

func testGitWriteFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app-key")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// testGitKeyLines returns every non-empty line of the generated key.
func testGitKeyLines(t testing.TB) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(string(testGitKeyBytes(t)), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// testGitNoKey fails when text holds any line of the generated key.
func testGitNoKey(t *testing.T, what, text string) {
	t.Helper()
	for _, l := range testGitKeyLines(t) {
		if strings.Contains(text, l) {
			t.Errorf("%s holds a line of the key file", what)
			return
		}
	}
}

func testGitSHA(c byte) string { return strings.Repeat(string(rune(c)), 40) }

var testGitEpoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testGitSource(id string) model.Source {
	return model.Source{
		ID:          model.SourceID(id),
		Kind:        model.SourceGit,
		Environment: "dev",
		Git: &model.GitSource{
			RepoURL:        "https://github.com/acme/" + strings.ReplaceAll(id, "/", "-"),
			Path:           "deploy",
			TargetRevision: "main",
			Render:         model.RenderPlain,
			Namespace:      "shop",
		},
	}
}

func testGitSnapshot(id model.SourceID, revision string) model.Snapshot {
	snap := model.Snapshot{
		Key:             model.ReadKey{Source: id},
		Revision:        revision,
		ContractVersion: 1,
		ReadStartedAt:   testGitEpoch,
		ReadFinishedAt:  testGitEpoch.Add(time.Second),
	}
	d, err := model.ComputeDigest(snap)
	if err != nil {
		panic(err)
	}
	snap.Digest = d
	return snap
}

// testGitReader is a gitcollector.SourceReader with fixed answers. Every
// ReadAt reaches readAt before it answers; with hold set, it then waits for
// release (or its ctx).
type testGitReader struct {
	sha     string
	hold    bool
	release chan struct{}
	readAt  chan model.SourceID
}

func testNewGitReader(sha string, hold bool) *testGitReader {
	return &testGitReader{sha: sha, hold: hold, release: make(chan struct{}), readAt: make(chan model.SourceID, 4096)}
}

func (r *testGitReader) Resolve(context.Context, model.Source) (string, error) { return r.sha, nil }

func (r *testGitReader) ReadAt(ctx context.Context, src model.Source, revision string) (model.Snapshot, error) {
	r.readAt <- src.ID
	if r.hold {
		select {
		case <-r.release:
		case <-ctx.Done():
			return model.Snapshot{}, ctx.Err()
		}
	}
	return testGitSnapshot(src.ID, revision), nil
}

// testGitWaitReadAt waits for one ReadAt of id.
func testGitWaitReadAt(t *testing.T, r *testGitReader, id model.SourceID) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case got := <-r.readAt:
			if got == id {
				return
			}
		case <-deadline:
			t.Fatalf("no ReadAt of %s within 10s", id)
		}
	}
}

func testGitCollectorClient(t *testing.T, addr string) *rpc.CollectorClient {
	t.Helper()
	c, err := rpc.NewCollectorClient(addr, testGRPCLimit)
	if err != nil {
		t.Fatalf("NewCollectorClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// testGitWatching is a client Watch in progress.
type testGitWatching struct {
	statuses chan model.SourceStatus
	done     chan error
	cancel   context.CancelFunc
}

func testGitStartWatch(t *testing.T, c rpc.Collector, list []model.Source) *testGitWatching {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &testGitWatching{statuses: make(chan model.SourceStatus, 4096), done: make(chan error, 1), cancel: cancel}
	go func() {
		w.done <- c.Watch(ctx, list, func(s model.SourceStatus) { w.statuses <- s })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-w.done:
			_ = err
		case <-time.After(15 * time.Second):
			t.Error("Watch did not return at cleanup")
		}
	})
	return w
}

// next returns the next status, failing after 10s.
func (w *testGitWatching) next(t *testing.T) model.SourceStatus {
	t.Helper()
	select {
	case s := <-w.statuses:
		return s
	case err := <-w.done:
		w.done <- err
		t.Fatalf("Watch returned %v while waiting for a status", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no status within 10s")
	}
	return model.SourceStatus{}
}

// result returns Watch's error, failing after 10s.
func (w *testGitWatching) result(t *testing.T) error {
	t.Helper()
	select {
	case err := <-w.done:
		w.done <- err
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not return within 10s")
	}
	return nil
}

// untilConnected reads statuses until every id shows connected and returns
// the last status per source.
func (w *testGitWatching) untilConnected(t *testing.T, ids ...model.SourceID) map[model.SourceID]model.SourceStatus {
	t.Helper()
	last := map[model.SourceID]model.SourceStatus{}
	for {
		s := w.next(t)
		last[s.Source] = s
		all := true
		for _, id := range ids {
			if last[id].State != model.SourceConnected {
				all = false
			}
		}
		if all {
			return last
		}
	}
}
