use oxa_gemini::{Config, interactions};
use oxa_ir::{StopReason, Terminal, TerminalCategory};

fn make_terminal(category: TerminalCategory, native: &str) -> Terminal {
    Terminal {
        category,
        native: Some(native.to_string()),
    }
}

fn response(status: &str, steps: serde_json::Value, extra: serde_json::Value) -> String {
    let mut value = serde_json::json!({
        "id": "r", "model": "m", "status": status, "steps": steps,
    });
    if let (Some(base), Some(extra)) = (value.as_object_mut(), extra.as_object()) {
        for (key, item) in extra {
            base.insert(key.clone(), item.clone());
        }
    }
    value.to_string()
}

#[test]
fn decode_response_json_with_terminal_maps_native_statuses() {
    let function_call = serde_json::json!([{
        "type": "function_call", "id": "c", "name": "f", "arguments": {}
    }]);
    let cases = [
        ("completed", serde_json::json!([]), 0),
        ("requires_action", function_call, 0),
        ("failed", serde_json::json!([]), 1),
        ("cancelled", serde_json::json!([]), 1),
        ("budget_exceeded", serde_json::json!([]), 1),
        ("incomplete", serde_json::json!([]), 1),
    ];
    for (status, steps, losses) in cases {
        let raw = response(status, steps, serde_json::json!({}));
        let (_, terminal, actual_losses) =
            interactions::decode_response_json_with_terminal(&raw, &Config::default()).unwrap();
        assert_eq!(
            terminal,
            Some(make_terminal(
                match status {
                    "completed" => TerminalCategory::Completed,
                    "requires_action" => TerminalCategory::RequiresAction,
                    "failed" => TerminalCategory::Failed,
                    "cancelled" => TerminalCategory::Cancelled,
                    "budget_exceeded" => TerminalCategory::BudgetExceeded,
                    _ => TerminalCategory::Incomplete,
                },
                status
            )),
            "{status}"
        );
        assert_eq!(actual_losses.len(), losses, "{status}");
    }
}

#[test]
fn unknown_status_has_no_companion() {
    let raw = response("future_state", serde_json::json!([]), serde_json::json!({}));
    let (response, terminal, losses) =
        interactions::decode_response_json_with_terminal(&raw, &Config::default()).unwrap();
    assert_eq!(response.stop_reason, StopReason::Other);
    assert_eq!(terminal, None);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnmappedValue);
}

#[test]
fn legacy_entry_is_unchanged() {
    let raw = response("failed", serde_json::json!([]), serde_json::json!({}));
    let (response, losses) = interactions::decode_response_json(&raw, &Config::default()).unwrap();
    assert_eq!(response.stop_reason, StopReason::Other);
    assert_eq!(losses.len(), 1);
}

#[test]
fn explicit_entry_rejects_negative_usage() {
    let raw = response(
        "failed",
        serde_json::json!([]),
        serde_json::json!({"usage": {"total_input_tokens": -1}}),
    );
    assert!(interactions::decode_response_json_with_terminal(&raw, &Config::default()).is_err());
}

fn ir_response(stop: StopReason, content: Vec<oxa_ir::Block>) -> oxa_ir::Response {
    oxa_ir::Response {
        id: "r".to_string(),
        model: "m".to_string(),
        content,
        stop_reason: stop,
        stop_sequence: None,
        usage: oxa_ir::Usage::default(),
        resumption: None,
    }
}

fn text() -> oxa_ir::Block {
    oxa_ir::Block::Text {
        text: "hi".to_string(),
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
        phase: None,
    }
}

fn tool() -> oxa_ir::Block {
    oxa_ir::Block::ToolUse {
        id: "c".to_string(),
        name: "f".to_string(),
        input: "{}".to_string(),
        signature: None,
        native: Vec::new(),
    }
}

