package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
)

// testRemoteURLMarker stands for a password in a URL.
const testRemoteURLMarker = "secret"

func TestRemoteServerAddressAccepted(t *testing.T) {
	cases := map[string]string{
		"http://localhost:8080":      "http://localhost:8080",
		"https://suiro.example:8443": "https://suiro.example:8443",
		"http://localhost:8080/":     "http://localhost:8080",
		"http://[::1]:8080":          "http://[::1]:8080",
		"http://suiro":               "http://suiro",
	}
	for value, want := range cases {
		for name, got := range map[string]func() (*url.URL, error){
			"flag":    func() (*url.URL, error) { return serverAddress(config.CLI{}, value) },
			"setting": func() (*url.URL, error) { return serverAddress(config.CLI{ServerURL: value}, "") },
		} {
			t.Run(name+" "+value, func(t *testing.T) {
				u, err := got()
				if err != nil {
					t.Fatal(err)
				}
				if u.String() != want {
					t.Errorf("address %q, want %q", u, want)
				}
			})
		}
	}
}

func TestRemoteServerAddressFlagWins(t *testing.T) {
	for _, setting := range []string{"http://other:1", "nonsense"} {
		u, err := serverAddress(config.CLI{ServerURL: setting}, "http://wanted:2")
		if err != nil || u.String() != "http://wanted:2" {
			t.Errorf("setting %q: address %v, error %v", setting, u, err)
		}
	}
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{})
	r := testRemoteRun(t, config.CLI{ServerURL: "nonsense"}, "environments", "--server", srv.URL)
	if r.code != ExitOK || len(rec.all()) != 1 {
		t.Errorf("exit %d, %d requests; stderr %q", r.code, len(rec.all()), r.stderr)
	}
}

func TestRemoteServerAddressFromSetting(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{})
	r := testRemoteRun(t, config.CLI{ServerURL: srv.URL}, "environments")
	if r.code != ExitOK || len(rec.all()) != 1 {
		t.Errorf("exit %d, %d requests; stderr %q", r.code, len(rec.all()), r.stderr)
	}
}

func TestRemoteServerAddressRefused(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{})
	host := strings.TrimPrefix(srv.URL, "http://")
	userinfo := "u:" + testRemoteURLMarker + "@"
	cases := map[string]string{
		"no scheme":   "localhost:8080",
		"bare host":   host,
		"ftp":         "ftp://" + host,
		"no host":     "http://",
		"user":        "http://" + userinfo + host,
		"user only":   "http://" + testRemoteURLMarker + "@" + host,
		"path":        "http://" + host + "/api",
		"query":       "http://" + host + "?x=1",
		"empty query": "http://" + host + "?",
		"fragment":    "http://" + host + "#f",
		"opaque":      "http:" + testRemoteURLMarker,
		"unparsable":  "http://" + userinfo + host + "/%zz",
	}
	const want = ": want http://<host>[:<port>] or https://<host>[:<port>]"
	for name, value := range cases {
		for _, from := range []string{"--server", "SUIRO_SERVER_URL"} {
			t.Run(from+"/"+name, func(t *testing.T) {
				cfg, args := config.CLI{}, []string{"environments"}
				if from == "--server" {
					args = append(args, "--server", value)
				} else {
					cfg.ServerURL = value
				}
				r := testRemoteRun(t, cfg, args...)
				wantNoResult(t, r)
				if !testHasLine(r.stderr, "suiro: "+from+want) {
					t.Errorf("stderr %q, want the line %q", r.stderr, "suiro: "+from+want)
				}
				if strings.Contains(r.stderr, testRemoteURLMarker) || strings.Contains(r.stderr, "Usage") {
					t.Errorf("stderr echoes the value or shows the help: %q", r.stderr)
				}
			})
		}
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("%d requests sent with refused addresses", n)
	}
}

func TestRemoteServerAddressMissing(t *testing.T) {
	const want = "no server address: give --server or set SUIRO_SERVER_URL"
	if _, err := serverAddress(config.CLI{}, ""); err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
	for _, args := range [][]string{{"environments"}, {"summary", "--analysis", "1"}} {
		r := testRemoteRun(t, config.CLI{}, args...)
		wantNoResult(t, r)
		if !strings.Contains(r.stderr, want) {
			t.Errorf("%q: stderr %q, want %q", args, r.stderr, want)
		}
	}
}

