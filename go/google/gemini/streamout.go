package gemini

import (
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// StreamEncoder converts IR events into Gemini stream chunks (spec/18 §7).
type StreamEncoder struct {
	o *options

	id, model string
	started   bool
	finished  bool
	done      bool

	activeKind string
	activeTool *ir.ToolUseBlock
	signature  string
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
		switch b := v.Block.(type) {
		case ir.TextBlock:
			e.activeKind = "text"
			e.signature = b.Signature
		case ir.ThinkingBlock:
			e.activeKind = "thinking"
			e.signature = b.Signature
		case ir.ToolUseBlock:
			e.activeKind = "tool"
			call := b
			e.activeTool = &call
			e.signature = b.Signature
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported stream block %T", v.Block)
		}
		return nil, nil, nil
	case ir.ContentBlockDelta:
		if e.activeKind == "" {
			return nil, nil, fmt.Errorf("gemini: delta without an open block")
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
			if e.signature != "" {
				return nil, nil, fmt.Errorf("gemini: duplicate signature")
			}
			e.signature = d.Signature
			return nil, nil, nil
		case ir.InputJSONDelta, ir.CitationDelta:
			return nil, nil, nil
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported delta %T", v.Delta)
		}
	case ir.ContentBlockStop:
		if e.activeKind == "" {
			return nil, nil, fmt.Errorf("gemini: stop without an open block")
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
			call := &FunctionCall{Name: e.activeTool.Name, Args: e.activeTool.Input}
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
		e.activeTool = nil
		e.signature = ""
		return chunks, nil, nil
	case ir.MessageDelta:
		reason, losses, err := encodeFinishReason(v.StopReason, v.StopSequence)
		if err != nil {
			return nil, nil, err
		}
		usage, _, err := encodeUsage(v.Usage)
		if err != nil {
			return nil, nil, err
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
