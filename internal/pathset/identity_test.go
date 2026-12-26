package pathset

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// identityLists is two sources with paths and one with only a change, all of
// the same shape whatever the verdict.
func identityLists(v model.Verdict) ([]model.Path, []model.Change) {
	key := func(src model.EndpointKey) model.PathKey {
		return model.PathKey{Source: src, Destination: "d", Ports: allTCP()}
	}
	return []model.Path{{Key: key("a"), Verdict: v}, {Key: key("b"), Verdict: v}},
		[]model.Change{{Key: key("c"), Before: v}}
}

func identityPack(t *testing.T, a model.Analysis, v model.Verdict) Set {
	t.Helper()
	paths, changes := identityLists(v)
	set, err := Pack(a, paths, changes)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func identityExpected(a model.Analysis) []byte {
	sum := sha256.Sum256([]byte(string(a.Fingerprint) + "\n" + strconv.FormatInt(int64(a.Base), 10)))
	return sum[:8]
}

// identityWantRefused reads every packet of other, and walks them, with mine's
// dictionary.
func identityWantRefused(t *testing.T, mine, other Set) {
	t.Helper()
	d := open(t, mine)
	for _, p := range other.Packets {
		paths, changes, err := d.Read(p)
		if !errors.Is(err, ErrDamaged) || paths != nil || changes != nil {
			t.Errorf("Read(%q): %d paths, %d changes, %v; want ErrDamaged and no rows",
				p.Source, len(paths), len(changes), err)
		}
	}
	err := d.Walk(other.Packets, func(k model.EndpointKey, _ []model.Path, _ []model.Change) error {
		t.Errorf("Walk handed out %q", k)
		return nil
	})
	if !errors.Is(err, ErrDamaged) {
		t.Errorf("Walk: %v, want ErrDamaged", err)
	}
	mixed := mine
	mixed.Packets = other.Packets
	paths, changes, err := Unpack(mixed)
	if !errors.Is(err, ErrDamaged) || paths != nil || changes != nil {
		t.Errorf("Unpack: %d paths, %d changes, %v; want ErrDamaged and no rows", len(paths), len(changes), err)
	}
}

func TestIdentityForeignPacketsOfEqualShape(t *testing.T) {
	base := model.Analysis{Fingerprint: "sha256:one", Base: 7}
	for name, c := range map[string]struct {
		other   model.Analysis
		verdict model.Verdict
	}{
		"other fingerprint, other verdicts": {model.Analysis{Fingerprint: "sha256:two", Base: 7}, model.Deny},
		"other fingerprint, same rows":      {model.Analysis{Fingerprint: "sha256:two", Base: 7}, model.Allow},
		"other base":                        {model.Analysis{Fingerprint: "sha256:one", Base: 8}, model.Allow},
		"no base":                           {model.Analysis{Fingerprint: "sha256:one"}, model.Deny},
	} {
		t.Run(name, func(t *testing.T) {
			mine, other := identityPack(t, base, model.Allow), identityPack(t, c.other, c.verdict)
			identityWantRefused(t, mine, other)
			identityWantRefused(t, other, mine)
		})
	}
}

func TestIdentitySameInputSameBytes(t *testing.T) {
	a := model.Analysis{Fingerprint: "sha256:one", Base: 7}
	first, second := identityPack(t, a, model.Allow), identityPack(t, a, model.Allow)
	if !bytes.Equal(first.Dictionary, second.Dictionary) || len(first.Packets) != 3 || len(second.Packets) != 3 {
		t.Fatalf("dictionaries differ, or %d and %d packets", len(first.Packets), len(second.Packets))
	}
	for i, p := range first.Packets {
		if p.Source != second.Packets[i].Source || !bytes.Equal(p.Data, second.Packets[i].Data) {
			t.Errorf("packet %d differs", i)
		}
	}
	// Packets of one packing are read with the dictionary of the other.
	mixed := first
	mixed.Packets = second.Packets
	if _, _, err := Unpack(mixed); err != nil {
		t.Errorf("Unpack of the mixed set: %v", err)
	}
}

func TestIdentityLeadsEveryBody(t *testing.T) {
	a := model.Analysis{Fingerprint: "sha256:one", Base: 7}
	set := identityPack(t, a, model.Allow)
	want := identityExpected(a)
	if got := body(t, kindDictionary, set.Dictionary); !bytes.HasPrefix(got, want) {
		t.Errorf("dictionary body starts %x, want %x", got[:min(8, len(got))], want)
	}
	for _, p := range set.Packets {
		if got := body(t, kindPacket, p.Data); !bytes.HasPrefix(got, want) {
			t.Errorf("packet %q body starts %x, want %x", p.Source, got[:min(8, len(got))], want)
		}
	}
}

// The checksum list is made to agree, so only the identity can refuse.
func TestIdentityDamagedBytes(t *testing.T) {
	a := model.Analysis{Fingerprint: "sha256:one", Base: 7}
	set := identityPack(t, a, model.Allow)
	d := open(t, set)
	p := set.Packets[0]
	original := body(t, kindPacket, p.Data)
	for i := range len(identityExpected(a)) {
		forged := slices.Clone(original)
		forged[i] ^= 1
		data := seal(t, kindPacket, forged)
		paths, changes, err := relisted(d, p.Source, data).Read(Packet{Source: p.Source, Data: data})
		if !errors.Is(err, ErrDamaged) || paths != nil || changes != nil {
			t.Errorf("identity byte %d: %d paths, %v; want ErrDamaged", i, len(paths), err)
		}
	}
}
