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
// spelling at every depth (spec/24 §6).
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
// their spelling and the result is compact (spec/24 §6, N-SC-13).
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
// dialect schema that lost its annotation (spec/24 N-SC-4).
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
// in pre-order document order (spec/24 N-SC-11).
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
// host, where only the type spelling changes (spec/24 R1, N-SC-9).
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
// to that host verbatim (spec/24 N-SC-9). A json-schema target refuses it.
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

// --- spec/24 §5a: host keyword-subset checks (N-SC-18..22) ---

func hostedIssues(t *testing.T, site SchemaSite, target, host string) []SchemaIssue {
	t.Helper()
	plan, err := PlanSchemaHosted(site, target, host)
	if err != nil {
		t.Fatalf("PlanSchemaHosted() error = %v", err)
	}
	return plan.Issues
}

// PlanSchema keeps its two-argument signature and matches the hosted
// variant with the check off (five-language public API, spec/24 §11).
func TestPlanSchemaHostedOpenAI(t *testing.T) {
	site := SchemaSite{Path: "tools[0].input_schema", Schema: []byte(`{"type":"object","properties":{"x":{"oneOf":[{"type":"string"},{"type":"number"}]}},"required":["x"],"additionalProperties":false}`), Source: SchemaDialectJSONSchema}
	issues := hostedIssues(t, site, SchemaTargetJSONSchema, SchemaHostOpenAIStrict)
	want := []SchemaIssue{{Pointer: "/properties/x/oneOf", Keyword: "oneOf", Detail: schemaHostNoEquivalent("oneOf")}}
	if len(issues) != 1 || issues[0] != want[0] {
		t.Fatalf("Issues = %+v, want %+v", issues, want)
	}
	off := hostedIssues(t, site, SchemaTargetJSONSchema, "")
	if len(off) != 0 {
		t.Fatalf("hosted with the check off: Issues = %+v, want none", off)
	}
	base, err := PlanSchema(site, SchemaTargetJSONSchema)
	if err != nil {
		t.Fatalf("PlanSchema() error = %v", err)
	}
	if len(base.Issues) != 0 || base.Schema == nil {
		t.Fatalf("PlanSchema() = %+v, want a clean plan", base)
	}
	hosted, err := PlanSchemaHosted(site, SchemaTargetJSONSchema, "")
	if err != nil {
		t.Fatalf("PlanSchemaHosted() error = %v", err)
	}
	if string(hosted.Schema) != string(base.Schema) || len(hosted.Issues) != 0 {
		t.Fatalf("hosted-off plan = %+v, want it to match PlanSchema %+v", hosted, base)
	}
}

// Table O structural rules: root object, explicit additionalProperties:
// false, every property in required, and the format value domain
// (spec/24 N-SC-19, N-SC-22).
func TestPlanSchemaHostedOpenAIStructure(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		want   SchemaIssue
	}{
		{"root array", `{"type":"array","items":{"type":"string"}}`,
			SchemaIssue{"", "type", schemaHostRootDetail}},
		{"root anyOf", `{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}]}`,
			SchemaIssue{"", "type", schemaHostRootDetail}},
		{"missing additionalProperties", `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`,
			SchemaIssue{"", "additionalProperties", schemaHostAdditionalPropertiesDetail}},
		{"additionalProperties not false", `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":true}`,
			SchemaIssue{"/additionalProperties", "additionalProperties", schemaInvalidValue("additionalProperties")}},
		{"property not in required", `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"],"additionalProperties":false}`,
			SchemaIssue{"/properties/b", "required", schemaHostRequiredDetail}},
		{"format outside the domain", `{"type":"object","properties":{"w":{"type":"string","format":"int64"}},"required":["w"],"additionalProperties":false}`,
			SchemaIssue{"/properties/w/format", "format", schemaInvalidValue("format")}},
		{"annotation outside the table", `{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false}`,
			SchemaIssue{"/properties/a/title", "title", schemaHostNoEquivalent("title")}},
		{"vendor keyword outside both tables", `{"type":"object","properties":{"a":{"type":"string","x-vendor":1}},"required":["a"],"additionalProperties":false}`,
			SchemaIssue{"/properties/a/x-vendor", "x-vendor", schemaNoEquivalent("x-vendor")}},
		{"non-scalar enum", `{"type":"object","properties":{"e":{"enum":["a",{}]}},"required":["e"],"additionalProperties":false}`,
			SchemaIssue{"/properties/e/enum", "enum", schemaInvalidValue("enum")}},
		{"non-scalar const", `{"type":"object","properties":{"e":{"const":{}}},"required":["e"],"additionalProperties":false}`,
			SchemaIssue{"/properties/e/const", "const", schemaInvalidValue("const")}},
		{"external ref", `{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}`,
			SchemaIssue{"/properties/x/$ref", "$ref", schemaHostRefInternalDetail}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := hostedIssues(t, SchemaSite{Schema: []byte(tc.schema), Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostOpenAIStrict)
			if len(issues) != 1 || issues[0] != tc.want {
				t.Fatalf("Issues = %+v, want exactly %+v", issues, tc.want)
			}
		})
	}
	// A Table O pass: recursion via $defs on a required path, uuid, const,
	// description, array bounds, and nested objects all stay clean.
	pass := []byte(`{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"anyOf":[{"$ref":"#/$defs/node"},{"type":"null"}]}},"required":["value","next"],"additionalProperties":false}},"type":"object","properties":{"root":{"$ref":"#/$defs/node","description":"root"},"tags":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":5},"id":{"type":"string","format":"uuid","pattern":"^[a-f0-9-]+$"},"kind":{"const":"pii"}},"required":["root","tags","id","kind"],"additionalProperties":false}`)
	if issues := hostedIssues(t, SchemaSite{Schema: pass, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostOpenAIStrict); len(issues) != 0 {
		t.Fatalf("Issues = %+v, want none", issues)
	}
}

