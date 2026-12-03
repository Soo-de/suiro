package render

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Options are the renderer's limits; every limit must be above zero.
type Options struct {
	Timeout           time.Duration // one job
	MemoryLimit       int64         // bytes one job may use
	Workers           int           // jobs at once
	ObjectLimit       int           // snapshot object limit
	MessageLimit      int           // bytes; request and result
	ExpectationsLimit int           // entries in one expectations file
	TempDir           string        // parent of job directories; "" = os.TempDir()
	Logger            *slog.Logger  // nil discards
}

// Service implements rpc.Renderer.
type Service struct {
	opts       Options
	executable string // this program, started again for every job
}

var _ rpc.Renderer = (*Service)(nil)

// New returns a Service with opts. It errors on any limit not above zero, when
// the program's own executable cannot be found, and on a non-Unix system.
func New(opts Options) (*Service, error) {
	for _, l := range []struct {
		name string
		ok   bool
	}{
		{"Timeout", opts.Timeout > 0},
		{"MemoryLimit", opts.MemoryLimit > 0},
		{"Workers", opts.Workers > 0},
		{"ObjectLimit", opts.ObjectLimit > 0},
		{"MessageLimit", opts.MessageLimit > 0},
		{"ExpectationsLimit", opts.ExpectationsLimit > 0},
	} {
		if !l.ok {
			return nil, fmt.Errorf("render: option %s must be above zero", l.name)
		}
	}
	if err := checkPlatform(); err != nil {
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("render: find the executable: %w", err)
	}
	if opts.TempDir == "" {
		opts.TempDir = os.TempDir()
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{opts: opts, executable: executable}, nil
}

// Render renders one job. The error is only for a canceled ctx; every
// problem with the content is a Problem in the result.
func (s *Service) Render(ctx context.Context, req rpc.RenderRequest) (rpc.RenderResult, error) {
	if err := ctx.Err(); err != nil {
		return rpc.RenderResult{}, err
	}
	size := 0
	for _, f := range req.Files {
		size += len(f.Path) + len(f.Content)
	}
	if size > s.opts.MessageLimit {
		return failed(req.Source, fail(model.ReasonRenderLimit, msgRequestTooBig, "", 0)), nil
	}
	l := limits{objects: s.opts.ObjectLimit, message: s.opts.MessageLimit, expectations: s.opts.ExpectationsLimit}
	return run(req, l), nil
}
