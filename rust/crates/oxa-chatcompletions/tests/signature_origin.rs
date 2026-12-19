//! Chat Completions compat-channel signature bindings: bindings exist only
//! under an explicit expected origin (spec/01 §3.10, spec/10 N-CC-18, spec/20
//! §2.6).

use oxa_chatcompletions::{Config, StreamDecoder};
use oxa_ir::SignatureOrigin;

const RESPONSE_WIRE: &str = r#"{
  "id": "c",
  "model": "m",
  "choices": [{
    "index": 0,
    "message": {
      "role": "assistant",
      "tool_calls": [{
        "id": "call_1",
        "type": "function",
        "function": {"name": "weather", "arguments": "{\"city\":\"Paris\"}"},
        "extra_content": {"google": {"thought_signature": "SIG_TOOL"}}
      }]
    },
    "finish_reason": "tool_calls"
  }]
}"#;

#[test]
fn decode_bindings_require_a_declaration() {
    let config = Config::default();
    // Declared compat channel: the binding marks the declared protocol.
    let (response, bindings, losses) =
        oxa_chatcompletions::decode_response_json_with_signature_bindings(
            RESPONSE_WIRE,
            &config,
            Some(SignatureOrigin::GenerateContent),
        )
        .expect("declared decode");
    assert_eq!(losses.len(), 0);
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].origin, SignatureOrigin::GenerateContent);
    assert_eq!(bindings[0].position, oxa_ir::response_signature_ref(0));
    assert_eq!(bindings[0].block_type, "tool_use");
    assert_eq!(bindings[0].call_id, "call_1");
    assert_eq!(
        bindings[0].call_fingerprint,
        oxa_ir::call_fingerprint("weather", "{\"city\":\"Paris\"}")
    );
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("SIG_TOOL")
    );

    // No declaration: signatures stay in IR but bind to nothing.
    let undeclared = oxa_chatcompletions::decode_response_json_with_signature_bindings(
        RESPONSE_WIRE,
        &config,
        None,
    )
    .expect("undeclared decode");
    assert_eq!(undeclared.1, Vec::new());
    assert_eq!(undeclared.0, response, "IR is identical either way");

    // A declaration only labels provenance; any valid origin is honored.
    let foreign = oxa_chatcompletions::decode_response_json_with_signature_bindings(
        RESPONSE_WIRE,
        &config,
        Some(SignatureOrigin::Interactions),
    )
    .expect("foreign decode");
    assert_eq!(foreign.1.len(), 1);
    assert_eq!(foreign.1[0].origin, SignatureOrigin::Interactions);

    let rendered = format!("{bindings:?}");
    assert!(
        !rendered.contains("SIG_TOOL"),
        "binding leaked the signature"
    );
}

#[test]
fn typed_decode_entry_binds_under_declaration() {
    let wire: oxa_chatcompletions::Response = serde_json::from_str(RESPONSE_WIRE).expect("wire");
    let (_, bindings, _) = oxa_chatcompletions::decode_response_with_signature_bindings(
        &wire,
        &Config::default(),
        Some(SignatureOrigin::GenerateContent),
    )
    .expect("decode");
    assert_eq!(bindings.len(), 1);
}

#[test]
fn stream_bindings_publish_at_flush_with_fragments_in_order() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config)
        .with_signature_bindings()
        .with_expected_signature_origin(SignatureOrigin::GenerateContent);
    let first = r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\": \"Pa"}}]}}]}"#;
    let second = r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ris\"}"}}]}}]}"#;
    let third = r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]},"finish_reason":"tool_calls"}]}"#;

    decoder.feed_json(first).expect("first");
    assert!(
        decoder.signature_bindings().is_empty(),
        "nothing before the tool block stop"
    );
    decoder.feed_json(second).expect("second");
    assert!(decoder.signature_bindings().is_empty());
    decoder.feed_json(third).expect("third");
    assert!(
        decoder.signature_bindings().is_empty(),
        "the tool block publishes only at flush"
    );
    assert_eq!(decoder.losses().len(), 0);

    let events = decoder.flush().expect("flush");
    let bindings = decoder.signature_bindings();
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].origin, SignatureOrigin::GenerateContent);
    assert_eq!(
        bindings[0].call_fingerprint,
        // The fingerprint covers the complete concatenated argument text,
        // spaces included, exactly as the decoder replayed it.
        oxa_ir::call_fingerprint("weather", "{\"city\": \"Paris\"}")
    );
    assert_eq!(
        bindings[0].signature_fingerprint,
        oxa_ir::signature_fingerprint("SIG_TOOL")
    );
    // The replayed events carry the complete input and the stop.
    assert!(events.iter().any(|event| matches!(
        event,
        oxa_ir::Event::ContentBlockStart {
            block: oxa_ir::Block::ToolUse { .. },
            ..
        }
    )));
}

#[test]
fn stream_without_declaration_collects_nothing() {
    let config = Config::default();
    let chunks = [
        r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}"#,
        r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]},"finish_reason":"tool_calls"}]}"#,
    ];
    // Collect enabled but no declaration: no bindings.
    let mut collect_only = StreamDecoder::new(&config).with_signature_bindings();
    for chunk in chunks {
        collect_only.feed_json(chunk).expect("feed");
    }
    collect_only.flush().expect("flush");
    assert_eq!(collect_only.signature_bindings(), Vec::new());

    // Legacy decoder: same empty result, no options needed.
    let mut legacy = StreamDecoder::new(&config);
    for chunk in chunks {
        legacy.feed_json(chunk).expect("feed");
    }
    legacy.flush().expect("flush");
    assert_eq!(legacy.signature_bindings(), Vec::new());
}

