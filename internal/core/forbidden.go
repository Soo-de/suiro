package core

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// forbiddenStatus is the status of one path under a forbidden rule: violated
// when any class pair passes, satisfied when every one is blocked, else
// unverifiable (see model.ExpectationStatus).
func forbiddenStatus(p model.Path) model.ExpectationStatus {
	switch {
	case p.Verdict == model.Allow || p.Verdict == model.PlacementDependent:
		return model.Violated
	case p.Outcomes != "":
		switch {
		case containsLetter(p.Outcomes, letterPass):
			return model.Violated
		case containsLetter(p.Outcomes, letterUndetermined):
			return model.Unverifiable
		}
		return model.Satisfied
	case p.Verdict == model.Deny:
		return model.Satisfied
	}
	return model.Unverifiable
}

func containsLetter(outcomes string, letter byte) bool {
	return strings.IndexByte(outcomes, letter) >= 0
}

// ruleMode is a forbidden rule's mode with the empty mode written warn.
func ruleMode(e model.Expectation) model.RuleMode {
	if e.Mode == "" {
		return model.ModeWarn
	}
	return e.Mode
}

// unmatchedAt is an Unmatched finding of a forbidden rule at a locator.
func unmatchedAt(e model.Expectation, locator string) model.Finding {
	f := *unmatched(e)
	f.Mode = ruleMode(e)
	f.Origin.Locator = locator
	return f
}

// openForbidden is a forbidden rule being judged over one side.
type openForbidden struct {
	rule model.Expectation
	// sources and targets are sorted by key, and both empty when either end of
	// the rule picks nothing.
	sources []model.EndpointKey
	targets []target
	// problem is that of the first untranslatable Service port.
	problem *sourced
	// found are the findings so far: the unmatched forms, then the paths.
	found []model.Finding
	// computed says that a computed pair of the rule was met.
	computed bool
	// before is the rule opened over the before side, nil when none is
	// compared. Its paths are only met, so it finds only what is unmatched.
	before *openForbidden
}

// openForbidden resolves e over j's endpoints. Cost O(forms × endpoints).
func (j *judge) openForbidden(e model.Expectation) *openForbidden {
	o := &openForbidden{rule: e}
	sources, badSources := j.pick(e.Origin.Source, e.Sources, false)
	destinations, badDestinations := j.pick(e.Origin.Source, e.Destinations, true)
	for _, locator := range slices.Concat(badSources, badDestinations) {
		o.found = append(o.found, unmatchedAt(e, locator))
	}
	if len(sources) == 0 || len(destinations) == 0 {
		// A side with no form has no form finding to report it, so the rule
		// is reported once as a whole and never read as satisfied.
		if (len(sources) == 0 && len(badSources) == 0) || (len(destinations) == 0 && len(badDestinations) == 0) {
			o.found = append(o.found, unmatchedAt(e, ""))
		}
		return o
	}
	o.sources = j.keys(sources)
	// The Service form picks only as the one form of the destinations, so
	// when it is set and picked, every destination is one of its backends.
	viaService := e.Destinations.Service != "" && !slices.Contains(badDestinations, "destinations.service")
	targets, failure := j.forbiddenTargets(e, destinations, viaService)
	o.targets = targets
	if failure != "" {
		o.problem = unresolvedPort(e, failure)
		f := unmatchedAt(e, "destinations.service")
		f.Reasons = []model.ReasonCode{model.ReasonServicePortUnresolved}
		o.found = append(o.found, f)
	}
	return o
}

// visit adds the findings on the paths of one source the rule picks, New
// included.
func (o *openForbidden) visit(rows sourceRows) {
	for _, d := range o.targets {
		paths := pathsTo(rows.after, d.key)
		if len(paths) == 0 {
			continue
		}
		o.computed = true
		first := len(o.found)
		o.found = appendPathFindings(o.found, o.rule, paths, d.ports)
		if o.before == nil || len(o.found) == first {
			continue
		}
		b := pairBefore{
			paths:   pathsTo(rows.before, d.key),
			ports:   o.before.portsOn(rows.source, d.key),
			changes: rows.changes,
		}
		for i := first; i < len(o.found); i++ {
			o.found[i].New = b.newPath(o.found[i], d.ports)
		}
	}
}

