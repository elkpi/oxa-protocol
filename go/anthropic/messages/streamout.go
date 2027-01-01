package messages

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// StreamEncoder incrementally converts an IR event stream into Anthropic
// Messages wire events (IR -> face), enforcing the INV-5 grammar. The mapping
// is near-identity: Anthropic is the block model, so each IR event maps to
// the correspondingly named wire event. Envelope fields absent from the IR
// render with the documented defaults and record no loss.
type StreamEncoder struct {
	customFilter     customStreamFilter
	models           modelmap.Table
	id               string
	model            string
	started          bool
	nextIndex        int
	openIndex        int
	blockOpen        bool
	openTool         bool
	openCustom       bool
	openThinking     bool
	openRedacted     bool
	terminalFacts    bool
	terminalRefused  bool
	toolSeen         bool // a retained ordinary or custom call started
	callBlocksSeen   bool // any call block, including ones the filter drops
	openOmitted      bool
	omitted          int
	toolInput        string
	toolParts        []string
	thinkingInput    string
	thinkingSig      string
	thinkingParts    []string
	signatureSeen    bool
	citationLossSeen bool
	// ordinal counts applied IR events; partSigLossSeen reports a
	// text/tool_use part-level signature once per open block.
	ordinal         int
	partSigLossSeen bool
	deltaSeen       bool
	done            bool
}

// NewStreamEncoder returns an event-stream encoder. The variadic Options match
// the package conversion functions (WithModelMap applies to the message
// envelope Model).
func NewStreamEncoder(opts ...Option) *StreamEncoder {
	o := newOptions(opts...)
	return &StreamEncoder{models: o.models, terminalFacts: o.terminalFacts}
}

// MarshalJSON keeps message_delta's envelope form free of a zero delta type and
// keeps empty input_json_delta fragments present on the wire.
func (d StreamDelta) MarshalJSON() ([]byte, error) {
	type deltaWire struct {
		Type         string           `json:"type,omitempty"`
		Text         string           `json:"text,omitempty"`
		PartialJSON  *string          `json:"partial_json,omitempty"`
		Thinking     string           `json:"thinking,omitempty"`
		Signature    string           `json:"signature,omitempty"`
		Citation     any              `json:"citation,omitempty"`
		StopReason   string           `json:"stop_reason,omitempty"`
		StopSequence string           `json:"stop_sequence,omitempty"`
		StopDetails  *StopDetailsWire `json:"stop_details,omitempty"`
	}
	wire := deltaWire{
		Type:         d.Type,
		Text:         d.Text,
		Thinking:     d.Thinking,
		Signature:    d.Signature,
		Citation:     d.Citation,
		StopReason:   d.StopReason,
		StopSequence: d.StopSequence,
		StopDetails:  d.StopDetails,
	}
	if d.Type == DeltaTypeInputJSONDelta || d.PartialJSON != "" {
		partial := d.PartialJSON
		wire.PartialJSON = &partial
	}
	return json.Marshal(wire)
}

