//! Signature origin bindings and the checked request gate (spec/01 §3.10,
//! spec/02 §4.3). Public-surface tests; the Go reference lives in
//! `go/ir/signature_test.go`.

use oxa_ir::{
    Block, Event, Loss, SignatureBinding, SignatureCollector, SignatureGate, SignatureOptions,
    SignatureOrigin, bind_signature, call_fingerprint, request_signature_ref,
    response_signature_bindings, response_signature_ref, signature_fingerprint,
    validate_tool_pairs,
};

fn tool_use(id: &str, name: &str, input: &str, signature: Option<&str>) -> Block {
    Block::ToolUse {
        id: id.to_string(),
        name: name.to_string(),
        input: input.to_string(),
        signature: signature.map(str::to_string),
        native: Vec::new(),
    }
}

fn tool_result(id: &str) -> Block {
    Block::ToolResult {
        tool_use_id: id.to_string(),
        content: vec![Block::Text {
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
    }
}

#[test]
fn origin_closed_set() {
    assert_eq!(SignatureOrigin::Anthropic.as_str(), "anthropic");
    assert_eq!(
        SignatureOrigin::GenerateContent.as_str(),
        "generate_content"
    );
    assert_eq!(SignatureOrigin::Interactions.as_str(), "interactions");
    assert_eq!(
        SignatureOrigin::parse("anthropic"),
        Some(SignatureOrigin::Anthropic)
    );
    assert_eq!(
        SignatureOrigin::parse("generate_content"),
        Some(SignatureOrigin::GenerateContent)
    );
    assert_eq!(
        SignatureOrigin::parse("interactions"),
        Some(SignatureOrigin::Interactions)
    );
    assert_eq!(SignatureOrigin::parse(""), None);
    assert_eq!(SignatureOrigin::parse("google"), None);
    assert_eq!(SignatureOrigin::parse("Anthropic"), None);
}

#[test]
fn fingerprints_match_the_shared_vectors() {
    assert_eq!(signature_fingerprint("SIG"), "97e4d819fa492642");
    assert_eq!(
        call_fingerprint("weather", "{\"city\":\"Paris\"}"),
        "7719e565d15636ef"
    );
    // Empty tokens hash deterministically like every other byte string.
    assert_eq!(signature_fingerprint(""), "cbf29ce484222325");
}

#[test]
fn ref_positions_and_paths() {
    let response = response_signature_ref(2);
    assert_eq!(response.message_index, -1);
    assert_eq!(response.block_index, 2);
    assert_eq!(response.block_path(), "content[2]");
    let request = request_signature_ref(1, 0);
    assert_eq!(request.block_path(), "messages[1].content[0]");
}

#[test]
fn bind_and_move_a_tool_call_binding() {
    let block = tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG"));
    let binding = bind_signature(
        SignatureOrigin::GenerateContent,
        response_signature_ref(0),
        &block,
    )
    .expect("signed host binds");
    assert_eq!(binding.origin, SignatureOrigin::GenerateContent);
    assert_eq!(binding.block_type, "tool_use");
    assert_eq!(binding.call_id, "call_1");
    assert_eq!(
        binding.call_fingerprint,
        call_fingerprint("weather", "{\"city\":\"Paris\"}")
    );
    assert_eq!(binding.signature_fingerprint, signature_fingerprint("SIG"));

    let moved = binding.at(request_signature_ref(1, 0));
    assert_eq!(moved.position, request_signature_ref(1, 0));
    // Moving refreshes nothing else.
    assert_eq!(moved.call_fingerprint, binding.call_fingerprint);
    assert_eq!(moved.signature_fingerprint, binding.signature_fingerprint);
    assert!(moved.matches(request_signature_ref(1, 0), &block));
    assert!(!binding.matches(request_signature_ref(1, 0), &block));
    assert!(binding.matches(response_signature_ref(0), &block));
}

#[test]
fn matches_rejects_any_change() {
    let binding = bind_signature(
        SignatureOrigin::GenerateContent,
        response_signature_ref(0),
        &tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG")),
    )
    .expect("signed host binds");
    let position = request_signature_ref(1, 0);
    assert!(!binding.matches(
        request_signature_ref(1, 1),
        &tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG"))
    ));
    assert!(!binding.matches(
        position,
        &tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG!"))
    ));
    assert!(!binding.matches(
        position,
        &tool_use("other", "weather", "{\"city\":\"Paris\"}", Some("SIG"))
    ));
    assert!(!binding.matches(
        position,
        &tool_use("call_1", "climate", "{\"city\":\"Paris\"}", Some("SIG"))
    ));
    assert!(!binding.matches(position, &tool_use("call_1", "weather", "{}", Some("SIG"))));
    // An unsigned block never matches a binding.
    assert!(!binding.matches(
        position,
        &tool_use("call_1", "weather", "{\"city\":\"Paris\"}", None)
    ));
    // Unsigned hosts and non-host blocks do not bind at all.
    assert!(
        bind_signature(
            SignatureOrigin::GenerateContent,
            response_signature_ref(0),
            &tool_use("call_1", "weather", "{\"city\":\"Paris\"}", None)
        )
        .is_none()
    );
    assert!(
        bind_signature(
            SignatureOrigin::GenerateContent,
            response_signature_ref(0),
            &Block::Thinking {
                thinking: "check".to_string(),
                signature: Some("SIG".to_string()),
                native: Vec::new(),
                kind: None,
            },
        )
        .is_some()
    );
}

#[test]
fn response_bindings_follow_final_positions() {
    let response = oxa_ir::Response {
        id: "r".to_string(),
        model: "m".to_string(),
        content: vec![
            Block::Text {
                text: "hi".to_string(),
                citations: None,
                logprobs: None,
                signature: None,
                native: Vec::new(),
                phase: None,
            },
            Block::Thinking {
                thinking: "check".to_string(),
                signature: Some("ANTH_SIG".to_string()),
                native: Vec::new(),
                kind: None,
            },
        ],
        stop_reason: oxa_ir::StopReason::EndTurn,
        stop_sequence: None,
        usage: oxa_ir::Usage::default(),
        resumption: None,
    };
    let bindings = response_signature_bindings(&response, SignatureOrigin::Anthropic);
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].position, response_signature_ref(1));
    assert_eq!(bindings[0].block_type, "thinking");
    assert_eq!(
        bindings[0].signature_fingerprint,
        signature_fingerprint("ANTH_SIG")
    );
}

