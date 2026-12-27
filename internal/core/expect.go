package core

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// judge resolves the selectors of expectations over the endpoints of one side.
type judge struct {
	// endpoints are sorted by Key.
	endpoints []model.Endpoint
	// registered is the registered namespace of each git source.
	registered map[model.SourceID]string
	// applications is the owner of each git source as "<team>/<name>". The
	// sources are those of one environment, so a name picks one of them.
	applications map[model.SourceID]string
}

func newJudge(sources []model.Source, endpoints []model.Endpoint) *judge {
	j := &judge{
		endpoints:    endpoints,
		registered:   map[model.SourceID]string{},
		applications: map[model.SourceID]string{},
	}
	for _, s := range sources {
		if s.Kind == model.SourceGit && s.Git != nil {
			j.registered[s.ID] = s.Git.Namespace
			j.applications[s.ID] = s.Owner.Team + "/" + s.Owner.Application
		}
	}
	return j
}

// keys are the keys of the endpoints at places.
func (j *judge) keys(places []int) []model.EndpointKey {
	out := make([]model.EndpointKey, len(places))
	for n, i := range places {
		out[n] = j.endpoints[i].Key
	}
	return out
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

// sourceRows is what the two sides hold of one source, each list in path
// order. before and changes are empty without a compared Before.
type sourceRows struct {
	source        model.EndpointKey
	before, after []model.Path
	changes       []model.Change
}

// judging is step 6 under way: every required expectation and forbidden rule,
// opened from the endpoints alone. visit takes each source that either side
// has paths of, once and in key order; close then gives the findings.
type judging struct {
	required  []*openRequired
	forbidden []*openForbidden
	// These are the ones that pick a source; forbiddenBefore holds the rules
	// opened over Before's endpoints.
	requiredBy                   map[model.EndpointKey][]*openRequired
	forbiddenBy, forbiddenBefore map[model.EndpointKey][]*openForbidden
	hygiene                      []model.Finding
	// stored is nil unless the analysis compares a Before.
	stored storedFindings
}

// openJudging opens every required expectation of the fragments and every
// forbidden rule (see model.ExpectationStatus), and runs the hygiene checks.
// Its cost is O(forms × endpoints) per expectation or forbidden rule, plus
// O(workloads + gates + namespaces) per hygiene rule. A compared before adds
// O(Before findings) and opens each forbidden rule a second time over its
// endpoints.
func (p *prepared) openJudging(
	rules model.RuleSet, sources []model.Source, endpoints []model.Endpoint, before *model.Analysis,
) *judging {
	g := &judging{
		requiredBy:      map[model.EndpointKey][]*openRequired{},
		forbiddenBy:     map[model.EndpointKey][]*openForbidden{},
		forbiddenBefore: map[model.EndpointKey][]*openForbidden{},
		hygiene:         p.hygiene(rules.Hygiene),
	}
	j := newJudge(sources, endpoints)
	for _, e := range p.expectations {
		if e.Kind != model.ExpectRequired {
			continue
		}
		o := j.openRequired(e)
		g.required = append(g.required, o)
		for _, source := range o.sources {
			g.requiredBy[source] = append(g.requiredBy[source], o)
		}
	}
	for _, e := range rules.Forbidden {
		o := j.openForbidden(e)
		g.forbidden = append(g.forbidden, o)
		for _, source := range o.sources {
			g.forbiddenBy[source] = append(g.forbiddenBy[source], o)
		}
	}
	if before == nil {
		return g
	}
	g.stored = newStoredFindings(before.Findings)
	// The sources are the Bundle's, since a stored analysis keeps none.
	j = newJudge(sources, before.Endpoints)
	for _, o := range g.forbidden {
		o.before = j.openForbidden(o.rule)
		for _, source := range o.before.sources {
			g.forbiddenBefore[source] = append(g.forbiddenBefore[source], o.before)
		}
	}
	return g
}

// visit judges the paths of one source under whatever picks it and keeps none
// of the rows. Its cost is, per expectation or rule that picks the source,
// O(targets × (log paths of the source + port ranges × paths of a pair)),
// plus that of newPath per finding.
func (g *judging) visit(rows sourceRows) {
	for _, o := range g.requiredBy[rows.source] {
		o.visit(rows.after)
	}
	for _, o := range g.forbiddenBefore[rows.source] {
		o.meet(rows.before)
	}
	for _, o := range g.forbiddenBy[rows.source] {
		o.visit(rows)
	}
}

// close returns the findings in canonical order, nil when there are none, and
// one problem per expectation or forbidden rule with a Service port that
// cannot be translated.
func (g *judging) close() ([]model.Finding, []sourced) {
	var findings []model.Finding
	var problems []sourced
	for _, o := range g.required {
		finding, problem := o.close()
		if finding != nil {
			finding.New = g.stored.worse(*finding)
			findings = append(findings, *finding)
		}
		if problem != nil {
			problems = append(problems, *problem)
		}
	}
	for _, o := range g.forbidden {
		findings = append(findings, o.close()...)
		if o.problem != nil {
			problems = append(problems, *o.problem)
		}
	}
	for _, f := range g.hygiene {
		f.New = g.stored.worse(f)
		findings = append(findings, f)
	}
	slices.SortFunc(findings, compareFinding)
	return findings, problems
}

// findings is step 6 over whole lists, each in path order.
func (p *prepared) findings(
	rules model.RuleSet, sources []model.Source, endpoints []model.Endpoint, paths []model.Path,
	before *model.Analysis, changes []model.Change,
) ([]model.Finding, []sourced) {
	g := p.openJudging(rules, sources, endpoints, before)
	var old []model.Path
	if before != nil {
		old = before.Paths
	}
	for len(old) > 0 || len(paths) > 0 {
		var rows sourceRows
		if len(paths) == 0 || (len(old) > 0 && old[0].Key.Source < paths[0].Key.Source) {
			rows.source = old[0].Key.Source
		} else {
			rows.source = paths[0].Key.Source
		}
		rows.before, old = sourceRun(old, rows.source)
		rows.after, paths = sourceRun(paths, rows.source)
		n := 0
		for n < len(changes) && changes[n].Key.Source == rows.source {
			n++
		}
		rows.changes, changes = changes[:n], changes[n:]
		g.visit(rows)
	}
	return g.close()
}

// openRequired is a required expectation being judged.
type openRequired struct {
	rule model.Expectation
	// unmatched is the finding when a form picks nothing; there are then no
	// sources to visit.
	unmatched *model.Finding
	sources   []model.EndpointKey
	targets   []target
	// inner is the destination quantifier that applies.
	inner model.Quantifier
	// failure describes the first Service port that cannot be translated.
	failure string
	// value joins the sources visited so far; evaluated says that one of them
	// has a computed pair.
	value     tri
	evaluated bool
	seen      evidence
}

// openRequired resolves e over j's endpoints. Cost O(forms × endpoints).
func (j *judge) openRequired(e model.Expectation) *openRequired {
	o := &openRequired{rule: e, inner: e.DestinationQuantifier, value: identity(e.SourceQuantifier)}
	sources, badSource := j.pick(e.Origin.Source, e.Sources, false)
	destinations, badDestination := j.pick(e.Origin.Source, e.Destinations, true)
	if bad := cmp.Or(append(badSource, badDestination...)...); bad != "" {
		o.unmatched = unmatched(e)
		o.unmatched.Origin.Locator = bad
		return o
	}
	o.sources = j.keys(sources)
	var ports []model.PortRange
	for _, r := range e.Ports {
		for _, protocol := range protocolsOf(r.Protocol) {
			ports = append(ports, model.PortRange{Protocol: protocol, From: r.From, To: r.To})
		}
	}
	if service := j.serviceName(e.Origin.Source, e.Destinations.Service); service != "" {
		// The Service may send a connection to any of its backends.
		o.inner = model.QuantifyAll
		o.targets, o.failure = j.translate(service, destinations, ports)
		return o
	}
	for _, i := range destinations {
		o.targets = append(o.targets, target{j.endpoints[i].Key, ports})
	}
	return o
}

// visit applies the source quantifier, outside the destination quantifier, to
// one more source with these paths. One without a computed pair is skipped.
func (o *openRequired) visit(paths []model.Path) {
	if o.settled() {
		return
	}
	if value, ok := toward(paths, o.inner, o.targets, &o.seen); ok {
		o.value, o.evaluated = combine(o.rule.SourceQuantifier, o.value, value), true
	}
	if o.settled() {
		o.seen = evidence{}
	}
}

// settled reports whether o is satisfied whatever the sources to come say, so
// it needs no evidence.
func (o *openRequired) settled() bool {
	return o.evaluated && o.value == yes && o.failure == "" && o.rule.SourceQuantifier != model.QuantifyAll
}

// close returns the finding, nil when the expectation is satisfied, and the
// problem of its first untranslatable Service port.
func (o *openRequired) close() (*model.Finding, *sourced) {
	switch {
	case o.unmatched != nil:
		return o.unmatched, nil
	case !o.evaluated:
		return unmatched(o.rule), nil
	case o.value == yes && o.failure == "":
		return nil, nil
	}
	e, seen := o.rule, o.seen
	status := model.Unverifiable
	var problem *sourced
	if o.failure != "" {
		seen.reasons = union(seen.reasons, []model.ReasonCode{model.ReasonServicePortUnresolved})
		problem = unresolvedPort(e, o.failure)
	} else if o.value == no {
		status = model.Violated
	}
	slices.SortFunc(seen.paths, comparePathKey)
	return &model.Finding{
		Kind: model.FindingRequired, Rule: e.ID, Subject: e.ID, Status: status, New: true, Mode: model.ModeWarn,
		Paths: slices.Compact(seen.paths), Reasons: slices.Clone(seen.reasons), Origin: e.Origin,
	}, problem
}

// unresolvedPort is the problem of a Service port of e that cannot be
// translated.
func unresolvedPort(e model.Expectation, failure string) *sourced {
	origin := e.Origin
	return &sourced{model.Problem{
		Reason: model.ReasonServicePortUnresolved, Subject: e.ID, Message: failure, Origin: &origin,
	}, origin.Source}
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

// pathsTo returns the paths to destination among those of one source, which
// are in path order; empty when the pair is not computed. O(log paths + paths
// of the pair).
func pathsTo(paths []model.Path, destination model.EndpointKey) []model.Path {
	first := sort.Search(len(paths), func(i int) bool { return paths[i].Key.Destination >= destination })
	end := first
	for end < len(paths) && paths[end].Key.Destination == destination {
		end++
	}
	return paths[first:end]
}

// toward applies q to t(source, d) over the targets d that form a computed
// pair with the source of paths, and reports false when none does.
func toward(paths []model.Path, q model.Quantifier, targets []target, seen *evidence) (tri, bool) {
	out, evaluated := identity(q), false
	for _, d := range targets {
		if pair := pathsTo(paths, d.key); len(pair) > 0 {
			out, evaluated = combine(q, out, between(pair, d.ports, seen)), true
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
