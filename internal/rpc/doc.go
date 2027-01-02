// Package rpc defines the Collector and Renderer interfaces the server and
// git-collector depend on, each with two implementations: a gRPC client and
// server over the generated code in internal/gen (contract in
// proto/suiro/v1), and an in-process adapter for the all-in-one mode and
// tests. Callers depend on the interfaces, never on gRPC types; the types in
// these signatures are model types or plain structs defined here.
//
// Transport rules. Connections are plaintext: the default-deny NetworkPolicy
// is the boundary between programs. With L the service's message limit, every
// gRPC size limit on both ends is W = min(2L, 2^31-1), which leaves room for
// protobuf framing. RendererClient answers a request over L (or encoding over
// W) with the ReasonRenderLimit result the service gives in process, and a
// file path that is not valid UTF-8 with its render-failed result, without
// calling. A Renderer error reaches the client as a status with a fixed
// message (render canceled, render deadline exceeded, render failed); its own
// text never crosses. Empty lists arrive as nil, and an unknown render kind
// arrives as the empty kind. The renderer server also serves the standard
// health service; it has no reflection.
//
// Collector transport. Watch is a server stream with one message per status;
// emit runs on the caller's goroutine, in order. Watch returns ctx.Err() when
// ctx ends, nil only when the collector's Watch returned nil, and otherwise
// the error that ended the stream. NOT_FOUND and FAILED_PRECONDITION come back
// as ErrUnknownSource and ErrNoCompleteRead, unwrapped. CollectorErrors map an
// implementation's own errors to INVALID_ARGUMENT, ABORTED and UNAVAILABLE;
// anything else becomes INTERNAL. Every status has a fixed message, and the
// client returns them wrapped as call failures, told apart by status.Code. A
// done ctx gives ctx.Err() without a call, and a source ID that is not valid
// UTF-8 gives ErrUnknownSource without a call. A watch list or snapshot that
// cannot be encoded, or encodes over W, fails the call; a status that cannot
// be sent ends the stream. A status Message that is not valid UTF-8 arrives
// with U+FFFD in place of the bad bytes. Times travel in UTC and the zero time
// travels as an unset field. A pull request number or contract version
// outside int32 travels as -1. Owner does not travel. The collector server
// serves health and has no reflection. The collector client pings a connection
// that has a call on it after a minute without traffic, so a call on a dead
// connection fails within about 80 s; the server accepts those pings.
package rpc
