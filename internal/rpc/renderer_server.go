package rpc

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
)

// NewRendererServer serves r as suiro.v1.RendererService, plus the standard
// health service (SERVING for "" and the renderer service) and no reflection.
// Size limits come from messageLimit (see the package doc) and opts are
// applied after them. It errors when r is nil or messageLimit <= 0. The
// caller calls Serve on its own listener.
func NewRendererServer(r Renderer, messageLimit int, opts ...grpc.ServerOption) (*grpc.Server, error) {
	if r == nil {
		return nil, errors.New("rpc: renderer server: nil renderer")
	}
	if messageLimit <= 0 {
		return nil, errors.New("rpc: renderer server: message limit must be positive")
	}
	srv, h := newServer(messageLimit, opts...)
	suirov1.RegisterRendererServiceServer(srv, &rendererHandler{r: r})
	h.SetServingStatus(suirov1.RendererService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	return srv, nil
}

type rendererHandler struct {
	suirov1.UnimplementedRendererServiceServer
	r Renderer
}

func (h *rendererHandler) Render(ctx context.Context, req *suirov1.RenderRequest) (*suirov1.RenderResponse, error) {
	res, err := h.r.Render(ctx, requestFromProto(req))
	if err != nil {
		return nil, renderStatus(err)
	}
	return resultToProto(res), nil
}

// renderStatus maps a Renderer error to a status with a fixed message; the
// error's own text never crosses the wire.
func renderStatus(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "render canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "render deadline exceeded")
	default:
		return status.Error(codes.Internal, "render failed")
	}
}
