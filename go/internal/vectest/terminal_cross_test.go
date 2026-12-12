package vectest

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
)

func decodeInteractionsTerminal(t *testing.T, raw string) (*ir.Response, *ir.Terminal) {
	t.Helper()
	resp, terminal, _, err := interactions.DecodeResponseJSONWithTerminal([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return resp, terminal
}

func wireStatus(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var obj struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	return obj.Status
}

func TestInteractionsFailedCrossesToResponses(t *testing.T) {
	resp, terminal := decodeInteractionsTerminal(t,
		`{"id":"r","model":"m","status":"failed","steps":[{"type":"model_output","content":[{"type":"text","text":"Hello"}]}]}`)
	out, losses, err := responses.EncodeResponseWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	if out == nil || out.Status != responses.StatusFailed {
		t.Fatalf("out = %+v losses = %+v", out, losses)
	}
	if len(out.Output) == 0 {
		t.Fatalf("output lost: %+v", out)
	}
}

func TestResponsesFailedCrossesToInteractions(t *testing.T) {
	wire := []byte(`{"id":"r","object":"response","status":"failed","model":"m","output":[{"type":"message","content":[{"type":"output_text","text":"Hello"}]}],"error":{"code":"server_error","message":"down"}}`)
	resp, terminal, _, err := responses.DecodeResponseJSONWithTerminal(wire)
	if err != nil {
		t.Fatal(err)
	}
	raw, losses, err := interactions.EncodeResponseJSONWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	if got := wireStatus(t, raw); got != "failed" {
		t.Fatalf("status = %q losses = %+v", got, losses)
	}
}

func TestInteractionsCancelledIsRefusedByResponses(t *testing.T) {
	resp, terminal := decodeInteractionsTerminal(t,
		`{"id":"r","model":"m","status":"cancelled","steps":[]}`)
	out, losses, err := responses.EncodeResponseWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	want := ir.TerminalNotEncodableLoss(terminal)
	if out != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("out = %+v losses = %+v", out, losses)
	}
}

func TestInteractionsBudgetExceededIsRefusedByChat(t *testing.T) {
	resp, terminal := decodeInteractionsTerminal(t,
		`{"id":"r","model":"m","status":"budget_exceeded","steps":[]}`)
	out, losses, err := chatcompletions.EncodeResponseWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	want := ir.TerminalNotEncodableLoss(terminal)
	if out != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("out = %+v losses = %+v", out, losses)
	}
}

func TestResponsesToolCallCrossesToInteractions(t *testing.T) {
	wire := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"function_call","id":"fc","call_id":"c","name":"f","arguments":"{}"}]}`)
	resp, terminal, _, err := responses.DecodeResponseJSONWithTerminal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if terminal == nil || terminal.Category != ir.TerminalRequiresAction {
		t.Fatalf("terminal = %+v", terminal)
	}
	raw, losses, err := interactions.EncodeResponseJSONWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	if got := wireStatus(t, raw); got != "requires_action" {
		t.Fatalf("status = %q losses = %+v", got, losses)
	}
}

func TestResponsesRefusalIsRefusedByInteractions(t *testing.T) {
	wire := []byte(`{"id":"r","object":"response","status":"failed","model":"m","output":[],"error":{"code":"refusal","message":"no"}}`)
	resp, terminal, _, err := responses.DecodeResponseJSONWithTerminal(wire)
	if err != nil {
		t.Fatal(err)
	}
	raw, losses, err := interactions.EncodeResponseJSONWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	want := ir.TerminalNotEncodableLoss(terminal)
	if raw != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("raw = %s losses = %+v", raw, losses)
	}
}

func TestResponsesIncompleteRoundTripsOnResponses(t *testing.T) {
	wire := []byte(`{"id":"r","object":"response","status":"incomplete","model":"m","output":[],"incomplete_details":{"reason":"max_output_tokens"}}`)
	resp, terminal, _, err := responses.DecodeResponseJSONWithTerminal(wire)
	if err != nil {
		t.Fatal(err)
	}
	out, losses, err := responses.EncodeResponseWithTerminal(resp, terminal)
	if err != nil {
		t.Fatal(err)
	}
	if out == nil || out.Status != responses.StatusIncomplete || out.IncompleteDetails == nil || out.IncompleteDetails.Reason != "max_output_tokens" {
		t.Fatalf("out = %+v losses = %+v", out, losses)
	}
}

func TestInteractionsUnknownStatusHasNoCompanion(t *testing.T) {
	_, terminal, losses, err := interactions.DecodeResponseJSONWithTerminal(
		[]byte(`{"id":"r","model":"m","status":"future","steps":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if terminal != nil || len(losses) != 1 || losses[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("terminal = %+v losses = %+v", terminal, losses)
	}
}

func TestChatTerminalRetryAfterMismatch(t *testing.T) {
	e := chatcompletions.NewStreamEncoder(chatcompletions.WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"},
	}); err == nil {
		t.Fatal("mismatched terminal must be rejected")
	}
	events, losses, err := e.Apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Terminal:   &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"},
	})
	if err != nil || len(events) == 0 || len(losses) != 0 {
		t.Fatalf("events = %+v losses = %+v err = %v", events, losses, err)
	}
	if done, _, err := e.Apply(ir.MessageDone{}); err != nil || len(done) != 0 {
		t.Fatalf("MessageDone = %+v err = %v", done, err)
	}
}

func TestAnthropicPermanentRefusalClosesWithoutTerminal(t *testing.T) {
	e := messages.NewStreamEncoder(messages.WithTerminalFacts())
	if _, _, err := e.Apply(ir.MessageStart{ID: "s", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	terminal := &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	events, losses, err := e.Apply(ir.MessageDelta{StopReason: ir.StopOther, Terminal: terminal})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 || len(losses) != 1 || losses[0] != ir.TerminalNotEncodableLoss(terminal) {
		t.Fatalf("events = %+v losses = %+v", events, losses)
	}
	if done, _, err := e.Apply(ir.MessageDone{}); err != nil || len(done) != 0 {
		t.Fatalf("MessageDone = %+v err = %v", done, err)
	}
}

func TestInteractionsEarlyEOFIRemainsError(t *testing.T) {
	d := interactions.NewStreamDecoder(interactions.WithTerminalFacts())
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Flush(); err == nil {
		t.Fatal("early EOF must stay a structural error")
	}
}
