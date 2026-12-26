// Package packed answers store.AnalysisStore.Paths from the packed form of an
// analysis (see package pathset), so that every store pages and filters alike:
// an opened dictionary with what a filter asks about each end, the filter and
// the page loop. It keeps no packets and does no I/O; the store hands in the
// packets it is asked for.
package packed
