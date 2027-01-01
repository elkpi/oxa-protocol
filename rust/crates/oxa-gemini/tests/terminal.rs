use oxa_gemini::{Config, StreamEncoder, encode_response_with_terminal};
use oxa_ir::{
    ApplyPatchCallStatus, ApplyPatchOperation, Block, Delta, Event, Response as IrResponse,
    StopReason, Terminal, TerminalCategory, Usage,
};

fn make_terminal(category: TerminalCategory, native: Option<&str>) -> Terminal {
    Terminal {
        category,
        native: native.map(str::to_string),
    }
}

fn response(stop_reason: StopReason, content: Vec<Block>) -> IrResponse {
    IrResponse {
        id: "r".to_string(),
        model: "m".to_string(),
        content,
        stop_reason,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    }
}

fn tool_use_block() -> Block {
    Block::ToolUse {
        id: "call_1".to_string(),
        name: "get_weather".to_string(),
        input: "{}".to_string(),
        signature: None,
        native: Vec::new(),
    }
}

fn custom_tool_block() -> Block {
    Block::CustomToolUse {
        id: "call_1".to_string(),
        name: "shell".to_string(),
        input: "echo hi".to_string(),
        native: Vec::new(),
    }
}

fn apply_patch_block() -> Block {
    Block::ApplyPatchToolUse {
        id: "call_1".to_string(),
        status: ApplyPatchCallStatus::Completed,
        operation: ApplyPatchOperation::CreateFile {
            path: "a.txt".to_string(),
            diff: "+a".to_string(),
        },
        native: Vec::new(),
    }
}

fn start() -> Event {
    Event::MessageStart {
        id: "r".to_string(),
        model: "m".to_string(),
    }
}

fn delta(stop: StopReason, usage: Usage) -> Event {
    Event::MessageDelta {
        stop_reason: stop,
        stop_sequence: None,
        usage,
        resumption: None,
    }
}

#[test]
fn completed_and_refusal_delegate_to_the_default_encoder() {
    let (wire, losses) = encode_response_with_terminal(
        &response(StopReason::EndTurn, Vec::new()),
        &make_terminal(TerminalCategory::Completed, Some("completed")),
        &Config::default(),
    )
    .unwrap();
    assert!(losses.is_empty());
    assert_eq!(wire.unwrap().candidates[0].finish_reason, "STOP");

    let (wire, losses) = encode_response_with_terminal(
        &response(StopReason::Refusal, Vec::new()),
        &make_terminal(TerminalCategory::Refusal, Some("refusal")),
        &Config::default(),
    )
    .unwrap();
    assert!(losses.is_empty());
    assert_eq!(wire.unwrap().candidates[0].finish_reason, "SAFETY");
}

#[test]
fn unrepresentable_statuses_return_no_document_and_one_loss() {
    for category in [
        TerminalCategory::Failed,
        TerminalCategory::Incomplete,
        TerminalCategory::Cancelled,
        TerminalCategory::BudgetExceeded,
    ] {
        let terminal = make_terminal(category, None);
        let (wire, losses) = encode_response_with_terminal(
            &response(StopReason::Other, Vec::new()),
            &terminal,
            &Config::default(),
        )
        .unwrap();
        assert!(wire.is_none());
        assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
    }
}

#[test]
fn requires_action_needs_an_ordinary_tool_call() {
    let terminal = make_terminal(TerminalCategory::RequiresAction, Some("requires_action"));
    assert!(
        encode_response_with_terminal(
            &response(StopReason::ToolUse, Vec::new()),
            &terminal,
            &Config::default(),
        )
        .is_err()
    );

    for block in [custom_tool_block(), apply_patch_block()] {
        let (wire, losses) = encode_response_with_terminal(
            &response(StopReason::ToolUse, vec![block]),
            &terminal,
            &Config::default(),
        )
        .unwrap();
        assert!(wire.is_none());
        assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
    }

    let (wire, _) = encode_response_with_terminal(
        &response(StopReason::ToolUse, vec![tool_use_block()]),
        &terminal,
        &Config::default(),
    )
    .unwrap();
    assert_eq!(wire.unwrap().candidates[0].finish_reason, "STOP");
}

