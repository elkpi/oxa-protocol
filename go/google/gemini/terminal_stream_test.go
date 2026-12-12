package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestStreamEncoderWithTerminalFactsRefusesFailedOnGemini(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	terminal := &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	events, losses, err := e.Apply(ir.MessageDelta{StopReason: ir.StopOther, Terminal: terminal})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v, want none", events)
	}
	want := ir.TerminalNotEncodableLoss(terminal)
	if len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
	done, _, err := e.Apply(ir.MessageDone{})
	if err != nil || len(done) != 0 {
		t.Fatalf("MessageDone after refusal: %+v %v", done, err)
	}
}

func TestStreamEncoderRejectsRequiresActionWithoutCallOnGemini(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	bad := ir.MessageDelta{
		StopReason: ir.StopToolUse,
		Terminal:   &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"},
	}
	if _, _, err := e.Apply(bad); err == nil {
		t.Fatal("requires_action without a retained call must be a structural error")
	}
	chunks, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"},
	})
	if err != nil || len(chunks) == 0 || len(losses) != 0 {
		t.Fatalf("corrected retry: chunks=%+v losses=%+v err=%v", chunks, losses, err)
	}
}

func TestStreamEncoderWritesRequiresActionWithCallOnGemini(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{
		ID: "c", Name: "f", Input: json.RawMessage(`"{}"`),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockDelta{Index: 0, Delta: ir.InputJSONDelta{
		PartialJSON: json.RawMessage(`"{}"`),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStop{Index: 0}); err != nil {
		t.Fatal(err)
	}
	chunks, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopToolUse,
		Terminal:   &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"},
	})
	if err != nil || len(losses) != 0 {
		t.Fatalf("chunks=%+v losses=%+v err=%v", chunks, losses, err)
	}
	found := false
	for _, chunk := range chunks {
		if len(chunk.Candidates) > 0 && chunk.Candidates[0].FinishReason == "STOP" {
			found = true
		}
	}
	if !found {
		t.Fatalf("chunks = %+v, want finishReason STOP", chunks)
	}
}

func TestStreamEncoderLegacyIgnoresTerminalOnGemini(t *testing.T) {
	e := NewStreamEncoder()
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	events, _, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"},
	})
	if err != nil || len(events) == 0 {
		t.Fatalf("legacy: %+v %v", events, err)
	}
}
