//! Gemini checked request signature encoding (spec/01 §3.10, spec/02 §4.3,
//! spec/18). Legacy default entries stay byte-identical.

use oxa_gemini::Config;
use oxa_ir::{SignatureOptions, SignatureOrigin};

fn request_raw() -> String {
    // The legacy vector input: a signed text block, a signed thinking block,
    // a signed tool call, a signature-only empty text block, and the paired
    // tool result.
    r#"{
      "specVersion": "0.3.0",
      "model": "m",
      "messages": [
        {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
        {"role": "assistant", "content": [
          {"type": "text", "text": "Checking", "signature": "SIG_TEXT"},
          {"type": "thinking", "thinking": "Check", "signature": "SIG_THINK"},
          {"type": "tool_use", "id": "call_1", "name": "weather", "input": "{\"city\":\"Paris\"}", "signature": "SIG_CALL"},
          {"type": "text", "text": "", "signature": "SIG_EMPTY"}
        ]},
        {"role": "user", "content": [
          {"type": "tool_result", "tool_use_id": "call_1", "content": [{"type": "text", "text": "18 C"}]}
        ]}
      ]
    }"#
    .to_string()
}

fn decode_request() -> oxa_ir::Request {
    oxa_ir::request_from_json(&request_raw()).expect("request")
}

fn legacy_json(request: &oxa_ir::Request) -> (serde_json::Value, Vec<oxa_ir::Loss>) {
    let (wire, losses) =
        oxa_gemini::encode_request_json(request, &Config::default()).expect("legacy encode");
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    (value, losses)
}

fn loss_detail(losses: &[oxa_ir::Loss], index: usize) -> String {
    losses
        .get(index)
        .map(|loss| loss.detail.clone())
        .unwrap_or_else(|| "<missing>".to_string())
}

#[test]
fn declared_same_origin_replays_every_signature() {
    let request = decode_request();
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 0);
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    let (legacy, legacy_losses) = legacy_json(&request);
    // The checked replay of a matching declaration equals the legacy bytes.
    assert_eq!(value, legacy);
    assert_eq!(legacy_losses.len(), 0);
}

#[test]
fn foreign_declaration_omits_and_reports_each_block() {
    let request = decode_request();
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::Interactions),
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 4, "one loss per signed block");
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    let rendered = serde_json::to_string(&value).expect("render");
    assert!(
        !rendered.contains("thoughtSignature"),
        "no signature survived"
    );
    assert!(!rendered.contains("SIG_"), "no signature text survived");
    for (index, loss) in losses.iter().enumerate() {
        assert_eq!(loss.path, format!("messages[1].content[{index}].signature"));
        assert_eq!(loss.field, "signature");
        assert_eq!(loss.reason, oxa_ir::LossReason::UnmappedField);
        assert_eq!(
            loss.detail,
            "signature origin \"interactions\" is not accepted by target \"gemini\""
        );
    }
    // The signature-only empty text block disappears entirely; the other
    // parts keep their content.
    let parts = value["contents"][1]["parts"].as_array().expect("parts");
    assert_eq!(parts.len(), 3);
    assert_eq!(parts[0]["text"], "Checking");
    assert_eq!(parts[1]["text"], "Check");
    assert_eq!(parts[1]["thought"], true);
    assert_eq!(parts[2]["functionCall"]["id"], "call_1");
}

