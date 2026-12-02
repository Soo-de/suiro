package core

import (
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// hygiene returns the findings of the enabled hygiene rules; each rule runs
// its own check. A shadowed-acl-rule check yields nothing: this build reads
// no Network ACL. Its cost is O(workloads + gates + namespaces) per rule.
func (p *prepared) hygiene(rules []model.HygieneRule) []model.Finding {
	var out []model.Finding
	for _, r := range rules {
		var found []model.Finding
		switch r.Check {
		case model.CheckHostNetworkPod:
			found = p.hostNetwork()
		case model.CheckNamespaceWithoutPolicy:
			found = p.withoutPolicy()
		}
		for _, f := range found {
			f.Rule = r.ID
			out = append(out, f)
		}
	}
	return out
}

// hostNetwork flags every workload that uses the node's network namespace.
func (p *prepared) hostNetwork() []model.Finding {
	var out []model.Finding
	for _, w := range p.workloads {
		if w.HostNetwork {
			out = append(out, model.Finding{
				Kind: model.FindingHygiene, Subject: string(w.Key), Status: model.Violated, New: true, Origin: w.Origin,
			})
		}
	}
	return out
}

// withoutPolicy flags every namespace that holds a workload and no
// NetworkPolicy. A problem that covers the namespace makes the finding
// unverifiable, since a policy may be missing from the input.
func (p *prepared) withoutPolicy() []model.Finding {
	policed := map[string]bool{}
	for _, g := range p.gates {
		if g.Type == model.GateFilter && g.Layer == model.LayerKubernetes && g.Target.Pods != nil {
			policed[g.Target.Pods.Namespace] = true
		}
	}
	held := map[string]bool{}
	for _, w := range p.workloads {
		held[w.Namespace] = true
	}
	var out []model.Finding
	for ns := range held {
		if policed[ns] {
			continue
		}
		f := model.Finding{
			Kind: model.FindingHygiene, Subject: string(model.NewObjectKey(model.KindNamespace, "", ns)),
			Status: model.Violated, New: true, Origin: p.declaredAt(ns),
		}
		if why := union(p.overrides.input.covered(ns), p.overrides.policyKind.covered(ns)); len(why) > 0 {
			f.Status, f.Reasons = model.Unverifiable, slices.Clone(why)
		}
		out = append(out, f)
	}
	return out
}

// declaredAt is where the namespace is declared: the first git source's
// object, else a usable cluster read's, else nowhere.
func (p *prepared) declaredAt(ns string) model.Origin {
	declarations := p.namespaces[ns]
	for _, d := range declarations {
		if d.source.Kind == model.SourceGit {
			return d.namespace.Origin
		}
	}
	for _, d := range declarations {
		if d.source.Kind == model.SourceCluster && !unusable(d.source.ID, p.problems) {
			return d.namespace.Origin
		}
	}
	return model.Origin{}
}

// covered returns the codes that cover namespace ns.
func (c covering) covered(ns string) []model.ReasonCode {
	return union(c.all, c.namespaces[ns])
}
