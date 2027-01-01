use oxa_ir::{Block, Delta, Event, StopReason, Terminal, TerminalCategory, Usage};
use oxa_responses::{Config, StreamEncoder};

fn make_terminal(category: TerminalCategory, native: Option<&str>) -> Terminal {
    Terminal {
        category,
        native: native.map(str::to_string),
    }
}

fn start() -> Event {
    Event::MessageStart {
        id: "r".to_string(),
        model: "m".to_string(),
    }
}

fn delta(stop: StopReason, usage: Usage, terminal: Option<&Terminal>) -> Event {
    let _ = terminal;
    Event::MessageDelta {
        stop_reason: stop,
        stop_sequence: None,
        usage,
        resumption: None,
    }
}

#[test]
fn stream_encoder_writes_failed_and_incomplete() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let (events, losses) = encoder
        .apply_with_terminal(
            &delta(StopReason::Other, Usage::default(), None),
            Some(&make_terminal(TerminalCategory::Failed, Some("failed"))),
        )
        .unwrap();
    assert!(losses.is_empty());
    assert_eq!(events.len(), 1);
    assert_eq!(events[0].kind, "response.failed");

    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let (events, _) = encoder
        .apply_with_terminal(
            &delta(StopReason::MaxTokens, Usage::default(), None),
            Some(&make_terminal(
                TerminalCategory::Incomplete,
                Some("max_output_tokens"),
            )),
        )
        .unwrap();
    assert_eq!(events[0].kind, "response.incomplete");
    assert_eq!(
        events[0]
            .response
            .as_ref()
            .unwrap()
            .incomplete_details
            .as_ref()
            .unwrap()
            .reason,
        "max_output_tokens"
    );
}

#[test]
fn stream_encoder_refuses_cancelled_and_closes() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let terminal = make_terminal(TerminalCategory::Cancelled, Some("cancelled"));
    let (events, losses) = encoder
        .apply_with_terminal(
            &delta(StopReason::Other, Usage::default(), None),
            Some(&terminal),
        )
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses, vec![oxa_ir::terminal_not_encodable_loss(&terminal)]);
    assert!(encoder.apply(&Event::MessageDone {}).unwrap().0.is_empty());
    assert!(encoder.apply(&Event::MessageDone {}).is_err());
}

#[test]
fn stream_encoder_requires_a_retained_call() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let terminal = make_terminal(TerminalCategory::RequiresAction, Some("requires_action"));
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::ToolUse, Usage::default(), None),
                Some(&terminal),
            )
            .is_err()
    );
    let (events, _) = encoder
        .apply_with_terminal(
            &delta(StopReason::EndTurn, Usage::default(), None),
            Some(&make_terminal(
                TerminalCategory::Completed,
                Some("completed"),
            )),
        )
        .unwrap();
    assert_eq!(events[0].kind, "response.completed");
}

#[test]
fn stream_encoder_writes_requires_action_only_with_a_call() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: Block::ToolUse {
                id: "c".to_string(),
                name: "f".to_string(),
                input: "{}".to_string(),
                signature: None,
                native: Vec::new(),
            },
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
    let (events, _) = encoder
        .apply_with_terminal(
            &delta(StopReason::ToolUse, Usage::default(), None),
            Some(&make_terminal(
                TerminalCategory::RequiresAction,
                Some("requires_action"),
            )),
        )
        .unwrap();
    assert_eq!(events[0].kind, "response.completed");
}

#[test]
fn permanent_refusal_validates_usage_before_committing() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let terminal = make_terminal(TerminalCategory::Cancelled, Some("cancelled"));
    assert!(
        encoder
            .apply_with_terminal(
                &delta(
                    StopReason::Other,
                    Usage {
                        input_tokens: -1,
                        ..Usage::default()
                    },
                    None,
                ),
                Some(&terminal),
            )
            .is_err()
    );
    let (events, losses) = encoder
        .apply_with_terminal(
            &delta(StopReason::Other, Usage::default(), None),
            Some(&terminal),
        )
        .unwrap();
    assert!(events.is_empty());
    assert_eq!(losses.len(), 1);
}

#[test]
fn default_apply_ignores_no_companion() {
    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    let (events, _) = encoder
        .apply(&delta(StopReason::EndTurn, Usage::default(), None))
        .unwrap();
    assert_eq!(events[0].kind, "response.completed");
}

#[test]
fn terminal_rejection_does_not_shift_later_loss_ordinals() {
    fn signature_loss_path(encoder: &mut StreamEncoder) -> String {
        let (_, losses) = encoder
            .apply(&Event::ContentBlockStart {
                index: 0,
                block: Block::Text {
                    text: String::new(),
                    citations: None,
                    logprobs: None,
                    signature: Some("sig".to_string()),
                    native: Vec::new(),
                    phase: None,
                },
            })
            .unwrap();
        losses[0].path.clone()
    }

    let mut control = StreamEncoder::new(&Config::default());
    control.apply(&start()).unwrap();
    let expected = signature_loss_path(&mut control);

    let mut encoder = StreamEncoder::new(&Config::default());
    encoder.apply(&start()).unwrap();
    assert!(
        encoder
            .apply_with_terminal(
                &delta(StopReason::EndTurn, Usage::default(), None),
                Some(&make_terminal(TerminalCategory::Failed, Some("failed"),)),
            )
            .is_err()
    );
    assert_eq!(signature_loss_path(&mut encoder), expected);
}
