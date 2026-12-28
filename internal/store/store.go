package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// ErrNotFound is returned when the asked-for record does not exist.
var ErrNotFound = errors.New("store: not found")

// ErrUnreadable is returned when the asked-for record exists but this build
// cannot read it: it is damaged, or of a format this build does not know. A
// failed connection is never ErrUnreadable. Analysis and the AnalysisStore's
// Latest methods then still return the record's ID and CreatedAt.
var ErrUnreadable = errors.New("store: record cannot be read")

// ErrMapExpired is returned for an analysis whose full map was removed because
// of its age: only its short record (see AnalysisStore.Analyses) and its events
// are left. It is never returned for an unknown ID or a damaged record.
var ErrMapExpired = errors.New("store: map expired")

// Store is everything the server persists. The PostgreSQL implementation
// is the product; an in-memory one serves tests.
// Every method returns an error wrapping ctx.Err() once ctx is done, never
// ErrNotFound, and a save called with a done ctx stores nothing.
type Store interface {
	ReadStore
	AnalysisStore
	RuleStore
	ProfileStore
	AccountStore
	AuditLog
}

// ReadStore keeps collectors' reads. Snapshot bodies are stored once per
// digest; history comes from here because neither GitHub nor AWS keeps it.
// Retention may remove a body, with its reads, once no stored analysis rests on
// it (model.Analysis.Inputs), it is no key's latest read and it was neither
// saved nor loaded in the last day; Snapshot then returns ErrNotFound. So a
// stored analysis can always give core.Analyzer.Explain its snapshots back.
// The latest read of a key is the last one saved, whatever its read times.
type ReadStore interface {
	// SaveRead records a complete read. When the latest read of the same key
	// has the same digest and contract version, only its LastCompleteReadAt
	// moves. The body stored for the digest stays as it is while it can be
	// read, otherwise s's replaces it.
	SaveRead(ctx context.Context, s model.Snapshot) error
	// LatestReads returns the latest record of every ReadKey, for inputs to
	// compare with what collectors announce after a restart.
	LatestReads(ctx context.Context) ([]ReadRecord, error)
	// Snapshot loads the newest stored read of key whose digest is d: its
	// own Key, PullRequest, Revision and read times, with Objects and
	// Problems from the body stored once for d. Reads of other keys that
	// share the digest never leak into the result. It returns ErrNotFound
	// when key has no read with digest d or its body is gone, and
	// ErrUnreadable when they are there but cannot be read.
	Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error)
}

// ReadRecord is a stored read without its body.
type ReadRecord struct {
	Key                model.ReadKey
	PullRequest        *model.PullRequest
	Revision           string
	Digest             model.Digest
	ContractVersion    int
	ReadAt             time.Time
	LastCompleteReadAt time.Time
}

// AnalysisStore keeps analyses with their paths, changes and findings, and as
// events what each changed and how the states of sources changed. An
// analysis is stored once it has finished, failed ones included. inputs
// decides whether to skip an analysis from LatestBaseline and
// LatestPullRequest (see package inputs).
// Newest means the largest ID.
//
// Retention may remove an old baseline's map: its Analysis, Paths and PathSet
// then return ErrMapExpired, while Analyses still lists it until its record
// goes too. It never removes the map of an environment's baseline in force,
// newest attempt or last ten completed baselines.
//
// Analysis and the Latest methods return everything SaveAnalysis stored except
// the paths, changes and Transition. Their zero model.Analysis.Paths means "not
// read", never "has none": PathSet returns both, and Paths pages through the
// paths. A Transition (its causes, added endpoints and verdicts) is saved as
// events, with the analysis or not at all, and is never returned.
type AnalysisStore interface {
	// SaveAnalysis stores a, which must pass pathset.Validate, and returns its
	// new ID, larger than every earlier one. a's ID and CreatedAt are
	// ignored: the store sets CreatedAt from its clock as it allocates the ID, in UTC to the
	// microsecond, so CreatedAt follows ID order while the clock does not
	// go back. It refuses an endpoint key that is not valid UTF-8.
	SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error)
	// Analysis returns analysis id with the zero Paths, or ErrNotFound.
	Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error)
	// LatestBaseline returns the environment's newest baseline whose status
	// is AnalysisDone or AnalysisPartial.
	LatestBaseline(ctx context.Context, environment string) (model.Analysis, error)
	// LatestBaselineAttempt returns the environment's newest baseline analysis,
	// whatever its status, so one that did not succeed can be shown.
	LatestBaselineAttempt(ctx context.Context, environment string) (model.Analysis, error)
	// LatestPullRequest returns the newest analysis of one pull request in
	// environment, whatever its status. One pull request can feed several
	// environments, because registrations in several environments can read
	// the same repository.
	LatestPullRequest(ctx context.Context, environment, repoURL string, number int) (model.Analysis, error)
	// Analyses returns the analyses f keeps as short records, newest first,
	// from the first ID below before; 0 starts at the newest. limit is the most
	// records to return: 0 means the store's default, a negative one is an
	// error. It reads no document and no paths, so an analysis costs the same
	// whatever its size. Nothing kept is an empty page, never ErrNotFound.
	Analyses(ctx context.Context, f AnalysisFilter, before model.AnalysisID, limit int) (AnalysisPage, error)
	// Paths returns one page of the paths of analysis id that f keeps, in
	// canonical order (see package model), after p.After. It returns
	// ErrNotFound when the analysis does not exist.
	Paths(ctx context.Context, id model.AnalysisID, f PathFilter, p Page) (PathPage, error)
	// PathSet returns every path and change of analysis id in packed form
	// (see package pathset), the caller's to keep. It returns ErrNotFound
	// when the analysis does not exist, and an error rather than a set with a
	// packet missing, altered or of another analysis.
	PathSet(ctx context.Context, id model.AnalysisID) (model.PathSet, error)
	// SaveSourceStates records an event for every source of environment whose
	// state differs from the last one recorded. states are all its registered
	// sources: one missing from them is recorded as no longer registered. An
	// empty State means not known now and records nothing. Saving the same
	// states again records nothing, so a failed save is made up by the next.
	SaveSourceStates(ctx context.Context, environment string, states []SourceStatus) error
}

