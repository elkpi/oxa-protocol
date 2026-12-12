package messages

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type customStreamFilter struct {
	phase        int
	nextIndex    int
	outputIndex  int
	open         bool
	custom       bool
	atomic       bool
	input        string
	fragments    []string
	dropped      bool
	functionSeen bool
	eventNumber  int
}

func (f *customStreamFilter) filter(ev ir.Event) (ir.Event, []ir.Loss, error) {
	eventNumber := f.eventNumber
	f.eventNumber++
	fail := func() (ir.Event, []ir.Loss, error) {
		return nil, nil, fmt.Errorf("custom stream filter: invalid IR event grammar/index")
	}
	switch e := ev.(type) {
	case ir.MessageStart:
		if f.phase != 0 {
			return fail()
		}
		f.phase = 1
		return e, nil, nil
	case ir.ContentBlockStart:
		if f.phase != 1 || f.open || e.Index != f.nextIndex {
			return fail()
		}
		f.open = true
		f.nextIndex++
		f.custom = false
		f.atomic = false
		if b, ok := e.Block.(ir.CustomToolUseBlock); ok {
			if b.ID == "" || b.Name == "" || len(b.Input) == 0 || b.Input[0] != '"' {
				return fail()
			}
			f.functionSeen = true
			e.Index = f.outputIndex
			return e, nil, nil
		}
		if _, ok := e.Block.(ir.WebSearchCallBlock); ok {
			f.atomic = true
			return nil, []ir.Loss{{Path: fmt.Sprintf("events[%d].block", eventNumber), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Responses web_search_call has no Anthropic equivalent"}}, nil
		}
		if _, ok := e.Block.(ir.EncryptedContentBlock); ok {
			f.atomic = true
			return nil, []ir.Loss{{Path: fmt.Sprintf("events[%d].block", eventNumber), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: ir.EncryptedContentLossDetail}}, nil
		}
		if b, ok := e.Block.(ir.ApplyPatchToolUseBlock); ok {
			if b.ID == "" || b.Status == "" || b.Operation == nil {
				return fail()
			}
			f.atomic = true
			f.dropped = true
			f.fragments = nil
			return nil, []ir.Loss{{Path: fmt.Sprintf("events[%d].block", eventNumber), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "apply_patch tool calls are not supported by this target profile"}}, nil
		}
		if b, ok := e.Block.(ir.ApplyPatchToolResultBlock); ok {
			if b.ToolUseID == "" || b.Status == "" {
				return fail()
			}
			f.atomic = true
			f.dropped = true
			f.fragments = nil
			return nil, []ir.Loss{{Path: fmt.Sprintf("events[%d].block", eventNumber), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "apply_patch tool results are not supported by this target profile"}}, nil
		}
		if _, ok := e.Block.(ir.ToolUseBlock); ok {
			f.functionSeen = true
		}
		e.Index = f.outputIndex
		return e, nil, nil
	case ir.ContentBlockDelta:
		if f.phase != 1 || !f.open || e.Index != f.nextIndex-1 {
			return fail()
		}
		if f.atomic {
			return fail()
		}
		if f.custom {
			d, ok := e.Delta.(ir.CustomToolInputDelta)
			if !ok || len(d.Text) == 0 || d.Text[0] != '"' {
				return fail()
			}
			var part string
			if err := json.Unmarshal(d.Text, &part); err != nil {
				return nil, nil, err
			}
			f.fragments = append(f.fragments, part)
			return nil, nil, nil
		}
		e.Index = f.outputIndex
		return e, nil, nil
	case ir.ContentBlockStop:
		if f.phase != 1 || !f.open || e.Index != f.nextIndex-1 {
			return fail()
		}
		f.open = false
		if f.atomic {
			f.atomic = false
			return nil, nil, nil
		}
		if f.custom {
			if len(f.fragments) > 0 && strings.Join(f.fragments, "") != f.input {
				return nil, nil, fmt.Errorf("custom stream filter: input fragment mismatch")
			}
			f.custom = false
			return nil, nil, nil
		}
		e.Index = f.outputIndex
		f.outputIndex++
		return e, nil, nil
	case ir.MessageDelta:
		if f.phase != 1 || f.open {
			return fail()
		}
		f.phase = 2
		if f.dropped && !f.functionSeen && e.StopReason == ir.StopToolUse {
			e.StopReason = ir.StopEndTurn
			return e, []ir.Loss{{Path: "stop_reason", Field: "stop_reason", Reason: ir.LossDegraded, Detail: "custom calls were dropped; tool_use normalized to end_turn"}}, nil
		}
		return e, nil, nil
	case ir.MessageDone:
		if f.phase != 2 {
			return fail()
		}
		f.phase = 3
		return e, nil, nil
	default:
		return nil, nil, fmt.Errorf("custom stream filter: unsupported event %T", ev)
	}
}

func (e *StreamEncoder) Apply(ev ir.Event) ([]*StreamEvent, []ir.Loss, error) {
	if e.terminalRefused {
		if _, ok := ev.(ir.MessageDone); ok {
			e.done = true
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("messages: event after a refused terminal")
	}
	if start, ok := ev.(ir.ContentBlockStart); ok {
		if ir.ClassifyToolCalls([]ir.Block{start.Block}).Any {
			e.callBlocksSeen = true
		}
	}
	// Validate the terminal companion before the custom filter advances its
	// phase, so a rejected terminal can be retried (spec/20 §2.2).
	if e.terminalFacts {
		if delta, ok := ev.(ir.MessageDelta); ok && delta.Terminal != nil {
			if err := ir.ValidateTerminal(delta.Terminal, delta.StopReason); err != nil {
				return nil, nil, err
			}
			switch delta.Terminal.Category {
			case ir.TerminalCompleted, ir.TerminalRefusal:
			case ir.TerminalRequiresAction:
				if !e.callBlocksSeen {
					return nil, nil, fmt.Errorf("messages: requires_action terminal has no call block")
				}
				if !e.toolSeen {
					e.terminalRefused = true
					return nil, []ir.Loss{ir.TerminalNotEncodableLoss(delta.Terminal)}, nil
				}
			default:
				e.terminalRefused = true
				return nil, []ir.Loss{ir.TerminalNotEncodableLoss(delta.Terminal)}, nil
			}
		}
	}
	// Every IR event fed to the encoder advances the ordinal, including the
	// ones the custom filter consumes below, so it stays the event's index.
	e.ordinal++
	filtered, losses, err := e.customFilter.filter(ev)
	if err != nil {
		return nil, nil, err
	}
	if filtered == nil {
		return nil, losses, nil
	}
	out, other, err := e.apply(filtered)
	if err != nil {
		return nil, nil, err
	}
	return out, append(losses, other...), nil
}
