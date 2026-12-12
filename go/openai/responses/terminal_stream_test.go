package responses

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func streamTerminalDelta(t *testing.T, d *StreamDecoder) *ir.Terminal {
	t.Helper()
	if _, err := d.Feed(streamCreated("s", "m")); err != nil {
		t.Fatal(err)
	}
	events, err := d.Feed(&StreamEvent{Type: "response.failed", Response: &Response{
		ID: "s", Object: "response", Status: StatusFailed, Model: "m",
		Error: &ErrorWire{Code: "server_error", Message: "down"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if delta, ok := event.(ir.MessageDelta); ok {
			return delta.Terminal
		}
	}
	t.Fatal("no message delta")
	return nil
}

func TestStreamDecoderWithTerminalFactsAttachesFailed(t *testing.T) {
	terminal := streamTerminalDelta(t, NewStreamDecoder(WithTerminalFacts()))
	if terminal == nil || terminal.Category != ir.TerminalFailed || terminal.Native != "failed" {
		t.Fatalf("terminal = %+v", terminal)
	}
}

func TestStreamDecoderLegacyLeavesTerminalNil(t *testing.T) {
	if terminal := streamTerminalDelta(t, NewStreamDecoder()); terminal != nil {
		t.Fatalf("legacy terminal = %+v", terminal)
	}
}

func TestStreamEncoderWritesFailedTerminal(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	events, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopOther,
		Terminal:   &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 || len(events) != 1 || events[0].Type != EventTypeResponseFailed {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
	if events[0].Response == nil || events[0].Response.Status != StatusFailed {
		t.Fatalf("response = %+v", events[0].Response)
	}
}

func TestStreamEncoderRefusesCancelledToResponses(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	terminal := &ir.Terminal{Category: ir.TerminalCancelled, Native: "cancelled"}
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

func TestStreamEncoderLegacyIgnoresTerminal(t *testing.T) {
	e := NewStreamEncoder()
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	events, _, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Type != EventTypeResponseCompleted {
		t.Fatalf("events = %+v", events)
	}
}

func TestStreamEncoderWritesRequiresActionAsCompleted(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	events, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopToolUse,
		Terminal:   &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "completed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 || len(events) != 1 || events[0].Type != EventTypeResponseCompleted {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
}
