package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// The probe paths, outside /api/v1 and no part of the public API.
const (
	livezPath  = "/livez"
	readyzPath = "/readyz"
)

// readyTimeout bounds the database check of one readiness request; the Helm
// chart's readiness probe waits longer.
const readyTimeout = 2 * time.Second

// pinger is the database readiness depends on.
type pinger interface {
	Ping(context.Context) error
}

// withHealth answers GET and HEAD on the probe paths and sends everything else
// to next. /livez is 200 without touching db. /readyz is 503 while db does not
// answer a ping and 200 otherwise, always 200 with a nil db. The ping's error
// is only logged, once when db stops answering and once when it is back.
func withHealth(next http.Handler, db pinger, log *slog.Logger) http.Handler {
	ready := &readiness{db: db, log: log}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe := r.URL.Path == livezPath || r.URL.Path == readyzPath
		if !probe || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		status, body := http.StatusOK, "ok\n"
		if r.URL.Path == readyzPath && !ready.check(r.Context()) {
			status, body = http.StatusServiceUnavailable, "database unavailable\n"
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		// A probe that went away needs no answer.
		_, _ = io.WriteString(w, body)
	})
}

// readiness pings db and remembers the last outcome, so that only a change is
// logged. It is safe for concurrent use.
type readiness struct {
	db  pinger
	log *slog.Logger

	mu   sync.Mutex
	down bool
}

func (s *readiness) check(ctx context.Context) bool {
	if s.db == nil {
		return true
	}
	// A client that hangs up says nothing about the database.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readyTimeout)
	defer cancel()
	err := s.db.Ping(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil && !s.down:
		s.log.WarnContext(ctx, "database does not answer; not ready", "err", err)
	case err == nil && s.down:
		s.log.InfoContext(ctx, "database answers again; ready")
	}
	s.down = err != nil
	return err == nil
}
