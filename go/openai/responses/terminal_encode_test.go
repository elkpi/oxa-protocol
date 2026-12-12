package responses

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func terminalResponseIR(stop ir.StopReason, blocks ...ir.Block) *ir.Response {
	if len(blocks) == 0 {
		blocks = []ir.Block{ir.TextBlock{Text: "hi"}}
	}
	return &ir.Response{ID: "r", Model: "m", StopReason: stop, Content: blocks}
}

func TestEncodeResponseWithTerminalWritesNativeStatuses(t *testing.T) {
	cases := []struct {
		name     string
		stop     ir.StopReason
		terminal *ir.Terminal
		status   string
		reason   string
		code     string
		refused  bool
	}{
		{"completed", ir.StopEndTurn, &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"}, StatusCompleted, "", "", false},
		{"requires action", ir.StopToolUse, &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"}, StatusCompleted, "", "", false},
		{"incomplete max tokens", ir.StopMaxTokens, &ir.Terminal{Category: ir.TerminalIncomplete, Native: "max_output_tokens"}, StatusIncomplete, "max_output_tokens", "", false},
		{"incomplete content filter", ir.StopOther, &ir.Terminal{Category: ir.TerminalIncomplete, Native: "content_filter"}, StatusIncomplete, "content_filter", "", false},
		{"failed", ir.StopOther, &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}, StatusFailed, "", "", false},
		{"refusal", ir.StopRefusal, &ir.Terminal{Category: ir.TerminalRefusal, Native: "refusal"}, StatusFailed, "", ErrorCodeRefusal, false},
		{"cancelled refuses", ir.StopOther, &ir.Terminal{Category: ir.TerminalCancelled, Native: "cancelled"}, "", "", "", true},
		{"budget refuses", ir.StopOther, &ir.Terminal{Category: ir.TerminalBudgetExceeded, Native: "budget_exceeded"}, "", "", "", true},
		{"unknown incomplete reason refuses", ir.StopOther, &ir.Terminal{Category: ir.TerminalIncomplete, Native: ""}, "", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := terminalResponseIR(tc.stop)
			if tc.stop == ir.StopToolUse {
				resp.Content = []ir.Block{ir.ToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"{}"`)}}
			}
			if tc.stop == ir.StopRefusal {
				resp.Content = []ir.Block{ir.RefusalBlock{Refusal: "no"}}
			}
			out, losses, err := EncodeResponseWithTerminal(resp, tc.terminal)
			if err != nil {
				t.Fatal(err)
			}
			if tc.refused {
				if out != nil {
					t.Fatalf("out = %+v, want nil", out)
				}
				want := ir.TerminalNotEncodableLoss(tc.terminal)
				if len(losses) != 1 || losses[0] != want {
					t.Fatalf("losses = %+v, want %+v", losses, want)
				}
				return
			}
			if out == nil || out.Status != tc.status {
				t.Fatalf("out = %+v, want status %q", out, tc.status)
			}
			if tc.reason != "" && (out.IncompleteDetails == nil || out.IncompleteDetails.Reason != tc.reason) {
				t.Fatalf("incomplete = %+v", out.IncompleteDetails)
			}
			if tc.code != "" && (out.Error == nil || out.Error.Code != tc.code) {
				t.Fatalf("error = %+v", out.Error)
			}
		})
	}
}

func TestEncodeResponseWithTerminalRejectsCategoryMismatch(t *testing.T) {
	resp := terminalResponseIR(ir.StopToolUse, ir.ToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"{}"`)})
	_, _, err := EncodeResponseWithTerminal(resp, &ir.Terminal{Category: ir.TerminalCompleted})
	if err == nil {
		t.Fatal("want a structural error")
	}
}

func TestLegacyEncodeResponseIgnoresTerminal(t *testing.T) {
	resp := terminalResponseIR(ir.StopEndTurn)
	resp.Terminal = &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	out, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusCompleted || len(losses) != 0 {
		t.Fatalf("out = %+v losses = %+v", out, losses)
	}
}

func TestEncodeResponseWithTerminalRefusesRequiresActionWithoutCalls(t *testing.T) {
	// requires_action promises the caller a tool call to handle. Without any
	// retained call the terminal is refused rather than written as a success.
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse,
		Content: []ir.Block{ir.TextBlock{Text: "no calls"}}}
	terminal := &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "completed"}
	out, losses, err := EncodeResponseWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		t.Fatalf("out = %+v, want nil", out)
	}
	want := ir.TerminalNotEncodableLoss(terminal)
	if len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
}
