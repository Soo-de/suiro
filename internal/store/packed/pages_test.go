package packed_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/packed"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

var (
	pagesNamespaces = []string{"data", "infra", "shop", "web"}
	pagesGroups     = []string{"a", "b", "c"}
	pagesVerdicts   = []model.Verdict{model.Allow, model.Deny, model.Unknown}
)

// pagesAnalysis is a baseline of the internet and n workloads spread over four
// namespaces and three node groups. Source i has perSource(i) paths.
func pagesAnalysis(r *rand.Rand, n int, perSource func(i int) int) testutil.Listed {
	a := storetest.Lab()
	internet := a.Endpoints[0]
	a.Endpoints = []model.Endpoint{internet}
	for i := range n {
		ns, name := pagesNamespaces[i%len(pagesNamespaces)], fmt.Sprintf("app-%03d", i)
		var classes []model.PlacementClass
		for _, g := range pagesGroups[i%3 : i%3+1] {
			classes = append(classes, model.PlacementClass{Name: g + "/s", NodeGroup: g, Subnet: "s"})
		}
		a.Endpoints = append(a.Endpoints, model.Endpoint{
			Key:  model.EndpointKey("k8s:apps/Deployment/" + ns + "/" + name),
			Kind: model.EndpointKindWorkload, Namespace: ns, Name: name, Classes: classes,
		})
	}
	slices.SortFunc(a.Endpoints, func(x, y model.Endpoint) int { return strings.Compare(string(x.Key), string(y.Key)) })
	a.Paths = nil
	for i, src := range a.Endpoints {
		count := perSource(i)
		for j := 0; j < len(a.Endpoints) && count > 0; j++ {
			dst := a.Endpoints[j]
			for _, ports := range []model.PortRange{
				{Protocol: model.ProtocolTCP, From: 80, To: 80},
				{Protocol: model.ProtocolTCP, From: 8000, To: 9000},
				{Protocol: model.ProtocolUDP, From: 53, To: 53},
			} {
				if count == 0 || dst.Key == src.Key {
					break
				}
				p := model.Path{
					Key:     model.PathKey{Source: src.Key, Destination: dst.Key, Ports: ports},
					Verdict: pagesVerdicts[r.IntN(len(pagesVerdicts))],
				}
				if p.Verdict == model.Unknown {
					p.Reasons = []model.ReasonCode{model.ReasonIPBlockPodMatchUnknown}
				}
				a.Paths = append(a.Paths, p)
				count--
			}
		}
	}
	return a
}

// pagesSet packs a, which must be valid.
func pagesSet(t *testing.T, a testutil.Listed) model.PathSet {
	t.Helper()
	if err := a.Validate(); err != nil {
		t.Fatalf("the fixture is invalid: %v", err)
	}
	return a.ToModel(t).Paths
}

