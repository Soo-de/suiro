// Package postgres keeps the server's results in PostgreSQL 14 or later. Open
// applies the schema of db/migrations; the tables live in the first schema of
// the connection's search_path. The package logs nothing, and no error it
// returns carries the connection string or its password.
//
// An analysis is stored as one JSON document without its paths and changes, the
// dictionary that packs them and one compressed packet per source endpoint (see
// package pathset), all written in one transaction. A page of paths reads only
// the packets of sources that can match, and the dictionaries opened last are
// kept in memory.
//
// Each save also writes a short record to analysis_records, the counts a list
// shows, so that listing opens no document.
//
// A save that carries a model.Transition also writes, in the same transaction,
// an event for a baseline status other than the previous one and an event with
// the endpoints added and the verdicts that changed, packed one row per source.
// When they could not be compared, that event holds neither, and its list of
// added endpoints is NULL rather than empty. The record names the baseline that
// was in force, so earlier verdicts can be walked back to without the maps.
// SaveSourceStates adds an event for every source whose state changed, comparing
// with its last event, so it keeps no table of current states.
//
// A read is one row, and its objects and problems are one body kept once per
// digest.
//
// String columns are bytea, so a string holding U+0000 or invalid UTF-8 is
// saved and asked for like any other, except that SaveAnalysis refuses an
// endpoint key that is not valid UTF-8; a key still has to fit an index entry
// (about 2,700 bytes). The JSON columns escape U+0000 and turn invalid UTF-8
// into U+FFFD.
//
// Order comes from IDs. Each save is one transaction under an advisory lock, so
// IDs never repeat and increase across servers that share a database. When two
// such servers save the same read of a key at once, only one row is added.
// CreatedAt comes from the saving server's clock (see store.AnalysisStore).
// No save or load removes anything; only DeleteExpired and migrations do.
package postgres
