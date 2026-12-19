//! Interactions checked request signature encoding (spec/01 §3.10, spec/22).
//! Only `thinking` hosts participate; a rejected signature-only thought
//! disappears with its loss instead of failing structurally.

use oxa_gemini::Config;
use oxa_gemini::interactions;
use oxa_ir::{SignatureOptions, SignatureOrigin};

fn request_raw() -> String {
    r#"{
      "specVersion": "0.3.0",
      "model": "m",
      "messages": [
        {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
        {"role": "assistant", "content": [
          {"type": "thinking", "thinking": "Check", "signature": "IX_SIG"}
        ]}
      ]
    }"#
    .to_string()
}

fn thought_step(value: &serde_json::Value) -> &serde_json::Value {
    &value["input"][1]
}

#[test]
fn declared_same_origin_replays_the_signature() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Interactions),
    };
    let (wire, losses) =
        interactions::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(thought_step(&value)["type"], "thought");
    assert_eq!(thought_step(&value)["signature"], "IX_SIG");
    let (legacy, legacy_losses) =
        interactions::encode_request_json(&request, &Config::default()).expect("legacy");
    assert_eq!(legacy_losses.len(), 0);
    assert_eq!(
        value,
        serde_json::from_str::<serde_json::Value>(&legacy).unwrap()
    );
}

#[test]
fn foreign_declaration_keeps_the_summary_and_drops_the_credential() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        interactions::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[0].signature");
    assert_eq!(
        losses[0].detail,
        "signature origin \"generate_content\" is not accepted by target \"interactions\""
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(thought_step(&value)["type"], "thought");
    assert_eq!(thought_step(&value)["summary"][0]["text"], "Check");
    assert!(thought_step(&value).get("signature").is_none());
    assert!(!wire.contains("IX_SIG"), "signature text survived");
}

#[test]
fn rejected_signature_only_thought_disappears_with_its_loss() {
    // A thought step with no summary text: legacy encoding is a structural
    // error, but a rejected signature keeps the request encodable.
    let signature_only = r#"{
      "specVersion": "0.3.0",
      "model": "m",
      "messages": [
        {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
        {"role": "assistant", "content": [
          {"type": "thinking", "thinking": "", "signature": "IX_SIG"}
        ]}
      ]
    }"#;
    let request = oxa_ir::request_from_json(signature_only).expect("request");
    // Legacy keeps the credential; the checked path drops the whole step.
    let (legacy_raw, _) =
        interactions::encode_request_json(&request, &Config::default()).expect("legacy encode");
    assert!(legacy_raw.contains("IX_SIG"));
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        interactions::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin \"generate_content\" is not accepted by target \"interactions\""
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    // Only the leading user message survives.
    assert_eq!(value["input"].as_array().expect("input").len(), 1);
}

#[test]
fn empty_bindings_report_unverified() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    let (_, losses) =
        interactions::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin is not verified for target \"interactions\""
    );
}

#[test]
fn exact_binding_replays_and_stale_bindings_do_not() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let thinking = request.messages[1].content[0].clone();
    let binding = oxa_ir::bind_signature(
        SignatureOrigin::Interactions,
        oxa_ir::request_signature_ref(1, 0),
        &thinking,
    )
    .expect("bind");
    let options = SignatureOptions {
        bindings: Some(vec![binding.clone()]),
        expected_origin: None,
    };
    let (wire, losses) =
        interactions::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert_eq!(thought_step(&value)["signature"], "IX_SIG");

    // A changed signature invalidates the binding with no declaration
    // fallback.
    let changed = oxa_ir::request_from_json(
        r#"{
        "specVersion": "0.3.0",
        "model": "m",
        "messages": [
          {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
          {"role": "assistant", "content": [
            {"type": "thinking", "thinking": "Check", "signature": "IX_SIG!"}
          ]}
        ]
      }"#,
    )
    .expect("request");
    let (_, losses) =
        interactions::encode_request_json_with_signatures(&changed, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature binding does not match this block"
    );
}

#[test]
fn strict_schema_composes_with_the_signature_gate() {
    let request = oxa_ir::request_from_json(&request_raw()).expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        oxa_gemini::interactions::encode_request_json_strict_schema_with_signatures(
            &request,
            &options,
            &Config::default(),
        )
        .expect("encode");
    let wire = wire.expect("strict refusal");
    assert!(!wire.contains("IX_SIG"), "foreign signature survived");
    assert_eq!(losses.len(), 1);
    assert_eq!(
        losses[0].detail,
        "signature origin \"generate_content\" is not accepted by target \"interactions\""
    );
}

#[test]
fn strict_refusal_returns_refusal_losses_not_an_error() {
    // A schema the JSON Schema dialect refuses is a refusal, not a
    // structural error (spec/24 N-SC-2): both strict entries return no
    // document and their refusal losses.
    let request = oxa_ir::request_from_json(
        r#"{"specVersion":"0.3.0","model":"m","tools":[{"type":"function","name":"t","input_schema":{"type":"banana"}}],"messages":[{"role":"user","content":[{"type":"text","text":"q"}]}]}"#,
    )
    .expect("request");
    let (legacy, legacy_losses) =
        oxa_gemini::interactions::encode_request_json_strict_schema(&request, &Config::default())
            .expect("legacy strict entry must refuse without error");
    assert!(legacy.is_none(), "refused plan must omit the document");
    assert_eq!(legacy_losses.len(), 1);
    let options = SignatureOptions {
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    let (checked, checked_losses) =
        oxa_gemini::interactions::encode_request_json_strict_schema_with_signatures(
            &request,
            &options,
            &Config::default(),
        )
        .expect("checked strict entry must refuse without error");
    assert!(checked.is_none());
    assert_eq!(checked_losses, legacy_losses);
}
