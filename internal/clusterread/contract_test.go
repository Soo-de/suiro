package clusterread_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/Soo-de/suiro/internal/clusterread"
	"github.com/Soo-de/suiro/internal/model"
)

// testSourceID is the ID of the cluster source of an environment.
const testSourceID model.SourceID = "cluster/prod"

// testNS is one namespace as the API server lists it: list items carry no
// apiVersion or kind.
func testNS(name, label string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"name":            name,
			"uid":             "uid-" + name,
			"resourceVersion": "100",
			"labels":          map[string]any{"kubernetes.io/metadata.name": name, "team": label},
			"annotations":     map[string]any{"note": "SENTINEL-annotation"},
		},
		"spec":   map[string]any{"finalizers": []any{"kubernetes"}},
		"status": map[string]any{"phase": "Active"},
	}
}

type testRequest struct {
	method, path, auth string
	query              map[string][]string
}

// testAPI is a fake API server. A list is served in pages; the continue token
// of page i is "page-i".
type testAPI struct {
	mu       sync.Mutex
	pages    [][]map[string]any
	requests []testRequest
	// override answers page i itself and reports true.
	override func(w http.ResponseWriter, r *http.Request, page int) bool

	srv *httptest.Server
}

func testNewAPI(t *testing.T, pages ...[]map[string]any) *testAPI {
	t.Helper()
	a := &testAPI{pages: pages}
	a.srv = httptest.NewTLSServer(a)
	t.Cleanup(func() {
		a.srv.CloseClientConnections()
		a.srv.Close()
	})
	return a
}

func (a *testAPI) set(pages ...[]map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pages = pages
}

func (a *testAPI) recorded() []testRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.requests)
}

func (a *testAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests = append(a.requests, testRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.URL.Query()})
	pages, override := a.pages, a.override
	a.mu.Unlock()
	page, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Query().Get("continue"), "page-"))
	if override != nil && override(w, r, page) {
		return
	}
	meta := map[string]any{"resourceVersion": "1000"}
	items := []map[string]any{}
	if page < len(pages) {
		items = append(items, pages[page]...)
	}
	if page+1 < len(pages) {
		meta["continue"] = "page-" + strconv.Itoa(page+1)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "v1", "kind": "NamespaceList", "metadata": meta, "items": items,
	})
}

// testStatus writes the Status object the API server answers errors with.
func testStatus(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "v1", "kind": "Status", "status": "Failure",
		"code": code, "reason": reason, "message": message,
	})
}

func (a *testAPI) config() *rest.Config {
	return &rest.Config{Host: a.srv.URL, TLSClientConfig: rest.TLSClientConfig{Insecure: true}}
}

func testReader(t *testing.T, cfg *rest.Config, timeout time.Duration) *clusterread.Reader {
	t.Helper()
	r, err := clusterread.NewReader(cfg, timeout)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	return r
}

func testRead(t *testing.T, a *testAPI) []model.Object {
	t.Helper()
	objects, err := testReader(t, a.config(), time.Minute).Read(context.Background(), testSourceID)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return objects
}

func testDigest(t *testing.T, objects []model.Object) model.Digest {
	t.Helper()
	d, err := model.ComputeDigest(model.Snapshot{Objects: objects})
	if err != nil {
		t.Fatalf("ComputeDigest: %v", err)
	}
	return d
}

