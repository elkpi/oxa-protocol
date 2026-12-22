package messages

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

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

func strictSchemaRequest(tools []ir.Tool, format *ir.ResponseFormat) *ir.Request {
	return &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Tools:    tools,
		Params:   ir.Params{ResponseFormat: format, MaxTokens: &[]int64{64}[0]},
	}
}

// N-SC-8: tool schemas and the response format schema are rewritten for the
// JSON Schema target. Anthropic needs no format name.
func TestStrictSchemaRewritesGeminiSchemas(t *testing.T) {
	format := &ir.ResponseFormat{
		Type:   ir.ResponseFormatJSONSchema,
		Schema: json.RawMessage(`{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}`),
	}
	req := strictSchemaRequest([]ir.Tool{geminiSchemaTool(`{"type":"OBJECT","properties":{"due":{"type":"STRING","nullable":true}}}`)}, format)
	// spec/18 N-GM-14 remembers the Gemini response schema member on the
	// request; that annotation is what marks the dialect (spec/24 N-SC-1).
	req.Native = []ir.NativeAnnotation{{
		Source: ir.NativeSourceGoogle, Kind: ir.NativeKindResponseSchema, Value: `"responseSchema"`,
	}}
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil || out == nil || len(out.Tools) != 1 {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v), want one tool", out, losses, err)
	}
	if got := string(out.Tools[0].InputSchema); got != `{"type":"object","properties":{"due":{"type":["string","null"]}}}` {
		t.Fatalf("input_schema = %s", got)
	}
	if got := string(out.OutputConfig.Format); got != `{"type":"json_schema","schema":{"type":"object","properties":{"q":{"type":"string"}}}}` {
		t.Fatalf("output_config.format = %s", got)
	}

	raw, _, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	for _, want := range []string{
		`"input_schema":{"type":"object","properties":{"due":{"type":["string","null"]}}}`,
		`"schema":{"type":"object","properties":{"q":{"type":"string"}}}`,
	} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Fatalf("EncodeRequestJSONStrictSchema() = %s, want it to contain %s", raw, want)
		}
	}
}

// N-SC-2: a refusal returns no request from both entry points.
func TestStrictSchemaRefusalOmitsTheRequest(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiSchemaTool(`{"type":"OBJECT","example":{"a":1}}`)}, nil)
	want := ir.Loss{
		Path: "tools[0].input_schema/example", Field: "example", Reason: ir.LossUnsupportedSemantic,
		Detail: `schema keyword "example" has no verified equivalent on the target schema dialect`,
	}
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil || out != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v), want a refusal with %+v", out, losses, err, want)
	}
	raw, losses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil || raw != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("EncodeRequestJSONStrictSchema() = (%s, %+v, %v), want a refusal with %+v", raw, losses, err, want)
	}
}

// N-SC-12: a schema that is not an object is a structural error in both.
func TestStrictSchemaRejectsNonObjectSchema(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiSchemaTool(`true`)}, nil)
	if out, _, err := EncodeRequestStrictSchema(req); err == nil {
		t.Fatalf("EncodeRequestStrictSchema() = %+v, want an error", out)
	}
	if raw, _, err := EncodeRequestJSONStrictSchema(req); err == nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() = %s, want an error", raw)
	}
}

// schemaAt returns the raw JSON of tools[index].input_schema, so a splice that
// lands on the wrong tool cannot satisfy the assertion.
func schemaAt(t *testing.T, doc []byte, index int) string {
	t.Helper()
	root, err := parseRawJSON(doc)
	if err != nil {
		t.Fatalf("parse encoded request: %v", err)
	}
	tools := rawField(root, "tools")
	if tools == nil || index >= len(tools.items) {
		t.Fatalf("encoded request has no tool %d: %s", index, doc)
	}
	node := rawField(tools.items[index], "input_schema")
	if node == nil {
		t.Fatalf("tool %d has no input_schema: %s", index, doc)
	}
	return string(doc[node.start:node.end])
}

