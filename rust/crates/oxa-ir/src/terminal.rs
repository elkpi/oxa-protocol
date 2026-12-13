//! Non-document response terminal companion and terminal-time validation
//! (spec/01 §4.1, spec/02 §4.2, spec/20 §2.2).

use crate::{Block, Error, Loss, LossReason, StopReason, Usage};

/// Normalized class of a native response terminal state (spec/01 §4.1).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum TerminalCategory {
    Completed,
    RequiresAction,
    Incomplete,
    Failed,
    Cancelled,
    BudgetExceeded,
    Refusal,
}

impl TerminalCategory {
    pub fn as_str(&self) -> &'static str {
        match self {
            TerminalCategory::Completed => "completed",
            TerminalCategory::RequiresAction => "requires_action",
            TerminalCategory::Incomplete => "incomplete",
            TerminalCategory::Failed => "failed",
            TerminalCategory::Cancelled => "cancelled",
            TerminalCategory::BudgetExceeded => "budget_exceeded",
            TerminalCategory::Refusal => "refusal",
        }
    }
}

/// Non-document companion data for an explicit response entry. It is never
/// serialized into IR JSON, and default entries neither return nor infer it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Terminal {
    pub category: TerminalCategory,
    /// Recognized source token: `max_output_tokens` or `content_filter` for a
    /// Responses incomplete reason, `refusal` for a refusal signal, otherwise
    /// the native status. `None` when no token was recognized.
    pub native: Option<String>,
}

/// Tool-call block forms present in content. `any` covers all three,
/// `function_like` ordinary and custom calls, `function` only ordinary calls.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct ToolCallPresence {
    pub any: bool,
    pub function_like: bool,
    pub function: bool,
}

pub fn classify_tool_calls(blocks: &[Block]) -> ToolCallPresence {
    let mut presence = ToolCallPresence {
        any: false,
        function_like: false,
        function: false,
    };
    for block in blocks {
        match block {
            Block::ToolUse { .. } => {
                presence.any = true;
                presence.function_like = true;
                presence.function = true;
            }
            Block::CustomToolUse { .. } => {
                presence.any = true;
                presence.function_like = true;
            }
            Block::ApplyPatchToolUse { .. } => presence.any = true,
            _ => {}
        }
    }
    presence
}

/// The single refusal loss of a terminal state the target face cannot
/// represent (spec/02 §4.2). The detail carries only the closed-set category.
pub fn terminal_not_encodable_loss(terminal: &Terminal) -> Loss {
    Loss {
        path: "response.status".to_string(),
        field: "status".to_string(),
        reason: LossReason::UnsupportedSemantic,
        detail: format!(
            "terminal state \"{}\" has no equivalent on the target face",
            terminal.category.as_str()
        ),
    }
}

/// Reports a structural error when a terminal companion disagrees with its
/// response's stop reason (spec/01 §4.1).
pub fn validate_terminal(terminal: &Terminal, stop: StopReason) -> Result<(), Error> {
    let ok = match terminal.category {
        TerminalCategory::Completed => stop == StopReason::EndTurn,
        TerminalCategory::RequiresAction => stop == StopReason::ToolUse,
        TerminalCategory::Refusal => stop == StopReason::Refusal,
        TerminalCategory::Incomplete => match terminal.native.as_deref() {
            Some("max_output_tokens") => stop == StopReason::MaxTokens,
            Some("content_filter") => stop == StopReason::Other,
            _ => matches!(stop, StopReason::MaxTokens | StopReason::Other),
        },
        TerminalCategory::Failed
        | TerminalCategory::Cancelled
        | TerminalCategory::BudgetExceeded => stop == StopReason::Other,
    };
    if ok {
        Ok(())
    } else {
        Err(Error::Custom(format!(
            "ir: terminal category \"{}\" does not match stop reason \"{}\"",
            terminal.category.as_str(),
            stop_as_str(stop)
        )))
    }
}

fn stop_as_str(stop: StopReason) -> &'static str {
    match stop {
        StopReason::EndTurn => "end_turn",
        StopReason::MaxTokens => "max_tokens",
        StopReason::StopSequence => "stop_sequence",
        StopReason::ToolUse => "tool_use",
        StopReason::Refusal => "refusal",
        StopReason::Other => "other",
    }
}

/// Validates every present usage count before a terminal event commits.
pub fn validate_usage(usage: &Usage) -> Result<(), Error> {
    let check = |value: i64, path: &str| -> Result<(), Error> {
        if value < 0 {
            Err(Error::Custom(format!(
                "{path} must be a non-negative signed int64 integer"
            )))
        } else {
            Ok(())
        }
    };
    check(usage.input_tokens, "usage.input_tokens")?;
    check(usage.output_tokens, "usage.output_tokens")?;
    if let Some(value) = usage.cache_read_input_tokens {
        check(value, "usage.cache_read_input_tokens")?;
    }
    if let Some(value) = usage.cache_creation_input_tokens {
        check(value, "usage.cache_creation_input_tokens")?;
    }
    if let Some(details) = usage.input_tokens_details {
        check(
            details.cached_tokens,
            "usage.input_tokens_details.cached_tokens",
        )?;
    }
    if let Some(details) = usage.output_tokens_details {
        check(
            details.reasoning_tokens,
            "usage.output_tokens_details.reasoning_tokens",
        )?;
    }
    Ok(())
}
