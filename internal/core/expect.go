package core

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// pairKey is the two ends of a path.
type pairKey struct{ source, destination model.EndpointKey }

// judge holds what every expectation of one analysis is judged against.
type judge struct {
	// endpoints are sorted by Key.
	endpoints []model.Endpoint
	// registered is the registered namespace of each git source.
	registered map[model.SourceID]string
	// applications is the owner of each git source as "<team>/<name>". The
	// sources are those of one environment, so a name picks one of them.
	applications map[model.SourceID]string
	// paths are the paths of each computed pair, in path order.
	paths map[pairKey][]model.Path
	// before is nil unless the analysis compares a Before.
	before *beforeSide
}

// target is a destination with the ports an expectation is judged on there.
type target struct {
	key   model.EndpointKey
	ports []model.PortRange
}

// evidence collects the judged paths that are not Allow, with their reasons.
type evidence struct {
	paths   []model.PathKey
	reasons []model.ReasonCode
}

// findings judges every required expectation of the fragments and every
// forbidden rule over the endpoints and paths of the analysis (step 6, see
// model.ExpectationStatus), and runs the hygiene checks. It returns the
// findings in canonical order, nil when there are none, and one problem per
// expectation or forbidden rule with a Service port that cannot be
// translated. Its cost is O(paths) plus, per expectation or forbidden rule,
// O(forms × endpoints) and O(sources × destinations × port ranges × paths of
// a pair), plus O(workloads + gates + namespaces) per hygiene rule. A
// compared before adds O(Before endpoints + paths + findings) once and judges
// each forbidden rule a second time over it (see markForbidden).
func (p *prepared) findings(
	rules model.RuleSet, sources []model.Source, endpoints []model.Endpoint, paths []model.Path,
	before *model.Analysis, changes []model.Change,
) (
	[]model.Finding, []sourced,
) {
	if len(p.expectations)+len(rules.Forbidden)+len(rules.Hygiene) == 0 {
		return nil, nil
	}
	j := newJudge(sources, endpoints, paths)
	if before != nil {
		j.before = newBeforeSide(sources, before, changes)
	}
	var findings []model.Finding
	var problems []sourced
	for _, e := range p.expectations {
		if e.Kind != model.ExpectRequired {
			continue
		}
		finding, problem := j.judge(e)
		if finding != nil {
			if j.before != nil {
				finding.New = j.before.worse(*finding)
			}
			findings = append(findings, *finding)
		}
		if problem != nil {
			problems = append(problems, *problem)
		}
	}
	for _, e := range rules.Forbidden {
		found, problem := j.judgeForbidden(e)
		findings = append(findings, found...)
		if problem != nil {
			problems = append(problems, *problem)
		}
	}
	for _, f := range p.hygiene(rules.Hygiene) {
		if j.before != nil {
			f.New = j.before.worse(f)
		}
		findings = append(findings, f)
	}
	slices.SortFunc(findings, compareFinding)
	return findings, problems
}

func newJudge(sources []model.Source, endpoints []model.Endpoint, paths []model.Path) *judge {
	j := &judge{
		endpoints:    endpoints,
		registered:   map[model.SourceID]string{},
		applications: map[model.SourceID]string{},
		paths:        map[pairKey][]model.Path{},
	}
	for _, s := range sources {
		if s.Kind == model.SourceGit && s.Git != nil {
			j.registered[s.ID] = s.Git.Namespace
			j.applications[s.ID] = s.Owner.Team + "/" + s.Owner.Application
		}
	}
	// The paths of one pair are adjacent.
	first := 0
	for i := range paths {
		key := pairKey{paths[i].Key.Source, paths[i].Key.Destination}
		if i+1 == len(paths) || key != (pairKey{paths[i+1].Key.Source, paths[i+1].Key.Destination}) {
			j.paths[key] = paths[first : i+1]
			first = i + 1
		}
	}
	return j
}

