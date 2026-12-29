package inputs

import "github.com/Soo-de/suiro/internal/model"

// ages reports whether reads of kind go stale, and the reason that then says
// so. Those are reads of live state: an unchanged one still tells how the
// source was at a later time. A git read holds for its commit.
func ages(kind model.SourceKind) (model.ReasonCode, bool) {
	switch kind {
	case model.SourceAWS:
		return model.ReasonAWSReadStale, true
	case model.SourceCluster:
		return model.ReasonClusterReadStale, true
	}
	return "", false
}