#[test]
fn encode_response_json_with_terminal_writes_native_statuses() {
    let cases = [
        (StopReason::EndTurn, vec![text()], "completed", "completed"),
        (
            StopReason::ToolUse,
            vec![tool()],
            "requires_action",
            "requires_action",
        ),
        (StopReason::Other, vec![text()], "failed", "failed"),
        (StopReason::Other, vec![text()], "cancelled", "cancelled"),
        (
            StopReason::Other,
            vec![text()],
            "budget_exceeded",
            "incomplete",
        ),
        (
            StopReason::MaxTokens,
            vec![text()],
            "incomplete",
            "incomplete",
        ),
    ];
    for (stop, content, category, expected) in cases {
        let terminal = match category {
            "completed" => make_terminal(TerminalCategory::Completed, category),
            "requires_action" => make_terminal(TerminalCategory::RequiresAction, category),
            "failed" => make_terminal(TerminalCategory::Failed, category),
            "cancelled" => make_terminal(TerminalCategory::Cancelled, category),
            "budget_exceeded" => make_terminal(TerminalCategory::BudgetExceeded, category),
            _ => make_terminal(TerminalCategory::Incomplete, category),
        };
        let (wire, _) = interactions::encode_response_json_with_terminal(
            &ir_response(stop, content),
            &terminal,
            &Config::default(),
        )
        .unwrap();
        let wire: serde_json::Value = serde_json::from_str(&wire.unwrap()).unwrap();
        assert_eq!(wire["status"], expected);
    }
}

#[test]
fn encode_terminal_refuses_refusal_and_unrepresentable_requires_action() {
    let refusal = make_terminal(TerminalCategory::Refusal, "refusal");
    let (wire, losses) = interactions::encode_response_json_with_terminal(
        &ir_response(
            StopReason::Refusal,
            vec![oxa_ir::Block::Refusal {
                refusal: "no".to_string(),
                category: None,
                native: Vec::new(),
                phase: None,
            }],
        ),
        &refusal,
        &Config::default(),
    )
    .unwrap();
    assert!(wire.is_none());
    assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&refusal)]);

    let terminal = make_terminal(TerminalCategory::RequiresAction, "requires_action");
    assert!(
        interactions::encode_response_json_with_terminal(
            &ir_response(StopReason::ToolUse, vec![text()]),
            &terminal,
            &Config::default(),
        )
        .is_err()
    );
    let custom = oxa_ir::Block::CustomToolUse {
        id: "c".to_string(),
        name: "f".to_string(),
        input: "x".to_string(),
        native: Vec::new(),
    };
    let (wire, losses) = interactions::encode_response_json_with_terminal(
        &ir_response(StopReason::ToolUse, vec![custom]),
        &terminal,
        &Config::default(),
    )
    .unwrap();
    assert!(wire.is_none());
    assert_eq!(losses.len(), 1);
}

#[test]
fn encode_terminal_rejects_negative_usage() {
    let terminal = make_terminal(TerminalCategory::Failed, "failed");
    let mut response = ir_response(StopReason::Other, vec![text()]);
    response.usage.input_tokens = -1;
    assert!(
        interactions::encode_response_json_with_terminal(&response, &terminal, &Config::default(),)
            .is_err()
    );
}

fn stream_delta(stop: StopReason, usage: oxa_ir::Usage) -> oxa_ir::Event {
    oxa_ir::Event::MessageDelta {
        stop_reason: stop,
        stop_sequence: None,
        usage,
        resumption: None,
    }
}

#[test]
fn stream_decoder_terminal_facts_attach_and_stay_optional() {
    let created = serde_json::json!({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}});
    let completed =
        serde_json::json!({"event_type":"interaction.completed","interaction":{"status":"failed"}});
    let mut decoder = interactions::StreamDecoder::with_terminal_facts();
    decoder.feed(&created).unwrap();
    let events = decoder.feed(&completed).unwrap();
    assert!(
        events
            .iter()
            .any(|event| matches!(event, oxa_ir::Event::MessageDelta { .. }))
    );
    assert_eq!(
        decoder.terminal().map(|terminal| terminal.category),
        Some(TerminalCategory::Failed)
    );

    let mut legacy = interactions::StreamDecoder::new();
    legacy.feed(&created).unwrap();
    legacy.feed(&completed).unwrap();
    assert!(legacy.terminal().is_none());
}

#[test]
fn stream_encoder_writes_all_native_terminal_statuses() {
    let cases = [
        (TerminalCategory::Failed, "failed"),
        (TerminalCategory::Cancelled, "cancelled"),
        (TerminalCategory::Incomplete, "incomplete"),
        (TerminalCategory::BudgetExceeded, "incomplete"),
    ];
    for (category, expected) in cases {
        let mut encoder = interactions::StreamEncoder::new();
        encoder
            .apply(&oxa_ir::Event::MessageStart {
                id: "r".into(),
                model: "m".into(),
            })
            .unwrap();
        let terminal = Terminal {
            category,
            native: Some(category.as_str().into()),
        };
        let (events, losses) = encoder
            .apply_with_terminal(
                &stream_delta(StopReason::Other, oxa_ir::Usage::default()),
                Some(&terminal),
            )
            .unwrap();
        assert_eq!(events.len(), 1, "{category:?}");
        assert_eq!(events[0]["interaction"]["status"], expected, "{category:?}");
        assert!(losses.is_empty(), "{category:?}");
    }
}

