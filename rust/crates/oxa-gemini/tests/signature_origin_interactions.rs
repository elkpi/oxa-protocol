//! Interactions native thought-signature bindings on the explicit decode
//! entry and the opted-in stream collector (spec/01 §3.10, spec/22, spec/20
//! §2.6).

use oxa_gemini::Config;
use oxa_gemini::interactions::{self, StreamDecoder};
use oxa_ir::SignatureOrigin;

const RESPONSE_WIRE: &str = r#"{
  "id": "r",
  "model": "m",
  "status": "completed",
  "steps": [
    {"type": "thought", "summary": [{"type": "text", "text": "Check"}], "signature": "IX_SIG"},
    {"type": "model_output", "content": [{"type": "text", "text": "Warm"}]}
  ],
  "usage": {"total_input_tokens": 1, "total_output_tokens": 1}
}"#;

#[test]
fn decode_response_binds_signed_thought_steps() {
    let config = Config::default();
    let (response, bindings, losses) =
        interactions::decode_response_json_with_signature_bindings(RESPONSE_WIRE, &config)
            .expect("decode");
    assert_eq!(losses.len(), 0);
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].origin, SignatureOrigin::Interactions);
    assert_eq!(bindings[0].position, oxa_ir::response_signature_ref(0));
    assert_eq!(bindings[0].block_type, "thinking");
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("IX_SIG")
    );
    let legacy = interactions::decode_response_json(RESPONSE_WIRE, &config).expect("legacy");
    assert_eq!(legacy.0, response);
    assert_eq!(legacy.1.len(), losses.len());
    let rendered = format!("{bindings:?}");
    assert!(!rendered.contains("IX_SIG"), "binding leaked the signature");
}

#[test]
fn stream_collector_publishes_after_thought_signature_and_stop() {
    let mut decoder = StreamDecoder::with_signature_bindings();
    fn feed(decoder: &mut StreamDecoder, raw: &str) {
        decoder.feed_json(raw).expect("feed");
    }
    feed(
        &mut decoder,
        r#"{"type":"interaction.created","interaction":{"id":"r","model":"m"}}"#,
    );
    feed(
        &mut decoder,
        r#"{"type":"step.start","index":0,"step":{"type":"thought","summary":[]}}"#,
    );
    feed(
        &mut decoder,
        r#"{"type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Check"}}}"#,
    );
    feed(
        &mut decoder,
        r#"{"type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"IX_SIG"}}"#,
    );
    assert!(
        decoder.signature_bindings().is_empty(),
        "the delta alone publishes nothing"
    );
    feed(&mut decoder, r#"{"type":"step.stop","index":0}"#);
    let bindings = decoder.signature_bindings();
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].origin, SignatureOrigin::Interactions);
    assert_eq!(bindings[0].block_type, "thinking");
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("IX_SIG")
    );
    let rendered = format!("{bindings:?}");
    assert!(
        !rendered.contains("IX_SIG"),
        "collector leaked the signature"
    );
}

#[test]
fn legacy_stream_decoder_collects_nothing() {
    let mut decoder = StreamDecoder::new();
    for raw in [
        r#"{"type":"interaction.created","interaction":{"id":"r","model":"m"}}"#,
        r#"{"type":"step.start","index":0,"step":{"type":"thought","summary":[]}}"#,
        r#"{"type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"IX_SIG"}}"#,
        r#"{"type":"step.stop","index":0}"#,
    ] {
        decoder.feed_json(raw).expect("feed");
    }
    assert_eq!(decoder.signature_bindings(), Vec::new());
}
