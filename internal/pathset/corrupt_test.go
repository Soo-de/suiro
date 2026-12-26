package pathset

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// damages returns every single-byte change, truncation and extension of data.
func damages(data []byte) [][]byte {
	var out [][]byte
	for i := range data {
		for _, mask := range []byte{0x01, 0x80, 0xff} {
			d := slices.Clone(data)
			d[i] ^= mask
			out = append(out, d)
		}
		out = append(out, slices.Delete(slices.Clone(data), i, i+1), slices.Clone(data[:i]))
	}
	return append(out, append(slices.Clone(data), 0))
}

// smallSet has one packet with paths and changes.
func smallSet(t testing.TB) Set {
	return pack(t, edgeSources()[:1])
}

func TestDamagedDictionary(t *testing.T) {
	set := smallSet(t)
	for i, d := range damages(set.Dictionary) {
		if _, err := Open(Format, d); err == nil {
			t.Fatalf("damage %d: no error", i)
		}
	}
}

func TestDamagedPacket(t *testing.T) {
	set := smallSet(t)
	d := open(t, set)
	for i, data := range damages(set.Packets[0].Data) {
		paths, changes, err := d.Read(Packet{Source: set.Packets[0].Source, Data: data})
		if err == nil || paths != nil || changes != nil {
			t.Fatalf("damage %d: %d paths, %d changes, %v", i, len(paths), len(changes), err)
		}
	}
}

func TestWrongPackets(t *testing.T) {
	sources := Generate(Shape{Endpoints: 4}, 1)
	set := pack(t, sources)
	d := open(t, set)
	// The same sources with other values.
	other := pack(t, Generate(Shape{Endpoints: 4}, 2))
	p := set.Packets

	reads := map[string]Packet{
		"another source's packet": {Source: p[0].Source, Data: p[1].Data},
		"unknown source":          {Source: "nobody", Data: p[0].Data},
		"another analysis":        other.Packets[0],
		"the dictionary":          {Source: p[0].Source, Data: set.Dictionary},
		"no bytes":                {Source: p[0].Source},
	}
	for name, packet := range reads {
		if _, _, err := d.Read(packet); err == nil {
			t.Errorf("Read %s: no error", name)
		}
	}
	walks := map[string][]Packet{
		"missing":  p[1:],
		"none":     nil,
		"repeated": {p[0], p[0], p[2], p[3]},
		"extra":    append(slices.Clone(p), p[0]),
	}
	for name, packets := range walks {
		err := d.Walk(packets, func(model.EndpointKey, []model.Path, []model.Change) error {
			t.Errorf("Walk %s: called", name)
			return nil
		})
		if err == nil {
			t.Errorf("Walk %s: no error", name)
		}
	}
}

// Two analyses whose dictionaries differ in nothing but the packet's checksum:
// the same keys, results and counts, the results in another order.
func TestForeignPacket(t *testing.T) {
	analysis := func(last model.Verdict) Set {
		s := Source{Key: "s"}
		for i, v := range []model.Verdict{model.Allow, model.Deny, last} {
			key := model.PathKey{Source: "s", Destination: model.EndpointKey([]string{"a", "b", "c"}[i]), Ports: allTCP()}
			s.Paths = append(s.Paths, model.Path{Key: key, Verdict: v})
		}
		return pack(t, []Source{s})
	}
	mine, other := analysis(model.Allow), analysis(model.Deny)
	a, b := body(t, kindDictionary, mine.Dictionary), body(t, kindDictionary, other.Dictionary)
	if !bytes.Equal(a[:len(a)-crcSize], b[:len(b)-crcSize]) {
		t.Fatal("the dictionaries differ before the checksum")
	}
	d := open(t, mine)
	if _, _, err := d.Read(other.Packets[0]); err == nil {
		t.Error("Read: no error")
	}
	err := d.Walk(other.Packets, func(model.EndpointKey, []model.Path, []model.Change) error { return nil })
	if err == nil {
		t.Error("Walk: no error")
	}
}

