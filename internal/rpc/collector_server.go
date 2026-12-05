package rpc

import (
	"errors"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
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
	srv, h := newServer(messageLimit, opts...)
	suirov1.RegisterCollectorServiceServer(srv, &collectorHandler{c: c, errs: errs})
	h.SetServingStatus(suirov1.CollectorService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	return srv, nil
}

type collectorHandler struct {
	suirov1.UnimplementedCollectorServiceServer
	c    Collector
	errs CollectorErrors
}
