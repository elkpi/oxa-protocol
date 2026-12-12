use oxa_anthropic as anthropic;
use oxa_chatcompletions as chatcompletions;
use oxa_gemini as gemini;
use oxa_ir::ResponseFormat;
use serde_json::{Value, json};

#[test]
fn interactions_encodes_128_level_response_schema() {
    let mut request = oxa_gemini::decode_request_json(
        r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}]}"#,
        &Default::default(),
    )
    .unwrap()
    .0;
    let mut value = Value::from(0);
    let mut raw = "0".to_string();
    for _ in 1..128 {
        value = Value::Array(vec![value]);
        raw = format!("[{raw}]");
    }
    let schema_raw = format!(r#"{{"type":"object","default":{raw}}}"#);
    request
        .params
        .get_or_insert_with(Default::default)
        .response_format = Some(ResponseFormat::JsonSchema {
        name: String::new(),
        description: None,
        strict: None,
        schema: serde_json::Map::from_iter([
            ("type".into(), json!("object")),
            ("default".into(), value),
        ]),
        schema_raw: Some(schema_raw.clone()),
    });
    let (wire, _) =
        oxa_gemini::interactions::encode_request_json_strict_schema(&request, &Default::default())
            .expect("128 levels must encode");
    assert!(wire.unwrap().contains(&schema_raw));
}

#[test]
fn responses_preserves_function_tool_source() {
    let schema = r#"{ "type":"object", "title":"test", "maximum":1E+2 }"#;
    let wire = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"function","name":"f","parameters":{schema}}}]}}"#
    );
    let (request, _) = oxa_responses::decode_request_json(&wire, &Default::default()).unwrap();
    let (wire, _) =
        oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
            .unwrap();
    assert!(wire.unwrap().contains(schema));
}

#[test]
fn responses_preserves_namespaced_tool_source() {
    let schema = r#"{ "type":"object", "title":"nested", "maximum":1E+2 }"#;
    let wire = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"namespace","name":"ns","tools":[{{"type":"function","name":"f","parameters":{schema}}}]}}]}}"#
    );
    let (request, _) = oxa_responses::decode_request_json(&wire, &Default::default()).unwrap();
    assert_eq!(
        request.tools.as_ref().unwrap()[0]
            .input_schema_raw
            .as_deref(),
        Some(schema)
    );
    let (wire, _) =
        oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
            .unwrap();
    assert!(wire.unwrap().contains(schema));
}

