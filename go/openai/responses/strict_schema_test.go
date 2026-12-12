package responses

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func strictSchemaRequest(tools []ir.Tool, format *ir.ResponseFormat) *ir.Request {
	return &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Tools:    tools,
		Params:   ir.Params{ResponseFormat: format},
	}
}

var responsesAnonymousNameLoss = ir.Loss{
	Path: "params.response_format", Field: "name", Reason: ir.LossUnsupportedSemantic,
	Detail: "Responses requires a non-empty schema name",
}

// N-SC-16: without a fallback name an anonymous format refuses the request;
// the default encoder keeps omitting the format.
func TestStrictSchemaRefusesAnonymousResponseFormatWithoutFallbackName(t *testing.T) {
	format := &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"object"}`)}
	req := strictSchemaRequest(nil, format)
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	if out != nil || len(losses) != 1 || losses[0] != responsesAnonymousNameLoss {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v), want a refusal with %+v", out, losses, responsesAnonymousNameLoss)
	}
	legacy, legacyLosses, err := EncodeRequest(req)
	if err != nil || legacy == nil || legacy.Text != nil || len(legacyLosses) != 1 || legacyLosses[0] != responsesAnonymousNameLoss {
		t.Fatalf("EncodeRequest() = (%+v, %+v, %v), want the format omitted with the name loss", legacy, legacyLosses, err)
	}
}

func TestStrictSchemaWritesCallerSuppliedFallbackName(t *testing.T) {
	format := &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"object"}`)}
	out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest(nil, format), WithSchemaFallbackName("weather_result"))
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	wire, ok := out.Text.Format.(*TextFormatWire)
	if !ok || wire.Name != "weather_result" || string(wire.Schema) != `{"type":"object"}` {
		t.Fatalf("text.format = %#v, want the fallback name and the schema verbatim", out.Text.Format)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
}

// N-SC-17: a malformed fallback name is a structural error.
func TestStrictSchemaRejectsInvalidFallbackName(t *testing.T) {
	format := &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"object"}`)}
	out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest(nil, format), WithSchemaFallbackName("not valid"))
	if err == nil {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v), want an error", out, losses)
	}
}

// N-SC-2: a refused request carries its refusals and nothing else.
func TestStrictSchemaRefusalReportsOnlyRefusals(t *testing.T) {
	tool := ir.Tool{
		Name:        "plan",
		Type:        ir.ToolTypeFunction,
		InputSchema: json.RawMessage(`{"type":"OBJECT","properties":{"due":{"type":"STRING","format":"date"}}}`),
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceGoogle, Kind: ir.NativeKindFunctionParameters, Value: `"parameters"`,
		}},
	}
	req := strictSchemaRequest([]ir.Tool{tool}, &ir.ResponseFormat{
		Type: ir.ResponseFormatText,
	})
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	want := ir.Loss{
		Path: "tools[0].input_schema/properties/due/format", Field: "format", Reason: ir.LossUnsupportedSemantic,
		Detail: `schema keyword "format" has no verified equivalent on the target schema dialect`,
	}
	if out != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v), want a refusal with %+v", out, losses, want)
	}
}

// N-SC-8: a Gemini tool schema is rewritten for the JSON Schema target.
func TestStrictSchemaRewritesGeminiToolSchema(t *testing.T) {
	tool := ir.Tool{
		Name:        "plan",
		Type:        ir.ToolTypeFunction,
		InputSchema: json.RawMessage(`{"type":"OBJECT","properties":{"due":{"type":"STRING"}},"required":["due"]}`),
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceGoogle, Kind: ir.NativeKindFunctionParameters, Value: `"parameters"`,
		}},
	}
	out, _, err := EncodeRequestStrictSchema(strictSchemaRequest([]ir.Tool{tool}, nil))
	if err != nil || out == nil || len(out.Tools) != 1 {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %v), want one tool", out, err)
	}
	encoded, _ := json.Marshal(out.Tools[0])
	const want = `"parameters":{"type":"object","properties":{"due":{"type":"string"}},"required":["due"]}`
	if !bytes.Contains(encoded, []byte(want)) {
		t.Fatalf("tool = %s, want parameters %s", encoded, want)
	}
}
