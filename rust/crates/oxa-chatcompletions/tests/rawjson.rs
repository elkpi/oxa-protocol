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
