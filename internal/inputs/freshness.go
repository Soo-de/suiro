package inputs

import (
	"context"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// staleMessage holds no time, so a problem stays equal while the read ages.
const staleMessage = "the last complete read is older than the freshness limit"

// ages reports whether reads of kind go stale, and the reason that then says
// so. Those are reads of live state: an unchanged one still tells how the
// source was at a later time. A git read holds for its commit.
func ages(kind model.SourceKind) (model.ReasonCode, bool) {
	switch kind {
	case model.SourceAWS:
		return model.ReasonAWSReadStale, true
	case model.SourceCluster:
		return model.ReasonClusterReadStale, true
	}
	return "", false
}

// outdated reports whether a read of a source of kind that completed at readAt
// is past the limit at now.
func (r *Reads) outdated(kind model.SourceKind, readAt, now time.Time) bool {
	_, ok := ages(kind)
	return ok && r.staleAfter > 0 && now.Sub(readAt) > r.staleAfter
}

// staleLoop reports the environments whose reads went stale, when it starts and
// then once per heartbeat, until ctx is done. It asks no collector, so a read
// ages also while its collector is down.
func (r *Reads) staleLoop(ctx context.Context) {
	for ctx.Err() == nil {
		for _, environment := range r.markStale() {
			r.notify(environment)
		}
		select {
		case <-ctx.Done():
		case <-r.clock.After(r.heartbeat):
		}
	}
}

// markStale marks the held reads that are now past the limit and returns the
// environments of those not marked before, sorted and unique.
func (r *Reads) markStale() []string {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	var environments []string
	for _, e := range r.entries {
		if e.held != nil && !e.held.stale && r.outdated(e.src.Kind, e.held.readAt, now) {
			e.held.stale = true
			environments = append(environments, e.src.Environment)
		}
	}
	return sortedSet(environments)
}
