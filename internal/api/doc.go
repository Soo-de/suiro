// Package api serves the HTTP/JSON API and the embedded UI. Handlers
// authenticate the caller, pass every result through a ScopeFilter
// (implemented by package scope) and translate to and from model types; they
// hold no analysis logic. Analysis runs on the whole model; the filter
// applies only to what a caller is shown.
//
// Until login exists the server is reachable only inside the cluster, so
// handlers show every result unfiltered and owners stay empty.
//
// Requests no route matches get problem bodies like every other error: 404
// route-not-found, or 405 method-not-allowed with "Allow: GET, HEAD". Unclean
// paths are answered 404, never redirected.
//
// openapi.yaml (Spec) is the contract the server and the UI share: response
// bodies are model types as they are, plus the envelope types of this
// package. A change to either side changes the other with it.
package api
