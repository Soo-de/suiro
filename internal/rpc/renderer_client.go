package rpc

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

// RendererClient is a Renderer over a gRPC connection to a renderer program.
// It is safe for concurrent use.
type RendererClient struct {
	conn         *grpc.ClientConn
	client       suirov1.RendererServiceClient
	messageLimit int
	wire         int
}

var _ Renderer = (*RendererClient)(nil)

// NewRendererClient prepares a plaintext client for target, a gRPC target such
// as "127.0.0.1:9090". messageLimit must be the value the renderer runs with.
// It does not connect; the first Render does. It errors on a target gRPC
// rejects or messageLimit <= 0.
func NewRendererClient(target string, messageLimit int) (*RendererClient, error) {
	if messageLimit <= 0 {
		return nil, errors.New("rpc: renderer client: message limit must be positive")
	}
	conn, err := dial(target, messageLimit)
	if err != nil {
		return nil, fmt.Errorf("rpc: renderer client: %w", err)
	}
	return &RendererClient{
		conn:         conn,
		client:       suirov1.NewRendererServiceClient(conn),
		messageLimit: messageLimit,
		wire:         wireLimit(messageLimit),
	}, nil
}

// Render sends req to the renderer. A request that cannot or must not travel
// (a size over the limit, a path that is not valid UTF-8) is answered with
// the result render.Service gives in process, without a call. A done ctx gives
// ctx.Err(); every other failure wraps the gRPC status. It never retries and
// never returns a result together with an error.
func (c *RendererClient) Render(ctx context.Context, req RenderRequest) (RenderResult, error) {
	if err := ctx.Err(); err != nil {
		return RenderResult{}, err
	}
	// Size before paths, in the order render.Service checks them, so a request
	// gets the same result whichever way it travels.
	if measure(req) > c.messageLimit {
		return refused(req, model.ReasonRenderLimit, "request over the message size limit"), nil
	}
	for _, f := range req.Files {
		if !utf8.ValidString(f.Path) {
			return refused(req, model.ReasonRenderFailed, "invalid file path in the request"), nil
		}
	}
	msg := requestToProto(req)
	if proto.Size(msg) > c.wire {
		return refused(req, model.ReasonRenderLimit, "request over the message size limit"), nil
	}
	if !validStrings(req) {
		return RenderResult{}, errors.New("rpc: render: request has a string that is not valid UTF-8")
	}
	resp, err := c.client.Render(ctx, msg)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return RenderResult{}, ctxErr
		}
		// gRPC ends the call on its own timer for ctx's deadline, which can
		// fire before ctx's own; the caller still sees its deadline.
		if dl, ok := ctx.Deadline(); ok && status.Code(err) == codes.DeadlineExceeded && !time.Now().Before(dl) {
			return RenderResult{}, context.DeadlineExceeded
		}
		return RenderResult{}, fmt.Errorf("rpc: render: %w", err)
	}
	return resultFromProto(resp), nil
}

// Close releases the connection. Render after Close returns an error.
func (c *RendererClient) Close() error {
	return c.conn.Close()
}

// measure is the service's own request size: path and content bytes.
func measure(req RenderRequest) int {
	n := 0
	for _, f := range req.Files {
		n += len(f.Path) + len(f.Content)
	}
	return n
}

// refused is the one-problem result for a request that is not sent.
func refused(req RenderRequest, reason model.ReasonCode, message string) RenderResult {
	return RenderResult{Problems: []model.Problem{{
		Reason:  reason,
		Subject: string(req.Source),
		Message: message,
	}}}
}

// validStrings reports whether every string field of req but the file paths
// (checked first) is valid UTF-8, as proto3 requires.
func validStrings(req RenderRequest) bool {
	ok := utf8.ValidString(string(req.Source)) && utf8.ValidString(req.Path) && utf8.ValidString(req.Namespace)
	if h := req.Helm; ok && h != nil {
		ok = utf8.ValidString(h.ReleaseName)
		for _, v := range h.ValueFiles {
			ok = ok && utf8.ValidString(v)
		}
		for _, p := range h.Parameters {
			ok = ok && utf8.ValidString(p.Name) && utf8.ValidString(p.Value)
		}
	}
	return ok
}