// SourceStatus is the state of one source and what the collector said of it.
type SourceStatus struct {
	Source model.SourceID
	State  model.SourceState
	Cause  model.Cause
}

// AnalysisFilter narrows the list of analyses: a zero field keeps every
// analysis, and the set fields must all hold.
type AnalysisFilter struct {
	Environment string
	Kind        model.AnalysisKind
	// RepoURL and PullRequest are those of the pull request analyzed.
	RepoURL     string
	PullRequest int
	// Completed keeps only analyses that are done or partial.
	Completed bool
}

// AnalysisRecord is what a list shows of one stored analysis.
type AnalysisRecord struct {
	ID          model.AnalysisID
	CreatedAt   time.Time
	Environment string
	Kind        model.AnalysisKind
	Status      model.AnalysisStatus
	// RepoURL and PullRequest are zero without a pull request.
	RepoURL     string
	PullRequest int
	// ToolVersion is the Suiro version that computed the result.
	ToolVersion string
	// Compared says that there was a previous result to compare with. Without
	// it NewFindings counts every finding that is not satisfied.
	Compared bool
	AnalysisCounts
}

// AnalysisCounts are taken when an analysis is saved. A failed analysis has
// only zeros, which never mean clean.
type AnalysisCounts struct {
	// Allow, Deny, Placement and Unknown count the paths by verdict.
	Allow, Deny, Placement, Unknown int
	// NewFindings counts the findings marked New.
	NewFindings int
}

// AnalysisPage is one page of analyses.
type AnalysisPage struct {
	Records []AnalysisRecord
	// More says that more analyses follow the last one returned.
	More bool
}

// PathFilter narrows the paths of one analysis: a zero field keeps every
// path, and the set fields must all hold.
type PathFilter struct {
	// Namespaces keeps paths with a workload end in one of them.
	Namespaces []string
	// SourceNamespaces keeps paths whose source is a workload in one of
	// them, and DestinationNamespaces those whose destination is.
	SourceNamespaces      []string
	DestinationNamespaces []string
	// NodeGroups keeps paths with an end that has a placement class in one
	// of them.
	NodeGroups []string
	// Endpoint keeps paths with this endpoint at either end.
	Endpoint model.EndpointKey
	// Source, Destination and Ports ask about one path: Source and
	// Destination must equal the key's, and Ports must overlap its range.
	Source      model.EndpointKey
	Destination model.EndpointKey
	Ports       *model.PortRange
	// Verdicts keeps paths with one of these verdicts.
	Verdicts []model.Verdict
}

// Page is a position in a list of paths.
type Page struct {
	// After is the key of the last path already read; the zero key starts
	// at the first path.
	After model.PathKey
	// Limit is the most paths to return; 0 means the store's default.
	Limit int
}

// PathPage is one page of paths.
type PathPage struct {
	Paths []model.Path
	// More says that more paths follow the last one returned.
	More bool
}

