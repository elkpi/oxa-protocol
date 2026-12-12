package responses

import (
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeResponseWithTerminal is EncodeResponse with a non-document terminal
// companion (spec/11 N-R-11 extension). A category the face cannot represent
// is refused with one response.status loss and no response. The default
// EncodeResponse never reads a companion.
func EncodeResponseWithTerminal(resp *ir.Response, terminal *ir.Terminal, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("responses: nil response")
	}
	if terminal == nil {
		return EncodeResponse(resp, opts...)
	}
	if err := ir.ValidateTerminal(terminal, resp.StopReason); err != nil {
		return nil, nil, err
	}
	switch terminal.Category {
	case ir.TerminalRequiresAction:
		hasToolCall := false
		for _, b := range resp.Content {
			switch b.(type) {
			case ir.ToolUseBlock, ir.CustomToolUseBlock, ir.ApplyPatchToolUseBlock:
				hasToolCall = true
			}
		}
		if !hasToolCall {
			break
		}
		return EncodeResponse(resp, opts...)
	case ir.TerminalCompleted, ir.TerminalRefusal:
		return EncodeResponse(resp, opts...)
	case ir.TerminalIncomplete:
		if terminal.Native != "max_output_tokens" && terminal.Native != "content_filter" {
			break
		}
		planned := *resp
		planned.StopReason = ir.StopEndTurn
		out, losses, err := EncodeResponse(&planned, opts...)
		if err != nil {
			return nil, nil, err
		}
		out.Status = StatusIncomplete
		out.IncompleteDetails = &IncompleteWire{Reason: terminal.Native}
		return out, losses, nil
	case ir.TerminalFailed:
		planned := *resp
		planned.StopReason = ir.StopEndTurn
		out, losses, err := EncodeResponse(&planned, opts...)
		if err != nil {
			return nil, nil, err
		}
		out.Status = StatusFailed
		return out, losses, nil
	}
	loss := ir.TerminalNotEncodableLoss(terminal)
	return nil, []ir.Loss{loss}, nil
}
