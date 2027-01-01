//! Shared grounding web-citation fixture (P2a).

use std::path::Path;

use oxa_gemini::Config as GeminiConfig;
use oxa_ir::{Event, EventStream, Loss, WebCitation};
use oxa_responses::Config as ResponsesConfig;
use serde_json::{Value, json};

fn fixture_value(root: &Path) -> Value {
    let text = std::fs::read_to_string(
        root.join("testdata")
            .join("grounding-citations")
            .join("cases.json"),
    )
    .expect("read grounding citations fixture");
    serde_json::from_str(&text).expect("parse fixture")
}

fn citation_json(citations: &[WebCitation]) -> Value {
    Value::Array(
        citations
            .iter()
            .map(|citation| {
                json!({
                    "block_index": citation.block_index,
                    "url": citation.url,
                    "title": citation.title,
                    "start_index": citation.start_index,
                    "end_index": citation.end_index,
                })
            })
            .collect(),
    )
}

fn loss_keys(losses: &[Loss]) -> Vec<String> {
    let mut keys: Vec<String> = losses
        .iter()
        .map(|loss| {
            format!(
                "{}\u{0}{}\u{0}{}\u{0}{}",
                loss.path,
                loss.field,
                loss.reason.as_str(),
                loss.detail
            )
        })
        .collect();
    keys.sort();
    keys
}

fn expected_loss_keys_opt(value: Option<&Value>) -> Vec<String> {
    match value {
        Some(value) => expected_loss_keys(value),
        None => Vec::new(),
    }
}

fn expected_loss_keys(value: &Value) -> Vec<String> {
    let mut keys: Vec<String> = value
        .as_array()
        .expect("loss array")
        .iter()
        .map(|loss| {
            format!(
                "{}\u{0}{}\u{0}{}\u{0}{}",
                loss.get("path").and_then(Value::as_str).unwrap_or(""),
                loss.get("field").and_then(Value::as_str).unwrap_or(""),
                loss.get("reason").and_then(Value::as_str).unwrap_or(""),
                loss.get("detail").and_then(Value::as_str).unwrap_or(""),
            )
        })
        .collect();
    keys.sort();
    keys
}

fn emit_json(events: &[Event]) -> Value {
    let text = oxa_ir::to_json(&EventStream {
        events: events.to_vec(),
    })
    .expect("serialize event stream");
    serde_json::from_str(&text).expect("event stream JSON")
}

