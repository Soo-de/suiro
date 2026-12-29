// Package collector is what every collector shares: a Service that implements
// rpc.Collector over a Reader, and the assembly of a complete read's snapshot.
// What is particular to a kind of source (how to read it, what an error means,
// which sources wait together) is given to it in Config.
//
// # Service
//
// A Service keeps the watch list in memory only, with at most one read per
// source and Workers reads at once. A new or changed source is read at once,
// every source on Refresh and PollInterval after each attempt ends. A poll
// whose revision matches the stored read stops after resolving; a source
// without revisions is read every time. Triggers that meet a queued or running
// read merge into it. A failure may pause every source of the same group: no
// Resolve or ReadAt starts for the group before the pause ends, and a ReadAt
// already running is left to finish. Earlier complete reads stay published in
// every error state, and nothing is logged.
//
// A source with a complete read reports an error only on the third failed
// read in a row, with that read's error; until then its status does not
// change. A published read, or a poll that finds the stored read current,
// starts the count again. A source with no complete read reports its first
// failure. The count is kept in memory with the watched definition, so a
// changed definition or a restart starts without it.
package collector
