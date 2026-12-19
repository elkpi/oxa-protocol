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
		{"budget exceeded", ir.StopOther, nil, &ir.Terminal{Category: ir.TerminalBudgetExceeded, Native: "budget_exceeded"}, "incomplete", false},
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

func TestEncodeResponseJSONWithTerminalRequiresRetainedCall(t *testing.T) {
	terminal := &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"}

	noCall := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse,
		Content: []ir.Block{ir.TextBlock{Text: "no calls"}}}
	if _, _, err := EncodeResponseJSONWithTerminal(noCall, terminal); err == nil {
		t.Fatal("requires_action without a call block must be a structural error")
	}

	for name, block := range map[string]ir.Block{
		"custom":      ir.CustomToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"x"`)},
		"apply patch": ir.ApplyPatchToolUseBlock{ID: "p", Status: ir.ApplyPatchCallCompleted, Operation: ir.ApplyPatchDeleteFileOperation{Path: "a"}},
	} {
		t.Run(name, func(t *testing.T) {
			resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse, Content: []ir.Block{block}}
			raw, losses, err := EncodeResponseJSONWithTerminal(resp, terminal)
			if err != nil {
				t.Fatal(err)
			}
			if raw != nil {
				t.Fatalf("raw = %s, want nil", raw)
			}
			if want := ir.TerminalNotEncodableLoss(terminal); len(losses) != 1 || losses[0] != want {
				t.Fatalf("losses = %+v, want %+v", losses, want)
			}
		})
	}
}

func TestLegacyEncodeResponseJSON(t *testing.T) {
	resp := interactionsResponseIR(ir.StopEndTurn)
	raw, losses, err := EncodeResponseJSON(resp)
	if err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, raw); got != "completed" || len(losses) != 0 {
		t.Fatalf("status = %q losses = %+v", got, losses)
	}
}

func TestEncodeResponseJSONWithTerminalPreservesArgumentBytes(t *testing.T) {
	// The exact argument bytes survive (INV-1) even when the terminal
	// companion overrides the status token on the encoded wire.
	arg := json.RawMessage(`"{\"q\":\"<x>&\",\"n\":1.00}" `)
	for _, tc := range []struct {
		category ir.TerminalCategory
		stop     ir.StopReason
		status   string
	}{
		{ir.TerminalFailed, ir.StopOther, "failed"},
		{ir.TerminalCancelled, ir.StopOther, "cancelled"},
		{ir.TerminalIncomplete, ir.StopMaxTokens, "incomplete"},
		{ir.TerminalBudgetExceeded, ir.StopOther, "incomplete"},
	} {
		t.Run(string(tc.category), func(t *testing.T) {
			resp := &ir.Response{ID: "r", Model: "m", StopReason: tc.stop,
				Content: []ir.Block{ir.ToolUseBlock{ID: "c", Name: "f", Input: arg}},
			}
			terminal := &ir.Terminal{Category: tc.category, Native: string(tc.category)}
			raw, _, err := EncodeResponseJSONWithTerminal(resp, terminal)
			if err != nil {
				t.Fatal(err)
			}
			var obj struct {
				Steps []struct {
					Arguments json.RawMessage `json:"arguments"`
				} `json:"steps"`
				Status string `json:"status"`
			}
			if err := json.Unmarshal(raw, &obj); err != nil {
				t.Fatal(err)
			}
			if obj.Status != tc.status {
				t.Fatalf("status = %q, want %q", obj.Status, tc.status)
			}
			if len(obj.Steps) == 0 || obj.Steps[0].Arguments == nil {
				t.Fatalf("steps = %+v", obj.Steps)
			}
			// The exact raw argument bytes from the IR must survive the
			// encode without re-escaping (INV-1).
			want := `{"q":"<x>&","n":1.00}`
			got := string(obj.Steps[0].Arguments)
			if got != want {
				t.Fatalf("argument bytes changed: got %s (%x), want %s (%x)", got, got, want, want)
			}
		})
	}
}

func TestEncodeResponseJSONWithTerminalWritesIncompleteForBudget(t *testing.T) {
	resp := interactionsResponseIR(ir.StopOther)
	raw, losses, err := EncodeResponseJSONWithTerminal(resp, &ir.Terminal{
		Category: ir.TerminalBudgetExceeded,
		Native:   "budget_exceeded",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 || statusOf(t, raw) != "incomplete" {
		t.Fatalf("raw = %s losses = %+v", raw, losses)
	}
}
