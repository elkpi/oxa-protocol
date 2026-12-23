//! Strict schema planning tests, mirroring go/ir/schema_dialect_test.go.

use super::*;

fn site(schema: &str, source: &str) -> SchemaSite {
    SchemaSite {
        path: String::new(),
        schema: schema.to_string(),
        source: source.to_string(),
    }
}

fn plan_or_fail(site: &SchemaSite, target: &str) -> SchemaPlan {
    plan_schema(site, target).expect("plan_schema structural error")
}

fn plan_issues(site: &SchemaSite, target: &str) -> Vec<SchemaIssue> {
    let plan = plan_or_fail(site, target);
    assert!(
        plan.schema.is_empty(),
        "schema = {}, want a refusal",
        plan.schema
    );
    assert!(
        plan.host.is_empty(),
        "host = {}, want none on a refusal",
        plan.host
    );
    plan.issues
}

fn issue(pointer: &str, keyword: &str, detail: &str) -> SchemaIssue {
    SchemaIssue {
        pointer: pointer.to_string(),
        keyword: keyword.to_string(),
        detail: detail.to_string(),
    }
}

/// R1: a Gemini OpenAPI-subset type name is written in the JSON Schema
/// spelling at every depth (spec/24 §6).
#[test]
fn plan_schema_rewrites_gemini_type_case() {
    let source = r#"{"type":"OBJECT","properties":{"city":{"type":"STRING"},"tags":{"type":"ARRAY","items":{"type":"OBJECT"}}},"required":["city"]}"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_GEMINI_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    let want = r#"{"type":"object","properties":{"city":{"type":"string"},"tags":{"type":"array","items":{"type":"object"}}},"required":["city"]}"#;
    assert_eq!(plan.schema, want, "issues = {:?}", plan.issues);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
    assert_eq!(plan.host, SCHEMA_DIALECT_JSON_SCHEMA);
}

/// R2, R3, and R4 rewrite the rest of the Gemini dialect; scalar tokens keep
/// their spelling and the result is compact (spec/24 §6, N-SC-13).
#[test]
fn plan_schema_rewrites_gemini_dialect() {
    let source = r#"{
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
    }"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_GEMINI_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    let want = r#"{"type":"object","properties":{"city":{"type":"string","minLength":1},"days":{"type":["integer","null"]},"maybe":{"type":"boolean"},"units":{"type":"string","enum":["C","F"]},"hours":{"type":"array","items":{"type":"number"},"maxItems":24},"ratio":{"type":"number","minimum":0.50,"maximum":1.50}},"required":["city"]}"#;
    assert_eq!(plan.schema, want);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
}

/// nullable may precede type in document order; R2 still finds the type.
#[test]
fn plan_schema_rewrites_nullable_before_type() {
    let plan = plan_or_fail(
        &site(
            r#"{"nullable":true,"type":"STRING"}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(plan.schema, r#"{"type":["string","null"]}"#);
}

/// N-SC-13: a schema no rule changes is written exactly as it arrived.
#[test]
fn plan_schema_keeps_text_when_no_rule_applies() {
    let source = "{\n  \"type\": \"object\",\n  \"description\": \"already JSON Schema\"\n}";
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(plan.schema, source.trim());
    assert!(plan.issues.is_empty());
    assert_eq!(plan.host, SCHEMA_DIALECT_JSON_SCHEMA);
}

/// Table J does not repair an uppercase type: it is evidence of a Gemini
/// dialect schema that lost its annotation (N-SC-4).
#[test]
fn plan_schema_refuses_uppercase_type_from_json_schema_source() {
    let issues = plan_issues(
        &site(
            r#"{"type":"object","properties":{"q":{"type":"STRING"}}}"#,
            SCHEMA_DIALECT_JSON_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(
        issues,
        vec![issue("/properties/q/type", "type", &invalid_value("type"))]
    );
}

/// Gemini-only keywords and an unspecified type are refused, one loss each,
/// in pre-order document order (N-SC-11).
#[test]
fn plan_schema_refuses_unverifiable_gemini_keywords() {
    let source = r#"{"type":"OBJECT","properties":{"due":{"type":"STRING","propertyOrdering":["due"]},"note":{"type":"STRING","example":"x"},"size":{"type":"INTEGER","format":"int32"},"flag":{"type":"TYPE_UNSPECIFIED"},"odd":{"type":"STRING","x-vendor":1}},"example":{"a":1},"propertyOrdering":["due","note","size","flag","odd"]}"#;
    let issues = plan_issues(
        &site(source, SCHEMA_DIALECT_GEMINI_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    let want = vec![
        issue("/example", "example", &no_equivalent("example")),
        issue(
            "/propertyOrdering",
            "propertyOrdering",
            &no_equivalent("propertyOrdering"),
        ),
        issue(
            "/properties/due/propertyOrdering",
            "propertyOrdering",
            &no_equivalent("propertyOrdering"),
        ),
        issue(
            "/properties/note/example",
            "example",
            &no_equivalent("example"),
        ),
        issue(
            "/properties/size/format",
            "format",
            &no_equivalent("format"),
        ),
        issue("/properties/flag/type", "type", TYPE_UNSPECIFIED_DETAIL),
        issue(
            "/properties/odd/x-vendor",
            "x-vendor",
            &no_equivalent("x-vendor"),
        ),
    ];
    assert_eq!(issues, want);
    let loss = schema_loss("tools[1].input_schema", &issues[2]);
    assert_eq!(
        loss.path,
        "tools[1].input_schema/properties/due/propertyOrdering"
    );
    assert_eq!(loss.field, "propertyOrdering");
    assert_eq!(loss.reason, LossReason::UnsupportedSemantic);
    assert_eq!(loss.detail, no_equivalent("propertyOrdering"));
}

/// A member of properties that happens to be named like a keyword is a
/// property name, not a keyword.
#[test]
fn plan_schema_does_not_treat_property_names_as_keywords() {
    let source = r#"{"type":"OBJECT","properties":{"type":{"type":"STRING"},"propertyOrdering":{"type":"STRING"},"example":{"type":"STRING"}},"required":["type"]}"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_GEMINI_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    let want = r#"{"type":"object","properties":{"type":{"type":"string"},"propertyOrdering":{"type":"string"},"example":{"type":"string"}},"required":["type"]}"#;
    assert_eq!(plan.schema, want);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
}

#[test]
fn plan_schema_refuses_invalid_values() {
    let cases = [
        (
            "string length as fractional text",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"OBJECT","properties":{"a":{"type":"STRING","minLength":"1.5"}}}"#,
            issue(
                "/properties/a/minLength",
                "minLength",
                &invalid_value("minLength"),
            ),
        ),
        (
            "required not an array",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"OBJECT","required":"a"}"#,
            issue("/required", "required", &invalid_value("required")),
        ),
        (
            "items is an array",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"ARRAY","items":[{"type":"STRING"}]}"#,
            issue("/items", "items", &invalid_value("items")),
        ),
        (
            "boolean schema",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"ARRAY","items":true}"#,
            issue("/items", "items", &not_object("items")),
        ),
        (
            "nullable without a type",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"nullable":true}"#,
            issue("/nullable", "nullable", NULLABLE_DETAIL),
        ),
        (
            "nullable beside a type array",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":["STRING","NULL"],"nullable":true}"#,
            issue("/nullable", "nullable", NULLABLE_DETAIL),
        ),
        (
            "nullable not a boolean",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"STRING","nullable":"yes"}"#,
            issue("/nullable", "nullable", &invalid_value("nullable")),
        ),
        (
            "format without enum",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"STRING","format":"date"}"#,
            issue("/format", "format", &no_equivalent("format")),
        ),
        (
            "unknown type name",
            SCHEMA_DIALECT_GEMINI_SCHEMA,
            r#"{"type":"MONEY"}"#,
            issue("/type", "type", &invalid_value("type")),
        ),
        (
            "number bound as text",
            SCHEMA_DIALECT_JSON_SCHEMA,
            r#"{"type":"object","properties":{"a":{"type":"integer","maximum":"10"}}}"#,
            issue(
                "/properties/a/maximum",
                "maximum",
                &invalid_value("maximum"),
            ),
        ),
        (
            "OpenAPI nullable from a JSON Schema source",
            SCHEMA_DIALECT_JSON_SCHEMA,
            r#"{"type":"object","nullable":true}"#,
            issue("/nullable", "nullable", &no_equivalent("nullable")),
        ),
        (
            "negative count",
            SCHEMA_DIALECT_JSON_SCHEMA,
            r#"{"type":"array","minItems":-1}"#,
            issue("/minItems", "minItems", &invalid_value("minItems")),
        ),
        (
            "non-empty array member empty",
            SCHEMA_DIALECT_JSON_SCHEMA,
            r#"{"type":"object","properties":{"a":{"type":"string"}},"required":[]}"#,
            issue("/required", "required", &invalid_value("required")),
        ),
        (
            "nested property is a boolean",
            SCHEMA_DIALECT_JSON_SCHEMA,
            r#"{"type":"object","properties":{"a":false}}"#,
            issue("/properties/a", "properties", &not_object("properties")),
        ),
        (
            "oneOf element is a string",
            SCHEMA_DIALECT_JSON_SCHEMA,
            r#"{"oneOf":["string"]}"#,
            issue("/oneOf/0", "oneOf", &not_object("oneOf")),
        ),
    ];
    for (name, source, schema, want) in cases {
        let issues = plan_issues(&site(schema, source), SCHEMA_TARGET_JSON_SCHEMA);
        assert_eq!(issues, vec![want], "{name}");
    }
}

