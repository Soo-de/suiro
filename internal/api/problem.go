package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// Codes of Error.Code written by the handlers.
const (
	codeInternal            = "internal-error"
	codeInvalidParameter    = "invalid-parameter"
	codeAnalysisNotFound    = "analysis-not-found"
	codeEnvironmentNotFound = "environment-not-found"
	codeScopeRequired       = "scope-required"
	codeAnalysisFailed      = "analysis-failed"
	codeEndpointNotFound    = "endpoint-not-found"
	codePathNotFound        = "path-not-found"
	codeExplainGone         = "explain-unavailable"
	codeExplainTimeout      = "explain-timeout"
	codeRouteNotFound       = "route-not-found"
	codeMethodNotAllowed    = "method-not-allowed"
)

// writeJSON encodes body into a buffer first, so an encoding failure becomes
// a 500 and never a half-written response.
func (h *handler) writeJSON(w http.ResponseWriter, op string, status int, body any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		h.internalError(w, op, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// writeProblem answers with an Error body of the given status.
func (h *handler) writeProblem(w http.ResponseWriter, status int, code, detail string) {
	body, err := json.Marshal(Error{
		Type:   "about:blank",
		Title:  http.StatusText(status),
		Status: status,
		Detail: detail,
		Code:   code,
	})
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// clientGone reports a read that ended because the request's own context was
// cancelled, so nobody is left to answer.
func clientGone(r *http.Request, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled)
}

// readFailed answers a failed store read: nothing, unlogged, when the client
// has gone; else a logged 500.
func (h *handler) readFailed(w http.ResponseWriter, r *http.Request, op string, err error) {
	if clientGone(r, err) {
		return
	}
	h.internalError(w, op, err)
}

// internalError logs err and answers a 500 that does not reveal it.
func (h *handler) internalError(w http.ResponseWriter, op string, err error) {
	h.o.Log.Error("request failed", "operation", op, "err", err)
	h.writeProblem(w, http.StatusInternalServerError, codeInternal, "The request failed unexpectedly.")
}