// seal wraps body as a valid envelope, so that what lies under the checksum can
// be tested.
func seal(t testing.TB, kind byte, body []byte) []byte {
	t.Helper()
	var c compressor
	data, err := c.seal(kind, body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// relisted is d with data's checksum listed for source, so that a forged packet
// gets as far as its content.
func relisted(d *Dictionary, source model.EndpointKey, data []byte) *Dictionary {
	c := *d
	c.sources = slices.Clone(d.sources)
	if len(data) >= crcSize {
		c.sources[c.bySource[source]].sum = checksum(data)
	}
	return &c
}

func body(t testing.TB, kind byte, data []byte) []byte {
	t.Helper()
	var f inflater
	b, err := f.open(kind, data)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Clone(b)
}

// forgeable is one source with one path and one change. Its packet body is the
// source number, then each list: its length and rows of destination delta,
// protocol, from, to (3 bytes) and result or effect number.
func forgeable(t *testing.T) (set Set, pathRow, changeRow []byte) {
	t.Helper()
	key := model.PathKey{Source: "s", Destination: "d", Ports: allTCP()}
	set = pack(t, []Source{{
		Key:     "s",
		Paths:   []model.Path{{Key: key, Verdict: model.Allow}},
		Changes: []model.Change{{Key: key, Before: model.Allow}},
	}})
	b := body(t, kindPacket, set.Packets[0].Data)
	return set, b[identitySize+2 : identitySize+9], b[identitySize+10:]
}

func TestForgedPackets(t *testing.T) {
	set, pathRow, changeRow := forgeable(t)
	d := open(t, set)
	id := body(t, kindPacket, set.Packets[0].Data)[:identitySize]
	// Each list is well formed; only what it holds is wrong.
	packet := func(source byte, paths, changes [][]byte) []byte {
		b := append(slices.Clone(id), source, byte(len(paths))) //nolint:gosec // at most 2
		b = append(b, bytes.Join(paths, nil)...)
		b = append(b, byte(len(changes))) //nolint:gosec // at most 2
		return append(b, bytes.Join(changes, nil)...)
	}
	one, two := [][]byte{pathRow}, [][]byte{pathRow, pathRow}
	change, changes := [][]byte{changeRow}, [][]byte{changeRow, changeRow}
	with := func(row []byte, at int, v byte) [][]byte {
		row = slices.Clone(row)
		row[at] = v
		return [][]byte{row}
	}
	good := packet(0, one, change)
	read := func(data []byte) error {
		_, _, err := relisted(d, "s", data).Read(Packet{Source: "s", Data: data})
		return err
	}
	if err := read(seal(t, kindPacket, good)); err != nil {
		t.Fatalf("the unforged packet: %v", err)
	}

	bodies := map[string][]byte{
		"source outside":      packet(9, one, change),
		"another source":      packet(1, one, change),
		"fewer paths":         packet(0, nil, change),
		"more paths":          packet(0, two, change),
		"fewer changes":       packet(0, one, nil),
		"more changes":        packet(0, one, changes),
		"destination outside": packet(0, with(pathRow, 0, 40), change),
		"destination before":  packet(0, with(pathRow, 0, 1), change),
		"unknown protocol":    packet(0, with(pathRow, 1, 9), change),
		"result outside":      packet(0, with(pathRow, len(pathRow)-1, 1), change),
		"effect outside":      packet(0, one, with(changeRow, len(changeRow)-1, 1)),
		"trailing":            append(slices.Clone(good), 0),
		"short":               good[:len(good)-1],
	}
	for name, b := range bodies {
		if read(seal(t, kindPacket, b)) == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// padded puts a byte between the compressed body and a recomputed checksum.
func padded(data []byte) []byte {
	return appendCRC(append(slices.Clone(data[:len(data)-crcSize]), 0))
}

func TestDataAfterCompressedBody(t *testing.T) {
	set, _, _ := forgeable(t)
	d := open(t, set)
	data := padded(set.Packets[0].Data)
	if _, _, err := relisted(d, "s", data).Read(Packet{Source: "s", Data: data}); err == nil {
		t.Error("packet: no error")
	}
	if _, err := Open(Format, padded(set.Dictionary)); err == nil {
		t.Error("dictionary: no error")
	}
}

func TestForgedDictionaries(t *testing.T) {
	set, _, _ := forgeable(t)
	dictionary := body(t, kindDictionary, set.Dictionary)
	for name, b := range map[string][]byte{
		"trailing":  append(slices.Clone(dictionary), 0),
		"short":     dictionary[:len(dictionary)-1],
		"huge list": binary.AppendUvarint(nil, 1<<60),
	} {
		if _, err := Open(Format, seal(t, kindDictionary, b)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestStatedSizeIsNotAllocated(t *testing.T) {
	// A few bytes that claim the largest body.
	data := append([]byte{kindDictionary}, binary.AppendUvarint(nil, maxPlain)...)
	data = appendCRC(append(data, make([]byte, 64)...))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := Open(Format, data)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("no error")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
		t.Errorf("allocated %d bytes for %d", got, len(data))
	}
}

// The changes are checked although ReadPaths builds none. The packet is resealed
// and listed with its new checksum, so only decoding can find the damage.
func TestReadPathsChecksTheChanges(t *testing.T) {
	set := smallSet(t)
	source, data := set.Packets[0].Source, set.Packets[0].Data
	d := open(t, set)
	paths, changes, err := d.Read(set.Packets[0])
	if err != nil || len(changes) == 0 {
		t.Fatalf("%d changes, %v", len(changes), err)
	}
	only, err := d.ReadPaths(set.Packets[0])
	if err != nil || !reflect.DeepEqual(only, paths) {
		t.Fatalf("ReadPaths differs from Read: %v", err)
	}

	var in inflater
	body, err := in.open(kindPacket, data)
	if err != nil {
		t.Fatal(err)
	}
	body = slices.Clone(body)
	// The body ends in the effect number of the last change.
	for name, spoiled := range map[string][]byte{
		"effect outside the dictionary": append(slices.Clone(body[:len(body)-1]), 0x7f),
		"cut short":                     body[:len(body)-1],
		"data after the changes":        append(slices.Clone(body), 0),
	} {
		var c compressor
		sealed, err := c.seal(kindPacket, spoiled)
		if err != nil {
			t.Fatal(err)
		}
		d.sources[d.bySource[source]].sum = checksum(sealed)
		got, err := d.ReadPaths(Packet{Source: source, Data: sealed})
		if !errors.Is(err, ErrDamaged) || got != nil {
			t.Errorf("%s: %d paths, %v", name, len(got), err)
		}
	}
}