fn gate_result(
    bindings: Vec<SignatureBinding>,
    declaration: Option<SignatureOrigin>,
) -> Result<SignatureGate, oxa_ir::Error> {
    SignatureGate::new(
        SignatureOrigin::GenerateContent,
        "gemini",
        &bindings,
        declaration,
    )
}

fn gate(bindings: Vec<SignatureBinding>, declaration: Option<SignatureOrigin>) -> SignatureGate {
    gate_result(bindings, declaration).expect("valid gate")
}

#[test]
fn gate_requires_a_supported_target() {
    assert!(SignatureGate::new(SignatureOrigin::Anthropic, "gemini", &[], None).is_err());
    assert!(
        SignatureGate::new(
            SignatureOrigin::GenerateContent,
            "chatcompletions",
            &[],
            None
        )
        .is_ok()
    );
    assert!(SignatureGate::new(SignatureOrigin::Anthropic, "anthropic", &[], None).is_ok());
    assert!(SignatureGate::new(SignatureOrigin::Interactions, "interactions", &[], None).is_ok());
}

#[test]
fn gate_rejects_invalid_or_duplicate_positions() {
    let signed = || {
        bind_signature(
            SignatureOrigin::GenerateContent,
            request_signature_ref(0, 0),
            &tool_use("call_1", "weather", "{}", Some("SIG")),
        )
        .expect("bind")
    };
    let mut stale = signed();
    stale.position = response_signature_ref(0);
    assert!(
        gate_result(vec![stale], None).is_err(),
        "negative request coordinate"
    );
    let mut second = signed();
    second.position = request_signature_ref(0, 0);
    let error = gate_result(vec![signed(), second], None).unwrap_err();
    assert!(error.to_string().contains("duplicate signature binding"));
}

