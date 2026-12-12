package messages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestOutputFormatSchemaRawBytes(t *testing.T) {
	schema := `{ "type" : "object", "properties" : { "n" : {"type":"string"} } }`
	raw := []byte(`{"model":"claude","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":{"type":"json_schema","schema":` + schema + `}}}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: %v %+v", err, losses)
	}
	if string(req.Params.ResponseFormat.Schema) != schema {
		t.Fatalf("schema bytes: %q", req.Params.ResponseFormat.Schema)
	}
	wire, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: %v %+v", err, losses)
	}
	if !strings.Contains(string(wire.OutputConfig.Format), schema) {
		t.Fatalf("schema bytes not preserved: %s", wire.OutputConfig.Format)
	}
	encoded, encodeLosses, err := EncodeRequestJSON(req)
	if err != nil || len(encodeLosses) != 0 || !strings.Contains(string(encoded), schema) {
		t.Fatalf("serialized schema bytes not preserved: %s, %v, %+v", encoded, err, encodeLosses)
	}
	canonical, err := ir.MarshalRequest(req)
	if err != nil || !strings.Contains(string(canonical), schema) {
		t.Fatalf("canonical schema bytes not preserved: %s, %v", canonical, err)
	}
	back, err := ir.UnmarshalRequest(canonical)
	if err != nil || string(back.Params.ResponseFormat.Schema) != schema {
		t.Fatalf("canonical round-trip schema not preserved: %+v, %v", back, err)
	}
}

// One request, both entries (spec/23 §13, N-SC-13): the default JSON entry
// keeps its v4.0.0 bytes — the tool schema compact by json.Marshal's default
// compaction and HTML escaping, the response format at its source bytes — and
// the strict entry writes both
// schemas at their arrived bytes. A mutation that drops either splice on
// either entry fails one of these assertions.
func TestEncodeRequestJSONToolSchemaStaysMarshalCompact(t *testing.T) {
	schema := `{ "type" : "object", "title" : "A&B", "default" : -0 }`
	raw := []byte(`{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f","input_schema":` + schema + `}],"output_config":{"format":{"type":"json_schema","schema":{ "type" : "object" }}}}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: %v %+v", err, losses)
	}
	encoded, losses, err := EncodeRequestJSON(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("EncodeRequestJSON: %v %+v", err, losses)
	}
	if got := schemaAt(t, encoded, 0); got != "{\"type\":\"object\",\"title\":\"A\\u0026B\",\"default\":-0}" {
		t.Fatalf("default tools[0].input_schema = %s, want the compact marshal text", got)
	}
	if got := formatSchemaAt(t, encoded); got != `{ "type" : "object" }` {
		t.Fatalf("default output_config.format.schema = %s, want the source bytes", got)
	}
	strict, losses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("EncodeRequestJSONStrictSchema: %v %+v", err, losses)
	}
	if got := schemaAt(t, strict, 0); got != schema {
		t.Fatalf("strict tools[0].input_schema = %s, want the arrived bytes", got)
	}
	if got := formatSchemaAt(t, strict); got != `{ "type" : "object" }` {
		t.Fatalf("strict output_config.format.schema = %s, want the source bytes", got)
	}
}

// formatSchemaAt returns the raw JSON of output_config.format.schema.
func formatSchemaAt(t *testing.T, doc []byte) string {
	t.Helper()
	root, err := parseRawJSON(doc)
	if err != nil {
		t.Fatalf("parse encoded request: %v", err)
	}
	format := rawField(rawField(root, "output_config"), "format")
	if format == nil {
		t.Fatalf("encoded request has no output_config.format: %s", doc)
	}
	node := rawField(format, "schema")
	if node == nil {
		t.Fatalf("output_config.format has no schema: %s", doc)
	}
	return string(doc[node.start:node.end])
}

func TestOutputFormatUnknownNestedField(t *testing.T) {
	raw := []byte(`{"model":"claude","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":{"type":"json_schema","extra":false,"schema":{"extension":true}}}}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil || req.Params.ResponseFormat == nil || len(losses) != 1 || losses[0].Path != "output_config.format.extra" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("decode: %v %+v", err, losses)
	}
}

func TestOutputConfigContainerTypes(t *testing.T) {
	prefix := `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":`
	if req, losses, err := DecodeRequestJSON([]byte(prefix + `null}`)); err != nil || len(losses) != 0 || req.Params.ResponseFormat != nil {
		t.Fatalf("null output_config: request=%+v losses=%+v err=%v", req, losses, err)
	}
	for _, value := range []string{`[]`, `42`, `"invalid"`, `false`} {
		if _, _, err := DecodeRequestJSON([]byte(prefix + value + `}`)); err == nil {
			t.Errorf("expected error for output_config %s", value)
		}
	}
}

func TestOutputFormatInvalidSchema(t *testing.T) {
	for _, format := range []string{`null`, `{}`, `{"type":"json_schema"}`, `{"type":"json_schema","schema":null}`, `{"type":"json_schema","schema":[]}`} {
		raw := []byte(`{"model":"claude","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":` + format + `}}`)
		if _, _, err := DecodeRequestJSON(raw); err == nil {
			t.Errorf("expected error for %s", format)
		}
	}
}

func TestOutputFormatForeignFieldsLoss(t *testing.T) {
	strict := false
	maxTokens := int64(64)
	req := &ir.Request{Model: "claude", Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}}, Params: ir.Params{MaxTokens: &maxTokens, ResponseFormat: &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Name: "name", Description: "desc", Strict: &strict, Schema: json.RawMessage(`{}`)}}}
	_, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 3 {
		t.Fatalf("encode: %v %+v", err, losses)
	}
}
