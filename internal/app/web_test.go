package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Soo-de/suiro/ui"
)

const (
	fakeUIIndex   = "<!doctype html><title>suiro</title>"
	fakeUIScript  = "console.log('app')"
	fakeUIFavicon = "<svg/>"
	fakeUIImmut   = "public, max-age=31536000, immutable"
)

func fakeUIFiles() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte(fakeUIIndex)},
		"assets/app.js": {Data: []byte(fakeUIScript)},
		"favicon.svg":   {Data: []byte(fakeUIFavicon)},
	}
}

// testUIAPI answers every request with a marker, so a request that reaches it
// is recognizable, and with its own 418 for unknown API paths.
func testUIAPI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Api", "yes")
		if r.URL.Path == "/api/v1/nope" || r.URL.Path == "/api" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "api-not-found")
			return
		}
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "api:"+r.Method+":"+r.URL.Path) //nolint:gosec // test double, no browser
	})
}

func testUIDo(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://suiro.test/", nil)
	req.RequestURI = target
	u, err := req.URL.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	req.URL = u
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUIAPIPassthrough(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	tests := []struct {
		method, target string
		status         int
		body           string
	}{
		{"GET", "/api", 404, "api-not-found"},
		{"GET", "/api/v1/nope", 404, "api-not-found"},
		{"GET", "/api/v1/environments", 418, "api:GET:/api/v1/environments"},
		{"POST", "/api/v1/environments", 418, "api:POST:/api/v1/environments"},
		{"DELETE", "/api/v1/x", 418, "api:DELETE:/api/v1/x"},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			rec := testUIDo(t, h, tc.method, tc.target)
			if rec.Code != tc.status || rec.Body.String() != tc.body || rec.Header().Get("X-Api") != "yes" {
				t.Errorf("got %d %q (X-Api %q), want %d %q from the API", rec.Code, rec.Body.String(), rec.Header().Get("X-Api"), tc.status, tc.body)
			}
		})
	}
}

func TestUIIndexAndClientRoutes(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	for _, target := range []string{"/", "/index.html", "/environments", "/environments/prod/paths?src=a&dst=b", "/?x=1", "/apix"} {
		t.Run(target, func(t *testing.T) {
			rec := testUIDo(t, h, "GET", target)
			if rec.Code != 200 {
				t.Fatalf("status %d, want 200", rec.Code)
			}
			if rec.Body.String() != fakeUIIndex {
				t.Errorf("body %q, want index.html", rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("Content-Type %q, want text/html", ct)
			}
			if target != "/index.html" {
				if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
					t.Errorf("Cache-Control %q, want no-cache", cc)
				}
			}
		})
	}
}