// Table A: value domains and the structural rules, with the loss
// positions of N-SC-22 (spec/24 N-SC-20).
func TestPlanSchemaHostedAnthropic(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		want   SchemaIssue
	}{
		{"anyOf beside type", `{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}`,
			SchemaIssue{"/anyOf", "anyOf", schemaAnyOfSiblingDetail}},
		{"anyOf beside properties only", `{"properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false,"anyOf":[{"type":"string"}]}`,
			SchemaIssue{"/anyOf", "anyOf", schemaAnyOfSiblingDetail}},
		{"anyOf beside ref", `{"type":"object","properties":{"x":{"anyOf":[{"type":"string"}],"$ref":"#/$defs/a"}},"required":["x"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}}`,
			SchemaIssue{"/properties/x/anyOf", "anyOf", schemaAnyOfSiblingDetail}},
		{"allOf conflicting types", `{"type":"object","properties":{"u":{"allOf":[{"type":"string"},{"type":"number"}]}},"required":["u"],"additionalProperties":false}`,
			SchemaIssue{"/properties/u/allOf/1", "allOf", schemaAllOfConflictDetail}},
		{"allOf member holding a ref", `{"type":"object","properties":{"u":{"allOf":[{"$ref":"#/definitions/x"},{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}]}},"required":["u"],"additionalProperties":false}`,
			SchemaIssue{"/properties/u/allOf/0/$ref", "$ref", schemaAllOfNestedDetail("$ref")}},
		{"minItems beyond one", `{"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["i"],"additionalProperties":false}`,
			SchemaIssue{"/properties/i/minItems", "minItems", schemaInvalidValue("minItems")}},
		{"enum with an object element", `{"type":"object","properties":{"e":{"enum":["a",{}]}},"required":["e"],"additionalProperties":false}`,
			SchemaIssue{"/properties/e/enum", "enum", schemaInvalidValue("enum")}},
		{"missing additionalProperties", `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`,
			SchemaIssue{"", "additionalProperties", schemaHostAdditionalPropertiesDetail}},
		{"numeric constraint", `{"type":"object","properties":{"n":{"type":"number","minimum":0}},"required":["n"],"additionalProperties":false}`,
			SchemaIssue{"/properties/n/minimum", "minimum", schemaHostNoEquivalent("minimum")}},
		{"external ref", `{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}`,
			SchemaIssue{"/properties/x/$ref", "$ref", schemaHostRefInternalDetail}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := hostedIssues(t, SchemaSite{Schema: []byte(tc.schema), Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic)
			if len(issues) != 1 || issues[0] != tc.want {
				t.Fatalf("Issues = %+v, want exactly %+v", issues, tc.want)
			}
		})
	}
	pass := []byte(`{"type":"object","properties":{"c":{"const":"pii","description":"marker"},"n":{"type":"string","default":"n/a","title":"N"},"r":{"type":"string","pattern":"^re:","format":"uri"},"i":{"type":"array","items":{"type":"string"},"minItems":0.0},"j":{"type":"array","items":{"type":"string"},"minItems":1.0},"k":{"type":"array","items":{"type":"string"},"minItems":-0}},"required":["c","n","r","i","j","k"],"additionalProperties":false}`)
	if issues := hostedIssues(t, SchemaSite{Schema: pass, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic); len(issues) != 0 {
		t.Fatalf("Issues = %+v, want none", issues)
	}
}

