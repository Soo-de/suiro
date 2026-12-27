// Package packed is what every store does with the packed form of an analysis
// (see package pathset), so that all of them save, page and filter alike: the
// check of endpoint keys before a save and, for Paths, an opened dictionary with
// what a filter asks about each end, the filter and the page loop. It keeps no
// packets and does no I/O; the store hands in the packets it is asked for.
package packed
