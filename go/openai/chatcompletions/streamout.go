package chatcompletions

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

type streamBlockKind uint8

const (
	streamTextBlock streamBlockKind = iota
	streamToolBlock
	streamThinkingBlock
	streamCustomBlock
	streamRedactedBlock
)

// streamEncodeBlock retains the current IR block. Tool input and fragments are
// decoded only from their outer IR JSON string tokens; their payloads remain
// opaque and are emitted as CC function.arguments strings without inspection.
type streamEncodeBlock struct {
	kind             streamBlockKind
	index            int
	toolID           string
	toolName         string
	toolInput        string
	fragments        []string
	nativeIndex      int
	toolStarted      bool
	citationLossSeen bool
	signatureSeen    bool
	// signature carries a tool-block thought signature to render as
	// extra_content on the tool call delta (since 3.7.0, gemini-compat only).
	// A block-start signature is authoritative; signatureEmitted is set once it
	// has been written. Without gemini-compat the start event itself reports the
	// omission as one unmapped-field loss.
	signature          string
	signatureEmitted   bool
	signatureDeltaSeen bool
	signatureLossSeen  bool
}

// StreamEncoder incrementally converts an IR event stream into Chat
// Completions chunks (IR -> face), enforcing the INV-5 grammar. Envelope
// fields absent from the IR render with the documented defaults (object
// "chat.completion.chunk", created 0, single choice index 0) and record no
// loss. Tool chunks remain buffered until MessageDelta so a later text block
// can be normalized before all native tool_calls.
type StreamEncoder struct {
	customFilter    customStreamFilter
	models          modelmap.Table
	id              string
	model           string
	started         bool
	active          *streamEncodeBlock
	nextIRIndex     int
	nextNativeTool  int
	toolSeen        bool // a retained ordinary or custom call started
	orderingDegrade bool
	pendingTools    []*Chunk
	terminalFacts   bool
	terminalRefused bool
	callBlocksSeen  bool // any call block, including ones the filter drops
	finished        bool // MessageDelta applied
	done            bool // MessageDone applied
	geminiCompat    bool
}

// NewStreamEncoder returns an event-stream encoder. The variadic Options match
// the package conversion functions (WithModelMap applies to the chunk Model;
// WithGeminiCompatOutput opts tool-call signatures into extra_content, N-CC-18).
func NewStreamEncoder(opts ...Option) *StreamEncoder {
	o := newOptions(opts...)
	return &StreamEncoder{models: o.models, geminiCompat: o.geminiCompatOutput, terminalFacts: o.terminalFacts}
}