func TestRemoteEmptyServerFlag(t *testing.T) {
	r := testRemoteRun(t, config.CLI{ServerURL: "http://" + fakeRemoteDeadAddress(t)}, "environments", "--server", "")
	wantNoResult(t, r)
	for _, want := range []string{"--server needs a value", "Usage: suiro environments"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr %q lacks %q", r.stderr, want)
		}
	}
}

func TestRemoteBadSettingLeavesLocalModeAlone(t *testing.T) {
	file := testWriteBundle(t, testValidBundle(t))
	for _, args := range [][]string{{"version"}, {"help"}, {"analyze", "--bundle", file}} {
		want := testRemoteRun(t, config.CLI{}, args...)
		got := testRemoteRun(t, config.CLI{ServerURL: "nonsense"}, args...)
		if want.code != ExitOK || got != want {
			t.Errorf("%q: got %+v, want %+v", args, got, want)
		}
	}
}

// testRemoteClient is a client of the server at base that gives up after
// timeout.
func testRemoteClient(t *testing.T, base string, timeout time.Duration) *serverClient {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	c := newServerClient(u)
	c.hc.Timeout = timeout
	t.Cleanup(c.hc.CloseIdleConnections)
	return c
}

// testRemoteFetch asks the server at base for its environments.
func testRemoteFetch(t *testing.T, base string, query url.Values) (api.EnvironmentList, []byte, error) {
	t.Helper()
	return fetch[api.EnvironmentList](context.Background(), testRemoteClient(t, base, time.Minute), query, "environments")
}

func TestRemoteClientSettings(t *testing.T) {
	if requestTimeout != 30*time.Second || maxAnswer != 64<<20 || codeAnalysisFailed != "analysis-failed" {
		t.Errorf("requestTimeout %v, maxAnswer %d, codeAnalysisFailed %q", requestTimeout, maxAnswer, codeAnalysisFailed)
	}
	c := newServerClient(&url.URL{Scheme: "http", Host: "localhost:8080"})
	if c.hc.Timeout != requestTimeout {
		t.Errorf("timeout %v, want %v", c.hc.Timeout, requestTimeout)
	}
	// Loopback is never proxied, so the setting itself is checked as well.
	transport, ok := c.hc.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil || transport == http.DefaultTransport {
		t.Errorf("transport %#v, want a clone of the default one without a proxy", c.hc.Transport)
	}
	if c.hc.Jar != nil {
		t.Error("the client keeps cookies")
	}
}

func TestRemoteFetchIgnoresProxyVariables(t *testing.T) {
	proxy := "http://" + fakeRemoteDeadAddress(t)
	t.Setenv("HTTP_PROXY", proxy)
	t.Setenv("http_proxy", proxy)
	srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", `{"items":[]}`))
	if _, _, err := testRemoteFetch(t, srv.URL, nil); err != nil {
		t.Error(err)
	}
}

// testRemoteWantUnreachable checks the message of a request that got no
// answer: it names the server by scheme and host and nothing else of the URL.
func testRemoteWantUnreachable(t *testing.T, err error, base string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	msg := err.Error()
	if want := "cannot reach the server at " + base + ": "; !strings.HasPrefix(msg, want) || msg == want {
		t.Errorf("error %q, want %q and a cause", msg, want)
	}
	for _, leak := range []string{"/api/v1", "marker", "source=", "environments"} {
		if strings.Contains(msg, leak) {
			t.Errorf("error %q holds %q", msg, leak)
		}
	}
}

func TestRemoteFetchUnreachable(t *testing.T) {
	base := "http://" + fakeRemoteDeadAddress(t)
	_, _, err := testRemoteFetch(t, base, url.Values{"source": {"marker"}})
	testRemoteWantUnreachable(t, err, base)
}

func TestRemoteFetchTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv, _ := fakeRemoteServe(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	// Cleanups run last first: the handler is released before the server closes.
	t.Cleanup(func() { close(release) })
	c := testRemoteClient(t, srv.URL, 200*time.Millisecond)
	_, _, err := fetch[api.EnvironmentList](context.Background(), c, url.Values{"source": {"marker"}}, "environments")
	testRemoteWantUnreachable(t, err, srv.URL)
}

