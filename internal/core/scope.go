package core

import "github.com/Soo-de/suiro/internal/model"

// reach is the set of namespaces a problem covers, or everything.
type reach struct {
	everything bool
	namespaces []string
}

var everywhere = reach{everything: true}

// scopes resolves what problems reach.
type scopes struct {
	sources map[model.SourceID]model.Source
	used    map[model.SourceID][]string
}

func newScopes(b model.Bundle) scopes {
	s := scopes{sources: make(map[model.SourceID]model.Source, len(b.Sources)), used: b.UsedNamespaces}
	for _, source := range b.Sources {
		s.sources[source.ID] = source
	}
	return s
}

// source is the scope of a source: a git source's registered namespace and
// used namespaces, nothing for a cluster source. A source of which neither
// can be told reaches everything.
func (s scopes) source(id model.SourceID) reach {
	source, ok := s.sources[id]
	switch {
	case ok && source.Kind == model.SourceCluster:
		return reach{}
	case !ok || source.Kind != model.SourceGit:
		return everywhere
	}
	namespaces := append([]string(nil), s.used[id]...)
	if source.Git != nil && source.Git.Namespace != "" {
		namespaces = append(namespaces, source.Git.Namespace)
	}
	if len(namespaces) == 0 {
		return everywhere
	}
	return reach{namespaces: namespaces}
}

// subject is the scope of a source-wide problem: that of the source that
// carried it joined with that of the source its Subject names; with
// neither, everything.
func (s scopes) subject(p sourced) reach {
	named := model.SourceID(p.Subject)
	switch {
	case p.carrier != "" && s.known(named):
		return s.source(p.carrier).join(s.source(named))
	case p.carrier != "":
		return s.source(p.carrier)
	case s.known(named):
		return s.source(named)
	}
	return everywhere
}

// join is what r and o reach together.
func (r reach) join(o reach) reach {
	if r.everything || o.everything {
		return everywhere
	}
	return reach{namespaces: append(append([]string(nil), r.namespaces...), o.namespaces...)}
}

func (s scopes) known(id model.SourceID) bool {
	_, ok := s.sources[id]
	return ok
}

// object is the scope of a namespace-wide problem: the namespace of the
// object its Subject names, else the scope of its source.
func (s scopes) object(p sourced) reach {
	if _, namespace, _, err := model.ObjectKey(p.Subject).Parse(); err == nil && namespace != "" {
		return reach{namespaces: []string{namespace}}
	}
	if p.carrier != "" {
		return s.source(p.carrier)
	}
	return s.subject(p)
}

// covering holds reason codes by the namespaces they reach.
type covering struct {
	all        []model.ReasonCode
	namespaces map[string][]model.ReasonCode
}

func (c *covering) add(r reach, code model.ReasonCode) {
	codes := []model.ReasonCode{code}
	if r.everything {
		c.all = union(c.all, codes)
		return
	}
	if c.namespaces == nil {
		c.namespaces = map[string][]model.ReasonCode{}
	}
	for _, ns := range r.namespaces {
		c.namespaces[ns] = union(c.namespaces[ns], codes)
	}
}

// of returns the codes that cover a path between a and b; a network end is in
// no namespace.
func (c covering) of(a, b *node) []model.ReasonCode {
	return union(union(c.all, c.namespaces[a.Namespace]), c.namespaces[b.Namespace])
}

// overrides is what problems put over the gates: input-level coverage,
// unsupported policy kinds and the reasons of endpoint steps.
type overrides struct {
	// input covers whole paths.
	input covering
	// policyKind makes the Kubernetes filter steps of a namespace's pods
	// Undetermined.
	policyKind covering
}

// applyProblems records every problem that overrides what the gates say. It
// must run after every input-level problem is raised. Its cost is
// O(problems × (workloads of the namespaces each reaches)).
func (p *prepared) applyProblems(b model.Bundle) {
	s := newScopes(b)
	specs := model.Reasons()
	workloads := map[string][]*node{}
	byKey := map[model.EndpointKey]*node{}
	for _, n := range p.nodes {
		if n.workload != nil {
			workloads[n.Namespace] = append(workloads[n.Namespace], n)
			byKey[n.Key] = n
		}
	}
	services := map[model.GateID]model.Gate{}
	for _, g := range p.gates {
		if g.Type == model.GateTransform {
			services[g.ID] = g
		}
	}
	for _, q := range p.problems {
		if model.LevelOf(q.Reason) == model.LevelInput {
			p.overrides.input.add(s.inputReach(q, specs), q.Reason)
		}
		switch q.Reason {
		case model.ReasonPolicyKindUnsupported:
			p.overrides.policyKind.add(namespaceOrAll(q.Subject), q.Reason)
		case model.ReasonStandalonePod:
			if n := byKey[model.EndpointKey(q.Subject)]; n != nil {
				n.reasons = union(n.reasons, []model.ReasonCode{q.Reason})
			}
		case model.ReasonWorkloadKindUnsupported:
			for _, n := range within(workloads, s.object(q)) {
				n.reasons = union(n.reasons, []model.ReasonCode{q.Reason})
			}
		case model.ReasonAWSControllerEffect:
			for _, n := range s.exposed(q, services, workloads) {
				n.exposed = true
			}
		}
	}
}

// inputReach is what an input-level problem covers, by the scope of its code;
// an unknown code reaches its source.
func (s scopes) inputReach(p sourced, specs map[model.ReasonCode]model.ReasonSpec) reach {
	spec, known := specs[p.Reason]
	switch {
	case !known || spec.Scope == model.ScopeSource:
		return s.subject(p)
	case spec.Scope == model.ScopeNamespace:
		return s.object(p)
	}
	return everywhere
}

// namespaceOrAll is the namespace of the object subject names, everything for
// a cluster-scoped one.
func namespaceOrAll(subject string) reach {
	if _, namespace, _, err := model.ObjectKey(subject).Parse(); err == nil && namespace != "" {
		return reach{namespaces: []string{namespace}}
	}
	return everywhere
}

// within returns the workloads in the namespaces r reaches.
func within(workloads map[string][]*node, r reach) []*node {
	var out []*node
	if r.everything {
		for _, nodes := range workloads {
			out = append(out, nodes...)
		}
		return out
	}
	for _, ns := range r.namespaces {
		out = append(out, workloads[ns]...)
	}
	return out
}

// exposed returns the workloads a load balancer controller opens: those a
// Service selects, and for a Service without a selector or another kind,
// whose backends are not known, every workload of its namespace.
func (s scopes) exposed(p sourced, services map[model.GateID]model.Gate, workloads map[string][]*node) []*node {
	kind, _, _, err := model.ObjectKey(p.Subject).Parse()
	if err != nil || kind != model.KindService {
		return within(workloads, s.object(p))
	}
	g, ok := services[model.GateID(p.Subject)]
	if !ok || g.Target.Pods == nil {
		return within(workloads, s.object(p))
	}
	var out []*node
	for _, n := range workloads[g.Target.Pods.Namespace] {
		if (labelView{labels: n.Labels}).selects(g.Target.Pods.Selector).t == yes {
			out = append(out, n)
		}
	}
	return out
}
