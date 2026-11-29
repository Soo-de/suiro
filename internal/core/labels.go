package core

import (
	"maps"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// namespaceNameLabel is the label every namespace carries with its own name.
const namespaceNameLabel = "kubernetes.io/metadata.name"

// tri is the three-valued answer to "does it match", ordered so that AND is
// the minimum and OR the maximum (strong Kleene).
type tri uint8

const (
	no tri = iota
	maybe
	yes
)

// match is whether something matches; why holds the reasons, sorted and
// without repeats, only when t is maybe.
type match struct {
	t   tri
	why []model.ReasonCode
}

var (
	matchNo  = match{t: no}
	matchYes = match{t: yes}
)

func maybeBecause(code model.ReasonCode) match {
	return match{t: maybe, why: []model.ReasonCode{code}}
}

func matchIf(ok bool) match {
	if ok {
		return matchYes
	}
	return matchNo
}

func (a match) and(b match) match {
	switch {
	case a.t == no || b.t == no:
		return matchNo
	case a.t == yes:
		return b
	case b.t == yes:
		return a
	}
	return match{t: maybe, why: union(a.why, b.why)}
}

func (a match) or(b match) match {
	switch {
	case a.t == yes || b.t == yes:
		return matchYes
	case a.t == no:
		return b
	case b.t == no:
		return a
	}
	return match{t: maybe, why: union(a.why, b.why)}
}

// union returns the codes of a or b, sorted and without repeats; it changes
// neither.
func union(a, b []model.ReasonCode) []model.ReasonCode {
	switch {
	case len(b) == 0:
		return a
	case len(a) == 0:
		return b
	}
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// labelView is what is known of an object's labels. With unknown set, only
// the namespace name label is known, and a requirement on any other key is
// maybe for that reason.
type labelView struct {
	labels  map[string]string
	unknown model.ReasonCode
}

// selects reports whether s selects an object with these labels: every pair
// and every expression must hold, so an empty selector selects everything.
// O(requirements × values).
func (v labelView) selects(s model.LabelSelector) match {
	out := matchYes
	for key, value := range s.MatchLabels {
		out = out.and(v.requires(model.LabelRequirement{Key: key, Operator: "In", Values: []string{value}}))
	}
	for _, r := range s.MatchExpressions {
		out = out.and(v.requires(r))
	}
	return out
}

// requires reports whether one requirement holds; an unknown operator never
// does.
func (v labelView) requires(r model.LabelRequirement) match {
	if v.unknown != "" && r.Key != namespaceNameLabel {
		return maybeBecause(v.unknown)
	}
	value, present := v.labels[r.Key]
	switch r.Operator {
	case "In":
		return matchIf(present && slices.Contains(r.Values, value))
	case "NotIn":
		return matchIf(!present || !slices.Contains(r.Values, value))
	case "Exists":
		return matchIf(present)
	case "DoesNotExist":
		return matchIf(!present)
	}
	return matchNo
}

// named returns labels plus the name label of namespace, leaving labels as
// they are.
func named(labels map[string]string, namespace string) map[string]string {
	out := make(map[string]string, len(labels)+1)
	maps.Copy(out, labels)
	out[namespaceNameLabel] = namespace
	return out
}

// namespaceSources are the label sources of an analysis, in the order
// model.Namespace gives.
type namespaceSources struct {
	// declared holds the labels git sources declare, conflicts included.
	declared map[string]labelView
	// cluster holds the namespaces of the usable cluster reads.
	cluster map[string]map[string]string
	profile map[string]map[string]string
}

// view returns the labels of namespace.
func (n namespaceSources) view(namespace string) labelView {
	if v, ok := n.declared[namespace]; ok {
		return v
	}
	if labels, ok := n.cluster[namespace]; ok {
		return labelView{labels: named(labels, namespace)}
	}
	if labels, ok := n.profile[namespace]; ok {
		return labelView{labels: named(labels, namespace)}
	}
	return labelView{labels: named(nil, namespace), unknown: model.ReasonNamespaceLabelsUnknown}
}

// unusable reports whether the read of a cluster source may not be used: it
// is stale, or an input-level problem names or came with the source.
func unusable(id model.SourceID, problems []sourced) bool {
	return slices.ContainsFunc(problems, func(p sourced) bool {
		own := p.Subject == string(id)
		if p.Reason == model.ReasonClusterReadStale {
			return own && p.carrier == ""
		}
		return model.LevelOf(p.Reason) == model.LevelInput && (own || p.carrier == id)
	})
}

// namespaceLabels collects the label sources of the analysis, with the
// problems they raise (step 3). m.problems must hold every input problem.
func namespaceLabels(b model.Bundle, fragments []translated, m merged, profile model.ClusterProfile) (
	namespaceSources, []sourced,
) {
	out := namespaceSources{
		declared: map[string]labelView{},
		cluster:  map[string]map[string]string{},
		profile:  profile.NamespaceLabels,
	}
	usable := map[model.SourceID]bool{}
	for _, t := range fragments {
		if t.source.Kind == model.SourceCluster && !unusable(t.source.ID, m.problems) {
			usable[t.source.ID] = true
		}
	}
	var problems []sourced
	for name, declarations := range m.namespaces {
		var git []declaration
		for _, d := range declarations {
			switch {
			case d.source.Kind == model.SourceGit:
				git = append(git, d)
			case usable[d.source.ID]:
				out.cluster[name] = d.namespace.Labels
			}
		}
		if len(git) == 0 {
			continue
		}
		view, raised := declaredView(name, git)
		out.declared[name] = view
		problems = append(problems, raised...)
	}
	if len(usable) > 0 {
		problems = append(problems, missingNamespaces(b.Sources, out.cluster)...)
	}
	return out, problems
}

// declaredView is the labels git sources declare for one namespace: theirs
// when they agree, else unknown. Two or more declarations raise one problem
// per source.
func declaredView(name string, git []declaration) (labelView, []sourced) {
	first := git[0].namespace.Labels
	agree := !slices.ContainsFunc(git, func(d declaration) bool { return !maps.Equal(first, d.namespace.Labels) })
	view := labelView{labels: named(first, name)}
	if !agree {
		view = labelView{labels: named(nil, name), unknown: model.ReasonNamespaceLabelsConflict}
	}
	if len(git) < 2 {
		return view, nil
	}
	problems := make([]sourced, len(git))
	for i, d := range git {
		origin := d.namespace.Origin
		p := model.Problem{
			Reason:  model.ReasonDuplicateResource,
			Subject: string(model.NewObjectKey(model.KindNamespace, "", name)),
			Message: "sources declare this namespace with equal labels", Origin: &origin,
		}
		if !agree {
			p.Reason, p.Subject = model.ReasonNamespaceLabelsConflict, name
			p.Message = "sources declare this namespace with different labels"
		}
		problems[i] = sourced{p, d.source.ID}
	}
	return view, problems
}

// missingNamespaces warns for each git source whose registered namespace the
// cluster does not hold.
func missingNamespaces(sources []model.Source, cluster map[string]map[string]string) []sourced {
	var out []sourced
	for _, s := range sources {
		if s.Kind != model.SourceGit || s.Git == nil || s.Git.Namespace == "" {
			continue
		}
		if _, ok := cluster[s.Git.Namespace]; !ok {
			out = append(out, sourced{model.Problem{
				Reason: model.ReasonRegistrationNamespaceMissing, Subject: string(s.ID), Message: s.Git.Namespace,
			}, s.ID})
		}
	}
	return out
}
