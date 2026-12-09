package inputs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
)

// ErrNoCollector is wrapped when a registrations file has a source that no
// configured collector reads.
var ErrNoCollector = errors.New("inputs: no collector for the file's sources")

// ReadsConfig is what NewReads builds a Reads from.
type ReadsConfig struct {
	RegistrationsFile string        // path; required
	ReloadInterval    time.Duration // > 0; how often the file is read and hashed
	Git               rpc.Collector // reads git sources; nil = no git-collector address
	Cloud             rpc.Collector // reads aws and cluster sources; nil = no cloud-collector address
	Heartbeat         time.Duration // the collectors' heartbeat interval; > 0
	Store             store.ReadStore
	// Profiles is the admin profile by environment; only KeptTagKeys are
	// used, for the aws source. A missing environment counts as zero.
	Profiles map[string]model.ClusterProfile
	// Changed, when set, is told that the View of an environment may differ:
	// after a source's State, Reason or Message changed, after a read was
	// accepted or rejected, and after a reload. It is called with no lock
	// held, possibly from several goroutines at once, never after Run
	// returns, and may call View.
	Changed func(environment string)
	Log     *slog.Logger // nil = discard
	Clock   Clock        // nil = system clock
}

// Reads keeps the server's reads of the registered sources. It is safe for
// concurrent use.
type Reads struct {
	// Set by NewReads and not changed after.
	file       string
	interval   time.Duration
	heartbeat  time.Duration
	collectors [collectorCount]rpc.Collector
	store      store.ReadStore
	profiles   map[string]model.ClusterProfile
	changed    func(environment string)
	log        *slog.Logger
	clock      Clock

	running atomic.Bool

	// mu guards the fields below and the entries they hold. It is never held
	// across a collector call, a store call, a file read, a log call or
	// changed.
	mu      sync.Mutex
	regs    *Registrations
	hash    [sha256.Size]byte  // of the file in force
	refused *[sha256.Size]byte // of the content last refused; nil after a reload
	entries map[model.SourceID]*sourceEntry
	watches [collectorCount]watchState
}

// The collectors, as indexes.
const (
	gitCollector = iota
	cloudCollector
	collectorCount
)

func collectorOf(kind model.SourceKind) int {
	if kind == model.SourceGit {
		return gitCollector
	}
	return cloudCollector
}

// View is what Reads holds of one environment.
type View struct {
	Environment string
	Sources     []SourceView // the environment's registered sources, sorted by ID; the caller's own
	// Problems are Registrations.Problems of the environment and those of
	// each source, sorted as Assemble sorts problems; nil when none.
	Problems []model.Problem
}

// SourceView is one registered source and its read.
type SourceView struct {
	Source model.Source
	Digest model.Digest // of the held target-branch read; "" when none
	// State is from the latest status since the source was registered with
	// its current definition; "" before the first one.
	State   model.SourceState
	Reason  model.ReasonCode // of the latest status; "" before it
	Message string           // of the latest status; "" before it
	// Revision and ReadAt are the commit and finish time of the held
	// target-branch read; empty when none.
	Revision string
	ReadAt   time.Time
}

// NewReads loads the registrations file and the stored reads of its sources.
// It starts nothing and does not call Changed. It errors on an invalid config
// (empty path, ReloadInterval or Heartbeat <= 0, nil Store), an unreadable
// file (wrapping the os error), an invalid file (wrapping
// ErrInvalidRegistrations), a file with a source no collector reads (wrapping
// ErrNoCollector) and a store failure other than a missing read.
func NewReads(ctx context.Context, c ReadsConfig) (*Reads, error) {
	r, err := newReads(c)
	if err != nil {
		return nil, err
	}
	data, err := readRegistrations(r.file)
	if err != nil {
		return nil, fmt.Errorf("inputs: read the registrations file: %w", err)
	}
	loaded, err := r.load(data)
	if err != nil {
		return nil, err
	}
	r.regs, r.hash = loaded.regs, sha256.Sum256(data)
	for _, src := range loaded.sources {
		r.entries[src.ID] = &sourceEntry{src: src}
	}
	for col, list := range watchLists(loaded.sources) {
		r.watches[col] = watchState{list: list, wake: make(chan struct{}, 1)}
	}
	if err := r.holdStored(ctx); err != nil {
		return nil, err
	}
	r.log.Info("registrations loaded", "file", r.file)
	return r, nil
}

// newReads checks c and returns a Reads with no registrations yet.
func newReads(c ReadsConfig) (*Reads, error) {
	switch {
	case c.RegistrationsFile == "":
		return nil, errors.New("inputs: no registrations file is named")
	case c.ReloadInterval <= 0:
		return nil, fmt.Errorf("inputs: reload interval %v is not positive", c.ReloadInterval)
	case c.Heartbeat <= 0:
		return nil, fmt.Errorf("inputs: heartbeat %v is not positive", c.Heartbeat)
	case c.Store == nil:
		return nil, errors.New("inputs: no read store")
	}
	r := &Reads{
		file:       c.RegistrationsFile,
		interval:   c.ReloadInterval,
		heartbeat:  c.Heartbeat,
		collectors: [collectorCount]rpc.Collector{gitCollector: c.Git, cloudCollector: c.Cloud},
		store:      c.Store,
		profiles:   maps.Clone(c.Profiles),
		changed:    c.Changed,
		log:        cmp.Or(c.Log, slog.New(slog.DiscardHandler)),
		clock:      c.Clock,
		entries:    map[model.SourceID]*sourceEntry{},
	}
	if r.clock == nil {
		r.clock = systemClock{}
	}
	return r, nil
}