#[test]
fn grounding_citations_fixture() {
    let root =
        oxa_vectest::find_repo_root(Path::new(env!("CARGO_MANIFEST_DIR"))).expect("repo root");
    let fixture = fixture_value(&root);
    let gemini_config = GeminiConfig::default();
    let responses_config = ResponsesConfig::default();

    for case in fixture
        .get("nonstream_cases")
        .and_then(Value::as_array)
        .expect("nonstream cases")
    {
        let name = case.get("name").and_then(Value::as_str).expect("name");
        let wire_value = case.get("gemini_response").expect("gemini response");
        let raw = serde_json::to_string(wire_value).expect("serialize response");
        let wire = oxa_gemini::Response::from_text(&raw).expect("parse gemini response");

        let (response, citations, losses) =
            oxa_gemini::decode_response_with_citations(&wire, &gemini_config)
                .expect("explicit decode");
        let actual_ir: Value =
            serde_json::from_str(&oxa_ir::to_json(&response).expect("serialize IR response"))
                .expect("IR JSON");
        oxa_vectest::compare_json(case.get("expected_ir").unwrap(), &actual_ir)
            .unwrap_or_else(|err| panic!("{name}: IR {err}"));
        oxa_vectest::compare_json(
            case.get("expected_citations").unwrap(),
            &citation_json(&citations),
        )
        .unwrap_or_else(|err| panic!("{name}: citations {err}"));
        assert_eq!(
            loss_keys(&losses),
            expected_loss_keys(case.get("expected_losses").unwrap()),
            "{name}: explicit losses"
        );

        let (json_response, json_citations, json_losses) =
            oxa_gemini::decode_response_json_with_citations(&raw, &gemini_config)
                .expect("JSON explicit decode");
        let json_ir: Value =
            serde_json::from_str(&oxa_ir::to_json(&json_response).expect("serialize IR response"))
                .expect("IR JSON");
        oxa_vectest::compare_json(case.get("expected_ir").unwrap(), &json_ir)
            .unwrap_or_else(|err| panic!("{name}: JSON IR {err}"));
        assert_eq!(json_citations, citations, "{name}: JSON citations");
        assert_eq!(
            loss_keys(&json_losses),
            expected_loss_keys(case.get("expected_losses").unwrap()),
            "{name}: JSON explicit losses"
        );

        let (default_response, default_losses) =
            oxa_gemini::decode_response(&wire, &gemini_config).expect("default decode");
        let default_ir: Value = serde_json::from_str(
            &oxa_ir::to_json(&default_response).expect("serialize IR response"),
        )
        .expect("IR JSON");
        oxa_vectest::compare_json(case.get("expected_ir").unwrap(), &default_ir)
            .unwrap_or_else(|err| panic!("{name}: default IR {err}"));
        assert_eq!(
            loss_keys(&default_losses),
            expected_loss_keys(case.get("default_losses").unwrap()),
            "{name}: default losses"
        );

        let encode_losses = expected_loss_keys_opt(case.get("responses_encode_losses"));
        let (encoded, encoded_losses) =
            oxa_responses::encode_response_with_citations(&response, &citations, &responses_config)
                .expect("encode responses");
        assert_eq!(
            loss_keys(&encoded_losses),
            encode_losses,
            "{name}: encode losses"
        );
        let encoded_value = serde_json::to_value(&encoded).expect("serialize responses");
        oxa_vectest::compare_json(case.get("responses_output").unwrap(), &encoded_value)
            .unwrap_or_else(|err| panic!("{name}: responses output {err}"));

        let (plain, plain_losses) =
            oxa_responses::encode_response(&response, &responses_config).expect("default encode");
        assert_eq!(
            loss_keys(&plain_losses),
            encode_losses,
            "{name}: default encode losses"
        );
        let plain_text = serde_json::to_string(&plain).expect("serialize responses");
        assert!(
            !plain_text.contains("url_citation"),
            "{name}: default encode emitted citations"
        );
    }

    for case in fixture
        .get("stream_cases")
        .and_then(Value::as_array)
        .expect("stream cases")
    {
        let name = case.get("name").and_then(Value::as_str).expect("name");
        let chunks: Vec<oxa_gemini::Response> = case
            .get("chunks")
            .and_then(Value::as_array)
            .expect("chunks")
            .iter()
            .map(|chunk| {
                let raw = serde_json::to_string(chunk).expect("serialize chunk");
                oxa_gemini::Response::from_text(&raw).expect("parse chunk")
            })
            .collect();

        let decode = |with_citations: bool| {
            let mut decoder = oxa_gemini::StreamDecoder::new(&gemini_config);
            if with_citations {
                decoder = decoder.with_citations();
            }
            let mut events = Vec::new();
            for chunk in &chunks {
                events.extend(decoder.feed(chunk).expect("feed chunk"));
            }
            (events, decoder.citations(), decoder.losses().to_vec())
        };

        let (events, citations, losses) = decode(true);
        let actual_events = emit_json(&events);
        oxa_vectest::compare_json(
            case.get("expected_events").unwrap(),
            actual_events.get("events").unwrap(),
        )
        .unwrap_or_else(|err| panic!("{name}: explicit events {err}"));
        oxa_vectest::compare_json(
            case.get("expected_citations").unwrap(),
            &citation_json(&citations),
        )
        .unwrap_or_else(|err| panic!("{name}: citations {err}"));
        assert_eq!(
            loss_keys(&losses),
            expected_loss_keys(case.get("expected_losses").unwrap()),
            "{name}: explicit stream losses"
        );

        let (default_events, default_citations, default_losses) = decode(false);
        assert!(default_citations.is_empty(), "{name}: default citations");
        let default_events_json = emit_json(&default_events);
        oxa_vectest::compare_json(
            case.get("expected_events").unwrap(),
            default_events_json.get("events").unwrap(),
        )
        .unwrap_or_else(|err| panic!("{name}: default events {err}"));
        assert_eq!(
            loss_keys(&default_losses),
            expected_loss_keys(case.get("default_losses").unwrap()),
            "{name}: default stream losses"
        );

        let mut encoder = oxa_responses::StreamEncoder::new(&responses_config);
        let mut encoded_losses = Vec::new();
        for event in &events {
            let companion = if matches!(event, Event::MessageDelta { .. }) {
                Some(citations.as_slice())
            } else {
                None
            };
            let (_, emitted) = encoder
                .apply_with_citations(event, companion)
                .expect("responses stream encode");
            encoded_losses.extend(emitted);
        }
        assert_eq!(
            loss_keys(&encoded_losses),
            expected_loss_keys(case.get("responses_stream_losses").unwrap()),
            "{name}: responses stream losses"
        );
    }
}

