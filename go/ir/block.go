// Package ir implements the oxa intermediate representation (spec/01).
//
// The IR is the hub of the conversion architecture: every converter either
// produces IR (face -> IR) or consumes it (IR -> face); no converter between
// two faces exists. The JSON shape of every type here is defined normatively
// by spec/schema/ir.schema.json (INV-9); the canonical codec lives in json.go.
package ir

import "encoding/json"

// Block is a content block (spec/01 s3.4). Sealed: the variant set is fixed
// for v1; adding a variant is a breaking spec change.
type Block interface {
	isBlock()
}

const (
	BlockTypeText                = "text"
	BlockTypeImage               = "image"
	BlockTypeToolUse             = "tool_use"
	BlockTypeToolResult          = "tool_result"
	BlockTypeThinking            = "thinking"
	BlockTypeRedactedThinking    = "redacted_thinking"
	BlockTypeEncryptedContent    = "encrypted_content"
	BlockTypeDocument            = "document"
	BlockTypeWebSearchCall       = "web_search_call"
	BlockTypeRefusal             = "refusal"
	BlockTypeToolReference       = "tool_reference"
	BlockTypeCompaction          = "compaction"
	BlockTypeCompactionItem      = "compaction_item"
	BlockTypeServerToolUse       = "server_tool_use"
	BlockTypeWebSearchToolResult = "web_search_tool_result"
)

// Citation sources.
const (
	CitationSourceAnthropic = "anthropic"
	CitationSourceOpenAI    = "openai"
)

// TextCitation is a citation reference attached to a TextBlock (since 2.4.11; openai since 2.5.0).
type TextCitation struct {
	Source string
	Value  string
}

const (
	// ThinkingKindSummary marks a Responses reasoning summary part.
	ThinkingKindSummary = "summary"
	// ThinkingKindReasoningText marks a Responses reasoning content part.
	ThinkingKindReasoningText = "reasoning_text"

	// MessagePhaseCommentary and MessagePhaseFinalAnswer are Responses message
	// item phase values (spec/11).
	MessagePhaseCommentary  = "commentary"
	MessagePhaseFinalAnswer = "final_answer"
)

// ValidThinkingKind reports whether kind is an accepted ThinkingBlock kind.
func ValidThinkingKind(kind string) bool {
	return kind == "" || kind == ThinkingKindSummary || kind == ThinkingKindReasoningText
}

// ValidMessagePhase reports whether phase is an accepted message phase.
func ValidMessagePhase(phase string) bool {
	return phase == "" || phase == MessagePhaseCommentary || phase == MessagePhaseFinalAnswer
}

// TextBlock is a run of text.
type TextBlock struct {
	Text      string
	Citations []TextCitation
	Native    []NativeAnnotation
	// Logprobs is a raw JSON array of token logprob objects (since 3.3.0).
	Logprobs string
	// Signature is an optional opaque provider signature (since 3.4.0).
	Signature string
	// Phase is an optional Responses message-item phase (since 4.2.0).
	Phase string
}

// RedactedThinkingBlock is Anthropic encrypted thinking replay state (since 2.4.11).
// Data is opaque provider payload and MUST NOT be logged or inspected (INV-1).
type RedactedThinkingBlock struct {
	Data   string
	Native []NativeAnnotation
}

func (RedactedThinkingBlock) isBlock() {}

func (r RedactedThinkingBlock) String() string {
	return "[RedactedThinkingBlock]"
}

func (r RedactedThinkingBlock) GoString() string {
	return "ir.RedactedThinkingBlock{Data: [REDACTED]}"
}

// EncryptedContentBlock is Responses reasoning replay ciphertext (since 2.5.2).
// Data is opaque and MUST NOT be logged, decoded, or copied into a loss detail.
type EncryptedContentBlock struct {
	Data   string
	Native []NativeAnnotation
}

func (EncryptedContentBlock) isBlock() {}

func (e EncryptedContentBlock) String() string {
	return "[EncryptedContentBlock]"
}

func (e EncryptedContentBlock) GoString() string {
	return "ir.EncryptedContentBlock{Data: [REDACTED]}"
}

// EncryptedContentLossDetail is the cross-face omission text for an
// EncryptedContentBlock. It MUST NOT contain the ciphertext.
const EncryptedContentLossDetail = "responses encrypted reasoning replay state; the target face cannot preserve this block"

// ThinkingBlock is the model's reasoning content with optional opaque provider signature (since 2.0).
type ThinkingBlock struct {
	Thinking  string
	Signature string
	// Kind distinguishes Responses reasoning summary/content parts (since 4.2.0).
	Kind   string
	Native []NativeAnnotation
}

// RefusalBlock is a model refusal content block (since 2.5.0).
type RefusalBlock struct {
	Refusal  string
	Category string
	// Phase is an optional Responses message-item phase (since 4.2.0).
	Phase  string
	Native []NativeAnnotation
}

func (RefusalBlock) isBlock() {}

// ToolReferenceBlock represents a reference to a declared tool discovered dynamically via tool search (since 2.5.3).
type ToolReferenceBlock struct {
	ToolName string
	Native   []NativeAnnotation
}

func (ToolReferenceBlock) isBlock() {}