#[test]
fn empty_bindings_report_unverified_once_per_block() {
    let request = oxa_ir::request_from_json(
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
      }"#,
    )
    .expect("request");
    let options = SignatureOptions {
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[0].signature");
    assert_eq!(
        losses[0].detail,
        "signature origin is not verified for target \"gemini\""
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert!(
        value["contents"][1]["parts"][0]
            .get("thoughtSignature")
            .is_none()
    );
}

#[test]
fn exact_position_binding_replays_but_same_id_elsewhere_gets_nothing() {
    let request = decode_request();
    // Bind only the tool call at its original position.
    let tool = request.messages[1].content[2].clone();
    let binding = oxa_ir::bind_signature(
        SignatureOrigin::GenerateContent,
        oxa_ir::request_signature_ref(1, 2),
        &tool,
    )
    .expect("bind");
    let options = SignatureOptions {
        bindings: Some(vec![binding]),
        expected_origin: None,
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    // The unbound text/thinking/empty-text blocks stay unverified; the tool
    // call replays.
    assert_eq!(losses.len(), 3);
    assert_eq!(
        loss_detail(&losses, 0),
        "signature origin is not verified for target \"gemini\""
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    let parts = value["contents"][1]["parts"].as_array().expect("parts");
    assert_eq!(parts[2]["thoughtSignature"], "SIG_CALL");
    assert!(parts[0].get("thoughtSignature").is_none());

    // The same call ID at another position gets nothing: bindings match
    // exact positions, never IDs. The request moves the signed call to
    // (1,1) while the binding points at (1,0), an unsigned text block.
    let shifted = oxa_ir::request_from_json(
        r#"{
        "specVersion": "0.3.0",
        "model": "m",
        "messages": [
          {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
          {"role": "assistant", "content": [
            {"type": "text", "text": "Checking"},
            {"type": "tool_use", "id": "call_1", "name": "weather", "input": "{\"city\":\"Paris\"}", "signature": "SIG_CALL"}
          ]},
          {"role": "user", "content": [
            {"type": "tool_result", "tool_use_id": "call_1", "content": [{"type": "text", "text": "18 C"}]}
          ]}
        ]
      }"#,
    )
    .expect("request");
    let saved = oxa_ir::bind_signature(
        SignatureOrigin::GenerateContent,
        oxa_ir::request_signature_ref(1, 0),
        &tool,
    )
    .expect("bind");
    let options = SignatureOptions {
        bindings: Some(vec![saved]),
        expected_origin: None,
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&shifted, &options, &Config::default())
            .expect("encode");
    // The signed call at (1,1) is unverified (the binding sits at the
    // unsigned (1,0)); nothing is copied by call ID.
    assert_eq!(losses.len(), 1);
    for loss in &losses {
        assert_eq!(
            loss.detail,
            "signature origin is not verified for target \"gemini\""
        );
    }
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    let parts = value["contents"][1]["parts"].as_array().expect("parts");
    assert!(parts[0].get("thoughtSignature").is_none());
    assert!(parts[1].get("thoughtSignature").is_none());
}

#[test]
fn changed_calls_invalidate_saved_bindings() {
    let base_tool =
        |id: &str, name: &str, input: &str, signature: Option<&str>| oxa_ir::Block::ToolUse {
            id: id.to_string(),
            name: name.to_string(),
            input: input.to_string(),
            signature: signature.map(str::to_string),
            native: Vec::new(),
        };
    let request_for = |tool: oxa_ir::Block| {
        let tool_use_id = match &tool {
            oxa_ir::Block::ToolUse { id, .. } => id.clone(),
            _ => panic!("expected tool_use"),
        };
        oxa_ir::Request {
            model: "m".to_string(),
            system: Vec::new(),
            messages: vec![
                oxa_ir::Message {
                    role: oxa_ir::Role::User,
                    content: vec![oxa_ir::Block::Text {
                        text: "Weather?".to_string(),
                        citations: None,
                        logprobs: None,
                        signature: None,
                        native: Vec::new(),
                        phase: None,
                    }],
                },
                oxa_ir::Message {
                    role: oxa_ir::Role::Assistant,
                    content: vec![tool],
                },
                oxa_ir::Message {
                    role: oxa_ir::Role::User,
                    content: vec![oxa_ir::Block::ToolResult {
                        tool_use_id,
                        content: vec![oxa_ir::Block::Text {
                            text: "18 C".to_string(),
                            citations: None,
                            logprobs: None,
                            signature: None,
                            native: Vec::new(),
                            phase: None,
                        }],
                        is_error: None,
                        status: None,
                        native: Vec::new(),
                    }],
                },
            ],
            tools: None,
            tool_choice: None,
            params: None,
            metadata: None,
            native: Vec::new(),
            tool_change_groups: Vec::new(),
            compaction_items: Vec::new(),
        }
    };
    let saved = oxa_ir::bind_signature(
        SignatureOrigin::GenerateContent,
        oxa_ir::request_signature_ref(1, 0),
        &base_tool(
            "call_1",
            "weather",
            "{\"city\":\"Paris\"}",
            Some("SIG_CALL"),
        ),
    )
    .expect("bind");
    let options_for = |binding: oxa_ir::SignatureBinding| SignatureOptions {
        bindings: Some(vec![binding]),
        expected_origin: None,
    };
    for (name, tool) in [
        (
            "changed input",
            base_tool("call_1", "weather", "{}", Some("SIG_CALL")),
        ),
        (
            "changed signature",
            base_tool("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG!")),
        ),
        (
            "changed id",
            base_tool("other", "weather", "{\"city\":\"Paris\"}", Some("SIG_CALL")),
        ),
        (
            "changed name",
            base_tool(
                "call_1",
                "climate",
                "{\"city\":\"Paris\"}",
                Some("SIG_CALL"),
            ),
        ),
    ] {
        let request = request_for(tool);
        let (wire, losses) = oxa_gemini::encode_request_json_with_signatures(
            &request,
            &options_for(saved.clone()),
            &Config::default(),
        )
        .expect(name);
        assert_eq!(losses.len(), 1, "{name}");
        assert_eq!(
            losses[0].detail, "signature binding does not match this block",
            "{name}"
        );
        let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
        assert!(
            value["contents"][1]["parts"][0]
                .get("thoughtSignature")
                .is_none(),
            "{name}"
        );
    }
}

#[test]
fn legacy_entries_stay_untouched() {
    let request = decode_request();
    let (legacy, legacy_losses) = legacy_json(&request);
    assert_eq!(legacy_losses.len(), 0);
    // The legacy path still writes every signature, including the
    // signature-only empty text block.
    let parts = legacy["contents"][1]["parts"].as_array().expect("parts");
    assert_eq!(parts.len(), 4);
    assert_eq!(parts[3]["thoughtSignature"], "SIG_EMPTY");
}

#[test]
fn duplicate_call_ids_stay_structural_errors() {
    let request = oxa_ir::request_from_json(
        r#"{
        "specVersion": "0.3.0",
        "model": "m",
        "messages": [
          {"role": "user", "content": [{"type": "text", "text": "Weather?"}]},
          {"role": "assistant", "content": [
            {"type": "tool_use", "id": "call_1", "name": "weather", "input": "{}", "signature": "SIG_CALL"},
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
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    let error =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect_err("duplicate ids are structural");
    assert!(error.to_string().contains("duplicate"), "{error}");
}

#[test]
fn strict_schema_composes_with_the_signature_gate() {
    let request = decode_request();
    for (name, options, allowed) in [
        (
            "declared",
            SignatureOptions {
                bindings: None,
                expected_origin: Some(SignatureOrigin::GenerateContent),
            },
            true,
        ),
        (
            "unverified",
            SignatureOptions {
                bindings: Some(Vec::new()),
                expected_origin: None,
            },
            false,
        ),
    ] {
        let (wire, losses) = oxa_gemini::encode_request_json_strict_schema_with_signatures(
            &request,
            &options,
            &Config::default(),
            "",
        )
        .unwrap_or_else(|error| panic!("{name}: {error}"));
        let wire = wire.expect("{name}: strict refusal");
        let rendered = serde_json::to_string(&wire).expect("render");
        assert_eq!(
            rendered.contains("SIG_CALL"),
            allowed,
            "{name}: wrong signature disposition"
        );
        assert_eq!(rendered.contains("thoughtSignature"), allowed, "{name}");
        if allowed {
            assert_eq!(losses.len(), 0, "{name}");
        } else {
            assert_eq!(losses.len(), 4, "{name}");
        }
    }
}

#[test]
fn gate_resolves_original_positions_after_merge() {
    // Port of Go's TestGeminiSignatureOriginalPositions: adjacent assistant
    // messages merge, but binding positions stay the original IR coordinates.
    let request = oxa_ir::request_from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[
          {"role":"user","content":[{"type":"text","text":"Q"}]},
          {"role":"assistant","content":[{"type":"text","text":"A","signature":"TEXT"}]},
          {"role":"assistant","content":[{"type":"thinking","thinking":"B","signature":"THINK"}]}
        ]}"#,
    )
    .expect("request");
    let thinking = request.messages[2].content[0].clone();
    let binding = oxa_ir::bind_signature(
        SignatureOrigin::GenerateContent,
        oxa_ir::request_signature_ref(2, 0),
        &thinking,
    )
    .expect("bind");
    let options = SignatureOptions {
        bindings: Some(vec![binding]),
        expected_origin: None,
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[0].signature");
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    let contents = value["contents"].as_array().expect("contents");
    assert_eq!(contents.len(), 2, "adjacent assistant turns merged");
    let parts = contents[1]["parts"].as_array().expect("parts");
    assert_eq!(parts.len(), 2);
    assert!(parts[0].get("thoughtSignature").is_none());
    assert_eq!(parts[1]["thoughtSignature"], "THINK");
}

#[test]
fn gate_keeps_the_unsigned_first_call_warning() {
    // N-GM-27: L17 still applies to a first call that was unsigned in IR,
    // even under checked replay.
    let request = oxa_ir::request_from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[
          {"role":"user","content":[{"type":"text","text":"Q"}]},
          {"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"weather","input":"{}"}]},
          {"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"18 C"}]}]}
        ]}"#,
    )
    .expect("request");
    let options = SignatureOptions {
        bindings: None,
        expected_origin: Some(SignatureOrigin::GenerateContent),
    };
    let (wire, losses) =
        oxa_gemini::encode_request_json_with_signatures(&request, &options, &Config::default())
            .expect("encode");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::Degraded);
    assert_eq!(losses[0].path, "messages[1].content[0]");
    assert!(
        losses[0].detail.contains("carries no thought signature"),
        "{}",
        losses[0].detail
    );
    let value: serde_json::Value = serde_json::from_str(&wire).expect("json");
    assert!(
        value["contents"][1]["parts"][0]
            .get("thoughtSignature")
            .is_none()
    );
}

#[test]
fn duplicate_synthetic_ids_across_turns_are_structural() {
    // Each id-less GenerateContent turn synthesizes gemini_call_0_0; a
    // history that reuses it across turns cannot be addressed by id.
    let request = oxa_ir::request_from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[
          {"role":"user","content":[{"type":"text","text":"Q"}]},
          {"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"weather","input":"{}"}]},
          {"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"A"}]}]},
          {"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"clock","input":"{}"}]},
          {"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"B"}]}]}
        ]}"#,
    )
    .expect("request");
    let error = oxa_gemini::encode_request_json(&request, &Config::default())
        .expect_err("duplicate synthesized ids must be structural");
    assert!(
        error.to_string().contains("duplicate tool-use id"),
        "{error}"
    );
}
