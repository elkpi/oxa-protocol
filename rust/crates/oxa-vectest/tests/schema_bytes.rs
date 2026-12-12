//! Byte-level checks on the strict JSON entries: schema source bytes survive
//! the wire (N-SC-13) where the structural vector comparison cannot see them.

use oxa_anthropic as anthropic;
use oxa_chatcompletions as chatcompletions;
use oxa_gemini as gemini;
use oxa_responses as responses;

fn gemini_request() -> oxa_ir::Request {
    gemini::decode_request_json(
        r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parameters":{ "type":"NUMBER", "title":"test", "maximum":1E+2, "minimum":-0 }}]}],"generationConfig":{"responseMimeType":"application/json","responseSchema":{ "type":"NUMBER", "title":"test", "maximum":1E+2, "minimum":-0 }}}"#,
        &gemini::Config::default(),
    )
    .expect("decode")
    .0
}

#[test]
fn json_strict_entries_keep_schema_source_bytes() {
    let request = gemini_request();
    let (text, losses) = chatcompletions::encode_request_json_strict_schema(
        &request,
        &chatcompletions::Config::default(),
        "named",
    )
    .expect("chatcompletions strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""parameters":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    assert!(
        text.contains(r#""schema":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#),
        "{text}"
    );
    assert!(losses.is_empty(), "{losses:?}");

    let (text, losses) = responses::encode_request_json_strict_schema(
        &request,
        &responses::Config::default(),
        "named",
    )
    .expect("responses strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""parameters":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    assert!(
        text.contains(r#""schema":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#),
        "{text}"
    );
    assert!(losses.is_empty(), "{losses:?}");

    let (text, losses) = gemini::interactions::encode_request_json_strict_schema(
        &request,
        &gemini::Config::default(),
    )
    .expect("interactions strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""parameters":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    // Interactions reports one known loss for the response_schema annotation
    // itself; no schema loss may join it.
    assert!(
        losses
            .iter()
            .all(|l| l.path == "native[0]" && l.field == "response_schema"),
        "{losses:?}"
    );

    let (text, losses) =
        anthropic::encode_request_json_strict_schema(&request, &anthropic::Config::default(), "")
            .expect("anthropic strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""input_schema":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    // The google-native source and the missing max_tokens report their own
    // known losses; no schema loss may join them.
    assert!(
        losses.iter().all(|l| !l.path.contains("schema")),
        "{losses:?}"
    );
}

/// A Chat Completions decode keeps each function tool's schema source, so the
/// same face's strict JSON entry writes it back verbatim (N-SC-13).
#[test]
fn chat_decode_keeps_tool_schema_source() {
    let input = r#"{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f","parameters":{ "type":"object", "title":"A", "maximum":1E+2 }}}]}"#;
    let request = chatcompletions::decode_request_json(input, &chatcompletions::Config::default())
        .expect("decode")
        .0;
    let text = chatcompletions::encode_request_json_strict_schema(
        &request,
        &chatcompletions::Config::default(),
        "",
    )
    .expect("encode")
    .0
    .expect("document");
    assert!(
        text.contains(r#"{ "type":"object", "title":"A", "maximum":1E+2 }"#),
        "{text}"
    );
}

#[test]
fn duplicate_tool_source_keys_are_structural_errors() {
    let mut request = gemini_request();
    request.tools.as_mut().unwrap()[0].input_schema_raw = Some(
        r#"{"type":"NUMBER","title":"old","title":"test","maximum":1E+2,"minimum":-0}"#.into(),
    );
    let error = chatcompletions::encode_request_strict_schema(
        &request,
        &chatcompletions::Config::default(),
        "",
    )
    .expect_err("duplicate member");
    assert!(error.to_string().contains("repeats member name"), "{error}");
}

fn function_tool(name: &str, raw: &str) -> oxa_ir::Tool {
    oxa_ir::Tool {
        tool_type: Some(oxa_ir::ToolType::Function),
        name: name.into(),
        description: None,
        input_schema: Some(serde_json::from_str(raw).expect("schema")),
        input_schema_raw: Some(raw.into()),
        strict: None,
        format: None,
        native: Vec::new(),
        source: None,
        definition: None,
    }
}

fn dropped_native() -> oxa_ir::Tool {
    oxa_ir::Tool {
        tool_type: Some(oxa_ir::ToolType::Native),
        name: "dropped".into(),
        description: None,
        input_schema: None,
        input_schema_raw: None,
        strict: None,
        format: None,
        native: Vec::new(),
        source: Some("openai".into()),
        definition: Some("{}".into()),
    }
}

/// A dropped tool ahead of two functions once shifted the IR index. Each raw
/// schema must follow the tool it belongs to, by name.
#[test]
fn tool_source_follows_its_own_tool() {
    let a = r#"{ "type":"object", "title":"A" }"#;
    let b = r#"{ "type":"object", "title":"B" }"#;
    let mut request = gemini_request();
    request.tools = Some(vec![
        dropped_native(),
        function_tool("a", a),
        function_tool("b", b),
    ]);
    let cc = chatcompletions::Config::default();
    let rc = responses::Config::default();
    let ac = anthropic::Config::default();
    let gc = gemini::Config::default();
    let mut outputs = vec![
        chatcompletions::encode_request_json_strict_schema(&request, &cc, "named")
            .expect("chat")
            .0
            .expect("chat doc"),
        responses::encode_request_json_strict_schema(&request, &rc, "named")
            .expect("responses")
            .0
            .expect("responses doc"),
        anthropic::encode_request_json_strict_schema(&request, &ac, "named")
            .expect("anthropic")
            .0
            .expect("anthropic doc"),
        gemini::encode_request_json_strict_schema(&request, &gc, "")
            .expect("gemini")
            .0
            .expect("gemini doc"),
        gemini::interactions::encode_request_json_strict_schema(&request, &gc)
            .expect("interactions")
            .0
            .expect("interactions doc"),
    ];
    for text in outputs.drain(..) {
        let at = text.find(a).unwrap_or_else(|| panic!("missing A: {text}"));
        let bt = text.find(b).unwrap_or_else(|| panic!("missing B: {text}"));
        assert!(at < bt, "A must precede B: {text}");
        assert!(!text.contains("\"dropped\""), "{text}");
    }
}

/// A malformed retained tool source is a structural error while planning.
#[test]
fn malformed_tool_source_is_a_structural_error() {
    let mut request = gemini_request();
    request.tools.as_mut().unwrap()[0].native.clear();
    request.tools.as_mut().unwrap()[0].input_schema = Some(serde_json::json!({"type":"number"}));
    request.tools.as_mut().unwrap()[0].input_schema_raw = Some("{".into());
    let error = chatcompletions::encode_request_strict_schema(
        &request,
        &chatcompletions::Config::default(),
        "",
    )
    .expect_err("malformed source");
    assert!(error.to_string().contains("not valid JSON"), "{error}");
}

/// A 128-level response schema survives every strict JSON entry, including a
/// non-canonical leaf token (1E+2), which the source text preserves verbatim.
/// A three-level container rebuilds every level: the inner namespaces must
/// survive encode (N-R-15), and the source schema lands on its own tool.
#[test]
fn responses_strict_rebuilds_three_level_containers() {
    let schema = r#"{ "type":"object", "title":"deep" }"#;
    let wire = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"namespace","name":"outer","tools":[{{"type":"toolbox","name":"mid","tools":[{{"type":"namespace","name":"inner","tools":[{{"type":"function","name":"f","parameters":{schema}}}]}}]}}]}}]}}"#
    );
    let (request, _) = oxa_responses::decode_request_json(&wire, &Default::default()).unwrap();
    let (wire, losses) =
        oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let wire = wire.expect("document");
    for level in ["outer", "mid", "inner"] {
        assert!(
            wire.contains(&format!("\"{level}\"")),
            "missing {level}: {wire}"
        );
    }
    assert!(wire.contains(schema), "{wire}");
    assert!(losses.is_empty(), "{losses:?}");
}

/// A namespace mixing a direct function with a nested container keeps the
/// released shape: the first child's container path decides the group, so the
/// two orders do not render the same tree. The strict entry still writes each
/// source onto its own tool.
#[test]
fn responses_strict_keeps_mixed_container_children_in_order() {
    let direct = r#"{ "type":"object", "title":"D" }"#;
    let deep = r#"{ "type":"object", "title":"N" }"#;
    let child = |one: &str, two: &str| {
        format!(
            r#"{{"model":"m","input":"hi","tools":[{{"type":"namespace","name":"outer","tools":[{one},{two}]}}]}}"#
        )
    };
    let direct_tool = format!(r#"{{"type":"function","name":"direct","parameters":{direct}}}"#);
    let nested_tool = format!(
        r#"{{"type":"toolbox","name":"inner","tools":[{{"type":"function","name":"deep","parameters":{deep}}}]}}"#
    );
    let cfg = oxa_responses::Config::default();
    let (direct_first, _) =
        oxa_responses::decode_request_json(&child(&direct_tool, &nested_tool), &cfg).unwrap();
    let (wire, _) = oxa_responses::encode_request(&direct_first, &cfg).unwrap();
    let text = serde_json::to_string(&wire).unwrap();
    assert!(
        text.contains(r#""name":"direct""#) && text.contains(r#""name":"deep""#),
        "{text}"
    );
    assert!(!text.contains(r#""name":"inner""#), "{text}");
    let (nested_first, _) =
        oxa_responses::decode_request_json(&child(&nested_tool, &direct_tool), &cfg).unwrap();
    let (wire, _) = oxa_responses::encode_request(&nested_first, &cfg).unwrap();
    let text = serde_json::to_string(&wire).unwrap();
    assert!(
        text.contains(r#""name":"inner""#) && text.contains(r#""name":"deep""#),
        "{text}"
    );
    assert!(!text.contains(r#""name":"direct""#), "{text}");
    // The strict entry binds each source to its own tool in both orders.
    for (one, two) in [
        (direct_tool.as_str(), nested_tool.as_str()),
        (nested_tool.as_str(), direct_tool.as_str()),
    ] {
        let (request, _) = oxa_responses::decode_request_json(&child(one, two), &cfg).unwrap();
        let (wire, losses) =
            oxa_responses::encode_request_json_strict_schema(&request, &cfg, "").expect("encode");
        let wire = wire.expect("document");
        let at = wire
            .find(direct)
            .unwrap_or_else(|| panic!("missing direct source: {wire}"));
        let bt = wire
            .find(deep)
            .unwrap_or_else(|| panic!("missing deep source: {wire}"));
        let direct_position = wire.find(r#""name":"direct""#).unwrap();
        let deep_position = wire.find(r#""name":"deep""#).unwrap();
        assert_eq!(
            direct_position < deep_position,
            at < bt,
            "sources must follow tool order: {wire}"
        );
        assert!(losses.is_empty(), "{losses:?}");
    }
}

/// Two sibling containers that share a name are one container on the released
/// encoder. The strict entry still writes each tool schema onto its own tool.
#[test]
fn responses_strict_keeps_sources_when_same_name_containers_merge() {
    let namespace = r#"{"type":"namespace","name":"n","description":"namespace description","tools":[{"type":"function","name":"a","parameters":{ "type":"object", "title":"A" }}]}"#;
    let toolbox = r#"{"type":"toolbox","name":"n","description":"toolbox description","tools":[{"type":"function","name":"b","parameters":{ "type":"object", "title":"B" }}]}"#;
    for (first, second) in [(namespace, toolbox), (toolbox, namespace)] {
        let wire = format!(
            r#"{{"model":"m","input":"hi","tools":[{{"type":"namespace","name":"outer","tools":[{first},{second}]}}]}}"#
        );
        let (request, losses) =
            oxa_responses::decode_request_json(&wire, &Default::default()).unwrap();
        assert!(losses.is_empty(), "{losses:?}");
        let (encoded, _) = oxa_responses::encode_request(&request, &Default::default()).unwrap();
        let text = serde_json::to_string(&encoded).unwrap();
        assert_eq!(text.matches(r#""name":"n""#).count(), 1, "{text}");
        let (wire, losses) =
            oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
                .expect("encode");
        let wire = wire.expect("document");
        assert!(wire.contains("namespace description"), "{wire}");
        assert!(wire.contains("toolbox description"), "{wire}");
        assert!(
            wire.contains(r#"{ "type":"object", "title":"A" }"#),
            "{wire}"
        );
        assert!(
            wire.contains(r#"{ "type":"object", "title":"B" }"#),
            "{wire}"
        );
        assert_eq!(wire.matches(r#""name":"n""#).count(), 2, "{wire}");
        assert!(losses.is_empty(), "{losses:?}");
    }
}

/// The public span helper rejects a boundary inside a multi-byte character
/// instead of panicking.
#[test]
fn span_splice_rejects_a_non_character_boundary() {
    let text = r#"{"a":"é"}"#.to_string();
    let inside = text.find('é').unwrap() + 1;
    let error = oxa_ir::splice_schema_spans_at(text, &[(inside, inside + 1, "{}".into())])
        .expect_err("must reject a mid-character span");
    assert!(error.to_string().contains("character boundary"), "{error}");
}

/// The batch splice helper validates the source it writes: a stale,
/// truncated, or repeated-member source is a structural error (N-SC-12,
/// N-SC-13), never silently written.
#[test]
fn batch_splice_validates_the_source_it_writes() {
    let wire = r#"{"tools":[{"name":"f","parameters":{"type":"object"}}]}"#;
    let schema = serde_json::json!({"type":"object"});
    let name_steps = [oxa_ir::WirePath::key("name")];
    let schema_steps = [oxa_ir::WirePath::key("parameters")];
    for (raw, expected) in [
        (r#"{"type":"string"}"#, "does not match"),
        ("{", "not valid JSON"),
        (
            r#"{"type":"object","type":"object"}"#,
            "repeats member name",
        ),
    ] {
        let result = oxa_ir::splice_named_tool_schemas(
            wire.into(),
            &name_steps,
            &[oxa_ir::ToolSchemaSplice {
                name: "f",
                schema: &schema,
                raw: Some(raw),
                schema_steps: &schema_steps,
            }],
        );
        let error = result.expect_err("invalid source must be refused");
        assert!(error.contains(expected), "{raw:?}: {error}");
    }
    let kept = oxa_ir::splice_named_tool_schemas(
        wire.into(),
        &name_steps,
        &[oxa_ir::ToolSchemaSplice {
            name: "f",
            schema: &schema,
            raw: Some(r#"{ "type":"object" }"#),
            schema_steps: &schema_steps,
        }],
    )
    .expect("a verified source is written");
    assert!(kept.contains(r#"{ "type":"object" }"#), "{kept}");
}

/// With no retained source the batch helper returns the text untouched and
/// never reads the wire, so a request that carries no schema source avoids the
/// `tools` walk entirely — even a malformed `tools` value passes through.
#[test]
fn batch_splice_without_sources_returns_text_unread() {
    let schema = serde_json::json!({"type":"object"});
    let name_steps = [oxa_ir::WirePath::key("name")];
    let schema_steps = [oxa_ir::WirePath::key("parameters")];
    let splices = [oxa_ir::ToolSchemaSplice {
        name: "f",
        schema: &schema,
        raw: None,
        schema_steps: &schema_steps,
    }];
    for wire in [
        r#"{"tools":[{"name":"f","parameters":{"type":"object"}}]}"#,
        r#"{"model":"m"}"#,
        r#"{"tools":null}"#,
    ] {
        let out = oxa_ir::splice_named_tool_schemas(wire.into(), &name_steps, &splices)
            .expect("no source means nothing to validate");
        assert_eq!(out, wire, "text must pass through untouched");
    }
    let empty = oxa_ir::splice_named_tool_schemas(r#"{"tools":null}"#.into(), &name_steps, &[])
        .expect("empty plan");
    assert_eq!(empty, r#"{"tools":null}"#);
}

#[test]
fn deep_response_schema_survives_every_json_entry() {
    let mut raw = "1E+2".to_string();
    // The in-memory leaf must be the same number the source text names, in its
    // parsed (normalized) form; the exact source/value comparison rejects a
    // fixture whose tokens disagree.
    let mut value: serde_json::Value = serde_json::from_str("1E+2").unwrap();
    for _ in 1..128 {
        raw = format!("[{raw}]");
        value = serde_json::Value::Array(vec![value]);
    }
    let mut request = gemini_request();
    request
        .params
        .get_or_insert_with(Default::default)
        .response_format = Some(oxa_ir::ResponseFormat::JsonSchema {
        name: "named".into(),
        schema: serde_json::Map::from_iter([
            ("type".to_string(), serde_json::json!("NUMBER")),
            ("default".to_string(), value),
        ]),
        schema_raw: Some(format!(r#"{{"type":"NUMBER","default":{raw}}}"#)),
        description: None,
        strict: None,
    });
    let cc = chatcompletions::Config::default();
    let rc = responses::Config::default();
    let ac = anthropic::Config::default();
    for text in [
        chatcompletions::encode_request_json_strict_schema(&request, &cc, "")
            .expect("chat")
            .0
            .expect("chat doc"),
        responses::encode_request_json_strict_schema(&request, &rc, "")
            .expect("responses")
            .0
            .expect("responses doc"),
        anthropic::encode_request_json_strict_schema(&request, &ac, "")
            .expect("anthropic")
            .0
            .expect("anthropic doc"),
    ] {
        assert!(text.contains(r#""type":"number""#), "{text}");
        assert!(text.contains("1E+2"), "leaf token lost: {text}");
    }
}
