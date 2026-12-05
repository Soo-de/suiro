package inputs

import (
	"errors"

	"github.com/Soo-de/suiro/internal/model"
)

var errNotImplemented = errors.New("inputs: not implemented")

// BundleInput is what Assemble builds a model.Bundle from.
type BundleInput struct {
	Kind        model.AnalysisKind
	Environment string
	// PullRequest is set iff Kind is pr.
	PullRequest *model.PullRequest
	Sources     []model.Source   // any order
	Snapshots   []model.Snapshot // at most one per source, any order
	// UsedNamespaces holds extra namespaces per git source (the server's
	// fallback); nil in local mode.
	UsedNamespaces map[model.SourceID][]string
	Problems       []model.Problem // found before assembly
	Profile        model.ClusterProfile
	Rules          model.RuleSet
	Before         *model.Analysis
}

// Assemble builds the Bundle of in.
func Assemble(in BundleInput, l model.Limits) (model.Bundle, error) {
	return model.Bundle{}, errNotImplemented
}
