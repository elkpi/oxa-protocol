package ir

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestTerminalIsNotSerialized(t *testing.T) {
	resp := Response{
		ID:         "r",
		Model:      "m",
		StopReason: StopOther,
		Terminal:   &Terminal{Category: TerminalFailed, Native: "failed"},
	}
	raw, err := MarshalResponse(&resp)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("terminal")) {
		t.Fatalf("terminal leaked into response JSON: %s", raw)
	}
	back, err := UnmarshalResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if back.Terminal != nil {
		t.Fatal("a terminal companion must never be inferred from IR JSON")
	}

	delta := MessageDelta{
		StopReason: StopOther,
		Terminal:   &Terminal{Category: TerminalCancelled, Native: "cancelled"},
	}
	event, err := MarshalEvent(delta)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(event, []byte("terminal")) {
		t.Fatalf("terminal leaked into event JSON: %s", event)
	}
	var wire struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(event, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Type != EventTypeMessageDelta {
		t.Fatalf("type = %q", wire.Type)
	}
}

func TestTerminalNotEncodableLoss(t *testing.T) {
	got := TerminalNotEncodableLoss(&Terminal{Category: TerminalCancelled})
	want := Loss{
		Path:   "response.status",
		Field:  "status",
		Reason: LossUnsupportedSemantic,
		Detail: `terminal state "cancelled" has no equivalent on the target face`,
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestValidateTerminal(t *testing.T) {
	cases := []struct {
		category TerminalCategory
		stop     StopReason
		ok       bool
	}{
		{TerminalCompleted, StopEndTurn, true},
		{TerminalRequiresAction, StopToolUse, true},
		{TerminalIncomplete, StopMaxTokens, true},
		{TerminalIncomplete, StopOther, true},
		{TerminalFailed, StopOther, true},
		{TerminalCancelled, StopOther, true},
		{TerminalBudgetExceeded, StopOther, true},
		{TerminalRefusal, StopRefusal, true},
		{TerminalCompleted, StopToolUse, false},
		{TerminalFailed, StopEndTurn, false},
		{TerminalRefusal, StopOther, false},
	}
	for _, tc := range cases {
		err := ValidateTerminal(&Terminal{Category: tc.category}, tc.stop)
		if tc.ok && err != nil {
			t.Errorf("%s with %s: unexpected error %v", tc.category, tc.stop, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s with %s: want a structural error", tc.category, tc.stop)
		}
	}
	if err := ValidateTerminal(nil, StopEndTurn); err != nil {
		t.Fatalf("nil terminal: %v", err)
	}
}

func TestValidateTerminalIncompleteNative(t *testing.T) {
	if err := ValidateTerminal(&Terminal{Category: TerminalIncomplete, Native: "max_output_tokens"}, StopOther); err == nil {
		t.Fatal("max_output_tokens with other must be rejected")
	}
	if err := ValidateTerminal(&Terminal{Category: TerminalIncomplete, Native: "content_filter"}, StopMaxTokens); err == nil {
		t.Fatal("content_filter with max_tokens must be rejected")
	}
	if err := ValidateTerminal(&Terminal{Category: TerminalIncomplete, Native: "max_output_tokens"}, StopMaxTokens); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTerminal(&Terminal{Category: TerminalIncomplete, Native: "content_filter"}, StopOther); err != nil {
		t.Fatal(err)
	}
}
