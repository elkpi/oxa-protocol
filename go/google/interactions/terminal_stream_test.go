package interactions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func interactionStatus(t *testing.T, events []json.RawMessage) string {
	t.Helper()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	var event struct {
		Interaction struct {
			Status string `json:"status"`
		} `json:"interaction"`
	}
	if err := json.Unmarshal(events[0], &event); err != nil {
		t.Fatal(err)
	}
	return event.Interaction.Status
}

func TestStreamEncoderWithTerminalFactsWritesFailed(t *testing.T) {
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
	if len(losses) != 0 || interactionStatus(t, events) != "failed" {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
}

func TestStreamEncoderRefusesRefusalToInteractions(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	terminal := &ir.Terminal{Category: ir.TerminalRefusal, Native: "refusal"}
	events, losses, err := e.Apply(ir.MessageDelta{StopReason: ir.StopRefusal, Terminal: terminal})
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

func TestStreamEncoderLegacyIgnoresTerminalOnInteractions(t *testing.T) {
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
	if interactionStatus(t, events) != "completed" {
		t.Fatalf("events = %+v", events)
	}
}

func TestStreamEncoderTerminalValidatesUsage(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	bad := ir.MessageDelta{
		StopReason: ir.StopOther,
		Terminal:   &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"},
		Usage:      ir.Usage{InputTokens: -1},
	}
	_, losses, err := e.Apply(bad)
	if err == nil {
		t.Fatalf("negative usage must be a structural error, got losses %+v", losses)
	}
	// After the error the encoder must still accept a corrected retry.
	good := bad
	good.Usage = ir.Usage{InputTokens: 3, OutputTokens: 4}
	events, losses, err := e.Apply(good)
	if err != nil {
		t.Fatalf("corrected retry must succeed: %v", err)
	}
	if len(losses) != 0 || len(events) != 1 {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
}
