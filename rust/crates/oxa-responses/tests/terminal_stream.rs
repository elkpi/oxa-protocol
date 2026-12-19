use oxa_ir::{Event, StopReason, TerminalCategory};
use oxa_responses::{Config, StreamDecoder};
use serde_json::Value;

fn event(value: Value) -> oxa_responses::StreamEvent {
    serde_json::from_value(value).expect("stream event")
}

fn created() -> oxa_responses::StreamEvent {
    event(serde_json::json!({
        "type": "response.created",
        "response": {"id": "r", "object": "response", "status": "in_progress", "model": "m", "output": []}
    }))
}

fn failed(status: &str, extra: Value) -> oxa_responses::StreamEvent {
    event(serde_json::json!({
        "type": "response.failed",
        "response": {"id": "r", "object": "response", "status": status, "model": "m", "output": [], "error": extra}
    }))
}

fn delta(events: &[Event]) -> &Event {
    events
        .iter()
        .find(|event| matches!(event, Event::MessageDelta { .. }))
        .expect("message delta")
}

#[test]
fn stream_decoder_with_terminal_facts_attaches_failed() {
    let mut decoder = StreamDecoder::with_terminal_facts(&Config::default());
    decoder.feed(&created()).unwrap();
    let events = decoder
        .feed(&failed(
            "failed",
            serde_json::json!({"code": "server_error", "message": "down"}),
        ))
        .unwrap();
    assert_eq!(
        decoder.terminal().map(|terminal| terminal.category),
        Some(TerminalCategory::Failed)
    );
    assert!(matches!(
        delta(&events),
        Event::MessageDelta {
            stop_reason: StopReason::Other,
            ..
        }
    ));
}

#[test]
fn stream_decoder_legacy_leaves_the_companion_absent() {
    let mut decoder = StreamDecoder::new(&Config::default());
    decoder.feed(&created()).unwrap();
    decoder
        .feed(&failed(
            "failed",
            serde_json::json!({"code": "server_error", "message": "down"}),
        ))
        .unwrap();
    assert!(decoder.terminal().is_none());
}

#[test]
fn default_stream_decoder_keeps_the_legacy_status_projection() {
    let mut decoder = StreamDecoder::new(&Config::default());
    decoder.feed(&created()).unwrap();
    let events = decoder
        .feed(&failed("completed", serde_json::json!(null)))
        .unwrap();
    assert!(matches!(
        delta(&events),
        Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            ..
        }
    ));
    assert!(decoder.terminal().is_none());
    assert!(decoder.losses().is_empty());
}

#[test]
fn terminal_facts_rejects_an_event_type_that_contradicts_its_status() {
    let mut decoder = StreamDecoder::with_terminal_facts(&Config::default());
    decoder.feed(&created()).unwrap();
    assert!(
        decoder
            .feed(&failed("completed", serde_json::json!(null)))
            .is_err()
    );
    assert!(decoder.losses().is_empty());
    let events = decoder
        .feed(&failed(
            "failed",
            serde_json::json!({"code": "server_error", "message": "down"}),
        ))
        .unwrap();
    assert!(matches!(
        delta(&events),
        Event::MessageDelta {
            stop_reason: StopReason::Other,
            ..
        }
    ));
    assert_eq!(
        decoder.terminal().map(|terminal| terminal.category),
        Some(TerminalCategory::Failed)
    );
}

fn refusal_events() -> Vec<oxa_responses::StreamEvent> {
    let item = serde_json::json!({
        "type": "message", "id": "msg", "status": "completed", "role": "assistant",
        "content": [{"type": "refusal", "refusal": "no"}]
    });
    vec![
        created(),
        event(serde_json::json!({
            "type": "response.output_item.added", "output_index": 0,
            "item": {"type": "message", "id": "msg", "status": "in_progress", "role": "assistant", "content": []}
        })),
        event(serde_json::json!({
            "type": "response.content_part.added", "output_index": 0,
            "item_id": "msg", "content_index": 0,
            "part": {"type": "refusal", "refusal": "no"}
        })),
        event(serde_json::json!({
            "type": "response.content_part.done", "output_index": 0,
            "item_id": "msg", "content_index": 0,
            "part": {"type": "refusal", "refusal": "no"}
        })),
        event(serde_json::json!({
            "type": "response.output_item.done", "output_index": 0, "item": item
        })),
        event(serde_json::json!({
            "type": "response.completed",
            "response": {"id": "r", "object": "response", "status": "completed", "model": "m", "output": [item]}
        })),
    ]
}

#[test]
fn explicit_stream_decoder_treats_refusal_content_as_refusal() {
    let mut decoder = StreamDecoder::with_terminal_facts(&Config::default());
    let mut events = Vec::new();
    for event in refusal_events() {
        events.extend(decoder.feed(&event).unwrap());
    }
    assert!(matches!(
        delta(&events),
        Event::MessageDelta {
            stop_reason: StopReason::Refusal,
            ..
        }
    ));
    assert_eq!(
        decoder.terminal().map(|terminal| terminal.category),
        Some(TerminalCategory::Refusal)
    );
}

#[test]
fn default_stream_decoder_keeps_skipping_refusal_content() {
    let mut decoder = StreamDecoder::new(&Config::default());
    let mut events = Vec::new();
    for event in refusal_events() {
        events.extend(decoder.feed(&event).unwrap());
    }
    assert!(matches!(
        delta(&events),
        Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            ..
        }
    ));
    assert!(decoder.terminal().is_none());
}

#[test]
fn rejected_terminal_refusal_content_does_not_poison_retry() {
    let item = serde_json::json!({
        "type": "message", "id": "msg", "status": "completed", "role": "assistant",
        "content": [{"type": "refusal", "refusal": "no"}]
    });
    let mut decoder = StreamDecoder::with_terminal_facts(&Config::default());
    decoder.feed(&created()).unwrap();
    assert!(
        decoder
            .feed(&event(serde_json::json!({
                "type": "response.completed",
                "response": {
                    "id": "r", "object": "response", "status": "completed", "model": "m",
                    "output": [item],
                    "usage": {"input_tokens": -1, "output_tokens": 0}
                }
            })))
            .is_err()
    );
    assert!(decoder.terminal().is_none());
    let events = decoder
        .feed(&event(serde_json::json!({
            "type": "response.completed",
            "response": {
                "id": "r", "object": "response", "status": "completed", "model": "m",
                "output": []
            }
        })))
        .unwrap();
    assert!(matches!(
        delta(&events),
        Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            ..
        }
    ));
    assert_eq!(
        decoder.terminal().map(|terminal| terminal.category),
        Some(TerminalCategory::Completed)
    );
}
