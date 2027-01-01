package ir

import "encoding/json"

// Event is a streaming event (spec/01 s5.1). Sealed: exactly six variants in
// v1. Type definitions only in this milestone; streaming logic arrives in
// M6/M7.
type Event interface {
	isEvent()
}

const (
	EventTypeMessageStart      = "message_start"
	EventTypeContentBlockStart = "content_block_start"
	EventTypeContentBlockDelta = "content_block_delta"
	EventTypeContentBlockStop  = "content_block_stop"
	EventTypeMessageDelta      = "message_delta"
	EventTypeMessageDone       = "message_done"
)

// MessageStart opens the stream.
type MessageStart struct {
	ID    string
	Model string
}

// ContentBlockStart opens a content block at Index.
type ContentBlockStart struct {
	Index int
	Block Block
}

// ContentBlockDelta carries a delta for the currently open block.
type ContentBlockDelta struct {
	Index int
	Delta Delta
}

// ContentBlockStop closes the currently open block.
type ContentBlockStop struct {
	Index int
}

// MessageDelta carries the final stop reason and usage, immediately before
// MessageDone (INV-5).
type MessageDelta struct {
	StopReason   StopReason
	StopSequence string // same conditional rule as Response.StopSequence
	Usage        Usage
	Resumption   *Resumption // optional opaque Anthropic resumption token (spec/12 N-AN-25, since 4.6.0)
	// Terminal rides on the final delta only for an explicit streaming entry;
	// it is not serialized and default entries leave it nil (spec/01 §5.1).
	Terminal *Terminal `json:"-"`
	// Citations is the non-document web citation companion (spec/01 §4.3,
	// §5.1). Default entries leave it nil and it is never serialized.
	Citations []WebCitation `json:"-"`
}

// MessageDone terminates the stream.
type MessageDone struct{}

func (MessageStart) isEvent()      {}
func (ContentBlockStart) isEvent() {}
func (ContentBlockDelta) isEvent() {}
func (ContentBlockStop) isEvent()  {}
func (MessageDelta) isEvent()      {}
func (MessageDone) isEvent()       {}

// Delta is the payload of a ContentBlockDelta (spec/01 s5.2). Sealed: exactly
// two variants in v1.
type Delta interface {
	isDelta()
}

const (
	DeltaTypeTextDelta      = "text_delta"
	DeltaTypeInputJSONDelta = "input_json_delta"
	DeltaTypeThinking       = "thinking_delta"
	DeltaTypeSignature      = "signature_delta"
	DeltaTypeCitation       = "citation_delta"
)

// TextDelta is a text fragment.
type TextDelta struct {
	Text string
}

// CitationDelta is a text citation delta (since 2.4.11).
type CitationDelta struct {
	Citation TextCitation
}

// InputJSONDelta is a fragment of the tool-argument string. PartialJSON is
// raw JSON text held as the exact source JSON string token (INV-1): it is
// never parsed or re-serialized, and concatenation of all fragments of a
// block is the block's input.
type InputJSONDelta struct {
	PartialJSON json.RawMessage
}

// ThinkingDelta is a reasoning text fragment (since 2.0).
type ThinkingDelta struct {
	Text string
}

// SignatureDelta is an opaque provider signature token (since 2.0).
type SignatureDelta struct {
	Signature string
}

func (TextDelta) isDelta()      {}
func (InputJSONDelta) isDelta() {}
func (ThinkingDelta) isDelta()  {}
func (SignatureDelta) isDelta() {}
func (CitationDelta) isDelta()  {}

// EventStream is the JSON document form of a streamed response (spec/01
// s5.3): specVersion plus the totally ordered event sequence.
type EventStream struct {
	Events []Event
}
