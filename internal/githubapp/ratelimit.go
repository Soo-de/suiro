package githubapp

import (
	"net/http"
	"time"
)

// RateLimitFrom says whether a GitHub answer is a rate limit and how long to
// wait; nil when it is not.
func RateLimitFrom(status int, header http.Header, message string, now time.Time) *RateLimitError {
	return nil
}
