package packed_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/packed"
)

// sources are 100 sources with one path each, to "d" on tcp.
func sources(t *testing.T) (*packed.Analysis, model.PathSet) {
	t.Helper()
	var paths []model.Path
	for i := range 100 {
		key := model.PathKey{
			Source:      model.EndpointKey(fmt.Sprintf("s%02d", i)),
			Destination: "d",
			Ports:       model.PortRange{Protocol: model.ProtocolTCP, From: 1, To: 2},
		}
		paths = append(paths, model.Path{Key: key, Verdict: model.Allow})
	}
	set, err := pathset.Pack(model.Analysis{}, paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := packed.Open(nil, set)
	if err != nil {
		t.Fatal(err)
	}
	return a, set
}

// from serves the packets of set and notes the size of every batch.
func from(set model.PathSet, batches *[]int) func([]model.EndpointKey) ([]model.PathPacket, error) {
	return func(keys []model.EndpointKey) ([]model.PathPacket, error) {
		*batches = append(*batches, len(keys))
		var out []model.PathPacket
		for _, p := range set.Packets {
			if slices.Contains(keys, p.Source) {
				out = append(out, p)
			}
		}
		slices.Reverse(out)
		return out, nil
	}
}

func TestPageFetches(t *testing.T) {
	a, set := sources(t)
	tests := []struct {
		name    string
		filter  store.PathFilter
		page    store.Page
		batches []int
		rows    int
		more    bool
	}{
		{"first row", store.PathFilter{}, store.Page{Limit: 1}, []int{1, 4}, 1, true},
		{"everything", store.PathFilter{}, store.Page{}, []int{1, 4, 16, 64, 15}, 100, false},
		{"one source", store.PathFilter{Source: "s50"}, store.Page{}, []int{1}, 1, false},
		{"an unknown source", store.PathFilter{Source: "x"}, store.Page{}, nil, 0, false},
		{"from the cursor", store.PathFilter{}, store.Page{After: model.PathKey{Source: "s98"}}, []int{1, 1}, 2, false},
		{"no workload source", store.PathFilter{SourceNamespaces: []string{"n"}}, store.Page{}, nil, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var batches []int
			got, err := a.Page(tt.filter, tt.page, from(set, &batches))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(batches, tt.batches) || len(got.Paths) != tt.rows || got.More != tt.more || got.Paths == nil {
				t.Errorf("batches %v, %d rows, more %v", batches, len(got.Paths), got.More)
			}
		})
	}
}

func TestPageErrors(t *testing.T) {
	a, set := sources(t)
	broken := errors.New("broken")
	for name, tt := range map[string]struct {
		packets func([]model.EndpointKey) ([]model.PathPacket, error)
		want    error
	}{
		"none":    {func([]model.EndpointKey) ([]model.PathPacket, error) { return nil, nil }, pathset.ErrDamaged},
		"another": {func([]model.EndpointKey) ([]model.PathPacket, error) { return set.Packets[1:2], nil }, pathset.ErrDamaged},
		"failure": {func([]model.EndpointKey) ([]model.PathPacket, error) { return nil, broken }, broken},
	} {
		if _, err := a.Page(store.PathFilter{}, store.Page{}, tt.packets); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