func TestSchemaZeroOrOne(t *testing.T) {
	for _, token := range []string{"0", "1", "0.0", "1.0", "-0", "-0.0", "1.00"} {
		if !schemaZeroOrOne(token) {
			t.Fatalf("schemaZeroOrOne(%q) = false, want true", token)
		}
	}
	for _, token := range []string{"2", "-1", "01", "0e0", "1.5", "1e0"} {
		if schemaZeroOrOne(token) {
			t.Fatalf("schemaZeroOrOne(%q) = true, want false", token)
		}
	}
}

// Host checking runs only after §7 planning is clean and sees the rewritten
// schema (spec/24 N-SC-18).
func TestPlanSchemaHostedTwoPass(t *testing.T) {
	mixed := hostedIssues(t, SchemaSite{
		Schema: []byte(`{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false,"x-vendor":1}`),
		Source: SchemaDialectJSONSchema,
	}, SchemaTargetJSONSchema, SchemaHostOpenAIStrict)
	wantMixed := []SchemaIssue{{Pointer: "/x-vendor", Keyword: "x-vendor", Detail: schemaNoEquivalent("x-vendor")}}
	if len(mixed) != 1 || mixed[0] != wantMixed[0] {
		t.Fatalf("mixed Issues = %+v, want exactly %+v", mixed, wantMixed)
	}
	shape := hostedIssues(t, SchemaSite{
		Schema: []byte(`{"type":"object","properties":{"w":{"type":"string","format":5}},"required":["w"],"additionalProperties":false}`),
		Source: SchemaDialectJSONSchema,
	}, SchemaTargetJSONSchema, SchemaHostOpenAIStrict)
	wantShape := SchemaIssue{Pointer: "/properties/w/format", Keyword: "format", Detail: schemaInvalidValue("format")}
	if len(shape) != 1 || shape[0] != wantShape {
		t.Fatalf("format shape Issues = %+v, want exactly %+v", shape, wantShape)
	}
	rewritten := hostedIssues(t, SchemaSite{
		Schema: []byte(`{"type":"OBJECT","properties":{"x":{"type":"ARRAY","items":{"type":"STRING"},"minItems":"2"}},"additionalProperties":false}`),
		Source: SchemaDialectGeminiSchema,
	}, SchemaTargetJSONSchema, SchemaHostAnthropic)
	wantRewritten := SchemaIssue{Pointer: "/properties/x/minItems", Keyword: "minItems", Detail: schemaInvalidValue("minItems")}
	if len(rewritten) != 1 || rewritten[0] != wantRewritten {
		t.Fatalf("rewritten minItems Issues = %+v, want exactly %+v", rewritten, wantRewritten)
	}
	nullable := hostedIssues(t, SchemaSite{
		Schema: []byte(`{"type":"OBJECT","nullable":true,"properties":{"a":{"type":"STRING"}},"required":["a"],"additionalProperties":false}`),
		Source: SchemaDialectGeminiSchema,
	}, SchemaTargetJSONSchema, SchemaHostOpenAIStrict)
	wantNullable := SchemaIssue{Pointer: "", Keyword: "type", Detail: schemaHostRootDetail}
	if len(nullable) != 1 || nullable[0] != wantNullable {
		t.Fatalf("nullable root Issues = %+v, want exactly %+v", nullable, wantNullable)
	}
	allOf := hostedIssues(t, SchemaSite{
		Schema: []byte(`{"type":"OBJECT","properties":{"u":{"allOf":[{"type":"STRING","nullable":true},{"type":"NULL"}]}},"required":["u"],"additionalProperties":false}`),
		Source: SchemaDialectGeminiSchema,
	}, SchemaTargetJSONSchema, SchemaHostAnthropic)
	if len(allOf) != 0 {
		t.Fatalf("rewritten allOf Issues = %+v, want none", allOf)
	}
}

