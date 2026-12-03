// Package apitest checks HTTP responses against api.Spec.
package apitest

import (
	"net/http"
	"testing"
)

// Check returns an error when the response does not conform to the
// operation's description in api.Spec.
func Check(operationID string, status int, header http.Header, body []byte) error {
	panic("apitest: not implemented")
}

// CheckResponse calls t.Error with Check's error.
func CheckResponse(t testing.TB, operationID string, status int, header http.Header, body []byte) {
	panic("apitest: not implemented")
}
