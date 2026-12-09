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