// meet notes whether a source the rule picks has a computed pair with one of
// its targets.
func (o *openForbidden) meet(paths []model.Path) {
	o.computed = o.computed || slices.ContainsFunc(o.targets, func(d target) bool {
		return len(pathsTo(paths, d.key)) > 0
	})
}

// portsOn returns the ports the rule forbids from source to destination, nil
// when it does not pick both.
func (o *openForbidden) portsOn(source, destination model.EndpointKey) []model.PortRange {
	if _, picked := slices.BinarySearch(o.sources, source); !picked {
		return nil
	}
	i, picked := slices.BinarySearchFunc(o.targets, destination, func(t target, k model.EndpointKey) int {
		return cmp.Compare(t.key, k)
	})
	if !picked {
		return nil
	}
	return o.targets[i].ports
}

// close returns the findings, once every source was visited.
func (o *openForbidden) close() []model.Finding {
	out := o.found
	if len(o.targets) > 0 && !o.computed {
		out = append(out, unmatchedAt(o.rule, ""))
	}
	if o.before == nil {
		return out
	}
	unmatchedBefore := map[string]bool{}
	for _, f := range o.before.close() {
		unmatchedBefore[f.Origin.Locator] = true
	}
	for i := range out {
		if f := &out[i]; f.Kind == model.FindingUnmatched {
			f.New = !unmatchedBefore[f.Origin.Locator]
		}
	}
	return out
}

// forbiddenTargets are the destinations with the rule's ports on each, as the
// named Service translates them when the destinations are its backends picked
// through it (viaService), and the first translation failure.
func (j *judge) forbiddenTargets(e model.Expectation, destinations []int, viaService bool) ([]target, string) {
	var ports []model.PortRange
	for _, r := range e.Ports {
		for _, protocol := range protocolsOf(r.Protocol) {
			ports = append(ports, model.PortRange{Protocol: protocol, From: r.From, To: r.To})
		}
	}
	if viaService {
		service := j.serviceName(e.Origin.Source, e.Destinations.Service)
		targets, failure := j.translate(service, destinations, ports)
		for n := range targets {
			targets[n].ports = unionPorts(targets[n].ports)
		}
		return targets, failure
	}
	ports = unionPorts(ports)
	targets := make([]target, len(destinations))
	for n, i := range destinations {
		targets[n] = target{j.endpoints[i].Key, ports}
	}
	return targets, ""
}

// unionPorts returns ports as sorted, disjoint ranges per protocol, so a path
// overlapping two of them is still met once.
func unionPorts(ports []model.PortRange) []model.PortRange {
	sorted := slices.Clone(ports)
	slices.SortFunc(sorted, func(a, b model.PortRange) int {
		if a.Protocol != b.Protocol {
			return cmp.Compare(a.Protocol, b.Protocol)
		}
		return int(a.From) - int(b.From)
	})
	var out []model.PortRange
	for _, r := range sorted {
		if last := len(out) - 1; last >= 0 && out[last].Protocol == r.Protocol && int(r.From) <= int(out[last].To)+1 {
			out[last].To = max(out[last].To, r.To)
			continue
		}
		out = append(out, r)
	}
	return out
}

// appendPathFindings adds one finding for each path of a pair that overlaps
// ports and is not satisfied.
func appendPathFindings(out []model.Finding, e model.Expectation, paths []model.Path, ports []model.PortRange) []model.Finding {
	for _, p := range paths {
		if !overlapsAny(p.Key.Ports, ports) {
			continue
		}
		status := forbiddenStatus(p)
		if status == model.Satisfied {
			continue
		}
		f := model.Finding{
			Kind: model.FindingForbidden, Rule: e.ID, Subject: p.Key.String(), Status: status, New: true,
			Mode: ruleMode(e), Paths: []model.PathKey{p.Key}, Origin: e.Origin,
		}
		if status == model.Unverifiable {
			f.Reasons = slices.Clone(p.Reasons)
		}
		out = append(out, f)
	}
	return out
}

func overlapsAny(r model.PortRange, ports []model.PortRange) bool {
	return slices.ContainsFunc(ports, func(q model.PortRange) bool {
		return q.Protocol == r.Protocol && q.From <= r.To && r.From <= q.To
	})
}
