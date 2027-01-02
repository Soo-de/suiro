package rpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

// CollectorClient is a Collector over a gRPC connection to a collector
// program. It is safe for concurrent use.
type CollectorClient struct {
	conn   *grpc.ClientConn
	client suirov1.CollectorServiceClient
}

var _ Collector = (*CollectorClient)(nil)

// NewCollectorClient prepares a plaintext client for target. messageLimit must
// be the value the collector runs with. It does not connect. It errors on a
// target gRPC rejects or messageLimit <= 0.
func NewCollectorClient(target string, messageLimit int) (*CollectorClient, error) {
	if messageLimit <= 0 {
		return nil, errors.New("rpc: collector client: message limit must be positive")
	}
	conn, err := dial(target, messageLimit, grpc.WithKeepaliveParams(keepalive.ClientParameters{
		Time:    keepaliveTime,
		Timeout: keepaliveTimeout,
	}))
	if err != nil {
		return nil, fmt.Errorf("rpc: collector client: %w", err)
	}
	return &CollectorClient{conn: conn, client: suirov1.NewCollectorServiceClient(conn)}, nil
}

// Watch implements Collector. It returns ctx.Err() when ctx ends, nil when the
// collector's Watch returned nil, else the call failure (see callError). emit
// runs on the calling goroutine only, never after Watch returns.
func (c *CollectorClient) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.client.Watch(callCtx, &suirov1.WatchRequest{Sources: convertAll(sources, sourceToProto)})
	if err != nil {
		return callError(ctx, "watch", err)
	}
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return callError(ctx, "watch", err)
		}
		emit(statusFromProto(resp.GetStatus()))
	}
}

// GetSnapshot implements Collector. It never returns a snapshot together
// with an error.
func (c *CollectorClient) GetSnapshot(ctx context.Context, key model.ReadKey) (model.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.Snapshot{}, err
	}
	if !utf8.ValidString(string(key.Source)) {
		return model.Snapshot{}, ErrUnknownSource
	}
	resp, err := c.client.GetSnapshot(ctx, &suirov1.GetSnapshotRequest{Key: readKeyToProto(key)})
	if err != nil {
		return model.Snapshot{}, callError(ctx, "get snapshot", err)
	}
	return snapshotFromProto(resp.GetSnapshot()), nil
}

// Refresh implements Collector.
func (c *CollectorClient) Refresh(ctx context.Context, source model.SourceID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !utf8.ValidString(string(source)) {
		return ErrUnknownSource
	}
	if _, err := c.client.Refresh(ctx, &suirov1.RefreshRequest{SourceId: string(source)}); err != nil {
		return callError(ctx, "refresh", err)
	}
	return nil
}

// callError maps a failed call of the caller's ctx. The two sentinels come
// back unwrapped; every other failure is wrapped, and status.Code reads its
// code.
func callError(ctx context.Context, op string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	code := status.Code(err)
	// gRPC ends the call on its own timer for ctx's deadline, which can fire
	// before ctx's own; the caller still sees its deadline.
	if dl, ok := ctx.Deadline(); ok && code == codes.DeadlineExceeded && !time.Now().Before(dl) {
		return context.DeadlineExceeded
	}
	switch code { //nolint:exhaustive // every other code is a call failure
	case codes.NotFound:
		return ErrUnknownSource
	case codes.FailedPrecondition:
		return ErrNoCompleteRead
	}
	return fmt.Errorf("rpc: %s: %w", op, err)
}

// Close releases the connection.
func (c *CollectorClient) Close() error { return c.conn.Close() }
