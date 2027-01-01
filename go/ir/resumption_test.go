package ir

import (
	"strings"
	"testing"
)

func TestResumptionJSONRoundTripPreservesEmptyToken(t *testing.T) {
	input := []byte(`{"specVersion":"0.3.0","id":"m","model":"x","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2},"resumption":{"type":"available","token":""}}`)
	resp, err := UnmarshalResponse(input)
	if err != nil {
		t.Fatalf("UnmarshalResponse: %v", err)
	}
	if resp.Resumption == nil || resp.Resumption.Type != "available" || resp.Resumption.Token == nil || *resp.Resumption.Token != "" {
		t.Fatalf("resumption = %+v, want available with present empty token", resp.Resumption)
	}
	out, err := MarshalResponse(resp)
	if err != nil {
		t.Fatalf("MarshalResponse: %v", err)
	}
	if !strings.Contains(string(out), `"token":""`) {
		t.Fatalf("marshaled response dropped empty token: %s", out)
	}
}

func TestResumptionJSONRejectsEmptyType(t *testing.T) {
	if _, err := UnmarshalResponse([]byte(`{"specVersion":"0.3.0","id":"m","model":"x","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2},"resumption":{"type":""}}`)); err == nil {
		t.Fatal("UnmarshalResponse accepted empty resumption type")
	}
	if _, err := MarshalResponse(&Response{ID: "m", Model: "x", StopReason: StopEndTurn, Resumption: &Resumption{}}); err == nil {
		t.Fatal("MarshalResponse accepted empty resumption type")
	}
}

func TestMessageDeltaResumptionJSONRoundTrip(t *testing.T) {
	empty := ""
	input := []byte(`{"specVersion":"0.3.0","events":[{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2},"resumption":{"type":"available","token":""}}]}`)
	es, err := UnmarshalEventStream(input)
	if err != nil {
		t.Fatalf("UnmarshalEventStream: %v", err)
	}
	delta, ok := es.Events[0].(MessageDelta)
	if !ok || delta.Resumption == nil || delta.Resumption.Token == nil || *delta.Resumption.Token != empty {
		t.Fatalf("delta = %+v", es.Events[0])
	}
	out, err := MarshalEventStream(es)
	if err != nil {
		t.Fatalf("MarshalEventStream: %v", err)
	}
	if !strings.Contains(string(out), `"token":""`) {
		t.Fatalf("marshaled stream dropped empty token: %s", out)
	}
}

func TestNativeResumptionValidation(t *testing.T) {
	valid := &Request{Native: []NativeAnnotation{{
		Source:   NativeSourceAnthropic,
		Kind:     NativeKindResumption,
		Value:    `{"token":"","type":"enabled"}`,
		Omission: &NativeOmission{Field: "resumption", Reason: LossUnsupportedSemantic, Detail: ResumptionLossDetail},
	}}}
	if err := ValidateNativeRequest(valid); err != nil {
		t.Fatalf("valid resumption annotation rejected: %v", err)
	}
	for _, value := range []string{
		`{"type":"enabled","extra":1}`,
		`{"type":"disabled","token":"x"}`,
		`{"type":"disabled","token":null}`,
		`{"type":"enabled","token":5}`,
		`{"type":"other"}`,
	} {
		bad := &Request{Native: []NativeAnnotation{{
			Source: NativeSourceAnthropic, Kind: NativeKindResumption, Value: value,
		}}}
		if err := ValidateNativeRequest(bad); err == nil {
			t.Fatalf("ValidateNativeRequest accepted resumption %s", value)
		}
	}
}
