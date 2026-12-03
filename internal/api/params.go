package api

import (
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
)

// parseID parses an analysis id: a positive decimal integer without sign or
// leading zero that fits in int64.
func parseID(s string) (model.AnalysisID, bool) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return model.AnalysisID(n), true
}
