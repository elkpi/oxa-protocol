use oxa_ir::{
    Block, Event, InputTokensDetails, Loss, LossReason, OutputTokensDetails, StopReason, Terminal,
    TerminalCategory, ToolCallPresence, Usage, classify_tool_calls, terminal_not_encodable_loss,
    validate_terminal, validate_usage,
};

fn text_block() -> Block {
    Block::Text {
        text: "x".to_string(),
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
        phase: None,
    }
}

fn tool_block() -> Block {
    Block::ToolUse {
        id: "c".to_string(),
        name: "f".to_string(),
        input: "{}".to_string(),
        signature: None,
        native: Vec::new(),
    }
}

fn custom_block() -> Block {
    Block::CustomToolUse {
        id: "c".to_string(),
        name: "f".to_string(),
        input: "x".to_string(),
        native: Vec::new(),
    }
}

fn apply_patch_block() -> Block {
    Block::ApplyPatchToolUse {
        id: "p".to_string(),
        status: oxa_ir::ApplyPatchCallStatus::Completed,
        operation: oxa_ir::ApplyPatchOperation::DeleteFile {
            path: "a".to_string(),
        },
        native: Vec::new(),
    }
}

fn terminal(category: TerminalCategory) -> Terminal {
    Terminal {
        category,
        native: None,
    }
}

#[test]
fn classify_tool_calls_reports_present_forms() {
    assert_eq!(
        classify_tool_calls(&[text_block()]),
        ToolCallPresence {
            any: false,
            function_like: false,
            function: false
        }
    );
    assert_eq!(
        classify_tool_calls(&[tool_block()]),
        ToolCallPresence {
            any: true,
            function_like: true,
            function: true
        }
    );
    assert_eq!(
        classify_tool_calls(&[custom_block()]),
        ToolCallPresence {
            any: true,
            function_like: true,
            function: false
        }
    );
    assert_eq!(
        classify_tool_calls(&[apply_patch_block()]),
        ToolCallPresence {
            any: true,
            function_like: false,
            function: false
        }
    );
    assert_eq!(
        classify_tool_calls(&[text_block(), apply_patch_block(), custom_block()]),
        ToolCallPresence {
            any: true,
            function_like: true,
            function: false
        }
    );
}

#[test]
fn terminal_not_encodable_loss_uses_the_closed_set_detail() {
    assert_eq!(
        terminal_not_encodable_loss(&terminal(TerminalCategory::Cancelled)),
        Loss {
            path: "response.status".to_string(),
            field: "status".to_string(),
            reason: LossReason::UnsupportedSemantic,
            detail: "terminal state \"cancelled\" has no equivalent on the target face".to_string(),
        }
    );
}

#[test]
fn validate_terminal_accepts_matching_categories() {
    for (category, stop) in [
        (TerminalCategory::Completed, StopReason::EndTurn),
        (TerminalCategory::RequiresAction, StopReason::ToolUse),
        (TerminalCategory::Incomplete, StopReason::MaxTokens),
        (TerminalCategory::Incomplete, StopReason::Other),
        (TerminalCategory::Failed, StopReason::Other),
        (TerminalCategory::Cancelled, StopReason::Other),
        (TerminalCategory::BudgetExceeded, StopReason::Other),
        (TerminalCategory::Refusal, StopReason::Refusal),
    ] {
        assert!(
            validate_terminal(&terminal(category), stop).is_ok(),
            "{category:?} with {stop:?}"
        );
    }
    for (category, stop) in [
        (TerminalCategory::Completed, StopReason::ToolUse),
        (TerminalCategory::Failed, StopReason::EndTurn),
        (TerminalCategory::Refusal, StopReason::Other),
    ] {
        assert!(validate_terminal(&terminal(category), stop).is_err());
    }
}

#[test]
fn validate_terminal_binds_the_recognized_incomplete_native_reasons() {
    let incomplete = |native: &str| Terminal {
        category: TerminalCategory::Incomplete,
        native: Some(native.to_string()),
    };
    assert!(validate_terminal(&incomplete("max_output_tokens"), StopReason::Other).is_err());
    assert!(validate_terminal(&incomplete("content_filter"), StopReason::MaxTokens).is_err());
    assert!(validate_terminal(&incomplete("max_output_tokens"), StopReason::MaxTokens).is_ok());
    assert!(validate_terminal(&incomplete("content_filter"), StopReason::Other).is_ok());
}

#[test]
fn validate_usage_rejects_negative_counts_and_details() {
    assert!(validate_usage(&Usage::default()).is_ok());
    assert!(
        validate_usage(&Usage {
            input_tokens: -1,
            ..Usage::default()
        })
        .is_err()
    );
    assert!(
        validate_usage(&Usage {
            output_tokens: -1,
            ..Usage::default()
        })
        .is_err()
    );
    assert!(
        validate_usage(&Usage {
            cache_read_input_tokens: Some(-1),
            ..Usage::default()
        })
        .is_err()
    );
    assert!(
        validate_usage(&Usage {
            cache_creation_input_tokens: Some(-1),
            ..Usage::default()
        })
        .is_err()
    );
    assert!(
        validate_usage(&Usage {
            input_tokens_details: Some(InputTokensDetails {
                cached_tokens: -1,
                cache_write_tokens: None,
                cache_write_tokens_details: None
            }),
            ..Usage::default()
        })
        .is_err()
    );
    assert!(
        validate_usage(&Usage {
            output_tokens_details: Some(OutputTokensDetails {
                reasoning_tokens: -1
            }),
            ..Usage::default()
        })
        .is_err()
    );
}

#[test]
fn ir_event_json_has_no_terminal_member() {
    let value = serde_json::to_value(Event::MessageDelta {
        stop_reason: StopReason::Other,
        stop_sequence: None,
        usage: Usage::default(),
        resumption: None,
    })
    .expect("serialize");
    assert!(value.get("terminal").is_none());
}
