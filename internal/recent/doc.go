// Package recent shares a run among the callers that ask for one key while it
// runs (Runs) and keeps the values used last (Cache). It knows nothing about
// what the values are; a value is handed to every caller as it is, so nobody
// may write to it once it is built.
package recent
