package inputs

import (
	"context"
	"errors"
	"time"
)

// silentAfterHeartbeats is how many heartbeats without news make a collector
// silent. News is a status arriving or a snapshot being returned.
const silentAfterHeartbeats = 3

// errSilent is why a Watch that stayed quiet was cancelled.
var errSilent = errors.New("inputs: the collector sends nothing")

func (r *Reads) silenceLimit() time.Duration { return silentAfterHeartbeats * r.heartbeat }

// startSilenceClocks starts the wait for news from every collector; until then
// none is silent, however long loading took.
func (r *Reads) startSilenceClocks() {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for col := range r.watches {
		r.watches[col].since = now
	}
}

// hear records news from collector col.
func (r *Reads) hear(col int) {
	now := r.now()
	r.mu.Lock()
	w := &r.watches[col]
	w.heardAt = now
	again := w.silenced
	w.silenced = false
	r.mu.Unlock()
	if again {
		r.log.Info("collector heard again", "collector", collectorName(col))
	}
}

// pause stops the silence clock of collector col: while the server fetches and
// saves, the collector cannot be heard. Every pause needs its resume.
func (r *Reads) pause(col int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.watches[col].fetching = true
}

// resume restarts the silence clock of collector col from now.
func (r *Reads) resume(col int) {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	w := &r.watches[col]
	w.fetching, w.since = false, now
}

// silent reports whether nothing was heard for limit while no fetch ran; false
// before the wait for news began. The caller holds mu.
func (w *watchState) silent(now time.Time, limit time.Duration) bool {
	return !w.since.IsZero() && !w.fetching && now.Sub(latest(w.since, w.heardAt)) >= limit
}

// guard cancels the Watch opened at opened, with errSilent, once no fetch runs
// and nothing was heard for the silence limit since then. It returns when ctx,
// the Watch's, is done.
func (r *Reads) guard(ctx context.Context, cancel context.CancelCauseFunc, col int, opened time.Time) {
	for wait := r.silenceLimit(); wait > 0; {
		select {
		case <-ctx.Done():
			return
		case <-r.clock.After(wait):
		}
		wait = r.closeIfQuiet(cancel, col, opened)
	}
}

// closeIfQuiet returns how long the Watch may still stay quiet, and cancels it
// when that is not at all.
func (r *Reads) closeIfQuiet(cancel context.CancelCauseFunc, col int, opened time.Time) time.Duration {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	w := &r.watches[col]
	if w.fetching {
		return r.silenceLimit()
	}
	left := r.silenceLimit() - now.Sub(latest(opened, latest(w.since, w.heardAt)))
	// Cancelled under mu, so no fetch starts between the decision and this.
	if left <= 0 {
		cancel(errSilent)
	}
	return left
}

// warnSilent logs that a Watch of collector col was closed for silence, once
// until the collector is heard again.
func (r *Reads) warnSilent(col int) {
	r.mu.Lock()
	w := &r.watches[col]
	first := !w.silenced
	w.silenced = true
	r.mu.Unlock()
	if first {
		r.log.Warn("collector silent", "collector", collectorName(col), "after", r.silenceLimit())
	}
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
