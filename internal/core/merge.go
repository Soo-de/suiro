package core

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// sourced is a problem with the source whose snapshot or fragment carried
// it; carrier is "" for a problem of the Bundle itself.
type sourced struct {
	model.Problem
	carrier model.SourceID
}

// translated is one snapshot with the fragment its adapter made of it.
type translated struct {
	source   model.Source
	snapshot model.Snapshot
	fragment model.Fragment
}

// workload is a merged workload and the source it was kept from.
type workload struct {
	model.Workload
	source model.SourceID
}

// declaration is one Namespace object a source holds.
type declaration struct {
	namespace model.Namespace
	source    model.Source
}

// merged is the fragments of one analysis with every shared object kept once.
type merged struct {
	// workloads are sorted by Key, gates by ID.
	workloads []workload
	gates     []model.Gate
	// namespaces holds the declarations of each namespace name in source order.
	namespaces map[string][]declaration
	// expectations are those of every fragment, in source order.
	expectations []model.Expectation
	problems     []sourced
}

// checkSources errors for a source or snapshot this build cannot read, before
// any adapter runs. It returns the sources by ID.
func (a *analyzer) checkSources(b model.Bundle) (map[model.SourceID]model.Source, error) {
	sources := make(map[model.SourceID]model.Source, len(b.Sources))
	for _, s := range b.Sources {
		if s.Kind == model.SourceAWS || a.adapters[s.Kind] == nil {
			return nil, fmt.Errorf("source %s: this build reads no source of kind %q", s.ID, s.Kind)
		}
		sources[s.ID] = s
	}
	seen := make(map[model.SourceID]bool, len(b.Snapshots))
	for _, s := range b.Snapshots {
		id := s.Key.Source
		if _, ok := sources[id]; !ok {
			return nil, fmt.Errorf("snapshot of source %s, which is not among the sources", id)
		}
		if seen[id] {
			return nil, fmt.Errorf("source %s: more than one snapshot", id)
		}
		seen[id] = true
	}
	return sources, nil
}

// translate runs the adapter of each snapshot, in source order.
func (a *analyzer) translate(ctx context.Context, b model.Bundle) ([]translated, error) {
	sources, err := a.checkSources(b)
	if err != nil {
		return nil, err
	}
	snapshots := slices.Clone(b.Snapshots)
	slices.SortFunc(snapshots, func(p, q model.Snapshot) int { return cmp.Compare(p.Key.Source, q.Key.Source) })
	out := make([]translated, 0, len(snapshots))
	for _, s := range snapshots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		source := sources[s.Key.Source]
		f, err := a.adapters[source.Kind].Translate(ctx, s)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if err != nil {
			return nil, fmt.Errorf("translate %s: %w", source.ID, err)
		}
		if err := f.Validate(); err != nil {
			return nil, fmt.Errorf("translate %s: %w", source.ID, err)
		}
		for _, e := range f.Expectations {
			if e.Kind != model.ExpectRequired {
				return nil, fmt.Errorf("translate %s: expectation %q is of kind %q, not required", source.ID, e.ID, e.Kind)
			}
		}
		out = append(out, translated{source: source, snapshot: s, fragment: f})
	}
	return out, nil
}

// copyOf is one source's copy of an object; at indexes the translated list.
type copyOf struct {
	at     int
	object model.Object
}

// merge joins the fragments (step 1). It keeps every problem, and the
// workloads and gates of a shared object from the first source that holds it.
// Its cost is linear in the objects, workloads and gates, plus sorting.
func merge(b model.Bundle, fragments []translated) merged {
	m := merged{namespaces: map[string][]declaration{}}
	for _, p := range b.Problems {
		m.problems = append(m.problems, sourced{Problem: p})
	}
	for _, t := range fragments {
		id := t.source.ID
		for _, p := range t.snapshot.Problems {
			m.problems = append(m.problems, sourced{p, id})
		}
		for _, p := range t.fragment.Problems {
			m.problems = append(m.problems, sourced{p, id})
		}
		m.expectations = append(m.expectations, t.fragment.Expectations...)
		for _, n := range t.fragment.Namespaces {
			m.namespaces[n.Name] = append(m.namespaces[n.Name], declaration{n, t.source})
		}
	}
	owner := m.shared(fragments)
	m.keep(fragments, owner)
	return m
}

// shared raises a problem for every object two or more sources hold, Namespace
// objects aside, and returns the index of the source each is kept from.
func (m *merged) shared(fragments []translated) map[model.ObjectKey]int {
	copies := map[model.ObjectKey][]copyOf{}
	for i, t := range fragments {
		for _, o := range t.snapshot.Objects {
			if o.Kind != model.KindNamespace {
				copies[o.Key] = append(copies[o.Key], copyOf{i, o})
			}
		}
	}
	owner := map[model.ObjectKey]int{}
	for key, held := range copies {
		if len(held) < 2 {
			continue
		}
		owner[key] = held[0].at
		m.report(key, held, fragments)
	}
	return owner
}

// report raises the problem of one shared object, once per source holding it.
func (m *merged) report(key model.ObjectKey, held []copyOf, fragments []translated) {
	first := held[0].object.Body
	equal := !slices.ContainsFunc(held, func(c copyOf) bool { return !bytes.Equal(first, c.object.Body) })
	for _, c := range held {
		id := fragments[c.at].source.ID
		origin := c.object.Origin
		p := model.Problem{
			Reason: model.ReasonDuplicateResource, Subject: string(key),
			Message: "sources hold equal copies of this object", Origin: &origin,
		}
		if !equal {
			p.Reason, p.Subject = model.ReasonConflictingResource, string(id)
			p.Message = string(key) + " differs between sources"
		}
		m.problems = append(m.problems, sourced{p, id})
	}
}

// keep collects the workloads and gates, one copy of each.
func (m *merged) keep(fragments []translated, owner map[model.ObjectKey]int) {
	kept := func(key model.ObjectKey, at int) bool {
		first, shared := owner[key]
		return !shared || first == at
	}
	seen := map[model.EndpointKey]bool{}
	for i, t := range fragments {
		for _, w := range t.fragment.Workloads {
			if kept(model.ObjectKey(w.Key), i) && !seen[w.Key] {
				seen[w.Key] = true
				m.workloads = append(m.workloads, workload{w, t.source.ID})
			}
		}
		for _, g := range t.fragment.Gates {
			if kept(g.Object, i) {
				m.gates = append(m.gates, g)
			}
		}
	}
	slices.SortFunc(m.workloads, func(a, b workload) int { return cmp.Compare(a.Key, b.Key) })
	slices.SortStableFunc(m.gates, func(a, b model.Gate) int { return cmp.Compare(a.ID, b.ID) })
}
