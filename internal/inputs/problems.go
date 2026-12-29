package inputs

import (
	"fmt"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// sourceEntry is what Reads holds of one registered source.
type sourceEntry struct {
	src model.Source
	// status is the latest one without its Reads and LastCompleteRead; nil
	// before the first.
	status   *model.SourceStatus
	held     *heldRead
	rejected *rejection
}

// heldRead is the target-branch read in use, without its body.
type heldRead struct {
	digest   model.Digest
	revision string
	readAt   time.Time
	stale    bool            // readAt was found past the freshness limit
	unknown  []model.Problem // see unknownCodes
}

// newHeldRead is the held read for snap, the stored read of source id.
func newHeldRead(id model.SourceID, snap model.Snapshot) *heldRead {
	return &heldRead{
		digest:   snap.Digest,
		revision: snap.Revision,
		readAt:   snap.ReadFinishedAt,
		unknown:  unknownCodes(id, snap.Problems),
	}
}

// rejection is a fetched read that failed its checks.
type rejection struct {
	announced model.ReadVersion // what the fetch followed
	problem   model.Problem
}

// targetRead returns the ReadVersion of the target branch or live state, not
// of a pull request; false when st announces none.
func targetRead(st model.SourceStatus) (model.ReadVersion, bool) {
	i := slices.IndexFunc(st.Reads, func(v model.ReadVersion) bool { return v.PullRequest == nil })
	if i < 0 {
		return model.ReadVersion{}, false
	}
	return st.Reads[i], true
}

// checkSnapshot checks s, fetched for key. It errors when s is of another
// key, which says nothing about key's read. It returns the problem of a
// snapshot that must be rejected, and neither for one to accept.
func checkSnapshot(key model.ReadKey, s model.Snapshot) (*model.Problem, error) {
	if s.Key != key {
		return nil, fmt.Errorf("inputs: asked for the read of %s (pull request %d), got %s (pull request %d)",
			key.Source, key.PullRequest, s.Key.Source, s.Key.PullRequest)
	}
	reject := func(reason model.ReasonCode, format string, args ...any) (*model.Problem, error) {
		return &model.Problem{Reason: reason, Subject: string(key.Source), Message: fmt.Sprintf(format, args...)}, nil
	}
	// The version goes first: a digest of another contract cannot be judged.
	if s.ContractVersion != model.ContractVersion {
		return reject(model.ReasonContractVersionUnknown, "snapshot %s has contract version %d; this build accepts %d",
			s.Digest, s.ContractVersion, model.ContractVersion)
	}
	got, err := model.ComputeDigest(s)
	if err != nil {
		return reject(model.ReasonDigestMismatch, "snapshot announced as %s cannot be hashed: %v", s.Digest, err)
	}
	if got != s.Digest {
		return reject(model.ReasonDigestMismatch, "snapshot announced as %s hashes to %s", s.Digest, got)
	}
	return nil, nil
}

// sourceProblems are e's input problems. Messages hold no time, so a repeated
// status gives equal problems.
func sourceProblems(e *sourceEntry) []model.Problem {
	var out []model.Problem
	switch {
	case e.held == nil:
		out = append(out, model.Problem{
			Reason: model.ReasonSourceUnread, Subject: string(e.src.ID), Message: statusText(e.status),
		})
	// A state this build does not know counts as an error state.
	case e.status != nil && e.status.State != model.SourceConnecting && e.status.State != model.SourceConnected:
		out = append(out, model.Problem{
			Reason: model.ReasonSourceStale, Subject: string(e.src.ID), Message: statusText(e.status),
		})
	}
	if e.held != nil {
		if reason, ok := ages(e.src.Kind); ok && e.held.stale {
			out = append(out, model.Problem{Reason: reason, Subject: string(e.src.ID), Message: staleMessage})
		}
		out = append(out, e.held.unknown...)
	}
	if e.rejected != nil {
		out = append(out, e.rejected.problem)
	}
	return out
}

// ofHeldRead reports whether p is one that sourceProblems only says of a
// source with a held read.
func ofHeldRead(p model.Problem) bool {
	switch p.Reason {
	case model.ReasonSourceStale, model.ReasonCodeUnknown, model.ReasonAWSReadStale, model.ReasonClusterReadStale:
		return true
	}
	return false
}

// statusText is what the collector last said of a source; st may be nil.
func statusText(st *model.SourceStatus) string {
	if st == nil {
		return "no status from the collector yet"
	}
	text := "collector reports " + string(st.State)
	if st.Reason != "" {
		text += " (" + string(st.Reason) + ")"
	}
	if st.Message != "" {
		text += ": " + st.Message
	}
	return text
}

// unknownCodes returns one reason-code-unknown problem of source id for each
// code of problems that this build does not know, sorted by that code.
func unknownCodes(id model.SourceID, problems []model.Problem) []model.Problem {
	known := model.ReasonLevels()
	var codes []model.ReasonCode
	for _, p := range problems {
		if _, ok := known[p.Reason]; !ok {
			codes = append(codes, p.Reason)
		}
	}
	slices.Sort(codes)

	var out []model.Problem
	for _, code := range slices.Compact(codes) {
		out = append(out, model.Problem{
			Reason:  model.ReasonCodeUnknown,
			Subject: string(id),
			Message: fmt.Sprintf("reason code %q is not known to this build", code),
		})
	}
	return out
}
