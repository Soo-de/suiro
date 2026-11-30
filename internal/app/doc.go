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
package app
