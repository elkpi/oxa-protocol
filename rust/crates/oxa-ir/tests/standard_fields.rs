//! IR-level tests for the 4.2.0 standard fields: thinking kind, message
//! phase, and cache-write usage (spec/01 §4.2, spec/11 N-R-13/N-R-13a).

use oxa_ir::{
    Block, CacheWriteTokensDetails, Event, EventStream, InputTokensDetails,
    MESSAGE_PHASE_COMMENTARY, MESSAGE_PHASE_FINAL_ANSWER, Message, OutputTokensDetails, Request,
    Response, Role, StopReason, THINKING_KIND_REASONING_TEXT, Usage, from_json, to_json,
    validate_input_tokens_details, validate_usage,
};

fn text_block(text: &str) -> Block {
    Block::Text {
        text: text.into(),
        citations: None,
        logprobs: None,
        signature: None,
        phase: None,
        native: Vec::new(),
    }
}

#[test]
fn thinking_block_kind_round_trips_through_the_ir_codec() {
    let thinking = Block::Thinking {
        thinking: "reasoning".into(),
        signature: None,
        kind: Some(THINKING_KIND_REASONING_TEXT.into()),
        native: Vec::new(),
    };
    let req = Request {
        model: "m".into(),
        system: Vec::new(),
        messages: vec![Message {
            role: Role::Assistant,
            content: vec![thinking.clone()],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    let req_doc = to_json(&req).expect("encode request");
    assert!(req_doc.contains(r#""kind":"reasoning_text""#));
    let got_req: Request = from_json(&req_doc).expect("decode request");
    assert_eq!(
        got_req.messages[0].content,
        vec![thinking.clone()],
        "request kind round-trip"
    );

    let resp = Response {
        id: "r".into(),
        model: "m".into(),
        content: vec![thinking.clone()],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    };
    let resp_doc = to_json(&resp).expect("encode response");
    assert!(resp_doc.contains(r#""kind":"reasoning_text""#));
    let got_resp: Response = from_json(&resp_doc).expect("decode response");
    assert_eq!(got_resp.content, vec![thinking], "response kind round-trip");
}

#[test]
fn thinking_block_accepts_summary_and_absent_kinds() {
    for kind in [None, Some("summary".into()), Some("reasoning_text".into())] {
        let resp = Response {
            id: "r".into(),
            model: "m".into(),
            content: vec![Block::Thinking {
                thinking: "t".into(),
                signature: None,
                kind: kind.clone(),
                native: Vec::new(),
            }],
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage: Usage::default(),
            resumption: None,
        };
        let doc = to_json(&resp).expect("encode");
        let got: Response = from_json(&doc).expect("decode");
        assert_eq!(
            got.content[0],
            Block::Thinking {
                thinking: "t".into(),
                signature: None,
                kind,
                native: Vec::new(),
            }
        );
    }
}

#[test]
fn message_phase_round_trips_on_text_and_refusal() {
    let blocks = vec![
        Block::Text {
            text: "answer".into(),
            citations: None,
            logprobs: None,
            signature: None,
            phase: Some(MESSAGE_PHASE_FINAL_ANSWER.into()),
            native: Vec::new(),
        },
        Block::Refusal {
            refusal: "no".into(),
            category: None,
            phase: Some(MESSAGE_PHASE_COMMENTARY.into()),
            native: Vec::new(),
        },
    ];
    let req = Request {
        model: "m".into(),
        system: Vec::new(),
        messages: vec![Message {
            role: Role::Assistant,
            content: blocks.clone(),
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    let req_doc = to_json(&req).expect("encode request");
    assert!(req_doc.contains(r#""phase":"final_answer""#));
    assert!(req_doc.contains(r#""phase":"commentary""#));
    let got_req: Request = from_json(&req_doc).expect("decode request");
    assert_eq!(got_req.messages[0].content, blocks);

    let resp = Response {
        id: "r".into(),
        model: "m".into(),
        content: blocks,
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    };
    let resp_doc = to_json(&resp).expect("encode response");
    assert!(resp_doc.contains(r#""phase":"final_answer""#));
    let got_resp: Response = from_json(&resp_doc).expect("decode response");
    assert_eq!(
        got_resp.content[0],
        Block::Text {
            text: "answer".into(),
            citations: None,
            logprobs: None,
            signature: None,
            phase: Some(MESSAGE_PHASE_FINAL_ANSWER.into()),
            native: Vec::new(),
        }
    );
}

#[test]
fn invalid_thinking_kind_and_message_phase_are_rejected() {
    let invalid_kind_req = r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"t","kind":"vendor"}]}]}"#;
    assert!(from_json::<Request>(invalid_kind_req).is_err());
    let invalid_kind_resp = r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"thinking","thinking":"t","kind":"vendor"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}"#;
    assert!(from_json::<Response>(invalid_kind_resp).is_err());
    let invalid_phase_req = r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"text","text":"t","phase":"vendor"}]}]}"#;
    assert!(from_json::<Request>(invalid_phase_req).is_err());
    let invalid_phase_resp = r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"refusal","refusal":"no","phase":"vendor"}],"stop_reason":"refusal","usage":{"input_tokens":0,"output_tokens":0}}"#;
    assert!(from_json::<Response>(invalid_phase_resp).is_err());

    let bad_kind_req = Request {
        model: "m".into(),
        system: Vec::new(),
        messages: vec![Message {
            role: Role::Assistant,
            content: vec![Block::Thinking {
                thinking: "t".into(),
                signature: None,
                kind: Some("vendor".into()),
                native: Vec::new(),
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    assert!(to_json(&bad_kind_req).is_err());
    let bad_phase_resp = Response {
        id: "r".into(),
        model: "m".into(),
        content: vec![Block::Text {
            text: "t".into(),
            citations: None,
            logprobs: None,
            signature: None,
            phase: Some("vendor".into()),
            native: Vec::new(),
        }],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    };
    assert!(to_json(&bad_phase_resp).is_err());
}

#[test]
fn cache_write_usage_details_round_trip() {
    let resp = Response {
        id: "r".into(),
        model: "m".into(),
        content: vec![text_block("ok")],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage {
            input_tokens: 60,
            output_tokens: 30,
            cache_read_input_tokens: None,
            cache_creation_input_tokens: None,
            input_tokens_details: Some(InputTokensDetails {
                cached_tokens: 50,
                cache_write_tokens: Some(5),
                cache_write_tokens_details: Some(CacheWriteTokensDetails {
                    ttl_30m_tokens: Some(0),
                    ttl_12h_tokens: Some(3),
                }),
            }),
            output_tokens_details: Some(OutputTokensDetails {
                reasoning_tokens: 20,
            }),
        },
        resumption: None,
    };
    let doc = to_json(&resp).expect("encode cache-write usage");
    assert!(doc.contains(r#""cached_tokens":50"#));
    assert!(doc.contains(r#""cache_write_tokens":5"#));
    assert!(doc.contains(r#""ttl_30m_tokens":0"#));
    assert!(doc.contains(r#""ttl_12h_tokens":3"#));
    let got: Response = from_json(&doc).expect("decode cache-write usage");
    let details = got.usage.input_tokens_details.expect("details present");
    assert_eq!(details.cache_write_tokens, Some(5));
    let cw = details
        .cache_write_tokens_details
        .expect("cw details present");
    assert_eq!(cw.ttl_30m_tokens, Some(0));
    assert_eq!(cw.ttl_12h_tokens, Some(3));

    // Absent cache-write members stay omitted.
    let plain = Response {
        id: "r2".into(),
        model: "m".into(),
        content: vec![text_block("")],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage {
            input_tokens_details: Some(InputTokensDetails {
                cached_tokens: 50,
                cache_write_tokens: None,
                cache_write_tokens_details: None,
            }),
            ..Default::default()
        },
        resumption: None,
    };
    let doc = to_json(&plain).expect("encode plain usage");
    assert!(!doc.contains("cache_write"));
}

#[test]
fn input_tokens_details_shape_validation_rejects_invalid_forms() {
    let cached = 0i64;
    assert!(
        validate_input_tokens_details(&InputTokensDetails {
            cached_tokens: cached,
            cache_write_tokens: Some(-1),
            cache_write_tokens_details: None,
        })
        .is_err()
    );
    assert!(
        validate_input_tokens_details(&InputTokensDetails {
            cached_tokens: -1,
            cache_write_tokens: None,
            cache_write_tokens_details: None,
        })
        .is_err()
    );
    assert!(
        validate_input_tokens_details(&InputTokensDetails {
            cached_tokens: cached,
            cache_write_tokens: Some(0),
            cache_write_tokens_details: Some(CacheWriteTokensDetails {
                ttl_30m_tokens: None,
                ttl_12h_tokens: Some(-1),
            }),
        })
        .is_err()
    );

    let resp_with_bad_details = Response {
        id: "r".into(),
        model: "m".into(),
        content: vec![text_block("ok")],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage {
            input_tokens_details: Some(InputTokensDetails {
                cached_tokens: 0,
                cache_write_tokens: Some(-1),
                cache_write_tokens_details: None,
            }),
            ..Default::default()
        },
        resumption: None,
    };
    assert!(to_json(&resp_with_bad_details).is_err());

    let invalid_response = r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"input_tokens_details":{"cache_write_tokens":1}}}"#;
    assert!(from_json::<Response>(invalid_response).is_err());

    let invalid_event = r#"{"specVersion":"0.3.0","events":[{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"input_tokens_details":{"cached_tokens":-1}}}]}"#;
    assert!(from_json::<EventStream>(invalid_event).is_err());
}

#[test]
fn usage_validation_covers_all_non_negative_counts() {
    let neg = -1i64;
    let zero = 0i64;
    let cases: Vec<(&str, Usage)> = vec![
        (
            "input tokens",
            Usage {
                input_tokens: neg,
                ..Default::default()
            },
        ),
        (
            "output tokens",
            Usage {
                output_tokens: neg,
                ..Default::default()
            },
        ),
        (
            "cache read",
            Usage {
                cache_read_input_tokens: Some(neg),
                ..Default::default()
            },
        ),
        (
            "cache creation",
            Usage {
                cache_creation_input_tokens: Some(neg),
                ..Default::default()
            },
        ),
        (
            "reasoning",
            Usage {
                output_tokens_details: Some(OutputTokensDetails {
                    reasoning_tokens: neg,
                }),
                ..Default::default()
            },
        ),
        (
            "cached",
            Usage {
                input_tokens_details: Some(InputTokensDetails {
                    cached_tokens: neg,
                    cache_write_tokens: None,
                    cache_write_tokens_details: None,
                }),
                ..Default::default()
            },
        ),
        (
            "cache write",
            Usage {
                input_tokens_details: Some(InputTokensDetails {
                    cached_tokens: zero,
                    cache_write_tokens: Some(neg),
                    cache_write_tokens_details: None,
                }),
                ..Default::default()
            },
        ),
        (
            "ttl",
            Usage {
                input_tokens_details: Some(InputTokensDetails {
                    cached_tokens: zero,
                    cache_write_tokens: None,
                    cache_write_tokens_details: Some(CacheWriteTokensDetails {
                        ttl_30m_tokens: Some(neg),
                        ttl_12h_tokens: None,
                    }),
                }),
                ..Default::default()
            },
        ),
    ];
    for (name, usage) in cases {
        assert!(validate_usage(&usage).is_err(), "{name} accepted");
        let resp = Response {
            id: "r".into(),
            model: "m".into(),
            content: vec![text_block("ok")],
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage,
            resumption: None,
        };
        assert!(to_json(&resp).is_err(), "{name} accepted by to_json");
    }

    let invalid_resp = r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"output_tokens_details":{"reasoning_tokens":-1}}}"#;
    assert!(from_json::<Response>(invalid_resp).is_err());
    let empty_output_details = r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"output_tokens_details":{}}}"#;
    assert!(from_json::<Response>(empty_output_details).is_err());
    let invalid_event = r#"{"specVersion":"0.3.0","events":[{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":-1}}}]}"#;
    assert!(from_json::<EventStream>(invalid_event).is_err());
}

#[test]
fn event_usage_is_validated_by_the_codec() {
    let stream = EventStream {
        events: vec![Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage: Usage {
                input_tokens: 1,
                output_tokens: 1,
                input_tokens_details: Some(InputTokensDetails {
                    cached_tokens: 0,
                    cache_write_tokens: Some(2),
                    cache_write_tokens_details: None,
                }),
                ..Default::default()
            },
            resumption: None,
        }],
    };
    let doc = to_json(&stream).expect("encode event stream");
    let got: EventStream = from_json(&doc).expect("decode event stream");
    assert_eq!(got, stream);
}
