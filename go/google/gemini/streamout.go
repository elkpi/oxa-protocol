package gemini

import (
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// StreamEncoder converts IR events into Gemini stream chunks (spec/18 §7).
type StreamEncoder struct {
	o *options

	id, model string
	started   bool
	finished  bool
	done      bool

	activeKind         string
	activeTool         *ir.ToolUseBlock
	toolSeen           bool
	activeIndex        int
	nextIndex          int
	signature          string
	signatureDeltaSeen bool
	toolFragments      []byte
	toolFragmentSeen   bool
	eventOrdinal       int
	citationLossSeen   bool
}

// NewStreamEncoder returns an encoder for Gemini stream chunks.
func NewStreamEncoder(opts ...Option) *StreamEncoder {
	return &StreamEncoder{o: newOptions(opts...)}
}

// Apply pushes one IR event and returns the chunks it produces.
func (e *StreamEncoder) Apply(ev ir.Event) ([]*Response, []ir.Loss, error) {
	_, isDone := ev.(ir.MessageDone)
	_, isStart := ev.(ir.MessageStart)
	if e.done || (e.finished && !isDone) {
		return nil, nil, fmt.Errorf("gemini: event applied after stream termination")
	}
	if !isStart && !isDone && !e.started {
		return nil, nil, fmt.Errorf("gemini: stream must start with message_start")
	}
	ordinal := e.eventOrdinal
	e.eventOrdinal++
	switch v := ev.(type) {
	case ir.MessageStart:
		if e.started {
			return nil, nil, fmt.Errorf("gemini: duplicate message_start")
		}
		e.started = true
		e.id = v.ID
		e.model = e.o.models.Map(v.Model)
		return nil, nil, nil
	case ir.ContentBlockStart:
		if e.activeKind != "" {
			return nil, nil, fmt.Errorf("gemini: block already open")
		}
		if v.Index != e.nextIndex {
			return nil, nil, fmt.Errorf("gemini: block index %d, want %d", v.Index, e.nextIndex)
		}
		if err := ir.ValidateBlockStandardFields(v.Block, fmt.Sprintf("events[%d].block", ordinal)); err != nil {
			return nil, nil, fmt.Errorf("gemini: %w", err)
		}
		e.activeIndex = v.Index
		e.signatureDeltaSeen = false
		e.toolFragments = e.toolFragments[:0]
		e.toolFragmentSeen = false
		e.citationLossSeen = false
		var blockLosses []ir.Loss
		var initialChunks []*Response
		switch b := v.Block.(type) {
		case ir.TextBlock:
			e.activeKind = "text"
			e.signature = b.Signature
			blockLosses = append(blockLosses, ir.PhaseOmissions(fmt.Sprintf("events[%d].block.phase", ordinal), b.Phase)...)
			if b.Text != "" {
				initialChunks = append(initialChunks, e.chunk(&Part{Text: stringPtr(b.Text)})...)
			}
		case ir.ThinkingBlock:
			e.activeKind = "thinking"
			e.signature = b.Signature
			blockLosses = append(blockLosses, ir.ThinkingKindOmissions(fmt.Sprintf("events[%d].block.kind", ordinal), b.Kind)...)
			if b.Thinking != "" {
				thought := true
				initialChunks = append(initialChunks, e.chunk(&Part{Text: stringPtr(b.Thinking), Thought: &thought})...)
			}
		case ir.CompactionItemBlock:
			if b.EncryptedContent == "" {
				return nil, nil, fmt.Errorf("gemini: compaction item encrypted_content is required")
			}
			e.activeKind = "drop"
			return nil, []ir.Loss{loss(fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic, ir.CompactionItemLossDetail)}, nil
		case ir.ToolUseBlock:
			if b.ID == "" || b.Name == "" {
				return nil, nil, fmt.Errorf("gemini: functionCall requires non-empty id and name")
			}
			e.activeKind = "tool"
			call := b
			e.activeTool = &call
			e.toolSeen = true
			e.signature = b.Signature
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported stream block %T", v.Block)
		}
		return initialChunks, blockLosses, nil
	case ir.ContentBlockDelta:
		if e.activeKind == "" || v.Index != e.activeIndex {
			return nil, nil, fmt.Errorf("gemini: delta does not match open block")
		}
		if e.activeKind == "drop" {
			return nil, nil, fmt.Errorf("gemini: compaction item does not accept deltas")
		}
		if e.signatureDeltaSeen {
			return nil, nil, fmt.Errorf("gemini: delta after signature_delta")
		}
		switch d := v.Delta.(type) {
		case ir.TextDelta:
			if e.activeKind != "text" {
				return nil, nil, fmt.Errorf("gemini: text delta on %s block", e.activeKind)
			}
			return e.chunk(&Part{Text: stringPtr(d.Text)}), nil, nil
		case ir.ThinkingDelta:
			if e.activeKind != "thinking" {
				return nil, nil, fmt.Errorf("gemini: thinking delta on %s block", e.activeKind)
			}
			thought := true
			return e.chunk(&Part{Text: stringPtr(d.Text), Thought: &thought}), nil, nil
		case ir.SignatureDelta:
			e.signatureDeltaSeen = true
			e.signature = d.Signature
			return nil, nil, nil
		case ir.InputJSONDelta:
			if e.activeKind != "tool" {
				return nil, nil, fmt.Errorf("gemini: input delta on %s block", e.activeKind)
			}
			var fragment string
			if err := json.Unmarshal(d.PartialJSON, &fragment); err != nil {
				return nil, nil, fmt.Errorf("gemini: input delta must be a JSON string token: %w", err)
			}
			e.toolFragments = append(e.toolFragments, fragment...)
			e.toolFragmentSeen = true
			return nil, nil, nil
		case ir.CitationDelta:
			if e.activeKind != "text" {
				return nil, nil, fmt.Errorf("gemini: citation delta on %s block", e.activeKind)
			}
			if e.citationLossSeen {
				return nil, nil, nil
			}
			e.citationLossSeen = true
			return nil, []ir.Loss{loss(fmt.Sprintf("events[%d].delta.citation", ordinal), "citations", ir.LossUnsupportedSemantic, "Gemini has no text citations field")}, nil
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported delta %T", v.Delta)
		}
	case ir.ContentBlockStop:
		if e.activeKind == "" || v.Index != e.activeIndex {
			return nil, nil, fmt.Errorf("gemini: stop does not match open block")
		}
		var chunks []*Response
		switch e.activeKind {
		case "text":
			if e.signature != "" {
				chunks = e.chunk(&Part{Text: stringPtr(""), ThoughtSignature: stringPtr(e.signature)})
			}
		case "thinking":
			if e.signature != "" {
				thought := true
				chunks = e.chunk(&Part{Text: stringPtr(""), Thought: &thought,
					ThoughtSignature: stringPtr(e.signature)})
			}
		case "tool":
			args, err := functionArgsFromIR(e.activeTool.Input)
			if err != nil {
				return nil, nil, err
			}
			if e.toolFragmentSeen && string(e.toolFragments) != string(args) {
				return nil, nil, fmt.Errorf("gemini: tool input does not match delta fragments")
			}
			call := &FunctionCall{Name: e.activeTool.Name, Args: args}
			if !e.o.isSyntheticID(e.activeTool.ID) {
				call.ID = e.activeTool.ID
			}
			part := &Part{FunctionCall: call}
			if e.signature != "" {
				part.ThoughtSignature = stringPtr(e.signature)
			}
			chunks = e.chunk(part)
		}
		e.activeKind = ""
		e.nextIndex++
		e.activeTool = nil
		e.signature = ""
		return chunks, nil, nil
	case ir.MessageDelta:
		if e.activeKind != "" {
			return nil, nil, fmt.Errorf("gemini: message_delta with an open block")
		}
		if e.o != nil && e.o.terminalFacts && v.Terminal != nil {
			if err := ir.ValidateTerminal(v.Terminal, v.StopReason); err != nil {
				return nil, nil, err
			}
			switch v.Terminal.Category {
			case ir.TerminalCompleted, ir.TerminalRefusal:
			case ir.TerminalRequiresAction:
				if !e.toolSeen {
					return nil, nil, fmt.Errorf("gemini: requires_action terminal has no retained call")
				}
			default:
				e.finished = true
				return nil, []ir.Loss{ir.TerminalNotEncodableLoss(v.Terminal)}, nil
			}
		}
		reason, losses, err := encodeFinishReason(v.StopReason, v.StopSequence)
		if err != nil {
			return nil, nil, err
		}
		usage, usageLosses, err := encodeUsage(v.Usage)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, usageLosses...)
		if v.Resumption != nil {
			if err := ir.ValidateResumption(v.Resumption); err != nil {
				return nil, nil, fmt.Errorf("gemini: %w", err)
			}
			losses = append(losses, loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail))
		}
		chunk := e.base()
		chunk.Candidates = []Candidate{{Index: 0, FinishReason: reason}}
		chunk.UsageMetadata = usage
		e.finished = true
		return []*Response{chunk}, losses, nil
	case ir.MessageDone:
		if !e.finished {
			return nil, nil, fmt.Errorf("gemini: message_done without message_delta")
		}
		e.done = true
		return nil, nil, nil
	}
	return nil, nil, fmt.Errorf("gemini: unsupported event %T", ev)
}

func (e *StreamEncoder) base() *Response {
	return &Response{ResponseID: e.id, ModelVersion: e.model}
}

func (e *StreamEncoder) chunk(part *Part) []*Response {
	chunk := e.base()
	chunk.Candidates = []Candidate{{Index: 0, Content: &Content{Role: "model", Parts: []Part{*part}}}}
	return []*Response{chunk}
}
