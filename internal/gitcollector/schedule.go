package gitcollector

import (
	"context"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
)

// phase is where an entry's read stands.
type phase int

const (
	phaseIdle phase = iota
	phaseQueued
	phaseResolving
	phaseReading
)

// published is a complete read and the definition it was read from.
type published struct {
	snap model.Snapshot
	git  model.GitSource
}

// entry is one watched source. All fields are guarded by Service.mu.
type entry struct {
	src model.Source // own copy
	// account is "host/owner" of the repository, lower-case; "" when the URL does not parse.
	account string
	// full is set while a full read is owed: at creation and by Refresh, cleared only by a published read.
	full  bool
	phase phase

	due   time.Time
	seq   uint64
	index int // position in the poll heap; -1 outside it

	cancel  context.CancelFunc // of the running read
	removed bool

	state   model.SourceState
	reason  model.ReasonCode
	message string
	reads   map[model.ReadKey]published
	status  model.SourceStatus // last built
}

// newEntry returns a connecting entry for src, which it keeps.
func newEntry(src model.Source) *entry {
	e := &entry{
		src:   src,
		full:  true,
		index: -1,
		state: model.SourceConnecting,
		reads: make(map[model.ReadKey]published),
	}
	if repo, err := githubapp.ParseRepoURL(src.Git.RepoURL); err == nil {
		e.account = repo.Host + "/" + strings.ToLower(repo.Owner)
	}
	e.status = buildStatus(e)
	return e
}

// enqueue puts e last in the queue of reads to start. The caller holds s.mu
// and signals s.cond.
func (s *Service) enqueue(e *entry) {
	e.phase = phaseQueued
	s.queue = append(s.queue, e)
}

// retire ends e: its running read is canceled and nothing more is published
// or emitted for it. The caller holds s.mu.
func (s *Service) retire(e *entry) {
	e.removed = true
	if e.cancel != nil {
		e.cancel()
	}
}

// touch rebuilds e's status and, when it changed, marks e for the watcher.
// The caller holds s.mu.
func (s *Service) touch(e *entry) {
	st := buildStatus(e)
	if statusEqual(e.status, st) {
		return
	}
	e.status = st
	s.markDirty(e.src.ID)
}