/// A property name is escaped for the loss pointer.
#[test]
fn plan_schema_escapes_property_names_in_pointers() {
    let issues = plan_issues(
        &site(
            r#"{"type":"STRING","properties":{"a/b~c":{"type":"STRING","example":1}}}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(
        issues,
        vec![issue(
            "/properties/a~1b~0c/example",
            "example",
            &no_equivalent("example")
        )]
    );
}

/// N-SC-12: malformed schemas are structural errors and never losses.
#[test]
fn plan_schema_structural_errors() {
    let deep = format!(
        "{}1{}",
        r#"{"a":"#.repeat(SCHEMA_MAX_DEPTH + 1),
        "}".repeat(SCHEMA_MAX_DEPTH + 1)
    );
    let cases = [
        ("not JSON", r#"{"type":"#.to_string()),
        ("root array", r#"[{"type":"object"}]"#.to_string()),
        ("root string", r#""object""#.to_string()),
        ("root boolean", "true".to_string()),
        ("empty", String::new()),
        (
            "repeated member",
            r#"{"type":"STRING","type":"STRING"}"#.to_string(),
        ),
        (
            "repeated nested member",
            r#"{"type":"OBJECT","properties":{"a":{"type":"STRING","type":"STRING"}}}"#.to_string(),
        ),
        ("trailing data", r#"{"type":"OBJECT"} x"#.to_string()),
        ("nesting beyond the limit", deep),
    ];
    for (name, schema) in &cases {
        for source in [SCHEMA_DIALECT_JSON_SCHEMA, SCHEMA_DIALECT_GEMINI_SCHEMA] {
            for target in [SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_TARGET_GEMINI] {
                let plan = plan_schema(&site(schema, source), target);
                assert!(plan.is_err(), "{name}/{source}/{target}: {plan:?}");
            }
        }
    }
    assert!(plan_schema(&site("{}", SCHEMA_DIALECT_JSON_SCHEMA), "unknown-target").is_err());

    // JSON nesting at the limit is still a schema; one more level is not
    // (the root is level 1 and each "properties" wrapper adds two).
    let nest = |wrappers: usize| {
        format!(
            r#"{}{{"type":"object"}}{}"#,
            r#"{"properties":{"a":"#.repeat(wrappers),
            "}}".repeat(wrappers)
        )
    };
    assert!(
        plan_schema(
            &site(&nest(63), SCHEMA_DIALECT_JSON_SCHEMA),
            SCHEMA_TARGET_JSON_SCHEMA
        )
        .is_ok()
    );
    assert!(
        plan_schema(
            &site(&nest(64), SCHEMA_DIALECT_JSON_SCHEMA),
            SCHEMA_TARGET_JSON_SCHEMA
        )
        .is_err()
    );
}

#[test]
fn plan_schema_accepts_json_schema_vocabulary() {
    let source = r##"{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"},"any":{"anyOf":[{"const":1},{"type":["string","null"]}]},"all":{"allOf":[{"type":"object"}]},"one":{"oneOf":[{"type":"string"},{"not":{"type":"number"}}]}},"if":{"type":"string"},"then":{"minLength":1},"else":{"multipleOf":0.5},"patternProperties":{"^a":{"type":"string"}},"additionalProperties":false,"dependentRequired":{"q":["any"]},"dependentSchemas":{"q":{"required":["any"]}},"propertyNames":{"minLength":1},"prefixItems":[{"type":"string"}],"contains":{"const":true},"minContains":0,"unevaluatedItems":{"type":"string"},"examples":[{"a":1}],"title":"t","$comment":"c","$schema":"https://json-schema.org/draft/2020-12/schema"}"##;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(plan.schema, source);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
}

/// N-SC-9: a schema that came from the Gemini host is written back to it
/// untouched, keywords the other hosts refuse included.
#[test]
fn plan_schema_keeps_gemini_source_on_its_host() {
    let source = r#"{"type":"OBJECT","propertyOrdering":["b","a"],"properties":{"b":{"type":"STRING"},"a":{"type":"STRING"}},"example":{"b":"x"}}"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_GEMINI_SCHEMA),
        SCHEMA_TARGET_GEMINI,
    );
    assert_eq!(plan.host, SCHEMA_DIALECT_GEMINI_SCHEMA);
    assert_eq!(plan.schema, source);
    assert!(plan.issues.is_empty());
}

/// A JSON Schema source stays verbatim on the Gemini JSON Schema host when
/// that host documents every keyword it uses.
#[test]
fn plan_schema_prefers_gemini_json_schema_host() {
    let source = r##"{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"},"n":{"type":"number","maximum":3},"list":{"type":"array","prefixItems":[{"type":"string"}],"minItems":1},"either":{"oneOf":[{"type":"string"},{"type":"number"}]},"opt":{"type":["string","null"]}},"additionalProperties":false,"required":["q"]}"##;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_GEMINI,
    );
    assert_eq!(plan.host, SCHEMA_DIALECT_GEMINI_JSON_SCHEMA);
    assert_eq!(plan.schema, source);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
}

/// A JSON Schema source outside that host's list falls back to the OpenAPI
/// host, where only the type spelling changes (R1, N-SC-9).
#[test]
fn plan_schema_falls_back_to_gemini_schema_host() {
    let source = r#"{"type":"object","properties":{"q":{"type":"string","minLength":1,"default":"x"},"n":{"type":"integer","minimum":0.50}},"minProperties":1,"required":["q"]}"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_GEMINI,
    );
    let want = r#"{"type":"OBJECT","properties":{"q":{"type":"STRING","minLength":1,"default":"x"},"n":{"type":"INTEGER","minimum":0.50}},"minProperties":1,"required":["q"]}"#;
    assert_eq!(plan.host, SCHEMA_DIALECT_GEMINI_SCHEMA);
    assert_eq!(plan.schema, want);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
}

/// An uppercase type in a json-schema source is never rewritten, but the
/// OpenAPI host documents that spelling, so the Gemini face carries the schema
/// to that host verbatim (N-SC-9). A json-schema target refuses it.
#[test]
fn plan_schema_gemini_target_keeps_uppercase_type_on_openapi_host() {
    let source = r#"{"type":"STRING"}"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_GEMINI,
    );
    assert_eq!(plan.host, SCHEMA_DIALECT_GEMINI_SCHEMA);
    assert_eq!(plan.schema, source);
    assert!(plan.issues.is_empty());
    // Any other spelling belongs to neither host.
    let issues = plan_issues(
        &site(r#"{"type":"String"}"#, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_GEMINI,
    );
    assert_eq!(issues, vec![issue("/type", "type", &invalid_value("type"))]);
}

#[test]
fn plan_schema_gemini_target_refusals() {
    let cases = [
        (
            "keyword in neither host",
            r#"{"type":"object","properties":{"q":{"const":"x","minLength":1}}}"#,
            vec![issue(
                "/properties/q/const",
                "const",
                &no_equivalent("const"),
            )],
        ),
        (
            "ref with a sibling is reported for the preferred host",
            r##"{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q","description":"x"}}}"##,
            vec![issue("/properties/q", "$ref", REF_SIBLING_DETAIL)],
        ),
        (
            "enum with an object",
            r#"{"type":"object","properties":{"q":{"enum":[{"x":1}]}}}"#,
            vec![issue("/properties/q/enum", "enum", &invalid_value("enum"))],
        ),
        (
            "defs below the root",
            r##"{"type":"object","properties":{"p":{"$defs":{"a":{"type":"string"}},"type":"object"}}}"##,
            vec![issue("/properties/p/$defs", "$defs", DEFS_ROOT_DETAIL)],
        ),
        (
            "keyword in neither host at the root",
            r##"{"$comment":"x","type":"object"}"##,
            vec![issue("/$comment", "$comment", &no_equivalent("$comment"))],
        ),
        (
            "invalid in both hosts",
            r#"{"type":"object","required":"q"}"#,
            vec![issue("/required", "required", &invalid_value("required"))],
        ),
    ];
    for (name, schema, want) in cases {
        let issues = plan_issues(
            &site(schema, SCHEMA_DIALECT_JSON_SCHEMA),
            SCHEMA_TARGET_GEMINI,
        );
        assert_eq!(issues, want, "{name}");
    }
}

#[test]
fn plan_schema_source_dialect_helpers() {
    let gemini_tool = Tool {
        input_schema_raw: None,
        tool_type: Some(ToolType::Function),
        name: "f".to_string(),
        description: None,
        input_schema: Some(serde_json::json!({})),
        strict: None,
        format: None,
        native: vec![NativeAnnotation {
            source: "google".to_string(),
            kind: "function_parameters".to_string(),
            value: "\"parameters\"".to_string(),
            omission: None,
            projection: None,
        }],
        source: None,
        definition: None,
    };
    assert_eq!(
        tool_schema_dialect(&gemini_tool),
        SCHEMA_DIALECT_GEMINI_SCHEMA
    );

    let mut json_schema_tool = gemini_tool.clone();
    json_schema_tool.native[0].value = "\"parametersJsonSchema\"".to_string();
    assert_eq!(
        tool_schema_dialect(&json_schema_tool),
        SCHEMA_DIALECT_JSON_SCHEMA
    );

    let mut bare = gemini_tool.clone();
    bare.native.clear();
    assert_eq!(tool_schema_dialect(&bare), SCHEMA_DIALECT_JSON_SCHEMA);

    let request = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "tools": [
                {"type": "custom", "name": "custom", "input_schema": {"type": "object"}},
                {"type": "function", "name": "bare"},
                {"type": "function", "name": "f", "input_schema": {},
                 "native": [{"source": "google", "kind": "function_parameters", "value": "\"parameters\""}]}
            ],
            "params": {"response_format": {"type": "json_schema", "schema": {"type": "OBJECT"}}},
            "native": [{"source": "google", "kind": "response_schema", "value": "\"responseSchema\""}]
        }"#,
    )
    .expect("request");
    let sites = request_schema_sites(&request).expect("sites");
    let want_paths = ["tools[2].input_schema", "params.response_format.schema"];
    assert_eq!(sites.len(), want_paths.len(), "sites = {sites:?}");
    for (found, want) in sites.iter().zip(want_paths) {
        assert_eq!(found.path, want);
        assert_eq!(found.source, SCHEMA_DIALECT_GEMINI_SCHEMA);
    }

    let json_format = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "params": {"response_format": {"type": "json_schema", "schema": {"type": "OBJECT"}}},
            "native": [{"source": "google", "kind": "response_json_schema", "value": "\"responseJsonSchema\""}]
        }"#,
    )
    .expect("request");
    assert_eq!(
        response_schema_dialect(&json_format),
        SCHEMA_DIALECT_JSON_SCHEMA
    );

    let plain = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "params": {"response_format": {"type": "json_object"}}
        }"#,
    )
    .expect("request");
    assert!(request_schema_sites(&plain).unwrap().is_empty());
}

