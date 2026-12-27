package inputs

import (
	"context"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// QuietPeriod is how long an environment's inputs stay unchanged before its
// baseline runs.
const QuietPeriod = 10 * time.Second

// FirstBaselineWait is the longest the first baseline of a worker waits for
// connecting sources.
const FirstBaselineWait = 5 * time.Minute

// worker is the baseline loop of one environment; it keeps no state between
// runs, so a Bundle depends only on what the stores and Reads hold.
type worker struct {
	env    string
	sig    chan struct{} // cap 1; the environment's View may have changed
	cancel context.CancelFunc
	done   chan struct{} // closed when the goroutine has returned
	// stopping is Err of the context all workers derive from, which is set
	// before any of theirs.
	stopping func() error
}

// signal tells the worker that its environment changed, without blocking.
func (w *worker) signal() {
	select {
	case w.sig <- struct{}{}:
	default:
	}
}

// work runs the environment's baselines until ctx is done. A baseline runs
// once the inputs have been quiet for QuietPeriod, and so between QuietPeriod
// and twice that after the last change; the first one also waits for sources
// that are still connecting, for at most FirstBaselineWait. A change during a
// run causes exactly one more.
func (s *Service) work(ctx context.Context, w *worker) {
	var (
		dirty = true
		again bool             // a change came while quiet was pending
		quiet <-chan time.Time // nil when no quiet wait is pending
		first = s.clock.After(FirstBaselineWait)
		open  bool // the first baseline may run whatever the sources' state
	)
	for {
		if dirty && quiet == nil && (open || !s.connecting(w.env)) {
			open, first, dirty = true, nil, false
			if s.runBaseline(ctx, w) {
				dirty, again, quiet = true, false, s.clock.After(QuietPeriod)
			}
			if ctx.Err() != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.sig:
			dirty = true
			if quiet == nil {
				quiet = s.clock.After(QuietPeriod)
			} else {
				again = true
			}
		case <-quiet:
			if again {
				again, quiet = false, s.clock.After(QuietPeriod)
			} else {
				quiet = nil
			}
		case <-first:
			first, open = nil, true
			if s.connecting(w.env) {
				s.log.Info("first baseline runs with sources still connecting", "environment", w.env)
			}
		}
	}
}

// connecting reports whether a source of env has no status yet or is still
// connecting. Error states do not count.
func (s *Service) connecting(env string) bool {
	v, err := s.reads.View(env)
	if err != nil {
		return false
	}
	for _, sv := range v.Sources {
		if sv.State == "" || sv.State == model.SourceConnecting {
			return true
		}
	}
	return false
}
