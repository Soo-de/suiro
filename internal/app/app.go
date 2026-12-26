package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/gitcollector"
	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

// ErrNotImplemented marks a program whose wiring is not built yet.
var ErrNotImplemented = errors.New("not implemented yet")

// RunServer runs the user-facing server: HTTP/JSON API, embedded UI, analysis.
// In bundle mode it listens only after every bundle is analyzed; in live mode
// once the registrations folder is loaded, and it runs the inputs Service beside
// the HTTP API. It returns ErrServerMode unless exactly one mode is set,
// errors before listening when a mode cannot be built, and returns nil once
// ctx is done.
func RunServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "http_addr", cfg.HTTPAddr)
	if (cfg.BundleDir != "") == (cfg.Live != nil) {
		return ErrServerMode
	}
	var err error
	if cfg.Live != nil {
		err = runLiveServer(ctx, cfg, log)
	} else {
		err = runBundleServer(ctx, cfg, log)
	}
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
	// Bundle mode has no database to wait for.
	return serve(ctx, ln, withHealth(serverHandler(ctx, h, log), nil, log), log)
}

func runLiveServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	git, err := rpc.NewCollectorClient(cfg.Live.GitCollectorAddr, cfg.Live.MessageLimit)
	if err != nil {
		return fmt.Errorf("git collector client: %w", err)
	}
	defer git.Close() //nolint:errcheck // nothing to do about a failed close at exit
	return serveLive(ctx, cfg, git, nil, log)
}

// RunGitCollector runs the service that reads repositories for the server. It
// serves rpc.Collector over gRPC on cfg.GRPCAddr and returns nil once ctx is
// done and serving has stopped. It errors before listening when the GitHub
// App key, the clients or the service cannot be built; an error names the
// step, never the key.
func RunGitCollector(ctx context.Context, cfg config.GitCollector, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	signer, err := githubapp.NewFileSigner(cfg.GitHubAppKeyFile)
	if err != nil {
		return fmt.Errorf("github app key: %w", err)
	}
	tokens, err := githubapp.NewClient(githubapp.Config{
		AppID:  cfg.GitHubAppID,
		Signer: signer,
		APIURL: cfg.GitHubAPIURL,
		Host:   cfg.GitHubHost,
	})
	if err != nil {
		return fmt.Errorf("github app: %w", err)
	}
	renderer, err := rpc.NewRendererClient(cfg.RendererAddr, cfg.MessageLimit)
	if err != nil {
		return fmt.Errorf("renderer client: %w", err)
	}
	defer renderer.Close() //nolint:errcheck // nothing to do about a failed close at exit
	reader, err := gitcollector.NewReader(gitcollector.ReaderConfig{
		Tokens:       tokens,
		Renderer:     renderer,
		APIURL:       cfg.GitHubAPIURL,
		MessageLimit: cfg.MessageLimit,
		ObjectLimit:  cfg.ObjectLimit,
		FileLimit:    cfg.FileLimit,
		ArchiveLimit: cfg.ArchiveLimit,
		ReadTimeout:  cfg.ReadTimeout,
	})
	if err != nil {
		return fmt.Errorf("git reader: %w", err)
	}
	svc, err := gitcollector.NewService(gitcollector.ServiceConfig{
		Reader:       reader,
		PollInterval: cfg.PollInterval,
		Heartbeat:    cfg.Heartbeat,
		Workers:      cfg.ReadWorkers,
	})
	if err != nil {
		return fmt.Errorf("git collector service: %w", err)
	}
	// Runs before the renderer client closes, so no read outlives it.
	defer svc.Close()
	srv, err := newGitCollectorServer(svc, cfg.MessageLimit)
	if err != nil {
		return err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	// Closing the Service ends the open Watch, which GracefulStop would
	// otherwise wait on until the hard stop.
	return serveGRPCWith(ctx, ln, srv, grpcStop{
		timeout: shutdownTimeout,
		release: svc.Close,
		cutOff:  "stop cut off running calls",
	}, log)
}

// RunRenderer runs the service that renders untrusted manifests in isolation.
// It serves rpc.Renderer over gRPC on cfg.GRPCAddr and returns nil once ctx is
// done and serving has stopped. It errors before listening when the render
// service cannot be built.
func RunRenderer(ctx context.Context, cfg config.Renderer, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	svc, err := render.New(render.Options{
		Timeout:           cfg.RenderTimeout,
		MemoryLimit:       cfg.RenderMemory,
		Workers:           cfg.RenderWorkers,
		ObjectLimit:       cfg.ObjectLimit,
		MessageLimit:      cfg.MessageLimit,
		ExpectationsLimit: cfg.ExpectationsLimit,
		Logger:            log,
	})
	if err != nil {
		return fmt.Errorf("render service: %w", err)
	}
	srv, err := newRendererServer(svc, cfg)
	if err != nil {
		return err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	return serveGRPC(ctx, ln, srv, shutdownTimeout, log)
}

// RunCloudCollector runs the service that reads the AWS network.
func RunCloudCollector(ctx context.Context, cfg config.CloudCollector, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	return ErrNotImplemented
}
