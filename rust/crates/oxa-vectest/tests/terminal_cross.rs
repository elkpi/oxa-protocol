//! Cross-face terminal conversion regressions. Face-to-face composition lives
//! only in this test crate; the libraries keep the hub-and-spoke boundary.

use oxa_ir::{Event, StopReason, Terminal, TerminalCategory, Usage};
use serde_json::Value;

fn terminal(category: TerminalCategory, native: Option<&str>) -> Terminal {
    Terminal {
        category,
        native: native.map(str::to_string),
    }
}

fn interactions_wire(status: &str, steps: Value) -> String {
    serde_json::json!({
        "id": "r", "model": "m", "status": status, "steps": steps,
    })
    .to_string()
}

fn responses_event(value: Value) -> oxa_responses::StreamEvent {
    serde_json::from_value(value).expect("responses stream event")
}

fn responses_created() -> oxa_responses::StreamEvent {
    responses_event(serde_json::json!({
        "type": "response.created",
        "response": {"id": "r", "object": "response", "status": "in_progress", "model": "m", "output": []}
    }))
}

fn interactions_failed_stream() -> (Vec<Event>, Option<Terminal>) {
    let mut decoder = oxa_gemini::interactions::StreamDecoder::with_terminal_facts();
    let mut events = Vec::new();
    for raw in [
        r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#,
        r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#,
        r#"{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"hi"}}"#,
        r#"{"event_type":"interaction.completed","interaction":{"status":"failed"}}"#,
    ] {
        events.extend(decoder.feed_json(raw).unwrap());
    }
    (events, decoder.terminal().cloned())
}

fn replay_to_responses(
    ir_events: &[Event],
    terminal: Option<&Terminal>,
) -> (Vec<oxa_responses::StreamEvent>, Vec<oxa_ir::Loss>) {
    let mut encoder = oxa_responses::StreamEncoder::new(&oxa_responses::Config::default());
    let mut events = Vec::new();
    let mut losses = Vec::new();
    for event in ir_events {
        let applied = if matches!(event, Event::MessageDelta { .. }) {
            encoder.apply_with_terminal(event, terminal)
        } else {
            encoder.apply(event)
        };
        let (mut produced, mut produced_losses) = applied.unwrap();
        events.append(&mut produced);
        losses.append(&mut produced_losses);
    }
    (events, losses)
}

#[test]
fn interactions_failed_text_stream_becomes_response_failed() {
    let (ir_events, terminal) = interactions_failed_stream();
    let (events, losses) = replay_to_responses(&ir_events, terminal.as_ref());
    assert!(losses.is_empty());
    assert!(
        events
            .iter()
            .any(|event| event.kind == "response.output_text.delta"
                && event.delta.as_deref() == Some("hi"))
    );
    assert!(events.iter().any(|event| event.kind == "response.failed"));
}

#[test]
fn interactions_cancelled_text_stream_keeps_text_and_reports_status_loss() {
    let mut decoder = oxa_gemini::interactions::StreamDecoder::with_terminal_facts();
    let mut ir_events = Vec::new();
    for raw in [
        r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#,
        r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#,
        r#"{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"hi"}}"#,
        r#"{"event_type":"interaction.completed","interaction":{"status":"cancelled"}}"#,
    ] {
        ir_events.extend(decoder.feed_json(raw).unwrap());
    }
    let (events, losses) = replay_to_responses(&ir_events, decoder.terminal());
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "response.status");
    assert!(
        events
            .iter()
            .any(|event| event.kind == "response.output_text.delta")
    );
    assert!(
        !events
            .iter()
            .any(|event| event.kind == "response.failed" || event.kind == "response.completed")
    );
}

fn responses_refusal_events() -> Vec<oxa_responses::StreamEvent> {
    let item = serde_json::json!({
        "type": "message", "id": "msg", "status": "completed", "role": "assistant",
        "content": [{"type": "refusal", "refusal": "no"}]
    });
    vec![
        responses_created(),
        responses_event(serde_json::json!({
            "type": "response.output_item.added", "output_index": 0,
            "item": {"type": "message", "id": "msg", "status": "in_progress", "role": "assistant", "content": []}
        })),
        responses_event(serde_json::json!({
            "type": "response.content_part.added", "output_index": 0,
            "item_id": "msg", "content_index": 0,
            "part": {"type": "refusal", "refusal": "no"}
        })),
        responses_event(serde_json::json!({
            "type": "response.content_part.done", "output_index": 0,
            "item_id": "msg", "content_index": 0,
            "part": {"type": "refusal", "refusal": "no"}
        })),
        responses_event(serde_json::json!({
            "type": "response.output_item.done", "output_index": 0, "item": item
        })),
        responses_event(serde_json::json!({
            "type": "response.completed",
            "response": {"id": "r", "object": "response", "status": "completed", "model": "m", "output": [item]}
        })),
    ]
}

