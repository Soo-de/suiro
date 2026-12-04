// Package app wires each program from its config and runs it until the context
// is canceled. Mains only load config and call one Run function, so the
// all-in-one mode and end-to-end tests start the same code the services run.
// The CLI's main only calls RunCLI.
//
// The CLI's local mode (suiro analyze --bundle) analyzes a bundle file in
// process; it is a test and output tool, and asking the server is the real
// path. It knows no cluster profile, rule set or before side and ignores those
// the bundle carries: a NetworkPolicy step that would block is undetermined
// (model.ReasonPolicyEnforcementUnknown), so no path is denied, no forbidden
// or hygiene rule is checked and every finding is new. Sources of kind aws are
// not read.
//
// The server's bundle mode (SUIRO_BUNDLE_DIR) analyzes every *.json bundle
// file of one directory at startup and serves the API from the results; one
// bad file stops the start. Each file is its own environment, named after the
// file without .json. The bundle's cluster profile and rule set are kept and
// its before side is dropped, so every finding is new. Nothing is persisted:
// the analyses live in memory.
//
// The renderer program serves rpc.Renderer over plaintext gRPC, plus the
// standard health service, on SUIRO_GRPC_ADDR. On shutdown it lets running
// renders finish for up to shutdownTimeout, then cancels them and returns nil.
package app
