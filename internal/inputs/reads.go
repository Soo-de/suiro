package inputs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
)

// ReadsConfig is what NewReads builds a Reads from.
type ReadsConfig struct {
	RegistrationsDir string        // path of the registrations folder; required
	ReloadInterval   time.Duration // > 0; how often the folder is scanned
	Git              rpc.Collector // reads git sources; nil = no git-collector address
	Cloud            rpc.Collector // reads aws and cluster sources; nil = no cloud-collector address
	Heartbeat        time.Duration // the collectors' heartbeat interval; > 0
	Store            store.ReadStore
	// GlobalProfile is the admin profile of every environment whose
	// registration carries none: View returns it, and the aws source carries
	// its KeptTagKeys. The caller must not change it afterwards.
	GlobalProfile model.ClusterProfile
	// Kinds are the source kinds the analyzer reads: a file with a source of
	// another kind is refused. nil = every kind.
	Kinds []model.SourceKind
	// StaleAfter is the age past which a held aws or cluster read is reported
	// stale; 0 = reads never go stale.
	StaleAfter time.Duration
	Now        func() time.Time // the time ages are measured by; nil = time.Now
	// Changed, when set, is told that the View of an environment may differ:
	// after a source's State, Reason or Message changed, after a read was
	// accepted or rejected or went stale, and after a reload. An unchanged aws
	// or cluster read, which only moves ReadAt, is not told. It is called with
	// no lock held, possibly from several goroutines at once, never after Run
	// returns, and may call View.
	Changed func(environment string)
	Log     *slog.Logger // nil = discard
	Clock   Clock        // nil = system clock
}

// Reads keeps the server's reads of the registered sources. It is safe for
// concurrent use.
type Reads struct {
	// Set by NewReads and not changed after.
	dir        string
	fsys       fs.FS
	interval   time.Duration
	heartbeat  time.Duration
	collectors [collectorCount]rpc.Collector
	store      store.ReadStore
	global     model.ClusterProfile
	kinds      []model.SourceKind
	staleAfter time.Duration
	now        func() time.Time
	changed    func(environment string)
	log        *slog.Logger
	clock      Clock

	running atomic.Bool

	// folder keeps the registration files across scans; only NewReads and
	// then reloadLoop touch it.
	folder *registrationFolder

	// mu guards the fields below and the entries they hold. It is never held
	// across a collector call, a store call, a scan, a file read, a log call
	// or changed.
	mu        sync.Mutex
	regs      *Registrations     // the records in force
	files     []RegistrationFile // of the last good scan, sorted by Path
	folderErr string             // why the last scan failed; "" when it worked
	entries   map[model.SourceID]*sourceEntry
	watches   [collectorCount]watchState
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
	// Profile is the admin profile of the environment; it is shared with
	// Reads, so do not change it.
	Profile model.ClusterProfile
	// Collectors are those that read at least one of the Sources, sorted by
	// Name; nil when there is no source.
	Collectors []CollectorView
}