func TestRemoteFetchBodyCutOff(t *testing.T) {
	release := make(chan struct{})
	srv, _ := fakeRemoteServe(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"items":`)
		_ = http.NewResponseController(w).Flush()
		<-release
	}))
	t.Cleanup(func() { close(release) })
	c := testRemoteClient(t, srv.URL, 500*time.Millisecond)
	_, _, err := fetch[api.EnvironmentList](context.Background(), c, url.Values{"source": {"marker"}}, "environments")
	want := "reading the answer of the server at " + srv.URL + ": "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("error %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "/api/v1") || strings.Contains(err.Error(), "marker") {
		t.Errorf("error %q holds the URL", err)
	}
}

func TestRemoteFetchDoesNotFollowRedirects(t *testing.T) {
	target, targetRec := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", `{"items":[]}`))
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect} {
		srv, rec := fakeRemoteServe(t, http.RedirectHandler(target.URL+"/api/v1/environments", status))
		_, _, err := testRemoteFetch(t, srv.URL, nil)
		var se *serverError
		if !errors.As(err, &se) || se.status != status {
			t.Fatalf("%d: error %v, want a *serverError of that status", status, err)
		}
		if status == http.StatusFound && err.Error() != "the server answered 302 Found" {
			t.Errorf("error %q", err)
		}
		if len(rec.all()) != 1 {
			t.Errorf("%d: %d requests", status, len(rec.all()))
		}
	}
	if n := len(targetRec.all()); n != 0 {
		t.Errorf("the redirect target got %d requests", n)
	}
}

func TestRemoteFetchErrorAnswers(t *testing.T) {
	const problem = "application/problem+json"
	cases := []struct {
		name              string
		status            int
		contentType, body string
		code, detail      string
		want              string
	}{
		{
			"problem", 404, problem, `{"code":"analysis-not-found","detail":"There is no analysis 7."}`,
			"analysis-not-found", "There is no analysis 7.",
			"the server answered 404 analysis-not-found: There is no analysis 7.",
		},
		{
			"media type with a parameter", 410, problem + "; charset=utf-8", `{"code":"explain-unavailable","detail":"Gone."}`,
			"explain-unavailable", "Gone.", "the server answered 410 explain-unavailable: Gone.",
		},
		{
			"no detail", 400, problem, `{"code":"invalid-parameter"}`,
			"invalid-parameter", "", "the server answered 400 invalid-parameter",
		},
		{"no code", 404, problem, `{"detail":"x"}`, "", "", "the server answered 404 Not Found"},
		{"broken problem", 500, problem, `{`, "", "", "the server answered 500 Internal Server Error"},
		{"plain JSON", 404, "application/json", `{"code":"x","detail":"y"}`, "", "", "the server answered 404 Not Found"},
		{"HTML", 502, "text/html", "<h1>bad</h1>", "", "", "the server answered 502 Bad Gateway"},
		{"another 2xx", 201, "application/json", `{"items":[]}`, "", "", "the server answered 201 Created"},
		{
			"control characters", 400, problem, `{"code":"a\u001bb\nc","detail":"d\u001b[2K\ne\rf\u009bg"}`,
			"", "", "the server answered 400 a b c: d [2K e f g",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(c.status, c.contentType, c.body))
			_, _, err := testRemoteFetch(t, srv.URL, nil)
			var se *serverError
			if !errors.As(err, &se) {
				t.Fatalf("error %T %v, want a *serverError", err, err)
			}
			if se.Error() != c.want {
				t.Errorf("error %q, want %q", se.Error(), c.want)
			}
			if se.status != c.status {
				t.Errorf("status %d, want %d", se.status, c.status)
			}
			// The control-character case pins only the printed form.
			if c.name != "control characters" && (se.code != c.code || se.detail != c.detail) {
				t.Errorf("code %q, detail %q, want %q and %q", se.code, se.detail, c.code, c.detail)
			}
		})
	}
}

func TestRemoteFetchInvalidAnswer(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"HTML":          "<html></html>",
		"cut off":       `{"items":[`,
		"trailing data": `{"items":[]} x`,
		"two values":    `{"items":[]}{"items":[]}`,
		"wrong type":    `{"items":"no"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", body))
			_, _, err := testRemoteFetch(t, srv.URL, nil)
			want := "the answer of the server at " + srv.URL + " is not valid: "
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error %v, want %q", err, want)
			}
		})
	}
}

func TestRemoteFetchAnswerSize(t *testing.T) {
	const head = `{"items":[]}`
	for name, size := range map[string]int{"at the cap": 64 << 20, "over the cap": 64<<20 + 1} {
		t.Run(name, func(t *testing.T) {
			body := head + strings.Repeat(" ", size-len(head))
			srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", body))
			_, got, err := testRemoteFetch(t, srv.URL, nil)
			if size <= 64<<20 {
				if err != nil || len(got) != size {
					t.Errorf("%d bytes, error %v", len(got), err)
				}
				return
			}
			want := "the answer of the server at " + srv.URL + " is larger than 64 MiB"
			if err == nil || err.Error() != want {
				t.Errorf("error %v, want %q", err, want)
			}
		})
	}
}

func TestRemoteFetchDecodesAndKeepsTheBody(t *testing.T) {
	const body = `{"items":[{"name":"lab","surprise":1}],"later":true}` + "\n"
	srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", body))
	l, raw, err := testRemoteFetch(t, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Items) != 1 || l.Items[0].Name != "lab" {
		t.Errorf("decoded %+v", l)
	}
	if string(raw) != body {
		t.Errorf("body %q, want %q", raw, body)
	}
}

func TestRemoteFetchRequest(t *testing.T) {
	srv, rec := fakeRemoteServe(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Set-Cookie", "session=x; Path=/")
		_, _ = io.WriteString(w, `{}`)
	}))
	query := url.Values{
		"source":      {"k8s:apps/Deployment/shop/api"},
		"destination": {"a → b : c & d=e?f#g%h+i"},
		"namespace":   {"shop", "data"},
	}
	c := testRemoteClient(t, srv.URL, time.Minute)
	for range 2 {
		if _, _, err := fetch[api.PathList](context.Background(), c, query, "analyses", "7", "paths", "detail"); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range rec.all() {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/analyses/7/paths/detail" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		got := r.URL.Query()
		if got.Encode() != query.Encode() || !slices.Equal(got["namespace"], query["namespace"]) {
			t.Errorf("query %v, want %v", got, query)
		}
		if a := r.Header.Get("Accept"); a != "application/json, application/problem+json" {
			t.Errorf("Accept %q", a)
		}
		for _, h := range []string{"Authorization", "Cookie"} {
			if v := r.Header.Values(h); len(v) != 0 {
				t.Errorf("%s header %q", h, v)
			}
		}
		// Besides Accept, only what net/http adds by itself, with its values.
		names := slices.Sorted(maps.Keys(r.Header))
		if want := []string{"Accept", "Accept-Encoding", "User-Agent"}; !slices.Equal(names, want) {
			t.Errorf("headers %q, want %q", names, want)
		}
		if e, a := r.Header.Get("Accept-Encoding"), r.Header.Get("User-Agent"); e != "gzip" || a != "Go-http-client/1.1" {
			t.Errorf("Accept-Encoding %q, User-Agent %q, want net/http's own", e, a)
		}
	}
	if n := len(rec.all()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

func TestRemoteWriteBody(t *testing.T) {
	var out bytes.Buffer
	if err := writeBody(&out, []byte("  {\"b\":1.50,\"a\":[],\"c\":\"<&>\"}\n\n")); err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"b\": 1.50,\n  \"a\": [],\n  \"c\": \"<&>\"\n}\n"; out.String() != want {
		t.Errorf("wrote %q, want %q", out.String(), want)
	}
	if err := writeBody(&testFailingWriter{}, []byte(`{}`)); err == nil {
		t.Error("no error from a failing writer")
	}
}

func TestRemotePlain(t *testing.T) {
	if got, want := plain("a\nb\tc\x1bd\x7fe\u009bf → g"), "a b c d e f → g"; got != want {
		t.Errorf("plain = %q, want %q", got, want)
	}
}

func TestRemoteHTTPSCertificateIsVerified(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"items":[]}`)
	}))
	// The refused handshake is expected; keep it out of the test output.
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	if !strings.HasPrefix(srv.URL, "https://127.0.0.1:") {
		t.Fatalf("server address %q", srv.URL)
	}

	_, _, err := testRemoteFetch(t, srv.URL, nil)
	testRemoteWantUnreachable(t, err, srv.URL)
	if err != nil && !strings.Contains(err.Error(), "certificate") {
		t.Errorf("error %q, want a certificate failure", err)
	}

	r := testRemoteRun(t, config.CLI{}, "environments", "--server", srv.URL)
	wantNoResult(t, r)
	want := "suiro: cannot reach the server at " + srv.URL + ": "
	if r.stdout != "" || !strings.HasPrefix(r.stderr, want) || !strings.Contains(r.stderr, "certificate") {
		t.Errorf("stdout %q, stderr %q, want %q and a certificate failure", r.stdout, r.stderr, want)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the handler was called %d times", n)
	}
}

// fakeRemoteRaw answers every connection on loopback with answer as it is and
// returns the server's address.
func fakeRemoteRaw(t *testing.T, answer string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			// The request is read first, so closing does not reset the answer.
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			if _, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
				_, _ = io.WriteString(conn, answer)
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
	})
	return "http://" + l.Addr().String()
}

func TestRemoteTransportErrorControlCharacters(t *testing.T) {
	// net/http reports a header line without a colon by quoting it. Whether it
	// escapes the bytes itself depends on the Go version, so only the visible
	// text is required.
	base := fakeRemoteRaw(t, "HTTP/1.1 200 OK\r\nvisible\x1b[2Kmarker\x07line\r\n\r\n")
	check := func(msg string) {
		t.Helper()
		for _, sent := range []string{"visible", "[2Kmarker", "line"} {
			if !strings.Contains(msg, sent) {
				t.Errorf("message %q lacks %q from the server", msg, sent)
			}
		}
		if strings.IndexFunc(msg, unicode.IsControl) >= 0 {
			t.Errorf("message %q holds a control character", msg)
		}
	}

	_, _, err := testRemoteFetch(t, base, nil)
	if err == nil {
		t.Fatal("no error")
	}
	check(err.Error())

	r := testRemoteRun(t, config.CLI{}, "environments", "--server", base)
	wantNoResult(t, r)
	line, ended := strings.CutSuffix(r.stderr, "\n")
	if !ended {
		t.Errorf("stderr %q does not end its line", r.stderr)
	}
	check(line)
}

func TestRemoteTransportCauseIsPrintedPlain(t *testing.T) {
	// The transport returns the cause of a canceled request as it is: a
	// transport error with raw control bytes, whatever net/http escapes.
	srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", `{"items":[]}`))
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("visible\x1b[2Kmarker\x07line\nend"))
	c := testRemoteClient(t, srv.URL, time.Minute)
	_, _, err := fetch[api.EnvironmentList](ctx, c, nil, "environments")
	want := "cannot reach the server at " + srv.URL + ": visible [2Kmarker line end"
	if err == nil || err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
}

func TestRemoteFetchStopsReadingAtTheCap(t *testing.T) {
	const offered = 2 * (64 << 20)
	type outcome struct {
		written  int
		finished bool
	}
	served := make(chan outcome, 1)
	srv, _ := fakeRemoteServe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var o outcome
		defer func() { served <- o }()
		w.Header().Set("Content-Type", "application/json")
		chunk := bytes.Repeat([]byte(" "), 1<<20)
		flusher := http.NewResponseController(w)
		for o.written < offered {
			if r.Context().Err() != nil {
				return
			}
			n, err := w.Write(chunk)
			o.written += n
			if err != nil || flusher.Flush() != nil {
				return
			}
		}
		o.finished = true
	}))
	_, _, err := testRemoteFetch(t, srv.URL, nil)
	want := "the answer of the server at " + srv.URL + " is larger than 64 MiB"
	if err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
	select {
	case o := <-served:
		// The slack is for what the sockets buffer.
		if o.finished || o.written > (64<<20)+(32<<20) {
			t.Errorf("the server wrote %d of %d bytes, finished %t; want the client gone soon after the cap",
				o.written, offered, o.finished)
		}
	case <-time.After(20 * time.Second):
		t.Error("the client did not go away: the server is still writing")
	}
}