// Apply pushes one IR event and returns the chunks it produces (possibly none:
// content-block lifecycle events are absorbed into the chunk deltas).
// Out-of-grammar orderings are structural errors.
func (e *StreamEncoder) apply(ev ir.Event, ordinal int) ([]*Chunk, []ir.Loss, error) {
	if ev == nil {
		return nil, nil, fmt.Errorf("chatcompletions: nil event")
	}
	if e.done || (e.finished && !isMessageDone(ev)) {
		return nil, nil, fmt.Errorf("chatcompletions: event applied after stream termination (%T)", ev)
	}

	switch event := ev.(type) {
	case ir.MessageStart:
		if e.started {
			return nil, nil, fmt.Errorf("chatcompletions: duplicate MessageStart")
		}
		e.started = true
		e.id = event.ID
		e.model = e.models.Map(event.Model)
		return []*Chunk{e.chunk(DeltaPayload{Role: RoleAssistant})}, nil, nil

	case ir.ContentBlockStart:
		if !e.started || e.active != nil {
			return nil, nil, fmt.Errorf("chatcompletions: ContentBlockStart out of grammar order")
		}
		if event.Index != e.nextIRIndex {
			return nil, nil, fmt.Errorf("chatcompletions: ContentBlockStart index %d, want %d", event.Index, e.nextIRIndex)
		}
		if err := ir.ValidateBlockStandardFields(event.Block, fmt.Sprintf("events[%d].block", ordinal)); err != nil {
			return nil, nil, fmt.Errorf("chatcompletions: %w", err)
		}
		e.nextIRIndex++
		switch block := event.Block.(type) {
		case ir.TextBlock:
			if e.toolSeen {
				e.orderingDegrade = true
			}
			e.active = &streamEncodeBlock{kind: streamTextBlock, index: event.Index}
			var startLosses []ir.Loss
			if block.Signature != "" {
				e.active.signatureSeen = true
				startLosses = append(startLosses, partSignatureLoss(fmt.Sprintf("events[%d].block", ordinal)))
			}
			startLosses = append(startLosses, ir.PhaseOmissions(fmt.Sprintf("events[%d].block.phase", ordinal), block.Phase)...)
			if len(block.Citations) > 0 {
				e.active.citationLossSeen = true
				startLosses = append(startLosses, loss(
					fmt.Sprintf("events[%d].block.citations", ordinal), "citations", ir.LossUnsupportedSemantic,
					"anthropic text citations; the target face cannot preserve source locations and replay metadata",
				))
			}
			if block.Text != "" {
				text := block.Text
				return []*Chunk{e.chunk(DeltaPayload{Content: &text})}, startLosses, nil
			}
			return nil, startLosses, nil
		case ir.WebSearchCallBlock:
			e.active = &streamEncodeBlock{kind: streamRedactedBlock, index: event.Index}
			return nil, []ir.Loss{loss(fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic, "Responses web_search_call has no Chat Completions equivalent")}, nil
		case ir.EncryptedContentBlock:
			e.active = &streamEncodeBlock{kind: streamRedactedBlock, index: event.Index}
			return nil, []ir.Loss{loss(
				fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic,
				ir.EncryptedContentLossDetail,
			)}, nil
		case ir.RedactedThinkingBlock:
			e.active = &streamEncodeBlock{kind: streamRedactedBlock, index: event.Index}
			l := loss(
				fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic,
				"anthropic encrypted thinking replay state; the target face cannot preserve this block",
			)
			return nil, []ir.Loss{l}, nil
		case ir.CompactionItemBlock:
			e.active = &streamEncodeBlock{kind: streamRedactedBlock, index: event.Index}
			return nil, []ir.Loss{loss(
				fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic,
				ir.CompactionItemLossDetail,
			)}, nil
		case ir.ServerToolUseBlock, ir.WebSearchToolResultBlock:
			e.active = &streamEncodeBlock{kind: streamRedactedBlock, index: event.Index}
			return nil, []ir.Loss{loss(
				fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic,
				ir.WebSearchHistoryLossDetail,
			)}, nil
		case ir.ThinkingBlock:
			e.active = &streamEncodeBlock{kind: streamThinkingBlock, index: event.Index}
			var startLosses []ir.Loss
			if block.Signature != "" {
				e.active.signatureSeen = true
				startLosses = append(startLosses, partSignatureLoss(fmt.Sprintf("events[%d].block", ordinal)))
			}
			startLosses = append(startLosses, ir.ThinkingKindOmissions(fmt.Sprintf("events[%d].block.kind", ordinal), block.Kind)...)
			if block.Thinking != "" {
				text := block.Thinking
				return []*Chunk{e.chunk(DeltaPayload{ReasoningContent: &text})}, startLosses, nil
			}
			return nil, startLosses, nil
		case ir.ToolUseBlock:
			if block.ID == "" || block.Name == "" {
				return nil, nil, fmt.Errorf("chatcompletions: ToolUseBlock requires nonempty ID and name")
			}
			input, err := unwrapIRString(block.Input)
			if err != nil {
				return nil, nil, fmt.Errorf("chatcompletions: ToolUseBlock input: %w", err)
			}
			e.active = &streamEncodeBlock{
				kind:        streamToolBlock,
				index:       event.Index,
				toolID:      block.ID,
				toolName:    block.Name,
				toolInput:   input,
				nativeIndex: e.nextNativeTool,
			}
			e.nextNativeTool++
			e.toolSeen = true
			if block.Signature != "" {
				e.active.signature = block.Signature
				if !e.geminiCompat {
					e.active.signatureLossSeen = true
					return nil, []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].block", ordinal))}, nil
				}
			}
			return nil, nil, nil
		case ir.CustomToolUseBlock:
			if block.ID == "" || block.Name == "" {
				return nil, nil, fmt.Errorf("chatcompletions: CustomToolUseBlock requires nonempty ID and name")
			}
			input, err := unwrapIRString(block.Input)
			if err != nil {
				return nil, nil, fmt.Errorf("chatcompletions: CustomToolUseBlock input: %w", err)
			}
			e.active = &streamEncodeBlock{
				kind:        streamCustomBlock,
				index:       event.Index,
				toolID:      block.ID,
				toolName:    block.Name,
				toolInput:   input,
				nativeIndex: e.nextNativeTool,
			}
			e.nextNativeTool++
			e.toolSeen = true
			return nil, nil, nil
		default:
			return nil, nil, fmt.Errorf("chatcompletions: ContentBlockStart carries unsupported block %T", block)
		}

	case ir.ContentBlockDelta:
		if e.active == nil || event.Index != e.active.index {
			return nil, nil, fmt.Errorf("chatcompletions: ContentBlockDelta out of grammar order")
		}
		switch e.active.kind {
		case streamTextBlock:
			switch delta := event.Delta.(type) {
			case ir.TextDelta:
				text := delta.Text
				return []*Chunk{e.chunk(DeltaPayload{Content: &text})}, nil, nil
			case ir.CitationDelta:
				if !e.active.citationLossSeen {
					e.active.citationLossSeen = true
					l := loss(
						fmt.Sprintf("events[%d].delta.citation", ordinal), "citations", ir.LossUnsupportedSemantic,
						"anthropic text citations; the target face cannot preserve source locations and replay metadata",
					)
					return nil, []ir.Loss{l}, nil
				}
				return nil, nil, nil
			case ir.SignatureDelta:
				return nil, e.partSignatureDeltaLoss(event.Index, ordinal), nil
			default:
				return nil, nil, fmt.Errorf("chatcompletions: TextBlock received non-text delta %T", event.Delta)
			}
		case streamRedactedBlock:
			return nil, nil, fmt.Errorf("chatcompletions: RedactedThinkingBlock received unexpected delta %T", event.Delta)
		case streamThinkingBlock:
			switch delta := event.Delta.(type) {
			case ir.ThinkingDelta:
				text := delta.Text
				return []*Chunk{e.chunk(DeltaPayload{ReasoningContent: &text})}, nil, nil
			case ir.SignatureDelta:
				return nil, e.partSignatureDeltaLoss(event.Index, ordinal), nil
			default:
				return nil, nil, fmt.Errorf("chatcompletions: ThinkingBlock received non-thinking delta %T", event.Delta)
			}
		case streamCustomBlock:
			delta, ok := event.Delta.(ir.CustomToolInputDelta)
			if !ok {
				return nil, nil, fmt.Errorf("chatcompletions: CustomToolUseBlock received non-custom-input delta %T", event.Delta)
			}
			fragment, err := unwrapIRString(delta.Text)
			if err != nil {
				return nil, nil, fmt.Errorf("chatcompletions: CustomToolInputDelta text: %w", err)
			}
			e.active.fragments = append(e.active.fragments, fragment)
			e.queueCustomArguments(e.active, fragment)
			return nil, nil, nil
		case streamToolBlock:
			if delta, ok := event.Delta.(ir.SignatureDelta); ok {
				if e.active.signatureDeltaSeen {
					return nil, nil, fmt.Errorf("chatcompletions: duplicate signature_delta")
				}
				e.active.signatureDeltaSeen = true
				return nil, e.queueToolSignature(e.active, delta.Signature, ordinal), nil
			}
			if e.active.signatureDeltaSeen {
				return nil, nil, fmt.Errorf("chatcompletions: content delta after signature_delta")
			}
			delta, ok := event.Delta.(ir.InputJSONDelta)
			if !ok {
				return nil, nil, fmt.Errorf("chatcompletions: ToolUseBlock received non-input-json delta %T", event.Delta)
			}
			fragment, err := unwrapIRString(delta.PartialJSON)
			if err != nil {
				return nil, nil, fmt.Errorf("chatcompletions: InputJSONDelta partial_json: %w", err)
			}
			e.active.fragments = append(e.active.fragments, fragment)
			e.queueToolArguments(e.active, fragment)
			return nil, nil, nil
		default:
			return nil, nil, fmt.Errorf("chatcompletions: unknown active block kind")
		}

	case ir.ContentBlockStop:
		if e.active == nil || event.Index != e.active.index {
			return nil, nil, fmt.Errorf("chatcompletions: ContentBlockStop out of grammar order")
		}
		if e.active.kind == streamRedactedBlock {
			e.active = nil
			return nil, nil, nil
		}
		if e.active.kind == streamCustomBlock {
			if len(e.active.fragments) == 0 {
				e.active.fragments = append(e.active.fragments, e.active.toolInput)
				e.queueCustomArguments(e.active, e.active.toolInput)
			}
			if strings.Join(e.active.fragments, "") != e.active.toolInput {
				return nil, nil, fmt.Errorf("chatcompletions: CustomToolUseBlock input does not equal concatenated CustomToolInputDelta fragments")
			}
		}
		if e.active.kind == streamToolBlock {
			if len(e.active.fragments) == 0 {
				// M7 permits an IR-to-CC ToolUseBlock with no fragments. Emit one
				// synthesized native arguments delta so CC receives the full input.
				e.active.fragments = append(e.active.fragments, e.active.toolInput)
				e.queueToolArguments(e.active, e.active.toolInput)
			}
			if strings.Join(e.active.fragments, "") != e.active.toolInput {
				return nil, nil, fmt.Errorf("chatcompletions: ToolUseBlock input does not equal concatenated InputJSONDelta fragments")
			}
		}
		e.active = nil
		return nil, nil, nil

	case ir.MessageDelta:
		if !e.started || e.active != nil {
			return nil, nil, fmt.Errorf("chatcompletions: MessageDelta out of grammar order")
		}
		finish, finishLoss, err := encodeFinishReason(event.StopReason)
		if err != nil {
			return nil, nil, err
		}
		var losses []ir.Loss
		if finishLoss != nil {
			losses = append(losses, *finishLoss)
		}
		if event.Resumption != nil {
			if err := ir.ValidateResumption(event.Resumption); err != nil {
				return nil, nil, fmt.Errorf("chatcompletions: %w", err)
			}
			losses = append(losses, loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail))
		}
		chunkUsage, usageLosses, err := streamUsage(event.Usage)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, usageLosses...)
		if e.orderingDegrade {
			losses = append(losses, loss(
				"events", "ordering", ir.LossDegraded,
				"N-S-10: the text block after a tool block is normalized ahead of the tool calls; IR source order is not preserved",
			))
		}
		e.finished = true
		chunks := append([]*Chunk(nil), e.pendingTools...)
		e.pendingTools = nil
		chunks = append(chunks, &Chunk{
			ID:      e.id,
			Object:  ObjectChatCompletionChunk,
			Created: 0,
			Model:   e.model,
			Choices: []ChoiceDelta{{Index: 0, Delta: DeltaPayload{}, FinishReason: &finish}},
			Usage:   chunkUsage,
		})
		return chunks, losses, nil

	case ir.MessageDone:
		if !e.finished {
			return nil, nil, fmt.Errorf("chatcompletions: MessageDone out of grammar order")
		}
		e.done = true
		return nil, nil, nil

	default:
		return nil, nil, fmt.Errorf("chatcompletions: unknown event %T", ev)
	}
}

