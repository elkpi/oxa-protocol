package interactions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func interactionsResponseIR(stop ir.StopReason, blocks ...ir.Block) *ir.Response {
	if len(blocks) == 0 {
		blocks = []ir.Block{ir.TextBlock{Text: "hi"}}
	}
	return &ir.Response{ID: "r", Model: "m", StopReason: stop, Content: blocks}
}

func statusOf(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	status, _ := obj["status"].(string)
	return status
}

func TestEncodeResponseJSONWithTerminalWritesNativeStatuses(t *testing.T) {
	cases := []struct {
		name     string
		stop     ir.StopReason
		blocks   []ir.Block
		terminal *ir.Terminal
		status   string
		refused  bool
	}{
		{"completed", ir.StopEndTurn, nil, &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"}, "completed", false},
		{"requires action", ir.StopToolUse, []ir.Block{ir.ToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"{}"`)}}, &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"}, "requires_action", false},
		{"failed", ir.StopOther, nil, &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}, "failed", false},
		{"cancelled", ir.StopOther, nil, &ir.Terminal{Category: ir.TerminalCancelled, Native: "cancelled"}, "cancelled", false},
		{"budget exceeded", ir.StopOther, nil, &ir.Terminal{Category: ir.TerminalBudgetExceeded, Native: "budget_exceeded"}, "budget_exceeded", false},
		{"incomplete", ir.StopMaxTokens, nil, &ir.Terminal{Category: ir.TerminalIncomplete, Native: "incomplete"}, "incomplete", false},
		{"refusal refuses", ir.StopRefusal, []ir.Block{ir.RefusalBlock{Refusal: "no"}}, &ir.Terminal{Category: ir.TerminalRefusal, Native: "refusal"}, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := interactionsResponseIR(tc.stop, tc.blocks...)
			raw, losses, err := EncodeResponseJSONWithTerminal(resp, tc.terminal)
			if err != nil {
				t.Fatal(err)
			}
			if tc.refused {
				if raw != nil {
					t.Fatalf("raw = %s, want nil", raw)
				}
				want := ir.TerminalNotEncodableLoss(tc.terminal)
				if len(losses) != 1 || losses[0] != want {
					t.Fatalf("losses = %+v, want %+v", losses, want)
				}
				return
			}
			if got := statusOf(t, raw); got != tc.status {
				t.Fatalf("status = %q, want %q", got, tc.status)
			}
		})
	}
}

func TestEncodeResponseJSONWithTerminalRejectsCategoryMismatch(t *testing.T) {
	resp := interactionsResponseIR(ir.StopEndTurn)
	_, _, err := EncodeResponseJSONWithTerminal(resp, &ir.Terminal{Category: ir.TerminalFailed})
	if err == nil {
		t.Fatal("want a structural error")
	}
}

func TestLegacyEncodeResponseJSONIgnoresTerminal(t *testing.T) {
	resp := interactionsResponseIR(ir.StopEndTurn)
	resp.Terminal = &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	raw, losses, err := EncodeResponseJSON(resp)
	if err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, raw); got != "completed" || len(losses) != 0 {
		t.Fatalf("status = %q losses = %+v", got, losses)
	}
}
