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
// v4.1.1 adds the read-only Codex field catalog and key classifiers (spec/23)
// alongside the Codex client-metadata inspector and the existing protocol
// conversion faces. Every language wave passes the shared 1031-vector suite
// (spec/README).
const Version = "4.1.1"