func (e *StreamEncoder) chunk(delta DeltaPayload) *Chunk {
	return &Chunk{
		ID:      e.id,
		Object:  ObjectChatCompletionChunk,
		Created: 0,
		Model:   e.model,
		Choices: []ChoiceDelta{{Index: 0, Delta: delta}},
	}
}

// partSignatureDeltaLoss reports a signature_delta on the active text or
// tool_use block once; later carriers in the same block are absorbed.
func (e *StreamEncoder) partSignatureDeltaLoss(index, ordinal int) []ir.Loss {
	if e.active == nil || index != e.active.index {
		return nil
	}
	if e.active.signatureSeen {
		return nil
	}
	e.active.signatureSeen = true
	return []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].delta", ordinal))}
}

func (e *StreamEncoder) queueToolArguments(block *streamEncodeBlock, arguments string) {
	args := arguments
	function := &FunctionDelta{Arguments: &args}
	call := ToolCallDelta{Index: block.nativeIndex, Function: function}
	if !block.toolStarted {
		id := block.toolID
		kind := ToolTypeFunction
		name := block.toolName
		call.ID = &id
		call.Type = &kind
		function.Name = &name
		block.toolStarted = true
		if block.signature != "" && !block.signatureEmitted && e.geminiCompat {
			call.ExtraContent = signatureExtraContentPtr(block.signature)
			block.signatureEmitted = true
		}
	}
	e.pendingTools = append(e.pendingTools, e.chunk(DeltaPayload{ToolCalls: []ToolCallDelta{call}}))
}