#[test]
fn gate_decisions_use_the_three_fixed_details() {
    let block = tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG"));
    let bound = bind_signature(
        SignatureOrigin::GenerateContent,
        request_signature_ref(1, 0),
        &block,
    )
    .expect("bind");

    // Exact-position same-origin binding replays.
    let resolved = gate(vec![bound.clone()], None).resolve(
        request_signature_ref(1, 0),
        &block,
        "messages[1].content[0]",
    );
    assert_eq!(resolved.0, "SIG");
    assert!(resolved.1.is_none());

    // No evidence: no binding, no declaration.
    let resolved = gate(vec![], None).resolve(
        request_signature_ref(1, 0),
        &block,
        "messages[1].content[0]",
    );
    assert_eq!(resolved.0, "");
    let loss = resolved.1.expect("rejection loss");
    assert_eq!(loss.path, "messages[1].content[0].signature");
    assert_eq!(loss.field, "signature");
    assert_eq!(loss.reason, oxa_ir::LossReason::UnmappedField);
    assert_eq!(
        loss.detail,
        "signature origin is not verified for target \"gemini\""
    );

    // Wrong protocol via declaration.
    let resolved = gate(vec![], Some(SignatureOrigin::Interactions)).resolve(
        request_signature_ref(1, 0),
        &block,
        "messages[1].content[0]",
    );
    assert_eq!(
        resolved.1.expect("rejection loss").detail,
        "signature origin \"interactions\" is not accepted by target \"gemini\""
    );

    // Wrong protocol via binding beats the declaration.
    let foreign = bind_signature(
        SignatureOrigin::Anthropic,
        request_signature_ref(1, 0),
        &block,
    )
    .expect("bind");
    let resolved = gate(vec![foreign], Some(SignatureOrigin::GenerateContent)).resolve(
        request_signature_ref(1, 0),
        &block,
        "messages[1].content[0]",
    );
    assert_eq!(
        resolved.1.expect("rejection loss").detail,
        "signature origin \"anthropic\" is not accepted by target \"gemini\""
    );

    // A stale binding cannot fall back to the declaration.
    let changed = tool_use("call_1", "weather", "{}", Some("SIG"));
    let resolved = gate(vec![bound], Some(SignatureOrigin::GenerateContent)).resolve(
        request_signature_ref(1, 0),
        &changed,
        "messages[1].content[0]",
    );
    assert_eq!(
        resolved.1.expect("rejection loss").detail,
        "signature binding does not match this block"
    );
}

#[test]
fn gate_grants_other_positions_nothing() {
    let block = tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG"));
    let twin = tool_use("call_1", "weather", "{\"city\":\"Paris\"}", Some("SIG"));
    let bound = bind_signature(
        SignatureOrigin::GenerateContent,
        request_signature_ref(1, 0),
        &block,
    )
    .expect("bind");
    // Same ID at another position gets nothing, not a copy of the binding.
    let resolved = gate(vec![bound], None).resolve(
        request_signature_ref(1, 1),
        &twin,
        "messages[1].content[1]",
    );
    assert_eq!(
        resolved.1.expect("rejection loss").detail,
        "signature origin is not verified for target \"gemini\""
    );
}

#[test]
fn unsigned_blocks_resolve_without_loss() {
    let unsigned = tool_use("call_1", "weather", "{}", None);
    let resolved = gate(vec![], None).resolve(
        request_signature_ref(1, 0),
        &unsigned,
        "messages[1].content[0]",
    );
    assert_eq!(resolved.0, "");
    assert!(resolved.1.is_none());
}

