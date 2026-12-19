package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestEncodeResponseWithTerminalOnGemini(t *testing.T) {
	text := []ir.Block{ir.TextBlock{Text: "hi"}}
	completedTerminal := &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"}
	completed := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: text}
	if out, _, err := EncodeResponseWithTerminal(completed, completedTerminal); err != nil || out == nil {
		t.Fatalf("completed: %v %v", out, err)
	}

	refusalTerminal := &ir.Terminal{Category: ir.TerminalRefusal, Native: "refusal"}
	refusal := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopRefusal,
		Content: []ir.Block{ir.RefusalBlock{Refusal: "no"}}}
	if out, _, err := EncodeResponseWithTerminal(refusal, refusalTerminal); err != nil || out == nil {
		t.Fatalf("refusal: %v %v", out, err)
	}

	failedTerminal := &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	failed := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopOther, Content: text}
	out, losses, err := EncodeResponseWithTerminal(failed, failedTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		t.Fatalf("failed: out = %+v, want nil", out)
	}
	want := ir.TerminalNotEncodableLoss(failedTerminal)
	if len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
}

func TestEncodeResponseWithTerminalRequiresRetainedCallOnGemini(t *testing.T) {
	terminal := &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"}

	noCall := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse,
		Content: []ir.Block{ir.TextBlock{Text: "no calls"}}}
	if _, _, err := EncodeResponseWithTerminal(noCall, terminal); err == nil {
		t.Fatal("requires_action without a call block must be a structural error")
	}

	for name, block := range map[string]ir.Block{
		"custom":      ir.CustomToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"x"`)},
		"apply patch": ir.ApplyPatchToolUseBlock{ID: "p", Status: ir.ApplyPatchCallCompleted, Operation: ir.ApplyPatchDeleteFileOperation{Path: "a"}},
	} {
		t.Run(name, func(t *testing.T) {
			resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse, Content: []ir.Block{block}}
			out, losses, err := EncodeResponseWithTerminal(resp, terminal)
			if err != nil {
				t.Fatal(err)
			}
			if out != nil {
				t.Fatalf("out = %+v, want nil", out)
			}
			if want := ir.TerminalNotEncodableLoss(terminal); len(losses) != 1 || losses[0] != want {
				t.Fatalf("losses = %+v, want %+v", losses, want)
			}
		})
	}

	withCall := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse,
		Content: []ir.Block{ir.ToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"{}"`)}}}
	out, losses, err := EncodeResponseWithTerminal(withCall, terminal)
	if err != nil || out == nil {
		t.Fatalf("with call: out=%+v losses=%+v err=%v", out, losses, err)
	}
	for _, loss := range losses {
		if loss.Path == "response.status" {
			t.Fatalf("unexpected terminal refusal: %+v", losses)
		}
	}
	if len(out.Candidates) == 0 || out.Candidates[0].FinishReason != "STOP" {
		t.Fatalf("candidates = %+v", out.Candidates)
	}
}

func TestLegacyEncodeResponseOnGemini(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "hi"}}}
	out, losses, err := EncodeResponse(resp)
	if err != nil || out == nil || len(losses) != 0 {
		t.Fatalf("legacy: %v %v %+v", out, err, losses)
	}
}