func pagesOpen(t *testing.T, a testutil.Listed, set model.PathSet) *packed.Analysis {
	t.Helper()
	header := set
	header.Packets = nil
	opened, err := packed.Open(a.Endpoints, header)
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

// pagesFetch serves packets out of set and records what was asked for.
type pagesFetch struct {
	set    model.PathSet
	asked  [][]model.EndpointKey
	change func(call int, got []model.PathPacket) ([]model.PathPacket, error)
}

func (f *pagesFetch) get(sources []model.EndpointKey) ([]model.PathPacket, error) {
	f.asked = append(f.asked, slices.Clone(sources))
	var out []model.PathPacket
	for _, p := range f.set.Packets {
		if slices.Contains(sources, p.Source) {
			out = append(out, model.PathPacket{Source: p.Source, Data: slices.Clone(p.Data)})
		}
	}
	// Any order is allowed.
	slices.Reverse(out)
	if f.change != nil {
		return f.change(len(f.asked), out)
	}
	return out, nil
}

func (f *pagesFetch) sizes() []int {
	var out []int
	for _, a := range f.asked {
		out = append(out, len(a))
	}
	return out
}

// pagesKeeps is what store.PathFilter documents, over a plain endpoint list.
func pagesKeeps(ends map[model.EndpointKey]model.Endpoint, f store.PathFilter, p model.Path) bool {
	src, dst := ends[p.Key.Source], ends[p.Key.Destination]
	inNamespace := func(e model.Endpoint, set []string) bool {
		return e.Kind == model.EndpointKindWorkload && slices.Contains(set, e.Namespace)
	}
	inGroup := func(e model.Endpoint) bool {
		return slices.ContainsFunc(e.Classes, func(c model.PlacementClass) bool {
			return slices.Contains(f.NodeGroups, c.NodeGroup)
		})
	}
	switch {
	case len(f.Namespaces) > 0 && !inNamespace(src, f.Namespaces) && !inNamespace(dst, f.Namespaces),
		len(f.SourceNamespaces) > 0 && !inNamespace(src, f.SourceNamespaces),
		len(f.DestinationNamespaces) > 0 && !inNamespace(dst, f.DestinationNamespaces),
		len(f.NodeGroups) > 0 && !inGroup(src) && !inGroup(dst),
		f.Endpoint != "" && src.Key != f.Endpoint && dst.Key != f.Endpoint,
		f.Source != "" && src.Key != f.Source,
		f.Destination != "" && dst.Key != f.Destination,
		len(f.Verdicts) > 0 && !slices.Contains(f.Verdicts, p.Verdict):
		return false
	}
	q := f.Ports
	return q == nil || q.Protocol == p.Key.Ports.Protocol && q.From <= p.Key.Ports.To && p.Key.Ports.From <= q.To
}

func pagesCompare(a, b model.PathKey) int {
	if c := strings.Compare(string(a.Source), string(b.Source)); c != 0 {
		return c
	}
	if c := strings.Compare(string(a.Destination), string(b.Destination)); c != 0 {
		return c
	}
	if c := strings.Compare(string(a.Ports.Protocol), string(b.Ports.Protocol)); c != 0 {
		return c
	}
	return int(a.Ports.From) - int(b.Ports.From)
}

func pagesJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func pagesRandomFilter(r *rand.Rand, a testutil.Listed) store.PathFilter {
	var f store.PathFilter
	some := func() bool { return r.IntN(5) == 0 }
	pick := func(from []string) []string {
		out := []string{from[r.IntN(len(from))]}
		if r.IntN(2) == 0 {
			out = append(out, from[r.IntN(len(from))])
		}
		return out
	}
	end := func() model.EndpointKey {
		if r.IntN(8) == 0 {
			return "k8s:apps/Deployment/none/none"
		}
		return a.Endpoints[r.IntN(len(a.Endpoints))].Key
	}
	if some() {
		f.Namespaces = pick(pagesNamespaces)
	}
	if some() {
		f.SourceNamespaces = pick(pagesNamespaces)
	}
	if some() {
		f.DestinationNamespaces = pick(pagesNamespaces)
	}
	if some() {
		f.NodeGroups = pick(pagesGroups)
	}
	if some() {
		f.Endpoint = end()
	}
	if some() {
		f.Source = end()
	}
	if some() {
		f.Destination = end()
	}
	if some() {
		from := []uint16{1, 53, 80, 81, 8500, 9000, 9001}[r.IntN(7)]
		protocol := []model.Protocol{model.ProtocolTCP, model.ProtocolUDP}[r.IntN(2)]
		f.Ports = &model.PortRange{Protocol: protocol, From: from, To: from + []uint16{0, 100}[r.IntN(2)]}
	}
	if some() {
		f.Verdicts = []model.Verdict{pagesVerdicts[r.IntN(3)], pagesVerdicts[r.IntN(3)]}
	}
	return f
}

// Every filter, cursor and page size answers what a plain list answers.
func TestPagesEqualAPlainList(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // test data
	a := pagesAnalysis(r, 40, func(i int) int { return (i * 7) % 12 })
	set := pagesSet(t, a)
	opened := pagesOpen(t, a, set)
	ends := map[model.EndpointKey]model.Endpoint{}
	for _, e := range a.Endpoints {
		ends[e.Key] = e
	}
	for i := range 1500 {
		f := pagesRandomFilter(r, a)
		page := store.Page{Limit: []int{1, 2, 3, 7, 50, 1000}[r.IntN(6)]}
		switch r.IntN(3) {
		case 1: // the key of a path, kept or not
			page.After = a.Paths[r.IntN(len(a.Paths))].Key
		case 2: // a key that no path has
			page.After = a.Paths[r.IntN(len(a.Paths))].Key
			page.After.Ports.From++
		}
		var want []model.Path
		for _, p := range a.Paths {
			if (page.After == (model.PathKey{}) || pagesCompare(p.Key, page.After) > 0) && pagesKeeps(ends, f, p) {
				want = append(want, p)
			}
		}
		more := len(want) > page.Limit
		want = want[:min(len(want), page.Limit)]
		fetch := &pagesFetch{set: set}
		got, err := opened.Page(f, page, fetch.get)
		if err != nil {
			t.Fatalf("case %d, %s: %v", i, pagesJSON(t, []any{f, page}), err)
		}
		if len(got.Paths) != len(want) || got.More != more ||
			len(want) > 0 && pagesJSON(t, got.Paths) != pagesJSON(t, want) {
			t.Fatalf("case %d, %s:\ngot  %d paths, More %t\nwant %d paths, More %t",
				i, pagesJSON(t, []any{f, page}), len(got.Paths), got.More, len(want), more)
		}
	}
}

// pagesMany has 101 sources of one path each.
func pagesMany(t *testing.T) (testutil.Listed, model.PathSet, []model.EndpointKey) {
	t.Helper()
	r := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // test data
	a := pagesAnalysis(r, 100, func(int) int { return 1 })
	var sources []model.EndpointKey
	for _, e := range a.Endpoints {
		sources = append(sources, e.Key)
	}
	return a, pagesSet(t, a), sources
}

var pagesNothing = store.PathFilter{Verdicts: []model.Verdict{"none"}}

func TestPagesFetchOnlyWhatCanMatch(t *testing.T) {
	a, set, sources := pagesMany(t)
	opened := pagesOpen(t, a, set)
	run := func(f store.PathFilter, p store.Page) *pagesFetch {
		t.Helper()
		fetch := &pagesFetch{set: set}
		if _, err := opened.Page(f, p, fetch.get); err != nil {
			t.Fatal(err)
		}
		return fetch
	}
	want := func(name string, got *pagesFetch, sizes ...int) {
		t.Helper()
		if !slices.Equal(got.sizes(), sizes) {
			t.Errorf("%s: batches %v, want %v", name, got.sizes(), sizes)
		}
	}

	all := run(pagesNothing, store.Page{})
	want("nothing matches", all, 1, 4, 16, 64, 16)
	if got := slices.Concat(all.asked...); !slices.Equal(got, sources) {
		t.Errorf("asked for %d sources, not every one in ascending order", len(got))
	}
	want("limit 1 stops at the second row", run(store.PathFilter{}, store.Page{Limit: 1}), 1, 4)
	want("limit 4 stops at the fifth row", run(store.PathFilter{}, store.Page{Limit: 4}), 1, 4)
	want("limit 5", run(store.PathFilter{}, store.Page{Limit: 5}), 1, 4, 16)

	after := run(pagesNothing, store.Page{After: a.Paths[50].Key})
	if got := slices.Concat(after.asked...); !slices.Equal(got, sources[50:]) {
		t.Errorf("after source 50: asked for %d sources starting %v", len(got), got[:min(1, len(got))])
	}
	one := run(store.PathFilter{Source: sources[30]}, store.Page{})
	if got := slices.Concat(one.asked...); !slices.Equal(got, sources[30:31]) {
		t.Errorf("one source: asked for %v", got)
	}
	shop := run(store.PathFilter{SourceNamespaces: []string{"shop"}, Verdicts: pagesNothing.Verdicts}, store.Page{})
	got := slices.Concat(shop.asked...)
	if len(got) != 25 || slices.ContainsFunc(got, func(k model.EndpointKey) bool {
		return !strings.Contains(string(k), "/shop/")
	}) {
		t.Errorf("source namespace shop: asked for %d sources: %v", len(got), got)
	}
}

// A packet that is not the one stored is an error, also when nothing in it
// could have been a row, and rows already kept are not handed out.
func TestPagesRefuseWrongPackets(t *testing.T) {
	a, set, _ := pagesMany(t)
	opened := pagesOpen(t, a, set)
	// The same endpoints and row shapes under another fingerprint.
	other := a
	other.Fingerprint = model.Digest("sha256:" + strings.Repeat("b", 64))
	foreign := pagesSet(t, other)

	type change = func([]model.PathPacket) []model.PathPacket
	changes := map[string]change{
		"one missing": func(p []model.PathPacket) []model.PathPacket { return p[1:] },
		"none":        func([]model.PathPacket) []model.PathPacket { return nil },
		"one twice":   func(p []model.PathPacket) []model.PathPacket { return append(p, p[0]) },
		"one twice for another": func(p []model.PathPacket) []model.PathPacket {
			p[1] = p[0]
			return p
		},
		"one not asked for": func(p []model.PathPacket) []model.PathPacket { return append(p, set.Packets[100]) },
		"data swapped": func(p []model.PathPacket) []model.PathPacket {
			p[0].Data, p[1].Data = p[1].Data, p[0].Data
			return p
		},
		"altered": func(p []model.PathPacket) []model.PathPacket {
			p[0].Data[len(p[0].Data)/2] ^= 1
			return p
		},
		"truncated": func(p []model.PathPacket) []model.PathPacket {
			p[0].Data = p[0].Data[:len(p[0].Data)-1]
			return p
		},
		"of another analysis": func(p []model.PathPacket) []model.PathPacket {
			i := slices.IndexFunc(foreign.Packets, func(q model.PathPacket) bool { return q.Source == p[0].Source })
			p[0] = foreign.Packets[i]
			return p
		},
	}
	for name, spoil := range changes {
		// The third batch holds 16 packets and follows five rows.
		for _, q := range []struct {
			f store.PathFilter
			p store.Page
		}{{pagesNothing, store.Page{}}, {store.PathFilter{}, store.Page{Limit: 10}}} {
			fetch := &pagesFetch{set: set, change: func(call int, got []model.PathPacket) ([]model.PathPacket, error) {
				if call == 3 {
					// The lowest sources of a batch are needed even when the page fills.
					slices.SortFunc(got, func(x, y model.PathPacket) int { return strings.Compare(string(x.Source), string(y.Source)) })
					return spoil(got), nil
				}
				return got, nil
			}}
			page, err := opened.Page(q.f, q.p, fetch.get)
			if !errors.Is(err, pathset.ErrDamaged) || len(page.Paths) != 0 || page.More {
				t.Errorf("%s: %d paths, More %t, %v; want ErrDamaged and no rows", name, len(page.Paths), page.More, err)
			}
		}
	}

	boom := errors.New("boom")
	fetch := &pagesFetch{set: set, change: func(call int, got []model.PathPacket) ([]model.PathPacket, error) {
		if call == 3 {
			return nil, boom
		}
		return got, nil
	}}
	page, err := opened.Page(store.PathFilter{}, store.Page{Limit: 10}, fetch.get)
	if !errors.Is(err, boom) || len(page.Paths) != 0 {
		t.Errorf("fetch error: %d paths, %v", len(page.Paths), err)
	}
}

func TestPagesOpenRefuses(t *testing.T) {
	a, set, _ := pagesMany(t)
	damaged := set
	damaged.Dictionary = slices.Clone(set.Dictionary)
	damaged.Dictionary[len(damaged.Dictionary)/2] ^= 1
	if _, err := packed.Open(a.Endpoints, damaged); !errors.Is(err, pathset.ErrDamaged) {
		t.Errorf("damaged dictionary: %v, want ErrDamaged", err)
	}
	unknown := set
	unknown.Format = pathset.Format + 1
	if _, err := packed.Open(a.Endpoints, unknown); !errors.Is(err, pathset.ErrUnknownFormat) {
		t.Errorf("unknown format: %v, want ErrUnknownFormat", err)
	}
}

func TestPagesLimits(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6)) //nolint:gosec // test data
	a := pagesAnalysis(r, 30, func(int) int { return 8 })
	set := pagesSet(t, a)
	opened := pagesOpen(t, a, set)
	fetch := &pagesFetch{set: set}
	page, err := opened.Page(store.PathFilter{}, store.Page{}, fetch.get)
	if err != nil || len(page.Paths) != 200 || !page.More {
		t.Errorf("limit 0: %d paths, More %t, %v; want 200 and More", len(page.Paths), page.More, err)
	}
	page, err = opened.Page(store.PathFilter{}, store.Page{Limit: -1}, fetch.get)
	if err == nil || len(page.Paths) != 0 {
		t.Errorf("limit -1: %d paths, %v; want an error", len(page.Paths), err)
	}
}

func TestCheckKeysRefusesInvalidUTF8(t *testing.T) {
	a := storetest.Lab()
	if err := packed.CheckKeys(a.Endpoints); err != nil {
		t.Errorf("CheckKeys of valid keys: %v", err)
	}
	a.Endpoints[3].Key += "\xff"
	if err := packed.CheckKeys(a.Endpoints); err == nil {
		t.Error("CheckKeys: no error")
	}
}
