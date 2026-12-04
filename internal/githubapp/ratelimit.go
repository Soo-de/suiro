package githubapp

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// secondaryWait is the wait assumed when GitHub signals a rate limit
// without saying how long.
const secondaryWait = time.Minute

// RateLimitFrom says whether a GitHub answer is a rate limit and how long to
// wait; nil when it is not. Only 403 and 429 qualify. A Retry-After header
// decides first, then an exhausted x-ratelimit-remaining with its reset
// time, then a 429 or a message naming a rate limit.
func RateLimitFrom(status int, header http.Header, message string, now time.Time) *RateLimitError {
	if status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return nil
	}
	if d, ok := parseRetryAfter(header.Get("Retry-After"), now); ok {
		return &RateLimitError{RetryAfter: d}
	}
	if strings.TrimSpace(header.Get("x-ratelimit-remaining")) == "0" {
		if reset, err := strconv.ParseInt(strings.TrimSpace(header.Get("x-ratelimit-reset")), 10, 64); err == nil {
			return &RateLimitError{RetryAfter: max(0, time.Unix(reset, 0).Sub(now))}
		}
	}
	if status == http.StatusTooManyRequests || strings.Contains(strings.ToLower(message), "rate limit") {
		return &RateLimitError{RetryAfter: secondaryWait}
	}
	return nil
}

// parseRetryAfter reads delay-seconds or an HTTP-date (RFC 9110 §10.2.3).
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs < 0 || secs > int64(24*time.Hour/time.Second)*365 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(0, t.Sub(now)), true
	}
	return 0, false
}
