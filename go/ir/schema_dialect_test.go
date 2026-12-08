package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

func planOrFail(t *testing.T, site SchemaSite, target string) SchemaPlan {
	t.Helper()
	plan, err := PlanSchema(site, target)
	if err != nil {
		t.Fatalf("PlanSchema() error = %v", err)
	}
	return plan
}

// R1: a Gemini OpenAPI-subset type name is written in the JSON Schema
// spelling at every depth (spec/23 §6).
func TestPlanSchemaRewritesGeminiTypeCase(t *testing.T) {
	source := []byte(`{"type":"OBJECT","properties":{"city":{"type":"STRING"},"tags":{"type":"ARRAY","items":{"type":"OBJECT"}}},"required":["city"]}`)
	original := append([]byte(nil), source...)
	plan := planOrFail(t, SchemaSite{Path: "tools[0].input_schema", Schema: source, Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)

	const want = `{"type":"object","properties":{"city":{"type":"string"},"tags":{"type":"array","items":{"type":"object"}}},"required":["city"]}`
	if string(plan.Schema) != want {
		t.Fatalf("Schema = %s\nwant         %s", plan.Schema, want)
	}
	if len(plan.Issues) != 0 {
		t.Fatalf("Issues = %+v, want none", plan.Issues)
	}
	if plan.Host != SchemaDialectJSONSchema {
		t.Fatalf("Host = %q, want %q", plan.Host, SchemaDialectJSONSchema)
	}
	if string(source) != string(original) {
		t.Fatalf("PlanSchema modified its input: %s", source)
	}
}

// R2, R3, and R4 rewrite the rest of the Gemini dialect; scalar tokens keep
// their spelling and the result is compact (spec/23 §6, N-SC-13).
func TestPlanSchemaRewritesGeminiDialect(t *testing.T) {
	source := []byte(`{
      "type": "OBJECT",
      "properties": {
        "city": {"type": "STRING", "minLength": "1"},
        "days": {"type": "INTEGER", "nullable": true},
        "maybe": {"type": "BOOLEAN", "nullable": false},
        "units": {"type": "STRING", "format": "enum", "enum": ["C", "F"]},
        "hours": {"type": "ARRAY", "items": {"type": "NUMBER"}, "maxItems": "24"},
        "ratio": {"type": "NUMBER", "minimum": 0.50, "maximum": 1.50}
      },
      "required": ["city"]
    }`)
	plan := planOrFail(t, SchemaSite{Path: "tools[0].input_schema", Schema: source, Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)

	const want = `{"type":"object","properties":{"city":{"type":"string","minLength":1},"days":{"type":["integer","null"]},"maybe":{"type":"boolean"},"units":{"type":"string","enum":["C","F"]},"hours":{"type":"array","items":{"type":"number"},"maxItems":24},"ratio":{"type":"number","minimum":0.50,"maximum":1.50}},"required":["city"]}`
	if string(plan.Schema) != want {
		t.Fatalf("Schema = %s\nwant         %s", plan.Schema, want)
	}
	if len(plan.Issues) != 0 {
		t.Fatalf("Issues = %+v, want none", plan.Issues)
	}
}

// nullable may precede type in document order; R2 still finds the type.
func TestPlanSchemaRewritesNullableBeforeType(t *testing.T) {
	plan := planOrFail(t, SchemaSite{
		Schema: []byte(`{"nullable":true,"type":"STRING"}`),
		Source: SchemaDialectGeminiSchema,
	}, SchemaTargetJSONSchema)
	const want = `{"type":["string","null"]}`
	if string(plan.Schema) != want {
		t.Fatalf("Schema = %s, want %s", plan.Schema, want)
	}
}

func planIssues(t *testing.T, site SchemaSite, target string) []SchemaIssue {
	t.Helper()
	plan := planOrFail(t, site, target)
	if plan.Schema != nil {
		t.Fatalf("Schema = %s, want a refusal", plan.Schema)
	}
	if plan.Host != "" {
		t.Fatalf("Host = %q, want none on a refusal", plan.Host)
	}
	return plan.Issues
}

// N-SC-13: a schema no rule changes is written exactly as it arrived.
func TestPlanSchemaKeepsTextWhenNoRuleApplies(t *testing.T) {
	source := []byte("{\n  \"type\": \"object\",\n  \"description\": \"already JSON Schema\"\n}")
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema)
	if string(plan.Schema) != string(source) {
		t.Fatalf("Schema = %q, want the original text %q", plan.Schema, source)
	}
	if len(plan.Issues) != 0 || plan.Host != SchemaDialectJSONSchema {
		t.Fatalf("plan = %+v, want no issues and host %q", plan, SchemaDialectJSONSchema)
	}
}

// Table J does not repair an uppercase type: it is evidence of a Gemini
// dialect schema that lost its annotation (spec/23 N-SC-4).
func TestPlanSchemaRefusesUppercaseTypeFromJSONSchemaSource(t *testing.T) {
	issues := planIssues(t, SchemaSite{
		Path:   "params.response_format.schema",
		Schema: []byte(`{"type":"object","properties":{"q":{"type":"STRING"}}}`),
		Source: SchemaDialectJSONSchema,
	}, SchemaTargetJSONSchema)
	want := []SchemaIssue{{Pointer: "/properties/q/type", Keyword: "type", Detail: `schema keyword "type" has an invalid value`}}
	if len(issues) != 1 || issues[0] != want[0] {
		t.Fatalf("Issues = %+v, want %+v", issues, want)
	}
}

// Gemini-only keywords and an unspecified type are refused, one loss each,
// in pre-order document order (spec/23 N-SC-11).
func TestPlanSchemaRefusesUnverifiableGeminiKeywords(t *testing.T) {
	source := []byte(`{"type":"OBJECT","properties":{"due":{"type":"STRING","propertyOrdering":["due"]},"note":{"type":"STRING","example":"x"},"size":{"type":"INTEGER","format":"int32"},"flag":{"type":"TYPE_UNSPECIFIED"},"odd":{"type":"STRING","x-vendor":1}},"example":{"a":1},"propertyOrdering":["due","note","size","flag","odd"]}`)
	issues := planIssues(t, SchemaSite{Path: "tools[1].input_schema", Schema: source, Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	want := []SchemaIssue{
		{Pointer: "/example", Keyword: "example", Detail: schemaNoEquivalent("example")},
		{Pointer: "/propertyOrdering", Keyword: "propertyOrdering", Detail: schemaNoEquivalent("propertyOrdering")},
		{Pointer: "/properties/due/propertyOrdering", Keyword: "propertyOrdering", Detail: schemaNoEquivalent("propertyOrdering")},
		{Pointer: "/properties/note/example", Keyword: "example", Detail: schemaNoEquivalent("example")},
		{Pointer: "/properties/size/format", Keyword: "format", Detail: schemaNoEquivalent("format")},
		{Pointer: "/properties/flag/type", Keyword: "type", Detail: schemaTypeUnspecifiedDetail},
		{Pointer: "/properties/odd/x-vendor", Keyword: "x-vendor", Detail: schemaNoEquivalent("x-vendor")},
	}
	if len(issues) != len(want) {
		t.Fatalf("Issues = %+v, want %d issues %+v", issues, len(want), want)
	}
	for i := range want {
		if issues[i] != want[i] {
			t.Fatalf("Issues[%d] = %+v, want %+v", i, issues[i], want[i])
		}
	}
	loss := SchemaLoss("tools[1].input_schema", issues[2])
	wantLoss := Loss{Path: "tools[1].input_schema/properties/due/propertyOrdering", Field: "propertyOrdering", Reason: LossUnsupportedSemantic, Detail: schemaNoEquivalent("propertyOrdering")}
	if loss != wantLoss {
		t.Fatalf("SchemaLoss() = %+v, want %+v", loss, wantLoss)
	}
}

// A member of properties that happens to be named like a keyword is a
// property name, not a keyword.
func TestPlanSchemaDoesNotTreatPropertyNamesAsKeywords(t *testing.T) {
	source := []byte(`{"type":"OBJECT","properties":{"type":{"type":"STRING"},"propertyOrdering":{"type":"STRING"},"example":{"type":"STRING"}},"required":["type"]}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	const want = `{"type":"object","properties":{"type":{"type":"string"},"propertyOrdering":{"type":"string"},"example":{"type":"string"}},"required":["type"]}`
	if string(plan.Schema) != want || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want schema %s", plan, want)
	}
}

func TestPlanSchemaRefusesInvalidValues(t *testing.T) {
	invalid := func(keyword string) string { return schemaInvalidValue(keyword) }
	cases := []struct {
		name   string
		source string
		schema string
		want   SchemaIssue
	}{
		{"string length as fractional text", SchemaDialectGeminiSchema, `{"type":"OBJECT","properties":{"a":{"type":"STRING","minLength":"1.5"}}}`, SchemaIssue{"/properties/a/minLength", "minLength", invalid("minLength")}},
		{"required not an array", SchemaDialectGeminiSchema, `{"type":"OBJECT","required":"a"}`, SchemaIssue{"/required", "required", invalid("required")}},
		{"items is an array", SchemaDialectGeminiSchema, `{"type":"ARRAY","items":[{"type":"STRING"}]}`, SchemaIssue{"/items", "items", invalid("items")}},
		{"boolean schema", SchemaDialectGeminiSchema, `{"type":"ARRAY","items":true}`, SchemaIssue{"/items", "items", schemaNotObject("items")}},
		{"nullable without a type", SchemaDialectGeminiSchema, `{"nullable":true}`, SchemaIssue{"/nullable", "nullable", schemaNullableDetail}},
		{"nullable beside a type array", SchemaDialectGeminiSchema, `{"type":["STRING","NULL"],"nullable":true}`, SchemaIssue{"/nullable", "nullable", schemaNullableDetail}},
		{"nullable not a boolean", SchemaDialectGeminiSchema, `{"type":"STRING","nullable":"yes"}`, SchemaIssue{"/nullable", "nullable", invalid("nullable")}},
		{"format without enum", SchemaDialectGeminiSchema, `{"type":"STRING","format":"date"}`, SchemaIssue{"/format", "format", schemaNoEquivalent("format")}},
		{"unknown type name", SchemaDialectGeminiSchema, `{"type":"MONEY"}`, SchemaIssue{"/type", "type", invalid("type")}},
		{"number bound as text", SchemaDialectJSONSchema, `{"type":"object","properties":{"a":{"type":"integer","maximum":"10"}}}`, SchemaIssue{"/properties/a/maximum", "maximum", invalid("maximum")}},
		{"OpenAPI nullable from a JSON Schema source", SchemaDialectJSONSchema, `{"type":"object","nullable":true}`, SchemaIssue{"/nullable", "nullable", schemaNoEquivalent("nullable")}},
		{"negative count", SchemaDialectJSONSchema, `{"type":"array","minItems":-1}`, SchemaIssue{"/minItems", "minItems", invalid("minItems")}},
		{"non-empty array member empty", SchemaDialectJSONSchema, `{"type":"object","properties":{"a":{"type":"string"}},"required":[]}`, SchemaIssue{"/required", "required", invalid("required")}},
		{"nested property is a boolean", SchemaDialectJSONSchema, `{"type":"object","properties":{"a":false}}`, SchemaIssue{"/properties/a", "properties", schemaNotObject("properties")}},
		{"oneOf element is a string", SchemaDialectJSONSchema, `{"oneOf":["string"]}`, SchemaIssue{"/oneOf/0", "oneOf", schemaNotObject("oneOf")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := planIssues(t, SchemaSite{Schema: []byte(tc.schema), Source: tc.source}, SchemaTargetJSONSchema)
			if len(issues) != 1 || issues[0] != tc.want {
				t.Fatalf("Issues = %+v, want exactly %+v", issues, tc.want)
			}
		})
	}
}

// A property name is escaped for the loss pointer.
func TestPlanSchemaEscapesPropertyNamesInPointers(t *testing.T) {
	issues := planIssues(t, SchemaSite{Schema: []byte(`{"type":"STRING","properties":{"a/b~c":{"type":"STRING","example":1}}}`), Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	want := SchemaIssue{"/properties/a~1b~0c/example", "example", schemaNoEquivalent("example")}
	if len(issues) != 1 || issues[0] != want {
		t.Fatalf("Issues = %+v, want %+v", issues, want)
	}
}

// N-SC-12: malformed schemas are structural errors and never losses.
func TestPlanSchemaStructuralErrors(t *testing.T) {
	deep := strings.Repeat(`{"a":`, schemaMaxDepth+1) + `1` + strings.Repeat(`}`, schemaMaxDepth+1)
	cases := []struct{ name, schema string }{
		{"not JSON", `{"type":`},
		{"root array", `[{"type":"object"}]`},
		{"root string", `"object"`},
		{"root boolean", `true`},
		{"empty", ``},
		{"repeated member", `{"type":"STRING","type":"STRING"}`},
		{"repeated nested member", `{"type":"OBJECT","properties":{"a":{"type":"STRING","type":"STRING"}}}`},
		{"trailing data", `{"type":"OBJECT"} x`},
		{"nesting beyond the limit", deep},
	}
	for _, tc := range cases {
		for _, source := range []string{SchemaDialectJSONSchema, SchemaDialectGeminiSchema} {
			for _, target := range []string{SchemaTargetJSONSchema, SchemaTargetGemini} {
				t.Run(tc.name+"/"+source+"/"+target, func(t *testing.T) {
					plan, err := PlanSchema(SchemaSite{Schema: []byte(tc.schema), Source: source}, target)
					if err == nil {
						t.Fatalf("PlanSchema() = %+v, want a structural error", plan)
					}
					if len(plan.Issues) != 0 {
						t.Fatalf("a structural error reported issues: %+v", plan.Issues)
					}
				})
			}
		}
	}
	if _, err := PlanSchema(SchemaSite{Schema: []byte(`{}`)}, "unknown-target"); err == nil {
		t.Fatal("PlanSchema() with an unknown target error = nil")
	}
	// JSON nesting at the limit is still a schema; one more level is not
	// (the root is level 1 and each "properties" wrapper adds two).
	nest := func(wrappers int) string {
		return strings.Repeat(`{"properties":{"a":`, wrappers) + `{"type":"object"}` + strings.Repeat(`}}`, wrappers)
	}
	if _, err := PlanSchema(SchemaSite{Schema: []byte(nest(63)), Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema); err != nil {
		t.Fatalf("PlanSchema() at the nesting limit error = %v", err)
	}
	if _, err := PlanSchema(SchemaSite{Schema: []byte(nest(64)), Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema); err == nil {
		t.Fatal("PlanSchema() one level past the nesting limit error = nil")
	}
}

func TestPlanSchemaAcceptsJSONSchemaVocabulary(t *testing.T) {
	source := []byte(`{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"},"any":{"anyOf":[{"const":1},{"type":["string","null"]}]},"all":{"allOf":[{"type":"object"}]},"one":{"oneOf":[{"type":"string"},{"not":{"type":"number"}}]}},"if":{"type":"string"},"then":{"minLength":1},"else":{"multipleOf":0.5},"patternProperties":{"^a":{"type":"string"}},"additionalProperties":false,"dependentRequired":{"q":["any"]},"dependentSchemas":{"q":{"required":["any"]}},"propertyNames":{"minLength":1},"prefixItems":[{"type":"string"}],"contains":{"const":true},"minContains":0,"unevaluatedItems":{"type":"string"},"examples":[{"a":1}],"title":"t","$comment":"c","$schema":"https://json-schema.org/draft/2020-12/schema"}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema)
	if string(plan.Schema) != string(source) || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want the schema verbatim with no issues", plan)
	}
}

// N-SC-9: a schema that came from the Gemini host is written back to it
// untouched, keywords the other hosts refuse included.
func TestPlanSchemaKeepsGeminiSourceOnItsHost(t *testing.T) {
	source := []byte(`{"type":"OBJECT","propertyOrdering":["b","a"],"properties":{"b":{"type":"STRING"},"a":{"type":"STRING"}},"example":{"b":"x"}}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectGeminiSchema}, SchemaTargetGemini)
	if plan.Host != SchemaDialectGeminiSchema || string(plan.Schema) != string(source) || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want the schema verbatim on %s", plan, SchemaDialectGeminiSchema)
	}
}

// A JSON Schema source stays verbatim on the Gemini JSON Schema host when
// that host documents every keyword it uses.
func TestPlanSchemaPrefersGeminiJSONSchemaHost(t *testing.T) {
	source := []byte(`{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"},"n":{"type":"number","maximum":3},"list":{"type":"array","prefixItems":[{"type":"string"}],"minItems":1},"either":{"oneOf":[{"type":"string"},{"type":"number"}]},"opt":{"type":["string","null"]}},"additionalProperties":false,"required":["q"]}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectJSONSchema}, SchemaTargetGemini)
	if plan.Host != SchemaDialectGeminiJSONSchema || string(plan.Schema) != string(source) || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want the schema verbatim on %s", plan, SchemaDialectGeminiJSONSchema)
	}
}

// A JSON Schema source outside that host's list falls back to the OpenAPI
// host, where only the type spelling changes (spec/23 R1, N-SC-9).
func TestPlanSchemaFallsBackToGeminiSchemaHost(t *testing.T) {
	source := []byte(`{"type":"object","properties":{"q":{"type":"string","minLength":1,"default":"x"},"n":{"type":"integer","minimum":0.50}},"minProperties":1,"required":["q"]}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectJSONSchema}, SchemaTargetGemini)
	const want = `{"type":"OBJECT","properties":{"q":{"type":"STRING","minLength":1,"default":"x"},"n":{"type":"INTEGER","minimum":0.50}},"minProperties":1,"required":["q"]}`
	if plan.Host != SchemaDialectGeminiSchema || string(plan.Schema) != want || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want host %s and schema %s", plan, SchemaDialectGeminiSchema, want)
	}
}

// An uppercase type in a json-schema source is never rewritten, but the
// OpenAPI host documents that spelling, so the Gemini face carries the schema
// to that host verbatim (spec/23 N-SC-9). A json-schema target refuses it.
func TestPlanSchemaGeminiTargetKeepsUppercaseTypeOnOpenAPIHost(t *testing.T) {
	source := []byte(`{"type":"STRING"}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectJSONSchema}, SchemaTargetGemini)
	if plan.Host != SchemaDialectGeminiSchema || string(plan.Schema) != string(source) || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want the schema verbatim on %s", plan, SchemaDialectGeminiSchema)
	}
	// Any other spelling belongs to neither host.
	issues := planIssues(t, SchemaSite{Schema: []byte(`{"type":"String"}`), Source: SchemaDialectJSONSchema}, SchemaTargetGemini)
	want := []SchemaIssue{{"/type", "type", schemaInvalidValue("type")}}
	if len(issues) != 1 || issues[0] != want[0] {
		t.Fatalf("Issues = %+v, want %+v", issues, want)
	}
}

func TestPlanSchemaGeminiTargetRefusals(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		want   []SchemaIssue
	}{
		{
			name:   "keyword in neither host",
			schema: `{"type":"object","properties":{"q":{"const":"x","minLength":1}}}`,
			want:   []SchemaIssue{{"/properties/q/const", "const", schemaNoEquivalent("const")}},
		},
		{
			name:   "ref with a sibling is reported for the preferred host",
			schema: `{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q","description":"x"}}}`,
			want:   []SchemaIssue{{"/properties/q", "$ref", schemaRefSiblingDetail}},
		},
		{
			name:   "enum with an object",
			schema: `{"type":"object","properties":{"q":{"enum":[{"x":1}]}}}`,
			want:   []SchemaIssue{{"/properties/q/enum", "enum", schemaInvalidValue("enum")}},
		},
		{
			name:   "defs below the root",
			schema: `{"type":"object","properties":{"p":{"$defs":{"a":{"type":"string"}},"type":"object"}}}`,
			want:   []SchemaIssue{{"/properties/p/$defs", "$defs", schemaDefsRootDetail}},
		},
		{
			name:   "keyword in neither host at the root",
			schema: `{"$comment":"x","type":"object"}`,
			want:   []SchemaIssue{{"/$comment", "$comment", schemaNoEquivalent("$comment")}},
		},
		{
			name:   "invalid in both hosts",
			schema: `{"type":"object","required":"q"}`,
			want:   []SchemaIssue{{"/required", "required", schemaInvalidValue("required")}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := planIssues(t, SchemaSite{Schema: []byte(tc.schema), Source: SchemaDialectJSONSchema}, SchemaTargetGemini)
			if len(issues) != len(tc.want) {
				t.Fatalf("Issues = %+v, want %+v", issues, tc.want)
			}
			for i := range tc.want {
				if issues[i] != tc.want[i] {
					t.Fatalf("Issues[%d] = %+v, want %+v", i, issues[i], tc.want[i])
				}
			}
		})
	}
}

func TestPlanSchemaSourceDialectHelpers(t *testing.T) {
	geminiTool := &Tool{Name: "f", InputSchema: json.RawMessage(`{}`), Native: []NativeAnnotation{
		{Source: NativeSourceGoogle, Kind: NativeKindFunctionParameters, Value: `"parameters"`},
	}}
	if got := ToolSchemaDialect(geminiTool); got != SchemaDialectGeminiSchema {
		t.Fatalf("ToolSchemaDialect() = %q, want %q", got, SchemaDialectGeminiSchema)
	}
	jsonSchemaTool := &Tool{Name: "f", InputSchema: json.RawMessage(`{}`), Native: []NativeAnnotation{
		{Source: NativeSourceGoogle, Kind: NativeKindFunctionParameters, Value: `"parametersJsonSchema"`},
	}}
	if got := ToolSchemaDialect(jsonSchemaTool); got != SchemaDialectJSONSchema {
		t.Fatalf("ToolSchemaDialect() = %q, want %q", got, SchemaDialectJSONSchema)
	}
	if got := ToolSchemaDialect(&Tool{Name: "f"}); got != SchemaDialectJSONSchema {
		t.Fatalf("ToolSchemaDialect() without annotation = %q, want %q", got, SchemaDialectJSONSchema)
	}

	format := &ResponseFormat{Type: ResponseFormatJSONSchema, Schema: json.RawMessage(`{"type":"OBJECT"}`)}
	geminiFormat := &Request{
		Model:  "m",
		Params: Params{ResponseFormat: format},
		Native: []NativeAnnotation{{Source: NativeSourceGoogle, Kind: NativeKindResponseSchema, Value: `"responseSchema"`}},
	}
	jsonFormat := &Request{
		Model:  "m",
		Params: Params{ResponseFormat: format},
		Native: []NativeAnnotation{{Source: NativeSourceGoogle, Kind: NativeKindResponseJSONSchema, Value: `"responseJsonSchema"`}},
	}
	sites := RequestSchemaSites(&Request{
		Tools: []Tool{
			{Name: "custom", Type: ToolTypeCustom, InputSchema: json.RawMessage(`{"type":"object"}`)},
			{Name: "bare", Type: ToolTypeFunction},
			*geminiTool,
		},
		Params: geminiFormat.Params,
		Native: geminiFormat.Native,
	})
	wantSources := []string{SchemaDialectGeminiSchema, SchemaDialectGeminiSchema}
	wantPaths := []string{"tools[2].input_schema", "params.response_format.schema"}
	if len(sites) != len(wantPaths) {
		t.Fatalf("RequestSchemaSites() = %+v, want %d sites", sites, len(wantPaths))
	}
	for i := range sites {
		if sites[i].Path != wantPaths[i] || sites[i].Source != wantSources[i] {
			t.Fatalf("site %d = %+v, want path %q source %q", i, sites[i], wantPaths[i], wantSources[i])
		}
	}
	if ResponseSchemaDialect(jsonFormat) != SchemaDialectJSONSchema || ResponseSchemaDialect(&Request{}) != SchemaDialectJSONSchema {
		t.Fatal("ResponseSchemaDialect() without a response_schema annotation must be json-schema")
	}
	plain := &Request{Params: Params{ResponseFormat: &ResponseFormat{Type: ResponseFormatJSONObject}}}
	if sites := RequestSchemaSites(plain); len(sites) != 0 {
		t.Fatalf("RequestSchemaSites() = %+v, want none for a json_object format", sites)
	}
}

func TestValidateSchemaFallbackName(t *testing.T) {
	for _, name := range []string{"a", "Weather_Result-2", strings.Repeat("a", 64)} {
		if err := ValidateSchemaFallbackName(name); err != nil {
			t.Fatalf("ValidateSchemaFallbackName(%q) error = %v", name, err)
		}
	}
	for _, name := range []string{"", "a b", "a.b", "名字", strings.Repeat("a", 65), "a/b"} {
		if err := ValidateSchemaFallbackName(name); err == nil {
			t.Fatalf("ValidateSchemaFallbackName(%q) error = nil", name)
		}
	}
}

// N-SC-13: rewriting copies every scalar token byte for byte, including
// number spellings, string escapes, and member names written with escapes.
func TestPlanSchemaRejectsZeroExponentAndLeadingZeros(t *testing.T) {
	zero := planIssues(t, SchemaSite{Schema: []byte(`{"type":"NUMBER","multipleOf":0e1}`), Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	if len(zero) != 1 || zero[0].Pointer != "/multipleOf" {
		t.Fatalf("Issues = %+v, want multipleOf", zero)
	}
	leading := planIssues(t, SchemaSite{Schema: []byte(`{"type":"ARRAY","minItems":"001"}`), Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	if len(leading) != 1 || leading[0].Pointer != "/minItems" {
		t.Fatalf("Issues = %+v, want minItems", leading)
	}
	small := planOrFail(t, SchemaSite{Schema: []byte(`{"type":"NUMBER","multipleOf":1e-3}`), Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	if len(small.Issues) != 0 || !strings.Contains(string(small.Schema), "1e-3") {
		t.Fatalf("plan = %+v, want 1e-3 kept", small)
	}
}

func TestPlanSchemaPreservesScalarTokens(t *testing.T) {
	source := []byte(`{"type":"OBJECT","properties":{"café":{"type":"STRING"},"big":{"type":"NUMBER","maximum":0.12345678901234567890123456789},"neg":{"type":"INTEGER","minimum":-0},"exp":{"type":"NUMBER","maximum":1e+09},"text":{"type":"STRING","description":"a \"quoted\" \n escape"},"type":{"type":"BOOLEAN"}},"required":["café"]}`)
	plan := planOrFail(t, SchemaSite{Schema: source, Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	const want = `{"type":"object","properties":{"café":{"type":"string"},"big":{"type":"number","maximum":0.12345678901234567890123456789},"neg":{"type":"integer","minimum":-0},"exp":{"type":"number","maximum":1e+09},"text":{"type":"string","description":"a \"quoted\" \n escape"},"type":{"type":"boolean"}},"required":["café"]}`
	if string(plan.Schema) != want {
		t.Fatalf("Schema = %s\nwant         %s", plan.Schema, want)
	}
	if len(plan.Issues) != 0 {
		t.Fatalf("Issues = %+v, want none", plan.Issues)
	}
}

func TestPlanSchemaRejectsEmptyTypeArrayInDocumentOrder(t *testing.T) {
	issues := planIssues(t, SchemaSite{Schema: []byte(`{"x-vendor":1,"type":[]}`), Source: SchemaDialectGeminiSchema}, SchemaTargetJSONSchema)
	if len(issues) != 2 || issues[0].Pointer != "/x-vendor" || issues[0].Keyword != "x-vendor" || issues[1].Pointer != "/type" || issues[1].Keyword != "type" {
		t.Fatalf("Issues = %+v, want /x-vendor then /type", issues)
	}
}
