// Package app wires each program from its config and runs it until the context
// is canceled. Mains only load config and call one Run function, so the
// all-in-one mode and end-to-end tests start the same code the services run.
// The CLI's main calls render.WorkerMain, for the renders of a folder, then
// RunCLI with config.LoadCLI's settings.
//
// The CLI's local mode (suiro analyze) is a test and output tool; asking the
// server is the real path. It analyzes in process either a bundle file
// (--bundle) or a folder (--dir): the applications that a registrations
// folder lists for one environment, read from the folder by
// gitcollector.Folder, rendered in process and put together by
// inputs.Assemble. Every file of the registrations folder must load and be in
// force, and the applications must be on one repository. Sources of kind aws are not read, nor, with
// --dir, the cluster source. Local mode knows no rule set or before side and
// ignores those a bundle carries, so no forbidden or hygiene rule is checked
// and every finding is new. It knows a cluster profile only from --profile,
// which replaces any a bundle carries, and with --dir from the environment's
// registration, which is used instead of --profile; without one a
// NetworkPolicy step that would block is undetermined
// (model.ReasonPolicyEnforcementUnknown), so no path is denied.
//
// The CLI's server commands (environments, summary, paths, explain) read the
// HTTP/JSON API of the server at --server, else SUIRO_SERVER_URL (default
// http://localhost:8080), with GET requests only and no credentials until login
// exists. They print tables built from local mode's renderers or, with --format
// json, the answer's body as the server wrote it, indented. --environment names
// the environment's baseline in force, else its newest attempt; an environment
// with neither is pending (ExitPending), never clean, and a summary whose
// environment has a newer unsuccessful attempt is not clean either. An
// unreachable server or an error answer is ExitNoResult, except an answer that
// the analysis failed, which is ExitPartial. Messages name the server by scheme
// and host only.
//
// The server's bundle mode (SUIRO_BUNDLE_DIR) analyzes every *.json bundle
// file of one directory at startup and serves the API from the results; one
// bad file stops the start. Each file is its own environment, named after the
// file without .json. The bundle's cluster profile and rule set are kept and
// its before side is dropped, so every finding is new. Nothing is persisted:
// the analyses live in memory.
//
// The server's live mode (SUIRO_REGISTRATIONS_DIR) runs inputs.Service
// beside the API over one store: PostgreSQL when SUIRO_DATABASE_URL is set,
// migrated before the server listens; otherwise an in-memory store whose
// results a restart loses (a warning says so). It watches the git-collector at
// SUIRO_GIT_COLLECTOR_ADDR and, when set, the cloud-collector at
// SUIRO_CLOUD_COLLECTOR_ADDR, analyzes each environment's baselines under the
// configured limits and serves what is saved. An aws or cluster read older
// than SUIRO_READ_STALE_AFTER is reported stale. Only a registrations folder
// that cannot be read stops the start; an invalid file is refused on its
// own. So is an environment file that registers a cluster source without a
// cloud-collector address, or an aws source, which no adapter reads yet. The
// cluster profile file is read once at
// start and is the admin profile of every environment whose registration
// carries no profile; a registration's own reloads with its file. A path's detail is computed again
// from the rebuilt Bundle, and one that can no longer be rebuilt is gone.
// Both modes serve the embedded UI next to the API: /api/ goes to the API
// and other GETs fall back to index.html.
// On shutdown the HTTP server and the Service stop together, then the store
// closes, and the collector clients close last.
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
//
// The cloud-collector program serves rpc.Collector for aws and cluster sources
// the same way and stops the same way. Its AWS identity and region are what the
// platform injects (the SDK's variables and files); SUIRO_AWS_ROLES_FILE, read
// once at start, names a role per environment. It reads the cluster it runs in
// with the pod's service account; outside a cluster it warns and serves aws
// sources only.
package app