#[test]
fn validate_schema_fallback_name_accepts_and_rejects() {
    for name in ["a", "Weather_Result-2", &"a".repeat(64)] {
        assert!(validate_schema_fallback_name(name).is_ok(), "{name}");
    }
    for name in ["", "a b", "a.b", "名字", &"a".repeat(65), "a/b"] {
        assert!(validate_schema_fallback_name(name).is_err(), "{name}");
    }
}

/// N-SC-13: rewriting copies every scalar token byte for byte, including
/// number spellings, string escapes, and member names written with escapes.
#[test]
fn plan_schema_preserves_scalar_tokens() {
    let source = r#"{"type":"OBJECT","properties":{"café":{"type":"STRING"},"big":{"type":"NUMBER","maximum":0.12345678901234567890123456789},"neg":{"type":"INTEGER","minimum":-0},"exp":{"type":"NUMBER","maximum":1e+09},"text":{"type":"STRING","description":"a \"quoted\" \n escape"},"type":{"type":"BOOLEAN"}},"required":["café"]}"#;
    let plan = plan_or_fail(
        &site(source, SCHEMA_DIALECT_GEMINI_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    let want = r#"{"type":"object","properties":{"café":{"type":"string"},"big":{"type":"number","maximum":0.12345678901234567890123456789},"neg":{"type":"integer","minimum":-0},"exp":{"type":"number","maximum":1e+09},"text":{"type":"string","description":"a \"quoted\" \n escape"},"type":{"type":"boolean"}},"required":["café"]}"#;
    assert_eq!(plan.schema, want);
    assert!(plan.issues.is_empty(), "issues = {:?}", plan.issues);
}

/// N-SC-16: an anonymous response format is refused unless a fallback name is
/// supplied, and the fallback never replaces a name the format already has.
#[test]
fn plan_strict_request_names_an_anonymous_format() {
    let request = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "params": {"response_format": {"type": "json_schema", "schema": {"type": "object"}}}
        }"#,
    )
    .expect("request");
    let options = StrictOptions {
        response_format_name_required: true,
        ..StrictOptions::default()
    };
    let plan = plan_strict_request(&request, SCHEMA_TARGET_JSON_SCHEMA, &options).expect("plan");
    assert!(
        plan.request.is_none(),
        "an anonymous format refuses the request"
    );
    assert_eq!(plan.losses.len(), 1);
    assert_eq!(plan.losses[0].path, "params.response_format");
    assert_eq!(plan.losses[0].field, "name");
    assert_eq!(plan.losses[0].detail, ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL);

    let named = StrictOptions {
        response_format_name_required: true,
        schema_fallback_name: "weather_result".to_string(),
        ..StrictOptions::default()
    };
    let plan = plan_strict_request(&request, SCHEMA_TARGET_JSON_SCHEMA, &named).expect("plan");
    let planned = plan.request.expect("a named format encodes");
    match planned.params.unwrap().response_format.unwrap() {
        ResponseFormat::JsonSchema { name, .. } => assert_eq!(name, "weather_result"),
        other => panic!("response format = {other:?}"),
    }

    // A name already on the format wins over the fallback.
    let owned = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "params": {"response_format": {"type": "json_schema", "name": "own_name", "schema": {"type": "object"}}}
        }"#,
    )
    .expect("request");
    let plan = plan_strict_request(&owned, SCHEMA_TARGET_JSON_SCHEMA, &named).expect("plan");
    match plan
        .request
        .unwrap()
        .params
        .unwrap()
        .response_format
        .unwrap()
    {
        ResponseFormat::JsonSchema { name, .. } => assert_eq!(name, "own_name"),
        other => panic!("response format = {other:?}"),
    }
    assert!(validate_schema_fallback_name("not valid").is_err());
    let bad = StrictOptions {
        schema_fallback_name: "not valid".to_string(),
        ..StrictOptions::default()
    };
    assert!(plan_strict_request(&request, SCHEMA_TARGET_JSON_SCHEMA, &bad).is_err());
}