// Apply pushes one IR event and returns the wire events it produces. The
// mapping is near-identity except that a tool block stop may synthesize one
// full input_json_delta when no argument deltas were supplied. Out-of-grammar
// orderings are structural errors.
func (e *StreamEncoder) apply(ev ir.Event) ([]*StreamEvent, []ir.Loss, error) {
	if ev == nil {
		return nil, nil, fmt.Errorf("anthropic: nil event")
	}
	if e.done {
		return nil, nil, fmt.Errorf("anthropic: event applied after MessageDone (%T)", ev)
	}
	switch event := ev.(type) {
	case ir.MessageStart:
		if e.started {
			return nil, nil, fmt.Errorf("anthropic: duplicate MessageStart")
		}
		e.started = true
		e.id = event.ID
		e.model = e.models.Map(event.Model)
		// Wire envelope defaults: type "message", role "assistant", empty
		// content, null stop_reason (the Go empty string), zero usage.
		return []*StreamEvent{{Type: EventTypeMessageStart, Message: &Response{
			ID:      e.id,
			Type:    TypeMessage,
			Role:    RoleAssistant,
			Model:   e.model,
			Content: []BlockWire{},
			Usage:   &UsageWire{},
		}}}, nil, nil
	case ir.ContentBlockStart:
		if !e.started || e.blockOpen {
			return nil, nil, fmt.Errorf("anthropic: ContentBlockStart out of grammar order")
		}
		if event.Index != e.nextIndex {
			return nil, nil, fmt.Errorf("anthropic: ContentBlockStart index %d, want %d", event.Index, e.nextIndex)
		}
		if err := ir.ValidateBlockStandardFields(event.Block, fmt.Sprintf("events[%d].block", e.ordinal-1)); err != nil {
			return nil, nil, fmt.Errorf("anthropic: %w", err)
		}
		switch block := event.Block.(type) {
		case ir.TextBlock:
			e.nextIndex++
			e.blockOpen = true
			e.openTool = false
			e.openThinking = false
			e.openIndex = event.Index
			e.citationLossSeen = false
			e.partSigLossSeen = false
			var citesRaw json.RawMessage
			var citeLosses, sigLosses []ir.Loss
			if block.Signature != "" {
				e.partSigLossSeen = true
				sigLosses = append(sigLosses, partSignatureLoss(fmt.Sprintf("events[%d].block", e.ordinal-1)))
			}
			sigLosses = append(sigLosses, ir.PhaseOmissions(fmt.Sprintf("events[%d].block.phase", e.ordinal-1), block.Phase)...)
			if len(block.Citations) > 0 {
				var err error
				citesRaw, citeLosses, err = encodeResponseCitations(block.Citations, fmt.Sprintf("content[%d].citations", event.Index))
				if err != nil {
					return nil, nil, err
				}
				for _, l := range citeLosses {
					if l.Field == "citations" {
						e.citationLossSeen = true
						break
					}
				}
			}
			return []*StreamEvent{{Type: EventTypeContentBlockStart, Index: e.wireIndexAt(event.Index), ContentBlock: &BlockWire{Type: BlockTypeText, Text: block.Text, Citations: citesRaw}}}, append(sigLosses, citeLosses...), nil
		case ir.ThinkingBlock:
			e.nextIndex++
			e.blockOpen = true
			e.openTool = false
			e.openThinking = true
			e.openRedacted = false
			e.openIndex = event.Index
			e.thinkingInput = block.Thinking
			e.thinkingSig = block.Signature
			e.thinkingParts = nil
			e.signatureSeen = false
			var kindLosses []ir.Loss
			kindLosses = append(kindLosses, ir.ThinkingKindOmissions(fmt.Sprintf("events[%d].block.kind", e.ordinal-1), block.Kind)...)
			events := []*StreamEvent{{Type: EventTypeContentBlockStart, Index: e.wireIndexAt(event.Index), ContentBlock: &BlockWire{
				Type: BlockTypeThinking, Thinking: "",
			}}}
			if block.Thinking != "" {
				events = append(events, &StreamEvent{
					Type:  EventTypeContentBlockDelta,
					Index: e.wireIndexAt(event.Index),
					Delta: &StreamDelta{Type: DeltaTypeThinking, Thinking: block.Thinking},
				})
				e.thinkingInput = ""
			}
			return events, kindLosses, nil
		case ir.RedactedThinkingBlock:
			e.nextIndex++
			e.blockOpen = true
			e.openTool = false
			e.openCustom = false
			e.openThinking = false
			e.openRedacted = true
			e.openIndex = event.Index
			return []*StreamEvent{{Type: EventTypeContentBlockStart, Index: e.wireIndexAt(event.Index), ContentBlock: &BlockWire{
				Type: BlockTypeRedactedThinking, Data: block.Data,
			}}}, nil, nil
		case ir.ToolUseBlock:
			if block.ID == "" {
				return nil, nil, fmt.Errorf("anthropic: ContentBlockStart tool_use id is required")
			}
			if block.Name == "" {
				return nil, nil, fmt.Errorf("anthropic: ContentBlockStart tool_use name is required")
			}
			input, err := streamToolInput(block.Input)
			if err != nil {
				return nil, nil, fmt.Errorf("anthropic: ContentBlockStart tool_use input: %w", err)
			}
			e.nextIndex++
			e.blockOpen = true
			e.openTool = true
			e.openCustom = false
			e.openThinking = false
			e.openIndex = event.Index
			e.toolSeen = true
			e.toolInput = string(input)
			e.toolParts = nil
			start := []*StreamEvent{{Type: EventTypeContentBlockStart, Index: e.wireIndexAt(event.Index), ContentBlock: &BlockWire{
				Type: BlockTypeToolUse, ID: block.ID, Name: block.Name, Input: json.RawMessage("{}"),
			}}}
			e.partSigLossSeen = false
			if block.Signature != "" {
				e.partSigLossSeen = true
				return start, []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].block", e.ordinal-1))}, nil
			}
			return start, nil, nil
		case ir.CustomToolUseBlock:
			if block.ID == "" {
				return nil, nil, fmt.Errorf("anthropic: ContentBlockStart custom_tool_use id is required")
			}
			if block.Name == "" {
				return nil, nil, fmt.Errorf("anthropic: ContentBlockStart custom_tool_use name is required")
			}
			var inputStr string
			if err := json.Unmarshal(block.Input, &inputStr); err != nil {
				inputStr = string(block.Input)
			}
			e.nextIndex++
			e.blockOpen = true
			e.openTool = true
			e.openCustom = true
			e.openThinking = false
			e.openIndex = event.Index
			e.toolSeen = true
			e.toolInput = inputStr
			e.toolParts = nil
			return []*StreamEvent{{Type: EventTypeContentBlockStart, Index: e.wireIndexAt(event.Index), ContentBlock: &BlockWire{
				Type: BlockTypeToolUse, ID: block.ID, Name: block.Name, Input: json.RawMessage("{}"),
			}}}, nil, nil
		case ir.CompactionItemBlock:
			e.omitBlock(event.Index)
			return nil, []ir.Loss{{
				Path:   fmt.Sprintf("events[%d].block", event.Index),
				Field:  "type",
				Reason: ir.LossUnsupportedSemantic,
				Detail: ir.CompactionItemLossDetail,
			}}, nil
		case ir.ServerToolUseBlock, ir.WebSearchToolResultBlock:
			e.omitBlock(event.Index)
			return nil, []ir.Loss{{Path: fmt.Sprintf("events[%d].block", event.Index), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: ir.WebSearchHistoryLossDetail}}, nil
		default:
			return nil, nil, fmt.Errorf("anthropic: ContentBlockStart carries an unsupported block %T", event.Block)
		}
	case ir.ContentBlockDelta:
		if !e.blockOpen || event.Index != e.openIndex {
			return nil, nil, fmt.Errorf("anthropic: ContentBlockDelta out of grammar order")
		}
		if e.openRedacted {
			return nil, nil, fmt.Errorf("anthropic: ContentBlockDelta on redacted_thinking block")
		}
		if e.openOmitted {
			return nil, nil, fmt.Errorf("anthropic: ContentBlockDelta on omitted block")
		}
		switch delta := event.Delta.(type) {
		case ir.ThinkingDelta:
			if !e.openThinking {
				return nil, nil, fmt.Errorf("anthropic: ThinkingDelta on non-thinking block")
			}
			e.thinkingParts = append(e.thinkingParts, delta.Text)
			return []*StreamEvent{{Type: EventTypeContentBlockDelta, Index: e.wireIndexAt(event.Index), Delta: &StreamDelta{Type: DeltaTypeThinking, Thinking: delta.Text}}}, nil, nil
		case ir.SignatureDelta:
			if !e.openThinking {
				if e.openCustom {
					return nil, nil, fmt.Errorf("anthropic: SignatureDelta on non-thinking block")
				}
				// Open text or tool_use block (spec/01 §5.2, since 3.4.0):
				// Anthropic has no host field, so report once and emit nothing.
				if e.partSigLossSeen {
					return nil, nil, nil
				}
				e.partSigLossSeen = true
				return nil, []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].delta", e.ordinal-1))}, nil
			}
			e.signatureSeen = true
			return []*StreamEvent{{Type: EventTypeContentBlockDelta, Index: e.wireIndexAt(event.Index), Delta: &StreamDelta{Type: DeltaTypeSignature, Signature: delta.Signature}}}, nil, nil
		case ir.TextDelta:
			if e.openTool || e.openThinking || e.openRedacted {
				return nil, nil, fmt.Errorf("anthropic: TextDelta on non-text block")
			}
			return []*StreamEvent{{Type: EventTypeContentBlockDelta, Index: e.wireIndexAt(event.Index), Delta: &StreamDelta{Type: DeltaTypeTextDelta, Text: delta.Text}}}, nil, nil
		case ir.CitationDelta:
			if e.openTool || e.openThinking || e.openRedacted {
				return nil, nil, fmt.Errorf("anthropic: CitationDelta on non-text block")
			}
			if delta.Citation.Source == ir.CitationSourceOpenAI {
				var losses []ir.Loss
				if !e.citationLossSeen {
					e.citationLossSeen = true
					losses = append(losses, ir.Loss{
						Path:   fmt.Sprintf("content[%d].citations", event.Index),
						Field:  "citations",
						Reason: ir.LossUnsupportedSemantic,
						Detail: "openai text annotations; the target face cannot preserve source locations and replay metadata",
					})
				}
				return nil, losses, nil
			}
			if delta.Citation.Source != ir.CitationSourceAnthropic {
				return nil, nil, fmt.Errorf("anthropic: unknown citation source %q", delta.Citation.Source)
			}
			if err := ir.ValidateCitationValue(delta.Citation.Value); err != nil {
				return nil, nil, fmt.Errorf("anthropic: %w", err)
			}
			var citeObj map[string]any
			if err := json.Unmarshal([]byte(delta.Citation.Value), &citeObj); err != nil {
				return nil, nil, err
			}
			return []*StreamEvent{{Type: EventTypeContentBlockDelta, Index: e.wireIndexAt(event.Index), Delta: &StreamDelta{
				Type: DeltaTypeCitations, Citation: citeObj,
			}}}, nil, nil
		case ir.InputJSONDelta:
			if !e.openTool {
				return nil, nil, fmt.Errorf("anthropic: InputJSONDelta on text block")
			}
			fragment, err := streamInputFragment(delta.PartialJSON)
			if err != nil {
				return nil, nil, fmt.Errorf("anthropic: InputJSONDelta: %w", err)
			}
			e.toolParts = append(e.toolParts, fragment)
			return []*StreamEvent{{Type: EventTypeContentBlockDelta, Index: e.wireIndexAt(event.Index), Delta: &StreamDelta{
				Type: DeltaTypeInputJSONDelta, PartialJSON: fragment,
			}}}, nil, nil
		case ir.CustomToolInputDelta:
			if !e.openTool || !e.openCustom {
				return nil, nil, fmt.Errorf("anthropic: CustomToolInputDelta on non-custom tool block")
			}
			var textStr string
			if err := json.Unmarshal(delta.Text, &textStr); err != nil {
				textStr = string(delta.Text)
			}
			e.toolParts = append(e.toolParts, textStr)
			return nil, nil, nil
		default:
			return nil, nil, fmt.Errorf("anthropic: ContentBlockDelta carries an unsupported delta %T", event.Delta)
		}
	case ir.ContentBlockStop:
		if !e.blockOpen || event.Index != e.openIndex {
			return nil, nil, fmt.Errorf("anthropic: ContentBlockStop out of grammar order")
		}
		if e.openRedacted {
			e.blockOpen = false
			e.openRedacted = false
			return []*StreamEvent{{Type: EventTypeContentBlockStop, Index: e.wireIndexAt(event.Index)}}, nil, nil
		}
		if e.openOmitted {
			e.blockOpen = false
			e.openOmitted = false
			e.omitted++
			return nil, nil, nil
		}
		if e.openTool {
			if e.openCustom {
				var fullInput string
				if len(e.toolParts) == 0 {
					fullInput = e.toolInput
				} else {
					fullInput = strings.Join(e.toolParts, "")
					if fullInput != e.toolInput {
						return nil, nil, fmt.Errorf("anthropic: custom tool input fragments do not match CustomToolUseBlock input")
					}
				}
				wrapped, _ := json.Marshal(map[string]string{"input": fullInput})
				events := []*StreamEvent{
					{Type: EventTypeContentBlockDelta, Index: e.wireIndexAt(event.Index), Delta: &StreamDelta{
						Type: DeltaTypeInputJSONDelta, PartialJSON: string(wrapped),
					}},
					{Type: EventTypeContentBlockStop, Index: e.wireIndexAt(event.Index)},
				}
				e.blockOpen = false
				e.openTool = false
				e.openCustom = false
				e.toolInput = ""
				e.toolParts = nil
				return events, nil, nil
			}
			if len(e.toolParts) == 0 {
				return e.toolStopWithSynthesizedDelta(e.wireIndexAt(event.Index)), nil, nil
			}
			if strings.Join(e.toolParts, "") != e.toolInput {
				return nil, nil, fmt.Errorf("anthropic: tool input fragments do not match ToolUseBlock input")
			}
		}
		if e.openThinking {
			var events []*StreamEvent
			if len(e.thinkingParts) == 0 && e.thinkingInput != "" {
				events = append(events, &StreamEvent{
					Type:  EventTypeContentBlockDelta,
					Index: e.wireIndexAt(event.Index),
					Delta: &StreamDelta{Type: DeltaTypeThinking, Thinking: e.thinkingInput},
				})
			}
			if !e.signatureSeen && e.thinkingSig != "" {
				events = append(events, &StreamEvent{
					Type:  EventTypeContentBlockDelta,
					Index: e.wireIndexAt(event.Index),
					Delta: &StreamDelta{Type: DeltaTypeSignature, Signature: e.thinkingSig},
				})
			}
			events = append(events, &StreamEvent{Type: EventTypeContentBlockStop, Index: e.wireIndexAt(event.Index)})
			e.blockOpen = false
			e.openThinking = false
			e.thinkingInput = ""
			e.thinkingSig = ""
			e.thinkingParts = nil
			return events, nil, nil
		}
		e.blockOpen = false
		e.openTool = false
		e.openCustom = false
		e.openThinking = false
		e.toolInput = ""
		e.toolParts = nil
		return []*StreamEvent{{Type: EventTypeContentBlockStop, Index: e.wireIndexAt(event.Index)}}, nil, nil
	case ir.MessageDelta:
		if !e.started || e.blockOpen || e.deltaSeen {
			return nil, nil, fmt.Errorf("anthropic: MessageDelta out of grammar order")
		}
		reason, seq, err := encodeStopReason(event.StopReason, event.StopSequence)
		if err != nil {
			return nil, nil, err
		}
		if err := ir.ValidateUsage(event.Usage); err != nil {
			return nil, nil, fmt.Errorf("anthropic: %w", err)
		}
		e.deltaSeen = true
		var stopDetails *StopDetailsWire
		if event.Resumption != nil {
			wireResumption, err := encodeResponseResumption(event.Resumption)
			if err != nil {
				return nil, nil, err
			}
			stopDetails = &StopDetailsWire{Type: reason, Resumption: wireResumption}
		}
		return []*StreamEvent{{Type: EventTypeMessageDelta, Delta: &StreamDelta{StopReason: reason, StopSequence: seq, StopDetails: stopDetails}, Usage: &UsageWire{
			InputTokens:              event.Usage.InputTokens,
			OutputTokens:             event.Usage.OutputTokens,
			CacheCreationInputTokens: event.Usage.CacheCreationInputTokens,
			CacheReadInputTokens:     event.Usage.CacheReadInputTokens,
		}}}, ir.CacheWriteUsageOmissions(event.Usage), nil
	case ir.MessageDone:
		if !e.deltaSeen {
			return nil, nil, fmt.Errorf("anthropic: MessageDone out of grammar order")
		}
		e.done = true
		return []*StreamEvent{{Type: EventTypeMessageStop}}, nil, nil
	default:
		return nil, nil, fmt.Errorf("anthropic: unknown event %T", ev)
	}
}

