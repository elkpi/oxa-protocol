package gemini

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func strictSchemaTool(name, schema, sourceMember string) ir.Tool {
	tool := ir.Tool{Name: name, Type: ir.ToolTypeFunction, InputSchema: json.RawMessage(schema)}
	if sourceMember != "" {
		tool.Native = []ir.NativeAnnotation{{
			Source: ir.NativeSourceGoogle, Kind: ir.NativeKindFunctionParameters, Value: sourceMember,
		}}
	}
	return tool
}

func strictSchemaRequest(tools []ir.Tool, format *ir.ResponseFormat, native []ir.NativeAnnotation) *ir.Request {
	return &ir.Request{
		Model:    "gemini-3-pro",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Tools:    tools,
		Params:   ir.Params{ResponseFormat: format},
		Native:   native,
	}
}

// N-SC-9: each schema picks its own host. A JSON Schema source stays verbatim
// on the JSON Schema host when that host documents it, falls back to the
// OpenAPI host with the type spelling rewritten, and a Gemini source is
// written back to the OpenAPI host untouched.
func TestEncodeRequestStrictSchemaChoosesAHostPerSchema(t *testing.T) {
	refs := `{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"}}}`
	lengths := `{"type":"object","properties":{"q":{"type":"string","minLength":1,"default":"x"}}}`
	openapi := `{"type":"OBJECT","properties":{"q":{"type":"STRING"}},"propertyOrdering":["q"]}`
	req := strictSchemaRequest(
		[]ir.Tool{
			strictSchemaTool("refs", refs, ""),
			strictSchemaTool("lengths", lengths, ""),
			strictSchemaTool("openapi", openapi, `"parameters"`),
		},
		&ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(refs)},
		nil,
	)
	out, losses, err := EncodeRequestStrictSchema(req)
	if err != nil || out == nil || len(out.Tools) != 3 {
		t.Fatalf("EncodeRequestStrictSchema() = (%+v, %+v, %v), want three tools", out, losses, err)
	}
	declarations := func(i int) FunctionDeclaration { return out.Tools[i].FunctionDeclarations[0] }
	if got := string(declarations(0).ParametersJSONSchema); got != refs || declarations(0).Parameters != nil {
		t.Fatalf("refs tool = %s / %s, want parametersJsonSchema verbatim", declarations(0).Parameters, got)
	}
	const wantLengths = `{"type":"OBJECT","properties":{"q":{"type":"STRING","minLength":1,"default":"x"}}}`
	if got := string(declarations(1).Parameters); got != wantLengths || declarations(1).ParametersJSONSchema != nil {
		t.Fatalf("lengths tool = %s / %s, want parameters rewritten to %s", got, declarations(1).ParametersJSONSchema, wantLengths)
	}
	if got := string(declarations(2).Parameters); got != openapi || declarations(2).ParametersJSONSchema != nil {
		t.Fatalf("openapi tool = %s / %s, want parameters verbatim", got, declarations(2).ParametersJSONSchema)
	}
	if got := string(out.GenerationConfig.ResponseJSONSchema); got != refs || out.GenerationConfig.ResponseSchema != nil {
		t.Fatalf("response format = %s / %s, want responseJsonSchema verbatim", out.GenerationConfig.ResponseSchema, got)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}

	raw, _, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	for _, want := range []string{`"parametersJsonSchema":` + refs, `"parameters":` + wantLengths, `"parameters":` + openapi, `"responseJsonSchema":` + refs} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Fatalf("EncodeRequestJSONStrictSchema() = %s, want it to contain %s", raw, want)
		}
	}
	// The IR request keeps its schemas.
	if got := string(req.Tools[1].InputSchema); got != lengths {
		t.Fatalf("the IR schema was modified: %s", got)
	}
}

// N-SC-2, N-SC-9: a schema neither host accepts refuses the whole request.
func TestEncodeRequestStrictSchemaRefuses(t *testing.T) {
	req := strictSchemaRequest([]ir.Tool{strictSchemaTool("odd", `{"type":"object","properties":{"q":{"const":"x"}}}`, "")}, nil, nil)
	want := ir.Loss{
		Path: "tools[0].input_schema/properties/q/const", Field: "const", Reason: ir.LossUnsupportedSemantic,
		Detail: `schema keyword "const" has no verified equivalent on the target schema dialect`,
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

// A request whose schemas all came from Gemini encodes exactly as the default
// encoder writes it.
func TestEncodeRequestStrictSchemaMatchesDefaultForGeminiSources(t *testing.T) {
	openapi := `{"type":"OBJECT","properties":{"q":{"type":"STRING"}},"propertyOrdering":["q"]}`
	req := strictSchemaRequest(
		[]ir.Tool{strictSchemaTool("plan", openapi, `"parameters"`)},
		&ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"OBJECT"}`)},
		[]ir.NativeAnnotation{{Source: ir.NativeSourceGoogle, Kind: ir.NativeKindResponseSchema, Value: `"responseSchema"`}},
	)
	strict, strictLosses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSONStrictSchema() error = %v", err)
	}
	defaultRaw, defaultLosses, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatalf("EncodeRequestJSON() error = %v", err)
	}
	if !bytes.Equal(strict, defaultRaw) || len(strictLosses) != len(defaultLosses) {
		t.Fatalf("strict = (%s, %+v)\ndefault = (%s, %+v)", strict, strictLosses, defaultRaw, defaultLosses)
	}
}