#[test]
fn diagnostics_never_carry_signature_text() {
    let block = tool_use(
        "call_1",
        "weather",
        "{\"city\":\"Paris\"}",
        Some("SIG_TOOL"),
    );
    let binding = bind_signature(
        SignatureOrigin::GenerateContent,
        request_signature_ref(1, 0),
        &block,
    )
    .expect("bind");
    let rendered = format!("{binding:?}");
    assert!(
        !rendered.contains("SIG_TOOL"),
        "binding leaked the signature"
    );
    let (_, loss) = gate(vec![binding], None).resolve(
        request_signature_ref(1, 1),
        &block,
        "messages[1].content[1]",
    );
    let detail = format!("{:?}", loss.map(|l: Loss| l.detail));
    assert!(!detail.contains("SIG_TOOL"), "loss leaked the signature");
}

#[test]
fn options_enable_checked_replay_only_when_present() {
    assert!(!SignatureOptions::default().enabled());
    assert!(
        SignatureOptions {
            bindings: Some(Vec::new()),
            expected_origin: None,
        }
        .enabled()
    );
    assert!(
        SignatureOptions {
            bindings: None,
            expected_origin: Some(SignatureOrigin::Anthropic),
        }
        .enabled()
    );
}

fn request_with(content: Vec<Vec<Block>>) -> oxa_ir::Request {
    let mut messages = Vec::new();
    for (i, blocks) in content.into_iter().enumerate() {
        messages.push(oxa_ir::Message {
            role: if i % 2 == 1 {
                oxa_ir::Role::Assistant
            } else {
                oxa_ir::Role::User
            },
            content: blocks,
        });
    }
    oxa_ir::Request {
        model: "m".to_string(),
        system: Vec::new(),
        messages,
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    }
}

#[test]
fn request_gate_validates_tool_pairs_first() {
    let options = SignatureOptions {
        bindings: Some(Vec::new()),
        expected_origin: None,
    };
    // A well-formed turn passes.
    let request = request_with(vec![
        vec![Block::Text {
            text: "q".to_string(),
            citations: None,
            logprobs: None,
            signature: None,
            native: Vec::new(),
            phase: None,
        }],
        vec![tool_use("call_1", "weather", "{}", Some("SIG"))],
        vec![tool_result("call_1")],
    ]);
    let gate = options
        .request_gate(&request, SignatureOrigin::GenerateContent, "gemini")
        .expect("gate");
    assert!(gate.is_some());

    // A dangling result fails before any binding work.
    let broken = request_with(vec![vec![tool_result("call_1")]]);
    let error = options
        .request_gate(&broken, SignatureOrigin::GenerateContent, "gemini")
        .unwrap_err();
    assert!(error.to_string().contains("INV-3"));

    // Legacy options construct no gate at all.
    let legacy = SignatureOptions::default()
        .request_gate(&broken, SignatureOrigin::GenerateContent, "gemini")
        .expect("legacy keeps converting");
    assert!(legacy.is_none());
}

#[test]
fn tool_pair_validation_matches_the_go_reference() {
    let text = Block::Text {
        text: "q".to_string(),
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
        phase: None,
    };
    // Calls in a user message are rejected.
    let user_call = request_with(vec![vec![tool_use("call_1", "w", "{}", None)]]);
    assert!(validate_tool_pairs(&user_call).is_err());
    // Duplicate ids are rejected.
    let duplicate = request_with(vec![
        vec![text.clone()],
        vec![
            tool_use("call_1", "w", "{}", None),
            tool_use("call_1", "w", "{}", None),
        ],
        vec![tool_result("call_1")],
    ]);
    assert!(validate_tool_pairs(&duplicate).is_err());
    // Empty ids are rejected.
    let empty = request_with(vec![
        vec![text],
        vec![tool_use("", "w", "{}", None)],
        vec![tool_result("")],
    ]);
    assert!(validate_tool_pairs(&empty).is_err());
    // Identity or order mismatches are rejected.
    let swapped = request_with(vec![
        vec![Block::Text {
            text: "q".to_string(),
            citations: None,
            logprobs: None,
            signature: None,
            native: Vec::new(),
            phase: None,
        }],
        vec![
            tool_use("call_1", "w", "{}", None),
            tool_use("call_2", "w", "{}", None),
        ],
        vec![tool_result("call_2"), tool_result("call_1")],
    ]);
    assert!(validate_tool_pairs(&swapped).is_err());
    // The happy path closes every call.
    let closed = request_with(vec![
        vec![Block::Text {
            text: "q".to_string(),
            citations: None,
            logprobs: None,
            signature: None,
            native: Vec::new(),
            phase: None,
        }],
        vec![tool_use("call_1", "w", "{}", None)],
        vec![tool_result("call_1")],
    ]);
    assert!(validate_tool_pairs(&closed).is_ok());
}

