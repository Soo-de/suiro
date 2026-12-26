package pathset

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// The fuzzers try their input as stored bytes and, so that they get past the
// checksum, as the body of a sound envelope.

func FuzzOpen(f *testing.F) {
	for _, sources := range [][]Source{nil, edgeSources(), Generate(Shape{Endpoints: 3, AWS: true, Patterns: 3, Changes: true}, 1)} {
		set := pack(f, sources)
		f.Add(set.Dictionary, false)
		f.Add(body(f, kindDictionary, set.Dictionary), true)
	}
	f.Fuzz(func(t *testing.T, data []byte, isBody bool) {
		if isBody {
			data = seal(t, kindDictionary, data)
		}
		d, err := Open(Format, data)
		if err == nil {
			_ = d.Sources()
		}
	})
}

func FuzzRead(f *testing.F) {
	sources := edgeSources()
	set := pack(f, sources)
	listed := open(f, set)
	for _, p := range set.Packets {
		f.Add(p.Data, false)
		f.Add(body(f, kindPacket, p.Data), true)
	}
	f.Fuzz(func(t *testing.T, data []byte, isBody bool) {
		d := listed
		if isBody {
			data = seal(t, kindPacket, data)
		}
		for _, s := range sources {
			if isBody {
				d = relisted(listed, s.Key, data)
			}
			paths, changes, err := d.Read(Packet{Source: s.Key, Data: data})
			if err != nil {
				continue
			}
			// What is accepted has the listed counts and only the source's rows.
			at := d.sources[d.bySource[s.Key]]
			if len(paths) != at.paths || len(changes) != at.changes {
				t.Fatalf("%d paths, %d changes, listed %+v", len(paths), len(changes), at)
			}
			check := func(k model.PathKey) {
				if k.Source != s.Key {
					t.Fatalf("row of %q in the packet of %q", k.Source, s.Key)
				}
			}
			for _, p := range paths {
				check(p.Key)
			}
			for _, c := range changes {
				check(c.Key)
			}
		}
	})
}
