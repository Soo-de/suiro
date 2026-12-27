package memory_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testUnsavable is Lab, broken in one way; no store may save it.
func testUnsavable() map[string]func(t *testing.T) model.Analysis {
	rows := func(spoil func(a *testutil.Listed)) func(t *testing.T) model.Analysis {
		return func(t *testing.T) model.Analysis {
			t.Helper()
			a := storetest.Lab()
			spoil(&a)
			if err := a.Validate(); err == nil {
				t.Fatal("setup: the rows still hold every invariant")
			}
			return a.ToModel(t)
		}
	}
	set := func(spoil func(s *model.PathSet)) func(t *testing.T) model.Analysis {
		return func(t *testing.T) model.Analysis {
			t.Helper()
			a := storetest.Lab().ToModel(t)
			spoil(&a.Paths)
			if err := pathset.Validate(a); err == nil {
				t.Fatal("setup: the set still validates")
			}
			return a
		}
	}
	last := func(a *testutil.Listed) *model.Path { return &a.Paths[len(a.Paths)-1] }
	return map[string]func(t *testing.T) model.Analysis{
		"unknown outcome letter in the last source": rows(func(a *testutil.Listed) { last(a).Outcomes = "X" }),
		"path end not among the endpoints":          rows(func(a *testutil.Listed) { last(a).Key.Destination = "zz/missing" }),
		"change with a class pair twice": rows(func(a *testutil.Listed) {
			a.Changes = []model.Change{{Key: a.Paths[1].Key, Opened: []model.ClassPair{{}, {}}}}
		}),
		"rows not read":   set(func(s *model.PathSet) { *s = model.PathSet{} }),
		"unknown format":  set(func(s *model.PathSet) { s.Format++ }),
		"missing packet":  set(func(s *model.PathSet) { s.Packets = s.Packets[1:] }),
		"damaged packet":  set(func(s *model.PathSet) { d := s.Packets[0].Data; d[len(d)/2] ^= 0xff }),
		"a packet twice":  set(func(s *model.PathSet) { s.Packets = append(s.Packets, s.Packets[0]) }),
		"packets swapped": set(func(s *model.PathSet) { s.Packets[0], s.Packets[1] = s.Packets[1], s.Packets[0] }),
		"packet of another analysis": func(t *testing.T) model.Analysis {
			t.Helper()
			other := storetest.Lab()
			other.Fingerprint = "another"
			a := storetest.Lab().ToModel(t)
			a.Paths.Packets[0] = other.ToModel(t).Paths.Packets[0]
			return a
		},
		"failed analysis with the zero set": func(t *testing.T) model.Analysis {
			t.Helper()
			a := storetest.Failed().ToModel(t)
			a.Paths = model.PathSet{}
			return a
		},
		// No row names the endpoint, so only the key check can see it.
		"invalid UTF-8 key of an endpoint without paths": func(t *testing.T) model.Analysis {
			t.Helper()
			a := storetest.Lab()
			extra := a.Endpoints[len(a.Endpoints)-1]
			extra.Key += "\xff"
			a.Endpoints = append(slices.Clone(a.Endpoints), extra)
			if err := a.Validate(); err != nil {
				t.Fatalf("setup: only the encoding should be wrong: %v", err)
			}
			return a.ToModel(t)
		},
	}
}

func TestSaveRefusesBrokenRows(t *testing.T) {
	for name, build := range testUnsavable() {
		t.Run(name, func(t *testing.T) {
			s := memory.New(time.Now)
			a := build(t)
			if _, err := s.SaveAnalysis(t.Context(), a); err == nil || errors.Is(err, store.ErrNotFound) {
				t.Errorf("SaveAnalysis: error = %v, want a refusal", err)
			}
			if _, err := s.LatestBaselineAttempt(t.Context(), a.Environment); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("after the refused save: %v, want ErrNotFound", err)
			}
		})
	}
}

// An analysis as a read returns it has no rows, so it cannot be saved again as
// one without paths.
func TestSaveRefusesAReadHeader(t *testing.T) {
	s := memory.New(time.Now)
	id := testSave(t, s, storetest.Lab())
	header, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveAnalysis(t.Context(), header); err == nil {
		t.Error("SaveAnalysis of a read header: no error")
	}
	latest, err := s.LatestBaselineAttempt(t.Context(), header.Environment)
	if err != nil || latest.ID != id {
		t.Errorf("latest = %d, %v; want only %d", latest.ID, err, id)
	}
}
