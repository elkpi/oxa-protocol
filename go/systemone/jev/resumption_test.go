package jev

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestRequestLossesNativeResumptionUsesNjev10(t *testing.T) {
	req := &ir.Request{Native: []ir.NativeAnnotation{{
		Source: ir.NativeSourceAnthropic,
		Kind:   ir.NativeKindResumption,
		Value:  `{"type":"disabled"}`,
	}}}
	losses := requestLosses(req)
	if len(losses) != 1 || losses[0].Path != "native" || losses[0].Field != "native" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one N-JEV-10 unmapped-field at native/native", losses)
	}
}

func TestEncodeResponseResumptionLoss(t *testing.T) {
	resp := &ir.Response{
		Model:      "jev-latest",
		Content:    []ir.Block{ir.TextBlock{Text: `{"q":"positive"}`}},
		StopReason: ir.StopEndTurn,
		Resumption: &ir.Resumption{Type: "available"},
	}
	_, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	found := false
	for _, l := range losses {
		if l.Path == "stop_details.resumption" && l.Field == "resumption" &&
			l.Reason == ir.LossUnsupportedSemantic && l.Detail == ir.ResumptionLossDetail {
			found = true
		}
	}
	if !found {
		t.Fatalf("losses = %+v, want stop_details.resumption loss", losses)
	}
}
