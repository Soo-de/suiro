package gitcollector

import (
	"cmp"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// Fixed problem texts. A message is one of these, followed by " in <path>"
// for the path kinds, so the same input gives the same snapshot digest.
const (
	msgTreeTooLarge      = "repository tree too large to list"
	msgArchiveTooLarge   = "repository over the archive limit"
	msgRequestTooBig     = "request over the message size limit"
	msgPathNotFound      = "source path not found"
	msgSubmoduleUnread   = "submodule not read"
	msgSymlinkUnresolved = "symbolic link does not lead to a file in the repository"
	msgTooManyObjects    = "more objects than the snapshot object limit"
	msgSnapshotTooBig    = "snapshot over the message size limit"
)

// sourceProblem is an input-level problem about the source as a whole.
func sourceProblem(source model.SourceID, reason model.ReasonCode, msg string) model.Problem {
	return model.Problem{Reason: reason, Subject: string(source), Message: msg}
}

// pathProblem is a problem about one repository path; its Origin names the
// file and its Subject the source.
func pathProblem(source model.SourceID, reason model.ReasonCode, kind, path string) model.Problem {
	return model.Problem{
		Reason:  reason,
		Subject: string(source),
		Message: kind + " in " + path,
		Origin:  &model.Origin{Source: source, File: path},
	}
}

// sortProblems puts ps in canonical order and returns nil for an empty
// list, as problems arrive over gRPC.
func sortProblems(ps []model.Problem) []model.Problem {
	if len(ps) == 0 {
		return nil
	}
	slices.SortStableFunc(ps, compareProblem)
	return ps
}

// compareProblem is the canonical order of problems (see model's package
// comment). model keeps its copy unexported; a drift here changes only list
// order, never the digest, which sorts by itself.
func compareProblem(a, b model.Problem) int {
	return cmp.Or(
		cmp.Compare(a.Reason, b.Reason),
		cmp.Compare(a.Subject, b.Subject),
		compareOrigin(a.Origin, b.Origin),
		cmp.Compare(a.Message, b.Message),
	)
}

// compareOrigin orders a missing origin first, then by Source, File, Line,
// Resource and Locator.
func compareOrigin(a, b *model.Origin) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Or(
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Resource, b.Resource),
		cmp.Compare(a.Locator, b.Locator),
	)
}
