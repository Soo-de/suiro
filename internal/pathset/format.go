package pathset

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"

	"github.com/Soo-de/suiro/internal/model"
)

// Format is the number of the byte layout this package writes and reads. It is
// not part of the bytes: the caller stores it beside them.
const Format = 1

// ErrUnknownFormat is returned for bytes of a format this build cannot read.
var ErrUnknownFormat = errors.New("pathset: unknown format")

// ErrDamaged is wrapped by every error about bytes that are not what was
// written, a packet of another analysis included.
var ErrDamaged = errors.New("pathset: damaged data")

func damaged(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrDamaged}, args...)...)
}

// A dictionary is stored as
//
//	'D' | plain length (uvarint) | DEFLATE(body) | CRC-32C
//
// and a packet the same way with 'P'. Each CRC is little-endian and covers every
// byte before it; the dictionary repeats that of each of its packets. Both
// bodies start with the identity of their analysis.
const (
	kindDictionary byte = 'D'
	kindPacket     byte = 'P'

	crcSize      = 4
	identitySize = 8

	// maxPlain bounds one decompressed body.
	maxPlain = 1 << 28
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// identity names the analysis that bytes belong to. The fingerprint fixes its
// endpoints and paths; within one store the base fixes its changes.
type identity [identitySize]byte

func identityOf(a model.Analysis) identity {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%d", a.Fingerprint, a.Base))
	return identity(sum[:identitySize])
}

// compressor seals bodies, reusing the DEFLATE state between them.
type compressor struct {
	out bytes.Buffer
	w   *flate.Writer
}

// seal returns the envelope of body.
func (c *compressor) seal(kind byte, body []byte) ([]byte, error) {
	if len(body) > maxPlain {
		return nil, fmt.Errorf("pathset: body of %d bytes exceeds the limit of %d", len(body), maxPlain)
	}
	c.out.Reset()
	c.out.WriteByte(kind)
	c.out.Write(binary.AppendUvarint(nil, uint64(len(body))))
	if c.w == nil {
		w, err := flate.NewWriter(&c.out, flate.DefaultCompression)
		if err != nil {
			return nil, err
		}
		c.w = w
	} else {
		c.w.Reset(&c.out)
	}
	if _, err := c.w.Write(body); err != nil {
		return nil, err
	}
	if err := c.w.Close(); err != nil {
		return nil, err
	}
	sealed := make([]byte, c.out.Len(), c.out.Len()+crcSize)
	copy(sealed, c.out.Bytes())
	return appendCRC(sealed), nil
}

func appendCRC(b []byte) []byte {
	return binary.LittleEndian.AppendUint32(b, crc32.Checksum(b, castagnoli))
}

// inflater opens envelopes, reusing its buffers between them.
type inflater struct {
	in   bytes.Reader
	r    io.ReadCloser
	body bytes.Buffer
}

// checksum is the CRC that sealed data ends with.
func checksum(data []byte) uint32 {
	return binary.LittleEndian.Uint32(data[len(data)-crcSize:])
}

// unseal checks that data is an envelope of this kind with the checksum it ends
// with, and returns what lies between kind and checksum, still compressed.
func unseal(kind byte, data []byte) ([]byte, error) {
	if len(data) < 1+crcSize || data[0] != kind {
		return nil, damaged("not a %c blob", kind)
	}
	end := len(data) - crcSize
	if crc32.Checksum(data[:end], castagnoli) != checksum(data) {
		return nil, damaged("checksum mismatch")
	}
	return data[1:end], nil
}

// open checks the envelope of data and returns its body, which is valid until
// the next call.
func (f *inflater) open(kind byte, data []byte) ([]byte, error) {
	data, err := unseal(kind, data)
	if err != nil {
		return nil, err
	}
	size, n := binary.Uvarint(data)
	if n <= 0 || size > maxPlain {
		return nil, damaged("bad body length")
	}
	f.in.Reset(data[n:])
	if f.r == nil {
		f.r = flate.NewReader(&f.in)
	} else if err := f.r.(flate.Resetter).Reset(&f.in, nil); err != nil {
		return nil, err
	}
	// The buffer grows with what is really there, not with the stated length.
	f.body.Reset()
	read, err := f.body.ReadFrom(io.LimitReader(f.r, int64(size)+1))
	switch {
	case err != nil:
		return nil, damaged("decompression: %v", err)
	case uint64(read) != size: //nolint:gosec // a length is not negative
		return nil, damaged("body length does not match")
	case f.in.Len() != 0:
		return nil, damaged("data after the compressed body")
	}
	return f.body.Bytes(), nil
}

func appendString[S ~string](b []byte, s S) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func appendStrings[S ~string](b []byte, list []S) []byte {
	b = binary.AppendUvarint(b, uint64(len(list)))
	for _, s := range list {
		b = appendString(b, s)
	}
	return b
}

func appendBool(b []byte, v bool) []byte {
	if v {
		return append(b, 1)
	}
	return append(b, 0)
}

// Protocols have a one-byte code; any other value is spelled out after 0.
const (
	codeOther byte = iota
	codeTCP
	codeUDP
)

func appendPorts(b []byte, r model.PortRange) []byte {
	switch r.Protocol {
	case model.ProtocolTCP:
		b = append(b, codeTCP)
	case model.ProtocolUDP:
		b = append(b, codeUDP)
	default:
		b = appendString(append(b, codeOther), r.Protocol)
	}
	b = binary.AppendUvarint(b, uint64(r.From))
	return binary.AppendUvarint(b, uint64(r.To))
}

// decoder reads a body. Its first failure sticks: every later read returns zero,
// so callers check err once, after a group of reads.
type decoder struct {
	b   []byte
	err error
	// words holds one copy of each string that word has read.
	words map[string]string
}

func (d *decoder) fail(what string) {
	if d.err == nil {
		d.err = damaged("%s", what)
	}
	d.b = nil
}

func (d *decoder) uvarint() uint64 {
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		d.fail("bad integer")
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *decoder) varint() int64 {
	v, n := binary.Varint(d.b)
	if n <= 0 {
		d.fail("bad integer")
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *decoder) byte() byte {
	if len(d.b) == 0 {
		d.fail("unexpected end")
		return 0
	}
	v := d.b[0]
	d.b = d.b[1:]
	return v
}

func (d *decoder) identity() identity {
	var id identity
	if len(d.b) < len(id) {
		d.fail("unexpected end")
		return id
	}
	d.b = d.b[copy(id[:], d.b):]
	return id
}

func (d *decoder) uint32() uint32 {
	if len(d.b) < 4 {
		d.fail("unexpected end")
		return 0
	}
	v := binary.LittleEndian.Uint32(d.b)
	d.b = d.b[4:]
	return v
}

func (d *decoder) bool() bool {
	v := d.byte()
	if v > 1 {
		d.fail("bad boolean")
	}
	return v == 1
}

func (d *decoder) string() string {
	n := d.uvarint()
	if n > uint64(len(d.b)) {
		d.fail("string past the end")
		return ""
	}
	s := string(d.b[:n])
	d.b = d.b[n:]
	return s
}

// word is string for values that many entries repeat.
func (d *decoder) word() string {
	n := d.uvarint()
	if n > uint64(len(d.b)) {
		d.fail("string past the end")
		return ""
	}
	raw := d.b[:n]
	d.b = d.b[n:]
	s, ok := d.words[string(raw)]
	if !ok {
		if d.words == nil {
			d.words = make(map[string]string)
		}
		s = string(raw)
		d.words[s] = s
	}
	return s
}

// count reads the length of a list whose entries take at least size bytes
// each, so that no list is allocated beyond what the body can hold.
func (d *decoder) count(size int) int {
	n := d.uvarint()
	if n > uint64(len(d.b)/size) { //nolint:gosec // both are positive
		d.fail("count past the end")
		return 0
	}
	return int(n) //nolint:gosec // at most the body length
}

// number reads a reference into a table of n entries.
func (d *decoder) number(n int) int {
	v := d.uvarint()
	if v >= uint64(n) { //nolint:gosec // n is a length
		d.fail("number outside the dictionary")
		return 0
	}
	return int(v) //nolint:gosec // below n
}

func (d *decoder) port() uint16 {
	v := d.uvarint()
	if v > math.MaxUint16 {
		d.fail("port out of range")
		return 0
	}
	return uint16(v)
}

func (d *decoder) ports() model.PortRange {
	var r model.PortRange
	switch d.byte() {
	case codeTCP:
		r.Protocol = model.ProtocolTCP
	case codeUDP:
		r.Protocol = model.ProtocolUDP
	case codeOther:
		r.Protocol = model.Protocol(d.string())
	default:
		d.fail("bad protocol")
	}
	r.From = d.port()
	r.To = d.port()
	return r
}

// list reads a counted list; it is nil when empty.
func list[T any](d *decoder, size int, read func() T) []T {
	n := d.count(size)
	if n == 0 {
		return nil
	}
	out := make([]T, 0, n)
	for range n {
		out = append(out, read())
	}
	return out
}
