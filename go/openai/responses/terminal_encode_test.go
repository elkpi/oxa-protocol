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

func TestLegacyEncodeResponse(t *testing.T) {
	resp := terminalResponseIR(ir.StopEndTurn)
	out, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusCompleted || len(losses) != 0 {
		t.Fatalf("out = %+v losses = %+v", out, losses)
	}
}

func TestEncodeResponseWithTerminalRejectsRequiresActionWithoutCalls(t *testing.T) {
	// requires_action promises the caller a tool call to handle. An IR
	// response with no call block at all is structurally invalid.
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse,
		Content: []ir.Block{ir.TextBlock{Text: "no calls"}}}
	terminal := &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "completed"}
	if _, _, err := EncodeResponseWithTerminal(resp, terminal); err == nil {
		t.Fatal("requires_action without a call block must be a structural error")
	}
}

func TestFailedTerminalWithRefusalBodyRoundTripsAsFailed(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopOther, Content: []ir.Block{ir.RefusalBlock{Refusal: "no"}}}
	out, _, err := EncodeResponseWithTerminal(resp, &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	if out == nil || out.Status != StatusFailed {
		t.Fatalf("out = %+v, want status failed", out)
	}
	if out.Error == nil || out.Error.Code != "server_error" {
		t.Fatalf("error = %+v, want server_error", out.Error)
	}
	_, terminal, _, err := DecodeResponseWithTerminal(out)
	if err != nil {
		t.Fatal(err)
	}
	if terminal == nil || terminal.Category != ir.TerminalFailed {
		t.Fatalf("terminal = %+v, want failed", terminal)
	}
}

func TestEncodeResponseWithTerminalRejectsInvalidUsage(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "x"}}, Usage: ir.Usage{InputTokens: -1}}
	if _, _, err := EncodeResponseWithTerminal(resp, &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"}); err == nil {
		t.Fatal("want usage error")
	}
}
