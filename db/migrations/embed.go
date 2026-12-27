// Package migrations holds the server's PostgreSQL schema changes, applied by
// internal/store/postgres in version order. A file is NNNN_<what>.sql, versions
// start at 0001 with no gaps, a merged file never changes (a change is a new
// file), and the pending files run in one transaction.
//
// From v0.2.0 on no file deletes stored results. A column added later is NULL in
// older rows, which means not in this record, never zero.
package migrations

import "embed"

// FS holds the migration files.
//
//go:embed *.sql
var FS embed.FS
