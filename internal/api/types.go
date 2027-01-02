package api

import (
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// The response bodies that are not model types; openapi.yaml describes them.
// A list field without omitempty must be set to an empty slice rather than
// left nil, since the API never writes null.

// EnvironmentList is the body of listEnvironments.
type EnvironmentList struct {
	// Items are sorted by Name.
	Items []Environment `json:"items"`
	// Next is the cursor of the following page; empty on the last one.
	Next string `json:"next,omitempty"`
}

// Environment is one registered environment and the analyses to show for it.
type Environment struct {
	Name string `json:"name"`
	// Baseline is the baseline in force, done or partial; nil before the
	// first one.
	Baseline *AnalysisRef `json:"baseline,omitempty"`
	// LatestAttempt is the newest baseline analysis when it did not succeed:
	// set when it is newer than Baseline, or when Baseline is nil.
	LatestAttempt *AnalysisRef `json:"latestAttempt,omitempty"`
}

// AnalysisRef names one stored analysis.
type AnalysisRef struct {
	ID        model.AnalysisID     `json:"id"`
	Status    model.AnalysisStatus `json:"status"`
	CreatedAt time.Time            `json:"createdAt"`
}

// AnalysisList is the body of listAnalyses.
type AnalysisList struct {
	// Items are newest first.
	Items []ListedAnalysis `json:"items"`
	// Next is an opaque cursor; empty on the last page.
	Next string `json:"next,omitempty"`
}

// ListedAnalysis is one stored analysis without its content.
type ListedAnalysis struct {
	ID          model.AnalysisID     `json:"id"`
	Environment string               `json:"environment"`
	Kind        model.AnalysisKind   `json:"kind"`
	Status      model.AnalysisStatus `json:"status"`
	CreatedAt   time.Time            `json:"createdAt"`
	// RepoURL and PullRequest are set for a pull request's analysis only.
	RepoURL     string `json:"repoURL,omitempty"`
	PullRequest int    `json:"pullRequest,omitempty"`
	// ToolVersion is the Suiro version that computed the result.
	ToolVersion string `json:"toolVersion"`
	// Verdicts is the sum of the summary's edges; absent for an analysis that
	// is neither done nor partial, which is never clean.
	Verdicts *VerdictCounts `json:"verdicts,omitempty"`
	// NewFindings is the number of the summary's findings marked new; absent
	// also when there was no previous result to compare with.
	NewFindings *int `json:"newFindings,omitempty"`
}

// SourceList is the body of listSources.
type SourceList struct {
	// Items are sorted by ID.
	Items []RegisteredSource `json:"items"`
	// Collectors are those that read a source of the environment, sorted by
	// Name; none in bundle mode.
	Collectors []Collector `json:"collectors,omitempty"`
}

// Collector is one collector and whether the server still hears from it.
type Collector struct {
	Name   string `json:"name"`
	Silent bool   `json:"silent"`
	// LastHeardAt is when a report or read last arrived; zero when nothing was
	// heard since the server started.
	LastHeardAt time.Time `json:"lastHeardAt,omitzero"`
}

// RegistrationState says whether a registration file's content is used.
type RegistrationState string

const (
	// RegistrationInForce: the current content is used.
	RegistrationInForce RegistrationState = "in-force"
	// RegistrationRefused: the current content cannot be read or breaks a rule.
	RegistrationRefused RegistrationState = "refused"
	// RegistrationLeftOut: the content is valid but not used.
	RegistrationLeftOut RegistrationState = "left-out"
)

// RegistrationList is the body of listRegistrations.
type RegistrationList struct {
	// FolderError says why the folder cannot be read now; Items are then those
	// of the last good read.
	FolderError string `json:"folderError,omitempty"`
	// Items are sorted by Path.
	Items []Registration `json:"items"`
}

// Registration is one registration file.
type Registration struct {
	Path string `json:"path"`
	// Kind, Name, Team and Environment say what the file registers; empty when
	// not known.
	Kind        string            `json:"kind,omitempty"`
	Name        string            `json:"name,omitempty"`
	Team        string            `json:"team,omitempty"`
	Environment string            `json:"environment,omitempty"`
	State       RegistrationState `json:"state"`
	// Reason is empty when in force, and never holds a value that may be a
	// secret.
	Reason         string `json:"reason,omitempty"`
	EarlierInForce bool   `json:"earlierInForce"`
}

// RegisteredSource is one registered git application and the read the server
// holds of it.
type RegisteredSource struct {
	ID             model.SourceID   `json:"id"`
	Team           string           `json:"team"`
	Application    string           `json:"application"`
	RepoURL        string           `json:"repoURL"`
	Path           string           `json:"path"`
	TargetRevision string           `json:"targetRevision"`
	Render         model.RenderKind `json:"render"`
	Namespace      string           `json:"namespace"`
	// State is how git-collector last reported the source; empty in bundle mode.
	State model.SourceState `json:"state,omitempty"`
	// Reason and Message are set only with an error State.
	Reason  model.ReasonCode `json:"reason,omitempty"`
	Message string           `json:"message,omitempty"`
	// Revision and ReadAt belong to the held target-branch read; empty when
	// none is held.
	Revision string    `json:"revision,omitempty"`
	ReadAt   time.Time `json:"readAt,omitzero"`
}

// AnalysisSummary is the body of getAnalysis: a model.Analysis with its paths
// counted per group pair instead of listed. The fields it shares with
// model.Analysis mean what they mean there.
type AnalysisSummary struct {
	ID               model.AnalysisID     `json:"id,omitempty"`
	Kind             model.AnalysisKind   `json:"kind"`
	Environment      string               `json:"environment"`
	Status           model.AnalysisStatus `json:"status"`
	CreatedAt        time.Time            `json:"createdAt,omitzero"`
	Fingerprint      model.Digest         `json:"fingerprint"`
	ToolVersion      string               `json:"toolVersion"`
	SchemaVersion    int                  `json:"schemaVersion"`
	AlgorithmVersion int                  `json:"algorithmVersion"`
	RuleSetVersion   int64                `json:"ruleSetVersion"`
	Inputs           []model.SnapshotRef  `json:"inputs"`
	Profile          model.ClusterProfile `json:"profile"`
	Limits           model.Limits         `json:"limits"`
	Unexamined       []model.Unexamined   `json:"unexamined"`
	Endpoints        []model.Endpoint     `json:"endpoints"`
	// Edges are sorted by source group, then destination group: namespaces
	// before endpoints, each by name.
	Edges    []Edge          `json:"edges"`
	Findings []model.Finding `json:"findings"`
	Problems []model.Problem `json:"problems"`
}

// Edge counts the paths from one group to another.
type Edge struct {
	Source      EdgeGroup     `json:"source"`
	Destination EdgeGroup     `json:"destination"`
	Verdicts    VerdictCounts `json:"verdicts"`
}

// EdgeGroup is one end of an Edge. Exactly one field is set: Namespace for
// workloads, Endpoint for any other endpoint.
type EdgeGroup struct {
	Namespace string            `json:"namespace,omitempty"`
	Endpoint  model.EndpointKey `json:"endpoint,omitempty"`
}

// VerdictCounts counts paths, not connections, by verdict.
type VerdictCounts struct {
	Allow     int `json:"allow"`
	Deny      int `json:"deny"`
	Placement int `json:"placement"`
	Unknown   int `json:"unknown"`
}

// PathList is the body of listPaths: one page of path summaries.
type PathList struct {
	// Items are in PathKey order.
	Items []model.Path `json:"items"`
	// Next is an opaque cursor; empty on the last page.
	Next string `json:"next,omitempty"`
}

// ReasonList is the body of listReasons.
type ReasonList struct {
	// Items are sorted by Code.
	Items []Reason `json:"items"`
}

// Reason is one reason code and what it does to verdicts.
type Reason struct {
	Code  model.ReasonCode  `json:"code"`
	Level model.ReasonLevel `json:"level"`
	Scope model.ReasonScope `json:"scope"`
}

// Error is the body of every error response: RFC 9457 problem details with a
// code extension. It is unrelated to model.Problem.
type Error struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	// Detail is for people.
	Detail string `json:"detail"`
	// Code is for programs: stable and kebab-case.
	Code string `json:"code"`
}
