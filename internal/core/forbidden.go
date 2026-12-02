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

// judgeForbidden returns the findings of a forbidden rule over the after
// paths, and the problem of its first untranslatable Service port. Its cost
// is that of forbidden over the after paths; with a compared Before it adds
// that of markForbidden.
func (j *judge) judgeForbidden(e model.Expectation) ([]model.Finding, *sourced) {
	out, targets, problem := j.forbidden(e)
	if j.before != nil {
		j.before.markForbidden(e, out, targets)
	}
	return out, problem
}

// forbidden judges e over j's paths: the findings (all New), the targets
// they were judged on and the problem of the first untranslatable port. Its
// cost is O(forms × endpoints) plus O(sources × destinations × paths of a
// pair × port ranges of the rule).
func (j *judge) forbidden(e model.Expectation) ([]model.Finding, []target, *sourced) {
	sources, badSources := j.pick(e.Origin.Source, e.Sources, false)
	destinations, badDestinations := j.pick(e.Origin.Source, e.Destinations, true)
	var out []model.Finding
	for _, locator := range slices.Concat(badSources, badDestinations) {
		out = append(out, unmatchedAt(e, locator))
	}
	if len(sources) == 0 || len(destinations) == 0 {
		// A side with no form has no form finding to report it, so the rule
		// is reported once as a whole and never read as satisfied.
		if (len(sources) == 0 && len(badSources) == 0) || (len(destinations) == 0 && len(badDestinations) == 0) {
			out = append(out, unmatchedAt(e, ""))
		}
		return out, nil, nil
	}
	// The Service form picks only as the one form of the destinations, so
	// when it is set and picked, every destination is one of its backends.
	viaService := e.Destinations.Service != "" && !slices.Contains(badDestinations, "destinations.service")
	targets, failure := j.forbiddenTargets(e, destinations, viaService)
	var problem *sourced
	if failure != "" {
		origin := e.Origin
		problem = &sourced{model.Problem{
			Reason: model.ReasonServicePortUnresolved, Subject: e.ID, Message: failure, Origin: &origin,
		}, origin.Source}
		f := unmatchedAt(e, "destinations.service")
		f.Reasons = []model.ReasonCode{model.ReasonServicePortUnresolved}
		out = append(out, f)
	}
	computed := false
	for _, i := range sources {
		for _, d := range targets {
			paths, ok := j.paths[pairKey{j.endpoints[i].Key, d.key}]
			if !ok {
				continue
			}
			computed = true
			out = appendPathFindings(out, e, paths, d.ports)
		}
	}
	if !computed {
		out = append(out, unmatchedAt(e, ""))
	}
	return out, targets, problem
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
