package rpc

import (
	"math"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// A collector connection with a call on it is pinged after keepaliveTime without
// traffic and closed when keepaliveTimeout passes without an answer. package
// inputs relies on this: it does not time a fetch, so only the ping ends one on
// a dead connection, and a Watch opened again would otherwise reuse it.
const (
	keepaliveTime    = time.Minute
	keepaliveTimeout = 20 * time.Second
	// keepaliveMinTime is what a collector server accepts between two pings;
	// gRPC's own 5 minutes would reject the client's.
	keepaliveMinTime = 30 * time.Second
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

// dial creates a plaintext client connection to target without connecting.
// Every size limit of its calls is the wire limit. The NetworkPolicy, not TLS,
// is the boundary between programs (see the package doc). opts are applied
// after these.
func dial(target string, messageLimit int, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	w := wireLimit(messageLimit)
	all := append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(w), grpc.MaxCallSendMsgSize(w)),
	}, opts...)
	return grpc.NewClient(target, all...)
}