// Criterion 13.
func TestReadSeveralPages(t *testing.T) {
	var want []string
	var pages [][]map[string]any
	n := 0
	for _, size := range []int{500, 500, 3} {
		var page []map[string]any
		for range size {
			// Descending names, so sorting is not the order of arrival.
			name := fmt.Sprintf("ns-%04d", 2000-n)
			n++
			page = append(page, testNS(name, "payments"))
			want = append(want, name)
		}
		pages = append(pages, page)
	}
	slices.Sort(want)
	a := testNewAPI(t, pages...)
	objects := testRead(t, a)

	if len(objects) != len(want) {
		t.Fatalf("%d objects, want %d", len(objects), len(want))
	}
	for i, o := range objects {
		key := model.NewObjectKey(model.KindNamespace, "", want[i])
		if o.Key != key || o.Kind != model.KindNamespace {
			t.Fatalf("object %d is %s %s, want %s %s", i, o.Kind, o.Key, model.KindNamespace, key)
		}
		if o.Origin != (model.Origin{Source: testSourceID}) {
			t.Fatalf("object %d origin = %+v, want only the source", i, o.Origin)
		}
	}
	var body map[string]any
	if err := json.Unmarshal(objects[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	for field := range body {
		if !slices.Contains([]string{"apiVersion", "kind", "metadata"}, field) {
			t.Errorf("body keeps %q: %s", field, objects[0].Body)
		}
	}
	meta, _ := body["metadata"].(map[string]any)
	for field := range meta {
		if field != "name" && field != "labels" {
			t.Errorf("body keeps metadata.%s: %s", field, objects[0].Body)
		}
	}
	if meta["name"] != want[0] {
		t.Errorf("metadata.name = %v, want %s", meta["name"], want[0])
	}
	labels, _ := meta["labels"].(map[string]any)
	if labels["team"] != "payments" || labels["kubernetes.io/metadata.name"] != want[0] || len(labels) != 2 {
		t.Errorf("labels = %v", labels)
	}

	requests := a.recorded()
	if len(requests) != 3 {
		t.Fatalf("%d requests, want 3", len(requests))
	}
	for i, r := range requests {
		if got := r.query["limit"]; !slices.Equal(got, []string{"500"}) {
			t.Errorf("request %d: limit = %v, want 500", i, got)
		}
		wantToken := ""
		if i > 0 {
			wantToken = "page-" + strconv.Itoa(i)
		}
		if got := strings.Join(r.query["continue"], ","); got != wantToken {
			t.Errorf("request %d: continue = %q, want %q", i, got, wantToken)
		}
	}
}

// Criterion 14.
func TestReadDigestFollowsLabelsOnly(t *testing.T) {
	a := testNewAPI(t, []map[string]any{testNS("alpha", "one")}, []map[string]any{testNS("beta", "two")})
	first := testDigest(t, testRead(t, a))

	alpha, beta := testNS("alpha", "one"), testNS("beta", "two")
	for _, ns := range []map[string]any{alpha, beta} {
		meta := ns["metadata"].(map[string]any)
		meta["resourceVersion"] = "999999"
		meta["annotations"] = map[string]any{"note": "changed", "other": "x"}
		ns["status"] = map[string]any{"phase": "Terminating"}
		ns["spec"] = map[string]any{}
	}
	a.set([]map[string]any{beta, alpha})
	if got := testDigest(t, testRead(t, a)); got != first {
		t.Errorf("digest changed with order, annotations, status and resourceVersion: %s, was %s", got, first)
	}

	a.set([]map[string]any{testNS("alpha", "one"), testNS("beta", "changed")})
	if got := testDigest(t, testRead(t, a)); got == first {
		t.Error("a changed label kept the digest")
	}
}

// Criterion 15.
func TestReadFailureOnSecondPage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   int
		reason string
	}{
		{"server error", 500, "InternalError"},
		{"expired continue token", 410, "Expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testNewAPI(t, []map[string]any{testNS("alpha", "one")}, []map[string]any{testNS("beta", "two")})
			a.override = func(w http.ResponseWriter, _ *http.Request, page int) bool {
				if page == 0 {
					return false
				}
				testStatus(w, tc.code, tc.reason, "SENTINEL-server-text 10.96.0.1:443")
				return true
			}
			objects, err := testReader(t, a.config(), time.Minute).Read(context.Background(), testSourceID)
			if err == nil {
				t.Fatalf("Read returned %d objects and no error", len(objects))
			}
			if len(objects) != 0 {
				t.Errorf("Read published %d objects with %v", len(objects), err)
			}
			want := "clusterread: the Kubernetes API answered " + tc.reason
			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
		})
	}
}

// testWantClean fails when err's text holds something from the server or an
// address.
func testWantClean(t *testing.T, err error, a *testAPI) {
	t.Helper()
	host, port, splitErr := net.SplitHostPort(strings.TrimPrefix(a.srv.URL, "https://"))
	if splitErr != nil {
		t.Fatal(splitErr)
	}
	for _, s := range []string{"SENTINEL", host, port, "http"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("error %q holds %q", err, s)
		}
	}
	if !strings.HasPrefix(err.Error(), "clusterread: ") {
		t.Errorf("error %q does not start with %q", err, "clusterread: ")
	}
}

