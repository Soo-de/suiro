package pathset

import (
	"fmt"
	"hash/crc32"
	"net/netip"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// Dictionary is an opened dictionary. It is immutable and safe for concurrent
// use. What it hands out shares memory with it and between rows (reasons, class
// pair lists, addresses), so callers must not modify any of it.
type Dictionary struct {
	identity  identity
	endpoints []model.EndpointKey
	classes   []model.PlacementClass
	results   []result
	effects   []effect
	sources   []sourceRows
	bySource  map[model.EndpointKey]int
	totals    Totals
}

// result is what a path says beside its key.
type result struct {
	verdict  model.Verdict
	reasons  []model.ReasonCode
	sameNode bool
	outcomes string
}

// effect is what a change says beside its key, its class pairs by number: most
// effects are never read, and the pairs themselves are far larger.
type effect struct {
	before, after model.Verdict
	pairs         [5][]pairRef
}

type pairRef struct {
	source, destination uint32
	sameNode            bool
}

// sourceRows is what the dictionary lists of one packet.
type sourceRows struct {
	source         model.EndpointKey
	paths, changes int
	sum            uint32
}

// Open decodes a dictionary of the given format. It errors with
// ErrUnknownFormat for a format other than Format, and on any damage.
func Open(format int, dictionary []byte) (*Dictionary, error) {
	if format != Format {
		return nil, fmt.Errorf("%w %d", ErrUnknownFormat, format)
	}
	var in inflater
	body, err := in.open(kindDictionary, dictionary)
	if err != nil {
		return nil, err
	}
	d := &Dictionary{}
	r := &decoder{b: body}
	d.identity = r.identity()
	d.endpoints = list(r, 1, func() model.EndpointKey { return model.EndpointKey(r.string()) })
	d.classes = list(r, 6, func() model.PlacementClass { return decodeClass(r) })
	d.results = list(r, 4, func() result {
		return result{
			verdict:  model.Verdict(r.word()),
			reasons:  list(r, 1, func() model.ReasonCode { return model.ReasonCode(r.word()) }),
			sameNode: r.bool(),
			outcomes: r.string(),
		}
	})
	d.effects = list(r, 7, func() effect { return decodeEffect(r, len(d.classes)) })
	d.sources = list(r, 7, func() sourceRows { return d.decodeSource(r) })
	if r.err == nil && len(r.b) != 0 {
		r.fail("data after the dictionary")
	}
	if r.err != nil {
		return nil, r.err
	}

	d.bySource = make(map[model.EndpointKey]int, len(d.sources))
	for i, s := range d.sources {
		if _, twice := d.bySource[s.source]; twice {
			return nil, damaged("source %q listed twice", s.source)
		}
		d.bySource[s.source] = i
		d.totals.Packets++
		d.totals.Paths += s.paths
		d.totals.Changes += s.changes
	}
	return d, nil
}

func decodeClass(r *decoder) model.PlacementClass {
	c := model.PlacementClass{Name: r.word(), NodeGroup: r.word(), Subnet: r.word()}
	c.SecurityGroups = list(r, 1, r.word)
	n := r.uvarint()
	if n > uint64(len(r.b))+1 {
		r.fail("count past the end")
		n = 0
	}
	if n > 0 {
		c.Addresses = make([]netip.Prefix, n-1)
		for i := range c.Addresses {
			if err := c.Addresses[i].UnmarshalText([]byte(r.string())); err != nil {
				r.fail("bad address prefix")
			}
		}
	}
	c.PublicAddress = r.bool()
	return c
}

func decodeEffect(r *decoder, classes int) effect {
	e := effect{before: model.Verdict(r.word()), after: model.Verdict(r.word())}
	for i := range e.pairs {
		e.pairs[i] = list(r, 3, func() pairRef {
			return pairRef{
				source:      uint32(r.number(classes)), //nolint:gosec // below the class count, which maxPlain bounds
				destination: uint32(r.number(classes)), //nolint:gosec // as above
				sameNode:    r.bool(),
			}
		})
	}
	return e
}

func (d *Dictionary) decodeSource(r *decoder) sourceRows {
	i := r.number(len(d.endpoints))
	paths, changes := r.uvarint(), r.uvarint()
	sum := r.uint32()
	// A packet body holds at most maxPlain rows, which also keeps Totals from
	// overflowing.
	if paths > maxPlain || changes > maxPlain {
		r.fail("row count out of range")
	}
	if r.err != nil {
		return sourceRows{}
	}
	return sourceRows{d.endpoints[i], int(paths), int(changes), sum} //nolint:gosec // at most maxPlain
}

// Totals counts the packets, paths and changes of the whole analysis.
func (d *Dictionary) Totals() Totals { return d.totals }

// Sources lists the sources that have a packet, in the order they were added.
func (d *Dictionary) Sources() []model.EndpointKey {
	out := make([]model.EndpointKey, len(d.sources))
	for i, s := range d.sources {
		out[i] = s.source
	}
	return out
}

// Read decodes the packet of p.Source, which needs no other packet. Both lists
// are nil when empty. It errors, returning no rows, when the packet is damaged,
// is not the one this dictionary lists for p.Source.
func (d *Dictionary) Read(p Packet) ([]model.Path, []model.Change, error) {
	var r reader
	if err := r.read(d, p); err != nil {
		return nil, nil, err
	}
	return nilIfEmpty(r.paths), nilIfEmpty(r.changes), nil
}

// ReadPaths is Read without the changes, for a caller that needs none of their
// class pairs, which cost the most to build. It checks the packet, its changes
// included, and errors exactly as Read does.
func (d *Dictionary) ReadPaths(p Packet) ([]model.Path, error) {
	r := reader{pathsOnly: true}
	if err := r.read(d, p); err != nil {
		return nil, err
	}
	return nilIfEmpty(r.paths), nil
}

// Walk calls fn for every source in the order of Sources, whatever the order of
// packets. packets must be exactly the analysis's: a missing, repeated or extra
// one errors before fn is first called, a damaged one when it is reached. The
// slices and everything in them are valid only until fn returns. An error of fn
// ends the walk and is returned.
func (d *Dictionary) Walk(packets []Packet, fn func(model.EndpointKey, []model.Path, []model.Change) error) error {
	order, err := d.arrange(packets)
	if err != nil {
		return err
	}
	var r reader
	for _, p := range order {
		if err := r.read(d, *p); err != nil {
			return err
		}
		if err := fn(p.Source, nilIfEmpty(r.paths), nilIfEmpty(r.changes)); err != nil {
			return err
		}
	}
	return nil
}

// Verify errors unless packets are exactly the analysis's, each with the bytes
// the dictionary lists. It decodes no rows, so it costs one checksum per packet.
func (d *Dictionary) Verify(packets []Packet) error {
	order, err := d.arrange(packets)
	if err != nil {
		return err
	}
	for i, p := range order {
		data := p.Data
		if len(data) < 1+crcSize || data[0] != kindPacket || checksum(data) != d.sources[i].sum ||
			crc32.Checksum(data[:len(data)-crcSize], castagnoli) != d.sources[i].sum {
			return damaged("packet of %q is not the one the dictionary lists", p.Source)
		}
	}
	return nil
}

// arrange puts packets in the order of Sources. It errors unless they are
// exactly the analysis's.
func (d *Dictionary) arrange(packets []Packet) ([]*Packet, error) {
	if len(packets) != len(d.sources) {
		return nil, damaged("%d packets, want %d", len(packets), len(d.sources))
	}
	order := make([]*Packet, len(d.sources))
	for i := range packets {
		at, ok := d.bySource[packets[i].Source]
		if !ok || order[at] != nil {
			return nil, damaged("unexpected or repeated packet of %q", packets[i].Source)
		}
		order[at] = &packets[i]
	}
	return order, nil
}

func nilIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}

