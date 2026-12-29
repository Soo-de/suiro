package gitcollector

import "github.com/Soo-de/suiro/internal/model"

// Fixed problem texts. A message is one of these, followed by " in <path>"
// for the path kinds, so the same input gives the same snapshot digest.
const (
	msgTreeTooLarge      = "repository tree too large to list"
	msgArchiveTooLarge   = "repository over the archive limit"
	msgRequestTooBig     = "request over the message size limit"
	msgPathNotFound      = "source path not found"
	msgSubmoduleUnread   = "submodule not read"
	msgSymlinkUnresolved = "symbolic link does not lead to a file in the repository"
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
