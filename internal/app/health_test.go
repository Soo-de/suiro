package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const testHealthSecret = "host=db.internal user=suiro password=hunter2"

// testPinger answers each ping with err; with hang set it answers only once
// the ping's context is done.
type testPinger struct {
	err   error
	hang  bool
	pings int
}

func (p *testPinger) Ping(ctx context.Context) error {
	p.pings++
	if p.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return p.err
}

func TestHealthProbes(t *testing.T) {
	down := errors.New(testHealthSecret)
	tests := []struct {
		name, target  string
		db            pinger
		status, pings int
		body          string
	}{
		{"ready", "/readyz", &testPinger{}, 200, 1, "ok\n"},
		{"not ready", "/readyz", &testPinger{err: down}, 503, 1, "database unavailable\n"},
		{"ready without a database", "/readyz", nil, 200, 0, "ok\n"},
		{"live", "/livez", &testPinger{}, 200, 0, "ok\n"},
		{"live while the database is down", "/livez", &testPinger{err: down}, 200, 0, "ok\n"},
		{"live while the database hangs", "/livez", &testPinger{hang: true}, 200, 0, "ok\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := withHealth(withUI(testUIAPI(), fakeUIFiles()), tc.db, (&testServerLog{}).logger())
			rec := testUIDo(t, h, "GET", tc.target)
			if rec.Code != tc.status || rec.Body.String() != tc.body {
				t.Errorf("got %d %q, want %d %q", rec.Code, rec.Body.String(), tc.status, tc.body)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control %q, want no-store", cc)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type %q, want plain text", ct)
			}
			if p, ok := tc.db.(*testPinger); ok && p.pings != tc.pings {
				t.Errorf("%d pings, want %d", p.pings, tc.pings)
			}
		})
	}
}

func TestHealthHead(t *testing.T) {
	tests := []struct {
		name, target string
		err          error
		status       int
	}{
		{"live", "/livez", nil, 200},
		{"ready", "/readyz", nil, 200},
		{"not ready", "/readyz", errors.New(testHealthSecret), 503},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := &testPinger{err: tc.err}
			srv := httptest.NewServer(withHealth(http.NotFoundHandler(), db, (&testServerLog{}).logger()))
			defer srv.Close()
			req, err := http.NewRequestWithContext(context.Background(), http.MethodHead, srv.URL+tc.target, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := testServeClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close() //nolint:errcheck // read-only body
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tc.status || len(body) != 0 {
				t.Errorf("got %d %q, want %d without a body", res.StatusCode, body, tc.status)
			}
		})
	}
}

func TestHealthLeavesOtherRequests(t *testing.T) {
	plain := withUI(testUIAPI(), fakeUIFiles())
	db := &testPinger{err: errors.New(testHealthSecret)}
	h := withHealth(plain, db, (&testServerLog{}).logger())
	tests := []struct{ method, target string }{
		{"GET", "/"},
		{"GET", "/environments/lab/paths"},
		{"GET", "/assets/app.js"},
		{"GET", "/livez/x"},
		{"GET", "/readyzz"},
		{"GET", "/api/v1/environments"},
		{"POST", "/api/v1/environments"},
		{"GET", "/api/v1/nope"},
		{"POST", "/livez"},
		{"DELETE", "/readyz"},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			got, want := testUIDo(t, h, tc.method, tc.target), testUIDo(t, plain, tc.method, tc.target)
			if got.Code != want.Code || got.Body.String() != want.Body.String() ||
				got.Header().Get("Allow") != want.Header().Get("Allow") ||
				got.Header().Get("Cache-Control") != want.Header().Get("Cache-Control") {
				t.Errorf("got %d %q %v, want %d %q %v", got.Code, got.Body.String(), got.Header(),
					want.Code, want.Body.String(), want.Header())
			}
		})
	}
	if db.pings != 0 {
		t.Errorf("%d pings, want none", db.pings)
	}
}

func TestHealthHangingPingTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := withHealth(http.NotFoundHandler(), &testPinger{hang: true}, (&testServerLog{}).logger())
		start := time.Now()
		rec := testUIDo(t, h, "GET", "/readyz")
		if took := time.Since(start); took != readyTimeout {
			t.Errorf("answered after %v, want %v", took, readyTimeout)
		}
		if rec.Code != 503 {
			t.Errorf("status %d, want 503", rec.Code)
		}
	})
}

// A canceled request must not be taken for a database that is down.
func TestHealthCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	log := &testServerLog{}
	db := &testContextPinger{}
	h := withHealth(http.NotFoundHandler(), db, log.logger())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil))
	if rec.Code != 200 {
		t.Errorf("status %d, want 200", rec.Code)
	}
}

// testContextPinger fails only when the ping's context is done.
type testContextPinger struct{}

func (testContextPinger) Ping(ctx context.Context) error { return ctx.Err() }

func TestHealthLogsStateChangesOnce(t *testing.T) {
	const lost, back = "database does not answer; not ready", "database answers again; ready"
	log := &testServerLog{}
	db := &testPinger{}
	h := withHealth(http.NotFoundHandler(), db, log.logger())
	down := errors.New(testHealthSecret)
	steps := []struct {
		err        error
		status     int
		lost, back int
	}{
		{nil, 200, 0, 0},
		{down, 503, 1, 0},
		{down, 503, 1, 0},
		{nil, 200, 1, 1},
		{nil, 200, 1, 1},
		{down, 503, 2, 1},
	}
	for i, step := range steps {
		db.err = step.err
		rec := testUIDo(t, h, "GET", "/readyz")
		if rec.Code != step.status {
			t.Errorf("step %d: status %d, want %d", i, rec.Code, step.status)
		}
		if strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(rec.Body.String(), "db.internal") {
			t.Errorf("step %d: body %q quotes the error", i, rec.Body.String())
		}
		if l, b := len(log.records(t, lost)), len(log.records(t, back)); l != step.lost || b != step.back {
			t.Errorf("step %d: %d lost and %d back records, want %d and %d", i, l, b, step.lost, step.back)
		}
	}
	if got := log.records(t, lost)[0]["err"]; got != testHealthSecret {
		t.Errorf("logged err %v, want the ping's error", got)
	}
}
