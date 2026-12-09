package api

import "github.com/Soo-de/suiro/internal/model"

// NewRegisteredSource returns the registration fields of src. The read fields
// are left empty and Helm values are never copied; a source without Git
// yields only ID, Team and Application.
func NewRegisteredSource(src model.Source) RegisteredSource {
	rs := RegisteredSource{ID: src.ID, Team: src.Owner.Team, Application: src.Owner.Application}
	if g := src.Git; g != nil {
		rs.RepoURL, rs.Path, rs.TargetRevision = g.RepoURL, g.Path, g.TargetRevision
		rs.Render, rs.Namespace = g.Render, g.Namespace
	}
	return rs
}
