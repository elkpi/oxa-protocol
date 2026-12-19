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
	if err := ir.ValidateUsage(&resp.Usage); err != nil {
		return nil, nil, err
	}
	switch terminal.Category {
	case ir.TerminalRequiresAction:
		if !ir.ClassifyToolCalls(resp.Content).Any {
			return nil, nil, fmt.Errorf("responses: requires_action terminal has no tool call block")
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
		// A refusal part would otherwise decode back as refusal (the decoder
		// gives refusal content priority when no error object is present); the
		// error object keeps the failed terminal stable across a round-trip.
		for _, block := range resp.Content {
			if _, ok := block.(ir.RefusalBlock); ok {
				out.Error = &ErrorWire{Code: "server_error", Message: ""}
				break
			}
		}
		return out, losses, nil
	}
	loss := ir.TerminalNotEncodableLoss(terminal)
	return nil, []ir.Loss{loss}, nil
}
