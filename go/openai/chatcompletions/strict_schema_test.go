package chatcompletions

import (
	"encoding/json"
	"strings"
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

func anonymousFormat() *ir.ResponseFormat {
	return &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"object"}`)}
}

func geminiTool(schema string, strict bool) ir.Tool {
	tool := ir.Tool{
		Name:        "plan",
		Type:        ir.ToolTypeFunction,
		InputSchema: json.RawMessage(schema),
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceGoogle, Kind: ir.NativeKindFunctionParameters, Value: `"parameters"`,
		}},
	}
	if strict {
		value := true
		tool.Strict = &value
	}
	return tool
}

var anonymousNameLoss = ir.Loss{
	Path: "params.response_format", Field: "name", Reason: ir.LossUnsupportedSemantic,
	Detail: "Chat Completions requires a non-empty schema name",
}

// N-SC-16: without a fallback name an anonymous format refuses the request;
// the default encoder keeps omitting the format and producing the request.
func TestStrictSchemaRefusesAnonymousResponseFormatWithoutFallbackName(t *testing.T) {
	req := strictSchemaRequest(nil, anonymousFormat())
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	if out != nil {
		t.Fatalf("EncodeRequestStrictSchema() = %+v, want no request", out)
	}
	if len(losses) != 1 || losses[0] != anonymousNameLoss {
		t.Fatalf("losses = %+v, want exactly %+v", losses, anonymousNameLoss)
	}

	legacy, legacyLosses, err := EncodeRequest(req)
	if err != nil || legacy == nil {
		t.Fatalf("EncodeRequest() = (%+v, %v), want a request", legacy, err)
	}
	if legacy.ResponseFormat != nil || len(legacyLosses) != 1 || legacyLosses[0] != anonymousNameLoss {
		t.Fatalf("EncodeRequest() = (%+v, %+v), want the format omitted with the name loss", legacy.ResponseFormat, legacyLosses)
	}
}

// encodedSchema returns the json_schema format of an encoded request.
func encodedSchema(t *testing.T, out *Request) *JSONSchemaWire {
	t.Helper()
	wire, ok := out.ResponseFormat.(*ResponseFormatWire)
	if !ok || wire.JSONSchema == nil {
		t.Fatalf("response_format = %#v, want a json_schema format", out.ResponseFormat)
	}
	return wire.JSONSchema
}

func TestStrictSchemaWritesCallerSuppliedFallbackName(t *testing.T) {
	out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest(nil, anonymousFormat()), WithSchemaFallbackName("weather_result"))
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	schema := encodedSchema(t, out)
	if got := schema.Name; got != "weather_result" {
		t.Fatalf("schema name = %q, want the fallback name", got)
	}
	if got := string(schema.Schema); got != `{"type":"object"}` {
		t.Fatalf("schema = %s, want the schema verbatim", got)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
}

// N-SC-17: a name already on the format wins over the fallback.
func TestStrictSchemaFallbackNameNeverReplacesAName(t *testing.T) {
	format := anonymousFormat()
	format.Name = "own_name"
	out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest(nil, format), WithSchemaFallbackName("fallback"))
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v)", out, losses, err)
	}
	if got := encodedSchema(t, out).Name; got != "own_name" {
		t.Fatalf("schema name = %q, want the format's own name", got)
	}
	if format.Name != "own_name" {
		t.Fatalf("the IR request was modified: name = %q", format.Name)
	}
}

// N-SC-17: a malformed fallback name is a structural error.
func TestStrictSchemaRejectsInvalidFallbackName(t *testing.T) {
	for _, name := range []string{"not valid", "x/y", "名字", strings.Repeat("x", 65)} {
		out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest(nil, anonymousFormat()), WithSchemaFallbackName(name))
		if err == nil {
			t.Fatalf("EncodeRequestStrictSchema(fallback %q) = (%+v, %+v), want an error", name, out, losses)
		}
	}
}

// N-SC-2: a refused request carries its refusals and nothing else, even when
// the same request would also have produced unrelated losses.
func TestStrictSchemaRefusalReportsOnlyRefusals(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiTool(`{"type":"OBJECT","properties":{"due":{"type":"STRING"}},"propertyOrdering":["due"]}`, true)}, nil)
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	want := ir.Loss{
		Path:  "tools[0].input_schema/propertyOrdering",
		Field: "propertyOrdering", Reason: ir.LossUnsupportedSemantic,
		Detail: `schema keyword "propertyOrdering" has no verified equivalent on the target schema dialect`,
	}
	if out != nil {
		t.Fatalf("EncodeRequestStrictSchema() = %+v, want no request", out)
	}
	if len(losses) != 1 || losses[0] != want {
		t.Fatalf("losses = %+v, want exactly %+v", losses, want)
	}
}

// N-SC-8: a Gemini tool schema is rewritten for the JSON Schema target and
// the IR request is left untouched.
func TestStrictSchemaRewritesGeminiToolSchema(t *testing.T) {
	const source = `{"type":"OBJECT","properties":{"due":{"type":"STRING","nullable":true}}}`
	req := strictSchemaRequest([]ir.Tool{geminiTool(source, true)}, nil)
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil || out == nil || len(out.Tools) != 1 {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v), want one tool", out, losses, err)
	}
	const want = `{"type":"object","properties":{"due":{"type":["string","null"]}}}`
	if got := string(out.Tools[0].Function.Parameters); got != want {
		t.Fatalf("parameters = %s, want %s", got, want)
	}
	if got := string(req.Tools[0].InputSchema); got != source {
		t.Fatalf("the IR schema was modified: %s", got)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none: Chat Completions carries the strict flag", losses)
	}
}

// N-SC-2: losses unrelated to the schema dialect are reported exactly as the
// default encoder reports them for the planned request.
func TestStrictSchemaKeepsUnrelatedLosses(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiTool(`{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}`, false)}, nil)
	req.Messages = append(req.Messages, ir.Message{Role: ir.RoleAssistant, Content: []ir.Block{
		ir.RedactedThinkingBlock{Data: "opaque"},
		ir.TextBlock{Text: "answer"},
	}})
	strict, strictLosses, err := EncodeRequestStrictSchema(req)
	if err != nil || strict == nil {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v)", strict, strictLosses, err)
	}
	planned := strictSchemaRequest([]ir.Tool{geminiTool(`{"type":"object","properties":{"q":{"type":"string"}}}`, false)}, nil)
	planned.Messages = req.Messages
	defaultOut, defaultLosses, err := EncodeRequest(planned)
	if err != nil || defaultOut == nil {
		t.Fatalf("EncodeRequest() = (%+v, %+v, %v)", defaultOut, defaultLosses, err)
	}
	strictJSON, _ := json.Marshal(strict)
	defaultJSON, _ := json.Marshal(defaultOut)
	if string(strictJSON) != string(defaultJSON) {
		t.Fatalf("strict output = %s\ndefault output on the planned request = %s", strictJSON, defaultJSON)
	}
	if len(strictLosses) != 1 || len(defaultLosses) != 1 || strictLosses[0] != defaultLosses[0] {
		t.Fatalf("strict losses = %+v, default losses = %+v, want the same single loss", strictLosses, defaultLosses)
	}
}

func TestStrictSchemaRefusesDialectConfusion(t *testing.T) {
	tool := geminiTool(`{"type":"object","properties":{"q":{"type":"STRING"}}}`, false)
	tool.Native = nil // no annotation: the IR contract calls this JSON Schema
	out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest([]ir.Tool{tool}, nil))
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	want := ir.Loss{
		Path: "tools[0].input_schema/properties/q/type", Field: "type", Reason: ir.LossUnsupportedSemantic,
		Detail: `schema keyword "type" has an invalid value`,
	}
	if out != nil || len(losses) != 1 || losses[0] != want {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v), want a refusal with %+v", out, losses, want)
	}
}

// N-SC-12: a malformed schema is a structural error, not a refusal.
func TestStrictSchemaRejectsMalformedSchema(t *testing.T) {
	for _, schema := range []string{`[{"type":"object"}]`, `{"type":`, `{"type":"object","type":"array"}`} {
		out, losses, err := EncodeRequestStrictSchema(strictSchemaRequest([]ir.Tool{geminiTool(schema, false)}, nil))
		if err == nil {
			t.Fatalf("EncodeRequestStrictSchema(schema %s) = (%+v, %+v), want an error", schema, out, losses)
		}
	}
}

func TestStrictSchemaLeavesPlainRequestsToTheDefaultEncoder(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiTool(`{"type":"object","properties":{"q":{"type":"string"}}}`, false)}, nil)
	strict, strictLosses, err := EncodeRequestStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestStrictSchema() error = %v", err)
	}
	plain, plainLosses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest() error = %v", err)
	}
	strictJSON, _ := json.Marshal(strict)
	plainJSON, _ := json.Marshal(plain)
	if string(strictJSON) != string(plainJSON) || len(strictLosses) != len(plainLosses) {
		t.Fatalf("strict = (%s, %+v)\ndefault = (%s, %+v)", strictJSON, strictLosses, plainJSON, plainLosses)
	}
}

// N-SC-12: an unknown role is a structural error even when the schema would
// also be refused. The strict entry must not hide it behind a schema loss.
func TestStrictSchemaKeepsStructuralErrorsAheadOfRefusals(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{geminiTool(`{"type":"OBJECT","x-custom":1}`, true)}, nil)
	req.Messages = []ir.Message{{Role: "nope", Content: []ir.Block{ir.TextBlock{Text: "hi"}}}}
	out, losses, err := EncodeRequestStrictSchema(req)
	if err == nil || !strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v), want unknown role", out, losses, err)
	}
}

// N-SC-18: the host check is off by default and, with WithHostSchemaValidation,
// gates each site on its strict flag (spec/24 §5a).
func TestStrictSchemaHostValidationGates(t *testing.T) {
	strict := true
	oneOf := json.RawMessage(`{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}`)
	titled := json.RawMessage(`{"type":"object","properties":{"b":{"type":"string","title":"B"}},"required":["b"],"additionalProperties":false}`)
	req := strictSchemaRequest(
		[]ir.Tool{{Name: "g", Strict: &strict, InputSchema: oneOf}},
		&ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Name: "answer", Strict: &strict, Schema: titled},
	)
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil || out == nil || len(losses) != 0 {
		t.Fatalf("with the check off: (%+v, %+v, %v), want a clean encode", out, losses, err)
	}
	out, losses, err = EncodeRequestStrictSchema(req, WithHostSchemaValidation())
	if err != nil || out != nil {
		t.Fatalf("with the check on: (%+v, %v), want a refusal", out, err)
	}
	want := []ir.Loss{
		{Path: "tools[0].input_schema/properties/x/oneOf", Field: "oneOf", Reason: ir.LossUnsupportedSemantic, Detail: `schema keyword "oneOf" is not supported by the target host`},
		{Path: "params.response_format.schema/properties/b/title", Field: "title", Reason: ir.LossUnsupportedSemantic, Detail: `schema keyword "title" is not supported by the target host`},
	}
	if len(losses) != 2 || losses[0] != want[0] || losses[1] != want[1] {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
	// A site without a strict flag stays outside the host check.
	loose := strictSchemaRequest([]ir.Tool{{Name: "loose", InputSchema: oneOf}}, nil)
	out, losses, err = EncodeRequestStrictSchema(loose, WithHostSchemaValidation())
	if err != nil || out == nil || len(losses) != 0 {
		t.Fatalf("gated-off tool: (%+v, %+v, %v), want a clean encode", out, losses, err)
	}
}
