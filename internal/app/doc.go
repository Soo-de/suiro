// Package app wires each program from its config and runs it until the context
// is canceled. Mains only load config and call one Run function, so the
// all-in-one mode and end-to-end tests start the same code the services run.
// The CLI's main only calls render.WorkerMain, for the renders of a folder,
// and RunCLI.
//
// The CLI's local mode (suiro analyze) is a test and output tool; asking the
// server is the real path. It analyzes in process either a bundle file
// (--bundle) or a folder (--dir): the applications that a registrations file
// lists for one environment, read from the folder by gitcollector.Folder,
// rendered in process and put together by inputs.Assemble. The applications
// must be on one repository. Sources of kind aws are not read, nor, with
// --dir, the cluster source. Local mode knows no rule set or before side and
// ignores those a bundle carries, so no forbidden or hygiene rule is checked
// and every finding is new. It knows a cluster profile only from --profile,
// which replaces any a bundle carries; without one a NetworkPolicy step that
// would block is undetermined (model.ReasonPolicyEnforcementUnknown), so no
// path is denied.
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
//
// The git-collector program serves rpc.Collector (gitcollector.Service) over
// plaintext gRPC, plus health, on SUIRO_GRPC_ADDR. It signs with the key file
// SUIRO_GITHUB_APP_KEY_FILE names, read once at start, and renders through
// SUIRO_RENDERER_ADDR. On shutdown it stops taking calls and closes the
// Service, which ends the active Watch (UNAVAILABLE) and cancels reads. Other
// calls get up to shutdownTimeout and are then cut off. It returns nil.
package app
