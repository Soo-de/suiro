package awsread

import (
	"context"
	"errors"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// Config configures a Reader. Both fields are required.
type Config struct {
	// Clients returns the clients that read one source.
	Clients func(model.AWSSource) Clients
	// ReadTimeout bounds one Read, a repeated pass included; 2 minutes is the
	// recommended value.
	ReadTimeout time.Duration
}

// Reader reads aws sources. It is immutable after NewReader and safe for
// concurrent use.
type Reader struct{ cfg Config }

// NewReader errors when a required field of cfg is missing or ReadTimeout is
// not positive.
func NewReader(cfg Config) (*Reader, error) {
	if cfg.Clients == nil {
		return nil, errors.New("awsread: Config.Clients is required")
	}
	if cfg.ReadTimeout <= 0 {
		return nil, errors.New("awsread: Config.ReadTimeout must be positive")
	}
	return &Reader{cfg}, nil
}

// Result is one complete read.
type Result struct {
	// Objects are sorted by Key, one per key. There are none when Problems
	// says why the read cannot be published with them.
	Objects  []model.Object
	Problems []model.Problem
}

// Read reads the VPC of src, an aws source with a region and a VPC ID: all of
// it, or an error and the zero Result. A caller that cancels ctx or lets it
// expire gets ctx.Err().
func (r *Reader) Read(ctx context.Context, src model.Source) (Result, error) {
	if src.Kind != model.SourceAWS || src.AWS == nil || src.AWS.Region == "" || src.AWS.VPCID == "" {
		return Result{}, errors.New("awsread: not an aws source with a region and a VPC ID")
	}
	bounded, cancel := context.WithTimeout(ctx, r.cfg.ReadTimeout)
	defer cancel()

	result, err := read(bounded, r.cfg.Clients(*src.AWS), src)
	switch {
	case err == nil:
		return result, nil
	case ctx.Err() != nil:
		return Result{}, ctx.Err()
	case errors.Is(err, ErrAccessDenied):
		return Result{}, err
	case bounded.Err() != nil:
		return Result{}, ErrReadTimeout
	}
	return Result{}, err
}
