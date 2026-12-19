package interactions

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

func geminiSchemaTool(schema string) ir.Tool {
	return ir.Tool{
		Name:        "plan",
		Type:        ir.ToolTypeFunction,
		InputSchema: json.RawMessage(schema),
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceGoogle, Kind: ir.NativeKindFunctionParameters, Value: `"parameters"`,
		}},
	}
}

// N-SC-8: Gemini schemas are rewritten for Interactions, which needs no
// format name. The result equals what the default encoder writes for the
// equivalent JSON Schema request, losses included.
func TestEncodeRequestJSONStrictSchemaRewritesGeminiSchema(t *testing.T) {
	geminiNative := []ir.NativeAnnotation{{
		Source: ir.NativeSourceGoogle, Kind: ir.NativeKindResponseSchema, Value: `"responseSchema"`,
	}}
	req := strictSchemaRequest(
		[]ir.Tool{geminiSchemaTool(`{"type":"OBJECT","properties":{"due":{"type":"STRING","nullable":true}}}`)},
		&ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}`)})
	req.Native = geminiNative
	raw, losses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	for _, want := range []string{
		`"parameters":{"type":"object","properties":{"due":{"type":["string","null"]}}}`,
		`"schema":{"type":"object","properties":{"q":{"type":"string"}}}`,
	} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Fatalf("EncodeRequestJSONStrictSchema() = %s, want it to contain %s", raw, want)
		}
	}
	planned := strictSchemaRequest(
		[]ir.Tool{{Name: "plan", Type: ir.ToolTypeFunction, InputSchema: json.RawMessage(`{"type":"object","properties":{"due":{"type":["string","null"]}}}`)}},
		&ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)})
	planned.Native = geminiNative
	defaultRaw, defaultLosses, err := EncodeRequestJSON(planned)
	if err != nil {
		t.Fatalf("EncodeRequestJSON() error = %v", err)
	}
	if !bytes.Equal(raw, defaultRaw) {
		t.Fatalf("strict = %s\ndefault on the planned request = %s", raw, defaultRaw)
	}
	if len(losses) != len(defaultLosses) {
		t.Fatalf("strict losses = %+v, default losses = %+v", losses, defaultLosses)
	}
}

// N-SC-2: a refusal returns no request and only the refusals.
func TestEncodeRequestJSONStrictSchemaRefuses(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiSchemaTool(`{"type":"OBJECT","propertyOrdering":["a"]}`)}, nil)
	raw, losses, err := EncodeRequestJSONStrictSchema(req)
	want := ir.Loss{
		Path: "tools[0].input_schema/propertyOrdering", Field: "propertyOrdering", Reason: ir.LossUnsupportedSemantic,
		Detail: `schema keyword "propertyOrdering" has no verified equivalent on the target schema dialect`,
	}
	if err != nil || raw != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("EncodeRequestJSONStrictSchema() = (%s, %+v, %v), want a refusal with %+v", raw, losses, err, want)
	}
}