// Criterion 16.
func TestReadErrors(t *testing.T) {
	const noAnswer = "clusterread: got no usable answer from the Kubernetes API (check the NetworkPolicy and the API server)"
	for _, tc := range []struct {
		name    string
		answer  func(w http.ResponseWriter, r *http.Request)
		timeout time.Duration
		is      error
		text    string
	}{
		{
			name:    "401",
			answer:  func(w http.ResponseWriter, _ *http.Request) { testStatus(w, 401, "Unauthorized", "SENTINEL") },
			timeout: time.Minute,
			is:      clusterread.ErrUnauthorized,
			text:    "clusterread: the Kubernetes API did not accept the service account token",
		},
		{
			name: "403",
			answer: func(w http.ResponseWriter, _ *http.Request) {
				testStatus(w, 403, "Forbidden", `namespaces is forbidden: User "SENTINEL" cannot list`)
			},
			timeout: time.Minute,
			is:      clusterread.ErrAccessDenied,
			text:    "clusterread: the cluster role does not allow listing namespaces",
		},
		{
			name: "500",
			answer: func(w http.ResponseWriter, _ *http.Request) {
				testStatus(w, 500, "InternalError", "SENTINEL etcd 10.0.0.7:2379")
			},
			timeout: time.Minute,
			text:    "clusterread: the Kubernetes API answered InternalError",
		},
		{
			name: "closed connection",
			answer: func(w http.ResponseWriter, _ *http.Request) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = conn.Close()
				}
			},
			timeout: time.Minute,
			text:    noAnswer,
		},
		{
			name: "no answer within the timeout",
			answer: func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
			},
			timeout: 200 * time.Millisecond,
			is:      clusterread.ErrReadTimeout,
			text:    "clusterread: the read did not finish within its time limit",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := testNewAPI(t)
			a.override = func(w http.ResponseWriter, r *http.Request, _ int) bool { tc.answer(w, r); return true }
			objects, err := testReader(t, a.config(), tc.timeout).Read(context.Background(), testSourceID)
			if err == nil || len(objects) != 0 {
				t.Fatalf("Read = %d objects, %v; want an error and none", len(objects), err)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("error %q is not %q", err, tc.is)
			}
			for _, other := range []error{clusterread.ErrAccessDenied, clusterread.ErrUnauthorized, clusterread.ErrReadTimeout} {
				if !errors.Is(tc.is, other) && errors.Is(err, other) {
					t.Errorf("error %q is also %q", err, other)
				}
			}
			if err.Error() != tc.text {
				t.Errorf("error = %q, want %q", err, tc.text)
			}
			testWantClean(t, err, a)
		})
	}
}

// Criterion 16: only a reason Kubernetes defines is named; any other is server
// text and counts as no known reason.
func TestReadStatusReason(t *testing.T) {
	const noAnswer = "clusterread: got no usable answer from the Kubernetes API (check the NetworkPolicy and the API server)"
	for _, tc := range []struct {
		name, reason, text string
		code               int
	}{
		{"not a Kubernetes reason", "dial tcp 10.0.0.1:6443 refused", noAnswer, 500},
		{"a Kubernetes reason", "ServiceUnavailable", "clusterread: the Kubernetes API answered ServiceUnavailable", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testNewAPI(t)
			a.override = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
				testStatus(w, tc.code, tc.reason, "SENTINEL-server-text")
				return true
			}
			objects, err := testReader(t, a.config(), time.Minute).Read(context.Background(), testSourceID)
			if err == nil || len(objects) != 0 {
				t.Fatalf("Read = %d objects, %v; want an error and none", len(objects), err)
			}
			if err.Error() != tc.text {
				t.Errorf("error = %q, want %q", err, tc.text)
			}
			testWantClean(t, err, a)
			for _, planted := range []string{"dial tcp", "10.0.0.1", "6443", "refused"} {
				if strings.Contains(err.Error(), planted) {
					t.Errorf("error %q holds %q", err, planted)
				}
			}
		})
	}
}

// testResetBody answers with headers and the start of a body, then resets the
// TCP connection.
func testResetBody(t *testing.T, w http.ResponseWriter) {
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Errorf("Hijack: %v", err)
		return
	}
	secured, ok := conn.(*tls.Conn)
	if !ok {
		t.Errorf("hijacked %T, want *tls.Conn", conn)
		return
	}
	tcp, ok := secured.NetConn().(*net.TCPConn)
	if !ok {
		t.Errorf("underlying %T, want *net.TCPConn", secured.NetConn())
		return
	}
	_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 4096\r\n\r\n" +
		`{"apiVersion":"v1","kind":"NamespaceList","items":[`)
	if err := buf.Flush(); err != nil {
		t.Errorf("Flush: %v", err)
	}
	// A reset discards unread data, so let the client take the headers first.
	time.Sleep(300 * time.Millisecond)
	// Closing the TCP connection itself with no linger sends RST, not an orderly end.
	if err := tcp.SetLinger(0); err != nil {
		t.Errorf("SetLinger: %v", err)
	}
	_ = tcp.Close()
}

