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