// queueToolSignature carries a tool-block signature that arrives as a
// SignatureDelta rather than on the block start. A block-start signature is
// authoritative: when the block already carries one, the delta is absorbed so
// the rendered signature never depends on how the arguments were chunked. Only
// when the block has no start signature and gemini-compat output is enabled is
// the delta emitted as a supplemental tool_calls delta carrying
// extra_content.google.thought_signature.
func (e *StreamEncoder) queueToolSignature(block *streamEncodeBlock, signature string, ordinal int) []ir.Loss {
	if signature == "" || block == nil || block.signature != "" || block.signatureEmitted {
		return nil
	}
	if !e.geminiCompat {
		if !block.signatureLossSeen {
			block.signatureLossSeen = true
			// The omission is carried by this signature_delta event, so the loss
			// points at the delta ordinal, not the block-start ordinal.
			return []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].delta", ordinal))}
		}
		return nil
	}
	if !block.toolStarted {
		// No tool declaration emitted yet: attach the signature to the first
		// (possibly synthesized) arguments delta so extra_content never precedes
		// id/type/function in the native stream.
		block.signature = signature
		return nil
	}
	call := ToolCallDelta{Index: block.nativeIndex, ExtraContent: signatureExtraContentPtr(signature)}
	block.signatureEmitted = true
	e.pendingTools = append(e.pendingTools, e.chunk(DeltaPayload{ToolCalls: []ToolCallDelta{call}}))
	return nil
}