// judge returns the finding of a required expectation, nil when it is
// satisfied, and the problem of its first untranslatable Service port.
func (j *judge) judge(e model.Expectation) (*model.Finding, *sourced) {
	sources, badSource := j.pick(e.Origin.Source, e.Sources, false)
	destinations, badDestination := j.pick(e.Origin.Source, e.Destinations, true)
	if bad := cmp.Or(append(badSource, badDestination...)...); bad != "" {
		finding := unmatched(e)
		finding.Origin.Locator = bad
		return finding, nil
	}
	var ports []model.PortRange
	for _, r := range e.Ports {
		for _, protocol := range protocolsOf(r.Protocol) {
			ports = append(ports, model.PortRange{Protocol: protocol, From: r.From, To: r.To})
		}
	}
	quantifier := e.DestinationQuantifier
	var targets []target
	failure := ""
	if service := j.serviceName(e.Origin.Source, e.Destinations.Service); service != "" {
		// The Service may send a connection to any of its backends.
		quantifier = model.QuantifyAll
		targets, failure = j.translate(service, destinations, ports)
	} else {
		for _, i := range destinations {
			targets = append(targets, target{j.endpoints[i].Key, ports})
		}
	}
	var seen evidence
	value, evaluated := j.quantify(e.SourceQuantifier, quantifier, sources, targets, &seen)
	if !evaluated {
		return unmatched(e), nil
	}
	if value == yes && failure == "" {
		return nil, nil
	}
	status := model.Unverifiable
	var problem *sourced
	if failure != "" {
		seen.reasons = union(seen.reasons, []model.ReasonCode{model.ReasonServicePortUnresolved})
		origin := e.Origin
		problem = &sourced{model.Problem{
			Reason: model.ReasonServicePortUnresolved, Subject: e.ID, Message: failure, Origin: &origin,
		}, origin.Source}
	} else if value == no {
		status = model.Violated
	}
	slices.SortFunc(seen.paths, comparePathKey)
	return &model.Finding{
		Kind: model.FindingRequired, Rule: e.ID, Subject: e.ID, Status: status, New: true, Mode: model.ModeWarn,
		Paths: slices.Compact(seen.paths), Reasons: slices.Clone(seen.reasons), Origin: e.Origin,
	}, problem
}

// unmatched is the finding of an expectation with nothing to evaluate.
func unmatched(e model.Expectation) *model.Finding {
	return &model.Finding{
		Kind: model.FindingUnmatched, Rule: e.ID, Subject: e.ID, Status: model.Unverifiable,
		New: true, Mode: model.ModeWarn, Origin: e.Origin,
	}
}

// pick returns the places of the endpoints a selector of the source own
// picks, sorted and without repeats, and the locators of its forms that pick
// nothing, in form order.
func (j *judge) pick(own model.SourceID, s model.EndpointSelector, destination bool) ([]int, []string) {
	side := "sources."
	if destination {
		side = "destinations."
	}
	var picked []int
	var bad []string
	// Forms come in EndpointSelector field order.
	for _, f := range j.forms(own, s, destination) {
		found := j.matching(f.picks)
		if len(found) == 0 {
			bad = append(bad, side+f.locator)
		}
		picked = append(picked, found...)
	}
	slices.Sort(picked)
	return slices.Compact(picked), bad
}

// form is one form of a selector.
type form struct {
	locator string
	picks   func(model.Endpoint) bool
}

// picksNothing is the test of a form that no endpoint passes.
func picksNothing(model.Endpoint) bool { return false }

