package pathset

// Synthetic analyses for the tests and benchmarks. Nothing here comes from the
// engine: outcomes are random, only their shape follows the model.

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// Source is what a Writer takes for one source.
type Source struct {
	Key     model.EndpointKey
	Paths   []model.Path
	Changes []model.Change
}

// Shape says what Generate makes.
type Shape struct {
	Endpoints int
	// AWS gives endpoints several classes, outcome letters and SameNode;
	// without it there is one class and no outcomes.
	AWS bool
	// Patterns bounds the distinct mixed outcome strings of one length.
	Patterns int
	// Changes adds changes of every kind, a removed source and removed
	// destinations.
	Changes bool
}

type generator struct {
	shape    Shape
	r        *rand.Rand
	keys     []model.EndpointKey
	classes  [][]model.PlacementClass
	patterns map[[2]int]string
}

// Generate returns the sources of one synthetic analysis, the same for the
// same shape and seed.
func Generate(shape Shape, seed uint64) []Source {
	g := &generator{shape: shape, r: rand.New(rand.NewPCG(seed, 17)), patterns: map[[2]int]string{}} //nolint:gosec // test data
	for i := range shape.Endpoints {
		g.keys = append(g.keys, model.EndpointKey(fmt.Sprintf("k8s:apps/Deployment/team-%02d/app-%04d", i%40, i)))
		g.classes = append(g.classes, g.endpointClasses())
	}
	slices.Sort(g.keys)
	var out []Source
	for i := range g.keys {
		out = append(out, g.source(i))
	}
	if shape.Changes {
		gone := model.EndpointKey("k8s:apps/Deployment/zz-removed/old")
		s := Source{Key: gone}
		for j := range g.keys {
			s.Changes = append(s.Changes, g.change(model.PathKey{Source: gone, Destination: g.keys[j], Ports: allTCP()}, 0, j))
		}
		out = append(out, s)
	}
	return out
}

func allTCP() model.PortRange {
	return model.PortRange{Protocol: model.ProtocolTCP, From: 0, To: 65535}
}

func (g *generator) endpointClasses() []model.PlacementClass {
	if !g.shape.AWS {
		return []model.PlacementClass{{Name: model.ClassCluster, Addresses: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")}}}
	}
	var out []model.PlacementClass
	n := 1 + g.r.IntN(9)
	for i := range n {
		group, subnet := fmt.Sprintf("group-%d", i/3), fmt.Sprintf("subnet-%d", i%3)
		out = append(out, model.PlacementClass{
			Name: group + "/" + subnet, NodeGroup: group, Subnet: subnet,
			SecurityGroups: []string{fmt.Sprintf("sg-%02d", g.r.IntN(20)), "sg-nodes"},
			Addresses:      []netip.Prefix{netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i / 3), byte(i % 3), 0}), 24)},
			PublicAddress:  i%3 == 0,
		})
	}
	return out
}

func (g *generator) source(i int) Source {
	s := Source{Key: g.keys[i]}
	for j := range g.keys {
		if i == j {
			continue
		}
		key := model.PathKey{Source: g.keys[i], Destination: g.keys[j]}
		if g.shape.Changes && g.r.IntN(20) == 0 {
			// The destination was removed, or its paths did not change.
			key.Destination += "-removed"
			key.Ports = allTCP()
			s.Changes = append(s.Changes, g.change(key, i, j))
			continue
		}
		sameNode := g.shape.AWS && g.r.IntN(3) == 0
		for _, ports := range g.ranges() {
			key.Ports = ports
			s.Paths = append(s.Paths, g.path(key, g.pairCount(i, j, sameNode), sameNode))
			if g.shape.Changes && g.r.IntN(5) == 0 {
				s.Changes = append(s.Changes, g.change(key, i, j))
			}
		}
	}
	slices.SortFunc(s.Paths, func(a, b model.Path) int { return comparePathKey(a.Key, b.Key) })
	slices.SortFunc(s.Changes, func(a, b model.Change) int { return comparePathKey(a.Key, b.Key) })
	return s
}

// ranges partitions both protocols' ports, mostly without a cut.
func (g *generator) ranges() []model.PortRange {
	udp := model.PortRange{Protocol: model.ProtocolUDP, From: 0, To: 65535}
	if g.r.IntN(4) != 0 {
		return []model.PortRange{allTCP(), udp}
	}
	at := []uint16{53, 80, 443, 5432, 6379, 8080}[g.r.IntN(6)]
	return []model.PortRange{
		{Protocol: model.ProtocolTCP, From: 0, To: at - 1},
		{Protocol: model.ProtocolTCP, From: at, To: at},
		{Protocol: model.ProtocolTCP, From: at + 1, To: 65535},
		udp,
	}
}

func (g *generator) pairCount(i, j int, sameNode bool) int {
	n := len(g.classes[i]) * len(g.classes[j])
	if sameNode {
		for _, s := range g.classes[i] {
			for _, d := range g.classes[j] {
				if s.NodeGroup == d.NodeGroup && s.Subnet == d.Subnet {
					n++
				}
			}
		}
	}
	return n
}

func (g *generator) path(key model.PathKey, pairs int, sameNode bool) model.Path {
	p := model.Path{Key: key, SameNode: sameNode}
	if g.shape.AWS && pairs > 1 && g.r.IntN(5) < 2 {
		at := [2]int{pairs, g.r.IntN(max(1, g.shape.Patterns))}
		letters, ok := g.patterns[at]
		if !ok {
			b := []byte(strings.Repeat("B", pairs))
			for range 1 + g.r.IntN(pairs) {
				b[g.r.IntN(pairs)] = "PU"[g.r.IntN(2)]
			}
			if !slices.Contains(b, 'B') {
				b[0] = 'B'
			}
			letters = string(b)
			g.patterns[at] = letters
		}
		// The engine gives every path its own string.
		p.Outcomes = strings.Clone(letters)
		p.Verdict = model.Unknown
		if strings.Contains(letters, "P") {
			p.Verdict = model.PlacementDependent
		}
	} else {
		p.Verdict = []model.Verdict{model.Allow, model.Deny, model.Deny, model.Unknown}[g.r.IntN(4)]
	}
	if p.Verdict == model.Unknown || strings.Contains(p.Outcomes, "U") {
		p.Reasons = []model.ReasonCode{model.ReasonAnalysisLimit}
	}
	return p
}

func (g *generator) change(key model.PathKey, i, j int) model.Change {
	c := model.Change{Key: key, Before: model.Allow, After: model.Deny}
	switch g.r.IntN(6) {
	case 0:
		c.Before = ""
	case 1:
		c.After = ""
	}
	lists := pairLists(&c)
	first := g.r.IntN(len(lists))
	for k, l := range lists {
		if k != first && g.r.IntN(8) != 0 {
			continue
		}
		for _, s := range g.classes[i] {
			for _, d := range g.classes[j] {
				if len(*l) == 0 || g.r.IntN(3) == 0 {
					*l = append(*l, model.ClassPair{Source: clone(s), Destination: clone(d), SameNode: g.shape.AWS && g.r.IntN(8) == 0})
				}
			}
		}
	}
	return c
}

func clone(c model.PlacementClass) model.PlacementClass {
	c.SecurityGroups = slices.Clone(c.SecurityGroups)
	c.Addresses = slices.Clone(c.Addresses)
	return c
}
