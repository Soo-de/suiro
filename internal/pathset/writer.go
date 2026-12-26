package pathset

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"

	"github.com/Soo-de/suiro/internal/model"
)

// Packet is the stored form of one source's paths and changes.
type Packet struct {
	Source model.EndpointKey
	Data   []byte
}

// Totals counts what one analysis's packets hold.
type Totals struct {
	Packets, Paths, Changes int
}

// Set is one analysis in packed form. Packets are in the order their sources
// were added.
type Set struct {
	Format     int
	Dictionary []byte
	Packets    []Packet
	Totals     Totals
}

// Writer packs one analysis, one source at a time. It keeps nothing of the
// slices it is given: each source's packet is complete when Add returns, and the
// writer holds the packets until Finish returns them all. It is not safe for
// concurrent use.
type Writer struct {
	identity                                      identity
	endpoints, classes, results, effects, sources table

	added    map[model.EndpointKey]bool
	packets  []Packet
	totals   Totals
	body     []byte
	entry    []byte
	pairs    []byte
	text     []byte
	compress compressor
	// err is set once the writer can take no more.
	err error
}

// NewWriter returns an empty writer for the analysis a, of which only
// Fingerprint and Base are read: they name a in every packet and in the
// dictionary, so that neither is read with another analysis's.
func NewWriter(a model.Analysis) *Writer {
	return &Writer{identity: identityOf(a), added: make(map[model.EndpointKey]bool)}
}

// table is one dictionary section: distinct encoded entries, numbered from 0
// in the order first seen.
type table struct {
	ids  map[string]uint64
	data []byte
}

func (t *table) add(entry []byte) uint64 {
	if id, ok := t.ids[string(entry)]; ok {
		return id
	}
	if t.ids == nil {
		t.ids = make(map[string]uint64)
	}
	id := uint64(len(t.ids))
	t.ids[string(entry)] = id
	t.data = append(t.data, entry...)
	return id
}

// Add packs the paths and changes of source; either may be empty. It refuses,
// leaving the writer as it was, a source added before, a path or change of
// another source, a list not in strict PathKey order and an address prefix that
// cannot be written.
func (w *Writer) Add(source model.EndpointKey, paths []model.Path, changes []model.Change) error {
	if w.err != nil {
		return w.err
	}
	if err := w.check(source, paths, changes); err != nil {
		return fmt.Errorf("pathset: source %q: %w", source, err)
	}

	sourceID := w.endpoint(source)
	b := append(w.body[:0], w.identity[:]...)
	b = binary.AppendUvarint(b, sourceID)

	b = binary.AppendUvarint(b, uint64(len(paths)))
	previous := int64(0)
	for i := range paths {
		p := &paths[i]
		b, previous = w.appendKey(b, p.Key, previous)
		b = binary.AppendUvarint(b, w.result(p))
	}

	b = binary.AppendUvarint(b, uint64(len(changes)))
	previous = 0
	for i := range changes {
		c := &changes[i]
		b, previous = w.appendKey(b, c.Key, previous)
		b = binary.AppendUvarint(b, w.effect(c))
	}
	w.body = b

	data, err := w.compress.seal(kindPacket, b)
	if err != nil {
		// The dictionary already holds this source's values.
		w.err = err
		return err
	}
	w.added[source] = true
	w.packets = append(w.packets, Packet{Source: source, Data: data})

	row := binary.AppendUvarint(w.entry[:0], sourceID)
	row = binary.AppendUvarint(row, uint64(len(paths)))
	row = binary.AppendUvarint(row, uint64(len(changes)))
	w.entry = binary.LittleEndian.AppendUint32(row, checksum(data))
	w.sources.add(w.entry)
	w.totals.Packets++
	w.totals.Paths += len(paths)
	w.totals.Changes += len(changes)
	return nil
}

// Finish returns the packed analysis. The writer takes nothing afterwards.
func (w *Writer) Finish() (Set, error) {
	if w.err != nil {
		return Set{}, w.err
	}
	body := append([]byte(nil), w.identity[:]...)
	for _, t := range []*table{&w.endpoints, &w.classes, &w.results, &w.effects, &w.sources} {
		body = binary.AppendUvarint(body, uint64(len(t.ids)))
		body = append(body, t.data...)
		*t = table{}
	}
	dictionary, err := w.compress.seal(kindDictionary, body)
	if err != nil {
		w.err = err
		return Set{}, err
	}
	set := Set{Format: Format, Dictionary: dictionary, Packets: w.packets, Totals: w.totals}
	w.err = errors.New("pathset: writer is finished")
	w.packets, w.body, w.added = nil, nil, nil
	return set, nil
}