#[test]
fn stream_encoder_refuses_refusal_and_requires_call_block() {
    let mut encoder = interactions::StreamEncoder::new();
    encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    let terminal = Terminal {
        category: TerminalCategory::Refusal,
        native: Some("refusal".into()),
    };
    let (events, losses) = encoder
        .apply_with_terminal(
            &stream_delta(StopReason::Refusal, oxa_ir::Usage::default()),
            Some(&terminal),
        )
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses.len(), 1);
    assert!(
        encoder
            .apply(&oxa_ir::Event::MessageDone {})
            .unwrap()
            .0
            .is_empty()
    );
    assert!(encoder.apply(&oxa_ir::Event::MessageDone {}).is_err());

    let mut encoder = interactions::StreamEncoder::new();
    encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    let requires = Terminal {
        category: TerminalCategory::RequiresAction,
        native: Some("requires_action".into()),
    };
    assert!(
        encoder
            .apply_with_terminal(
                &stream_delta(StopReason::ToolUse, oxa_ir::Usage::default()),
                Some(&requires)
            )
            .is_err()
    );
    let (events, _) = encoder
        .apply_with_terminal(
            &stream_delta(StopReason::EndTurn, oxa_ir::Usage::default()),
            Some(&Terminal {
                category: TerminalCategory::Completed,
                native: Some("completed".into()),
            }),
        )
        .unwrap();
    assert_eq!(events[0]["interaction"]["status"], "completed");
}

#[test]
fn stream_encoder_refuses_requires_action_with_only_dropped_calls() {
    let mut encoder = interactions::StreamEncoder::new();
    encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    encoder
        .apply(&oxa_ir::Event::ContentBlockStart {
            index: 0,
            block: oxa_ir::Block::CustomToolUse {
                id: "c".into(),
                name: "f".into(),
                input: "x".into(),
                native: Vec::new(),
            },
        })
        .unwrap();
    encoder
        .apply(&oxa_ir::Event::ContentBlockStop { index: 0 })
        .unwrap();
    let terminal = Terminal {
        category: TerminalCategory::RequiresAction,
        native: Some("requires_action".into()),
    };
    let (events, losses) = encoder
        .apply_with_terminal(
            &stream_delta(StopReason::ToolUse, oxa_ir::Usage::default()),
            Some(&terminal),
        )
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
}

#[test]
fn stream_encoder_validates_usage_before_committing() {
    let mut encoder = interactions::StreamEncoder::new();
    encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    let terminal = Terminal {
        category: TerminalCategory::Failed,
        native: Some("failed".into()),
    };
    assert!(
        encoder
            .apply_with_terminal(
                &stream_delta(
                    StopReason::Other,
                    oxa_ir::Usage {
                        input_tokens: -1,
                        ..oxa_ir::Usage::default()
                    }
                ),
                Some(&terminal),
            )
            .is_err()
    );
    let (events, _) = encoder
        .apply_with_terminal(
            &stream_delta(StopReason::Other, oxa_ir::Usage::default()),
            Some(&terminal),
        )
        .unwrap();
    assert_eq!(events.len(), 1);
}

#[test]
fn unknown_response_members_are_audited() {
    let raw = response(
        "completed",
        serde_json::json!([]),
        serde_json::json!({"STATUS": "failed", "vendor": true}),
    );
    let (_, terminal, losses) =
        interactions::decode_response_json_with_terminal(&raw, &Config::default()).unwrap();
    assert_eq!(
        terminal.as_ref().map(|value| value.category),
        Some(TerminalCategory::Completed)
    );
    let paths: Vec<&str> = losses.iter().map(|loss| loss.path.as_str()).collect();
    assert!(paths.contains(&"STATUS"), "losses = {losses:?}");
    assert!(paths.contains(&"vendor"), "losses = {losses:?}");
}