// CompactionItemBlock is a Responses compaction checkpoint (since 3.3.0).
// EncryptedContent is opaque provider ciphertext and MUST NOT be logged,
// decoded, or copied into a loss detail. It is not an Anthropic CompactionBlock.
type CompactionItemBlock struct {
	EncryptedContent string
	ID               string
	CreatedBy        string
}

func (CompactionItemBlock) isBlock() {}

func (CompactionItemBlock) String() string { return "[CompactionItemBlock]" }

func (c CompactionItemBlock) GoString() string {
	return "ir.CompactionItemBlock{EncryptedContent: [REDACTED]}"
}

// CompactionItemLossDetail is the cross-face omission text for a Responses
// compaction checkpoint. It MUST NOT contain the ciphertext.
const CompactionItemLossDetail = "Responses compaction item cannot be represented on the target face"

// ServerToolUseBlock is an Anthropic server-executed web_search call (since 3.3.0).
// Input is the raw JSON object text (INV-1). Only name "web_search" is mapped.
type ServerToolUseBlock struct {
	ID     string
	Name   string
	Input  json.RawMessage
	Caller json.RawMessage
	Native []NativeAnnotation
}

func (ServerToolUseBlock) isBlock() {}

// WebSearchToolResultBlock is the Anthropic web_search result paired with a
// ServerToolUseBlock (since 3.3.0). Content is the raw JSON array or error
// object and MUST NOT be parsed or copied into a loss detail.
type WebSearchToolResultBlock struct {
	ToolUseID string
	Content   json.RawMessage
	Caller    json.RawMessage
	Native    []NativeAnnotation
}

func (WebSearchToolResultBlock) isBlock() {}

// WebSearchHistoryLossDetail is the cross-face omission text for Anthropic
// web_search history. It MUST NOT contain result ciphertext.
const WebSearchHistoryLossDetail = "Anthropic web_search history cannot be represented on the target face"

// CompactionBlock represents a server compaction summary block placed as the first
// block of Messages[0] (spec/01 s3.4, since 0.3.0).
type CompactionBlock struct {
	Content             *string
	NullContent         bool
	EncryptedContent    string
	HasEncryptedContent bool
	Signature           string
	HasSignature        bool
	ToolChanges         []ToolChange
	Native              []NativeAnnotation
	Extra               map[string]json.RawMessage
}

func (CompactionBlock) isBlock() {}

// ImageBlock is an image input. Unused in this milestone (M4 wires it);
// exactly one of Data / URL must be present.
type ImageBlock struct {
	MediaType string
	Data      string
	URL       string
	Native    []NativeAnnotation
}

// ToolUseBlock is a tool invocation produced by the model. Input is the raw
// JSON string token carried as opaque JSON text: implementations MUST NOT
// parse or re-serialize it on any conversion path (INV-1). The raw message
// holds the exact source JSON token (including the surrounding quotes), so
// round-trips are byte-faithful down to the escape style.
type ToolUseBlock struct {
	ID     string
	Name   string
	Input  json.RawMessage
	Native []NativeAnnotation
	// Signature is an optional opaque provider signature (since 3.4.0).
	Signature string
}

// DocumentBlock is a document input (since 2.4.8, request-side only).
// Exactly one source form is set: Data (base64, with MediaType; INV-1),
// URL, FileID, Text (plain text, MediaType "text/plain"; since 4.4.0),
// ContentText (content-source string; since 4.4.0), or Content
// (content-source text/image blocks; since 4.4.0). Text is not base64
// and MUST NOT be stored in Data. Document-level provider metadata
// (title, context, citations) travels as NativeAnnotations per spec/15 §3.5.
type DocumentBlock struct {
	MediaType   string
	Data        string
	URL         string
	FileID      string
	Text        string
	ContentText string
	Content     []Block
	Native      []NativeAnnotation
}

// Anthropic async tool-result lifecycle values (spec/12 N-AN-24, since 4.5.0).
const (
	ToolResultStatusRunning   = "running"
	ToolResultStatusCompleted = "completed"
	ToolResultStatusFailed    = "failed"
)

// ToolResultBlock is the outcome of a tool invocation, supplied by the caller.
type ToolResultBlock struct {
	ToolUseID string
	Content   []Block
	IsError   bool
	// Status is the Anthropic async tool-result lifecycle (spec/01 INV-3a):
	// "running", "completed", or "failed"; empty when the wire stated none.
	// failed implies IsError; running and completed imply !IsError.
	Status string
	Native []NativeAnnotation
}

func (WebSearchCallBlock) isBlock() {}

func (TextBlock) isBlock()       {}
func (ImageBlock) isBlock()      {}
func (DocumentBlock) isBlock()   {}
func (ToolUseBlock) isBlock()    {}
func (ToolResultBlock) isBlock() {}
func (ThinkingBlock) isBlock()   {}

// SystemBlock is system prompt content (spec/01 s3.2). Sealed; exactly one
// variant (text) in v1.
type SystemBlock struct {
	Text   string
	Role   string // "" (system tier) or SystemRoleDeveloper, since 2.5.0
	Native []NativeAnnotation
}

const SystemRoleDeveloper = "developer"
