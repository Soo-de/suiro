package rpc

import (
	"context"
	"errors"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

// CollectorErrors names an implementation's own errors that get their own status code; a nil field maps nothing.
type CollectorErrors struct {
	InvalidSources error // INVALID_ARGUMENT
	WatchReplaced  error // ABORTED
	Closed         error // UNAVAILABLE
}

// NewCollectorServer serves c as suiro.v1.CollectorService, plus the standard
// health service and no reflection. It errors when c is nil or messageLimit <= 0.
func NewCollectorServer(c Collector, errs CollectorErrors, messageLimit int, opts ...grpc.ServerOption) (*grpc.Server, error) {
	if c == nil {
		return nil, errors.New("rpc: collector server: nil collector")
	}
	if messageLimit <= 0 {
		return nil, errors.New("rpc: collector server: message limit must be positive")
	}
	policy := grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: keepaliveMinTime})
	srv, h := newServer(messageLimit, append([]grpc.ServerOption{policy}, opts...)...)
	suirov1.RegisterCollectorServiceServer(srv, &collectorHandler{c: c, errs: errs})
	h.SetServingStatus(suirov1.CollectorService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	return srv, nil
}

type collectorHandler struct {
	suirov1.UnimplementedCollectorServiceServer
	c    Collector
	errs CollectorErrors
}

// Watch streams the Collector's statuses, one message each. After a failed
// Send or once the Collector's Watch has returned, emit drops statuses, so
// Send is never called after the handler's Watch call returns.
func (h *collectorHandler) Watch(req *suirov1.WatchRequest, stream grpc.ServerStreamingServer[suirov1.WatchResponse]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()

	var mu sync.Mutex
	closed := false
	emit := func(s model.SourceStatus) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		if err := stream.Send(&suirov1.WatchResponse{Status: statusToProto(s)}); err != nil {
			// gRPC has already ended the stream with its own status.
			closed = true
			cancel()
		}
	}

	err := h.c.Watch(ctx, convertAll(req.GetSources(), sourceFromProto), emit)
	mu.Lock()
	closed = true
	mu.Unlock()
	if err != nil {
		return collectorStatus(err, h.errs)
	}
	return nil
}

func (h *collectorHandler) GetSnapshot(ctx context.Context, req *suirov1.GetSnapshotRequest) (*suirov1.GetSnapshotResponse, error) {
	snap, err := h.c.GetSnapshot(ctx, readKeyFromProto(req.GetKey()))
	if err != nil {
		return nil, collectorStatus(err, h.errs)
	}
	return &suirov1.GetSnapshotResponse{Snapshot: snapshotToProto(snap)}, nil
}

func (h *collectorHandler) Refresh(ctx context.Context, req *suirov1.RefreshRequest) (*suirov1.RefreshResponse, error) {
	if err := h.c.Refresh(ctx, model.SourceID(req.GetSourceId())); err != nil {
		return nil, collectorStatus(err, h.errs)
	}
	return &suirov1.RefreshResponse{}, nil
}

// collectorStatus maps a Collector error to a status with a fixed message;
// the error's own text never crosses the wire. The checks run in order.
func collectorStatus(err error, errs CollectorErrors) error {
	switch {
	case errors.Is(err, ErrUnknownSource):
		return status.Error(codes.NotFound, "source is not watched")
	case errors.Is(err, ErrNoCompleteRead):
		return status.Error(codes.FailedPrecondition, "no complete read of the key")
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "collector call canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "collector call deadline exceeded")
	case errs.InvalidSources != nil && errors.Is(err, errs.InvalidSources):
		return status.Error(codes.InvalidArgument, "watch list rejected")
	case errs.WatchReplaced != nil && errors.Is(err, errs.WatchReplaced):
		return status.Error(codes.Aborted, "watch replaced by a newer one")
	case errs.Closed != nil && errors.Is(err, errs.Closed):
		return status.Error(codes.Unavailable, "collector closed")
	default:
		return status.Error(codes.Internal, "collector call failed")
	}
}
