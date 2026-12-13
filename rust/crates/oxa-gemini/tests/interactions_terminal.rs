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
    }
}

fn text() -> oxa_ir::Block {
    oxa_ir::Block::Text {
        text: "hi".to_string(),
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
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
