//! Anthropic checked request signature encoding (spec/01 §3.10, spec/02
//! §4.3). Only `thinking` hosts participate; text and tool signatures keep
//! their legacy losses.

use oxa_anthropic::{Config, encode_request_json};
use oxa_ir::{SignatureOptions, SignatureOrigin};

fn request_raw() -> String {
    r#"{
      "specVersion": "0.3.0",
      "model": "m",
      "params": {"max_tokens": 100},
      "messages": [
        {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
        {"role": "assistant", "content": [
          {"type": "thinking", "thinking": "Check", "signature": "ANTH_SIG"}
        ]},
        {"role": "user", "content": [{"type": "text", "text": "Go on"}]}
      ]
    }"#
    .to_string()
}

fn thinking_block(value: &serde_json::Value) -> &serde_json::Value {
    &value["messages"][1]["content"][0]
}

#[test]
fn declared_same_origin_replays_the_signature() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Anthropic),
    };
    let (wire, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(thinking_block(&value)["signature"], "ANTH_SIG");
    let (legacy, _) = encode_request_json(&request, &Config::default()).expect("legacy");
    assert_eq!(
        value,
        serde_json::from_str::<serde_json::Value>(&legacy).unwrap()
    );
}

#[test]
fn checked_json_entry_preserves_schema_source_and_rejects_stale_raw() {
    let schema = r#"{ "type" : "object", "properties" : { "n" : {"type":"string"} } }"#;
    let mut raw = String::from(
        r#"{"specVersion":"0.3.0","model":"m","params":{"max_tokens":64,"response_format":{"type":"json_schema","name":"named","schema":"#,
    );
    raw.push_str(schema);
    raw.push_str(
        r#"}},"messages":[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"check","signature":"ANTH_SIG"}]}]}"#,
    );
    let request = oxa_ir::request_from_json(&raw).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Anthropic),
    };
    // The exact source bytes survive the checked entry (spec/01 §3.7.1).
    let (wire, _) =
        oxa_anthropic::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert!(wire.contains(schema), "schema source lost: {wire}");
    let (legacy, _) = encode_request_json(&request, &Config::default()).expect("legacy");
    assert_eq!(wire, legacy, "checked entry diverged from the legacy bytes");

    // A schema value edited after decode must fail the sidecar check, not
    // launder stale source text.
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
        oxa_anthropic::encode_request_json_with_signatures(&edited, &options, &Config::default())
            .expect_err("stale sidecar must be a structural error");
    assert!(error.to_string().contains("does not match"), "{error}");
}

#[test]
fn foreign_declaration_replaces_the_unsigned_warning() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[0].signature");
    assert_eq!(
        losses[0].detail,
        "signature origin \"generate_content\" is not accepted by target \"anthropic\""
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    // The thinking text survives; the credential does not.
    assert_eq!(thinking_block(&value)["type"], "thinking");
    assert_eq!(thinking_block(&value)["thinking"], "Check");
    assert!(thinking_block(&value).get("signature").is_none());
    assert!(!wire.contains("ANTH_SIG"), "signature text survived");
}

#[test]
fn empty_bindings_report_unverified() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    let (_, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin is not verified for target \"anthropic\""
    );
}

#[test]
fn exact_binding_replays_and_stale_bindings_do_not() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let thinking = request.messages[1].content[0].clone();
    let binding = oxa_ir::bind_signature(
        SignatureOrigin::Anthropic,
        oxa_ir::request_signature_ref(1, 0),
        &thinking,
    )
    .expect("bind");
    let options = SignatureOptions {
        bindings: Some(vec![binding.clone()]),
        expected_origin: None,
    };
    let (wire, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(thinking_block(&value)["signature"], "ANTH_SIG");

    // Change the signed token: the binding goes stale and the declaration
    // is absent, so the signature is omitted. (Thinking text is not
    // fingerprinted; only the credential and call metadata are.)
    let stale = match &request.messages[1].content[0] {
        oxa_ir::Block::Thinking { thinking, .. } => oxa_ir::Block::Thinking {
            thinking: thinking.clone(),
            signature: Some("ANTH_SIG!".to_string()),
            native: Vec::new(),
            kind: None,
        },
        _ => panic!("expected thinking"),
    };
    let changed = oxa_ir::Request {
        messages: vec![
            request.messages[0].clone(),
            oxa_ir::Message {
                role: oxa_ir::Role::Assistant,
                content: vec![stale],
            },
            request.messages[2].clone(),
        ],
        ..request.clone()
    };
    let (_, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&changed, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature binding does not match this block"
    );
}

#[test]
fn unsigned_thinking_keeps_the_degraded_loss() {
    let unsigned = oxa_ir::request_from_json(
        r#"{
        "specVersion": "0.3.0",
        "model": "m",
        "params": {"max_tokens": 100},
        "messages": [
          {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
          {"role": "assistant", "content": [{"type": "thinking", "thinking": "Check"}]},
          {"role": "user", "content": [{"type": "text", "text": "Go on"}]}
        ]
      }"#,
    )
    .expect("request");
    // Without the gate: the legacy degraded loss only.
    let (_, legacy_losses) = encode_request_json(&unsigned, &Config::default()).expect("legacy");
    assert_eq!(legacy_losses.len(), 1);
    assert_eq!(legacy_losses[0].reason, oxa_ir::LossReason::Degraded);
    // With the gate: unchanged, because the block never carried a signature.
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Anthropic),
    };
    let (_, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&unsigned, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::Degraded);
    assert_eq!(losses[0].detail, legacy_losses[0].detail);
}

#[test]
fn text_and_tool_signatures_keep_their_legacy_losses() {
    let request = oxa_ir::request_from_json(
        r#"{
        "specVersion": "0.3.0",
        "model": "m",
        "params": {"max_tokens": 100},
        "messages": [
          {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
          {"role": "assistant", "content": [
            {"type": "text", "text": "Checking", "signature": "SIG_TEXT"},
            {"type": "tool_use", "id": "call_1", "name": "weather", "input": "{}", "signature": "SIG_CALL"}
          ]},
          {"role": "user", "content": [
            {"type": "tool_result", "tool_use_id": "call_1", "content": [{"type": "text", "text": "18 C"}]}
          ]}
        ]
      }"#,
    )
    .expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Anthropic),
    };
    let (_, losses) =
        oxa_anthropic::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 2);
    for (index, loss) in losses.iter().enumerate() {
        assert_eq!(loss.path, format!("messages[1].content[{index}].signature"));
        assert_eq!(loss.reason, oxa_ir::LossReason::UnmappedField);
        assert!(
            loss.detail
                .contains("no signature field on text or tool_use"),
            "{}",
            loss.detail
        );
    }
}

#[test]
fn strict_schema_composes_with_the_signature_gate() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) = oxa_anthropic::encode_request_json_strict_schema_with_signatures(
        &request,
        &options,
        &Config::default(),
        "",
    )
    .expect("encode");
    let wire = wire.expect("strict refusal");
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert!(thinking_block(&value).get("signature").is_none());
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin \"generate_content\" is not accepted by target \"anthropic\""
    );
}
