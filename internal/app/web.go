package app

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/Soo-de/suiro/ui"
)

const (
	uiIndex       = "index.html"
	uiAssetsDir   = "assets"
	uiAssetsCache = "public, max-age=31536000, immutable"
)

// serverHandler serves the API and the embedded UI through withUI. It logs one
// warning when the binary was built without the UI.
func serverHandler(ctx context.Context, api http.Handler, log *slog.Logger) http.Handler {
	files := ui.Files()
	if _, err := fs.Stat(files, uiIndex); err != nil {
		log.WarnContext(ctx, "ui not built into this binary; serving the API only")
	}
	return withUI(api, files)
}

// withUI sends /api and everything under it to api untouched and serves the UI
// from files for GET and HEAD: a file when the path names one, index.html for
// any other path outside assets/ (client routes), 404 otherwise. Without an
// index.html in files every non-API path is 404.
func withUI(api http.Handler, files fs.FS) http.Handler {
	index, indexErr := fs.ReadFile(files, uiIndex)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			api.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		if indexErr != nil {
			http.NotFound(w, r)
			return
		}
		// Cleaning a rooted path drops every ".." that would climb out of files.
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		inAssets := name == uiAssetsDir || strings.HasPrefix(name, uiAssetsDir+"/")
		if name != "" && fs.ValidPath(name) {
			if ok := serveUIFile(w, r, files, name, inAssets); ok {
				return
			}
		}
		if inAssets {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, uiIndex, time.Time{}, bytes.NewReader(index))
	})
}

// serveUIFile writes the regular file name from files and reports whether it
// did; it writes nothing when name is not a readable regular file.
func serveUIFile(w http.ResponseWriter, r *http.Request, files fs.FS, name string, immutable bool) bool {
	f, err := files.Open(name)
	if err != nil {
		return false
	}
	defer f.Close() //nolint:errcheck // read-only file
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		rs = bytes.NewReader(data)
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	switch {
	case immutable:
		w.Header().Set("Cache-Control", uiAssetsCache)
	case name == uiIndex:
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, name, info.ModTime(), rs)
	return true
}
