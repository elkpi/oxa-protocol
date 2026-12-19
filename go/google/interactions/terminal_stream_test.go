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

func TestStreamEncoderRejectsRequiresActionWithoutCall(t *testing.T) {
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
	events, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"},
	})
	if err != nil || len(events) == 0 || len(losses) != 0 {
		t.Fatalf("corrected retry: events=%+v losses=%+v err=%v", events, losses, err)
	}
}

func TestStreamEncoderRefusesRequiresActionWithOnlyDroppedCalls(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStart{Index: 0, Block: ir.CustomToolUseBlock{
		ID: "c", Name: "f", Input: json.RawMessage(`"x"`),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStop{Index: 0}); err != nil {
		t.Fatal(err)
	}
	terminal := &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"}
	events, losses, err := e.Apply(ir.MessageDelta{StopReason: ir.StopToolUse, Terminal: terminal})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v, want none", events)
	}
	if want := ir.TerminalNotEncodableLoss(terminal); len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
	done, _, err := e.Apply(ir.MessageDone{})
	if err != nil || len(done) != 0 {
		t.Fatalf("MessageDone after refusal: %+v %v", done, err)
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
		Terminal:   &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"},
	})
	if err != nil || len(losses) != 0 {
		t.Fatalf("events=%+v losses=%+v err=%v", events, losses, err)
	}
	if got := interactionStatus(t, events); got != "requires_action" {
		t.Fatalf("status = %q", got)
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

func TestStreamEncoderWritesIncompleteForBudget(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	events, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopOther,
		Terminal:   &ir.Terminal{Category: ir.TerminalBudgetExceeded, Native: "budget_exceeded"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 || interactionStatus(t, events) != "incomplete" {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
}

func TestStreamDecoderTerminalRejectsNegativeUsageAndRetries(t *testing.T) {
	d := NewStreamDecoder(WithTerminalFacts())
	feed := func(raw string) ([]ir.Event, error) { return d.FeedJSON([]byte(raw)) }
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"hi"}}`,
	} {
		if _, err := feed(raw); err != nil {
			t.Fatal(err)
		}
	}
	before := len(d.Losses())
	if _, err := feed(`{"event_type":"interaction.completed","interaction":{"status":"failed","usage":{"total_input_tokens":-1}}}`); err == nil {
		t.Fatal("negative usage must be a structural error")
	}
	if len(d.Losses()) != before {
		t.Fatalf("rejected terminal committed losses: %+v", d.Losses())
	}
	events, err := feed(`{"event_type":"interaction.completed","interaction":{"status":"failed"}}`)
	if err != nil {
		t.Fatalf("corrected terminal must be retryable: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %d, want stop + delta + done", len(events))
	}
	if len(d.Losses()) != before+1 {
		t.Fatalf("losses = %+v, want one status loss", d.Losses())
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeResponseJSONWithTerminalRejectsNegativeUsage(t *testing.T) {
	if _, _, _, err := DecodeResponseJSONWithTerminal([]byte(
		`{"id":"r","model":"m","status":"failed","usage":{"total_input_tokens":-1}}`,
	)); err == nil {
		t.Fatal("negative usage must be a structural error")
	}
}
