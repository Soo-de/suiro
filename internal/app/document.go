package app

import (
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// analysisDocument is the JSON of an analysis with its paths and changes as
// lists: what the CLI prints and what a bundle file holds as its before side.
// The fields are written out because their order is the order of the keys; apart
// from the two lists they are those of model.Analysis, with the same tags.
type analysisDocument struct {
	ID               model.AnalysisID            `json:"id,omitempty"`
	Base             model.AnalysisID            `json:"base,omitempty"`
	Kind             model.AnalysisKind          `json:"kind"`
	Environment      string                      `json:"environment"`
	PullRequest      *model.PullRequest          `json:"pullRequest,omitempty"`
	Status           model.AnalysisStatus        `json:"status"`
	Fingerprint      model.Digest                `json:"fingerprint"`
	ToolVersion      string                      `json:"toolVersion"`
	SchemaVersion    int                         `json:"schemaVersion"`
	AlgorithmVersion int                         `json:"algorithmVersion"`
	RuleSetVersion   int64                       `json:"ruleSetVersion"`
	CreatedAt        time.Time                   `json:"createdAt,omitzero"`
	Inputs           []model.SnapshotRef         `json:"inputs"`
	Sources          []model.AnalyzedSource      `json:"sources,omitempty"`
	UsedNamespaces   map[model.SourceID][]string `json:"usedNamespaces,omitempty"`
	Profile          model.ClusterProfile        `json:"profile"`
	Endpoints        []model.Endpoint            `json:"endpoints"`
	Paths            []model.Path                `json:"paths"`
	Changes          []model.Change              `json:"changes,omitempty"`
	Findings         []model.Finding             `json:"findings,omitempty"`
	Problems         []model.Problem             `json:"problems,omitempty"`
	Unexamined       []model.Unexamined          `json:"unexamined"`
	Limits           model.Limits                `json:"limits"`
}

// newAnalysisDocument unpacks a. Paths is never nil, and the document shares
// memory with a. It errors when a's paths were not read or are damaged.
func newAnalysisDocument(a model.Analysis) (analysisDocument, error) {
	paths, changes, err := pathset.Unpack(a.Paths)
	if err != nil {
		return analysisDocument{}, err
	}
	if paths == nil {
		paths = []model.Path{}
	}
	return analysisDocument{
		ID:               a.ID,
		Base:             a.Base,
		Kind:             a.Kind,
		Environment:      a.Environment,
		PullRequest:      a.PullRequest,
		Status:           a.Status,
		Fingerprint:      a.Fingerprint,
		ToolVersion:      a.ToolVersion,
		SchemaVersion:    a.SchemaVersion,
		AlgorithmVersion: a.AlgorithmVersion,
		RuleSetVersion:   a.RuleSetVersion,
		CreatedAt:        a.CreatedAt,
		Inputs:           a.Inputs,
		Sources:          a.Sources,
		UsedNamespaces:   a.UsedNamespaces,
		Profile:          a.Profile,
		Endpoints:        a.Endpoints,
		Paths:            paths,
		Changes:          changes,
		Findings:         a.Findings,
		Problems:         a.Problems,
		Unexamined:       a.Unexamined,
		Limits:           a.Limits,
	}, nil
}