// reader holds the buffers of decoding one packet after another.
type reader struct {
	// pathsOnly leaves changes unbuilt; they are decoded all the same.
	pathsOnly bool
	in        inflater
	paths   []model.Path
	changes []model.Change
	// pairs backs the class pair lists, built once per effect and packet: rows
	// that share an effect share them, so a packet never expands to more pairs
	// than its dictionary holds.
	pairs []model.ClassPair
	built map[int][5][]model.ClassPair
}

func (r *reader) read(d *Dictionary, p Packet) error {
	if err := r.decode(d, p); err != nil {
		return fmt.Errorf("packet of %q: %w", p.Source, err)
	}
	return nil
}

func (r *reader) decode(d *Dictionary, p Packet) error {
	at, ok := d.bySource[p.Source]
	if !ok {
		return damaged("the dictionary lists no such source")
	}
	want := d.sources[at]
	body, err := r.in.open(kindPacket, p.Data)
	if err != nil {
		return err
	}
	b := &decoder{b: body}
	switch id := b.identity(); {
	case b.err != nil:
		return b.err
	case id != d.identity:
		return damaged("packet of another analysis")
	}
	if checksum(p.Data) != want.sum {
		return damaged("not the packet the dictionary lists")
	}
	r.paths, r.changes, r.pairs = r.paths[:0], r.changes[:0], r.pairs[:0]
	clear(r.built)

	if i := b.number(len(d.endpoints)); b.err == nil && d.endpoints[i] != p.Source {
		return damaged("holds source %q", d.endpoints[i])
	}

	// A row is at least 5 bytes.
	n := b.count(5)
	if b.err == nil && n != want.paths {
		return damaged("%d paths, want %d", n, want.paths)
	}
	r.paths = slices.Grow(r.paths, n)
	destination := int64(0)
	for range n {
		var key model.PathKey
		key, destination = d.decodeKey(b, p.Source, destination)
		i := b.number(len(d.results))
		if b.err != nil {
			return b.err
		}
		v := &d.results[i]
		r.paths = append(r.paths, model.Path{
			Key: key, Verdict: v.verdict, Reasons: v.reasons, SameNode: v.sameNode, Outcomes: v.outcomes,
		})
	}

	n = b.count(5)
	if b.err == nil && n != want.changes {
		return damaged("%d changes, want %d", n, want.changes)
	}
	if !r.pathsOnly {
		r.changes = slices.Grow(r.changes, n)
	}
	destination = 0
	for range n {
		var key model.PathKey
		key, destination = d.decodeKey(b, p.Source, destination)
		i := b.number(len(d.effects))
		if b.err != nil {
			return b.err
		}
		if r.pathsOnly {
			continue
		}
		lists := r.build(d, i)
		r.changes = append(r.changes, model.Change{
			Key: key, Before: d.effects[i].before, After: d.effects[i].after,
			Opened: lists[0], Closed: lists[1], PossiblyOpened: lists[2], PossiblyClosed: lists[3], Undetermined: lists[4],
		})
	}
	if b.err == nil && len(b.b) != 0 {
		b.fail("data after the packet")
	}
	return b.err
}