#[test]
fn failed_batch_replay_stays_unsigned() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config)
        .with_signature_bindings()
        .with_expected_signature_origin(oxa_ir::SignatureOrigin::GenerateContent);
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}"#,
        )
        .expect("first");
    // The chunk both records a signature and conflicts on the ID: the whole
    // batch must commit nothing (spec/20 §2.6).
    let error = decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}},{"index":0,"id":"different"}]}}]}"#,
        )
        .unwrap_err();
    assert!(error.to_string().contains("conflicting"), "{error}");
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}"#,
        )
        .expect("finish");
    let events = decoder.flush().expect("flush");
    let signature = events.iter().find_map(|event| match event {
        oxa_ir::Event::ContentBlockStart {
            block: oxa_ir::Block::ToolUse { signature, .. },
            ..
        } => Some(signature.clone()),
        _ => None,
    });
    assert_eq!(signature, Some(None), "the replayed call stays unsigned");
    assert_eq!(decoder.signature_bindings(), Vec::new());
    assert_eq!(decoder.losses().len(), 0);
}

#[test]
fn duplicate_finish_reason_rolls_back_and_retries() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config)
        .with_signature_bindings()
        .with_expected_signature_origin(oxa_ir::SignatureOrigin::GenerateContent);
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}"#,
        )
        .expect("first");
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}"#,
        )
        .expect("finish");
    // The signature arrives with a duplicate finish_reason: nothing commits.
    let error = decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]}}]}"#,
        )
        .unwrap_err();
    assert!(
        error.to_string().contains("duplicate finish_reason"),
        "{error}"
    );
    // The retried signature chunk commits cleanly; the committed finish from
    // the earlier chunk still stands, so no second finish is fed.
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]}}]}"#,
        )
        .expect("retry");
    let events = decoder.flush().expect("flush");
    let signed = events
        .iter()
        .filter(|event| {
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
        })
        .count();
    assert_eq!(signed, 1, "exactly one signed replay after the retry");
    assert_eq!(decoder.signature_bindings().len(), 1);
    assert_eq!(decoder.losses().len(), 0);
}

#[test]
fn failed_batch_leaves_no_ghost_loss_in_losses() {
    let config = Config::default();
    // The failed chunk records one loss (unsupported tool type) before an
    // out-of-range index fails it; a prior read initializes the visible cache.
    for read_before in [true, false] {
        let mut decoder = StreamDecoder::new(&config)
            .with_signature_bindings()
            .with_expected_signature_origin(oxa_ir::SignatureOrigin::GenerateContent);
        decoder
            .feed_json(
                r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}"#,
            )
            .expect("declare");
        if read_before {
            assert_eq!(decoder.losses().len(), 0);
        }
        let error = decoder
            .feed_json(
                r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":1,"type":"mystery"},{"index":5,"id":"x"}]}}]}"#,
            )
            .unwrap_err();
        assert!(
            error.to_string().contains("consecutive"),
            "read_before={read_before}: {error}"
        );
        assert_eq!(
            decoder.losses().len(),
            0,
            "read_before={read_before}: failed batch left a ghost loss"
        );
        assert_eq!(decoder.losses_since().len(), 0, "read_before={read_before}");
        decoder
            .feed_json(
                r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}"#,
            )
            .expect("finish");
        let events = decoder.flush().expect("flush");
        assert!(events.iter().any(|event| matches!(
            event,
            oxa_ir::Event::ContentBlockStart {
                block: oxa_ir::Block::ToolUse { .. },
                ..
            }
        )));
        assert_eq!(decoder.losses().len(), 0, "read_before={read_before}");
    }
}

#[test]
fn staged_extension_rolls_back_when_the_binding_chunk_fails() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config)
        .with_signature_bindings()
        .with_expected_signature_origin(oxa_ir::SignatureOrigin::GenerateContent);
    // The signature arrives before the slot binds, staging one extension.
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","extra_content":{"google":{"thought_signature":"T"}}}]}}]}"#,
        )
        .expect("staged");
    // The binding chunk also fails; the staged extension must survive intact.
    let error = decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"f","arguments":"{}"}},{"index":5,"id":"x"}]}}]}"#,
        )
        .unwrap_err();
    assert!(error.to_string().contains("consecutive"), "{error}");
    // A clean binding chunk still carries the signature through to Flush.
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"f","arguments":"{}"}}]}}]}"#,
        )
        .expect("bind");
    decoder
        .feed_json(
            r#"{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}"#,
        )
        .expect("finish");
    let events = decoder.flush().expect("flush");
    let signed = events
        .iter()
        .filter(|event| {
            matches!(
                event,
                oxa_ir::Event::ContentBlockStart {
                    block: oxa_ir::Block::ToolUse {
                        signature: Some(signature),
                        ..
                    },
                    ..
                } if signature == "T"
            )
        })
        .count();
    assert_eq!(signed, 1, "the staged signature must replay once");
    assert_eq!(decoder.signature_bindings().len(), 1);
}
