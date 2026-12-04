package githubapp

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRateLimitFrom(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	h := func(kv ...string) http.Header {
		if len(kv)%2 != 0 {
			t.Fatal("odd header list")
		}
		hd := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			hd.Set(kv[i], kv[i+1])
		}
		return hd
	}
	reset := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).Unix(), 10) }
	tests := []struct {
		name   string
		status int
		header http.Header
		msg    string
		want   time.Duration
		isNil  bool
	}{
		{"429 bare", 429, nil, "", 60 * time.Second, false},
		{"403 retry-after", 403, h("Retry-After", "30"), "", 30 * time.Second, false},
		{"429 retry-after", 429, h("Retry-After", "7"), "", 7 * time.Second, false},
		{"http-date", 403, h("Retry-After", now.Add(45*time.Second).Format(http.TimeFormat)), "", 45 * time.Second, false},
		{"remaining 0 reset", 403, h("x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(90*time.Second)), "", 90 * time.Second, false},
		{"reset in the past", 403, h("x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(-30*time.Second)), "", 0, false},
		{"both headers", 403, h("Retry-After", "12", "x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(90*time.Second)), "", 12 * time.Second, false},
		{"negative retry-after 429", 429, h("Retry-After", "-5"), "", 60 * time.Second, false},
		{"negative retry-after falls to reset", 403, h("Retry-After", "-5", "x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(20*time.Second)), "", 20 * time.Second, false},
		{"negative retry-after 403 plain", 403, h("Retry-After", "-5"), "", 0, true},
		{"malformed retry-after 429", 429, h("Retry-After", "soon"), "", 60 * time.Second, false},
		{"malformed retry-after falls to reset", 403, h("Retry-After", "soon", "x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(20*time.Second)), "", 20 * time.Second, false},
		{"secondary message", 403, nil, "You have exceeded a secondary rate limit", 60 * time.Second, false},
		{"message any case", 403, nil, "API RATE LIMIT exceeded", 60 * time.Second, false},
		{"not a limit: integration", 403, h("x-ratelimit-remaining", "4999", "x-ratelimit-reset", reset(90*time.Second)), "Resource not accessible by integration", 0, true},
		{"403 plain", 403, nil, "Forbidden", 0, true},
		{"200 remaining 0", 200, h("x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(90*time.Second)), "", 0, true},
		{"404 remaining 0", 404, h("x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(90*time.Second)), "", 0, true},
		{"500 remaining 0", 500, h("x-ratelimit-remaining", "0", "x-ratelimit-reset", reset(90*time.Second)), "rate limit", 0, true},
		{"404 retry-after", 404, h("Retry-After", "5"), "", 0, true},
		{"remaining 0 without reset", 403, h("x-ratelimit-remaining", "0"), "", 0, true},
		{"remaining 0 bad reset", 403, h("x-ratelimit-remaining", "0", "x-ratelimit-reset", "tomorrow"), "", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RateLimitFrom(tc.status, tc.header, tc.msg, now)
			if tc.isNil {
				if got != nil {
					t.Fatalf("got %v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatal("got nil, want a rate limit")
			}
			if got.RetryAfter != tc.want {
				t.Errorf("RetryAfter = %v, want %v", got.RetryAfter, tc.want)
			}
		})
	}
}

func TestRateLimitErrorText(t *testing.T) {
	e := &RateLimitError{RetryAfter: 90 * time.Second}
	if got, want := e.Error(), "githubapp: GitHub rate limit, retry after 1m30s"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !strings.Contains(e.Error(), e.RetryAfter.String()) {
		t.Error("error text does not name the wait")
	}
}
