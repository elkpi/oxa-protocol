//! Explicit Chat Completions web citation encoding (spec/10 N-CC-19).

use oxa_chatcompletions::{
    Config, Request, decode_request, decode_request_json, decode_response_json, encode_response,
    encode_response_with_citations,
};
use oxa_ir::{Block, LossReason, Response as IrResponse, StopReason, Usage, WebCitation};
use serde_json::{Value, json};

fn text_block(text: &str) -> Block {
    Block::Text {
        text: text.to_string(),
        citations: None,
        logprobs: None,
        signature: None,
        phase: None,
        native: Vec::new(),
    }
}

fn response() -> IrResponse {
    IrResponse {
        id: "resp_cite".to_string(),
        model: "m".to_string(),
        content: vec![
            text_block("A🌍"),
            Block::Thinking {
                thinking: "plan".to_string(),
                signature: None,
                kind: None,
                native: Vec::new(),
            },
            text_block("B"),
        ],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage {
            input_tokens: 1,
            output_tokens: 1,
            ..Usage::default()
        },
        resumption: None,
    }
}

#[test]
fn explicit_encode_writes_nested_annotations_with_shifted_offsets() {
    let citations = [
        WebCitation {
            block_index: 2,
            url: "https://example.test/b".to_string(),
            title: String::new(),
            start_index: 0,
            end_index: 1,
        },
        WebCitation {
            block_index: 0,
            url: "https://example.test/a".to_string(),
            title: "A".to_string(),
            start_index: 1,
            end_index: 2,
        },
    ];
    let (wire, losses) =
        encode_response_with_citations(&response(), &citations, &Config::default())
            .expect("encode response");
    assert!(losses.is_empty(), "{losses:?}");
    let annotations = wire.choices[0]
        .message
        .annotations
        .as_ref()
        .expect("annotations");
    assert_eq!(
        annotations,
        &vec![
            json!({
                "type": "url_citation",
                "url_citation": {
                    "start_index": 3,
                    "end_index": 4,
                    "title": "",
                    "url": "https://example.test/b"
                }
            }),
            json!({
                "type": "url_citation",
                "url_citation": {
                    "start_index": 1,
                    "end_index": 3,
                    "title": "A",
                    "url": "https://example.test/a"
                }
            }),
        ]
    );
    let wire_value = serde_json::to_value(&wire).expect("wire json");
    assert_eq!(
        wire_value["choices"][0]["message"]["annotations"][0]["url_citation"]["start_index"],
        Value::from(3)
    );
}

#[test]
fn default_encode_writes_no_annotations() {
    let (wire, losses) = encode_response(&response(), &Config::default()).expect("encode");
    assert!(losses.is_empty(), "{losses:?}");
    assert!(wire.choices[0].message.annotations.is_none());
    let wire_value = serde_json::to_value(&wire).expect("wire json");
    assert!(
        wire_value["choices"][0]["message"]
            .get("annotations")
            .is_none()
    );
}

#[test]
fn explicit_encode_keeps_text_block_citation_loss() {
    let mut response = response();
    response.content = vec![Block::Text {
        text: "A🌍".to_string(),
        citations: Some(vec![oxa_ir::TextCitation {
            source: "openai".to_string(),
            value: r#"{"type":"url_citation"}"#.to_string(),
        }]),
        logprobs: None,
        signature: None,
        phase: None,
        native: Vec::new(),
    }];
    let (wire, losses) = encode_response_with_citations(
        &response,
        &[WebCitation {
            block_index: 0,
            url: "https://example.test/a".to_string(),
            title: "A".to_string(),
            start_index: 0,
            end_index: 1,
        }],
        &Config::default(),
    )
    .expect("encode");
    assert_eq!(
        wire.choices[0].message.annotations.as_ref().map(Vec::len),
        Some(1)
    );
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "content[0].citations");
    assert_eq!(losses[0].field, "citations");
    assert_eq!(losses[0].reason, LossReason::UnsupportedSemantic);
}

#[test]
fn empty_companion_omits_annotations() {
    let (wire, losses) =
        encode_response_with_citations(&response(), &[], &Config::default()).expect("encode");
    assert!(losses.is_empty(), "{losses:?}");
    assert!(wire.choices[0].message.annotations.is_none());
}

