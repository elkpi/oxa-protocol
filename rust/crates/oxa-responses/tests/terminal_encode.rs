use oxa_ir::{
    Block, Response as IrResponse, StopReason, Terminal, TerminalCategory, Usage,
    terminal_not_encodable_loss,
};
use oxa_responses::{Config, decode_response_with_terminal, encode_response_with_terminal};

fn make_terminal(category: TerminalCategory, native: Option<&str>) -> Terminal {
    Terminal {
        category,
        native: native.map(str::to_string),
    }
}

fn ir_response(stop: StopReason, content: Vec<Block>) -> IrResponse {
    IrResponse {
        id: "r".to_string(),
        model: "m".to_string(),
        content,
        stop_reason: stop,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    }
}

fn text() -> Block {
    Block::Text {
        text: "hi".to_string(),
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
        phase: None,
    }
}

fn tool() -> Block {
    Block::ToolUse {
        id: "c".to_string(),
        name: "f".to_string(),
        input: "{}".to_string(),
        signature: None,
        native: Vec::new(),
    }
}

#[test]
fn encode_response_with_terminal_writes_the_native_statuses() {
    let completed = encode_response_with_terminal(
        &ir_response(StopReason::EndTurn, vec![text()]),
        &make_terminal(TerminalCategory::Completed, Some("completed")),
        &Config::default(),
    )
    .unwrap();
    assert_eq!(completed.0.unwrap().status, "completed");

    let requires = encode_response_with_terminal(
        &ir_response(StopReason::ToolUse, vec![tool()]),
        &make_terminal(TerminalCategory::RequiresAction, Some("requires_action")),
        &Config::default(),
    )
    .unwrap();
    assert_eq!(requires.0.unwrap().status, "completed");

    for (native, stop) in [
        ("max_output_tokens", StopReason::MaxTokens),
        ("content_filter", StopReason::Other),
    ] {
        let result = encode_response_with_terminal(
            &ir_response(stop, vec![text()]),
            &make_terminal(TerminalCategory::Incomplete, Some(native)),
            &Config::default(),
        )
        .unwrap();
        let wire = result.0.unwrap();
        assert_eq!(wire.status, "incomplete");
        assert_eq!(wire.incomplete_details.unwrap().reason, native);
    }

    let failed = encode_response_with_terminal(
        &ir_response(StopReason::Other, vec![text()]),
        &make_terminal(TerminalCategory::Failed, Some("failed")),
        &Config::default(),
    )
    .unwrap();
    assert_eq!(failed.0.unwrap().status, "failed");
}

#[test]
fn encode_response_with_terminal_refuses_unrepresentable_states() {
    for category in [
        TerminalCategory::Cancelled,
        TerminalCategory::BudgetExceeded,
    ] {
        let terminal = make_terminal(category, Some(category.as_str()));
        let (value, losses) = encode_response_with_terminal(
            &ir_response(StopReason::Other, vec![text()]),
            &terminal,
            &Config::default(),
        )
        .unwrap();
        assert!(value.is_none());
        assert_eq!(losses, vec![terminal_not_encodable_loss(&terminal)]);
    }
    let unknown_incomplete = make_terminal(TerminalCategory::Incomplete, None);
    let (value, losses) = encode_response_with_terminal(
        &ir_response(StopReason::Other, vec![text()]),
        &unknown_incomplete,
        &Config::default(),
    )
    .unwrap();
    assert!(value.is_none());
    assert_eq!(
        losses,
        vec![terminal_not_encodable_loss(&unknown_incomplete)]
    );
}

#[test]
fn requires_action_needs_a_retained_call() {
    let terminal = make_terminal(TerminalCategory::RequiresAction, Some("requires_action"));
    assert!(
        encode_response_with_terminal(
            &ir_response(StopReason::ToolUse, vec![text()]),
            &terminal,
            &Config::default(),
        )
        .is_err()
    );
    assert!(
        encode_response_with_terminal(
            &ir_response(StopReason::ToolUse, vec![tool()]),
            &terminal,
            &Config::default(),
        )
        .is_ok()
    );
}

#[test]
fn failed_with_refusal_content_round_trips_as_failed() {
    let refusal = Block::Refusal {
        refusal: "no".to_string(),
        category: None,
        native: Vec::new(),
        phase: None,
    };
    let (wire, _) = encode_response_with_terminal(
        &ir_response(StopReason::Other, vec![refusal]),
        &make_terminal(TerminalCategory::Failed, Some("failed")),
        &Config::default(),
    )
    .unwrap();
    let wire = wire.unwrap();
    assert!(wire.error.is_some());
    let (_, terminal, _) = decode_response_with_terminal(&wire, &Config::default()).unwrap();
    assert_eq!(
        terminal.map(|terminal| terminal.category),
        Some(TerminalCategory::Failed)
    );
}

#[test]
fn terminal_rejects_invalid_usage_even_when_permanently_refused() {
    let mut resp = ir_response(StopReason::Other, vec![text()]);
    resp.usage = Usage {
        input_tokens: -1,
        ..Usage::default()
    };
    let result = encode_response_with_terminal(
        &resp,
        &make_terminal(TerminalCategory::Cancelled, Some("cancelled")),
        &Config::default(),
    );
    assert!(result.is_err(), "invalid usage must be a structural error");
}
