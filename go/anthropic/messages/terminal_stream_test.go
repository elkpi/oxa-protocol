package messages

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestStreamEncoderWithTerminalFactsRefusesFailedOnMessages(t *testing.T) {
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
	// MessageDone after a refused terminal consumes the refusal and emits no
	// message_stop (spec/02 §4.2).
	done, doneLosses, err := e.Apply(ir.MessageDone{})
	if err != nil || len(done) != 0 || len(doneLosses) != 0 {
		t.Fatalf("MessageDone after refusal: %+v %+v %v", done, doneLosses, err)
	}
}

func TestStreamEncoderRejectsRequiresActionWithoutCallOnAnthropic(t *testing.T) {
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

func TestStreamEncoderRefusesRequiresActionWithOnlyDroppedCallsOnAnthropic(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStart{Index: 0, Block: ir.ApplyPatchToolUseBlock{
		ID: "p", Status: ir.ApplyPatchCallCompleted, Operation: ir.ApplyPatchDeleteFileOperation{Path: "a"},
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
	if done, _, err := e.Apply(ir.MessageDone{}); err != nil || len(done) != 0 {
		t.Fatalf("MessageDone after refusal: %+v %v", done, err)
	}
}

func TestStreamEncoderWritesRequiresActionWithCallOnAnthropic(t *testing.T) {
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
	found := false
	for _, event := range events {
		if event.Type == EventTypeMessageDelta && event.Delta != nil && event.Delta.StopReason == StopReasonToolUse {
			found = true
		}
	}
	if !found {
		t.Fatalf("events = %+v, want message_delta stop_reason tool_use", events)
	}
}

func TestStreamEncoderLegacyIgnoresTerminalOnMessages(t *testing.T) {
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

func TestStreamEncoderTerminalRequiresMessageStart(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	terminal := &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	if _, _, err := e.Apply(ir.MessageDelta{StopReason: ir.StopOther, Terminal: terminal}); err == nil {
		t.Fatal("terminal before message_start must be rejected")
	}
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	events, losses, err := e.Apply(ir.MessageDelta{StopReason: ir.StopOther, Terminal: terminal})
	if err != nil || len(events) != 0 || len(losses) != 1 {
		t.Fatalf("events=%+v losses=%+v err=%v", events, losses, err)
	}
	if _, _, err := e.Apply(ir.MessageDone{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.MessageDone{}); err == nil {
		t.Fatal("second MessageDone must be rejected")
	}
}

func TestStreamEncoderTerminalRejectsNegativeUsage(t *testing.T) {
	e := NewStreamEncoder(WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	terminal := &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	if _, _, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopOther, Usage: ir.Usage{InputTokens: -1}, Terminal: terminal,
	}); err == nil {
		t.Fatal("negative usage must be a structural error")
	}
	if _, _, err := e.Apply(ir.MessageDelta{StopReason: ir.StopOther, Terminal: terminal}); err != nil {
		t.Fatalf("corrected terminal must be retryable: %v", err)
	}
	if _, _, err := e.Apply(ir.MessageDone{}); err != nil {
		t.Fatal(err)
	}
}
