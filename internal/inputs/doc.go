// Package inputs keeps the list of sources to analyze, loaded from the
// registrations folder (model.EnvironmentFile and model.ApplicationFile, one
// per file) mounted from the platform repository. It watches the collectors
// through rpc.Collector, fetches a snapshot when an announced digest differs
// from the held one (for an aws or cluster source also when the read completed
// later), stores reads, assembles a model.Bundle per
// baseline and per open pull request, and calls core.Analyzer. The
// environment whose registration sets cluster gets one more source,
// "cluster/<environment>", read by cloud-collector; it raises
// model.ReasonClusterReadStale once its last complete read is older than the
// configured limit.
//
// LoadRegistrationsFolder reads a registrations folder file by file, only
// through the fs.FS it is given; the server's Reads and the CLI share its
// scan, parse and conflict resolution. An invalid or unreadable file affects
// only itself and keeps its last valid version in force; a file never valid
// contributes nothing. Records that conflict across files (one environment
// name, the one cluster environment, one source ID) are left out, except the
// one already in force; an application leaves with its environment. Only a
// folder that cannot be read whole is an error. A registration or profile
// file takes a field name only in its exact spelling. LoadProfile reads the
// profile file whole or not at all. An environment is judged with its
// registration's profile, else the global one, never both; an invalid profile
// makes the registration file invalid. Assemble is the one Bundle builder, used
// by the server and by the CLI's folder mode. Neither LoadProfile nor
// Assemble does I/O or reads a clock.
//
// Reads keeps the server's reads. It runs one Watch per configured collector
// over the registered sources and, when a status announces a new digest of a
// target branch or live state (pull requests are not read yet), fetches that
// snapshot, checks its key, contract version and digest, and saves it. An aws
// or cluster read is live state, so a later one with the held digest is fetched
// and saved too: that moves the read's time and reports no change. A
// source's input problems are computed from the held read and the last
// status each time View is asked. With a StaleAfter, a held aws or cluster read
// whose last completion is older is reported stale
// (model.ReasonAWSReadStale, model.ReasonClusterReadStale) until a later one
// is accepted; the server checks this by its own clock, when it starts and once
// per heartbeat. The registrations folder is scanned again
// at an interval; a changed file comes into force only when it loads and
// every source it adds has a collector and a kind the analyzer reads,
// otherwise its last valid version stays. RegistrationFiles holds each file's
// refusal or left-out reason and what the file says it is; FolderError says why
// the folder cannot be read. A reason is logged and served, so it repeats a
// value only of a field that cannot sensibly hold a secret, and no YAML library
// text but fixed phrases. A
// source whose definition changed starts unread. A read whose body is gone or
// damaged (store.ErrNotFound, store.ErrUnreadable) costs only its source: it is
// not held, or no longer once a run or Rebuild meets it, and the next status
// that announces it saves it again. That repairs a body that is gone or does
// not decode, not a damaged database page.
//
// Reads also tells whether it still hears from each collector. News is a
// status arriving or a snapshot being returned. A collector is silent after
// three heartbeats without news; the clock stands still while a read is fetched
// and saved, and starts again after it. A Watch that stays that quiet is closed
// and opened again at once. Silence changes no source and starts no analysis. A
// collector whose transport still answers while a fetch hangs is not noticed.
//
// Service wraps Reads with the stores and the analyzer. Rebuild gives a stored
// done or partial baseline its Bundle back, so core.Analyzer.Explain can
// compute a path's detail later. A stored analysis holds no registration and
// keeps no input problems apart, so Rebuild takes the sources from the
// registrations in force, the snapshots from the read store by the analysis's
// inputs, the input problems from the analysis's own problems (the codes only
// inputs raises), the admin part of the profile from the values the analysis
// took from the admin, the aws source's tag keys from the analysis's own
// sources (from its profile in a record without them), and the rule set from
// the rule store by version. The used namespaces are the analysis's own
// (model.Analysis.UsedNamespaces). It returns the Bundle only when its
// fingerprint is the analysis's; a read that is gone or damaged, a changed
// source definition or limits, or any other difference is ErrNotRebuildable.
//
// Service.Run keeps one baseline loop per environment in force.
// A loop runs a baseline once the environment's inputs have stayed unchanged
// for QuietPeriod; the first one also waits for sources that are still
// connecting, for at most FirstBaselineWait. It builds the Bundle from what
// Reads holds, skips it as below, and analyzes it under a deadline of
// Config.AnalysisTimeout. The whole Service runs Config.ParallelAnalyses
// environments at a time; the others wait in the order they asked, and load
// nothing before their turn. A change during a run causes one more run, and a
// failed analysis is tried again only at the next change. Nothing is saved once
// Run's context is done.
//
// The loop builds the Bundle as Rebuild does, so every baseline it saves can
// be rebuilt: the profile through the admin part, and the namespaces of a git
// source without a usable read from those the Bundle's Before keeps, with no
// memory kept between runs.
//
// Every analysis the loop saves holds a model.AnalyzedSource for each of its
// Bundle's Sources, never the registration itself, and a
// model.Transition: what it changed from the baseline in force, or from the
// re-analysis that took its place. Its causes are read off the two results, so
// nothing has to be kept between runs for them; its added endpoints and verdicts
// are the analyzer's, or core.VerdictChanges' when the analyzer compared
// nothing. What cannot be compared is recorded as incomparable, never as
// unchanged.
//
// Each run also gives the store the state of every source of its environment
// (store.AnalysisStore.SaveSourceStates) before it waits for its turn, since a
// state can change without any analysis changing. A source connecting again
// while a read is held counts as not known, so that a collector restart is no
// change.
//
// An analysis that fails is stored as a failed record, which is never the
// baseline in force and never causes a skip. It holds the Bundle's header
// fields, its Inputs and its profile, the analyzer's limits, empty endpoint,
// path and unexamined lists, and the Bundle's problems, plus
// model.ReasonAnalysisTimeout when the time ran out.
//
// It recomputes the digest of every snapshot it fetches with
// model.ComputeDigest and rejects one that does not match, keeping the
// previous read (model.ReasonDigestMismatch). The check catches defects and
// version skew between services, not attacks: collectors are authenticated
// services of the same installation.
//
// It skips an analysis only when the latest analysis of the same line has
// the Bundle's fingerprint (model.Bundle.Fingerprint, computed with
// model.ComputeFingerprint) and a finished status: model.AnalysisDone,
// model.AnalysisPartial or model.AnalysisNoPreview. The line of a baseline
// is store.AnalysisStore.LatestBaseline of its environment; that of a pull
// request is LatestPullRequest of its environment, repository and number.
// Comparing with the latest analysis alone means a pull request that
// returns to an earlier state is analyzed again, so its latest result
// always matches its current inputs, and a failed analysis is retried.
//
// Both sides of a pull request rest on one AWS state. A pull request's
// Bundle takes the aws read of the baseline in force, and a new aws read is
// accepted by analyzing the baseline on it first: pull requests move to
// that read only once that baseline is in force, so their Changes never
// show an AWS change they did not make. The baseline's own Changes show
// what the new read changed. Staleness follows the digest a Bundle uses
// (model.ReasonAWSReadStale), timed from the last complete read that
// returned it (store.ReadRecord.LastCompleteReadAt), not from when that
// content was first read: an unchanged AWS state stays fresh while reads
// succeed, and a pull request kept on an older digest while baselines on a
// newer one fail reports it once the limit passes.
//
// A Before is analyzed again, with this build and no Before of its own,
// before anything is compared with it when it was made with another
// model.SchemaVersion or model.AlgorithmVersion, the store reports it
// store.ErrUnreadable, its paths and changes cannot be read or break an
// invariant, or, for a pull request, it rests on another aws read than the
// Bundle's, which is then the read used. When that fails, the Bundle carries
// model.ReasonBeforeOutdated (see model.Bundle.Before).
package inputs
