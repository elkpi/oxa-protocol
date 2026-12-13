package interactions

import (
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeResponseJSONWithTerminal is EncodeResponseJSON with a non-document
// terminal companion (spec/22 N-IX-13 extension). Refusal has no Interactions
// equivalent and is refused with one response.status loss and no document.
// The default EncodeResponseJSON never reads a companion.
func EncodeResponseJSONWithTerminal(resp *ir.Response, terminal *ir.Terminal, opts ...Option) (json.RawMessage, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("interactions: response id and model are required")
	}
	if terminal == nil {
		return EncodeResponseJSON(resp, opts...)
	}
	if err := ir.ValidateTerminal(terminal, resp.StopReason); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateUsage(&resp.Usage); err != nil {
		return nil, nil, err
	}
	switch terminal.Category {
	case ir.TerminalCompleted:
		return EncodeResponseJSON(resp, opts...)
	case ir.TerminalRequiresAction:
		calls := ir.ClassifyToolCalls(resp.Content)
		if !calls.Any {
			return nil, nil, fmt.Errorf("interactions: requires_action terminal has no tool call block")
		}
		if !calls.Function {
			break
		}
		return EncodeResponseJSON(resp, opts...)
	case ir.TerminalFailed, ir.TerminalCancelled, ir.TerminalBudgetExceeded, ir.TerminalIncomplete:
		// Call encodeResponseJSONWithStatus directly so the argument text
		// already encoded in the steps is written once and never re-parsed
		// (INV-1). The stop-reason to status validation still runs because
		// the shared function derives it from the stop reason, but the final
		// status token comes from the companion.
		planned := *resp
		if hasToolUseBlock(resp.Content) {
			planned.StopReason = ir.StopToolUse
		} else {
			planned.StopReason = ir.StopEndTurn
		}
		status := string(terminal.Category)
		if terminal.Category == ir.TerminalBudgetExceeded {
			// BUDGET_EXCEEDED is deprecated; budget exhaustion encodes as
			// INCOMPLETE (spec/22 N-IX-13).
			status = "incomplete"
		}
		return encodeResponseJSONWithStatus(&planned, status, opts...)
	}
	loss := ir.TerminalNotEncodableLoss(terminal)
	return nil, []ir.Loss{loss}, nil
}

func hasToolUseBlock(blocks []ir.Block) bool {
	for _, block := range blocks {
		if _, ok := block.(ir.ToolUseBlock); ok {
			return true
		}
	}
	return false
}
