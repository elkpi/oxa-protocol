package responses

import (
	"encoding/json"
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

func TestStreamEncoderWritesRequiresActionWithCall(t *testing.T) {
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

func TestStreamEncoderRejectsRequiresActionWithoutCall(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	bad := ir.MessageDelta{
		StopReason: ir.StopToolUse,
		Terminal:   &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "completed"},
	}
	if _, _, err := e.Apply(bad); err == nil {
		t.Fatal("requires_action without a retained call must be a structural error")
	}
	// The rejected delta leaves the stream position unchanged for retry.
	events, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"},
	})
	if err != nil {
		t.Fatalf("corrected retry: %v", err)
	}
	if len(losses) != 0 || len(events) != 1 || events[0].Type != EventTypeResponseCompleted {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
}

func TestStreamDecoderDefaultKeepsLegacyStatusProjection(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.Feed(streamCreated("s", "m")); err != nil {
		t.Fatal(err)
	}
	events, err := d.Feed(&StreamEvent{Type: EventTypeResponseFailed, Response: &Response{
		ID: "s", Object: "response", Status: StatusCompleted, Model: "m", Output: []OutputItem{},
	}})
	if err != nil {
		t.Fatalf("default decoder must keep the legacy projection: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v, want MessageDelta and MessageDone", events)
	}
	delta, ok := events[0].(ir.MessageDelta)
	if !ok || delta.StopReason != ir.StopEndTurn || delta.Terminal != nil {
		t.Fatalf("delta = %+v", events[0])
	}
}

func TestStreamDecoderRejectsEventTypeStatusMismatch(t *testing.T) {
	for _, tc := range []struct {
		eventType string
		status    string
	}{
		{"response.failed", StatusCompleted},
		{"response.incomplete", StatusCompleted},
		{"response.completed", "queued"},
	} {
		t.Run(tc.eventType+"/"+tc.status, func(t *testing.T) {
			d := NewStreamDecoder(WithTerminalFacts())
			if _, err := d.Feed(streamCreated("s", "m")); err != nil {
				t.Fatal(err)
			}
			_, err := d.Feed(&StreamEvent{Type: tc.eventType, Response: &Response{
				ID: "s", Object: "response", Status: tc.status, Model: "m", Output: []OutputItem{},
			}})
			if err == nil {
				t.Fatalf("%s with status %q: want a structural error", tc.eventType, tc.status)
			}
			if d.Losses() != nil && len(d.Losses()) > 0 {
				t.Fatalf("rejected terminal must not commit losses: %+v", d.Losses())
			}
			// A corrected terminal can still be accepted.
			var good string
			switch tc.eventType {
			case "response.failed":
				good = StatusFailed
			case "response.incomplete":
				good = StatusIncomplete
			default:
				good = StatusCompleted
			}
			events, err := d.Feed(&StreamEvent{Type: tc.eventType, Response: &Response{
				ID: "s", Object: "response", Status: good, Model: "m", Output: []OutputItem{},
			}})
			if err != nil {
				t.Fatalf("corrected retry must succeed: %v", err)
			}
			if terminal := events[0].(ir.MessageDelta).Terminal; terminal == nil {
				t.Fatal("corrected retry must produce a terminal")
			}
		})
	}
}