// RuleStore keeps forbidden-path rules, hygiene checks and exceptions,
// versioned: rows are appended, never changed in place.
type RuleStore interface {
	// RuleSet returns the active rules as of version; 0 means current.
	RuleSet(ctx context.Context, version int64) (model.RuleSet, error)
	// Rules returns the latest revision of every rule, disabled ones
	// included, for the admin page.
	Rules(ctx context.Context) ([]RuleRevision, error)
	// SaveRule appends a revision and returns the new rule-set version.
	SaveRule(ctx context.Context, r RuleRevision) (int64, error)
	// Exceptions returns the exceptions in force at t: not revoked and not
	// expired.
	Exceptions(ctx context.Context, at time.Time) ([]Exception, error)
	SaveException(ctx context.Context, e Exception) (int64, error)
	RevokeException(ctx context.Context, id int64, at time.Time) error
}

// RuleState is a rule revision's state.
type RuleState string

const (
	RuleActive   RuleState = "active"
	RuleDisabled RuleState = "disabled"
	RuleDeleted  RuleState = "deleted"
)

// RuleRevision is one revision of a forbidden path or hygiene rule. Exactly
// one of Path and Hygiene is set.
type RuleRevision struct {
	// Version is the rule-set version this revision created; set by
	// SaveRule.
	Version     int64
	Key         string
	Builtin     bool
	Name        string
	Description string
	Path        *model.Expectation
	Hygiene     *model.HygieneRule
	State       RuleState
	// ChangedBy is empty for the install seed.
	ChangedBy string
	ChangedAt time.Time
}

// Exception is a time-limited permission for one forbidden path or object.
// It is matched to findings when results are read, by Rule and Subject
// (model.Finding.Subject): for a forbidden path the PathKey string, so an
// exception covers that one path, and another path that breaks the same
// rule still warns.
type Exception struct {
	ID          int64
	Rule        string
	Subject     string
	RequestedBy string
	Reason      string
	ExpiresAt   time.Time
	CreatedBy   string
	RevokedAt   time.Time
}

// ProfileStore keeps the admin-entered cluster profile of each environment:
// the values AWS cannot tell, entered on the settings page. inputs reads it
// into model.Bundle.Profile; the admin API saves it and appends an
// AuditEntry. Each analysis keeps the merged profile it assumed, so no
// history is kept here.
type ProfileStore interface {
	// Profile returns the environment's admin-entered profile, or the zero
	// ClusterProfile, every value unknown, when none was saved.
	Profile(ctx context.Context, environment string) (model.ClusterProfile, error)
	// SaveProfile replaces the environment's admin-entered profile. Every
	// value in it counts as model.ProfileFromAdmin; p.Sources is not stored.
	SaveProfile(ctx context.Context, environment string, p model.ClusterProfile) error
}

// AccountStore keeps local users and CI tokens. Neither a password nor a
// token is stored, only its hash.
type AccountStore interface {
	User(ctx context.Context, name string) (User, error)
	SaveUser(ctx context.Context, u User) error
	// CIToken looks a token up by the SHA-256 of its value.
	CIToken(ctx context.Context, hash model.Digest) (CIToken, error)
	SaveCIToken(ctx context.Context, t CIToken) (int64, error)
	RevokeCIToken(ctx context.Context, id int64, at time.Time) error
}

// User is a local account.
type User struct {
	Name string
	// PasswordHash is an Argon2id hash in PHC string form.
	PasswordHash string
	Role         model.Role
	Scopes       []model.Scope
	// DisabledAt is set instead of deleting, so the audit log keeps its
	// actor.
	DisabledAt time.Time
}

// CIToken is a CLI credential bound to one application: it may only ask
// for results within that application's scope, and it expires.
type CIToken struct {
	ID int64
	// Prefix is the token's first characters, to recognize it in lists.
	Prefix    string
	Hash      model.Digest
	Owner     model.Owner
	CreatedBy string
	ExpiresAt time.Time
	RevokedAt time.Time
}

// AuditLog records every change of rules, exceptions, tokens, users and the
// cluster profile with who and when. It is append-only: the server's
// database role has no UPDATE or DELETE on it.
type AuditLog interface {
	AppendAudit(ctx context.Context, e AuditEntry) error
}

// AuditEntry is one recorded change. Old and New never hold a password,
// token or other secret.
type AuditEntry struct {
	At time.Time
	// Actor is the user name at the time, or "system".
	Actor string
	// Action is "<object type>.<verb>", e.g. "forbidden_rule.update".
	Action     string
	ObjectType string
	ObjectID   string
	Old        json.RawMessage
	New        json.RawMessage
}
