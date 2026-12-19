package chatcompletions

import (
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeResponseWithTerminal is EncodeResponse with a non-document terminal
// companion. This face has no native carrier for non-completed terminals, so
// only completed, requires_action, and refusal delegate; every other category
// is refused with one response.status loss and no response. The default
// EncodeResponse never reads a companion.
func EncodeResponseWithTerminal(resp *ir.Response, terminal *ir.Terminal, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("chatcompletions: nil response")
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
		calls := ir.ClassifyToolCalls(resp.Content)
		if !calls.Any {
			return nil, nil, fmt.Errorf("chatcompletions: requires_action terminal has no tool call block")
		}
		if !calls.FunctionLike {
			break
		}
		return EncodeResponse(resp, opts...)
	case ir.TerminalCompleted, ir.TerminalRefusal:
		return EncodeResponse(resp, opts...)
	}
	loss := ir.TerminalNotEncodableLoss(terminal)
	return nil, []ir.Loss{loss}, nil
}
