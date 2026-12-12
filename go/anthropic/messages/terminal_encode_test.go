package messages

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestEncodeResponseWithTerminalOnanthropic(t *testing.T) {
	text := []ir.Block{ir.TextBlock{Text: "hi"}}
	completed := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: text,
		Terminal: &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"}}
	if out, _, err := EncodeResponseWithTerminal(completed, completed.Terminal); err != nil || out == nil {
		t.Fatalf("completed: %v %v", out, err)
	}

	refusal := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopRefusal,
		Content:  []ir.Block{ir.RefusalBlock{Refusal: "no"}},
		Terminal: &ir.Terminal{Category: ir.TerminalRefusal, Native: "refusal"}}
	if out, _, err := EncodeResponseWithTerminal(refusal, refusal.Terminal); err != nil || out == nil {
		t.Fatalf("refusal: %v %v", out, err)
	}

	failed := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopOther, Content: text,
		Terminal: &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}}
	out, losses, err := EncodeResponseWithTerminal(failed, failed.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		t.Fatalf("failed: out = %+v, want nil", out)
	}
	want := ir.TerminalNotEncodableLoss(failed.Terminal)
	if len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
}

func TestLegacyEncodeResponseIgnoresTerminalOnanthropic(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content:  []ir.Block{ir.TextBlock{Text: "hi"}},
		Terminal: &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}}
	out, losses, err := EncodeResponse(resp)
	if err != nil || out == nil || len(losses) != 0 {
		t.Fatalf("legacy: %v %v %+v", out, err, losses)
	}
}
