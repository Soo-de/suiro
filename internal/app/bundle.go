package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/version"
)

// localLimits are high enough that no run is cut off: local mode analyzes the
// user's own file on the user's own machine. The server's bundle mode uses the
// same limits, for files the operator chose.
var localLimits = model.Limits{
	Endpoints:           1 << 20,
	Rules:               1 << 20,
	PrefixesPerEndpoint: 1 << 20,
	PortRangesPerPair:   1 << 20,
	Evaluations:         1 << 30,
}

func localAnalyzer() (core.Analyzer, error) {
	return core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace,
		core.Options{Limits: localLimits})
}

// readBundle reads exactly one model.Bundle from r. It errors on anything but
// one JSON value with known fields only, and on a bundle that breaks an
// ordering rule of model.Bundle or model.Snapshot, carries another contract
// version or a wrong digest, or lacks a snapshot for a source without an
// input-level problem naming it. What core refuses itself is left to core.
// hadBefore reports whether the file holds a before side, which must have known
// fields only as well and is left out of the bundle.
func readBundle(r io.Reader) (b model.Bundle, hadBefore bool, err error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return model.Bundle{}, false, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var file struct {
		model.Bundle
		Before *analysisDocument `json:"before"`
	}
	if err := d.Decode(&file); err != nil {
		return model.Bundle{}, false, fmt.Errorf("not a bundle: %w", err)
	}
	var rest json.RawMessage
	if err := d.Decode(&rest); !errors.Is(err, io.EOF) {
		return model.Bundle{}, false, errors.New("not a bundle: data follows the JSON value")
	}
	if err := checkBundle(file.Bundle); err != nil {
		return model.Bundle{}, false, err
	}
	return file.Bundle, file.Before != nil, nil
}

// checkBundle returns the first rule of readBundle that b breaks.
func checkBundle(b model.Bundle) error {
	if b.Kind != model.AnalysisBaseline && b.Kind != model.AnalysisPullRequest {
		return fmt.Errorf("kind %q is neither %q nor %q", b.Kind, model.AnalysisBaseline, model.AnalysisPullRequest)
	}
	if (b.PullRequest != nil) != (b.Kind == model.AnalysisPullRequest) {
		return fmt.Errorf("pullRequest must be set for kind %q and for no other", model.AnalysisPullRequest)
	}
	if err := checkOrder(b); err != nil {
		return err
	}
	read := make(map[model.SourceID]bool, len(b.Snapshots))
	for _, s := range b.Snapshots {
		if err := checkSnapshot(s); err != nil {
			return fmt.Errorf("snapshot of source %q: %w", s.Key.Source, err)
		}
		read[s.Key.Source] = true
	}
	return checkUnread(b, read)
}

// checkOrder checks the lists of b itself.
func checkOrder(b model.Bundle) error {
	if len(b.Sources) == 0 {
		return errors.New("no sources")
	}
	for i := 1; i < len(b.Sources); i++ {
		if b.Sources[i-1].ID >= b.Sources[i].ID {
			return fmt.Errorf("sources are not strictly ascending by ID at %q", b.Sources[i].ID)
		}
	}
	for i := 1; i < len(b.Snapshots); i++ {
		p, q := b.Snapshots[i-1].Key, b.Snapshots[i].Key
		if cmp.Or(cmp.Compare(p.Source, q.Source), cmp.Compare(p.PullRequest, q.PullRequest)) >= 0 {
			return fmt.Errorf("snapshots are not strictly ascending by key at source %q", q.Source)
		}
	}
	for i := 1; i < len(b.Problems); i++ {
		p, q := b.Problems[i-1], b.Problems[i]
		if cmp.Or(cmp.Compare(p.Reason, q.Reason), cmp.Compare(p.Subject, q.Subject)) > 0 {
			return fmt.Errorf("problems are not ordered by reason and subject at %q %q", q.Reason, q.Subject)
		}
	}
	return nil
}

func checkSnapshot(s model.Snapshot) error {
	if s.ContractVersion != model.ContractVersion {
		return fmt.Errorf("contractVersion %d, this build reads %d", s.ContractVersion, model.ContractVersion)
	}
	for i := 1; i < len(s.Objects); i++ {
		if s.Objects[i-1].Key >= s.Objects[i].Key {
			return fmt.Errorf("objects are not strictly ascending by key at %q", s.Objects[i].Key)
		}
	}
	digest, err := model.ComputeDigest(s)
	if err != nil {
		return err
	}
	if digest != s.Digest {
		return fmt.Errorf("digest %q does not match the computed digest %s", s.Digest, digest)
	}
	return nil
}

// checkUnread requires an input-level problem for every source without a
// snapshot, so that a missing read is never taken for a clean one.
func checkUnread(b model.Bundle, read map[model.SourceID]bool) error {
	explained := make(map[string]bool, len(b.Problems))
	for _, p := range b.Problems {
		if model.LevelOf(p.Reason) == model.LevelInput {
			explained[p.Subject] = true
		}
	}
	for _, s := range b.Sources {
		if !read[s.ID] && !explained[string(s.ID)] {
			return fmt.Errorf("source %q has no snapshot and no input-level problem naming it", s.ID)
		}
	}
	return nil
}

var errNoEnvironment = errors.New("bundle has no environment")

// serverBundle is b as bundle mode analyzes it under l, as environment: with
// its profile and rules, and with this build's tool version and fingerprint. It
// errors on an empty environment.
func serverBundle(b model.Bundle, environment string, l model.Limits) (model.Bundle, error) {
	if environment == "" {
		return model.Bundle{}, errNoEnvironment
	}
	b.Environment = environment
	b.ToolVersion = version.Version
	var err error
	if b.Fingerprint, err = model.ComputeFingerprint(b, l); err != nil {
		return model.Bundle{}, err
	}
	return b, nil
}

// localBundle is b as local mode analyzes it under l: without rules, with
// profile in place of b's (none when nil), and with this build's tool version
// and fingerprint. ignored reports whether b carried a profile or rules.
func localBundle(b model.Bundle, l model.Limits, profile *model.ClusterProfile) (local model.Bundle, ignored bool, err error) {
	carried, err := json.Marshal(b.Profile)
	if err != nil {
		return model.Bundle{}, false, err
	}
	ignored = string(carried) != "{}" || b.Rules.Version != 0 ||
		len(b.Rules.Forbidden)+len(b.Rules.Hygiene) > 0
	local = b
	local.Profile = model.ClusterProfile{}
	if profile != nil {
		local.Profile = *profile
	}
	local.Rules = model.RuleSet{}
	local.ToolVersion = version.Version
	local.Fingerprint, err = model.ComputeFingerprint(local, l)
	if err != nil {
		return model.Bundle{}, false, err
	}
	return local, ignored, nil
}