func (j *judge) forms(own model.SourceID, s model.EndpointSelector, destination bool) []form {
	var out []form
	add := func(set bool, locator string, picks func(model.Endpoint) bool) {
		if set {
			out = append(out, form{locator, picks})
		}
	}
	indexed := func(name string, i int) string { return name + "[" + strconv.Itoa(i) + "]" }
	add(s.All, "all", func(model.Endpoint) bool { return true })
	// This build has no AWS resource endpoint, so resourceKinds, rds, arn and
	// tags pick nothing.
	for i := range s.ResourceKinds {
		add(true, indexed("resourceKinds", i), picksNothing)
	}
	add(s.Internet, "internet", func(e model.Endpoint) bool { return e.Key == model.EndpointInternet })
	for i, key := range s.Endpoints {
		add(true, indexed("endpoints", i), func(e model.Endpoint) bool { return e.Key == key })
	}
	add(s.Self, "self", func(e model.Endpoint) bool { return isWorkload(e) && e.Source == own })
	add(s.Workload != "", "workload", j.ownWorkload(own, s.Workload, s.WorkloadKind))
	add(s.Application != "", "application", func(e model.Endpoint) bool {
		application, registered := j.applications[e.Source]
		return registered && isWorkload(e) && application == s.Application
	})
	for i, namespace := range s.Namespaces {
		add(true, indexed("namespaces", i), func(e model.Endpoint) bool {
			return isWorkload(e) && e.Namespace == namespace &&
				(s.Labels == nil || labelView{labels: e.Labels}.selects(*s.Labels).t == yes)
		})
	}
	service := picksNothing
	// A Service picks only as the one form of the destinations.
	alone := destination && len(out) == 0 && s.RDS == "" && s.ARN == "" && len(s.Tags) == 0
	if alone {
		name := j.serviceName(own, s.Service)
		service = func(e model.Endpoint) bool { return serviceIndex(e, name) >= 0 }
	}
	add(s.Service != "", "service", service)
	add(s.RDS != "", "rds", picksNothing)
	add(s.ARN != "", "arn", picksNothing)
	add(len(s.Tags) > 0, "tags", picksNothing)
	return out
}

// matching returns the places of the endpoints that pass picks.
func (j *judge) matching(picks func(model.Endpoint) bool) []int {
	var out []int
	for i, e := range j.endpoints {
		if picks(e) {
			out = append(out, i)
		}
	}
	return out
}

// ownWorkload is the test of a workload form: the one workload of that name,
// and of that kind when given, among those of own in its registered
// namespace. A name two of them share picks neither.
func (j *judge) ownWorkload(own model.SourceID, name, kind string) func(model.Endpoint) bool {
	namespace := j.registered[own]
	picks := func(e model.Endpoint) bool {
		if !isWorkload(e) || e.Source != own || namespace == "" || e.Namespace != namespace || e.Name != name {
			return false
		}
		if kind == "" {
			return true
		}
		objectKind, _, _, err := e.Object.Parse()
		return err == nil && string(objectKind)[strings.LastIndex(string(objectKind), "/")+1:] == kind
	}
	if name != "" && len(j.matching(picks)) > 1 {
		return picksNothing
	}
	return picks
}

func isWorkload(e model.Endpoint) bool { return e.Kind == model.EndpointKindWorkload }

// serviceName is the "<namespace>/<name>" of a Service as an expectation of
// own names it, "" when it names none.
func (j *judge) serviceName(own model.SourceID, name string) string {
	if name == "" || strings.Contains(name, "/") {
		return name
	}
	return j.registered[own] + "/" + name
}

// serviceIndex is the place of the Service named name among those that select
// e, or -1.
func serviceIndex(e model.Endpoint, name string) int {
	return slices.IndexFunc(e.Services, func(s model.EndpointService) bool { return s.Name == name })
}

// translate turns the Service's ports into each backend's own target ports.
// It also describes the first port, in ports order and then backend order,
// that cannot be translated, "" when all can.
func (j *judge) translate(service string, backends []int, ports []model.PortRange) ([]target, string) {
	out := make([]target, len(backends))
	failure, failedAt := "", len(ports)
	for n, i := range backends {
		e := j.endpoints[i]
		mappings := e.Services[serviceIndex(e, service)].Mappings
		out[n].key = e.Key
		for at, r := range ports {
			translated, why := translateRange(service, e.Key, mappings, r)
			out[n].ports = append(out[n].ports, translated...)
			if why != "" && at < failedAt {
				failure, failedAt = why, at
			}
		}
	}
	return out, failure
}

