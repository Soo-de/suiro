package core

import (
	"errors"
	"fmt"

	"github.com/Soo-de/suiro/internal/model"
)

// compared returns b.Before when the analysis compares it, and nil when
// there is none or the Bundle marks it outdated.
func compared(b model.Bundle) *model.Analysis {
	if b.Before == nil {
		return nil
	}
	for _, p := range b.Problems {
		if p.Reason == model.ReasonBeforeOutdated {
			return nil
		}
	}
	return b.Before
}

// checkBefore errors when a cannot serve as the before side. The error is
// plain on purpose: ErrVersion tells callers a Bundle's own versions are not
// this build's, while a Before of another version is for inputs to mark
// outdated. Cost O(endpoints + paths).
func checkBefore(a *model.Analysis) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("before side %d: %s", a.ID, fmt.Sprintf(format, args...))
	}
	switch {
	case a.ID == 0:
		return errors.New("before side has no ID")
	case a.SchemaVersion != model.SchemaVersion || a.AlgorithmVersion != model.AlgorithmVersion:
		return fail("schema %d, algorithm %d", a.SchemaVersion, a.AlgorithmVersion)
	case a.Status != model.AnalysisDone && a.Status != model.AnalysisPartial:
		return fail("status %q", a.Status)
	}
	if err := a.Validate(); err != nil {
		return fail("%v", err)
	}
	return checkPairs(a.Paths, fail)
}

// checkPairs errors unless the paths of every pair cover tcp and udp, each
// 0-65535 in contiguous ranges, and no other protocol, and agree on
// SameNode. Validate checks neither; the port cut relies on the first and
// the class pair indexes, built once per pair, on the second.
func checkPairs(paths []model.Path, fail func(string, ...any) error) error {
	protocols := [...]model.Protocol{model.ProtocolTCP, model.ProtocolUDP}
	for i := 0; i < len(paths); {
		k := paths[i].Key
		next := uint32(0) // first port the current protocol still needs
		at := 0           // index into protocols
		j := i
		for ; j < len(paths) && paths[j].Key.Source == k.Source && paths[j].Key.Destination == k.Destination; j++ {
			if paths[j].SameNode != paths[i].SameNode {
				return fail("paths of %s → %s disagree on SameNode", k.Source, k.Destination)
			}
			r := paths[j].Key.Ports
			if at >= len(protocols) || r.Protocol != protocols[at] || uint32(r.From) != next || r.To < r.From {
				return fail("paths of %s → %s do not partition the ports", k.Source, k.Destination)
			}
			if r.To == lastPort {
				at, next = at+1, 0
			} else {
				next = uint32(r.To) + 1
			}
		}
		if at != len(protocols) {
			return fail("paths of %s → %s do not partition the ports", k.Source, k.Destination)
		}
		i = j
	}
	return nil
}
