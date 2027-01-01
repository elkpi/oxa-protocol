// Package oxa provides pure, in-process protocol conversion libraries for
// OpenAI Chat Completions, OpenAI Responses, and Anthropic Messages.
//
// It is not a proxy, HTTP client, router, retry layer, authentication service,
// or model capability database.
//
// # Architecture
//
// oxa uses a hub-and-spoke conversion architecture centered on a neutral
// Intermediate Representation (IR):
//
//   - Face -> IR: Wire protocols decode into neutral IR types ([ir.Request], [ir.Response], [ir.Event]).
//   - IR -> Face: Neutral IR types encode back into provider-specific wire payloads.
//
// Direct face-to-face conversions do not exist. Any semantic gaps between
// protocols produce ordered fidelity loss records ([ir.Loss]), while
// structural or lifecycle violations return explicit errors.
//
// # Packages
//
// The oxa Go module is organized into the following packages:
//
//   - [github.com/elkpi/oxa-protocol/go/v4/ir]: Owns the face-neutral intermediate representation, streaming event grammar, and loss types.
//   - [github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions]: Implements the OpenAI Chat Completions face (decoders, encoders, and streaming).
//   - [github.com/elkpi/oxa-protocol/go/v4/openai/responses]: Implements the OpenAI Responses API face.
//   - [github.com/elkpi/oxa-protocol/go/v4/anthropic/messages]: Implements the Anthropic Messages API face.
//   - [github.com/elkpi/oxa-protocol/go/v4/systemone/jev]: Implements the SystemOne Jev evaluation face.
//   - [github.com/elkpi/oxa-protocol/go/v4/modelmap]: Implements optional, caller-supplied model name translation.
//   - [github.com/elkpi/oxa-protocol/go/v4/sse]: Standalone byte-level Server-Sent Events (SSE) framing adapter.
package oxa

// Version is the current release version of the oxa Go reference implementation.
// v4.4.0 adds explicit Chat Completions web-citation encoding, Anthropic
// plain-text/content document sources, and text-only system placement after
// server tool results (spec/10 N-CC-19, spec/12 N-AN-15/N-AN-16).
// v4.4.1 is a cross-language performance release with no protocol behavior
// changes.
// v4.5.0 adds Anthropic async tool results (spec/01 INV-3a, spec/12 N-AN-24).
// v4.6.0 adds Anthropic resumption tokens (spec/12 N-AN-25) and Interactions
// system_input steps with omission coverage (spec/22 N-IX-23).
// Every language wave passes the shared 1207-vector suite (spec/README).
const Version = "4.6.0"
