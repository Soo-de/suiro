package pathset

import (
	"math/rand/v2"

	"github.com/Soo-de/suiro/internal/model"
)

// CloseChanges is the changes of one rule that closes the paths toward the
// destinations closes picks: every class pair that passed is closed.
func CloseChanges(shape Shape, seed uint64, closes func(model.EndpointKey) bool) []Source {
	sources := Generate(shape, seed)
	classes := map[model.EndpointKey][]model.PlacementClass{}
	g := &generator{shape: shape, r: rand.New(rand.NewPCG(seed, 23))} //nolint:gosec // test data
	for i := range sources {
		classes[sources[i].Key] = g.endpointClasses()
	}
	for i := range sources {
		s := &sources[i]
		for _, p := range s.Paths {
			if p.Verdict == model.Deny || !closes(p.Key.Destination) {
				continue
			}
			c := model.Change{Key: p.Key, Before: p.Verdict, After: model.Deny}
			at := 0
			for _, src := range classes[p.Key.Source] {
				for _, dst := range classes[p.Key.Destination] {
					pair := model.ClassPair{Source: clone(src), Destination: clone(dst)}
					switch {
					case p.Outcomes == "" && p.Verdict == model.Allow || p.Outcomes != "" && p.Outcomes[at%len(p.Outcomes)] == 'P':
						c.Closed = append(c.Closed, pair)
					case p.Outcomes == "" || p.Outcomes[at%len(p.Outcomes)] == 'U':
						c.PossiblyClosed = append(c.PossiblyClosed, pair)
					}
					at++
				}
			}
			if len(c.Closed)+len(c.PossiblyClosed) > 0 {
				s.Changes = append(s.Changes, c)
			}
		}
		s.Paths = nil
	}
	return sources
}
