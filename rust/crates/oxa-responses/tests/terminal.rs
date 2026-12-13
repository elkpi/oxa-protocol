use oxa_ir::{StopReason, Terminal, TerminalCategory};
use oxa_responses::{
    Config, Response, decode_response, decode_response_json_with_terminal,
    decode_response_with_terminal,
};

fn wire(value: serde_json::Value) -> Response {
    serde_json::from_value(value).expect("wire response")
}

fn response(status: &str, extra: serde_json::Value) -> Response {
    let mut value = serde_json::json!({
        "id": "r",
        "object": "response",
        "status": status,
        "model": "m",
        "output": [],
    });
    if let (Some(base), Some(extra)) = (value.as_object_mut(), extra.as_object()) {
        for (key, item) in extra {
            base.insert(key.clone(), item.clone());
        }
    }
    wire(value)
}

fn make_terminal(category: TerminalCategory, native: Option<&str>) -> Terminal {
    Terminal {
        category,
        native: native.map(str::to_string),
    }
}

#[test]
fn decode_response_with_terminal_maps_native_statuses() {
    let cases = [
        (
            "completed",
            serde_json::json!({}),
            StopReason::EndTurn,
            make_terminal(TerminalCategory::Completed, Some("completed")),
            0,
        ),
        (
            "completed",
            serde_json::json!({"output": [{
                "type": "function_call", "id": "fc", "call_id": "c", "name": "f", "arguments": "{}"
            }]}),
            StopReason::ToolUse,
            make_terminal(TerminalCategory::RequiresAction, Some("completed")),
            0,
        ),
        (
            "incomplete",
            serde_json::json!({"incomplete_details": {"reason": "max_output_tokens"}}),
            StopReason::MaxTokens,
            make_terminal(TerminalCategory::Incomplete, Some("max_output_tokens")),
            0,
        ),
        (
            "incomplete",
            serde_json::json!({"incomplete_details": {"reason": "content_filter"}}),
            StopReason::Other,
            make_terminal(TerminalCategory::Incomplete, Some("content_filter")),
            1,
        ),
        (
            "incomplete",
            serde_json::json!({"incomplete_details": {"reason": "future_reason"}}),
            StopReason::Other,
            make_terminal(TerminalCategory::Incomplete, None),
            1,
        ),
        (
            "failed",
            serde_json::json!({"error": {"code": "refusal", "message": "no"}}),
            StopReason::Refusal,
            make_terminal(TerminalCategory::Refusal, Some("refusal")),
            0,
        ),
        (
            "completed",
            serde_json::json!({"output": [{
                "type": "message", "content": [{"type": "refusal", "refusal": "no"}]
            }]}),
            StopReason::Refusal,
            make_terminal(TerminalCategory::Refusal, Some("refusal")),
            0,
        ),
        (
            "failed",
            serde_json::json!({"error": {"code": "server_error", "message": "down"}}),
            StopReason::Other,
            make_terminal(TerminalCategory::Failed, Some("failed")),
            1,
        ),
        (
            "failed",
            serde_json::json!({}),
            StopReason::Other,
            make_terminal(TerminalCategory::Failed, Some("failed")),
            1,
        ),
    ];
    for (status, extra, stop, terminal, losses) in cases {
        let (response, actual_terminal, actual_losses) =
            decode_response_with_terminal(&response(status, extra), &Config::default()).unwrap();
        assert_eq!(response.stop_reason, stop, "{status}");
        assert_eq!(actual_terminal, Some(terminal), "{status}");
        assert_eq!(actual_losses.len(), losses, "{status}");
    }
}

#[test]
fn unknown_status_is_lossy_only_on_the_explicit_entry() {
    let wire = response("queued", serde_json::json!({}));
    assert!(decode_response(&wire, &Config::default()).is_err());
    let (response, terminal, losses) =
        decode_response_with_terminal(&wire, &Config::default()).unwrap();
    assert_eq!(response.stop_reason, StopReason::Other);
    assert_eq!(terminal, None);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "status");
    assert_eq!(losses[0].field, "status");
}

#[test]
fn decode_response_json_with_terminal_delegates() {
    let (_, terminal, _) = decode_response_json_with_terminal(
        r#"{"id":"r","object":"response","status":"completed","model":"m","output":[]}"#,
        &Config::default(),
    )
    .unwrap();
    assert_eq!(
        terminal,
        Some(make_terminal(
            TerminalCategory::Completed,
            Some("completed")
        ))
    );
}

#[test]
fn explicit_failed_with_refusal_content_is_refusal_but_default_is_unchanged() {
    let wire = response(
        "failed",
        serde_json::json!({
            "output": [{
                "type": "message",
                "content": [{"type": "refusal", "refusal": "no"}]
            }]
        }),
    );
    let (explicit, terminal, _) = decode_response_with_terminal(&wire, &Config::default()).unwrap();
    assert_eq!(explicit.stop_reason, StopReason::Refusal);
    assert_eq!(
        terminal,
        Some(make_terminal(TerminalCategory::Refusal, Some("refusal")))
    );
    let (default, _) = decode_response(&wire, &Config::default()).unwrap();
    assert_eq!(default.stop_reason, StopReason::Other);
}
