package messages

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestEncodeResponseWithTerminalOnAnthropic(t *testing.T) {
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

func TestLegacyEncodeResponseOnAnthropic(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "hi"}}}
	out, losses, err := EncodeResponse(resp)
	if err != nil || out == nil || len(losses) != 0 {
		t.Fatalf("legacy: %v %v %+v", out, err, losses)
	}
}
