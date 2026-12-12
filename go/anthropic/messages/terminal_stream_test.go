package messages

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestStreamEncoderWithTerminalFactsRefusesFailedOnmessages(t *testing.T) {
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
	// MessageDone after a refused terminal is out of grammar order because
	// no valid delta was committed; the caller must retry with a corrected
	// terminal first.
	_, _, err = e.Apply(ir.MessageDone{})
	if err == nil {
		t.Fatal("MessageDone after refused terminal must fail (no delta committed)")
	}
}

func TestStreamEncoderLegacyIgnoresTerminalOnmessages(t *testing.T) {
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

func TestStreamEncoderTerminalRetryAfterMismatch(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	bad := ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"},
	}
	if _, _, err := e.Apply(bad); err == nil {
		t.Fatal("mismatched terminal must be rejected")
	}
	good := ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"},
	}
	events, losses, err := e.Apply(good)
	if err != nil {
		t.Fatalf("corrected retry must succeed: %v", err)
	}
	if len(events) == 0 || len(losses) != 0 {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
	done, _, err := e.Apply(ir.MessageDone{})
	if err != nil || len(done) == 0 {
		t.Fatalf("MessageDone after corrected retry must emit stop: %+v %v", done, err)
	}
}
