package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
)

const (
	requestTimeout = 30 * time.Second // the server bounds a path detail at 10 s (server.go); the rest is transfer
	maxAnswer      = 64 << 20         // bytes; a larger answer is not the API's

	// codeAnalysisFailed is the API's problem code for a read a failed analysis cannot answer.
	codeAnalysisFailed = "analysis-failed"
)

// serverClient reads one server's API.
type serverClient struct {
	base *url.URL // scheme and host only
	hc   *http.Client
}

// newServerClient returns a client that uses no proxy and follows no redirect.
func newServerClient(base *url.URL) *serverClient {
	// net/http would take a proxy from the environment, which only internal/config reads.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &serverClient{base: base, hc: &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		// The API never redirects, and following one could reach another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// serverAddress returns the server the command asks: --server when given, else
// cfg.ServerURL. Its error never repeats the value, which may hold a password.
func serverAddress(cfg config.CLI, flagValue string) (*url.URL, error) {
	name, value := "--server", flagValue
	if value == "" {
		name, value = "SUIRO_SERVER_URL", cfg.ServerURL
	}
	if value == "" {
		return nil, errors.New("no server address: give --server or set SUIRO_SERVER_URL")
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("%s: want http://<host>[:<port>] or https://<host>[:<port>]", name)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

// fetch GETs /api/v1/<segments> with query and decodes a 200 answer into T;
// body is the answer as received. Any other status is a *serverError.
// Segments are fixed words and IDs; keys travel in query only.
func fetch[T any](ctx context.Context, c *serverClient, query url.Values, segments ...string) (v T, body []byte, err error) {
	target := url.URL{
		Scheme:   c.base.Scheme,
		Host:     c.base.Host,
		Path:     "/api/v1/" + strings.Join(segments, "/"),
		RawQuery: query.Encode(),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return v, nil, fmt.Errorf("cannot reach the server at %s: %s", c.base, cause(err))
	}
	req.Header.Set("Accept", "application/json, application/problem+json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return v, nil, fmt.Errorf("cannot reach the server at %s: %s", c.base, cause(err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return v, nil, fmt.Errorf("reading the answer of the server at %s: %s", c.base, cause(err))
	}
	if len(body) > maxAnswer {
		return v, nil, fmt.Errorf("the answer of the server at %s is larger than %d MiB", c.base, maxAnswer>>20)
	}
	if resp.StatusCode != http.StatusOK {
		return v, nil, newServerError(resp, body)
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return v, nil, fmt.Errorf("the answer of the server at %s is not valid: %s", c.base, plain(err.Error()))
	}
	return v, body, nil
}

// cause is a transport error without the request URL net/http puts in it. The
// error can quote server-controlled text, such as a certificate's names, so its
// control characters are replaced.
func cause(err error) string {
	var e *url.Error
	if errors.As(err, &e) {
		err = e.Err
	}
	return plain(err.Error())
}

// serverError is an answer other than 200.
type serverError struct {
	status int
	// code and detail are empty unless the answer is a problem document.
	code, detail string
}

func newServerError(resp *http.Response, body []byte) *serverError {
	e := &serverError{status: resp.StatusCode}
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || kind != "application/problem+json" {
		return e
	}
	var p api.Error
	if json.Unmarshal(body, &p) == nil && p.Code != "" {
		e.code, e.detail = p.Code, p.Detail
	}
	return e
}

func (e *serverError) Error() string {
	if e.code == "" {
		return fmt.Sprintf("the server answered %d %s", e.status, http.StatusText(e.status))
	}
	s := fmt.Sprintf("the server answered %d %s", e.status, plain(e.code))
	if e.detail != "" {
		s += ": " + plain(e.detail)
	}
	return s
}

// writeBody writes a server answer indented as writeJSON indents, every field
// and value as the server wrote them.
func writeBody(w io.Writer, body []byte) error {
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(body), "", "  "); err != nil {
		return err
	}
	buf.WriteByte('\n')
	_, err := w.Write(buf.Bytes())
	return err
}

// plain replaces the control characters of server text printed outside a table (see row).
func plain(s string) string {
	return strings.Map(flatten, s)
}
