use oxa_ir::{
    Block, Delta, Event, InputTokensDetails, LossReason, OutputTokensDetails,
    Response as IrResponse, StopReason, Usage,
};
use oxa_responses::{
    Config, Error, InputTokenDetailsWire, OutputItem, OutputPart, Response, StreamDecoder,
    StreamEncoder, StreamEvent, UsageWire, decode_request_json, decode_response_json,
    encode_response,
};

fn stream_created(id: &str, model: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.created".to_string(),
        response: Some(Response {
            id: id.to_string(),
            object: "response".to_string(),
            status: "in_progress".to_string(),
            model: model.to_string(),
            output: Vec::new(),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn stream_item_added(output_index: i64, item_id: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.output_item.added".to_string(),
        output_index: Some(output_index),
        item: Some(OutputItem {
            id: item_id.to_string(),
            kind: "message".to_string(),
            status: "in_progress".to_string(),
            role: "assistant".to_string(),
            content: Vec::new(),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn stream_part_added(output_index: i64, content_index: i64, item_id: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.content_part.added".to_string(),
        item_id: Some(item_id.to_string()),
        output_index: Some(output_index),
        content_index: Some(content_index),
        part: Some(OutputPart {
            kind: "output_text".to_string(),
            text: String::new(),
            annotations: Vec::new(),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn stream_text_delta(
    output_index: i64,
    content_index: i64,
    item_id: &str,
    delta: &str,
) -> StreamEvent {
    StreamEvent {
        kind: "response.output_text.delta".to_string(),
        item_id: Some(item_id.to_string()),
        output_index: Some(output_index),
        content_index: Some(content_index),
        delta: Some(delta.to_string()),
        ..Default::default()
    }
}

fn stream_text_done(
    output_index: i64,
    content_index: i64,
    item_id: &str,
    text: &str,
) -> StreamEvent {
    StreamEvent {
        kind: "response.output_text.done".to_string(),
        item_id: Some(item_id.to_string()),
        output_index: Some(output_index),
        content_index: Some(content_index),
        text: Some(text.to_string()),
        ..Default::default()
    }
}

fn stream_part_done(
    output_index: i64,
    content_index: i64,
    item_id: &str,
    text: &str,
) -> StreamEvent {
    StreamEvent {
        kind: "response.content_part.done".to_string(),
        item_id: Some(item_id.to_string()),
        output_index: Some(output_index),
        content_index: Some(content_index),
        part: Some(OutputPart {
            kind: "output_text".to_string(),
            text: text.to_string(),
            annotations: Vec::new(),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn stream_item_done(output_index: i64, item_id: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.output_item.done".to_string(),
        output_index: Some(output_index),
        item: Some(OutputItem {
            id: item_id.to_string(),
            kind: "message".to_string(),
            status: "completed".to_string(),
            role: "assistant".to_string(),
            content: Vec::new(),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn stream_image_part_added(output_index: i64, content_index: i64, item_id: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.content_part.added".to_string(),
        item_id: Some(item_id.to_string()),
        output_index: Some(output_index),
        content_index: Some(content_index),
        part: Some(OutputPart {
            kind: "output_image".to_string(),
            text: String::new(),
            annotations: Vec::new(),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn unknown_descendant(output_index: i64, content_index: i64, item_id: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.output_image.delta".to_string(),
        item_id: Some(item_id.to_string()),
        output_index: Some(output_index),
        content_index: Some(content_index),
        ..Default::default()
    }
}

#[test]
fn unknown_descendant_of_skipped_part_is_absorbed() {
    let config = Config::default();
    let mut d = StreamDecoder::new(&config);
    d.feed(&stream_created("resp_img", "gpt-4o-mini")).unwrap();
    d.feed(&stream_item_added(0, "msg_img")).unwrap();
    assert!(
        d.feed(&stream_image_part_added(0, 0, "msg_img"))
            .unwrap()
            .is_empty()
    );
    assert!(
        d.feed(&unknown_descendant(0, 0, "msg_img"))
            .unwrap()
            .is_empty()
    );
    assert_eq!(d.losses().len(), 1);
    assert_eq!(d.losses()[0].path, "output[0].content[0]");
}

#[test]
fn unknown_descendant_with_wrong_item_is_error() {
    let config = Config::default();
    let mut d = StreamDecoder::new(&config);
    d.feed(&stream_created("resp_img", "gpt-4o-mini")).unwrap();
    d.feed(&stream_item_added(0, "msg_img")).unwrap();
    d.feed(&stream_image_part_added(0, 0, "msg_img")).unwrap();
    let err = d.feed(&unknown_descendant(0, 0, "other")).unwrap_err();
    assert!(err.to_string().contains("does not match"));
    assert_eq!(d.losses().len(), 1);
}

#[test]
fn identity_less_unknown_event_records_one_loss() {
    let config = Config::default();
    let mut d = StreamDecoder::new(&config);
    d.feed(&stream_created("resp_w", "gpt-4o-mini")).unwrap();
    let weird = StreamEvent {
        kind: "response.weird_event".to_string(),
        ..Default::default()
    };
    assert!(d.feed(&weird).unwrap().is_empty());
    assert_eq!(d.losses().len(), 1);
    assert_eq!(d.losses()[0].path, "type");
}

fn stream_completed(id: &str, model: &str, in_tokens: i64, out_tokens: i64) -> StreamEvent {
    StreamEvent {
        kind: "response.completed".to_string(),
        response: Some(Response {
            id: id.to_string(),
            object: "response".to_string(),
            status: "completed".to_string(),
            model: model.to_string(),
            usage: Some(UsageWire {
                input_tokens: in_tokens,
                output_tokens: out_tokens,
                total_tokens: in_tokens + out_tokens,
                ..UsageWire::default()
            }),
            ..Default::default()
        }),
        ..Default::default()
    }
}

#[test]
fn stream_decoder_accepts_id_less_reasoning_items() {
    let mut decoder = StreamDecoder::new(&Config::default());
    let mut got = Vec::new();
    got.extend(
        decoder
            .feed(&stream_created("resp_noid", "o3-mini"))
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.output_item.added".to_string(),
                output_index: Some(0),
                item: Some(OutputItem {
                    kind: "reasoning".to_string(),
                    status: "in_progress".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_part.added".to_string(),
                output_index: Some(0),
                content_index: Some(0),
                part: Some(OutputPart {
                    kind: "output_text".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_text.delta".to_string(),
                output_index: Some(0),
                content_index: Some(0),
                delta: Some("hmm".to_string()),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_part.done".to_string(),
                output_index: Some(0),
                content_index: Some(0),
                part: Some(OutputPart {
                    kind: "output_text".to_string(),
                    text: "hmm".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.output_item.done".to_string(),
                output_index: Some(0),
                item: Some(OutputItem {
                    kind: "reasoning".to_string(),
                    status: "completed".to_string(),
                    summary: vec![OutputPart {
                        kind: "output_text".to_string(),
                        text: "hmm".to_string(),
                        ..Default::default()
                    }],
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&stream_completed("resp_noid", "o3-mini", 1, 1))
            .unwrap(),
    );
    got.extend(decoder.flush().unwrap());

    let blocks: Vec<&Block> = got
        .iter()
        .filter_map(|event| match event {
            Event::ContentBlockStart { block, .. } => Some(block),
            _ => None,
        })
        .collect();
    assert_eq!(
        blocks,
        vec![&Block::Thinking {
            thinking: String::new(),
            signature: None,
            native: Vec::new(),
            kind: None,
        }],
        "an id-less reasoning item still converts like the Go reference"
    );
    assert!(decoder.losses().is_empty());
}

#[test]
fn stream_decoder_skips_non_reasoning_text_parts_under_reasoning_items() {
    let mut decoder = StreamDecoder::new(&Config::default());
    let mut got = Vec::new();
    got.extend(
        decoder
            .feed(&stream_created("resp_mix", "o3-mini"))
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.output_item.added".to_string(),
                output_index: Some(0),
                item: Some(OutputItem {
                    id: "rs_1".to_string(),
                    kind: "reasoning".to_string(),
                    status: "in_progress".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(decoder.feed(&stream_part_added(0, 0, "rs_1")).unwrap());
    got.extend(
        decoder
            .feed(&stream_text_delta(0, 0, "rs_1", "text"))
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&stream_text_done(0, 0, "rs_1", "text"))
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&stream_part_done(0, 0, "rs_1", "text"))
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.output_item.done".to_string(),
                output_index: Some(0),
                item: Some(OutputItem {
                    id: "rs_1".to_string(),
                    kind: "reasoning".to_string(),
                    status: "completed".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&stream_completed("resp_mix", "o3-mini", 1, 1))
            .unwrap(),
    );

    let block = got.iter().find_map(|event| match event {
        Event::ContentBlockStart { block, .. } => Some(block.clone()),
        _ => None,
    });
    assert_eq!(
        block, None,
        "non-reasoning_text parts under a reasoning item are skipped"
    );
    assert!(
        decoder.losses().iter().any(|loss| {
            loss.path == "output[0].content[0]"
                && loss.field == "type"
                && loss.reason == LossReason::UnsupportedSemantic
        }),
        "losses = {:?}",
        decoder.losses()
    );
}

#[test]
fn stream_decoder_rejects_reasoning_summary_under_message_items() {
    let mut decoder = StreamDecoder::new(&Config::default());
    decoder
        .feed(&stream_created("resp_msg_rs", "o3-mini"))
        .unwrap();
    decoder.feed(&stream_item_added(0, "msg_1")).unwrap();
    let err = decoder
        .feed(&StreamEvent {
            kind: "response.reasoning_summary_part.added".to_string(),
            item_id: Some("msg_1".to_string()),
            output_index: Some(0),
            content_index: Some(0),
            part: Some(OutputPart {
                kind: "output_text".to_string(),
                ..Default::default()
            }),
            ..Default::default()
        })
        .expect_err("summary parts are reasoning-item only");
    assert!(err.to_string().contains("on non-reasoning item"), "{err}");
}

#[test]
fn stream_decoder_happy_path() {
    let config = Config::default();
    let mut d = StreamDecoder::new(&config);
    let mut got = Vec::new();

    got.extend(d.feed(&stream_created("resp_1", "gpt-4o-mini")).unwrap());
    got.extend(d.feed(&stream_item_added(0, "msg_1")).unwrap());
    got.extend(d.feed(&stream_part_added(0, 0, "msg_1")).unwrap());
    got.extend(d.feed(&stream_text_delta(0, 0, "msg_1", "Hel")).unwrap());
    got.extend(d.feed(&stream_text_delta(0, 0, "msg_1", "lo")).unwrap());
    got.extend(d.feed(&stream_text_done(0, 0, "msg_1", "Hello")).unwrap());
    got.extend(d.feed(&stream_part_done(0, 0, "msg_1", "Hello")).unwrap());
    got.extend(d.feed(&stream_item_done(0, "msg_1")).unwrap());
    got.extend(
        d.feed(&stream_completed("resp_1", "gpt-4o-mini", 3, 5))
            .unwrap(),
    );
    got.extend(d.flush().unwrap());

    let want = vec![
        Event::MessageStart {
            id: "resp_1".to_string(),
            model: "gpt-4o-mini".to_string(),
        },
        Event::ContentBlockStart {
            index: 0,
            block: Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            },
        },
        Event::ContentBlockDelta {
            index: 0,
            delta: Delta::TextDelta {
                text: "Hel".to_string(),
            },
        },
        Event::ContentBlockDelta {
            index: 0,
            delta: Delta::TextDelta {
                text: "lo".to_string(),
            },
        },
        Event::ContentBlockStop { index: 0 },
        Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage: Usage {
                input_tokens: 3,
                output_tokens: 5,
                ..Usage::default()
            },
            resumption: None,
        },
        Event::MessageDone {},
    ];

    assert_eq!(got, want);
    assert!(d.losses().is_empty());
}

#[test]
fn stream_decoder_maps_reasoning_summary_and_usage_details() {
    let mut decoder = StreamDecoder::new(&Config::default());
    let mut got = Vec::new();
    got.extend(decoder.feed(&stream_created("resp_m9", "o3-mini")).unwrap());
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.output_item.added".to_string(),
                output_index: Some(0),
                item: Some(OutputItem {
                    kind: "reasoning".to_string(),
                    id: "rs_1".to_string(),
                    status: "in_progress".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_part.added".to_string(),
                item_id: Some("rs_1".to_string()),
                output_index: Some(0),
                content_index: Some(0),
                part: Some(OutputPart {
                    kind: "output_text".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_text.delta".to_string(),
                item_id: Some("rs_1".to_string()),
                output_index: Some(0),
                content_index: Some(0),
                delta: Some("Plan.".to_string()),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_text.done".to_string(),
                item_id: Some("rs_1".to_string()),
                output_index: Some(0),
                content_index: Some(0),
                text: Some("Plan.".to_string()),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.reasoning_summary_part.done".to_string(),
                item_id: Some("rs_1".to_string()),
                output_index: Some(0),
                content_index: Some(0),
                part: Some(OutputPart {
                    kind: "output_text".to_string(),
                    text: "Plan.".to_string(),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.output_item.done".to_string(),
                output_index: Some(0),
                item: Some(OutputItem {
                    kind: "reasoning".to_string(),
                    id: "rs_1".to_string(),
                    status: "completed".to_string(),
                    summary: vec![OutputPart {
                        kind: "output_text".to_string(),
                        text: "Plan.".to_string(),
                        ..Default::default()
                    }],
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(
        decoder
            .feed(&StreamEvent {
                kind: "response.completed".to_string(),
                response: Some(Response {
                    id: "resp_m9".to_string(),
                    object: "response".to_string(),
                    status: "completed".to_string(),
                    model: "o3-mini".to_string(),
                    output: Vec::new(),
                    usage: Some(UsageWire {
                        input_tokens: 10,
                        output_tokens: 15,
                        total_tokens: 25,
                        input_token_details: Some(oxa_responses::InputTokenDetailsWire {
                            cached_tokens: 4,
                            cache_write_tokens: None,
                            cache_write_tokens_details: None,
                        }),
                        output_token_details: Some(oxa_responses::OutputTokenDetailsWire {
                            reasoning_tokens: 8,
                        }),
                    }),
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap(),
    );
    got.extend(decoder.flush().unwrap());

    assert_eq!(
        got,
        vec![
            Event::MessageStart {
                id: "resp_m9".to_string(),
                model: "o3-mini".to_string(),
            },
            Event::ContentBlockStart {
                index: 0,
                block: Block::Thinking {
                    thinking: String::new(),
                    signature: None,
                    native: Vec::new(),
                    kind: None,
                },
            },
            Event::ContentBlockDelta {
                index: 0,
                delta: Delta::ThinkingDelta {
                    text: "Plan.".to_string(),
                },
            },
            Event::ContentBlockStop { index: 0 },
            Event::MessageDelta {
                stop_reason: StopReason::EndTurn,
                stop_sequence: None,
                usage: Usage {
                    input_tokens: 10,
                    output_tokens: 15,
                    input_tokens_details: Some(InputTokensDetails {
                        cached_tokens: 4,
                        cache_write_tokens: None,
                        cache_write_tokens_details: None
                    }),
                    output_tokens_details: Some(OutputTokensDetails {
                        reasoning_tokens: 8,
                    }),
                    ..Usage::default()
                },
                resumption: None,
            },
            Event::MessageDone {},
        ]
    );
    assert!(decoder.losses().is_empty());
}

#[test]
fn stream_encoder_merges_consecutive_thinking_blocks_into_one_reasoning_item() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder
        .apply(&Event::MessageStart {
            id: "resp_merge".to_string(),
            model: "o3-mini".to_string(),
        })
        .unwrap();

    let (first_start, _) = encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: Block::Thinking {
                thinking: String::new(),
                signature: None,
                native: Vec::new(),
                kind: None,
            },
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockDelta {
            index: 0,
            delta: Delta::ThinkingDelta {
                text: "one.".to_string(),
            },
        })
        .unwrap();
    let (first_stop, _) = encoder
        .apply(&Event::ContentBlockStop { index: 0 })
        .unwrap();
    let (second_start, _) = encoder
        .apply(&Event::ContentBlockStart {
            index: 1,
            block: Block::Thinking {
                thinking: String::new(),
                signature: None,
                native: Vec::new(),
                kind: None,
            },
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockDelta {
            index: 1,
            delta: Delta::ThinkingDelta {
                text: "two.".to_string(),
            },
        })
        .unwrap();
    let (second_stop, _) = encoder
        .apply(&Event::ContentBlockStop { index: 1 })
        .unwrap();

    let added_items: Vec<&str> = first_start
        .iter()
        .chain(second_start.iter())
        .filter(|event| event.kind == "response.output_item.added")
        .filter_map(|event| event.item.as_ref().map(|item| item.id.as_str()))
        .collect();
    assert_eq!(added_items, ["rs_abc123"], "one shared reasoning item");
    let second_part = second_start
        .iter()
        .find(|event| event.kind == "response.reasoning_summary_part.added")
        .expect("second part added");
    assert_eq!(second_part.content_index, Some(1));
    assert_eq!(second_part.item_id.as_deref(), Some("rs_abc123"));
    for stop in [first_stop, second_stop] {
        assert!(
            stop.iter()
                .all(|event| event.kind != "response.output_item.done"),
            "thinking stops must not close the shared reasoning item"
        );
    }

    let (text_start, _) = encoder
        .apply(&Event::ContentBlockStart {
            index: 2,
            block: Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            },
        })
        .unwrap();
    let kinds: Vec<&str> = text_start.iter().map(|event| event.kind.as_str()).collect();
    assert_eq!(
        kinds,
        [
            "response.output_item.done",
            "response.output_item.added",
            "response.content_part.added",
        ],
        "the reasoning item closes just before the message item opens"
    );
}

#[test]
fn stream_encoder_maps_reasoning_summary_and_signature_loss() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder
        .apply(&Event::MessageStart {
            id: "resp_m9_out".to_string(),
            model: "o3-mini".to_string(),
        })
        .unwrap();
    let (started, start_losses) = encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: Block::Thinking {
                thinking: String::new(),
                signature: Some("opaque".to_string()),
                native: Vec::new(),
                kind: None,
            },
        })
        .unwrap();
    assert_eq!(
        started
            .iter()
            .map(|event| event.kind.as_str())
            .collect::<Vec<_>>(),
        [
            "response.output_item.added",
            "response.reasoning_summary_part.added",
        ]
    );
    assert_eq!(start_losses.len(), 1);
    let (delta, delta_losses) = encoder
        .apply(&Event::ContentBlockDelta {
            index: 0,
            delta: Delta::ThinkingDelta {
                text: "Plan.".to_string(),
            },
        })
        .unwrap();
    assert_eq!(delta[0].kind, "response.reasoning_summary_text.delta");
    assert!(delta_losses.is_empty());
    let (done, _) = encoder
        .apply(&Event::ContentBlockStop { index: 0 })
        .unwrap();
    assert_eq!(
        done.iter()
            .map(|event| event.kind.as_str())
            .collect::<Vec<_>>(),
        ["response.reasoning_summary_part.done"],
        "the reasoning item closes later, not at the thinking stop"
    );
    let (message, _) = encoder
        .apply(&Event::ContentBlockStart {
            index: 1,
            block: Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            },
        })
        .unwrap();
    assert_eq!(
        message
            .iter()
            .map(|event| event.kind.as_str())
            .collect::<Vec<_>>(),
        [
            "response.output_item.done",
            "response.output_item.added",
            "response.content_part.added",
        ]
    );
    let closed = &message[0].item.as_ref().unwrap();
    assert_eq!(closed.kind, "reasoning");
    assert_eq!(closed.status, "completed");
    assert_eq!(closed.summary[0].text, "Plan.");
}

#[test]
fn stream_decoder_errors() {
    let config = Config::default();

    // Flush without completed event is an error
    let mut d = StreamDecoder::new(&config);
    d.feed(&stream_created("r", "m")).unwrap();
    assert!(d.flush().is_err());

    // Flush twice is an error
    d.feed(&stream_completed("r", "m", 0, 0)).unwrap();
    assert!(d.flush().is_ok());
    assert!(d.flush().is_err());

    // Duplicate created is an error
    let mut d = StreamDecoder::new(&config);
    d.feed(&stream_created("r", "m")).unwrap();
    assert!(d.feed(&stream_created("r", "m")).is_err());

    // Item added before created is an error
    let mut d = StreamDecoder::new(&config);
    assert!(d.feed(&stream_item_added(0, "m")).is_err());

    // Non-consecutive output_index
    let mut d = StreamDecoder::new(&config);
    d.feed(&stream_created("r", "m")).unwrap();
    assert!(d.feed(&stream_item_added(1, "m")).is_err());
}

#[test]
fn stream_encoder_happy_path() {
    let config = Config::default();
    let mut e = StreamEncoder::new(&config);

    let (evs, _) = e
        .apply(&Event::MessageStart {
            id: "resp_1".to_string(),
            model: "gpt-4o-mini".to_string(),
        })
        .unwrap();
    assert_eq!(evs.len(), 1);
    assert_eq!(evs[0].kind, "response.created");

    let (evs, _) = e
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            },
        })
        .unwrap();
    assert_eq!(evs.len(), 2);
    assert_eq!(evs[0].kind, "response.output_item.added");
    assert_eq!(evs[1].kind, "response.content_part.added");

    let (evs, _) = e
        .apply(&Event::ContentBlockDelta {
            index: 0,
            delta: Delta::TextDelta {
                text: "Hi".to_string(),
            },
        })
        .unwrap();
    assert_eq!(evs.len(), 1);
    assert_eq!(evs[0].kind, "response.output_text.delta");

    let (evs, _) = e.apply(&Event::ContentBlockStop { index: 0 }).unwrap();
    assert_eq!(evs.len(), 2);
    assert_eq!(evs[0].kind, "response.output_text.done");
    assert_eq!(evs[1].kind, "response.content_part.done");

    let (evs, _) = e
        .apply(&Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage: Usage {
                input_tokens: 10,
                output_tokens: 2,
                ..Usage::default()
            },
            resumption: None,
        })
        .unwrap();
    assert_eq!(evs.len(), 2);
    assert_eq!(evs[0].kind, "response.output_item.done");
    assert_eq!(evs[1].kind, "response.completed");

    let (evs, _) = e.apply(&Event::MessageDone {}).unwrap();
    assert!(evs.is_empty());
}

fn custom_added(input: Option<&str>) -> StreamEvent {
    StreamEvent {
        kind: "response.output_item.added".into(),
        output_index: Some(0),
        item: Some(OutputItem {
            id: "ctc_0".into(),
            kind: "custom_tool_call".into(),
            call_id: "call_custom".into(),
            name: "exec".into(),
            input: input.map(str::to_string),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn custom_delta(item_id: &str, delta: &str) -> StreamEvent {
    StreamEvent {
        kind: "response.custom_tool_call_input.delta".into(),
        item_id: Some(item_id.into()),
        output_index: Some(0),
        delta: Some(delta.into()),
        ..Default::default()
    }
}

fn custom_input_done(input: Option<&str>) -> StreamEvent {
    StreamEvent {
        kind: "response.custom_tool_call_input.done".into(),
        item_id: Some("ctc_0".into()),
        output_index: Some(0),
        input: input.map(str::to_string),
        ..Default::default()
    }
}

fn custom_item_done(input: Option<&str>) -> StreamEvent {
    StreamEvent {
        kind: "response.output_item.done".into(),
        output_index: Some(0),
        item: Some(OutputItem {
            id: "ctc_0".into(),
            kind: "custom_tool_call".into(),
            call_id: "call_custom".into(),
            name: "exec".into(),
            input: input.map(str::to_string),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn custom_decoder() -> StreamDecoder {
    let mut decoder = StreamDecoder::new(&Config::default());
    decoder.feed(&stream_created("resp_custom", "m")).unwrap();
    decoder
}

#[test]
fn custom_stream_requires_added_input_and_rejects_mismatched_delta_snapshots() {
    let mut missing = custom_decoder();
    assert!(
        missing
            .feed(&custom_added(None))
            .unwrap_err()
            .to_string()
            .contains("input empty string")
    );

    let mut mismatch = custom_decoder();
    mismatch.feed(&custom_added(Some(""))).unwrap();
    mismatch.feed(&custom_delta("ctc_0", "opaque-a")).unwrap();
    assert!(
        mismatch
            .feed(&custom_input_done(Some("opaque-b")))
            .unwrap_err()
            .to_string()
            .contains("does not match input deltas")
    );

    let mut wrong_item = custom_decoder();
    wrong_item.feed(&custom_added(Some(""))).unwrap();
    assert!(
        wrong_item
            .feed(&custom_delta("other", "x"))
            .unwrap_err()
            .to_string()
            .contains("does not match")
    );
}

#[test]
fn custom_stream_accepts_repeated_identical_snapshots_and_checks_item_done() {
    let mut decoder = custom_decoder();
    decoder.feed(&custom_added(Some(""))).unwrap();
    decoder.feed(&custom_input_done(Some("opaque"))).unwrap();
    decoder.feed(&custom_input_done(Some("opaque"))).unwrap();
    let events = decoder.feed(&custom_item_done(Some("opaque"))).unwrap();
    assert_eq!(events.len(), 3);
    assert!(matches!(
        events[1],
        Event::ContentBlockDelta {
            delta: Delta::CustomToolInputDelta { .. },
            ..
        }
    ));

    let mut conflict = custom_decoder();
    conflict.feed(&custom_added(Some(""))).unwrap();
    conflict.feed(&custom_input_done(Some("opaque"))).unwrap();
    assert!(
        conflict
            .feed(&custom_item_done(Some("different")))
            .unwrap_err()
            .to_string()
            .contains("snapshots conflict")
    );
}

#[test]
fn custom_stream_empty_input_synthesizes_empty_delta_and_requires_done_input() {
    let mut decoder = custom_decoder();
    decoder.feed(&custom_added(Some(""))).unwrap();
    let events = decoder.feed(&custom_item_done(Some(""))).unwrap();
    assert_eq!(events.len(), 3);
    assert!(
        matches!(&events[1], Event::ContentBlockDelta { delta: Delta::CustomToolInputDelta { text }, .. } if text.is_empty())
    );

    let mut missing = custom_decoder();
    missing.feed(&custom_added(Some(""))).unwrap();
    assert!(
        missing
            .feed(&custom_input_done(None))
            .unwrap_err()
            .to_string()
            .contains("missing input field")
    );
}

#[test]
fn custom_stream_delta_presence_is_strict_and_empty_is_valid() {
    for raw in [
        r#"{"type":"response.custom_tool_call_input.delta","item_id":"ctc_0","output_index":0}"#,
        r#"{"type":"response.custom_tool_call_input.delta","item_id":"ctc_0","output_index":0,"delta":null}"#,
    ] {
        let mut decoder = custom_decoder();
        decoder.feed(&custom_added(Some(""))).unwrap();
        assert!(
            decoder
                .feed_json(raw)
                .unwrap_err()
                .to_string()
                .contains("missing delta field")
        );
    }
    let mut decoder = custom_decoder();
    decoder.feed(&custom_added(Some(""))).unwrap();
    decoder.feed(&custom_delta("ctc_0", "")).unwrap();
    let events = decoder.feed(&custom_item_done(Some(""))).unwrap();
    assert!(
        matches!(&events[1], Event::ContentBlockDelta { delta: Delta::CustomToolInputDelta { text }, .. } if text.is_empty())
    );
}

// The typed stream entrypoint validates terminal usage before committing the
// terminal state, so the event can be retried (spec/20 §2.2).
#[test]
fn terminal_usage_validation_precedes_the_commit() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    decoder.feed(&stream_created("r", "m")).unwrap();
    let mut bad = stream_completed("r", "m", 10, 2);
    bad.response.as_mut().unwrap().usage = Some(UsageWire {
        input_tokens: 10,
        output_tokens: 2,
        total_tokens: 12,
        input_token_details: Some(InputTokenDetailsWire {
            cached_tokens: -1,
            cache_write_tokens: None,
            cache_write_tokens_details: None,
        }),
        ..UsageWire::default()
    });
    assert!(decoder.feed(&bad).is_err());
    decoder.feed(&stream_completed("r", "m", 10, 2)).unwrap();
    decoder.flush().unwrap();
}

// Terminal status losses are rooted at the event's response member, so a root
// extension cannot steal their position (spec/11 §4).
#[test]
fn stream_terminal_losses_anchor_at_response() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    decoder.feed(&stream_created("r", "m")).unwrap();
    decoder
        .feed_json(
            r#"{"type":"response.failed","sequence_number":1,"response":{"id":"r","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"boom"},"service_tier":"default","output":[]},"vendor_extra":null,"response.error":null}"#,
        )
        .unwrap();
    let losses: Vec<(&str, &str)> = decoder
        .losses()
        .iter()
        .map(|loss| (loss.path.as_str(), loss.field.as_str()))
        .collect();
    // The literal root key "response.error" cannot steal the semantic loss's
    // position: that loss precedes service_tier and vendor_extra in source.
    assert_eq!(
        losses,
        [
            ("response.error", "error"),
            ("response.service_tier", "service_tier"),
            ("vendor_extra", "vendor_extra"),
            ("response.error", "response.error"),
        ]
    );
}

// A derived total outside int64 is a structural error on both entrypoints
// (spec/11 §5).
#[test]
fn derived_total_overflow_is_structural() {
    let usage = Usage {
        input_tokens: i64::MAX,
        output_tokens: 1,
        ..Usage::default()
    };
    let response = IrResponse {
        id: "r".to_string(),
        model: "m".to_string(),
        content: Vec::new(),
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage,
        resumption: None,
    };
    assert!(encode_response(&response, &Config::default()).is_err());

    let mut encoder = StreamEncoder::new(&Config::default());
    let mut decoder = StreamDecoder::new(&Config::default());
    fn apply(
        encoder: &mut StreamEncoder,
        decoder: &mut StreamDecoder,
        event: &Event,
    ) -> Vec<StreamEvent> {
        let (chunks, _) = encoder.apply(event).unwrap();
        for chunk in &chunks {
            decoder.feed(chunk).unwrap();
        }
        chunks
    }
    apply(
        &mut encoder,
        &mut decoder,
        &Event::MessageStart {
            id: "r".to_string(),
            model: "m".to_string(),
        },
    );
    apply(
        &mut encoder,
        &mut decoder,
        &Event::ContentBlockStart {
            index: 0,
            block: Block::Text {
                logprobs: None,
                text: "ok".to_string(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            },
        },
    );
    apply(
        &mut encoder,
        &mut decoder,
        &Event::ContentBlockStop { index: 0 },
    );
    assert!(
        encoder
            .apply(&Event::MessageDelta {
                stop_reason: StopReason::EndTurn,
                stop_sequence: None,
                usage,
                resumption: None,
            })
            .is_err()
    );
    // The rejected event leaves the active item open, so the retry closes it
    // instead of dropping response.output_item.done (spec/20 §2.2).
    let chunks = apply(
        &mut encoder,
        &mut decoder,
        &Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage: Usage {
                input_tokens: 1,
                output_tokens: 1,
                ..Usage::default()
            },
            resumption: None,
        },
    );
    assert_eq!(chunks.len(), 2);
    assert_eq!(chunks[0].kind, "response.output_item.done");
    assert_eq!(chunks[1].kind, "response.completed");
    decoder.flush().unwrap();
}

// A terminal stop reason without an equivalent is structural and must fail
// before closing output items, so the retry still emits them (spec/20 §2.2).
#[test]
fn rejected_terminal_stop_reason_permits_a_retry() {
    let mut encoder = StreamEncoder::new(&Config::default());
    let mut decoder = StreamDecoder::new(&Config::default());
    fn apply(
        encoder: &mut StreamEncoder,
        decoder: &mut StreamDecoder,
        event: &Event,
    ) -> Vec<StreamEvent> {
        let (chunks, _) = encoder.apply(event).unwrap();
        for chunk in &chunks {
            decoder.feed(chunk).unwrap();
        }
        chunks
    }
    apply(
        &mut encoder,
        &mut decoder,
        &Event::MessageStart {
            id: "r".to_string(),
            model: "m".to_string(),
        },
    );
    apply(
        &mut encoder,
        &mut decoder,
        &Event::ContentBlockStart {
            index: 0,
            block: Block::Text {
                logprobs: None,
                text: "ok".to_string(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            },
        },
    );
    // A terminal event submitted while a block is still open is a grammar
    // rejection; it must roll the loss ordinal back as well (spec/20 §2.2).
    assert!(
        encoder
            .apply(&Event::MessageDelta {
                stop_reason: StopReason::EndTurn,
                stop_sequence: None,
                usage: Usage {
                    input_tokens: 1,
                    output_tokens: 1,
                    ..Usage::default()
                },
                resumption: None,
            })
            .is_err()
    );
    apply(
        &mut encoder,
        &mut decoder,
        &Event::ContentBlockStop { index: 0 },
    );
    assert!(
        encoder
            .apply(&Event::MessageDelta {
                stop_reason: StopReason::Other,
                stop_sequence: None,
                usage: Usage {
                    input_tokens: 1,
                    output_tokens: 1,
                    ..Usage::default()
                },
                resumption: None,
            })
            .is_err()
    );
    assert!(
        encoder
            .apply(&Event::MessageDelta {
                stop_reason: StopReason::EndTurn,
                stop_sequence: None,
                usage: Usage {
                    input_tokens: 1,
                    output_tokens: 1,
                    input_tokens_details: Some(InputTokensDetails {
                        cached_tokens: -1,
                        cache_write_tokens: None,
                        cache_write_tokens_details: None
                    }),
                    ..Usage::default()
                },
                resumption: None,
            })
            .is_err()
    );
    // A rejected event must not advance the loss ordinal: the next signature
    // loss still anchors at this event's ordinal (spec/20 §2.2).
    let signature_event = Event::ContentBlockStart {
        index: 1,
        block: Block::Text {
            logprobs: None,
            text: "more".to_string(),
            citations: None,
            native: Vec::new(),
            signature: Some("sig".to_string()),
            phase: None,
        },
    };
    let (signature_chunks, signature_losses) = encoder.apply(&signature_event).unwrap();
    assert_eq!(signature_losses.len(), 1);
    assert_eq!(signature_losses[0].path, "events[3].block");
    for chunk in &signature_chunks {
        decoder.feed(chunk).unwrap();
    }
    let (stop_chunks, _) = encoder
        .apply(&Event::ContentBlockStop { index: 1 })
        .unwrap();
    for chunk in &stop_chunks {
        decoder.feed(chunk).unwrap();
    }
    let chunks = apply(
        &mut encoder,
        &mut decoder,
        &Event::MessageDelta {
            stop_reason: StopReason::EndTurn,
            stop_sequence: None,
            usage: Usage {
                input_tokens: 1,
                output_tokens: 1,
                ..Usage::default()
            },
            resumption: None,
        },
    );
    assert_eq!(chunks.len(), 2);
    assert_eq!(chunks[0].kind, "response.output_item.done");
    assert_eq!(chunks[1].kind, "response.completed");
    decoder.flush().unwrap();
}

// A streamed unsupported part anchors its semantic loss at the part's source
// position; a literal root key that spells the logical path cannot steal it
// (spec/02 §4.1 rule 6).
#[test]
fn stream_part_loss_anchors_at_source() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    decoder.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"output_image"},"vendor_extra":null,"output[0].content[0]":null}"#,
    ] {
        decoder.feed_json(raw).unwrap();
    }
    let got: Vec<(String, String, String)> = decoder
        .losses()
        .iter()
        .map(|loss| {
            (
                loss.path.clone(),
                loss.field.clone(),
                loss.reason.to_string(),
            )
        })
        .collect();
    let expected: Vec<(&str, &str, &str)> = vec![
        ("output[0].content[0]", "type", "unsupported-semantic"),
        ("vendor_extra", "vendor_extra", "unmapped-field"),
        (
            "output[0].content[0]",
            "output[0].content[0]",
            "unmapped-field",
        ),
    ];
    assert_eq!(
        got,
        expected
            .iter()
            .map(|(a, b, c)| ((*a).to_string(), (*b).to_string(), (*c).to_string()))
            .collect::<Vec<_>>()
    );
}

// A skipped part's whole-block loss absorbs unmodeled fields inside that
// part across its added/done and item snapshot events; a root extension keeps
// its own loss (spec/02 §4, spec/20 N-S-3).
#[test]
fn stream_part_loss_absorbs_part_members() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    decoder.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no","vendor_detail":null},"vendor_added":null}"#,
        r#"{"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no","vendor_done":null}}"#,
        r#"{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no","vendor_detail":null}]}}"#,
    ] {
        decoder.feed_json(raw).unwrap();
    }
    let got: Vec<(String, String, String)> = decoder
        .losses()
        .iter()
        .map(|loss| {
            (
                loss.path.clone(),
                loss.field.clone(),
                loss.reason.to_string(),
            )
        })
        .collect();
    let expected: Vec<(&str, &str, &str)> = vec![
        ("output[0].content[0]", "type", "unsupported-semantic"),
        ("vendor_added", "vendor_added", "unmapped-field"),
    ];
    assert_eq!(
        got,
        expected
            .iter()
            .map(|(a, b, c)| ((*a).to_string(), (*b).to_string(), (*c).to_string()))
            .collect::<Vec<_>>()
    );
}

// Reads the raw input events of a shared stream vector so the ordered-loss
// regression tests exercise the same source document as the golden set.
fn stream_vector_events(name: &str) -> Vec<Box<serde_json::value::RawValue>> {
    #[derive(serde::Deserialize)]
    struct Input {
        events: Vec<Box<serde_json::value::RawValue>>,
    }
    #[derive(serde::Deserialize)]
    struct Vector {
        input: Input,
    }
    let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../../vectors/responses/stream")
        .join(format!("{name}.json"));
    let raw = std::fs::read_to_string(path).expect("read stream vector");
    serde_json::from_str::<Vector>(&raw)
        .expect("parse stream vector")
        .input
        .events
}

// A skipped unit absorbs only its own payload: two skipped parts do not hide
// each other's snapshot members, a later supported part is audited again, an
// event-level extension keeps its loss, and the terminal response snapshot
// does not repeat a skipped unit's members (spec/02 §4, spec/20 N-S-3).
#[test]
fn stream_skipped_units_absorb_only_their_own_payload() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    for raw in stream_vector_events("skipped-unit-absorption-to-ir") {
        decoder.feed_json(raw.get()).unwrap();
    }
    let got: Vec<(String, String)> = decoder
        .losses()
        .iter()
        .map(|loss| (loss.path.clone(), loss.reason.to_string()))
        .collect();
    let expected: Vec<(&str, &str)> = vec![
        ("output[0].content[0]", "unsupported-semantic"),
        ("vendor_event", "unmapped-field"),
        ("output[0].content[1]", "unsupported-semantic"),
        ("part.vendor_added", "unmapped-field"),
        ("part.vendor_done", "unmapped-field"),
        ("item.content[2].vendor_out", "unmapped-field"),
        (
            "response.output[0].content[2].vendor_term_out",
            "unmapped-field",
        ),
    ];
    assert_eq!(
        got,
        expected
            .iter()
            .map(|(a, b)| ((*a).to_string(), (*b).to_string()))
            .collect::<Vec<_>>()
    );

    // A skipped item keeps its snapshot absorbed but not an extension on the
    // event root.
    let mut skipped = StreamDecoder::new(&config);
    skipped.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done","vendor_item":null}}"#,
        r#"{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done","vendor_snap":null},"vendor_event":null}"#,
    ] {
        skipped.feed_json(raw).unwrap();
    }
    assert_eq!(
        skipped
            .losses()
            .iter()
            .map(|loss| (loss.path.clone(), loss.reason.to_string()))
            .collect::<Vec<_>>(),
        vec![
            ("output[0]".to_string(), "unsupported-semantic".to_string()),
            ("vendor_event".to_string(), "unmapped-field".to_string()),
        ]
    );

    // The terminal snapshot is matched by item id and type, not array
    // position: omitting the skipped first item must not absorb the message
    // that shifts into its place.
    let mut shifted = StreamDecoder::new(&config);
    shifted.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done"}}"#,
        r#"{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done"}}"#,
        r#"{"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.content_part.added","sequence_number":4,"output_index":1,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":""}}"#,
        r#"{"type":"response.output_text.delta","sequence_number":5,"output_index":1,"item_id":"msg_1","content_index":0,"delta":"ok"}"#,
        r#"{"type":"response.output_text.done","sequence_number":6,"output_index":1,"item_id":"msg_1","content_index":0,"text":"ok"}"#,
        r#"{"type":"response.content_part.done","sequence_number":7,"output_index":1,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":"ok"}}"#,
        r#"{"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}}"#,
        r#"{"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","vendor_term":null}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}"#,
    ] {
        shifted.feed_json(raw).unwrap();
    }
    assert_eq!(
        shifted
            .losses()
            .iter()
            .map(|loss| (loss.path.clone(), loss.reason.to_string()))
            .collect::<Vec<_>>(),
        vec![
            ("output[0]".to_string(), "unsupported-semantic".to_string()),
            (
                "response.output[0].content[0].vendor_term".to_string(),
                "unmapped-field".to_string()
            ),
        ]
    );

    // A snapshot part that no longer matches the dropped part's native type is
    // not inside the dropped unit.
    let mut retyped = StreamDecoder::new(&config);
    retyped.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"a","vendor_a":null}}"#,
        r#"{"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"a"}}"#,
        r#"{"type":"response.content_part.added","sequence_number":4,"output_index":0,"item_id":"msg_1","content_index":1,"part":{"type":"output_text","text":""}}"#,
        r#"{"type":"response.output_text.delta","sequence_number":5,"output_index":0,"item_id":"msg_1","content_index":1,"delta":"ok"}"#,
        r#"{"type":"response.output_text.done","sequence_number":6,"output_index":0,"item_id":"msg_1","content_index":1,"text":"ok"}"#,
        r#"{"type":"response.content_part.done","sequence_number":7,"output_index":0,"item_id":"msg_1","content_index":1,"part":{"type":"output_text","text":"ok"}}"#,
        r#"{"type":"response.output_item.done","sequence_number":8,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"replaced","vendor_snap":null},{"type":"output_text","text":"ok"}]}}"#,
        r#"{"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}"#,
    ] {
        retyped.feed_json(raw).unwrap();
    }
    assert_eq!(
        retyped
            .losses()
            .iter()
            .map(|loss| (loss.path.clone(), loss.reason.to_string()))
            .collect::<Vec<_>>(),
        vec![
            (
                "output[0].content[0]".to_string(),
                "unsupported-semantic".to_string()
            ),
            (
                "item.content[0].vendor_snap".to_string(),
                "unmapped-field".to_string()
            ),
        ]
    );

    // A skipped reasoning summary part keeps its `summary[i]` path and is
    // anchored at the event's `part` member; it does not add an empty-summary
    // item loss on top.
    let mut summary = StreamDecoder::new(&config);
    summary.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"reasoning","id":"reason","summary":[]}}"#,
        r#"{"type":"response.reasoning_summary_part.added","sequence_number":2,"output_index":0,"item_id":"reason","content_index":0,"part":{"type":"vendor_summary","text":"x"},"vendor_after_part":null}"#,
        r#"{"type":"response.reasoning_summary_part.done","sequence_number":3,"output_index":0,"item_id":"reason","content_index":0,"part":{"type":"vendor_summary","text":"x"}}"#,
        r#"{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"reasoning","id":"reason","status":"completed","summary":[{"type":"vendor_summary","text":"x","vendor_snap":null}]}}"#,
        r#"{"type":"response.completed","sequence_number":5,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}"#,
    ] {
        summary.feed_json(raw).unwrap();
    }
    assert_eq!(
        summary
            .losses()
            .iter()
            .map(|loss| (loss.path.clone(), loss.reason.to_string()))
            .collect::<Vec<_>>(),
        vec![
            (
                "output[0].summary[0]".to_string(),
                "unsupported-semantic".to_string()
            ),
            (
                "vendor_after_part".to_string(),
                "unmapped-field".to_string()
            ),
        ]
    );

    // An empty item id cannot identify a snapshot entry when another streamed
    // item has the same empty id and type: the message keeps its loss.
    let mut empty_ids = StreamDecoder::new(&config);
    empty_ids.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"","role":"user","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"message","id":"","role":"user","status":"completed","content":[]}}"#,
        r#"{"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"type":"message","id":"","role":"assistant","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.content_part.added","sequence_number":4,"output_index":1,"item_id":"","content_index":0,"part":{"type":"output_text","text":""}}"#,
        r#"{"type":"response.output_text.delta","sequence_number":5,"output_index":1,"item_id":"","content_index":0,"delta":"ok"}"#,
        r#"{"type":"response.output_text.done","sequence_number":6,"output_index":1,"item_id":"","content_index":0,"text":"ok"}"#,
        r#"{"type":"response.content_part.done","sequence_number":7,"output_index":1,"item_id":"","content_index":0,"part":{"type":"output_text","text":"ok"}}"#,
        r#"{"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"message","id":"","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}}"#,
        r#"{"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","vendor_term":null}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}"#,
    ] {
        empty_ids.feed_json(raw).unwrap();
    }
    assert_eq!(
        empty_ids
            .losses()
            .iter()
            .map(|loss| (loss.path.clone(), loss.reason.to_string()))
            .collect::<Vec<_>>(),
        vec![
            ("output[0]".to_string(), "unsupported-semantic".to_string()),
            (
                "response.output[0].content[0].vendor_term".to_string(),
                "unmapped-field".to_string()
            ),
        ]
    );
}

// A stream part loss resolves through the root `part` member, so a literal
// key that spells the logical alias cannot steal its position (spec/02 §4.1
// rule 6).
#[test]
fn stream_part_loss_survives_literal_alias_key() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    decoder.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}"#,
        r#"{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"output_image"},"vendor_extra":null,"response.output[0].content[0]":null}"#,
    ] {
        decoder.feed_json(raw).unwrap();
    }
    let got: Vec<(String, String, String)> = decoder
        .losses()
        .iter()
        .map(|loss| {
            (
                loss.path.clone(),
                loss.field.clone(),
                loss.reason.to_string(),
            )
        })
        .collect();
    let expected: Vec<(&str, &str, &str)> = vec![
        ("output[0].content[0]", "type", "unsupported-semantic"),
        ("vendor_extra", "vendor_extra", "unmapped-field"),
        (
            "response.output[0].content[0]",
            "response.output[0].content[0]",
            "unmapped-field",
        ),
    ];
    assert_eq!(
        got,
        expected
            .iter()
            .map(|(a, b, c)| ((*a).to_string(), (*b).to_string(), (*c).to_string()))
            .collect::<Vec<_>>()
    );
}

// A literal root key that spells a dropped block's path cannot steal that
// block's semantic loss position: node-level losses resolve through
// collision-free (parent, member) keys (spec/02 §4.1 rule 6).
#[test]
fn dropped_audio_block_position_survives_literal_key() {
    let (_, losses) = decode_request_json(
        r#"{"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"go"},{"type":"input_audio","input_audio":{"data":"QQ==","format":"ogg"}}]}],"vendor_extra":null,"input[0].content[1]":null}"#,
        &Config::default(),
    )
    .unwrap();
    let got: Vec<(String, String, String)> = losses
        .iter()
        .map(|loss| {
            (
                loss.path.clone(),
                loss.field.clone(),
                loss.reason.to_string(),
            )
        })
        .collect();
    let expected: Vec<(&str, &str, &str)> = vec![
        ("input[0].content[1]", "type", "unsupported-semantic"),
        ("vendor_extra", "vendor_extra", "unmapped-field"),
        (
            "input[0].content[1]",
            "input[0].content[1]",
            "unmapped-field",
        ),
    ];
    assert_eq!(
        got,
        expected
            .iter()
            .map(|(a, b, c)| ((*a).to_string(), (*b).to_string(), (*c).to_string()))
            .collect::<Vec<_>>()
    );
}

// A terminal snapshot may repeat only some streamed custom_tool_call items,
// in any order (spec/20). Each repeated entry is matched by its identity.
#[test]
fn custom_terminal_snapshot_may_repeat_a_subset_in_any_order() {
    let config = Config::default();
    let call = |index: i64| {
        [
            format!(
                r#"{{"type":"response.output_item.added","sequence_number":1,"output_index":{index},"item":{{"type":"custom_tool_call","id":"ct_{index}","call_id":"cc{index}","name":"f","input":""}}}}"#
            ),
            format!(
                r#"{{"type":"response.custom_tool_call_input.delta","sequence_number":2,"output_index":{index},"item_id":"ct_{index}","delta":"x{index}"}}"#
            ),
            format!(
                r#"{{"type":"response.custom_tool_call_input.done","sequence_number":3,"output_index":{index},"item_id":"ct_{index}","input":"x{index}"}}"#
            ),
            format!(
                r#"{{"type":"response.output_item.done","sequence_number":4,"output_index":{index},"item":{{"type":"custom_tool_call","id":"ct_{index}","call_id":"cc{index}","name":"f","input":"x{index}"}}}}"#
            ),
        ]
    };
    let snapshot = |index: i64| {
        format!(
            r#"{{"type":"custom_tool_call","id":"ct_{index}","call_id":"cc{index}","name":"f","input":"x{index}"}}"#
        )
    };
    let terminal = |output: &str| {
        format!(
            r#"{{"type":"response.completed","response":{{"id":"r","object":"response","status":"completed","model":"m","output":[{output}],"usage":{{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}}}}"#
        )
    };
    let run = |output: String| {
        let mut decoder = StreamDecoder::new(&config);
        decoder.feed(&stream_created("r", "m")).unwrap();
        for index in 0..2 {
            for raw in call(index) {
                decoder.feed_json(&raw).unwrap();
            }
        }
        decoder.feed_json(&terminal(&output))
    };
    for output in [
        snapshot(0),
        snapshot(1),
        format!("{},{}", snapshot(1), snapshot(0)),
        String::new(),
    ] {
        assert!(run(output).is_ok(), "subset snapshot rejected");
    }
    // An entry that matches no completed call, and one that repeats an
    // identity with different content, stay structural errors.
    assert!(
        run(
            r#"{"type":"custom_tool_call","id":"ct_9","call_id":"cc9","name":"f","input":"x9"}"#
                .to_string()
        )
        .is_err()
    );
    assert!(
        run(
            r#"{"type":"custom_tool_call","id":"ct_0","call_id":"cc0","name":"f","input":"other"}"#
                .to_string()
        )
        .is_err()
    );
}

// A terminal snapshot is not decoded for custom_tool_call_output entries, so a
// malformed output member there does not fail the stream; the non-streaming
// decoder still rejects it as a structural error.
#[test]
fn terminal_custom_tool_output_member_is_not_decoded() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    decoder.feed(&stream_created("r", "m")).unwrap();
    for raw in [
        r#"{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"custom_tool_call_output","id":"cto","status":"in_progress","call_id":"cc","output":"ok"}}"#,
        r#"{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"custom_tool_call_output","id":"cto","status":"completed","call_id":"cc","output":"ok"}}"#,
        r#"{"type":"response.completed","sequence_number":3,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"custom_tool_call_output","id":"cto","status":"completed","call_id":"cc","output":5}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}"#,
    ] {
        decoder.feed_json(raw).unwrap();
    }
    assert!(
        decoder
            .losses()
            .iter()
            .any(|loss| loss.path == "output[0]"
                && loss.reason.to_string() == "unsupported-semantic")
    );
    assert!(
        decode_response_json(
            r#"{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"custom_tool_call_output","id":"cto","status":"completed","call_id":"cc","output":5}]}"#,
            &config,
        )
        .is_err()
    );
}

fn feed_reasoning_events(decoder: &mut StreamDecoder, events: &[&str]) -> Result<(), Error> {
    for raw in events {
        decoder.feed_json(raw)?;
    }
    Ok(())
}

#[test]
fn reasoning_done_and_snapshot_mismatches_are_structural_errors() {
    let config = Config::default();
    let summary_prefix = [
        r#"{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}"#,
        r#"{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}"#,
        r#"{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"summary_text","text":""}}"#,
        r#"{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs","content_index":0,"delta":"sum"}"#,
    ];
    let mut summary_done = StreamDecoder::new(&config);
    let mut events: Vec<&str> = summary_prefix.to_vec();
    events.push(
        r#"{"type":"response.reasoning_summary_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"other"}"#,
    );
    assert!(feed_reasoning_events(&mut summary_done, &events).is_err());

    let content_prefix = [
        r#"{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}"#,
        r#"{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}"#,
        r#"{"type":"response.content_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":""}}"#,
        r#"{"type":"response.reasoning_text.delta","output_index":0,"item_id":"rs","content_index":0,"delta":"step"}"#,
    ];
    let mut content_done = StreamDecoder::new(&config);
    let mut events: Vec<&str> = content_prefix.to_vec();
    events.push(
        r#"{"type":"response.reasoning_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"other"}"#,
    );
    assert!(feed_reasoning_events(&mut content_done, &events).is_err());

    let complete_prefix = [
        r#"{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}"#,
        r#"{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}"#,
        r#"{"type":"response.content_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":""}}"#,
        r#"{"type":"response.reasoning_text.delta","output_index":0,"item_id":"rs","content_index":0,"delta":"step"}"#,
        r#"{"type":"response.reasoning_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"step"}"#,
        r#"{"type":"response.content_part.done","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":"step"}}"#,
    ];
    let mut item_done = StreamDecoder::new(&config);
    let mut events: Vec<&str> = complete_prefix.to_vec();
    events.push(
        r#"{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"changed"}]}}"#,
    );
    assert!(feed_reasoning_events(&mut item_done, &events).is_err());

    let mut terminal = StreamDecoder::new(&config);
    let mut events: Vec<&str> = complete_prefix.to_vec();
    events.push(
        r#"{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"step"}]}}"#,
    );
    events.push(
        r#"{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"changed"}]}],"usage":{"input_tokens":0,"output_tokens":0}}}"#,
    );
    assert!(feed_reasoning_events(&mut terminal, &events).is_err());
}

#[test]
fn reasoning_snapshot_only_parts_record_one_loss() {
    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    feed_reasoning_events(
        &mut decoder,
        &[
            r#"{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}"#,
            r#"{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}"#,
            r#"{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"only"}]}}"#,
            r#"{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"only"}]}],"usage":{"input_tokens":0,"output_tokens":0}}}"#,
        ],
    )
    .unwrap();
    assert_eq!(decoder.losses().len(), 1);
    let loss = &decoder.losses()[0];
    assert_eq!(loss.path, "output[0].summary[0]");
    assert_eq!(loss.reason.to_string(), "unsupported-semantic");
    assert_eq!(
        loss.detail,
        "Responses reasoning summary part appears only in the output item snapshot and is not decoded from the stream"
    );
}