#[test]
fn negative_usage_is_a_structural_error_before_any_refusal() {
    let mut resp = response(StopReason::Other, Vec::new());
    resp.usage.input_tokens = -1;
    assert!(
        encode_response_with_terminal(
            &resp,
            &make_terminal(TerminalCategory::Failed, None),
            &Config::default(),
        )
        .is_err()
    );
}

#[test]
fn stream_failed_closes_and_duplicate_done_errors() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let terminal = make_terminal(TerminalCategory::Failed, None);
    let (events, losses) = encoder
        .apply_with_terminal(&delta(StopReason::Other, Usage::default()), Some(&terminal))
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
    assert!(encoder.apply(&Event::MessageDone {}).unwrap().0.is_empty());
    assert!(encoder.apply(&Event::MessageDone {}).is_err());
}

#[test]
fn stream_requires_action_without_a_call_is_retryable() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let terminal = make_terminal(TerminalCategory::RequiresAction, Some("requires_action"));
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::ToolUse, Usage::default()),
                Some(&terminal),
            )
            .is_err()
    );
    let (events, _) = encoder
        .apply_with_terminal(
            &delta(StopReason::EndTurn, Usage::default()),
            Some(&make_terminal(
                TerminalCategory::Completed,
                Some("completed"),
            )),
        )
        .unwrap();
    assert_eq!(events[0].candidates[0].finish_reason, "STOP");
}

#[test]
fn stream_requires_action_with_a_tool_block_emits_stop() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: tool_use_block(),
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockDelta {
            index: 0,
            delta: Delta::InputJsonDelta {
                partial_json: "{}".to_string(),
            },
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockStop { index: 0 })
        .unwrap();
    let (events, losses) = encoder
        .apply_with_terminal(
            &delta(StopReason::ToolUse, Usage::default()),
            Some(&make_terminal(
                TerminalCategory::RequiresAction,
                Some("requires_action"),
            )),
        )
        .unwrap();
    assert!(losses.is_empty());
    assert_eq!(events[0].candidates[0].finish_reason, "STOP");
}

#[test]
fn stream_default_apply_ignores_the_companion() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let (events, losses) = encoder
        .apply(&delta(StopReason::EndTurn, Usage::default()))
        .unwrap();
    assert!(losses.is_empty());
    assert_eq!(events[0].candidates[0].finish_reason, "STOP");
}

#[test]
fn stream_negative_usage_and_details_are_retryable() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let terminal = make_terminal(TerminalCategory::Failed, None);
    let mut bad = Usage {
        input_tokens: -1,
        ..Usage::default()
    };
    assert!(
        encoder
            .apply_with_terminal(&delta(StopReason::Other, bad), Some(&terminal))
            .is_err()
    );
    bad.input_tokens = 0;
    bad.output_tokens = -1;
    assert!(
        encoder
            .apply_with_terminal(&delta(StopReason::Other, bad), Some(&terminal))
            .is_err()
    );
    let (_, losses) = encoder
        .apply_with_terminal(&delta(StopReason::Other, Usage::default()), Some(&terminal))
        .unwrap();
    assert_eq!(losses.len(), 1);
}

#[test]
fn unsupported_non_tool_stream_blocks_stay_structural_errors() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    assert!(
        encoder
            .apply(&Event::ContentBlockStart {
                index: 0,
                block: custom_tool_block(),
            })
            .is_err()
    );
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::ToolUse, Usage::default()),
                Some(&make_terminal(
                    TerminalCategory::RequiresAction,
                    Some("requires_action"),
                )),
            )
            .is_err()
    );
}

