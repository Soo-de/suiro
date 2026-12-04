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
package rpc
