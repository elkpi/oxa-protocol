package ir

import "fmt"

// TerminalCategory is the normalized class of a native response terminal
// state. Closed set (spec/01 §4.1).
type TerminalCategory string

const (
	TerminalCompleted      TerminalCategory = "completed"
	TerminalRequiresAction TerminalCategory = "requires_action"
	TerminalIncomplete     TerminalCategory = "incomplete"
	TerminalFailed         TerminalCategory = "failed"
	TerminalCancelled      TerminalCategory = "cancelled"
	TerminalBudgetExceeded TerminalCategory = "budget_exceeded"
	TerminalRefusal        TerminalCategory = "refusal"
)

// Terminal is non-document companion data for an explicit response entry: the
// native terminal state the source carried. It is never serialized into IR
// JSON, and default entries neither return nor infer it (spec/01 §4.1).
type Terminal struct {
	Category TerminalCategory
	// Native is the recognized source token: "max_output_tokens" or
	// "content_filter" for a Responses incomplete reason, otherwise the native
	// status. It is empty when no token was recognized.
	Native string
}

// ToolCallPresence classifies the tool-call block forms present in content.
// Any covers all three forms; FunctionLike covers ordinary and custom calls;
// Function covers only ordinary function calls.
type ToolCallPresence struct {
	Any          bool
	FunctionLike bool
	Function     bool
}

// ClassifyToolCalls reports which tool-call block forms occur in blocks.
func ClassifyToolCalls(blocks []Block) ToolCallPresence {
	var presence ToolCallPresence
	for _, block := range blocks {
		switch block.(type) {
		case ToolUseBlock:
			presence.Any = true
			presence.FunctionLike = true
			presence.Function = true
		case CustomToolUseBlock:
			presence.Any = true
			presence.FunctionLike = true
		case ApplyPatchToolUseBlock:
			presence.Any = true
		}
	}
	return presence
}

// TerminalNotEncodableLoss is the single refusal loss of a terminal state the
// target face cannot represent (spec/02 §4.2). The detail carries only the
// closed-set category, never an upstream message.
func TerminalNotEncodableLoss(terminal *Terminal) Loss {
	return Loss{
		Path:   "response.status",
		Field:  "status",
		Reason: LossUnsupportedSemantic,
		Detail: fmt.Sprintf("terminal state %q has no equivalent on the target face", terminal.Category),
	}
}

// ValidateTerminal reports a structural error when a terminal companion
// disagrees with its response's stop reason (spec/01 §4.1).
func ValidateTerminal(terminal *Terminal, stop StopReason) error {
	if terminal == nil {
		return nil
	}
	ok := false
	switch terminal.Category {
	case TerminalCompleted:
		ok = stop == StopEndTurn
	case TerminalRequiresAction:
		ok = stop == StopToolUse
	case TerminalRefusal:
		ok = stop == StopRefusal
	case TerminalIncomplete:
		switch terminal.Native {
		case "max_output_tokens":
			ok = stop == StopMaxTokens
		case "content_filter":
			ok = stop == StopOther
		default:
			ok = stop == StopMaxTokens || stop == StopOther
		}
	case TerminalFailed, TerminalCancelled, TerminalBudgetExceeded:
		ok = stop == StopOther
	}
	if !ok {
		return fmt.Errorf("ir: terminal category %q does not match stop reason %q", terminal.Category, stop)
	}
	return nil
}
