package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"

	"github.com/Soo-de/suiro/internal/config"
)

// ErrNotImplemented marks a program whose wiring is not built yet.
var ErrNotImplemented = errors.New("not implemented yet")

// RunServer runs the user-facing server: HTTP/JSON API, embedded UI, analysis.
// Only bundle mode (cfg.BundleDir) is built; without it RunServer returns
// ErrNotImplemented. It listens only after every bundle is analyzed, and
// returns nil once ctx is done.
func RunServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "http_addr", cfg.HTTPAddr)
	if cfg.BundleDir == "" {
		return ErrNotImplemented
	}
	err := runBundleServer(ctx, cfg, log)
	// A start that ctx interrupted is not a failure.
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func runBundleServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	h, err := bundleHandler(ctx, os.DirFS(cfg.BundleDir), log)
	if err != nil {
		return fmt.Errorf("bundle dir %q: %w", cfg.BundleDir, err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return err
	}
	return serve(ctx, ln, h, log)
}

// RunGitCollector runs the service that reads repositories for the server.
func RunGitCollector(ctx context.Context, cfg config.GitCollector, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	return ErrNotImplemented
}

// RunRenderer runs the service that renders untrusted manifests in isolation.
func RunRenderer(ctx context.Context, cfg config.Renderer, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	return ErrNotImplemented
}

// RunCloudCollector runs the service that reads the AWS network.
func RunCloudCollector(ctx context.Context, cfg config.CloudCollector, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	return ErrNotImplemented
}