// wireIndexAt maps an IR block index onto the Anthropic wire index. A block
// that is omitted on encode still consumes an IR index, so the wire counter
// skips it and stays contiguous.
func (e *StreamEncoder) wireIndexAt(irIndex int) int {
	return irIndex - e.omitted
}

// omitBlock opens an IR block that has no Anthropic wire representation: the
// block's start emits nothing, any delta is rejected, and its stop advances
// the wire-index offset.
func (e *StreamEncoder) omitBlock(irIndex int) {
	e.nextIndex++
	e.blockOpen = true
	e.openTool = false
	e.openCustom = false
	e.openThinking = false
	e.openRedacted = false
	e.openOmitted = true
	e.openIndex = irIndex
}

func (e *StreamEncoder) toolStopWithSynthesizedDelta(index int) []*StreamEvent {
	wire := []*StreamEvent{
		{Type: EventTypeContentBlockDelta, Index: index, Delta: &StreamDelta{
			Type: DeltaTypeInputJSONDelta, PartialJSON: e.toolInput,
		}},
		{Type: EventTypeContentBlockStop, Index: index},
	}
	e.blockOpen = false
	e.openTool = false
	e.openThinking = false
	e.toolInput = ""
	e.toolParts = nil
	return wire
}

// isIRStringToken reports whether tok is an outer JSON string token, as the
// IR requires for tool inputs and partial fragments. The explicit quote
// check rejects null and other non-string tokens that json.Unmarshal into a
// string would otherwise silently accept as ""; the payload is never
// inspected.
func isIRStringToken(tok json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(tok))
	return trimmed != "" && trimmed[0] == '"'
}