func TestPlanSchemaHostedCycleOrder(t *testing.T) {
	schema := []byte(`{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"},"z":{"type":"string","minLength":1}},"required":["start","z"],"additionalProperties":false}`)
	issues := hostedIssues(t, SchemaSite{Schema: schema, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic)
	want := []SchemaIssue{
		{Pointer: "/$defs/node", Keyword: "$ref", Detail: schemaHostRecursiveDetail},
		{Pointer: "/$defs/node/properties/next", Keyword: "$ref", Detail: schemaHostRecursiveDetail},
		{Pointer: "/properties/z/minLength", Keyword: "minLength", Detail: schemaHostNoEquivalent("minLength")},
	}
	if len(issues) != len(want) {
		t.Fatalf("Issues = %+v, want %d issues", issues, len(want))
	}
	for i := range want {
		if issues[i] != want[i] {
			t.Fatalf("Issues[%d] = %+v, want %+v", i, issues[i], want[i])
		}
	}
}

func TestPlanSchemaHostedAllOfNestedOrder(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"u":{"allOf":[{"allOf":[{"type":"string"}],"$ref":"#/$defs/a"},{"type":"string"}]}},"required":["u"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}}`)
	issues := hostedIssues(t, SchemaSite{Schema: schema, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic)
	want := []SchemaIssue{
		{Pointer: "/properties/u/allOf/0/allOf", Keyword: "allOf", Detail: schemaAllOfNestedDetail("allOf")},
		{Pointer: "/properties/u/allOf/0/$ref", Keyword: "$ref", Detail: schemaAllOfNestedDetail("$ref")},
	}
	if len(issues) != len(want) {
		t.Fatalf("Issues = %+v, want %d issues", issues, len(want))
	}
	for i := range want {
		if issues[i] != want[i] {
			t.Fatalf("Issues[%d] = %+v, want %+v", i, issues[i], want[i])
		}
	}
}

// Table A refuses every subschema on a reference cycle, in pre-order
// document order (spec/24 N-SC-20 rule 2, N-SC-21, N-SC-22).
func TestPlanSchemaAnthropicCycles(t *testing.T) {
	schema := []byte(`{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false}`)
	site := SchemaSite{Schema: schema, Source: SchemaDialectJSONSchema}
	issues := hostedIssues(t, site, SchemaTargetJSONSchema, SchemaHostAnthropic)
	want := []SchemaIssue{
		{Pointer: "/$defs/node", Keyword: "$ref", Detail: schemaHostRecursiveDetail},
		{Pointer: "/$defs/node/properties/next", Keyword: "$ref", Detail: schemaHostRecursiveDetail},
	}
	if len(issues) != len(want) {
		t.Fatalf("Issues = %+v, want %d issues", issues, len(want))
	}
	for i := range want {
		if issues[i] != want[i] {
			t.Fatalf("Issues[%d] = %+v, want %+v", i, issues[i], want[i])
		}
	}
	if issues := hostedIssues(t, site, SchemaTargetJSONSchema, ""); len(issues) != 0 {
		t.Fatalf("with the host check off: Issues = %+v, want none", issues)
	}
}

// Table GJ (the default Gemini path, no option) refuses a cycle entered
// through required properties and accepts one entered only through
// non-required properties (spec/24 Table GJ fourth rule, N-SC-21).
func TestPlanSchemaGJCyclicRefs(t *testing.T) {
	required := SchemaSite{Schema: []byte(`{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}`), Source: SchemaDialectJSONSchema}
	issues := planIssues(t, required, SchemaTargetGemini)
	want := []SchemaIssue{
		{Pointer: "/$defs/node", Keyword: "$ref", Detail: schemaCyclicRequiredDetail},
		{Pointer: "/$defs/node/properties/next", Keyword: "$ref", Detail: schemaCyclicRequiredDetail},
	}
	if len(issues) != len(want) {
		t.Fatalf("Issues = %+v, want %d issues", issues, len(want))
	}
	for i := range want {
		if issues[i] != want[i] {
			t.Fatalf("Issues[%d] = %+v, want %+v", i, issues[i], want[i])
		}
	}
	optional := SchemaSite{Schema: []byte(`{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"$ref":"#/$defs/node"}},"required":["value"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}`), Source: SchemaDialectJSONSchema}
	plan := planOrFail(t, optional, SchemaTargetGemini)
	if plan.Host != SchemaDialectGeminiJSONSchema || len(plan.Issues) != 0 {
		t.Fatalf("plan = %+v, want the GJ host with no issues", plan)
	}
}

// The host check is gated by the site strict flag; the Anthropic profile
// checks the response format unconditionally (spec/24 N-SC-18).
func TestPlanStrictRequestHostGate(t *testing.T) {
	strictTrue := true
	newReq := func(toolStrict, formatStrict *bool) *Request {
		return &Request{
			Model: "m",
			Tools: []Tool{{Name: "gated", Strict: toolStrict, InputSchema: json.RawMessage(`{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}`)}},
			Params: Params{ResponseFormat: &ResponseFormat{
				Type:   ResponseFormatJSONSchema,
				Name:   "answer",
				Strict: formatStrict,
				Schema: json.RawMessage(`{"type":"object","properties":{"y":{"oneOf":[{"type":"string"}]}},"required":["y"],"additionalProperties":false}`),
			}},
		}
	}
	wantLoss := Loss{Path: "params.response_format.schema/properties/y/oneOf", Field: "oneOf", Reason: LossUnsupportedSemantic, Detail: schemaHostNoEquivalent("oneOf")}
	t.Run("openai gates both sites", func(t *testing.T) {
		plan, err := PlanStrictRequest(newReq(&strictTrue, &strictTrue), SchemaTargetJSONSchema, StrictOptions{HostSchema: SchemaHostOpenAIStrict})
		if err != nil {
			t.Fatalf("PlanStrictRequest() error = %v", err)
		}
		if plan.Request != nil || len(plan.Losses) != 2 {
			t.Fatalf("plan = %+v with %d losses, want a refusal with 2 losses", plan.Request, len(plan.Losses))
		}
		plan, err = PlanStrictRequest(newReq(nil, &strictTrue), SchemaTargetJSONSchema, StrictOptions{HostSchema: SchemaHostOpenAIStrict})
		if err != nil {
			t.Fatalf("PlanStrictRequest() error = %v", err)
		}
		if plan.Request != nil || len(plan.Losses) != 1 || plan.Losses[0] != wantLoss {
			t.Fatalf("gated tool: plan = %+v with losses %+v, want only the format loss", plan.Request, plan.Losses)
		}
		plan, err = PlanStrictRequest(newReq(nil, nil), SchemaTargetJSONSchema, StrictOptions{HostSchema: SchemaHostOpenAIStrict})
		if err != nil {
			t.Fatalf("PlanStrictRequest() error = %v", err)
		}
		if plan.Request == nil || len(plan.Losses) != 0 {
			t.Fatalf("no strict flags: plan = %+v, want a clean encode", plan.Request)
		}
	})
	t.Run("anthropic format is unconditional", func(t *testing.T) {
		plan, err := PlanStrictRequest(newReq(nil, nil), SchemaTargetJSONSchema, StrictOptions{HostSchema: SchemaHostAnthropic})
		if err != nil {
			t.Fatalf("PlanStrictRequest() error = %v", err)
		}
		if plan.Request != nil || len(plan.Losses) != 1 || plan.Losses[0] != wantLoss {
			t.Fatalf("plan = %+v with losses %+v, want only the format loss", plan.Request, plan.Losses)
		}
	})
	t.Run("check off changes nothing", func(t *testing.T) {
		plan, err := PlanStrictRequest(newReq(&strictTrue, &strictTrue), SchemaTargetJSONSchema, StrictOptions{})
		if err != nil {
			t.Fatalf("PlanStrictRequest() error = %v", err)
		}
		if plan.Request == nil || len(plan.Losses) != 0 {
			t.Fatalf("plan = %+v, want a clean encode with the check off", plan.Request)
		}
	})
}

// Cycle analysis terminates on root recursion, mutual recursion, and a
// deep chain, and reports each cycle member once (spec/24 N-SC-21).
func TestSchemaRefCyclesTermination(t *testing.T) {
	root := `{"type":"object","properties":{"self":{"$ref":"#"}},"required":["self"],"additionalProperties":false}`
	if issues := hostedIssues(t, SchemaSite{Schema: []byte(root), Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic); len(issues) != 2 {
		t.Fatalf("root recursion: Issues = %+v, want the root and the property subschema", issues)
	}
	mutual := []byte(`{"$defs":{"a":{"type":"object","properties":{"b":{"$ref":"#/$defs/b"}},"required":["b"],"additionalProperties":false},"b":{"type":"object","properties":{"a":{"$ref":"#/$defs/a"}},"required":["a"],"additionalProperties":false}},"type":"object","properties":{"s":{"$ref":"#/$defs/a"}},"required":["s"],"additionalProperties":false}`)
	issues := hostedIssues(t, SchemaSite{Schema: mutual, Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic)
	if len(issues) != 4 {
		t.Fatalf("mutual recursion: Issues = %+v (%d), want 4 members", issues, len(issues))
	}
	chain := `{"$defs":{"n0":{"type":"object","properties":{"out":{"$ref":"#/$defs/n0"}},"required":["out"],"additionalProperties":false}},"type":"object","properties":{"s":{"$ref":"#/$defs/n0"}},"required":["s"],"additionalProperties":false}`
	if issues := hostedIssues(t, SchemaSite{Schema: []byte(chain), Source: SchemaDialectJSONSchema}, SchemaTargetJSONSchema, SchemaHostAnthropic); len(issues) != 2 {
		t.Fatalf("chain: Issues = %+v, want 2 members", issues)
	}
}