// check reports why source's lists cannot be packed, before anything changes.
func (w *Writer) check(source model.EndpointKey, paths []model.Path, changes []model.Change) error {
	if w.added[source] {
		return errors.New("added twice")
	}
	for i := range paths {
		switch k := paths[i].Key; {
		case k.Source != source:
			return fmt.Errorf("path %s is of another source", k)
		case i > 0 && comparePathKey(paths[i-1].Key, k) >= 0:
			return fmt.Errorf("path %s is not in PathKey order", k)
		}
	}
	for i := range changes {
		c := &changes[i]
		switch {
		case c.Key.Source != source:
			return fmt.Errorf("change %s is of another source", c.Key)
		case i > 0 && comparePathKey(changes[i-1].Key, c.Key) >= 0:
			return fmt.Errorf("change %s is not in PathKey order", c.Key)
		}
		for _, pairs := range pairLists(c) {
			for j := range *pairs {
				p := &(*pairs)[j]
				if err := errors.Join(checkPrefixes(p.Source.Addresses), checkPrefixes(p.Destination.Addresses)); err != nil {
					return fmt.Errorf("change %s: %w", c.Key, err)
				}
			}
		}
	}
	return nil
}

// checkPrefixes refuses the invalid prefixes whose text does not read back.
// The zero Prefix does.
func checkPrefixes(prefixes []netip.Prefix) error {
	for _, p := range prefixes {
		if !p.IsValid() && p != (netip.Prefix{}) {
			return fmt.Errorf("invalid address prefix of %s", p.Addr())
		}
	}
	return nil
}

// comparePathKey is PathKey order.
func comparePathKey(a, b model.PathKey) int {
	return cmp.Or(
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(a.Destination, b.Destination),
		cmp.Compare(a.Ports.Protocol, b.Ports.Protocol),
		cmp.Compare(a.Ports.From, b.Ports.From),
	)
}

// pairLists is the one order of a change's class pair lists in the bytes.
func pairLists(c *model.Change) [5]*[]model.ClassPair {
	return [...]*[]model.ClassPair{&c.Opened, &c.Closed, &c.PossiblyOpened, &c.PossiblyClosed, &c.Undetermined}
}

// appendKey writes a row's destination, as the difference from the previous
// row's number, and its ports.
func (w *Writer) appendKey(b []byte, k model.PathKey, previous int64) ([]byte, int64) {
	id := int64(w.endpoint(k.Destination)) //nolint:gosec // a count of entries held in memory
	return appendPorts(binary.AppendVarint(b, id-previous), k.Ports), id
}

func (w *Writer) endpoint(k model.EndpointKey) uint64 {
	w.entry = appendString(w.entry[:0], k)
	return w.endpoints.add(w.entry)
}

func (w *Writer) result(p *model.Path) uint64 {
	b := appendString(w.entry[:0], p.Verdict)
	b = appendStrings(b, p.Reasons)
	b = appendBool(b, p.SameNode)
	w.entry = appendString(b, p.Outcomes)
	return w.results.add(w.entry)
}

// class returns the number of c. Its Addresses are written as their count plus
// one, 0 standing for nil, which JSON tells apart from empty.
func (w *Writer) class(c *model.PlacementClass) uint64 {
	b := appendString(w.entry[:0], c.Name)
	b = appendString(b, c.NodeGroup)
	b = appendString(b, c.Subnet)
	b = appendStrings(b, c.SecurityGroups)
	if c.Addresses == nil {
		b = append(b, 0)
	} else {
		b = binary.AppendUvarint(b, uint64(len(c.Addresses))+1)
		for _, p := range c.Addresses {
			w.text, _ = p.AppendText(w.text[:0]) // never fails
			b = append(binary.AppendUvarint(b, uint64(len(w.text))), w.text...)
		}
	}
	w.entry = appendBool(b, c.PublicAddress)
	return w.classes.add(w.entry)
}

func (w *Writer) effect(c *model.Change) uint64 {
	b := appendString(w.pairs[:0], c.Before)
	b = appendString(b, c.After)
	for _, pairs := range pairLists(c) {
		b = binary.AppendUvarint(b, uint64(len(*pairs)))
		for i := range *pairs {
			p := &(*pairs)[i]
			b = binary.AppendUvarint(b, w.class(&p.Source))
			b = binary.AppendUvarint(b, w.class(&p.Destination))
			b = appendBool(b, p.SameNode)
		}
	}
	w.pairs = b
	return w.effects.add(b)
}
