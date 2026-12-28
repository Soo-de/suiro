// Package core is the analysis engine. It defines the Adapter contract every
// source format implements (adapters live below, in core/adapter) and the
// Analyzer that inputs and the CLI call: it translates snapshots into gates,
// resolves selectors and placement, gives every path a verdict, diffs
// against the before side and checks expectations (forbidden and required
// paths). Analyze keeps a summary per path; Explain recomputes one path's
// chains when they are asked for, so the detail is never stored. All set,
// path and verdict math lives here and in the packages below it;
// collectors, the renderer and the API never compute verdicts. Core takes
// and returns model types and performs no I/O.
//
// An analysis runs in six steps:
//
//  1. translate each snapshot with the adapter of its kind and merge the
//     fragments (an ObjectKey from two sources: equal bodies warn,
//     different bodies make the scope of both sources Unknown, with one
//     model.ReasonConflictingResource problem per source);
//  2. merge the cluster profile (AWS-read values win over admin ones);
//  3. take each namespace's labels in the order model.Namespace gives,
//     and resolve selectors, Service targets, Security Group membership
//     and each endpoint's placement classes;
//  4. for every computed pair (see model.Analysis.Paths), every port range
//     that behaves alike and every class pair, evaluate each chain step to
//     Pass, Block or Undetermined, AND them (strong Kleene) into the class
//     outcome, apply input-level reasons over everything else, and keep
//     only the path's summary (model.Path);
//  5. compare with the Bundle's Before by class pair outcomes into
//     changes, from the stored summaries alone (see model.Change), and keep
//     the added endpoints and the port ranges whose verdict differs on the
//     other paths (see VerdictChanges);
//  6. evaluate the Bundle's rules and the required expectations of the
//     fragments (each source's, at the revision its snapshot read) into
//     Findings, resolving selectors over the endpoints, and mark New as
//     model.Finding.New defines, re-checking the rules against Before.
//
// Steps 4 to 6 run together over a window of whole sources at a time: its pairs
// are evaluated in parallel, then each source, in key order, is compared and
// judged, and its paths, changes and verdict differences packed into the result.
// So besides the Before and the result, both packed, only one window of paths and
// the Before's paths of one source are held.
//
// Explain takes steps 1 to 4 for one path and keeps its chains. What steps 1
// to 3 make of a Bundle, and the pair from which the evaluation budget cuts
// every other, are kept for the paths asked next, by the Bundle's fingerprint
// (computed here, never read from it). Such an environment is built by one run
// that outlives its callers, one at a time, and is only read afterwards.
// Explain reads neither Before nor Rules, since neither changes a path, beyond
// checking them; it errors wherever Analyze does.
// shadowed-acl-rule checks Network ACLs, which only an aws snapshot holds:
// this build reads none (it errors on an aws source), so the check yields
// nothing and Unexamined lists cloud-layer.
//
// In step 1 a Namespace object is not a conflicting resource: git sources
// that declare it with different labels make its labels unknown as
// model.Namespace says, and equal labels warn as a duplicate.
//
// Path order is the source's endpoint step, the Service step, the source's
// egress step, the destination's ingress step, the destination's endpoint
// step, each only where it applies; AWS steps (when analyzed) go between
// egress and ingress.
//
// An endpoint step is core's own, GateRef{Layer kubernetes, Type filter,
// Members ["endpoint:<EndpointKey>"]}, always Undetermined.
//
// This build takes steps 1 to 6. A Before is compared unless the Bundle's
// Problems hold model.ReasonBeforeOutdated; when it is not, as with no
// Before, Base is 0, there are no changes, Transition is nil and every finding
// is New.
package core
