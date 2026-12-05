package inputs

import (
	"fmt"
	"slices"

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
	digest  model.Digest
	unknown []model.Problem // see unknownCodes
}

// rejection is a fetched read that failed its checks.
type rejection struct {
	announced model.ReadVersion // what the fetch followed
	problem   model.Problem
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
		out = append(out, e.held.unknown...)
	}
	if e.rejected != nil {
		out = append(out, e.rejected.problem)
	}
	return out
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
