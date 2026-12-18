//! Gemini signature origin bindings on the explicit decode entries and the
//! opted-in stream collector (spec/01 §3.10, spec/18, spec/20 §2.6).

use oxa_gemini::{Config, StreamDecoder};

fn bindings_wire() -> String {
    // One candidate with a signed text part, a signed thought part, a signed
    // buffered function call, and an unsigned text part.
    r#"{
      "responseId": "r",
      "modelVersion": "m",
      "candidates": [{
        "content": {
          "role": "model",
          "parts": [
            {"text": "Checking", "thoughtSignature": "SIG_TEXT"},
            {"text": "Check", "thought": true, "thoughtSignature": "SIG_THINK"},
            {"functionCall": {"id": "call_1", "name": "weather", "args": {"city":"Paris"}}, "thoughtSignature": "SIG_TOOL"},
            {"text": "plain"}
          ]
        },
        "finishReason": "STOP"
      }]
    }"#
    .to_string()
}

#[test]
fn decode_response_binds_signed_blocks_at_final_positions() {
    let raw = bindings_wire();
    let (response, bindings, losses) =
        oxa_gemini::decode_response_json_with_signature_bindings(&raw, &Config::default())
            .expect("decode");
    assert_eq!(losses.len(), 0);
    // Text, thinking, and the tool call bind; the unsigned part does not.
    assert_eq!(bindings.len(), 3);
    for (index, binding) in bindings.iter().enumerate() {
        assert_eq!(binding.origin, oxa_ir::SignatureOrigin::GenerateContent);
        assert_eq!(
            binding.position,
            oxa_ir::response_signature_ref(index as i64)
        );
    }
    assert_eq!(bindings[0].block_type, "text");
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("SIG_TEXT")
    );
    assert_eq!(bindings[1].block_type, "thinking");
    assert_eq!(bindings[2].block_type, "tool_use");
    assert_eq!(bindings[2].call_id, "call_1");
    assert_eq!(
        bindings[2].call_fingerprint,
        oxa_ir::call_fingerprint("weather", "{\"city\":\"Paris\"}")
    );
    // The IR document itself is unchanged by the explicit entry.
    let legacy = oxa_gemini::decode_response_json(&raw, &Config::default()).expect("legacy decode");
    assert_eq!(legacy.0, response);
    assert_eq!(legacy.1.len(), losses.len());
    let rendered = format!("{bindings:?}");
    assert!(
        !rendered.contains("SIG_TEXT"),
        "binding leaked the signature"
    );
    assert!(
        !rendered.contains("SIG_TOOL"),
        "binding leaked the signature"
    );
}

#[test]
fn typed_decode_response_entry_binds_too() {
    let wire: oxa_gemini::Response = serde_json::from_str(&bindings_wire()).expect("wire");
    let (response, bindings, _losses) =
        oxa_gemini::decode_response_with_signature_bindings(&wire, &Config::default())
            .expect("decode");
    assert_eq!(bindings.len(), 3);
    assert_eq!(response.content.len(), 4);
}

#[test]
fn stream_collector_publishes_buffered_calls_after_stop() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config).with_signature_bindings();
    let chunk = r#"{
      "responseId": "r",
      "modelVersion": "m",
      "candidates": [{
        "content": {"role": "model", "parts": [
          {"text": "Checking", "thoughtSignature": "SIG_TEXT"},
          {"functionCall": {"id": "call_1", "name": "weather", "args": {"city":"Paris"}}, "thoughtSignature": "SIG_TOOL"}
        ]},
        "finishReason": "STOP"
      }]
    }"#;
    let events = decoder.feed_json(chunk).expect("feed");
    // The batch replays the buffered call and closes every block.
    assert!(
        events
            .iter()
            .any(|event| matches!(event, oxa_ir::Event::ContentBlockStop { .. })),
        "test setup expects a stop in the first batch"
    );
    let bindings = decoder.signature_bindings();
    assert_eq!(bindings.len(), 2, "text signature + buffered call");
    let call = bindings
        .iter()
        .find(|binding| binding.block_type == "tool_use")
        .expect("tool binding");
    assert_eq!(call.origin, oxa_ir::SignatureOrigin::GenerateContent);
    assert_eq!(call.call_id, "call_1");
    assert_eq!(
        call.call_fingerprint,
        oxa_ir::call_fingerprint("weather", "{\"city\":\"Paris\"}")
    );
    let text = bindings
        .iter()
        .find(|binding| binding.block_type == "text")
        .expect("text binding");
    assert_eq!(
        text.signature_fingerprint,
        oxa_ir::signature_fingerprint("SIG_TEXT")
    );
    let rendered = format!("{bindings:?}");
    assert!(
        !rendered.contains("SIG_TOOL"),
        "collector leaked the signature"
    );

    // Flush stays clean and adds nothing.
    decoder.flush().expect("flush");
    assert_eq!(decoder.signature_bindings().len(), 2);
    assert_eq!(decoder.losses().len(), 0);
}