func (e *StreamEncoder) queueCustomArguments(block *streamEncodeBlock, input string) {
	custom := &CustomCallDeltaWire{Input: &input}
	call := ToolCallDelta{Index: block.nativeIndex, Custom: custom}
	if !block.toolStarted {
		id := block.toolID
		kind := ir.ToolTypeCustom
		custom.Name = block.toolName
		call.ID = &id
		call.Type = &kind
		block.toolStarted = true
	}
	e.pendingTools = append(e.pendingTools, e.chunk(DeltaPayload{ToolCalls: []ToolCallDelta{call}}))
}

// unwrapIRString validates and unwraps only the outer IR raw JSON string token.
// The returned payload is tool parameter text and is intentionally never parsed
// as JSON itself.
func unwrapIRString(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '"' {
		return "", fmt.Errorf("IR token is not a JSON string")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func streamUsage(usage ir.Usage) (*UsageWire, []ir.Loss, error) {
	if err := ir.ValidateUsage(usage); err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: %w", err)
	}
	total, err := ir.DerivedUsageTotal(usage.InputTokens, usage.OutputTokens)
	if err != nil {
		return nil, nil, err
	}
	out := &UsageWire{
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		TotalTokens:      total,
	}
	promptDetails, losses := encodePromptTokensDetails(usage)
	out.PromptTokensDetails = promptDetails
	if usage.OutputTokensDetails != nil && usage.OutputTokensDetails.ReasoningTokens != nil {
		out.CompletionTokensDetails = &CompletionTokensDetailsWire{
			ReasoningTokens: *usage.OutputTokensDetails.ReasoningTokens,
		}
	}
	return out, losses, nil
}

func isMessageDone(ev ir.Event) bool {
	_, ok := ev.(ir.MessageDone)
	return ok
}

// encodeFinishReason maps an IR stop reason to a finish_reason value; it is
// the inverse of the non-streaming response encode (spec/01 s4.1).
func encodeFinishReason(stop ir.StopReason) (string, *ir.Loss, error) {
	switch stop {
	case ir.StopEndTurn:
		return FinishReasonStop, nil, nil
	case ir.StopMaxTokens:
		return FinishReasonLength, nil, nil
	case ir.StopRefusal:
		return FinishReasonContentFilter, nil, nil
	case ir.StopToolUse:
		return FinishReasonToolCalls, nil, nil
	case ir.StopSequence:
		return FinishReasonStop, &ir.Loss{
			Field:  "stop_sequence",
			Reason: ir.LossUnmappedValue,
			Detail: "Chat Completions finish_reason \"stop\" does not identify the matched stop sequence",
		}, nil
	default:
		return "", nil, fmt.Errorf("chatcompletions: stop reason %q has no Chat Completions equivalent", stop)
	}
}
