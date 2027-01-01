package messages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestDecodeRequestResumptionStructuralErrors(t *testing.T) {
	cases := []string{
		`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"resumption":{"type":"disabled","token":"x"}}`,
		`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"resumption":{"type":"disabled","token":null}}`,
		`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"resumption":{"type":"enabled","token":5}}`,
		`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"resumption":{"type":"other"}}`,
		`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"resumption":[]}`,
	}
	for _, raw := range cases {
		if _, _, err := DecodeRequestJSON([]byte(raw)); err == nil {
			t.Fatalf("DecodeRequestJSON accepted %s", raw)
		}
	}
}

func TestDecodeRequestResumptionUnknownMemberIsAudited(t *testing.T) {
	raw := `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"resumption":{"type":"enabled","token":"","future":true}}`
	req, losses, err := DecodeRequestJSON([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeRequestJSON: %v", err)
	}
	if len(req.Native) != 1 || req.Native[0].Value != `{"token":"","type":"enabled"}` {
		t.Fatalf("native = %+v", req.Native)
	}
	foundUnknown := false
	for _, l := range losses {
		if l.Path == "resumption.future" && l.Field == "future" && l.Reason == ir.LossUnmappedField {
			foundUnknown = true
		}
	}
	if !foundUnknown {
		t.Fatalf("losses = %+v, want unmapped-field at resumption.future", losses)
	}
}

func TestDecodeResponseResumptionUnknownTypeDetail(t *testing.T) {
	raw := `{"id":"m","type":"message","role":"assistant","model":"x","content":[],"stop_reason":"end_turn","stop_details":{"type":"end_turn","resumption":{"type":"future","token":""}},"usage":{"input_tokens":1,"output_tokens":2}}`
	resp, losses, err := DecodeResponseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeResponseJSON: %v", err)
	}
	if resp.Resumption == nil || resp.Resumption.Type != "future" || resp.Resumption.Token == nil || *resp.Resumption.Token != "" {
		t.Fatalf("resumption = %+v", resp.Resumption)
	}
	if len(losses) != 1 || losses[0].Path != "stop_details.resumption.type" || losses[0].Field != "type" ||
		losses[0].Reason != ir.LossUnmappedValue || losses[0].Detail != ir.ResumptionUnknownTypeLossDetail {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestDecodeResponseResumptionRejectsExplicitNull(t *testing.T) {
	raw := `{"id":"m","type":"message","role":"assistant","model":"x","content":[],"stop_reason":"end_turn","stop_details":{"type":"end_turn","resumption":null},"usage":{"input_tokens":1,"output_tokens":2}}`
	if _, _, err := DecodeResponseJSON([]byte(raw)); err == nil {
		t.Fatal("DecodeResponseJSON accepted an explicit null stop_details.resumption")
	}
}

func TestDecodeResponseIncompleteContentLoss(t *testing.T) {
	raw := `{"id":"m","type":"message","role":"assistant","model":"x","content":[],"stop_reason":"end_turn","incomplete_content":{"type":"text","text":"x"},"usage":{"input_tokens":1,"output_tokens":2}}`
	_, losses, err := DecodeResponseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeResponseJSON: %v", err)
	}
	if len(losses) != 1 || losses[0].Path != "incomplete_content" || losses[0].Field != "incomplete_content" ||
		losses[0].Reason != ir.LossUnmappedField || losses[0].Detail != ir.IncompleteContentLossDetail {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestEncodeRequestMalformedResumptionAnnotation(t *testing.T) {
	max := int64(10)
	req := &ir.Request{
		Model:    "m",
		Params:   ir.Params{MaxTokens: &max},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceAnthropic, Kind: ir.NativeKindResumption,
			Value: `{"type":"disabled","token":"x"}`,
		}},
	}
	if _, _, err := EncodeRequest(req); err == nil {
		t.Fatal("EncodeRequest accepted disabled resumption annotation with token")
	}
}

func TestEncodeResponseResumptionStopDetails(t *testing.T) {
	token := ""
	resp := &ir.Response{
		ID: "m", Model: "x", StopReason: ir.StopEndTurn,
		Resumption: &ir.Resumption{Type: "available", Token: &token},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil || len(losses) != 0 {
		t.Fatalf("EncodeResponse: wire=%+v losses=%+v err=%v", wire, losses, err)
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"stop_details":{"type":"end_turn","category":null,"explanation":null,"resumption":{"type":"available","token":""}}`) {
		t.Fatalf("wire = %s", raw)
	}
}