#[test]
fn stream_collector_publishes_signature_delta_thoughts() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config).with_signature_bindings();
    let chunk = r#"{
      "responseId": "r",
      "modelVersion": "m",
      "candidates": [{
        "content": {"role": "model", "parts": [
          {"text": "Check", "thought": true, "thoughtSignature": "SIG_THINK"}
        ]},
        "finishReason": "STOP"
      }]
    }"#;
    decoder.feed_json(chunk).expect("feed");
    let bindings = decoder.signature_bindings();
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].block_type, "thinking");
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("SIG_THINK")
    );
}

#[test]
fn legacy_stream_decoder_collects_nothing() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    let chunk = r#"{
      "responseId": "r",
      "modelVersion": "m",
      "candidates": [{
        "content": {"role": "model", "parts": [
          {"functionCall": {"id": "call_1", "name": "weather", "args": {}}, "thoughtSignature": "SIG_TOOL"}
        ]},
        "finishReason": "STOP"
      }]
    }"#;
    decoder.feed_json(chunk).expect("feed");
    assert_eq!(decoder.signature_bindings(), Vec::new());
}

#[test]
fn failed_batch_publishes_no_binding_and_no_replay() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config).with_signature_bindings();
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x"}]}}]}"#,
        )
        .expect("first");
    let error = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"weather","args":{}},"thoughtSignature":"SIG_TOOL"},{"functionCall":{"id":"call_1","name":"weather","args":{}}}]}}]}"#,
        )
        .unwrap_err();
    assert!(error.to_string().contains("duplicate"), "{error}");
    let before = decoder.signature_bindings().len();
    let events = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}"#,
        )
        .expect("terminal");
    decoder.flush().expect("flush");
    // The call buffered by the failed batch must not replay, and nothing
    // from it may publish a binding (spec/20 §2.6).
    let signed = events.iter().any(|event| {
        matches!(
            event,
            oxa_ir::Event::ContentBlockStart {
                block: oxa_ir::Block::ToolUse {
                    signature: Some(_),
                    ..
                },
                ..
            }
        )
    });
    assert!(!signed, "failed batch replayed a signed call");
    assert_eq!(before, 0);
    assert_eq!(decoder.signature_bindings().len(), 0);
    assert_eq!(decoder.losses().len(), 0);
}

#[test]
fn failed_batch_can_be_retried() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config).with_signature_bindings();
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x"}]}}]}"#,
        )
        .expect("first");
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"weather","args":{}},"thoughtSignature":"SIG_TOOL"},{"functionCall":{"id":"call_1","name":"weather","args":{}}}]}}]}"#,
        )
        .unwrap_err();
    // The corrected batch replays exactly one signed call.
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"weather","args":{}},"thoughtSignature":"SIG_TOOL"}]}}]}"#,
        )
        .expect("retry");
    let events = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}"#,
        )
        .expect("terminal");
    decoder.flush().expect("flush");
    let signed = events
        .iter()
        .filter(|event| {
            matches!(
                event,
                oxa_ir::Event::ContentBlockStart {
                    block: oxa_ir::Block::ToolUse { .. },
                    ..
                }
            )
        })
        .count();
    assert_eq!(signed, 1, "exactly one replayed call");
    assert_eq!(decoder.signature_bindings().len(), 1);
    assert_eq!(decoder.losses().len(), 0);
}