#[test]
fn responses_refusal_stream_writes_no_interaction_completed() {
    let mut decoder =
        oxa_responses::StreamDecoder::with_terminal_facts(&oxa_responses::Config::default());
    let mut ir_events = Vec::new();
    for event in responses_refusal_events() {
        ir_events.extend(decoder.feed(&event).unwrap());
    }
    assert_eq!(
        decoder.terminal().map(|terminal| terminal.category),
        Some(TerminalCategory::Refusal)
    );

    let mut encoder = oxa_gemini::interactions::StreamEncoder::new();
    let mut events = Vec::new();
    let mut losses = Vec::new();
    for event in &ir_events {
        let applied = if matches!(event, Event::MessageDelta { .. }) {
            encoder.apply_with_terminal(event, decoder.terminal())
        } else {
            encoder.apply(event)
        };
        let (mut produced, mut produced_losses) = applied.unwrap();
        events.append(&mut produced);
        losses.append(&mut produced_losses);
    }
    assert!(
        !events
            .iter()
            .any(|event| event["event_type"] == "interaction.completed")
    );
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "response.status");
}

#[test]
fn interactions_failed_document_becomes_failed_response_with_output() {
    let raw = interactions_wire(
        "failed",
        serde_json::json!([{
            "type": "model_output",
            "content": [{"type": "text", "text": "hi"}]
        }]),
    );
    let (response, terminal, _) = oxa_gemini::interactions::decode_response_json_with_terminal(
        &raw,
        &oxa_gemini::Config::default(),
    )
    .unwrap();
    let (wire, losses) = oxa_responses::encode_response_with_terminal(
        &response,
        &terminal.unwrap(),
        &oxa_responses::Config::default(),
    )
    .unwrap();
    let wire = wire.unwrap();
    assert!(losses.is_empty());
    assert_eq!(wire.status, "failed");
    assert!(!wire.output.is_empty());
}

#[test]
fn responses_failed_document_becomes_failed_interaction() {
    let raw = serde_json::json!({
        "id": "r", "object": "response", "status": "failed", "model": "m",
        "output": [{
            "type": "message", "id": "msg", "status": "completed", "role": "assistant",
            "content": [{"type": "text", "text": "hi"}]
        }],
        "error": {"code": "server_error", "message": "down"}
    });
    let wire: oxa_responses::Response = serde_json::from_value(raw).unwrap();
    let (response, terminal, _) =
        oxa_responses::decode_response_with_terminal(&wire, &oxa_responses::Config::default())
            .unwrap();
    let (encoded, _) = oxa_gemini::interactions::encode_response_json_with_terminal(
        &response,
        &terminal.unwrap(),
        &oxa_gemini::Config::default(),
    )
    .unwrap();
    let encoded: Value = serde_json::from_str(&encoded.unwrap()).unwrap();
    assert_eq!(encoded["status"], "failed");
}

#[test]
fn interactions_budget_exceeded_has_no_chat_document() {
    let raw = interactions_wire("budget_exceeded", serde_json::json!([]));
    let (response, terminal, _) = oxa_gemini::interactions::decode_response_json_with_terminal(
        &raw,
        &oxa_gemini::Config::default(),
    )
    .unwrap();
    let terminal = terminal.unwrap();
    assert_eq!(terminal.category, TerminalCategory::BudgetExceeded);
    let (wire, losses) = oxa_chatcompletions::encode_response_with_terminal(
        &response,
        &terminal,
        &oxa_chatcompletions::Config::default(),
    )
    .unwrap();
    assert!(wire.is_none());
    assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
}

#[test]
fn responses_tool_call_document_becomes_requires_action_interaction() {
    let raw = serde_json::json!({
        "id": "r", "object": "response", "status": "completed", "model": "m",
        "output": [{
            "type": "function_call", "id": "fc", "call_id": "c",
            "name": "f", "arguments": "{}"
        }]
    });
    let wire: oxa_responses::Response = serde_json::from_value(raw).unwrap();
    let (response, terminal, _) =
        oxa_responses::decode_response_with_terminal(&wire, &oxa_responses::Config::default())
            .unwrap();
    assert_eq!(response.stop_reason, StopReason::ToolUse);
    let terminal = terminal.unwrap();
    assert_eq!(terminal.category, TerminalCategory::RequiresAction);
    let (encoded, losses) = oxa_gemini::interactions::encode_response_json_with_terminal(
        &response,
        &terminal,
        &oxa_gemini::Config::default(),
    )
    .unwrap();
    assert!(losses.is_empty());
    let encoded: Value = serde_json::from_str(&encoded.unwrap()).unwrap();
    assert_eq!(encoded["status"], "requires_action");
    assert_eq!(encoded["steps"][0]["type"], "function_call");
}