// readRegistrations reads file, no further than one byte past what
// LoadRegistrations accepts.
func readRegistrations(file string) ([]byte, error) {
	f, err := os.Open(file) //nolint:gosec // the server's configuration names the file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, maxYAMLBytes+1))
}

// loadedFile is a registrations file that loaded and has a collector for
// every source.
type loadedFile struct {
	regs    *Registrations
	sources []model.Source // of every environment, sorted by ID
}

// load errors, wrapping ErrInvalidRegistrations or ErrNoCollector, on content
// that must not come into force.
func (r *Reads) load(data []byte) (loadedFile, error) {
	regs, err := LoadRegistrations(data)
	if err != nil {
		return loadedFile{}, err
	}
	var sources []model.Source
	for _, env := range regs.Environments() {
		list, err := regs.Sources(env, r.profiles[env])
		if err != nil {
			return loadedFile{}, err
		}
		sources = append(sources, list...)
	}
	slices.SortFunc(sources, func(a, b model.Source) int { return cmp.Compare(a.ID, b.ID) })

	var unread []string
	for _, src := range sources {
		if r.collectors[collectorOf(src.Kind)] == nil {
			unread = append(unread, string(src.ID))
		}
	}
	if len(unread) > 0 {
		return loadedFile{}, fmt.Errorf("%w: %s", ErrNoCollector, strings.Join(unread, ", "))
	}
	return loadedFile{regs: regs, sources: sources}, nil
}

// holdStored takes the latest stored target-branch read of every registered
// source. It runs before r is shared.
func (r *Reads) holdStored(ctx context.Context) error {
	records, err := r.store.LatestReads(ctx)
	if err != nil {
		return fmt.Errorf("inputs: load the stored reads: %w", err)
	}
	for _, rec := range records {
		id := rec.Key.Source
		e, registered := r.entries[id]
		if !registered || rec.Key.PullRequest != 0 {
			continue
		}
		if rec.ContractVersion != model.ContractVersion {
			r.log.Warn("stored read of another contract version is not used",
				"source", id, "digest", rec.Digest)
			continue
		}
		snap, err := r.store.Snapshot(ctx, rec.Key, rec.Digest)
		if errors.Is(err, store.ErrNotFound) {
			r.log.Warn("stored read has no body and is not used", "source", id, "digest", rec.Digest, "err", err)
			continue
		}
		if err != nil {
			return fmt.Errorf("inputs: load the stored read of %s: %w", id, err)
		}
		e.held = newHeldRead(id, snap)
	}
	return nil
}

// Run watches the collectors and reloads the registrations file until ctx is
// done, then returns nil once everything it started has returned. It errors
// when called a second time.
func (r *Reads) Run(ctx context.Context) error {
	if !r.running.CompareAndSwap(false, true) {
		return errors.New("inputs: Reads.Run called twice")
	}
	var wg sync.WaitGroup
	for col, collector := range r.collectors {
		if collector != nil {
			wg.Go(func() { r.watch(ctx, col) })
		}
	}
	wg.Go(func() { r.reloadLoop(ctx) })
	wg.Wait()
	return nil
}

// Environments returns the environments of the file in force, sorted.
func (r *Reads) Environments() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.regs.Environments()
}

// View returns what is held of environment. It errors, wrapping
// ErrUnknownEnvironment, on one the file in force does not declare.
func (r *Reads) View(environment string) (View, error) {
	v, err := r.view(environment)
	if err != nil {
		return View{}, err
	}
	slices.SortFunc(v.Problems, compareProblem)
	return v, nil
}

// view is View with the problems unsorted.
func (r *Reads) view(environment string) (View, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	registered, ok := r.regs.environments[environment]
	if !ok {
		return View{}, fmt.Errorf("%w: %q", ErrUnknownEnvironment, environment)
	}
	v := View{Environment: environment, Problems: r.regs.Problems(environment)}
	for _, src := range registered.sources {
		e := r.entries[src.ID]
		sv := SourceView{Source: ownSource(e.src)}
		if e.held != nil {
			sv.Digest = e.held.digest
			sv.Revision, sv.ReadAt = e.held.revision, e.held.readAt
		}
		if e.status != nil {
			sv.State = e.status.State
			sv.Reason, sv.Message = e.status.Reason, e.status.Message
		}
		v.Sources = append(v.Sources, sv)
		v.Problems = append(v.Problems, sourceProblems(e)...)
	}
	if len(v.Problems) == 0 {
		v.Problems = nil
	}
	return v, nil
}

// ownSource is a copy of src that shares nothing with it.
func ownSource(src model.Source) model.Source {
	src = cloneSource(src)
	src.KeptTagKeys = slices.Clone(src.KeptTagKeys)
	return src
}
