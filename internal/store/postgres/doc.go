// Package postgres keeps the server's results in PostgreSQL 14 or later. Open
// applies the schema of db/migrations; the tables live in the first schema of
// the connection's search_path. The package logs nothing, and no error it
// returns carries the connection string or its password.
//
// An analysis is stored as one JSON document without its paths, one row per
// endpoint holding what a PathFilter asks about it, and one row per path keyed
// and ordered in canonical order, so a page of paths reads only its own rows.
//
// A read is one row, and its objects and problems are one body kept once per
// digest.
//
// String columns are bytea, so a string holding U+0000 or invalid UTF-8 is
// saved and asked for like any other; a key still has to fit an index entry
// (about 2,700 bytes). The JSON columns escape U+0000 and turn invalid UTF-8
// into U+FFFD.
//
// Order comes from IDs. Each save is one transaction under an advisory lock, so
// IDs never repeat and increase across servers that share a database. When two
// such servers save the same read of a key at once, only one row is added.
// CreatedAt comes from the saving server's clock (see store.AnalysisStore).
// Nothing is ever removed.
package postgres