#[test]
fn malformed_companion_is_structural_error() {
    let response = response();
    let cases = [
        (
            "empty url",
            vec![WebCitation {
                block_index: 0,
                url: String::new(),
                title: "A".to_string(),
                start_index: 0,
                end_index: 1,
            }],
        ),
        (
            "block out of range",
            vec![WebCitation {
                block_index: 3,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: 0,
                end_index: 1,
            }],
        ),
        (
            "negative block",
            vec![WebCitation {
                block_index: -1,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: 0,
                end_index: 1,
            }],
        ),
        (
            "negative start",
            vec![WebCitation {
                block_index: 0,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: -1,
                end_index: 1,
            }],
        ),
        (
            "out of bounds",
            vec![WebCitation {
                block_index: 0,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: 0,
                end_index: 3,
            }],
        ),
        (
            "inverted",
            vec![WebCitation {
                block_index: 0,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: 2,
                end_index: 1,
            }],
        ),
        (
            "empty range",
            vec![WebCitation {
                block_index: 0,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: 1,
                end_index: 1,
            }],
        ),
    ];
    for (name, citations) in cases {
        assert!(
            encode_response_with_citations(&response, &citations, &Config::default()).is_err(),
            "{name}"
        );
    }
    let non_text = IrResponse {
        content: vec![Block::Thinking {
            thinking: "x".to_string(),
            signature: None,
            kind: None,
            native: Vec::new(),
        }],
        ..response
    };
    assert!(
        encode_response_with_citations(
            &non_text,
            &[WebCitation {
                block_index: 0,
                url: "https://example.test/a".to_string(),
                title: "A".to_string(),
                start_index: 0,
                end_index: 1,
            }],
            &Config::default(),
        )
        .is_err()
    );
}

#[test]
fn default_decode_still_reports_message_annotations_loss() {
    let raw = json!({
        "id": "resp_cite",
        "object": "chat.completion",
        "created": 0,
        "model": "m",
        "choices": [{
            "index": 0,
            "message": {
                "role": "assistant",
                "content": "A",
                "annotations": [{
                    "type": "url_citation",
                    "url_citation": {
                        "start_index": 0,
                        "end_index": 1,
                        "title": "A",
                        "url": "https://example.test/a"
                    }
                }]
            },
            "finish_reason": "stop"
        }],
        "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
    })
    .to_string();
    let (_, losses) = decode_response_json(&raw, &Config::default()).expect("decode");
    assert_eq!(losses.len(), 1, "{losses:?}");
    assert_eq!(losses[0].path, "choices[0].message.annotations");
    assert_eq!(losses[0].field, "annotations");
    assert_eq!(losses[0].reason, LossReason::UnmappedField);
}

#[test]
fn typed_request_decode_reports_message_annotations_loss() {
    let wire: Request = serde_json::from_value(json!({
        "model": "m",
        "messages": [
            {"role": "user", "content": "hi", "annotations": [{"type": "url_citation"}]},
            {"role": "tool", "tool_call_id": "call_1", "content": "ok", "annotations": [{"type": "url_citation"}]}
        ]
    }))
    .expect("request");
    let (_, losses) = decode_request(&wire, &Config::default()).expect("decode request");
    assert_eq!(losses.len(), 2, "{losses:?}");
    assert_eq!(losses[0].path, "messages[0].annotations");
    assert_eq!(losses[0].field, "annotations");
    assert_eq!(losses[0].reason, LossReason::UnmappedField);
    assert_eq!(losses[1].path, "messages[1].annotations");
    assert_eq!(losses[1].field, "annotations");
    assert_eq!(losses[1].reason, LossReason::UnmappedField);
}

#[test]
fn request_json_decode_reports_message_annotations_loss() {
    let raw = r#"{"model":"m","messages":[{"role":"user","content":"hi","annotations":[{"type":"url_citation"}]}]}"#;
    let (_, losses) = decode_request_json(raw, &Config::default()).expect("decode request");
    assert_eq!(losses.len(), 1, "{losses:?}");
    assert_eq!(losses[0].path, "messages[0].annotations");
    assert_eq!(losses[0].field, "annotations");
    assert_eq!(losses[0].reason, LossReason::UnmappedField);
}

#[test]
fn typed_decode_reports_message_annotations_loss() {
    let (wire, losses) = encode_response_with_citations(
        &response(),
        &[WebCitation {
            block_index: 0,
            url: "https://example.test/a".to_string(),
            title: "A".to_string(),
            start_index: 0,
            end_index: 1,
        }],
        &Config::default(),
    )
    .expect("encode");
    assert!(losses.is_empty(), "{losses:?}");
    let (_, losses) =
        oxa_chatcompletions::decode_response(&wire, &Config::default()).expect("typed decode");
    assert_eq!(losses.len(), 1, "{losses:?}");
    assert_eq!(losses[0].path, "choices[0].message.annotations");
    assert_eq!(losses[0].field, "annotations");
    assert_eq!(losses[0].reason, LossReason::UnmappedField);
}
