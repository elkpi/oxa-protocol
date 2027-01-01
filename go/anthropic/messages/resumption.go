package messages

import (
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func decodeRequestResumption(wire *ResumptionWire, req *ir.Request) ([]ir.Loss, error) {
	if wire == nil {
		return nil, nil
	}
	switch wire.Type {
	case "enabled":
	case "disabled":
		if wire.HasToken || wire.Token != nil {
			return nil, fmt.Errorf("anthropic: resumption token is not allowed with disabled")
		}
	default:
		return nil, fmt.Errorf("anthropic: resumption type %q is invalid", wire.Type)
	}
	canonical := map[string]string{"type": wire.Type}
	if wire.Token != nil {
		canonical["token"] = *wire.Token
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return nil, fmt.Errorf("anthropic: resumption: %w", err)
	}
	req.Native = append(req.Native, ir.NativeAnnotation{
		Source: ir.NativeSourceAnthropic,
		Kind:   ir.NativeKindResumption,
		Value:  string(raw),
		Omission: &ir.NativeOmission{
			Field:  "resumption",
			Reason: ir.LossUnsupportedSemantic,
			Detail: ir.ResumptionLossDetail,
		},
	})
	return []ir.Loss{{
		Path:   "resumption",
		Field:  "resumption",
		Reason: ir.LossUnsupportedSemantic,
		Detail: ir.ResumptionDecodeLossDetail,
	}}, nil
}

func decodeResponseResumption(wire *ResumptionWire) (*ir.Resumption, *ir.Loss, error) {
	if wire == nil {
		return nil, nil, nil
	}
	if wire.Type == "" {
		return nil, nil, fmt.Errorf("anthropic: stop_details.resumption.type is required")
	}
	var loss *ir.Loss
	switch wire.Type {
	case "available", "unavailable", "available_on_other_model":
	default:
		loss = &ir.Loss{
			Path:   "stop_details.resumption.type",
			Field:  "type",
			Reason: ir.LossUnmappedValue,
			Detail: ir.ResumptionUnknownTypeLossDetail,
		}
	}
	out := &ir.Resumption{Type: wire.Type}
	if wire.Token != nil {
		token := *wire.Token
		out.Token = &token
	}
	return out, loss, nil
}

func encodeRequestResumption(ann ir.NativeAnnotation) (*ResumptionWire, error) {
	var parsed struct {
		Type  string  `json:"type"`
		Token *string `json:"token"`
	}
	if err := json.Unmarshal([]byte(ann.Value), &parsed); err != nil {
		return nil, fmt.Errorf("anthropic: resumption annotation is invalid: %w", err)
	}
	wire := &ResumptionWire{Type: parsed.Type, Token: parsed.Token, HasToken: parsed.Token != nil}
	if wire.Type != "enabled" && wire.Type != "disabled" {
		return nil, fmt.Errorf("anthropic: resumption annotation type %q is invalid", wire.Type)
	}
	if wire.Type == "disabled" && wire.Token != nil {
		return nil, fmt.Errorf("anthropic: resumption annotation token is not allowed with disabled")
	}
	return wire, nil
}

func encodeResponseResumption(r *ir.Resumption) (*ResumptionWire, error) {
	if err := ir.ValidateResumption(r); err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}
	wire := &ResumptionWire{Type: r.Type}
	if r.Token != nil {
		token := *r.Token
		wire.Token = &token
		wire.HasToken = true
	}
	return wire, nil
}
