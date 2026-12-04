package rpc

import (
	"math"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// wireLimit is the gRPC message size limit for a service whose own limit is
// messageLimit: twice that, which leaves room for protobuf framing, capped at
// what gRPC can express. It never overflows.
func wireLimit(messageLimit int) int {
	if messageLimit > math.MaxInt32/2 {
		return math.MaxInt32
	}
	return 2 * messageLimit
}

// newServer returns a gRPC server with every size limit set to the wire limit
// and a health service reporting SERVING for the empty service name. opts are
// applied after the limits, so they can override them.
func newServer(messageLimit int, opts ...grpc.ServerOption) (*grpc.Server, *health.Server) {
	w := wireLimit(messageLimit)
	all := append([]grpc.ServerOption{grpc.MaxRecvMsgSize(w), grpc.MaxSendMsgSize(w)}, opts...)
	srv := grpc.NewServer(all...)
	h := health.NewServer()
	healthpb.RegisterHealthServer(srv, h)
	return srv, h
}