func TestUIFiles(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	tests := []struct {
		target, body, ctype, cache string
	}{
		{"/assets/app.js", fakeUIScript, "javascript", fakeUIImmut},
		{"/favicon.svg", fakeUIFavicon, "image/svg+xml", ""},
	}
	for _, tc := range tests {
		t.Run(tc.target, func(t *testing.T) {
			rec := testUIDo(t, h, "GET", tc.target)
			if rec.Code != 200 || rec.Body.String() != tc.body {
				t.Fatalf("got %d %q, want 200 %q", rec.Code, rec.Body.String(), tc.body)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.ctype) {
				t.Errorf("Content-Type %q, want it to contain %q", ct, tc.ctype)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != tc.cache {
				t.Errorf("Cache-Control %q, want %q", cc, tc.cache)
			}
		})
	}
}

func TestUIMissingAssetIs404(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	for _, target := range []string{"/assets/missing.js", "/assets/sub/missing.css", "/assets/nope/"} {
		t.Run(target, func(t *testing.T) {
			rec := testUIDo(t, h, "GET", target)
			if rec.Code != 404 {
				t.Errorf("status %d, want 404", rec.Code)
			}
			if strings.Contains(rec.Body.String(), "<title>") {
				t.Errorf("body %q must not be index.html", rec.Body.String())
			}
		})
	}
}

func TestUIHead(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	for _, tc := range []struct{ target, cache string }{
		{"/", "no-cache"},
		{"/some/route", "no-cache"},
		{"/assets/app.js", fakeUIImmut},
		{"/favicon.svg", ""},
	} {
		t.Run(tc.target, func(t *testing.T) {
			get := testUIDo(t, h, "GET", tc.target)
			head := testUIDo(t, h, "HEAD", tc.target)
			if head.Code != get.Code || head.Code != 200 {
				t.Fatalf("HEAD %d, GET %d, want both 200", head.Code, get.Code)
			}
			if head.Body.Len() != 0 {
				t.Errorf("HEAD body %q, want empty", head.Body.String())
			}
			if head.Header().Get("Content-Type") != get.Header().Get("Content-Type") {
				t.Errorf("HEAD Content-Type %q, GET %q", head.Header().Get("Content-Type"), get.Header().Get("Content-Type"))
			}
			if head.Header().Get("Cache-Control") != tc.cache {
				t.Errorf("HEAD Cache-Control %q, want %q", head.Header().Get("Cache-Control"), tc.cache)
			}
		})
	}
}

func TestUIMethodNotAllowed(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		for _, target := range []string{"/", "/route", "/assets/app.js", "/assets/missing.js"} {
			t.Run(method+" "+target, func(t *testing.T) {
				rec := testUIDo(t, h, method, target)
				if rec.Code != 405 {
					t.Errorf("status %d, want 405", rec.Code)
				}
				if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
					t.Errorf("Allow %q, want %q", allow, "GET, HEAD")
				}
			})
		}
	}
}

func TestUIPathCleaning(t *testing.T) {
	h := withUI(testUIAPI(), fakeUIFiles())
	for _, target := range []string{"/../../etc/passwd", "/%2e%2e/secret", "/%2e%2e/%2e%2e/etc/passwd", "/..%2fetc/passwd", "/assets/../../etc/passwd"} {
		t.Run(target, func(t *testing.T) {
			rec := testUIDo(t, h, "GET", target)
			if strings.Contains(rec.Body.String(), "root:") {
				t.Fatalf("body %q leaks a file outside the UI", rec.Body.String())
			}
			if rec.Code != 200 || rec.Body.String() != fakeUIIndex {
				t.Errorf("got %d %q, want 200 index.html", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestUINoIndex(t *testing.T) {
	h := withUI(testUIAPI(), fstest.MapFS{})
	for _, target := range []string{"/", "/route", "/assets/app.js", "/favicon.svg"} {
		t.Run(target, func(t *testing.T) {
			if rec := testUIDo(t, h, "GET", target); rec.Code != 404 {
				t.Errorf("status %d, want 404", rec.Code)
			}
		})
	}
	rec := testUIDo(t, h, "GET", "/api/v1/environments")
	if rec.Code != 418 || rec.Header().Get("X-Api") != "yes" {
		t.Errorf("API got %d, want it served (418)", rec.Code)
	}
}

func TestUIFilesOpens(t *testing.T) {
	files := ui.Files()
	if files == nil {
		t.Fatal("ui.Files() is nil")
	}
	_, err := fs.Stat(files, "index.html")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat(index.html) = %v, want nil or fs.ErrNotExist", err)
	}
}

func TestUIServerHandler(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	h := serverHandler(context.Background(), testUIAPI(), log)

	rec := testUIDo(t, h, "GET", "/api/v1/environments")
	if rec.Code != 418 {
		t.Errorf("API status %d, want it passed through", rec.Code)
	}
	if _, err := fs.Stat(ui.Files(), "index.html"); err == nil {
		if got := testUIDo(t, h, "GET", "/"); got.Code != 200 {
			t.Errorf("/ status %d, want 200", got.Code)
		}
		return
	}
	const warn = "ui not built into this binary; serving the API only"
	if n := strings.Count(buf.String(), warn); n != 1 || !strings.Contains(buf.String(), "level=WARN") {
		t.Errorf("log %q, want one WARN %q", buf.String(), warn)
	}
	if got := testUIDo(t, h, "GET", "/"); got.Code != 404 {
		t.Errorf("/ status %d, want 404 without a UI", got.Code)
	}
}
