package app

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
)

// bundleHandler analyzes every bundle file in fsys and returns the API
// handler serving the results.
//
//nolint:unused // stub: implemented and used in the following steps
func bundleHandler(ctx context.Context, fsys fs.FS, log *slog.Logger) (http.Handler, error) {
	panic("app: not implemented")
}

// serve serves h on ln until ctx is done.
//
//nolint:unused // stub: implemented and used in the following steps
func serve(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger) error {
	panic("app: not implemented")
}
