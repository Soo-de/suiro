package pathset

import (
	"errors"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

func TestPackUnpack(t *testing.T) {
	sources := append(Generate(Shape{Endpoints: 8, AWS: true, Patterns: 10, Changes: true}, 1),
		Source{Key: "zzz", Changes: []model.Change{{Key: model.PathKey{Source: "zzz", Destination: "d", Ports: allTCP()}}}})
	var paths []model.Path
	var changes []model.Change
	for _, s := range sources {
		paths = append(paths, s.Paths...)
		changes = append(changes, s.Changes...)
	}
	for name, lists := range map[string]struct {
		paths   []model.Path
		changes []model.Change
	}{
		"both": {paths, changes}, "paths": {paths, nil}, "changes": {nil, changes}, "nothing": {},
	} {
		set, err := Pack(model.Analysis{}, lists.paths, lists.changes)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		gotPaths, gotChanges, err := Unpack(set)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if asJSON(t, gotPaths, gotChanges) != asJSON(t, lists.paths, lists.changes) {
			t.Errorf("%s: the lists differ", name)
		}
		if (len(lists.paths) == 0 && gotPaths != nil) || (len(lists.changes) == 0 && gotChanges != nil) {
			t.Errorf("%s: an empty list is not nil", name)
		}
	}
}

func TestPackRefusesDisorder(t *testing.T) {
	path := func(src model.EndpointKey) model.Path {
		return model.Path{Key: model.PathKey{Source: src, Destination: "d", Ports: allTCP()}}
	}
	change := func(src model.EndpointKey) model.Change {
		return model.Change{Key: path(src).Key}
	}
	for name, lists := range map[string]struct {
		paths   []model.Path
		changes []model.Change
	}{
		"sources of paths":   {paths: []model.Path{path("b"), path("a")}},
		"sources of changes": {changes: []model.Change{change("b"), change("a")}},
		"a source returning": {paths: []model.Path{path("a"), path("b"), path("a")}},
		"one key twice":      {paths: []model.Path{path("a"), path("a")}},
		"a late path":        {paths: []model.Path{path("c"), path("a")}, changes: []model.Change{change("b")}},
	} {
		if _, err := Pack(model.Analysis{}, lists.paths, lists.changes); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestPacketOfAnotherAnalysisIsRefused(t *testing.T) {
	key := model.PathKey{Source: "s", Destination: "d", Ports: allTCP()}
	packed := func(a model.Analysis, v model.Verdict) model.PathSet {
		set, err := Pack(a, []model.Path{{Key: key, Verdict: v}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return set
	}
	mine := packed(model.Analysis{Fingerprint: "f", Base: 1}, model.Allow)
	for name, other := range map[string]model.PathSet{
		"other verdicts": packed(model.Analysis{Fingerprint: "g", Base: 1}, model.Deny),
		"only the base":  packed(model.Analysis{Fingerprint: "f", Base: 2}, model.Allow),
	} {
		paths, changes, err := open(t, mine).Read(other.Packets[0])
		if !errors.Is(err, ErrDamaged) || paths != nil || changes != nil {
			t.Errorf("%s: %d paths, %v", name, len(paths), err)
		}
	}
}
