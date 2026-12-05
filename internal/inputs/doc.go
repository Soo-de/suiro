// Package inputs keeps the list of sources to analyze, loaded from the
// registration file (model.RegistrationsFile) that Helm mounts from the
// platform repository. It watches the collectors through rpc.Collector,
// fetches a snapshot only when an announced digest differs from the held
// one, stores reads, assembles a model.Bundle per baseline and per open
// pull request, and calls core.Analyzer. The environment whose registration
// sets cluster gets one more source, "cluster/<environment>", read by
// cloud-collector; it raises model.ReasonClusterReadStale once its last
// complete read is older than the configured limit.
//
// LoadRegistrations and LoadProfile read the platform files, whole or not at
// all. Assemble is the one Bundle builder, used by the server and by the
// CLI's folder mode. None of the three does I/O or reads a clock.
//
// Reads keeps the server's reads. It runs one Watch per configured collector
// over the registered sources and, when a status announces a new digest of a
// target branch or live state (pull requests are not read yet), fetches that
// snapshot, checks its key, contract version and digest, and saves it. A
// source's input problems are computed from the held read and the last
// status each time View is asked. The registrations file is read again at an
// interval; changed content comes into force only when it loads and every
// source has a collector, and a source whose definition changed starts
// unread.
//
// Service wraps Reads with the stores and the analyzer. Rebuild gives a stored
// done or partial baseline its Bundle back, so core.Analyzer.Explain can
// compute a path's detail later. An analysis keeps neither its Sources, its
// UsedNamespaces nor its input problems, so Rebuild takes the sources from the
// registrations in force, the snapshots from the read store by the analysis's
// inputs, the input problems from the analysis's own problems (the codes only
// inputs raises), the admin part of the profile from the values the analysis
// took from the admin, the rule set from the rule store by version, and the
// namespaces of an unusable git read from the newest usable one along the
// Base chain. It returns the Bundle only when its fingerprint is the
// analysis's; a missing body, a changed registration or limits, or any other
// difference is ErrNotRebuildable.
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
// A Before made with another model.SchemaVersion or model.AlgorithmVersion,
// or, for a pull request, resting on another aws read than the Bundle's, is
// analyzed again with this build and the Bundle's aws read before anything
// is compared with it; when that fails, the Bundle carries
// model.ReasonBeforeOutdated (see model.Bundle.Before).
package inputs