func (d *Dictionary) decodeKey(b *decoder, source model.EndpointKey, previous int64) (model.PathKey, int64) {
	delta := b.varint()
	// previous is in the table, so neither bound overflows.
	if delta < -previous || delta >= int64(len(d.endpoints))-previous {
		b.fail("number outside the dictionary")
		return model.PathKey{}, 0
	}
	next := previous + delta
	return model.PathKey{Source: source, Destination: d.endpoints[next], Ports: b.ports()}, next
}

// build returns the class pair lists of effect i.
func (r *reader) build(d *Dictionary, i int) [5][]model.ClassPair {
	if lists, ok := r.built[i]; ok {
		return lists
	}
	var lists [5][]model.ClassPair
	for l, refs := range d.effects[i].pairs {
		if len(refs) == 0 {
			continue
		}
		// Growing leaves earlier lists on the old array, still intact.
		r.pairs = slices.Grow(r.pairs, len(refs))
		from := len(r.pairs)
		for _, ref := range refs {
			r.pairs = append(r.pairs, model.ClassPair{
				Source:      d.classes[ref.source],
				Destination: d.classes[ref.destination],
				SameNode:    ref.sameNode,
			})
		}
		lists[l] = r.pairs[from:len(r.pairs):len(r.pairs)]
	}
	if r.built == nil {
		r.built = make(map[int][5][]model.ClassPair)
	}
	r.built[i] = lists
	return lists
}
