//! Chat Completions checked request signature encoding (spec/01 §3.10,
//! spec/10 N-CC-18). The gate participates only where the compat output is
//! enabled; every other host keeps its legacy loss.

use oxa_chatcompletions::{Config, encode_request};
use oxa_ir::{SignatureOptions, SignatureOrigin};

fn request_raw() -> String {
    r#"{
      "specVersion": "0.3.0",
      "model": "m",
      "messages": [
        {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
        {"role": "assistant", "content": [
          {"type": "tool_use", "id": "call_1", "name": "weather", "input": "{\"city\":\"Paris\"}", "signature": "SIG_CALL"}
        ]},
        {"role": "user", "content": [
          {"type": "tool_result", "tool_use_id": "call_1", "content": [{"type": "text", "text": "18 C"}]}
        ]}
      ]
    }"#
    .to_string()
}

fn compat() -> Config {
    Config::default().with_gemini_compat_output()
}

fn legacy_json(request: &oxa_ir::Request, config: &Config) -> serde_json::Value {
    let (wire, _) = encode_request(request, config).expect("legacy encode");
    serde_json::from_str(&serde_json::to_string(&wire).expect("render")).expect("json")
}

fn tool_call(value: &serde_json::Value) -> &serde_json::Value {
    &value["messages"][1]["tool_calls"][0]
}

#[test]
fn declared_same_origin_replays_under_compat() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        oxa_chatcompletions::encode_request_json_with_signatures(&request, &options, &compat())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(
        tool_call(&value)["extra_content"]["google"]["thought_signature"],
        "SIG_CALL"
    );
    // The checked replay of a matching declaration equals the legacy bytes.
    let legacy = legacy_json(&request, &compat());
    assert_eq!(value, legacy);
}

#[test]
fn foreign_declaration_omits_and_reports() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Anthropic),
    };
    let (wire, losses) =
        oxa_chatcompletions::encode_request_json_with_signatures(&request, &options, &compat())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[0].signature");
    assert_eq!(losses[0].field, "signature");
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnmappedField);
    assert_eq!(
        losses[0].detail,
        "signature origin \"anthropic\" is not accepted by target \"chatcompletions\""
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    // The tool call itself survives; only the credential is dropped.
    assert_eq!(tool_call(&value)["id"], "call_1");
    assert!(tool_call(&value).get("extra_content").is_none());
    assert!(!wire.contains("SIG_CALL"), "signature text survived");
}

#[test]
fn empty_bindings_report_unverified() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    let (_, losses) =
        oxa_chatcompletions::encode_request_json_with_signatures(&request, &options, &compat())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin is not verified for target \"chatcompletions\""
    );
}

#[test]
fn exact_position_binding_replays_and_others_get_nothing() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let tool = request.messages[1].content[0].clone();
    let binding = oxa_ir::bind_signature(
        SignatureOrigin::GenerateContent,
        oxa_ir::request_signature_ref(1, 0),
        &tool,
    )
    .expect("bind");
    let options = SignatureOptions {
        bindings: Some(vec![binding]),
        expected_origin: None,
    };
    let (wire, losses) =
        oxa_chatcompletions::encode_request_json_with_signatures(&request, &options, &compat())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(
        tool_call(&value)["extra_content"]["google"]["thought_signature"],
        "SIG_CALL"
    );

    // A stale binding never falls back: change the call and the replay fails.
    let stale_options = SignatureOptions {
        bindings: Some(vec![oxa_ir::SignatureBinding {
            call_fingerprint: oxa_ir::call_fingerprint("weather", "{}"),
            ..options
                .bindings
                .clone()
                .unwrap_or_default()
                .pop()
                .expect("binding")
        }]),
        expected_origin: None,
    };
    let (_, losses) = oxa_chatcompletions::encode_request_json_with_signatures(
        &request,
        &stale_options,
        &compat(),
    )
    .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature binding does not match this block"
    );
}

#[test]
fn gate_stays_off_without_compat_output() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    // Options present but compat output off: the legacy omission loss only.
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) = oxa_chatcompletions::encode_request_json_with_signatures(
        &request,
        &options,
        &Config::default(),
    )
    .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnmappedField);
    assert!(
        losses[0].detail.contains("gemini_compat_output"),
        "expected the legacy omission loss, got: {}",
        losses[0].detail
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert!(tool_call(&value).get("extra_content").is_none());

    // Legacy entry with compat off stays identical.
    let legacy = legacy_json(&request, &Config::default());
    assert_eq!(legacy, value);
}

#[test]
fn checked_json_entry_preserves_schema_source_and_rejects_stale_raw() {
    let schema = r#"{ "type" : "object", "properties" : { "n" : {"type":"string"} } }"#;
    let mut raw = String::from(
        r#"{"specVersion":"0.3.0","model":"m","params":{"max_tokens":64,"response_format":{"type":"json_schema","name":"named","schema":"#,
    );
    raw.push_str(schema);
    raw.push_str(
        r#"}},"messages":[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"weather","input":"{}","signature":"SIG_CALL"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"ok"}]}]}]}"#,
    );
    let request = oxa_ir::request_from_json(&raw).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let config = Config::default().with_gemini_compat_output();
    let (wire, _) =
        oxa_chatcompletions::encode_request_json_with_signatures(&request, &options, &config)
            .expect("encode");
    assert!(wire.contains(schema), "schema source lost: {wire}");
    let mut edited = request.clone();
    let Some(oxa_ir::ResponseFormat::JsonSchema { schema, .. }) = edited
        .params
        .as_mut()
        .and_then(|params| params.response_format.as_mut())
    else {
        panic!("missing response format");
    };
    schema.insert("title".to_string(), serde_json::Value::String("new".into()));
    let error =
        oxa_chatcompletions::encode_request_json_with_signatures(&edited, &options, &config)
            .expect_err("stale sidecar must be a structural error");
    assert!(error.to_string().contains("does not match"), "{error}");
}

#[test]
fn strict_schema_composes_with_the_signature_gate() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Anthropic),
    };
    let config = Config::default().with_gemini_compat_output();
    let (wire, losses) = oxa_chatcompletions::encode_request_json_strict_schema_with_signatures(
        &request, &options, &config, "",
    )
    .expect("encode");
    let wire = wire.expect("strict refusal");
    assert!(!wire.contains("SIG_CALL"), "foreign signature survived");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin \"anthropic\" is not accepted by target \"chatcompletions\""
    );
}