// Criterion 16: a reset while the body is read. A library logger would write both
// addresses to stderr, so the read runs in a child process of the test binary:
// its stderr is its own, whatever parallel tests write.
func TestReadResetWritesNothingToStderr(t *testing.T) {
	const child = "SUIRO_TEST_CLUSTERREAD_RESET"
	if os.Getenv(child) == "1" {
		a := testNewAPI(t)
		a.override = func(w http.ResponseWriter, _ *http.Request, _ int) bool { testResetBody(t, w); return true }
		objects, err := testReader(t, a.config(), time.Minute).Read(context.Background(), testSourceID)
		if err == nil || len(objects) != 0 {
			t.Fatalf("Read = %d objects, %v; want an error and none", len(objects), err)
		}
		want := "clusterread: got no usable answer from the Kubernetes API (check the NetworkPolicy and the API server)"
		if err.Error() != want {
			t.Errorf("error = %q, want %q", err, want)
		}
		testWantClean(t, err, a)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v") //nolint:gosec // the test binary runs itself
	// GOCOVERDIR keeps a -cover build from warning on stderr.
	cmd.Env = append(os.Environ(), child+"=1", "GOCOVERDIR="+t.TempDir())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Errorf("child: %v\n%s", err, stdout.String())
	} else if !strings.Contains(stdout.String(), "--- PASS: "+t.Name()) {
		t.Errorf("child did not run the case:\n%s", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("the read wrote to stderr:\n%s", stderr.String())
	}
}

// Criterion 16: the caller's own cancellation and deadline.
func TestReadCallerContext(t *testing.T) {
	hang := func(started chan<- struct{}) func(http.ResponseWriter, *http.Request, int) bool {
		var once sync.Once
		return func(_ http.ResponseWriter, r *http.Request, _ int) bool {
			once.Do(func() { close(started) })
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return true
		}
	}
	t.Run("cancelled", func(t *testing.T) {
		a := testNewAPI(t)
		started := make(chan struct{})
		a.override = hang(started)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			<-started
			cancel()
		}()
		_, err := testReader(t, a.config(), time.Minute).Read(ctx, testSourceID)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Read = %v, want context.Canceled", err)
		}
		if errors.Is(err, clusterread.ErrReadTimeout) {
			t.Errorf("Read = %v: a cancellation is not the reader's timeout", err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		a := testNewAPI(t)
		a.override = hang(make(chan struct{}))
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := testReader(t, a.config(), time.Minute).Read(ctx, testSourceID)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Read = %v, want context.DeadlineExceeded", err)
		}
		if errors.Is(err, clusterread.ErrReadTimeout) {
			t.Errorf("Read = %v: the caller's deadline is not the reader's timeout", err)
		}
	})
}

// Criterion 17. client-go reads a token file again on its own clock, so this
// test waits in real time.
func TestReadFollowsTokenRotation(t *testing.T) {
	t.Parallel()
	// Built at run time; no token is written in the source.
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	a := testNewAPI(t, []map[string]any{testNS("alpha", "one")})
	cfg := a.config()
	cfg.BearerTokenFile = file
	r := testReader(t, cfg, time.Minute)

	read := func() string {
		if _, err := r.Read(context.Background(), testSourceID); err != nil {
			t.Fatalf("Read: %v", err)
		}
		requests := a.recorded()
		return requests[len(requests)-1].auth
	}
	if got := read(); got != "Bearer "+first {
		t.Fatalf("first request carries %q", got)
	}
	if err := os.WriteFile(file, []byte(second), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for read() != "Bearer "+second {
		if time.Now().After(deadline) {
			t.Fatal("no request carried the new token within 2 minutes")
		}
		time.Sleep(time.Second)
	}
}

// Criterion 17: the whole rest.Config is used, and it is a copy.
func TestNewReaderCopiesTheConfig(t *testing.T) {
	a := testNewAPI(t, []map[string]any{testNS("alpha", "one")})
	cfg := a.config()
	r := testReader(t, cfg, time.Minute)
	cfg.Host = "https://192.0.2.1:1"
	if _, err := r.Read(context.Background(), testSourceID); err != nil {
		t.Errorf("Read after the caller changed its config: %v", err)
	}
}

// Criterion 18.
func TestReadOnlyListsNamespaces(t *testing.T) {
	a := testNewAPI(t, []map[string]any{testNS("alpha", "one")}, []map[string]any{testNS("beta", "two")})
	r := testReader(t, a.config(), time.Minute)
	for range 2 {
		if _, err := r.Read(context.Background(), testSourceID); err != nil {
			t.Fatalf("Read: %v", err)
		}
	}
	requests := a.recorded()
	if len(requests) != 4 {
		t.Errorf("%d requests, want 4: two pages per read", len(requests))
	}
	for _, q := range requests {
		if q.method != http.MethodGet || q.path != "/api/v1/namespaces" {
			t.Errorf("request %s %s, want GET /api/v1/namespaces", q.method, q.path)
		}
		if w := strings.Join(q.query["watch"], ","); w != "" && w != "false" {
			t.Errorf("request is a watch: %v", q.query)
		}
	}
}

func TestInClusterOutsideACluster(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	_, err := clusterread.InCluster(time.Minute)
	if !errors.Is(err, clusterread.ErrNotInCluster) {
		t.Fatalf("InCluster = %v, want ErrNotInCluster", err)
	}
	if want := "clusterread: not running in a Kubernetes cluster"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}