// streamToolInput unwraps an IR tool_use input string token at the streaming
// boundary, rejecting non-string tokens before the existing verbatim unwrap.
func streamToolInput(tok json.RawMessage) (json.RawMessage, error) {
	if !isIRStringToken(tok) {
		return nil, fmt.Errorf("not an IR string token")
	}
	return inputFromIRString(tok)
}

func streamInputFragment(token json.RawMessage) (string, error) {
	if len(token) == 0 {
		return "", fmt.Errorf("partial_json is required")
	}
	if !isIRStringToken(token) {
		return "", fmt.Errorf("partial_json must be an IR string token")
	}
	var fragment string
	if err := json.Unmarshal(token, &fragment); err != nil {
		return "", fmt.Errorf("partial_json must be an IR JSON string token: %w", err)
	}
	return fragment, nil
}

// encodeStopReason maps an IR stop reason (with its conditional stop
// sequence) to the wire stop_reason/stop_sequence pair; it is the inverse of
// the non-streaming decodeStopReason (spec/01 s4).
func encodeStopReason(stop ir.StopReason, stopSequence string) (string, string, error) {
	switch stop {
	case ir.StopEndTurn:
		return StopReasonEndTurn, "", nil
	case ir.StopMaxTokens:
		return StopReasonMaxTokens, "", nil
	case ir.StopSequence:
		return StopReasonStopSequence, stopSequence, nil
	case ir.StopToolUse:
		return StopReasonToolUse, "", nil
	case ir.StopRefusal:
		return StopReasonRefusal, "", nil
	default:
		return "", "", fmt.Errorf("anthropic: stop reason %q has no Anthropic equivalent", stop)
	}
}
