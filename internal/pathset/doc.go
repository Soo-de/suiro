// Package pathset is the compact form of an analysis's paths and changes, made
// for memory and database alike. One packet per source endpoint holds that
// source's paths, in PathKey order, and its changes; one dictionary per
// analysis holds what repeats (endpoint keys, path results, placement classes,
// change effects) and the list of packets with their row counts and checksums. A Writer takes
// one source at a time. Reading needs the dictionary and only the packets
// wanted, and gives back exactly what was written. Pack and Unpack do the
// same for the whole lists of an analysis.
//
// Accidental damage is an error, never a shorter or different result: both kinds
// of bytes carry a checksum, the dictionary lists the checksum of each of its
// packets, a packet is checked whole before any of it is returned, and Walk
// requires every packet listed. Both also name their analysis, so that packets
// are never read with the dictionary of another. Bytes crafted on purpose are another matter:
// they can say anything, and what they cost to read is bounded only by the
// limit of 256 MiB on a decompressed body, which may expand to many times that
// in memory. The format has a number (Format), stored by the caller beside the
// bytes.
//
// The package only encodes: it computes no verdicts and does no I/O. Reading does
// not check model invariants; Validate does, for an analysis with its packed
// rows, and ValidateBefore adds what a result to compare with must meet.
package pathset