// CollectorView is whether the server still hears from one collector.
type CollectorView struct {
	Name   string // "cloud-collector" or "git-collector"
	Silent bool   // nothing heard for three heartbeats outside a fetch
	// LastHeardAt is when a status or snapshot last arrived; zero when nothing
	// was heard.
	LastHeardAt time.Time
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

// NewReads scans the registrations folder and loads the stored reads of the
// sources in force. It starts nothing and does not call Changed. A file that
// is invalid, or has a source of a kind not in Kinds or one no collector reads,
// is refused and logged without failing the start. It errors on an invalid
// config (empty path, ReloadInterval or Heartbeat <= 0, nil Store), a folder
// that cannot be read whole (wrapping the fs error) and a store failure other
// than a lost read.
func NewReads(ctx context.Context, c ReadsConfig) (*Reads, error) {
	r, err := newReads(c)
	if err != nil {
		return nil, err
	}
	scanned, err := scanRegistrations(r.fsys)
	if err != nil {
		return nil, fmt.Errorf("inputs: read the registrations folder: %w", err)
	}
	_, events := r.folder.update(scanned)
	r.logEvents(events)
	regs, err := r.folder.records()
	if err != nil {
		return nil, fmt.Errorf("inputs: derive the registrations: %w", err)
	}
	sources := r.sourcesOf(regs)
	r.regs, r.files = regs, r.folder.list()
	for _, src := range sources {
		r.entries[src.ID] = &sourceEntry{src: src}
	}
	for col, list := range watchLists(sources) {
		r.watches[col] = watchState{list: list, wake: make(chan struct{}, 1)}
	}
	if err := r.holdStored(ctx); err != nil {
		return nil, err
	}
	r.log.Info("registrations loaded", "dir", r.dir)
	return r, nil
}

// newReads checks c and returns a Reads with no registrations yet.
func newReads(c ReadsConfig) (*Reads, error) {
	switch {
	case c.RegistrationsDir == "":
		return nil, errors.New("inputs: no registrations folder is named")
	case c.ReloadInterval <= 0:
		return nil, fmt.Errorf("inputs: reload interval %v is not positive", c.ReloadInterval)
	case c.Heartbeat <= 0:
		return nil, fmt.Errorf("inputs: heartbeat %v is not positive", c.Heartbeat)
	case c.Store == nil:
		return nil, errors.New("inputs: no read store")
	}
	r := &Reads{
		dir:        c.RegistrationsDir,
		fsys:       os.DirFS(c.RegistrationsDir),
		interval:   c.ReloadInterval,
		heartbeat:  c.Heartbeat,
		collectors: [collectorCount]rpc.Collector{gitCollector: c.Git, cloudCollector: c.Cloud},
		store:      c.Store,
		global:     c.GlobalProfile,
		kinds:      slices.Clone(c.Kinds),
		staleAfter: c.StaleAfter,
		now:        c.Now,
		changed:    c.Changed,
		log:        cmp.Or(c.Log, slog.New(slog.DiscardHandler)),
		clock:      c.Clock,
		entries:    map[model.SourceID]*sourceEntry{},
	}
	if r.clock == nil {
		r.clock = systemClock{}
	}
	if r.now == nil {
		r.now = time.Now
	}
	r.folder = newRegistrationFolder(r.acceptSources)
	return r, nil
}

// acceptSources refuses a record with a source of a kind the analyzer does not
// read, or one no configured collector reads.
func (r *Reads) acceptSources(g registration) error {
	// The kind comes first: a collector would not make such a source analyzable.
	for _, src := range g.sources() {
		if r.kinds != nil && !slices.Contains(r.kinds, src.Kind) {
			return fmt.Errorf("this build cannot analyze %s sources yet: %s", src.Kind, src.ID)
		}
	}
	var unread []string
	for _, src := range g.sources() {
		if r.collectors[collectorOf(src.Kind)] == nil {
			unread = append(unread, string(src.ID))
		}
	}
	if len(unread) > 0 {
		return fmt.Errorf("no collector reads %s", strings.Join(unread, ", "))
	}
	return nil
}

// sourcesOf returns the sources of every environment of regs, sorted by ID.
func (r *Reads) sourcesOf(regs *Registrations) []model.Source {
	var sources []model.Source
	for _, env := range regs.names {
		profile, _ := regs.Profile(env, r.global)
		sources = append(sources, regs.environments[env].sourcesWith(profile)...)
	}
	slices.SortFunc(sources, func(a, b model.Source) int { return cmp.Compare(a.ID, b.ID) })
	return sources
}

// logEvents logs each new refusal and left-out reason of a scan.
func (r *Reads) logEvents(events []folderEvent) {
	for _, e := range events {
		file := filepath.Join(r.dir, filepath.FromSlash(e.path))
		if e.refused {
			r.log.Error("registration file refused", "file", file, "err", e.text)
		} else {
			r.log.Error("registration left out", "file", file, "reason", e.text)
		}
	}
}

// RegistrationFiles returns every registration file of the last good scan,
// sorted by Path. The slice is the caller's own.
func (r *Reads) RegistrationFiles() []RegistrationFile {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.files)
}