/// N-SC-2: a refused request carries its refusals and nothing else, and a
/// rewrite leaves the caller's request untouched.
#[test]
fn plan_strict_request_rewrites_and_refuses() {
    let request = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "tools": [{"type": "function", "name": "plan",
                       "input_schema": {"type": "OBJECT", "properties": {"due": {"type": "STRING", "nullable": true}}},
                       "native": [{"source": "google", "kind": "function_parameters", "value": "\"parameters\""}]}]
        }"#,
    )
    .expect("request");
    let plan = plan_strict_request(
        &request,
        SCHEMA_TARGET_JSON_SCHEMA,
        &StrictOptions::default(),
    )
    .expect("plan");
    let planned = plan.request.clone().expect("the schema rewrites");
    let want: serde_json::Value = serde_json::from_str(
        r#"{"type":"object","properties":{"due":{"type":["string","null"]}}}"#,
    )
    .unwrap();
    assert_eq!(
        planned.tools.unwrap()[0].input_schema.as_ref().unwrap(),
        &want
    );
    // The caller's request is untouched.
    assert_eq!(
        request.tools.as_ref().unwrap()[0]
            .input_schema
            .as_ref()
            .unwrap()["type"],
        "OBJECT"
    );
    assert_eq!(plan.tool_host(0), SCHEMA_DIALECT_JSON_SCHEMA);

    let refused = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "tools": [{"type": "function", "name": "plan",
                       "input_schema": {"type": "OBJECT", "properties": {"due": {"type": "STRING"}}, "propertyOrdering": ["due"]},
                       "native": [{"source": "google", "kind": "function_parameters", "value": "\"parameters\""}]}]
        }"#,
    )
    .expect("request");
    let plan = plan_strict_request(
        &refused,
        SCHEMA_TARGET_JSON_SCHEMA,
        &StrictOptions::default(),
    )
    .expect("plan");
    assert!(plan.request.is_none());
    assert_eq!(plan.losses.len(), 1, "losses = {:?}", plan.losses);
    assert_eq!(
        plan.losses[0].path,
        "tools[0].input_schema/propertyOrdering"
    );
    assert_eq!(plan.losses[0].detail, no_equivalent("propertyOrdering"));
}