// translateRange returns the target ports of the Service ports in r, with a
// description of the lowest port of r that has none. mappings are sorted by
// protocol and port.
func translateRange(service string, backend model.EndpointKey, mappings []model.PortMapping, r model.PortRange) (
	[]model.PortRange, string,
) {
	var out []model.PortRange
	why := ""
	fail := func(format string, args ...any) {
		if why == "" {
			why = fmt.Sprintf(format, args...)
		}
	}
	next := int(r.From)
	missing := func(below int) {
		if next < below {
			fail("service %s has no %s port %d", service, r.Protocol, next)
		}
	}
	for _, m := range mappings {
		if m.Protocol != r.Protocol || m.Port < r.From || m.Port > r.To {
			continue
		}
		missing(int(m.Port))
		next = int(m.Port) + 1
		if m.TargetPort == 0 {
			fail("%s declares no %s port named %q", backend, r.Protocol, m.TargetPortName)
			continue
		}
		out = append(out, model.PortRange{Protocol: r.Protocol, From: m.TargetPort, To: m.TargetPort})
	}
	missing(int(r.To) + 1)
	return out, why
}

// combine is Kleene AND for "all" and Kleene OR otherwise.
func combine(q model.Quantifier, a, b tri) tri {
	if q == model.QuantifyAll {
		return min(a, b)
	}
	return max(a, b)
}

// identity is the value of a quantifier over nothing.
func identity(q model.Quantifier) tri {
	if q == model.QuantifyAll {
		return yes
	}
	return no
}

// quantify applies the source quantifier outside the destination quantifier
// over the computed pairs, skipping a source without any. It reports false
// when no pair is computed.
func (j *judge) quantify(outer, inner model.Quantifier, sources []int, targets []target, seen *evidence) (
	tri, bool,
) {
	out, evaluated := identity(outer), false
	for _, i := range sources {
		value, ok := j.toward(j.endpoints[i].Key, inner, targets, seen)
		if ok {
			out, evaluated = combine(outer, out, value), true
		}
	}
	return out, evaluated
}

// toward applies q to t(source, d) over the targets d that form a computed
// pair with source, and reports false when none does.
func (j *judge) toward(source model.EndpointKey, q model.Quantifier, targets []target, seen *evidence) (
	tri, bool,
) {
	out, evaluated := identity(q), false
	for _, d := range targets {
		paths, computed := j.paths[pairKey{source, d.key}]
		if computed {
			out, evaluated = combine(q, out, between(paths, d.ports, seen)), true
		}
	}
	return out, evaluated
}

// between is t(s, d): the Kleene AND over every port range of the paths of
// the pair. No port at all is never an answer.
func between(paths []model.Path, ports []model.PortRange, seen *evidence) tri {
	if len(ports) == 0 {
		return maybe
	}
	out := yes
	for _, r := range ports {
		out = min(out, onRange(paths, r, seen))
	}
	return out
}

// onRange is the Kleene AND of the class outcomes of the paths overlapping r;
// a port of r that no path covers adds Undetermined.
func onRange(paths []model.Path, r model.PortRange, seen *evidence) tri {
	out := yes
	next := int(r.From)
	for _, p := range paths {
		got := p.Key.Ports
		if got.Protocol != r.Protocol || got.To < r.From || got.From > r.To {
			continue
		}
		if int(got.From) > next {
			out = min(out, maybe)
		}
		next = int(got.To) + 1
		out = min(out, classesOf(p))
		if p.Verdict != model.Allow {
			seen.paths = append(seen.paths, p.Key)
			seen.reasons = union(seen.reasons, p.Reasons)
		}
	}
	if next <= int(r.To) {
		out = min(out, maybe)
	}
	return out
}

// classesOf is the Kleene AND of the class outcomes of a path.
func classesOf(p model.Path) tri {
	switch {
	case strings.IndexByte(p.Outcomes, letterBlock) >= 0:
		return no
	case strings.IndexByte(p.Outcomes, letterUndetermined) >= 0:
		return maybe
	case p.Outcomes != "" || p.Verdict == model.Allow:
		return yes
	case p.Verdict == model.Deny:
		return no
	}
	return maybe
}
