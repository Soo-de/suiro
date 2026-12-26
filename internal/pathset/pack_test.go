package pathset

import (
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