#[test]
fn malformed_companion_is_structural_error() {
    let wire = oxa_gemini::Response::from_text(
        r#"{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
    )
    .expect("parse wire");
    let (response, citations, _) =
        oxa_gemini::decode_response_with_citations(&wire, &GeminiConfig::default())
            .expect("decode");
    assert!(citations.is_empty());
    let out_of_range = WebCitation {
        block_index: 0,
        url: "https://example.test/x".to_string(),
        title: String::new(),
        start_index: 0,
        end_index: 6,
    };
    assert!(
        oxa_responses::encode_response_with_citations(
            &response,
            &[out_of_range],
            &ResponsesConfig::default()
        )
        .is_err()
    );
    let bad = oxa_gemini::Response::from_text(
        r#"{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","groundingMetadata":"invalid"}]}"#,
    )
    .expect("parse wire");
    let bad_field_type = oxa_gemini::Response::from_text(
        r#"{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":5}]}"#,
    );
    assert!(bad_field_type.is_err());
    assert!(oxa_gemini::decode_response_with_citations(&bad, &GeminiConfig::default()).is_err());
    for raw in [
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"index":"0","content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"index":9223372036854775808,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"finishMessage":5,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"continuationToken":[],"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"avgLogprobs":"x","content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"avgLogprobs":1e400,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"tokenCount":1.5,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"tokenCount":9223372036854775808,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}"#,
    ] {
        assert!(oxa_gemini::decode_response_json(raw, &GeminiConfig::default()).is_err());
        let mut decoder = oxa_gemini::StreamDecoder::new(&GeminiConfig::default());
        assert!(decoder.feed_json(raw).is_err());
        let events = decoder
            .feed_json(
                r#"{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":null}]}"#,
            )
            .expect("stream retry");
        assert!(!events.is_empty());
        assert!(decoder.losses().is_empty());
    }
    assert!(
        oxa_gemini::decode_response_json(
            r#"{"candidates":[{"index":null,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":null,"continuationToken":null,"avgLogprobs":null,"tokenCount":null}]}"#,
            &GeminiConfig::default()
        )
        .is_ok()
    );
    let tool_response = oxa_ir::Response {
        id: "r".to_string(),
        model: "m".to_string(),
        content: vec![oxa_ir::Block::ToolUse {
            id: "t".to_string(),
            name: "f".to_string(),
            input: "{}".to_string(),
            signature: None,
            native: Vec::new(),
        }],
        stop_reason: oxa_ir::StopReason::ToolUse,
        stop_sequence: None,
        usage: oxa_ir::Usage::default(),
        resumption: None,
    };
    assert!(
        oxa_responses::encode_response_with_citations(
            &tool_response,
            &[WebCitation {
                block_index: 0,
                url: "https://example.test/u".to_string(),
                title: String::new(),
                start_index: 0,
                end_index: 1,
            }],
            &ResponsesConfig::default()
        )
        .is_err()
    );
}

