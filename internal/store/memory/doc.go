// Package memory is an in-process store.AnalysisStore and store.ReadStore
// for the server's bundle and live modes and for tests. Nothing survives a
// restart, and until then every read and body is kept: there is no
// retention. Values returned share no memory with the store or with the
// saved value, and a Store is safe for concurrent use.
//
// Every method returns an error wrapping ctx.Err when the context is done,
// and store.ErrNotFound is wrapped only for a record that does not exist.
package memory
