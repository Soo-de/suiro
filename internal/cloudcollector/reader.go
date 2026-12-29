package cloudcollector

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/model"
)

// ClusterReader reads the namespaces of the cluster, as
// clusterread.Reader.Read does.
type ClusterReader interface {
	Read(context.Context, model.SourceID) ([]model.Object, error)
}

// ReaderConfig configures a Reader.
type ReaderConfig struct {
	AWS     AWSReader        // required
	Cluster ClusterReader    // nil outside a cluster
	Limits  collector.Limits // of one snapshot, both at least 1
	Now     func() time.Time // nil = time.Now
}

// Reader reads aws and cluster sources. Both are live state: a snapshot has no
// revision. It is immutable after NewReader and as safe for concurrent use as
// what it reads with.
type Reader struct{ cfg ReaderConfig }

var _ collector.Reader = (*Reader)(nil)

var errNotInCluster = errors.New("cloudcollector: not running in a Kubernetes cluster")

// NewReader errors on a nil AWS reader and on a limit below 1.
func NewReader(cfg ReaderConfig) (*Reader, error) {
	switch {
	case cfg.AWS == nil:
		return nil, errors.New("cloudcollector: ReaderConfig.AWS is required")
	case cfg.Limits.Objects < 1 || cfg.Limits.Message < 1:
		return nil, errors.New("cloudcollector: every limit must be positive")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Reader{cfg}, nil
}

// Resolve returns "": there are no revisions, so every poll reads.
func (r *Reader) Resolve(context.Context, model.Source) (string, error) { return "", nil }

// ReadAt reads src, an aws or cluster source, as it is now; a snapshot over
// the limits holds only that problem (see collector.Limits).
func (r *Reader) ReadAt(ctx context.Context, src model.Source, _ string) (model.Snapshot, error) {
	read := collector.Read{Source: src.ID, Started: r.cfg.Now()}
	switch src.Kind {
	case model.SourceAWS:
		result, err := r.cfg.AWS.Read(ctx, src)
		if err != nil {
			return model.Snapshot{}, err
		}
		read.Objects, read.Problems = result.Objects, result.Problems
	case model.SourceCluster:
		if r.cfg.Cluster == nil {
			return model.Snapshot{}, errNotInCluster
		}
		objects, err := r.cfg.Cluster.Read(ctx, src.ID)
		if err != nil {
			return model.Snapshot{}, err
		}
		read.Objects = objects
	default:
		return model.Snapshot{}, fmt.Errorf("cloudcollector: source %q is not an aws or cluster source", src.ID)
	}
	read.Finished = r.cfg.Now()
	return r.cfg.Limits.Snapshot(read)
}