#[test]
fn companions_can_be_applied_together() {
    let wire = oxa_gemini::Response::from_text(
        r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.test/x","title":"X"}}],"groundingSupports":[{"segment":{"startIndex":0,"endIndex":5},"groundingChunkIndices":[0]}]}}]}"#,
    )
    .expect("parse wire");
    let (response, citations, _) =
        oxa_gemini::decode_response_with_citations(&wire, &GeminiConfig::default())
            .expect("decode");
    let (encoded, _) = oxa_responses::encode_response_with_citations(
        &response,
        &citations,
        &ResponsesConfig::default(),
    )
    .expect("encode");
    assert_eq!(citations.len(), 1);
    let value = serde_json::to_value(&encoded).expect("serialize");
    assert_eq!(
        value["output"][0]["content"][0]["annotations"][0]["type"],
        "url_citation"
    );
    let mut encoder = oxa_responses::StreamEncoder::new(&ResponsesConfig::default());
    encoder
        .apply(&Event::MessageStart {
            id: "r".to_string(),
            model: "m".to_string(),
        })
        .expect("start");
    let (events, _) = encoder
        .apply_with_companions(
            &Event::MessageDelta {
                stop_reason: oxa_ir::StopReason::EndTurn,
                stop_sequence: None,
                usage: oxa_ir::Usage::default(),
                resumption: None,
            },
            None,
            Some(citations.as_slice()),
        )
        .expect("terminal");
    assert!(!events.is_empty());
}

#[test]
fn streaming_encoder_rejects_invalid_companion_and_retries() {
    use oxa_ir::{Block, Delta, Event, StopReason, Usage};

    let mut encoder = oxa_responses::StreamEncoder::new(&ResponsesConfig::default());
    encoder
        .apply(&Event::MessageStart {
            id: "r".to_string(),
            model: "m".to_string(),
        })
        .expect("start");
    encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: Block::Text {
                text: "Hi".to_string(),
                citations: None,
                logprobs: None,
                signature: None,
                phase: None,
                native: Vec::new(),
            },
        })
        .expect("start block");
    encoder
        .apply(&Event::ContentBlockDelta {
            index: 0,
            delta: Delta::TextDelta {
                text: "Hi".to_string(),
            },
        })
        .expect("delta");
    encoder
        .apply(&Event::ContentBlockStop { index: 0 })
        .expect("stop");
    let invalid = [WebCitation {
        block_index: 0,
        url: String::new(),
        title: String::new(),
        start_index: 0,
        end_index: 1,
    }];
    assert!(
        encoder
            .apply_with_citations(
                &Event::MessageDelta {
                    stop_reason: StopReason::EndTurn,
                    stop_sequence: None,
                    usage: Usage::default(),
                    resumption: None,
                },
                Some(&invalid),
            )
            .is_err()
    );
    let valid = [
        WebCitation {
            block_index: 0,
            url: "u".to_string(),
            title: String::new(),
            start_index: 0,
            end_index: 1,
        },
        WebCitation {
            block_index: 0,
            url: "v".to_string(),
            title: String::new(),
            start_index: 0,
            end_index: 1,
        },
    ];
    let (events, losses) = encoder
        .apply_with_citations(
            &Event::MessageDelta {
                stop_reason: StopReason::EndTurn,
                stop_sequence: None,
                usage: Usage::default(),
                resumption: None,
            },
            Some(&valid),
        )
        .expect("retry");
    assert!(!events.is_empty());
    assert_eq!(
        loss_keys(&losses),
        expected_loss_keys(&json!([
            {
                "path": "events[4].delta.citations[0]",
                "field": "citations",
                "reason": "unsupported-semantic",
                "detail": "Responses streaming cannot attach citations after the text block closed"
            },
            {
                "path": "events[4].delta.citations[1]",
                "field": "citations",
                "reason": "unsupported-semantic",
                "detail": "Responses streaming cannot attach citations after the text block closed"
            }
        ]))
    );
    encoder.apply(&Event::MessageDone {}).expect("done");
}
