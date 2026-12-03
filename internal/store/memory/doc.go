// Package memory is an in-process store.AnalysisStore for bundle mode and
// tests. Nothing survives a restart. Reads return copies that share no
// memory with the store or with the saved value, and a Store is safe for
// concurrent use.
//
// Every method returns an error wrapping ctx.Err when the context is done,
// and store.ErrNotFound is wrapped only for a record that does not exist.
package memory
