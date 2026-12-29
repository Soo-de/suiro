package app

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"time"

	"google.golang.org/grpc"

	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/rpc"
)

// newRendererServer serves r with the renderer's limits. At most RenderWorkers
// calls run on a connection, so a decoded request never waits for a worker
// slot in the renderer's memory; further calls wait in the caller.
func newRendererServer(r rpc.Renderer, cfg config.Renderer) (*grpc.Server, error) {
	streams := uint32(math.MaxUint32)
	if cfg.RenderWorkers > 0 && int64(cfg.RenderWorkers) < math.MaxUint32 {
		streams = uint32(cfg.RenderWorkers) //nolint:gosec // range checked above
	}
	return rpc.NewRendererServer(r, cfg.MessageLimit, grpc.MaxConcurrentStreams(streams))
}

// serveGRPC serves srv on ln until Serve fails or ctx is done, then stops it
// (stopWithin). It returns nil when serving ended because of the stop, else
// Serve's error, within twice the stop timeout even if a handler never ends.
func serveGRPC(ctx context.Context, ln net.Listener, srv *grpc.Server, stopTimeout time.Duration, log *slog.Logger) error {
	return serveGRPCWith(ctx, ln, srv, grpcStop{timeout: stopTimeout, cutOff: "stop cut off running renders"}, log)
}

// serveGRPCWith is serveGRPC with the stop described by stop.
func serveGRPCWith(ctx context.Context, ln net.Listener, srv *grpc.Server, stop grpcStop, log *slog.Logger) error {
	log.InfoContext(ctx, "serving", "addr", ln.Addr().String())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	var err error
	select {
	case err = <-served:
	case <-ctx.Done():
	}
	stopWithin(ctx, srv, stop, log)
	if err == nil {
		err = <-served
	}
	if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// grpcStop says how a program's gRPC server stops.
type grpcStop struct {
	timeout time.Duration // running calls get this long, then are cut off
	release func()        // ends calls that never end by themselves; nil = none
	cutOff  string        // WARN text logged when calls are cut off
}

// stopWithin stops srv gracefully, bounded by stop.timeout; past it, it stops
// hard, which cancels running calls. stop.release runs right after the graceful
// stop is started, alongside it, so a call that slips in before the listeners
// close may meet the released state. After the hard stop it waits at most
// another stop.timeout for handlers that respect their ctx, then returns.
func stopWithin(ctx context.Context, srv *grpc.Server, stop grpcStop, log *slog.Logger) {
	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	timer := time.NewTimer(stop.timeout)
	defer timer.Stop()
	if stop.release != nil {
		stop.release()
	}
	select {
	case <-stopped:
	case <-timer.C:
		log.WarnContext(context.WithoutCancel(ctx), stop.cutOff)
		srv.Stop()
		// GracefulStop also waits for handlers that ignore their ctx, so
		// the wait after the hard stop is bounded.
		grace := time.NewTimer(stop.timeout)
		defer grace.Stop()
		select {
		case <-stopped:
		case <-grace.C:
		}
	}
}

var collectorErrors = rpc.CollectorErrors{
	InvalidSources: collector.ErrInvalidSource,
	WatchReplaced:  collector.ErrWatchReplaced,
	Closed:         collector.ErrClosed,
}

// newGitCollectorServer serves c with git-collector's error mapping.
func newGitCollectorServer(c rpc.Collector, messageLimit int) (*grpc.Server, error) {
	return rpc.NewCollectorServer(c, collectorErrors, messageLimit)
}

// serveCollector listens on addr and serves a collector's srv until ctx is
// done. release closes the collector's Service: that ends the open Watch, which
// GracefulStop would otherwise wait on until the hard stop.
func serveCollector(ctx context.Context, addr string, srv *grpc.Server, release func(), log *slog.Logger) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return serveGRPCWith(ctx, ln, srv, grpcStop{
		timeout: shutdownTimeout,
		release: release,
		cutOff:  "stop cut off running calls",
	}, log)
}