// N-SC-13: a tool schema no rule changed is written exactly as it arrived,
// whitespace inside the outer braces included. A custom tool ahead of it takes
// the wrapper schema, so the function tool's source must still land on it.
func TestStrictSchemaJSONKeepsAnUnrewrittenToolSchemaVerbatim(t *testing.T) {
	schema := "{\n  \"type\" : \"object\",\n  \"maximum\" : 1.00,\n  \"default\" : -0\n}"
	wrapper := `{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`
	wire := `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"tools":[` +
		`{"name":"c","input_schema":` + wrapper + `},` +
		`{"name":"f","input_schema":` + schema + `}]}`
	req, _, err := DecodeRequestJSON([]byte(wire))
	if err != nil {
		t.Fatalf("DecodeRequestJSON() error = %v", err)
	}
	raw, losses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("EncodeRequestJSONStrictSchema() losses = %+v, want none", losses)
	}
	if got := schemaAt(t, raw, 0); got != wrapper {
		t.Fatalf("tools[0].input_schema = %s, want the custom wrapper", got)
	}
	if got := schemaAt(t, raw, 1); got != schema {
		t.Fatalf("tools[1].input_schema = %s, want %s", got, schema)
	}
}

// N-SC-13: a tool dropped before the function tool must not shift the schema
// onto another slot. apply_patch has no Anthropic representation.
func TestStrictSchemaJSONKeepsItsToolAfterADroppedTool(t *testing.T) {
	schema := "{\n  \"type\" : \"object\",\n  \"default\" : -0\n}"
	req := strictSchemaRequest([]ir.Tool{
		{Type: ir.ToolTypeApplyPatch},
		{Name: "f", Type: ir.ToolTypeFunction, InputSchema: json.RawMessage(schema)},
	}, nil)
	raw, losses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "type" {
		t.Fatalf("EncodeRequestJSONStrictSchema() losses = %+v, want the dropped tool", losses)
	}
	if got := schemaAt(t, raw, 0); got != schema {
		t.Fatalf("tools[0].input_schema = %s, want %s", got, schema)
	}
	root, err := parseRawJSON(raw)
	if err != nil {
		t.Fatalf("parse encoded request: %v", err)
	}
	if got := len(rawField(root, "tools").items); got != 1 {
		t.Fatalf("encoded %d tools, want 1: %s", got, raw)
	}
}

// N-SC-13: a rewritten tool schema is the compact serialization of its source,
// so the JSON entry writes the planned text, never the caller's original.
func TestStrictSchemaJSONWritesThePlannedToolSchema(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiSchemaTool("{\n  \"type\" : \"OBJECT\",\n  \"maximum\" : 1.50\n}")}, nil)
	raw, _, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	if !bytes.Contains(raw, []byte(`"input_schema":{"type":"object","maximum":1.50}`)) {
		t.Fatalf("EncodeRequestJSONStrictSchema() = %s, want the compact rewritten schema", raw)
	}
	if bytes.Contains(raw, []byte("OBJECT")) {
		t.Fatalf("EncodeRequestJSONStrictSchema() = %s, want no source spelling", raw)
	}
}

// N-SC-18: the Anthropic profile checks the response-format site
// unconditionally and a tool only under strict: true (spec/24 §5a).
func TestStrictSchemaHostValidationGates(t *testing.T) {
	maxTokens := int64(64)
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Params: ir.Params{MaxTokens: &maxTokens, ResponseFormat: &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema,
			Schema: json.RawMessage(`{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}`)}},
	}
	out, losses, err := EncodeRequestJSONStrictSchema(req, WithHostSchemaValidation())
	if err != nil || out != nil {
		t.Fatalf("(%v, %v), want a refusal", out, err)
	}
	want := ir.Loss{Path: "params.response_format.schema/anyOf", Field: "anyOf", Reason: ir.LossUnsupportedSemantic, Detail: `schema keyword "anyOf" cannot be combined with constraint keywords`}
	if len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
	loose := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Tools:    []ir.Tool{{Name: "loose", InputSchema: json.RawMessage(`{"type":"object","properties":{"v":{"oneOf":[{"type":"string"}]}},"required":["v"],"additionalProperties":false}`)}},
		Params:   ir.Params{MaxTokens: &maxTokens},
	}
	out, losses, err = EncodeRequestJSONStrictSchema(loose, WithHostSchemaValidation())
	if err != nil || out == nil || len(losses) != 0 {
		t.Fatalf("gated-off tool: (%v, %+v, %v), want a clean encode", out, losses, err)
	}
}
