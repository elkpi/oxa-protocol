//! Anthropic native thinking-signature bindings on the explicit decode
//! entries and the opted-in stream collector (spec/01 §3.10, spec/12,
//! spec/20 §2.6).

use oxa_anthropic::{Config, StreamDecoder};
use oxa_ir::SignatureOrigin;

const RESPONSE_WIRE: &str = r#"{
  "id": "r",
  "model": "m",
  "content": [
    {"type": "thinking", "thinking": "Check", "signature": "ANTH_SIG"},
    {"type": "text", "text": "Warm"}
  ],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 1, "output_tokens": 1}
}"#;

#[test]
fn decode_response_binds_signed_thinking_blocks() {
    let config = Config::default();
    let (response, bindings, losses) =
        oxa_anthropic::decode_response_json_with_signature_bindings(RESPONSE_WIRE, &config)
            .expect("decode");
    assert_eq!(losses.len(), 0);
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].origin, SignatureOrigin::Anthropic);
    assert_eq!(bindings[0].position, oxa_ir::response_signature_ref(0));
    assert_eq!(bindings[0].block_type, "thinking");
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("ANTH_SIG")
    );
    let legacy = oxa_anthropic::decode_response_json(RESPONSE_WIRE, &config).expect("legacy");
    assert_eq!(legacy.0, response);
    assert_eq!(legacy.1.len(), losses.len());
    let rendered = format!("{bindings:?}");
    assert!(
        !rendered.contains("ANTH_SIG"),
        "binding leaked the signature"
    );

    // Unsigned thinking contributes nothing.
    let unsigned = r#"{
      "id": "r", "model": "m",
      "content": [{"type": "thinking", "thinking": "Check"}],
      "stop_reason": "end_turn",
      "usage": {"input_tokens": 1, "output_tokens": 1}
    }"#;
    let (_, bindings, _) =
        oxa_anthropic::decode_response_json_with_signature_bindings(unsigned, &config)
            .expect("decode");
    assert_eq!(bindings, Vec::new());
}

#[test]
fn typed_decode_entry_binds_too() {
    let wire: oxa_anthropic::Response = serde_json::from_str(RESPONSE_WIRE).expect("wire");
    let (_, bindings, _) =
        oxa_anthropic::decode_response_with_signature_bindings(&wire, &Config::default())
            .expect("decode");
    assert_eq!(bindings.len(), 1);
}

#[test]
fn stream_collector_publishes_after_signature_delta_and_stop() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config).with_signature_bindings();
    fn feed(decoder: &mut StreamDecoder, raw: &str) {
        decoder.feed_json(raw).expect("feed");
    }
    feed(
        &mut decoder,
        r#"{"type":"message_start","message":{"id":"r","model":"m","usage":{"input_tokens":1,"output_tokens":0}}}"#,
    );
    feed(
        &mut decoder,
        r#"{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}"#,
    );
    feed(
        &mut decoder,
        r#"{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Check"}}"#,
    );
    // The delta alone publishes nothing (spec/20 §2.6).
    feed(
        &mut decoder,
        r#"{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"ANTH_SIG"}}"#,
    );
    assert!(decoder.signature_bindings().is_empty());
    feed(&mut decoder, r#"{"type":"content_block_stop","index":0}"#);
    let bindings = decoder.signature_bindings();
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].position, oxa_ir::response_signature_ref(0));
    assert_eq!(bindings[0].block_type, "thinking");
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("ANTH_SIG")
    );
    let rendered = format!("{bindings:?}");
    assert!(
        !rendered.contains("ANTH_SIG"),
        "collector leaked the signature"
    );
    feed(
        &mut decoder,
        r#"{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}}"#,
    );
    feed(&mut decoder, r#"{"type":"message_stop"}"#);
    decoder.flush().expect("flush");
    assert_eq!(decoder.signature_bindings().len(), 1);
    assert_eq!(decoder.losses().len(), 0);
}

#[test]
fn typed_feed_and_raw_feed_json_produce_identical_bindings() {
    let config = Config::default();
    let frames = [
        r#"{"type":"message_start","message":{"id":"r","model":"m","usage":{"input_tokens":1,"output_tokens":0}}}"#,
        r#"{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}"#,
        r#"{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"ANTH_SIG"}}"#,
        r#"{"type":"content_block_stop","index":0}"#,
        r#"{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}}"#,
        r#"{"type":"message_stop"}"#,
    ];
    let run = |typed: bool| {
        let mut decoder = StreamDecoder::new(&config).with_signature_bindings();
        let mut events = Vec::new();
        for raw in frames {
            let batch = if typed {
                let event: oxa_anthropic::StreamEvent = serde_json::from_str(raw).expect("event");
                decoder.feed(&event).expect("typed feed")
            } else {
                decoder.feed_json(raw).expect("raw feed")
            };
            events.extend(batch);
        }
        decoder.flush().expect("flush");
        (decoder.signature_bindings(), events.len())
    };
    let (typed_bindings, typed_events) = run(true);
    let (raw_bindings, raw_events) = run(false);
    assert_eq!(typed_events, raw_events);
    assert_eq!(typed_bindings, raw_bindings);
    assert_eq!(typed_bindings.len(), 1);
    assert_eq!(
        typed_bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("ANTH_SIG")
    );
}

#[test]
fn legacy_stream_decoder_collects_nothing() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    for raw in [
        r#"{"type":"message_start","message":{"id":"r","model":"m","usage":{"input_tokens":1,"output_tokens":0}}}"#,
        r#"{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}"#,
        r#"{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"ANTH_SIG"}}"#,
        r#"{"type":"content_block_stop","index":0}"#,
        r#"{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}}"#,
        r#"{"type":"message_stop"}"#,
    ] {
        decoder.feed_json(raw).expect("feed");
    }
    decoder.flush().expect("flush");
    assert_eq!(decoder.signature_bindings(), Vec::new());
}