#[test]
fn terminal_rejection_does_not_shift_later_loss_ordinals() {
    fn stop_sequence_loss_path(encoder: &mut StreamEncoder) -> String {
        let (_, losses) = encoder
            .apply(&Event::MessageDelta {
                stop_reason: StopReason::StopSequence,
                stop_sequence: Some("END".to_string()),
                usage: Usage::default(),
                resumption: None,
            })
            .unwrap();
        losses[0].path.clone()
    }

    let mut control = StreamEncoder::new(&Config::default());
    control.apply(&start()).unwrap();
    let expected = stop_sequence_loss_path(&mut control);

    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, Usage::default()),
                Some(&make_terminal(TerminalCategory::Failed, None)),
            )
            .is_err()
    );
    assert_eq!(stop_sequence_loss_path(&mut encoder), expected);
}

#[test]
fn stream_rejects_reasoning_beyond_output_before_committing() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let bad = Usage {
        output_tokens: 1,
        output_tokens_details: Some(oxa_ir::OutputTokensDetails {
            reasoning_tokens: 2,
        }),
        ..Usage::default()
    };
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, bad),
                Some(&make_terminal(
                    TerminalCategory::Completed,
                    Some("completed"),
                ))
            )
            .is_err()
    );
    let (events, _) = encoder
        .apply_with_terminal(
            &delta(StopReason::EndTurn, Usage::default()),
            Some(&make_terminal(
                TerminalCategory::Completed,
                Some("completed"),
            )),
        )
        .unwrap();
    assert_eq!(events[0].candidates[0].finish_reason, "STOP");
}

#[test]
fn token_count_overflow_is_a_structural_error_not_a_panic() {
    let huge = Usage {
        input_tokens: i64::MAX,
        output_tokens: 1,
        ..Usage::default()
    };
    assert!(
        encode_response_with_terminal(
            &response(StopReason::EndTurn, Vec::new()),
            &make_terminal(TerminalCategory::Completed, Some("completed")),
            &Config::default(),
        )
        .is_ok()
    );
    let mut resp = response(StopReason::EndTurn, Vec::new());
    resp.usage = huge;
    assert!(
        encode_response_with_terminal(
            &resp,
            &make_terminal(TerminalCategory::Completed, Some("completed")),
            &Config::default(),
        )
        .is_err()
    );
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, huge),
                Some(&make_terminal(
                    TerminalCategory::Completed,
                    Some("completed"),
                ))
            )
            .is_err()
    );
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, Usage::default()),
                Some(&make_terminal(
                    TerminalCategory::Completed,
                    Some("completed"),
                )),
            )
            .is_ok()
    );
}

#[test]
fn stream_requires_message_start_before_terminal() {
    let mut encoder = StreamEncoder::new(&Config::default());
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, Usage::default()),
                Some(&make_terminal(
                    TerminalCategory::Completed,
                    Some("completed"),
                )),
            )
            .is_err()
    );
    encoder.apply(&start()).unwrap();
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, Usage::default()),
                Some(&make_terminal(
                    TerminalCategory::Completed,
                    Some("completed"),
                )),
            )
            .is_ok()
    );
}

#[test]
fn empty_tool_name_is_structural() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let bad = Event::ContentBlockStart {
        index: 0,
        block: Block::ToolUse {
            id: "c".to_string(),
            name: String::new(),
            input: "{}".to_string(),
            signature: None,
            native: Vec::new(),
        },
    };
    assert!(encoder.apply(&bad).is_err());
    encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: tool_use_block(),
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockStop { index: 0 })
        .unwrap();
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::ToolUse, Usage::default()),
                Some(&make_terminal(
                    TerminalCategory::RequiresAction,
                    Some("requires_action"),
                )),
            )
            .is_ok()
    );

    let invalid = response(
        StopReason::ToolUse,
        vec![Block::ToolUse {
            id: "c".to_string(),
            name: String::new(),
            input: "{}".to_string(),
            signature: None,
            native: Vec::new(),
        }],
    );
    assert!(
        encode_response_with_terminal(
            &invalid,
            &make_terminal(TerminalCategory::RequiresAction, Some("requires_action")),
            &Config::default(),
        )
        .is_err()
    );
}