#[test]
fn responses_refusal_document_has_no_interaction_document() {
    let raw = serde_json::json!({
        "id": "r", "object": "response", "status": "failed", "model": "m",
        "output": [],
        "error": {"code": "refusal", "message": "no"}
    });
    let wire: oxa_responses::Response = serde_json::from_value(raw).unwrap();
    let (response, terminal, _) =
        oxa_responses::decode_response_with_terminal(&wire, &oxa_responses::Config::default())
            .unwrap();
    let terminal = terminal.unwrap();
    assert_eq!(terminal.category, TerminalCategory::Refusal);
    let (encoded, losses) = oxa_gemini::interactions::encode_response_json_with_terminal(
        &response,
        &terminal,
        &oxa_gemini::Config::default(),
    )
    .unwrap();
    assert!(encoded.is_none());
    assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
}

#[test]
fn responses_incomplete_reason_round_trips_on_the_same_face() {
    let raw = serde_json::json!({
        "id": "r", "object": "response", "status": "incomplete", "model": "m",
        "output": [], "incomplete_details": {"reason": "max_output_tokens"}
    });
    let wire: oxa_responses::Response = serde_json::from_value(raw).unwrap();
    let (response, terminal, _) =
        oxa_responses::decode_response_with_terminal(&wire, &oxa_responses::Config::default())
            .unwrap();
    assert_eq!(response.stop_reason, StopReason::MaxTokens);
    let terminal = terminal.unwrap();
    let (encoded, _) = oxa_responses::encode_response_with_terminal(
        &response,
        &terminal,
        &oxa_responses::Config::default(),
    )
    .unwrap();
    let encoded = encoded.unwrap();
    assert_eq!(encoded.status, "incomplete");
    assert_eq!(
        encoded.incomplete_details.unwrap().reason,
        "max_output_tokens"
    );
}

#[test]
fn interactions_unknown_status_has_no_companion_and_one_unmapped_loss() {
    let raw = interactions_wire("future_state", serde_json::json!([]));
    let (_, terminal, losses) = oxa_gemini::interactions::decode_response_json_with_terminal(
        &raw,
        &oxa_gemini::Config::default(),
    )
    .unwrap();
    assert!(terminal.is_none());
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnmappedValue);
}

fn stream_delta(stop: StopReason) -> Event {
    Event::MessageDelta {
        stop_reason: stop,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    }
}

#[test]
fn chat_terminal_mismatch_is_retryable() {
    let mut encoder =
        oxa_chatcompletions::StreamEncoder::new(&oxa_chatcompletions::Config::default());
    encoder
        .apply(&Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    let failed = terminal(TerminalCategory::Failed, Some("failed"));
    assert!(
        encoder
            .apply_with_terminal(&stream_delta(StopReason::EndTurn), Some(&failed))
            .is_err()
    );
    let (events, losses) = encoder
        .apply_with_terminal(&stream_delta(StopReason::Other), Some(&failed))
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses.len(), 1);
    assert!(encoder.apply(&Event::MessageDone {}).unwrap().0.is_empty());
}

#[test]
fn anthropic_terminal_mismatch_is_retryable() {
    let mut encoder = oxa_anthropic::StreamEncoder::new(&oxa_anthropic::Config::default());
    encoder
        .apply(&Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    let failed = terminal(TerminalCategory::Failed, Some("failed"));
    assert!(
        encoder
            .apply_with_terminal(&stream_delta(StopReason::EndTurn), Some(&failed))
            .is_err()
    );
    let (events, losses) = encoder
        .apply_with_terminal(&stream_delta(StopReason::Other), Some(&failed))
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses.len(), 1);
    assert!(encoder.apply(&Event::MessageDone {}).unwrap().0.is_empty());
}

#[test]
fn interactions_early_eof_fails_flush() {
    let mut decoder = oxa_gemini::interactions::StreamDecoder::with_terminal_facts();
    decoder
        .feed_json(r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#)
        .unwrap();
    decoder
        .feed_json(r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#)
        .unwrap();
    assert!(decoder.flush().is_err());
}
