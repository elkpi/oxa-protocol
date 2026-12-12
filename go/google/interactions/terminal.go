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
	switch terminal.Category {
	case ir.TerminalCompleted, ir.TerminalRequiresAction:
		return EncodeResponseJSON(resp, opts...)
	case ir.TerminalFailed, ir.TerminalCancelled, ir.TerminalBudgetExceeded, ir.TerminalIncomplete:
		planned := *resp
		if hasToolUseBlock(resp.Content) {
			planned.StopReason = ir.StopToolUse
		} else {
			planned.StopReason = ir.StopEndTurn
		}
		raw, losses, err := EncodeResponseJSON(&planned, opts...)
		if err != nil {
			return nil, nil, err
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(raw, &wire); err != nil {
			return nil, nil, err
		}
		status, err := json.Marshal(string(terminal.Category))
		if err != nil {
			return nil, nil, err
		}
		wire["status"] = status
		out, err := json.Marshal(wire)
		return out, losses, err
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