// FolderError says why the last scan of the registrations folder failed, ""
// when it worked. What RegistrationFiles returns is then of an earlier scan.
func (r *Reads) FolderError() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.folderErr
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
		if lostRead(err) {
			r.log.Warn("stored read cannot be used", "source", id, "digest", rec.Digest, "err", err)
			continue
		}
		if err != nil {
			return fmt.Errorf("inputs: load the stored read of %s: %w", id, err)
		}
		e.held = newHeldRead(id, snap)
		// The stored read keeps the times of the first read with this content.
		if _, ok := ages(e.src.Kind); ok {
			e.held.readAt = rec.LastCompleteReadAt
		}
		// Marked here so that the first baseline after a start already knows.
		e.held.stale = r.outdated(e.src.Kind, e.held.readAt, r.now())
	}
	return nil
}

// lostRead reports whether err, of ReadStore.Snapshot, says that this one read
// is gone or damaged, not that the store failed.
func lostRead(err error) bool {
	return errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrUnreadable)
}

// drop stops holding the read d of source id, so that the source's next status
// fetches and saves it again. It does not call Changed: accepting that read
// will.
func (r *Reads) drop(id model.SourceID, d model.Digest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.entries[id]; e != nil && e.held != nil && e.held.digest == d {
		e.held = nil
	}
}

// Run watches the collectors, rescans the registrations folder and, with a
// StaleAfter, looks for reads that went stale until ctx is done, then returns
// nil once everything it started has returned. It errors when called a second
// time.
func (r *Reads) Run(ctx context.Context) error {
	if !r.running.CompareAndSwap(false, true) {
		return errors.New("inputs: Reads.Run called twice")
	}
	r.startSilenceClocks()
	var wg sync.WaitGroup
	for col, collector := range r.collectors {
		if collector != nil {
			wg.Go(func() { r.watch(ctx, col) })
		}
	}
	wg.Go(func() { r.reloadLoop(ctx) })
	if r.staleAfter > 0 {
		wg.Go(func() { r.staleLoop(ctx) })
	}
	wg.Wait()
	return nil
}

// Environments returns the environments in force, sorted.
func (r *Reads) Environments() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.regs.Environments()
}

// View returns what is held of environment. It errors, wrapping
// ErrUnknownEnvironment, on one that is not in force.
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
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	registered, ok := r.regs.environments[environment]
	if !ok {
		return View{}, fmt.Errorf("%w: %q", ErrUnknownEnvironment, environment)
	}
	profile, _ := r.regs.Profile(environment, r.global)
	v := View{Environment: environment, Problems: r.regs.Problems(environment), Profile: profile}
	var reading [collectorCount]bool
	for _, src := range registered.sources {
		reading[collectorOf(src.Kind)] = true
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
	v.Collectors = r.collectorViews(reading, now)
	return v, nil
}

// collectorViews returns the views of the collectors reading marks, sorted by
// name. The caller holds mu.
func (r *Reads) collectorViews(reading [collectorCount]bool, now time.Time) []CollectorView {
	var out []CollectorView
	// In the order of their names.
	for _, col := range [...]int{cloudCollector, gitCollector} {
		if reading[col] {
			w := &r.watches[col]
			out = append(out, CollectorView{
				Name:        collectorName(col) + "-collector",
				Silent:      w.silent(now, r.silenceLimit()),
				LastHeardAt: w.heardAt,
			})
		}
	}
	return out
}

// ownSource is a copy of src that shares nothing with it.
func ownSource(src model.Source) model.Source {
	src = cloneSource(src)
	src.KeptTagKeys = slices.Clone(src.KeptTagKeys)
	return src
}
