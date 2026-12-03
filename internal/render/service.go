package render

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Soo-de/suiro/internal/rpc"
)

// Options are the renderer's limits; every limit must be above zero.
type Options struct {
	Timeout           time.Duration
	MemoryLimit       int64
	Workers           int
	ObjectLimit       int
	MessageLimit      int
	ExpectationsLimit int
	TempDir           string
	Logger            *slog.Logger
}

// Service implements rpc.Renderer.
type Service struct{}

var _ rpc.Renderer = (*Service)(nil)

// New returns a Service with opts.
func New(opts Options) (*Service, error) { return nil, errors.New("render: not implemented") }

// Render renders one job.
func (s *Service) Render(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error) {
	panic("render: not implemented")
}
