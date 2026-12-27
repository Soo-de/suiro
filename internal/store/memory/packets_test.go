package memory_test

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// packetsLab is Lab with a change and two rows that share a reason.
func packetsLab() testutil.Listed {
	a := storetest.Lab()
	a.Paths[6] = model.Path{
		Key: a.Paths[6].Key, Verdict: model.Unknown,
		Reasons: []model.ReasonCode{model.ReasonIPBlockPodMatchUnknown},
	}
	a.Changes = []model.Change{{Key: a.Paths[1].Key, Before: model.Deny, After: model.Allow}}
	return a
}

// packetsAnswer is everything the two reads of paths say about id.
func packetsAnswer(t *testing.T, s store.AnalysisStore, id model.AnalysisID) string {
	t.Helper()
	page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
	if err != nil {
		t.Fatal(err)
	}
	set, err := s.PathSet(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]any{page, set})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPacketsReturnedValuesAreTheCallers(t *testing.T) {
	s := memory.New(time.Now)
	a := packetsLab()
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	want := packetsAnswer(t, s, id)

	// The saved value, then what each read returned.
	a.Paths[5].Reasons[0] = model.ReasonAnalysisTimeout
	a.Changes[0].After = model.Deny
	page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range page.Paths {
		page.Paths[i].Verdict = model.Allow
		for j := range page.Paths[i].Reasons {
			page.Paths[i].Reasons[j] = model.ReasonAnalysisTimeout
		}
	}
	set, err := s.PathSet(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	clear(set.Dictionary)
	for _, p := range set.Packets {
		clear(p.Data)
	}
	clear(set.Packets)

	if got := packetsAnswer(t, s, id); got != want {
		t.Errorf("a later read changed:\ngot  %s\nwant %s", got, want)
	}
}

func TestPacketsRefuseInvalidUTF8Keys(t *testing.T) {
	s := memory.New(time.Now)
	a := storetest.Lab()
	// The last endpoint, with its paths, so that the order stays valid.
	bad := storetest.LabWeb + "\xff"
	a.Endpoints[3].Key = bad
	for i := range a.Paths {
		if a.Paths[i].Key.Source == storetest.LabWeb {
			a.Paths[i].Key.Source = bad
		}
		if a.Paths[i].Key.Destination == storetest.LabWeb {
			a.Paths[i].Key.Destination = bad
		}
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("only the encoding should be wrong: %v", err)
	}
	if _, err := s.SaveAnalysis(t.Context(), a.ToModel(t)); err == nil {
		t.Error("SaveAnalysis: no error")
	}
	if _, err := s.LatestBaselineAttempt(t.Context(), a.Environment); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after the refused save: %v, want ErrNotFound", err)
	}
}

func TestPacketsConcurrentReadsAndSaves(t *testing.T) {
	s := memory.New(time.Now)
	id, err := s.SaveAnalysis(t.Context(), packetsLab().ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	want := packetsAnswer(t, s, id)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := s.SaveAnalysis(t.Context(), packetsLab().ToModel(t)); err != nil {
				t.Error(err)
			}
			if got := packetsAnswer(t, s, id); got != want {
				t.Error("a concurrent read differs")
			}
		})
	}
	wg.Wait()
}
