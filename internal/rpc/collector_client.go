package rpc

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

var errNotImplemented = errors.New("rpc: collector client: not implemented")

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
	conn, err := dial(target, messageLimit)
	if err != nil {
		return nil, fmt.Errorf("rpc: collector client: %w", err)
	}
	return &CollectorClient{conn: conn, client: suirov1.NewCollectorServiceClient(conn)}, nil
}

// Watch implements Collector.
func (c *CollectorClient) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	return errNotImplemented
}

// GetSnapshot implements Collector.
func (c *CollectorClient) GetSnapshot(ctx context.Context, key model.ReadKey) (model.Snapshot, error) {
	return model.Snapshot{}, errNotImplemented
}

// Refresh implements Collector.
func (c *CollectorClient) Refresh(ctx context.Context, source model.SourceID) error {
	return errNotImplemented
}

// Close releases the connection.
func (c *CollectorClient) Close() error { return c.conn.Close() }
