use oxa_chatcompletions::{Config, decode_request_json, decode_response_json};

#[test]
fn raw_json_rejects_duplicate_object_keys() {
    let request = r#"{"model":"m","model":"other","messages":[{"role":"user","content":"hi"}]}"#;
    let error = decode_request_json(request, &Config::default())
        .unwrap_err()
        .to_string();
    assert!(error.contains("duplicate object key"), "request: {error}");

    let response = r#"{"id":"r","id":"dup","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}"#;
    let error = decode_response_json(response, &Config::default())
        .unwrap_err()
        .to_string();
    assert!(error.contains("duplicate object key"), "response: {error}");
}

#[test]
fn decode_binds_each_function_tool_schema_raw_by_position() {
    // Three function tools with distinct schemas (internal whitespace preserved
    // verbatim in the source) and a strict flag on the last one. The raw schema
    // source must stay with its own tool, in wire order.
    let request = r#"{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"alpha","parameters": {"type":"object","properties":{"a":{"type":"string"}}} }},{"type":"function","function":{"name":"beta","parameters": {"type":"object","properties":{"b":{"type":"number"}}} }},{"type":"function","function":{"name":"gamma","strict":true,"parameters": {"type":"object","properties":{"c":{"type":"boolean"}}} }}]}"#;
    let (ir, _losses) = decode_request_json(request, &Config::default()).expect("decode");
    let tools = ir.tools.expect("tools");
    assert_eq!(tools.len(), 3);
    assert_eq!(tools[0].name, "alpha");
    assert_eq!(tools[1].name, "beta");
    assert_eq!(tools[2].name, "gamma");
    let raw0 = tools[0].input_schema_raw.as_deref().expect("raw alpha");
    let raw1 = tools[1].input_schema_raw.as_deref().expect("raw beta");
    let raw2 = tools[2].input_schema_raw.as_deref().expect("raw gamma");
    assert!(raw0.contains("\"a\""), "alpha schema: {raw0}");
    assert!(raw1.contains("\"b\""), "beta schema: {raw1}");
    assert!(raw2.contains("\"c\""), "gamma schema: {raw2}");
    // Distinct sources must not collapse onto one tool.
    assert_ne!(raw0, raw1);
    assert_ne!(raw1, raw2);
}