/// Removing nullable must not shift the index of a following subschema.
#[test]
fn plan_schema_rewrites_nested_type_after_nullable() {
    for schema in [
        r#"{"type":"OBJECT","nullable":true,"properties":{"a":{"type":"STRING"}}}"#,
        r#"{"type":"OBJECT","nullable":true,"properties":{"a":{"type":"STRING"}},"description":"d"}"#,
    ] {
        let plan = plan_or_fail(
            &site(schema, SCHEMA_DIALECT_GEMINI_SCHEMA),
            SCHEMA_TARGET_JSON_SCHEMA,
        );
        assert!(
            plan.schema.contains(r#""a":{"type":"string"}"#),
            "{schema} => {}",
            plan.schema
        );
        assert!(plan.issues.is_empty(), "{:?}", plan.issues);
    }
}

#[test]
fn plan_schema_rejects_numbers_that_are_not_positive_and_leading_zeros() {
    let zero = plan_issues(
        &site(
            r#"{"type":"NUMBER","multipleOf":0e1}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(zero[0].pointer, "/multipleOf");
    let leading = plan_issues(
        &site(
            r#"{"type":"ARRAY","minItems":"001"}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert_eq!(leading[0].pointer, "/minItems");
    let small = plan_or_fail(
        &site(
            r#"{"type":"NUMBER","multipleOf":1e-3}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert!(small.issues.is_empty(), "{:?}", small.issues);
    assert!(small.schema.contains("1e-3"));
}

#[test]
fn plan_strict_request_rejects_a_stale_schema_source_and_a_non_object() {
    let stale = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "params": {"response_format": {"type": "json_schema", "schema": {"type": "string", "title": "old"}}}
        }"#,
    )
    .expect("request");
    let mut stale = stale;
    if let Some(ResponseFormat::JsonSchema { schema, .. }) =
        stale.params.as_mut().unwrap().response_format.as_mut()
    {
        schema.insert("title".into(), serde_json::json!("edited"));
    }
    let error = plan_strict_request(&stale, SCHEMA_TARGET_JSON_SCHEMA, &StrictOptions::default())
        .expect_err("stale source");
    assert!(error.contains("no longer matches"), "{error}");

    let array = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "tools": [{"type": "function", "name": "f", "input_schema": []}]
        }"#,
    )
    .expect("request");
    let error = plan_strict_request(&array, SCHEMA_TARGET_JSON_SCHEMA, &StrictOptions::default())
        .expect_err("array schema");
    assert!(error.contains("JSON object"), "{error}");
}

/// N-SC-12: 128 levels pass. serde_json's recursion cap is one level tighter,
/// and must not be reported as invalid JSON.
#[test]
fn response_schema_source_uses_the_schema_depth_boundary() {
    fn nested(containers: usize) -> (serde_json::Map<String, serde_json::Value>, String) {
        let mut value = serde_json::Value::from(0);
        let mut raw = "0".to_string();
        for _ in 1..containers {
            value = serde_json::Value::Array(vec![value]);
            raw = format!("[{raw}]");
        }
        let mut schema = serde_json::Map::new();
        schema.insert("default".into(), value);
        (schema, format!(r#"{{"default":{raw}}}"#))
    }
    let base = crate::request_from_json(
        r#"{
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
            "params": {"response_format": {"type": "json_schema", "name": "named", "schema": {"type": "object"}}}
        }"#,
    )
    .expect("request");
    let options = StrictOptions {
        response_format_name_required: true,
        ..StrictOptions::default()
    };
    for containers in [127, 128] {
        let (schema, raw) = nested(containers);
        let mut request = base.clone();
        if let Some(ResponseFormat::JsonSchema {
            schema: stored,
            schema_raw,
            ..
        }) = request.params.as_mut().unwrap().response_format.as_mut()
        {
            *stored = schema;
            *schema_raw = Some(raw);
        }
        plan_strict_request(&request, SCHEMA_TARGET_JSON_SCHEMA, &options)
            .unwrap_or_else(|error| panic!("depth {containers}: {error}"));
    }
    let (schema, raw) = nested(129);
    let mut request = base;
    if let Some(ResponseFormat::JsonSchema {
        schema: stored,
        schema_raw,
        ..
    }) = request.params.as_mut().unwrap().response_format.as_mut()
    {
        *stored = schema;
        *schema_raw = Some(raw);
    }
    let error =
        plan_strict_request(&request, SCHEMA_TARGET_JSON_SCHEMA, &options).expect_err("129 levels");
    assert!(error.contains("nesting exceeds"), "{error}");
    assert!(!error.contains("not valid JSON"), "{error}");
}

// --- spec/24 §5a: host keyword subsets (N-SC-18..22) ---

fn hosted_issues(schema: &str, target: &str, host: &str) -> Vec<SchemaIssue> {
    let plan = plan_schema_hosted(&site(schema, SCHEMA_DIALECT_JSON_SCHEMA), target, host)
        .expect("plan_schema_hosted structural error");
    plan.issues
}

/// PlanSchema keeps its signature and matches the hosted variant with the
/// check off (five-language public API, spec/24 §11).
#[test]
fn plan_schema_hosted_openai_one_of() {
    let schema = r#"{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}"#;
    let issues = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_OPENAI_STRICT);
    assert_eq!(
        issues,
        vec![issue(
            "/properties/x/oneOf",
            "oneOf",
            r#"schema keyword "oneOf" is not supported by the target host"#,
        )],
        "issues = {:?}",
        issues
    );
    let off = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, "");
    assert!(off.is_empty(), "off: issues = {:?}", off);
    let base = plan_or_fail(
        &site(schema, SCHEMA_DIALECT_JSON_SCHEMA),
        SCHEMA_TARGET_JSON_SCHEMA,
    );
    assert!(base.issues.is_empty());
}

/// Table O structural rules and value domains, at the N-SC-22 positions
/// (spec/24 N-SC-19).
#[test]
fn plan_schema_hosted_openai_structure() {
    let cases: Vec<(&str, &str, SchemaIssue)> = vec![
        (
            "root array",
            r#"{"type":"array","items":{"type":"string"}}"#,
            issue("", "type", r#"the schema root must declare type "object""#),
        ),
        (
            "missing additionalProperties",
            r#"{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}"#,
            issue(
                "",
                "additionalProperties",
                r#"schema keyword "additionalProperties" must be set to false on objects"#,
            ),
        ),
        (
            "property not in required",
            r#"{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"],"additionalProperties":false}"#,
            issue(
                "/properties/b",
                "required",
                r#"every property of an object must be listed in "required""#,
            ),
        ),
        (
            "format outside the domain",
            r#"{"type":"object","properties":{"w":{"type":"string","format":"int64"}},"required":["w"],"additionalProperties":false}"#,
            issue(
                "/properties/w/format",
                "format",
                r#"schema keyword "format" has an invalid value"#,
            ),
        ),
        (
            "annotation outside the table",
            r#"{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false}"#,
            issue(
                "/properties/a/title",
                "title",
                r#"schema keyword "title" is not supported by the target host"#,
            ),
        ),
        (
            "vendor keyword outside both tables",
            r#"{"type":"object","properties":{"a":{"type":"string","x-vendor":1}},"required":["a"],"additionalProperties":false}"#,
            issue(
                "/properties/a/x-vendor",
                "x-vendor",
                &no_equivalent("x-vendor"),
            ),
        ),
        (
            "non-scalar enum",
            r#"{"type":"object","properties":{"e":{"enum":["a",{}]}},"required":["e"],"additionalProperties":false}"#,
            issue(
                "/properties/e/enum",
                "enum",
                r#"schema keyword "enum" has an invalid value"#,
            ),
        ),
        (
            "non-scalar const",
            r#"{"type":"object","properties":{"e":{"const":{}}},"required":["e"],"additionalProperties":false}"#,
            issue(
                "/properties/e/const",
                "const",
                r#"schema keyword "const" has an invalid value"#,
            ),
        ),
        (
            "external ref",
            r#"{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}"#,
            issue(
                "/properties/x/$ref",
                "$ref",
                r#"schema keyword "$ref" must be an internal reference"#,
            ),
        ),
    ];
    for (name, schema, want) in &cases {
        let issues = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_OPENAI_STRICT);
        assert_eq!(issues, vec![want.clone()], "{name}: issues = {:?}", issues);
    }
    let pass = hosted_issues(
        r##"{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"anyOf":[{"$ref":"#/$defs/node"},{"type":"null"}]}},"required":["value","next"],"additionalProperties":false}},"type":"object","properties":{"root":{"$ref":"#/$defs/node","description":"root"},"tags":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":5},"id":{"type":"string","format":"uuid","pattern":"^[a-f0-9-]+$"},"kind":{"const":"pii"}},"required":["root","tags","id","kind"],"additionalProperties":false}"##,
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_OPENAI_STRICT,
    );
    assert!(pass.is_empty(), "pass: issues = {:?}", pass);
}

/// Table A value domains and structural rules, at the N-SC-22 positions
/// (spec/24 N-SC-20).
#[test]
fn plan_schema_hosted_anthropic() {
    let cases: Vec<(&str, &str, SchemaIssue)> = vec![
        (
            "anyOf beside type",
            r#"{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}"#,
            issue(
                "/anyOf",
                "anyOf",
                r#"schema keyword "anyOf" cannot be combined with constraint keywords"#,
            ),
        ),
        (
            "anyOf beside ref",
            r##"{"type":"object","properties":{"x":{"anyOf":[{"type":"string"}],"$ref":"#/$defs/a"}},"required":["x"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}}"##,
            issue(
                "/properties/x/anyOf",
                "anyOf",
                r#"schema keyword "anyOf" cannot be combined with constraint keywords"#,
            ),
        ),
        (
            "allOf conflicting types",
            r#"{"type":"object","properties":{"u":{"allOf":[{"type":"string"},{"type":"number"}]}},"required":["u"],"additionalProperties":false}"#,
            issue(
                "/properties/u/allOf/1",
                "allOf",
                r#"schema keyword "allOf" cannot combine schemas with conflicting types"#,
            ),
        ),
        (
            "allOf member holding a ref",
            r##"{"type":"object","properties":{"u":{"allOf":[{"$ref":"#/definitions/x"},{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}]}},"required":["u"],"additionalProperties":false}"##,
            issue(
                "/properties/u/allOf/0/$ref",
                "$ref",
                r#"schema keyword "allOf" cannot contain a member that directly holds "$ref""#,
            ),
        ),
        (
            "minItems beyond one",
            r#"{"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["i"],"additionalProperties":false}"#,
            issue(
                "/properties/i/minItems",
                "minItems",
                r#"schema keyword "minItems" has an invalid value"#,
            ),
        ),
        (
            "numeric constraint",
            r#"{"type":"object","properties":{"n":{"type":"number","minimum":0}},"required":["n"],"additionalProperties":false}"#,
            issue(
                "/properties/n/minimum",
                "minimum",
                r#"schema keyword "minimum" is not supported by the target host"#,
            ),
        ),
        (
            "external ref",
            r#"{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}"#,
            issue(
                "/properties/x/$ref",
                "$ref",
                r#"schema keyword "$ref" must be an internal reference"#,
            ),
        ),
    ];
    for (name, schema, want) in &cases {
        let issues = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC);
        assert_eq!(issues, vec![want.clone()], "{name}: issues = {:?}", issues);
    }
    let pass = hosted_issues(
        r#"{"type":"object","properties":{"c":{"const":"pii","description":"marker"},"n":{"type":"string","default":"n/a","title":"N"},"r":{"type":"string","pattern":"^re:","format":"uri"},"i":{"type":"array","items":{"type":"string"},"minItems":0.0},"j":{"type":"array","items":{"type":"string"},"minItems":1.0},"k":{"type":"array","items":{"type":"string"},"minItems":-0}},"required":["c","n","r","i","j","k"],"additionalProperties":false}"#,
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_ANTHROPIC,
    );
    assert!(pass.is_empty(), "pass: issues = {:?}", pass);
}

#[test]
fn zero_or_one_uses_numeric_value() {
    for token in ["0", "1", "0.0", "1.0", "-0", "-0.0", "1.00"] {
        assert!(zero_or_one(token), "zero_or_one({token:?})");
    }
    for token in ["2", "-1", "01", "0e0", "1.5", "1e0"] {
        assert!(!zero_or_one(token), "zero_or_one({token:?})");
    }
}

/// Host checking runs only after §7 planning is clean and sees the rewritten
/// schema (spec/24 N-SC-18).
#[test]
fn plan_schema_hosted_two_pass() {
    let mixed = hosted_issues(
        r#"{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false,"x-vendor":1}"#,
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_OPENAI_STRICT,
    );
    assert_eq!(
        mixed,
        vec![issue("/x-vendor", "x-vendor", &no_equivalent("x-vendor"))],
        "mixed: issues = {:?}",
        mixed
    );
    let shape = hosted_issues(
        r#"{"type":"object","properties":{"w":{"type":"string","format":5}},"required":["w"],"additionalProperties":false}"#,
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_OPENAI_STRICT,
    );
    assert_eq!(
        shape,
        vec![issue(
            "/properties/w/format",
            "format",
            r#"schema keyword "format" has an invalid value"#
        )],
        "shape: issues = {:?}",
        shape
    );
    let rewritten = plan_schema_hosted(
        &site(
            r#"{"type":"OBJECT","properties":{"x":{"type":"ARRAY","items":{"type":"STRING"},"minItems":"2"}},"additionalProperties":false}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_ANTHROPIC,
    )
    .expect("plan")
    .issues;
    assert_eq!(
        rewritten,
        vec![issue(
            "/properties/x/minItems",
            "minItems",
            r#"schema keyword "minItems" has an invalid value"#
        )],
        "rewritten: issues = {:?}",
        rewritten
    );
    let nullable = plan_schema_hosted(
        &site(
            r#"{"type":"OBJECT","nullable":true,"properties":{"a":{"type":"STRING"}},"required":["a"],"additionalProperties":false}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_OPENAI_STRICT,
    )
    .expect("plan")
    .issues;
    assert_eq!(
        nullable,
        vec![issue(
            "",
            "type",
            r#"the schema root must declare type "object""#
        )],
        "nullable: issues = {:?}",
        nullable
    );
    let all_of = plan_schema_hosted(
        &site(
            r#"{"type":"OBJECT","properties":{"u":{"allOf":[{"type":"STRING","nullable":true},{"type":"NULL"}]}},"required":["u"],"additionalProperties":false}"#,
            SCHEMA_DIALECT_GEMINI_SCHEMA,
        ),
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_ANTHROPIC,
    )
    .expect("plan")
    .issues;
    assert!(all_of.is_empty(), "rewritten allOf issues = {:?}", all_of);
}

#[test]
fn plan_schema_hosted_cycle_and_rule5_order() {
    let cycle = hosted_issues(
        r##"{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"},"z":{"type":"string","minLength":1}},"required":["start","z"],"additionalProperties":false}"##,
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_ANTHROPIC,
    );
    assert_eq!(
        cycle,
        vec![
            issue(
                "/$defs/node",
                "$ref",
                "recursive schemas are not supported by the target host"
            ),
            issue(
                "/$defs/node/properties/next",
                "$ref",
                "recursive schemas are not supported by the target host"
            ),
            issue(
                "/properties/z/minLength",
                "minLength",
                r#"schema keyword "minLength" is not supported by the target host"#
            ),
        ],
        "cycle issues = {:?}",
        cycle
    );
    let nested = hosted_issues(
        r##"{"type":"object","properties":{"u":{"allOf":[{"allOf":[{"type":"string"}],"$ref":"#/$defs/a"},{"type":"string"}]}},"required":["u"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}}"##,
        SCHEMA_TARGET_JSON_SCHEMA,
        SCHEMA_HOST_ANTHROPIC,
    );
    assert_eq!(
        nested,
        vec![
            issue(
                "/properties/u/allOf/0/allOf",
                "allOf",
                r#"schema keyword "allOf" cannot contain a member that directly holds "allOf""#
            ),
            issue(
                "/properties/u/allOf/0/$ref",
                "$ref",
                r#"schema keyword "allOf" cannot contain a member that directly holds "$ref""#
            ),
        ],
        "nested issues = {:?}",
        nested
    );
}

/// Table A refuses every subschema on a reference cycle, in pre-order
/// document order (spec/24 N-SC-20 rule 2, N-SC-21, N-SC-22).
#[test]
fn plan_schema_anthropic_cycles() {
    let schema = r##"{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false}"##;
    let issues = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC);
    assert_eq!(
        issues,
        vec![
            issue(
                "/$defs/node",
                "$ref",
                "recursive schemas are not supported by the target host"
            ),
            issue(
                "/$defs/node/properties/next",
                "$ref",
                "recursive schemas are not supported by the target host"
            ),
        ],
        "issues = {:?}",
        issues
    );
    let off = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, "");
    assert!(off.is_empty(), "off: issues = {:?}", off);
}

/// Table GJ (the default Gemini path, no option) refuses a cycle entered
/// through required properties and accepts one entered only through
/// non-required properties (spec/24 Table GJ fourth rule, N-SC-21).
#[test]
fn plan_schema_gj_cyclic_refs() {
    let required = plan_issues(
        &site(
            r##"{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}"##,
            SCHEMA_DIALECT_JSON_SCHEMA,
        ),
        SCHEMA_TARGET_GEMINI,
    );
    assert_eq!(
        required,
        vec![
            issue(
                "/$defs/node",
                "$ref",
                "cyclic references are only supported in non-required properties"
            ),
            issue(
                "/$defs/node/properties/next",
                "$ref",
                "cyclic references are only supported in non-required properties"
            ),
        ],
        "issues = {:?}",
        required
    );
    let optional = plan_or_fail(
        &site(
            r##"{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"$ref":"#/$defs/node"}},"required":["value"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}"##,
            SCHEMA_DIALECT_JSON_SCHEMA,
        ),
        SCHEMA_TARGET_GEMINI,
    );
    assert_eq!(optional.host, SCHEMA_DIALECT_GEMINI_JSON_SCHEMA);
    assert!(optional.issues.is_empty(), "issues = {:?}", optional.issues);
}

/// The host check is gated by the site strict flag; the Anthropic profile
/// checks the response format unconditionally (spec/24 N-SC-18).
#[test]
fn plan_strict_request_host_gate() {
    let one_of = r#"{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}"#;
    let format_schema = r#"{"type":"object","properties":{"y":{"oneOf":[{"type":"string"}]}},"required":["y"],"additionalProperties":false}"#;
    let request = |tool_strict: &str, format_strict: &str| -> Request {
        let tool_member = if tool_strict.is_empty() {
            String::new()
        } else {
            format!(r#""strict":{tool_strict},"#)
        };
        let format_member = if format_strict.is_empty() {
            String::new()
        } else {
            format!(r#""strict":{format_strict},"#)
        };
        let json = format!(
            r#"{{"model":"m","messages":[],"tools":[{{"name":"gated",{tool_member}"input_schema":{one_of}}}],"params":{{"response_format":{{"type":"json_schema","name":"answer",{format_member}"schema":{format_schema}}}}}}}"#
        );
        serde_json::from_str::<Request>(&json).expect("request json")
    };
    let want = schema_loss(
        "params.response_format.schema",
        &issue(
            "/properties/y/oneOf",
            "oneOf",
            r#"schema keyword "oneOf" is not supported by the target host"#,
        ),
    );
    let options = StrictOptions {
        host_schema: SCHEMA_HOST_OPENAI_STRICT.to_string(),
        ..StrictOptions::default()
    };
    let plan = plan_strict_request(
        &request("true", "true"),
        SCHEMA_TARGET_JSON_SCHEMA,
        &options,
    )
    .expect("plan_strict_request error");
    assert!(plan.request.is_none(), "want a refusal");
    assert_eq!(plan.losses.len(), 2, "losses = {:?}", plan.losses);
    let plan = plan_strict_request(&request("", "true"), SCHEMA_TARGET_JSON_SCHEMA, &options)
        .expect("plan_strict_request error");
    assert!(plan.request.is_none(), "want a refusal");
    assert_eq!(
        plan.losses,
        vec![want.clone()],
        "losses = {:?}",
        plan.losses
    );
    let plan = plan_strict_request(&request("", ""), SCHEMA_TARGET_JSON_SCHEMA, &options)
        .expect("plan_strict_request error");
    assert!(plan.request.is_some(), "want a clean encode");
    assert!(plan.losses.is_empty());
    let anthropic_options = StrictOptions {
        host_schema: SCHEMA_HOST_ANTHROPIC.to_string(),
        ..StrictOptions::default()
    };
    let plan = plan_strict_request(
        &request("", ""),
        SCHEMA_TARGET_JSON_SCHEMA,
        &anthropic_options,
    )
    .expect("plan_strict_request error");
    assert!(plan.request.is_none(), "want a refusal");
    assert_eq!(plan.losses, vec![want], "losses = {:?}", plan.losses);
    let off = plan_strict_request(
        &request("true", "true"),
        SCHEMA_TARGET_JSON_SCHEMA,
        &StrictOptions::default(),
    )
    .expect("plan_strict_request error");
    assert!(
        off.request.is_some(),
        "want a clean encode with the check off"
    );
    assert!(off.losses.is_empty());
}

/// Cycle analysis terminates on root recursion, mutual recursion, and a
/// deep chain, and reports each cycle member once (spec/24 N-SC-21).
#[test]
fn schema_ref_cycles_termination() {
    let root = r##"{"type":"object","properties":{"self":{"$ref":"#"}},"required":["self"],"additionalProperties":false}"##;
    let issues = hosted_issues(root, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC);
    assert_eq!(issues.len(), 2, "root recursion: issues = {:?}", issues);
    let mutual = r##"{"$defs":{"a":{"type":"object","properties":{"b":{"$ref":"#/$defs/b"}},"required":["b"],"additionalProperties":false},"b":{"type":"object","properties":{"a":{"$ref":"#/$defs/a"}},"required":["a"],"additionalProperties":false}},"type":"object","properties":{"s":{"$ref":"#/$defs/a"}},"required":["s"],"additionalProperties":false}"##;
    let issues = hosted_issues(mutual, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC);
    assert_eq!(issues.len(), 4, "mutual recursion: issues = {:?}", issues);
    let chain = r##"{"$defs":{"n0":{"type":"object","properties":{"out":{"$ref":"#/$defs/n0"}},"required":["out"],"additionalProperties":false}},"type":"object","properties":{"s":{"$ref":"#/$defs/n0"}},"required":["s"],"additionalProperties":false}"##;
    let issues = hosted_issues(chain, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC);
    assert_eq!(issues.len(), 2, "chain: issues = {:?}", issues);
}