#[test]
fn collector_publishes_at_block_stop() {
    let start_signed = |index: i64| Event::ContentBlockStart {
        index,
        block: tool_use(
            "call_1",
            "weather",
            "{\"city\":\"Paris\"}",
            Some("SIG_TOOL"),
        ),
    };
    let start_unsigned = |index: i64| Event::ContentBlockStart {
        index,
        block: Block::Text {
            text: String::new(),
            citations: None,
            logprobs: None,
            signature: None,
            native: Vec::new(),
            phase: None,
        },
    };
    let mut collector = SignatureCollector::new(SignatureOrigin::GenerateContent);
    assert!(collector.bindings().is_empty());

    collector.observe(&[start_signed(0)]);
    assert!(collector.bindings().is_empty(), "nothing before stop");
    collector.observe(&[Event::ContentBlockStop { index: 0 }]);
    let bindings = collector.bindings();
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].position, response_signature_ref(0));
    assert_eq!(
        bindings[0].signature_fingerprint,
        signature_fingerprint("SIG_TOOL")
    );
    assert_eq!(
        bindings[0].call_fingerprint,
        call_fingerprint("weather", "{\"city\":\"Paris\"}")
    );

    // Unsigned blocks contribute nothing.
    collector.observe(&[start_unsigned(1), Event::ContentBlockStop { index: 1 }]);
    assert_eq!(collector.bindings().len(), 1);

    // The signature delta fills the pending fingerprint.
    let mut late = SignatureCollector::new(SignatureOrigin::Anthropic);
    late.observe(&[
        Event::ContentBlockStart {
            index: 3,
            block: Block::Thinking {
                thinking: String::new(),
                signature: None,
                native: Vec::new(),
                kind: None,
            },
        },
        Event::ContentBlockDelta {
            index: 3,
            delta: oxa_ir::Delta::SignatureDelta {
                signature: "ANTH_SIG".to_string(),
            },
        },
    ]);
    assert!(late.bindings().is_empty(), "delta alone publishes nothing");
    late.observe(&[Event::ContentBlockStop { index: 3 }]);
    let bindings = late.bindings();
    assert_eq!(bindings.len(), 1);
    assert_eq!(
        bindings[0].signature_fingerprint,
        signature_fingerprint("ANTH_SIG")
    );

    // A stop for another index leaves the pending binding unpublished.
    let mut mismatch = SignatureCollector::new(SignatureOrigin::GenerateContent);
    mismatch.observe(&[start_signed(2)]);
    mismatch.observe(&[
        Event::ContentBlockDelta {
            index: 2,
            delta: oxa_ir::Delta::SignatureDelta {
                signature: "SIG".to_string(),
            },
        },
        Event::ContentBlockStop { index: 9 },
    ]);
    assert!(mismatch.bindings().is_empty());
}

#[test]
fn collector_returns_a_snapshot() {
    let mut collector = SignatureCollector::new(SignatureOrigin::GenerateContent);
    collector.observe(&[
        Event::ContentBlockStart {
            index: 0,
            block: tool_use("call_1", "weather", "{}", Some("SIG")),
        },
        Event::ContentBlockStop { index: 0 },
    ]);
    let snapshot = collector.bindings();
    assert_eq!(snapshot.len(), 1);
    let snapshot2 = collector.bindings();
    assert_eq!(snapshot, snapshot2);
}
