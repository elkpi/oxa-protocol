//! Additional Interactions encode/stream behavior at the public boundary.

use oxa_gemini::Config;

#[test]
fn encoder_reports_media_and_signature_losses() {
    let config = Config::default();
    let req: oxa_ir::Request = serde_json::from_str(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image","url":"https://example.invalid/p.png"}]}]}"#,
    )
    .unwrap();
    let (wire, losses) = oxa_gemini::interactions::encode_request_json(&req, &config).unwrap();
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[0].content[1]");
    assert!(matches!(
        losses[0].reason,
        oxa_ir::LossReason::UnsupportedSemantic
    ));
    assert!(
        wire.contains("\"text\":\"hi\"") && !wire.contains("image"),
        "{wire}"
    );

    let resp: oxa_ir::Response = serde_json::from_str(
        r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"text","text":"hi","signature":"SIG"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}"#,
    )
    .unwrap();
    let (wire, losses) = oxa_gemini::interactions::encode_response_json(&resp, &config).unwrap();
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].field, "signature");
    assert!(matches!(
        losses[0].reason,
        oxa_ir::LossReason::UnmappedField
    ));
    assert!(!wire.contains("SIG"), "{wire}");
}

#[test]
fn encoder_rejects_status_call_mismatch() {
    let config = Config::default();
    let custom: oxa_ir::Response = serde_json::from_str(
        r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"custom_tool_use","id":"c","name":"f","input":"x"}],"stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}}"#,
    )
    .unwrap();
    assert!(oxa_gemini::interactions::encode_response_json(&custom, &config).is_err());
    let end_with_call: oxa_ir::Response = serde_json::from_str(
        r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"tool_use","id":"c","name":"f","input":"{}"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}"#,
    )
    .unwrap();
    assert!(oxa_gemini::interactions::encode_response_json(&end_with_call, &config).is_err());
}

#[test]
fn stream_decoder_rejects_signature_ordering() {
    let created = r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#;
    let cases: Vec<Vec<&str>> = vec![
        vec![
            created,
            r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"late"}}"#,
        ],
        vec![
            created,
            r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S1"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S2"}}"#,
        ],
        vec![
            created,
            r#"{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{}"}}"#,
        ],
    ];
    for events in cases {
        let mut decoder = oxa_gemini::interactions::StreamDecoder::new();
        let mut failed = false;
        for event in &events {
            if decoder.feed_json(event).is_err() {
                failed = true;
                break;
            }
        }
        assert!(failed, "expected a structural error for {events:?}");
    }
}

#[test]
fn stream_encoder_rejects_status_call_mismatch() {
    use oxa_ir::{Block, Event, StopReason};
    let start = Event::MessageStart {
        id: "r".into(),
        model: "m".into(),
    };
    let tool = Event::ContentBlockStart {
        index: 0,
        block: Block::ToolUse {
            id: "c".into(),
            name: "f".into(),
            input: "{}".into(),
            signature: None,
            native: Vec::new(),
        },
    };
    let stop = Event::ContentBlockStop { index: 0 };
    let mut encoder = oxa_gemini::interactions::StreamEncoder::new();
    for event in [start.clone(), tool, stop] {
        encoder.apply(&event).unwrap();
    }
    let end = Event::MessageDelta {
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Default::default(),
        resumption: None,
    };
    assert!(encoder.apply(&end).is_err());

    let mut encoder2 = oxa_gemini::interactions::StreamEncoder::new();
    encoder2.apply(&start).unwrap();
    let tool_use = Event::MessageDelta {
        stop_reason: StopReason::ToolUse,
        stop_sequence: None,
        usage: Default::default(),
        resumption: None,
    };
    assert!(encoder2.apply(&tool_use).is_err());
}
