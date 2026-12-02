package core

import (
	"cmp"
	"net/netip"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// compareOrigin orders origins as package model's canonical order does, none
// first.
func compareOrigin(a, b *model.Origin) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Or(
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Resource, b.Resource),
		cmp.Compare(a.Locator, b.Locator),
	)
}

// compareProblem is the canonical order of problems.
func compareProblem(a, b model.Problem) int {
	return cmp.Or(
		cmp.Compare(a.Reason, b.Reason),
		cmp.Compare(a.Subject, b.Subject),
		compareOrigin(a.Origin, b.Origin),
		cmp.Compare(a.Message, b.Message),
	)
}

// compareRuleRef is the canonical order of a step's rules.
func compareRuleRef(a, b model.RuleRef) int {
	back := func(r model.RuleRef) int {
		if r.Return {
			return 1
		}
		return 0
	}
	return cmp.Or(
		cmp.Compare(a.Gate, b.Gate),
		cmp.Compare(a.Origin.Locator, b.Origin.Locator),
		cmp.Compare(back(a), back(b)),
	)
}

// compareMappingRef is the canonical order of a Service step's mappings.
func compareMappingRef(a, b model.MappingRef) int {
	return cmp.Or(
		cmp.Compare(a.Gate, b.Gate),
		cmp.Compare(a.Mapping.Protocol, b.Mapping.Protocol),
		cmp.Compare(a.Mapping.Port, b.Mapping.Port),
	)
}

// comparePathKey is PathKey order.
func comparePathKey(a, b model.PathKey) int {
	return cmp.Or(
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(a.Destination, b.Destination),
		cmp.Compare(a.Ports.Protocol, b.Ports.Protocol),
		cmp.Compare(a.Ports.From, b.Ports.From),
	)
}

// compareFinding is the canonical order of findings.
func compareFinding(a, b model.Finding) int {
	return cmp.Or(
		cmp.Compare(a.Rule, b.Rule),
		cmp.Compare(a.Subject, b.Subject),
		cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.Origin.Locator, b.Origin.Locator),
	)
}

// compareClass is model's class order.
func compareClass(a, b model.PlacementClass) int {
	return cmp.Or(
		cmp.Compare(a.NodeGroup, b.NodeGroup),
		cmp.Compare(a.Subnet, b.Subnet),
		slices.CompareFunc(a.Addresses, b.Addresses, func(x, y netip.Prefix) int {
			return cmp.Or(x.Addr().Compare(y.Addr()), cmp.Compare(x.Bits(), y.Bits()))
		}),
		cmp.Compare(a.Name, b.Name),
	)
}

// comparePair is model's class pair order, false before true.
func comparePair(a, b model.ClassPair) int {
	sameNode := func(p model.ClassPair) int {
		if p.SameNode {
			return 1
		}
		return 0
	}
	return cmp.Or(
		compareClass(a.Source, b.Source),
		compareClass(a.Destination, b.Destination),
		cmp.Compare(sameNode(a), sameNode(b)),
	)
}
