package ir

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestTerminalIsNotSerialized(t *testing.T) {
	resp := Response{
		ID:         "r",
		Model:      "m",
		StopReason: StopOther,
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
	if back.StopReason != StopOther {
		t.Fatalf("stop reason = %q", back.StopReason)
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

func TestResponseHasNoTerminalField(t *testing.T) {
	if _, ok := reflect.TypeOf(Response{}).FieldByName("Terminal"); ok {
		t.Fatal("Response must not expose a Terminal companion field; return it from the explicit entry")
	}
}

func TestMessageDeltaTerminalIsExcludedFromStandardJSON(t *testing.T) {
	delta := MessageDelta{
		StopReason: StopOther,
		Terminal:   &Terminal{Category: TerminalCancelled, Native: "cancelled"},
	}
	raw, err := json.Marshal(delta)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("Terminal")) {
		t.Fatalf("standard JSON leaked the terminal companion: %s", raw)
	}
}

func TestClassifyToolCalls(t *testing.T) {
	cases := []struct {
		name         string
		blocks       []Block
		any          bool
		functionLike bool
		function     bool
	}{
		{"none", []Block{TextBlock{Text: "x"}}, false, false, false},
		{"function", []Block{ToolUseBlock{}}, true, true, true},
		{"custom", []Block{CustomToolUseBlock{}}, true, true, false},
		{"apply patch", []Block{ApplyPatchToolUseBlock{}}, true, false, false},
		{"mixed", []Block{TextBlock{}, ApplyPatchToolUseBlock{}, CustomToolUseBlock{}}, true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyToolCalls(tc.blocks)
			if got.Any != tc.any || got.FunctionLike != tc.functionLike || got.Function != tc.function {
				t.Fatalf("ClassifyToolCalls() = %+v, want any=%v functionLike=%v function=%v", got, tc.any, tc.functionLike, tc.function)
			}
		})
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