#[test]
fn anthropic_decode_keeps_duplicate_names_in_order() {
    let wire = r#"{"model":"m","max_tokens":42,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f","input_schema":{"type":"object","title":"first"}},{"name":"f","input_schema":{"type":"object","title":"second"}}]}"#;
    let (request, _) = oxa_anthropic::decode_request_json(wire, &Default::default()).unwrap();
    let tools = request.tools.unwrap();
    assert_eq!(
        tools[0].input_schema_raw.as_deref(),
        Some(r#"{"type":"object","title":"first"}"#)
    );
    assert_eq!(
        tools[1].input_schema_raw.as_deref(),
        Some(r#"{"type":"object","title":"second"}"#)
    );
}

/// Two tools may share one name. Each schema source must land on its own
/// wire slot, in decode order.
#[test]
fn anthropic_strict_binds_same_name_schemas_in_order() {
    let wire = r#"{"model":"m","max_tokens":42,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f","input_schema":{ "type":"object","title":"first" }},{"name":"f","input_schema":{ "type":"object","title":"second" }}]}"#;
    let (request, _) = oxa_anthropic::decode_request_json(wire, &Default::default()).unwrap();
    let (wire, losses) =
        oxa_anthropic::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let wire = wire.expect("document");
    let first = wire
        .find(r#"{ "type":"object","title":"first" }"#)
        .expect("first source");
    let second = wire
        .find(r#"{ "type":"object","title":"second" }"#)
        .expect("second source");
    assert!(first < second, "{wire}");
    assert!(!wire[second..].contains(r#""title":"first""#), "{wire}");
    assert!(losses.is_empty(), "{losses:?}");
}

/// A dropped native tool ahead of the function must not shift the binding.
#[test]
fn anthropic_strict_binds_after_a_dropped_native() {
    let wire = r#"{"model":"m","max_tokens":42,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search_20250305","name":"f"},{"name":"f","input_schema":{ "type":"object","title":"kept" }}]}"#;
    let (request, _) = oxa_anthropic::decode_request_json(wire, &Default::default()).unwrap();
    let (wire, _) =
        oxa_anthropic::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let wire = wire.expect("document");
    assert!(
        wire.contains(r#"{ "type":"object","title":"kept" }"#),
        "{wire}"
    );
}

/// Sibling toolboxes decode to distinct names. The strict encode must splice
/// each source onto its own group instead of failing.
#[test]
fn responses_strict_binds_sibling_toolboxes() {
    let wire = r#"{"model":"m","input":"hi","tools":[{"type":"namespace","name":"outer","tools":[{"type":"toolbox","name":"a","tools":[{"type":"function","name":"f","parameters":{ "type":"object", "title":"A" }}]},{"type":"toolbox","name":"b","tools":[{"type":"function","name":"f","parameters":{ "type":"object", "title":"B" }}]}]}]}"#;
    let (request, _) = oxa_responses::decode_request_json(wire, &Default::default()).unwrap();
    let (wire, losses) =
        oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let wire = wire.expect("document");
    assert!(
        wire.contains(r#"{ "type":"object", "title":"A" }"#),
        "{wire}"
    );
    assert!(
        wire.contains(r#"{ "type":"object", "title":"B" }"#),
        "{wire}"
    );
    let a = wire.find(r#""title":"A""#).unwrap();
    let b = wire.find(r#""title":"B""#).unwrap();
    assert!(a < b, "{wire}");
    assert!(losses.is_empty(), "{losses:?}");
}

/// The released default encoder writes a dotted function name as its last
/// segment. The strict entry may keep the longer name, and still finds the
/// slot for the schema source.
#[test]
fn responses_strict_splices_a_dotted_tool_source() {
    let schema = r#"{ "type":"object", "title":"dotted" }"#;
    let wire = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"namespace","name":"ns","tools":[{{"type":"function","name":"ops.read","parameters":{schema}}}]}}]}}"#
    );
    let (request, _) = oxa_responses::decode_request_json(&wire, &Default::default()).unwrap();
    // Released default: the wire name is the last segment, matching Go and Python.
    let (encoded, _) =
        oxa_responses::encode_request(&request, &Default::default()).expect("default");
    let text = serde_json::to_string(&encoded).unwrap();
    assert!(text.contains(r#""name":"read""#), "{text}");
    assert!(!text.contains("ops.read"), "{text}");
    let (wire, losses) =
        oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let wire = wire.expect("document");
    assert!(wire.contains(schema), "losses: {losses:?}");
}

/// A 129-level schema that only exists in memory keeps the default encoder's
/// behavior; the strict encoder still refuses it (N-SC-12).
#[test]
fn interactions_default_keeps_memory_only_depth() {
    let mut request = oxa_gemini::decode_request_json(
        r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}]}"#,
        &Default::default(),
    )
    .unwrap()
    .0;
    let mut leaf = Value::from(0);
    for _ in 1..129 {
        leaf = Value::Array(vec![leaf]);
    }
    request
        .params
        .get_or_insert_with(Default::default)
        .response_format = Some(ResponseFormat::JsonSchema {
        name: String::new(),
        description: None,
        strict: None,
        schema: serde_json::Map::from_iter([
            ("type".into(), json!("object")),
            ("default".into(), leaf),
        ]),
        schema_raw: None,
    });
    let (wire, losses) =
        oxa_gemini::interactions::encode_request_json(&request, &Default::default())
            .expect("default encode keeps its own depth rule");
    assert!(!wire.is_empty());
    assert!(losses.is_empty(), "{losses:?}");
    let error =
        oxa_gemini::interactions::encode_request_json_strict_schema(&request, &Default::default())
            .expect_err("strict refuses 129 levels");
    assert!(error.to_string().contains("nesting exceeds"), "{error}");
}

/// A deep retained source that disagrees with its value is refused at both
/// entries, without rounding the numbers into agreement.
#[test]
fn interactions_reject_a_stale_deep_source() {
    let mut request = oxa_gemini::decode_request_json(
        r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}]}"#,
        &Default::default(),
    )
    .unwrap()
    .0;
    let mut leaf = Value::from(9007199254740992_u64);
    let mut raw = "9007199254740992".to_string();
    for _ in 1..128 {
        leaf = Value::Array(vec![leaf]);
        raw = format!("[{raw}]");
    }
    let stale = raw.replace("9007199254740992", "9007199254740993");
    request
        .params
        .get_or_insert_with(Default::default)
        .response_format = Some(ResponseFormat::JsonSchema {
        name: String::new(),
        description: None,
        strict: None,
        schema: serde_json::Map::from_iter([
            ("type".into(), json!("object")),
            ("default".into(), leaf),
        ]),
        schema_raw: Some(format!(r#"{{"type":"object","default":{stale}}}"#)),
    });
    for encode in [
        oxa_gemini::interactions::encode_request_json(&request, &Default::default())
            .map(|(w, l)| (Some(w), l)),
        oxa_gemini::interactions::encode_request_json_strict_schema(&request, &Default::default()),
    ] {
        let error = encode.expect_err("stale source");
        assert!(error.to_string().contains("does not match"), "{error}");
    }
}

/// A tool without retained source still occupies its wire slot: the next
/// same-name tool must not capture it, on any face.
#[test]
fn sourceless_tools_keep_their_schema_slots() {
    let wire = r#"{"model":"m","max_tokens":42,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f","input_schema":{"type":"object","title":"equal"}},{"name":"f","input_schema":{ "type":"object", "title":"equal" }}]}"#;
    let kept = r#"{ "type":"object", "title":"equal" }"#;
    let (mut request, _) = oxa_anthropic::decode_request_json(wire, &Default::default()).unwrap();
    request.tools.as_mut().unwrap()[0].input_schema_raw = None;
    let ac = anthropic::Config::default();
    let cc = chatcompletions::Config::default();
    let gc = gemini::Config::default();
    let text = anthropic::encode_request_json_strict_schema(&request, &ac, "")
        .expect("anthropic")
        .0
        .expect("doc");
    let first_slot = text.find(r#""input_schema":"#).expect("first slot");
    let second_slot = text[first_slot + 1..]
        .find(r#""input_schema":"#)
        .expect("second slot")
        + first_slot
        + 1;
    assert!(
        !text[first_slot..second_slot].contains(kept),
        "second tool's source captured the first slot: {text}"
    );
    for encode in [
        chatcompletions::encode_request_json_strict_schema(&request, &cc, "")
            .expect("chat")
            .0
            .expect("chat doc"),
        gemini::encode_request_json_strict_schema(&request, &gc, "")
            .expect("gemini")
            .0
            .expect("gemini doc"),
        gemini::interactions::encode_request_json_strict_schema(&request, &gc)
            .expect("interactions")
            .0
            .expect("interactions doc"),
    ] {
        let first_member = encode.find(r#""title":"equal""#).expect("first slot");
        let raw_start = encode.find(r#"{ "type":"object""#).expect("raw start");
        assert_eq!(
            encode.matches(kept).count(),
            1,
            "source must appear exactly once: {encode}"
        );
        assert!(
            raw_start > first_member,
            "raw source captured an earlier slot: {encode}"
        );
    }
}

/// Two dotted tool names that the wire writes identically keep their own
/// sources, in decode order — even when the schema values are equal, so slot
/// value alone cannot tell them apart.
#[test]
fn responses_strict_binds_dotted_names_in_order() {
    let first = r#"{ "type":"object", "title":"same" }"#;
    let second = r#"{"title":"same","type": "object"}"#;
    let wire = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"namespace","name":"ns","tools":[{{"type":"function","name":"ops.read","parameters":{first}}},{{"type":"function","name":"admin.read","parameters":{second}}}]}}]}}"#
    );
    let (request, _) = oxa_responses::decode_request_json(&wire, &Default::default()).unwrap();
    let (wire, losses) =
        oxa_responses::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let wire = wire.expect("document");
    let at = wire
        .find(first)
        .unwrap_or_else(|| panic!("missing ops source: {wire}"));
    let bt = wire
        .find(second)
        .unwrap_or_else(|| panic!("missing admin source: {wire}"));
    assert!(at < bt, "ops source must precede admin: {wire}");
    assert!(losses.is_empty(), "{losses:?}");
}

/// A native declaration's bytes come from its verbatim definition (spec/16).
/// A same-name function after it must not write its source into that
/// definition.
#[test]
fn anthropic_strict_leaves_native_definitions_verbatim() {
    let kept = r#"{ "title":"same", "type":"object" }"#;
    let wire = r#"{"model":"m","max_tokens":42,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search_20250305","name":"f","input_schema":{"title":"same","type":"object"}},{"name":"f","input_schema":{ "title":"same", "type":"object" }}]}"#;
    let (request, _) = oxa_anthropic::decode_request_json(wire, &Default::default()).unwrap();
    let (text, losses) =
        anthropic::encode_request_json_strict_schema(&request, &Default::default(), "")
            .expect("encode");
    let text = text.expect("document");
    let tools_at = text.find(r#""tools":["#).expect("tools array");
    // The native tool's span ends where the second wire tool begins.
    let second_tool = text[tools_at..]
        .find(r#"},{"name":"f""#)
        .expect("function tool")
        + tools_at;
    let native_region = &text[tools_at..second_tool];
    assert!(
        !native_region.contains(kept),
        "function source captured the native definition: {text}"
    );
    let raw_at = text
        .find(kept)
        .unwrap_or_else(|| panic!("source lost: {text}"));
    assert!(
        raw_at > second_tool,
        "source must land on the function tool: {text}"
    );
    assert!(losses.is_empty(), "{losses:?}");
}

#[test]
fn anthropic_preserves_function_tool_source() {
    let schema = r#"{ "type":"object", "title":"test", "maximum":1E+2 }"#;
    let wire = format!(
        r#"{{"model":"m","max_tokens":42,"messages":[{{"role":"user","content":"hi"}}],"tools":[{{"name":"f","input_schema":{schema}}}]}}"#
    );
    let (request, _) = oxa_anthropic::decode_request_json(&wire, &Default::default()).unwrap();
    let (wire, _) =
        oxa_anthropic::encode_request_json_strict_schema(&request, &Default::default(), "")
            .unwrap();
    assert!(wire.unwrap().contains(schema));
}
