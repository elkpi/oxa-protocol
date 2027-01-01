//! Responses-standard optional fields carried on IR blocks and usage
//! (spec/11 N-R-13/N-R-13a, spec/01 §4.2, since 4.2.0).
//!
//! Faces with no equivalent member report an ordered `unmapped-field` loss
//! through the omission helpers here; an invalid phase or thinking kind is a
//! structural error, never a silent drop.

use crate::loss::{Loss, LossReason};
use crate::request::Block;
use crate::response::{InputTokensDetails, Usage};

/// Marks a Responses reasoning summary part (`ThinkingBlock.kind`, since 4.2.0).
pub const THINKING_KIND_SUMMARY: &str = "summary";
/// Marks a Responses reasoning content part (`ThinkingBlock.kind`, since 4.2.0).
pub const THINKING_KIND_REASONING_TEXT: &str = "reasoning_text";

/// `commentary`, a Responses message-item phase value (spec/11, since 4.2.0).
pub const MESSAGE_PHASE_COMMENTARY: &str = "commentary";
/// `final_answer`, a Responses message-item phase value (spec/11, since 4.2.0).
pub const MESSAGE_PHASE_FINAL_ANSWER: &str = "final_answer";

/// Reports whether kind is an accepted `ThinkingBlock` kind; the empty string
/// stands for an absent kind.
pub fn valid_thinking_kind(kind: &str) -> bool {
    kind.is_empty() || kind == THINKING_KIND_SUMMARY || kind == THINKING_KIND_REASONING_TEXT
}

/// Reports whether phase is an accepted Responses message phase; the empty
/// string stands for an absent phase.
pub fn valid_message_phase(phase: &str) -> bool {
    phase.is_empty() || phase == MESSAGE_PHASE_COMMENTARY || phase == MESSAGE_PHASE_FINAL_ANSWER
}

/// Validates Responses-specific optional fields on a block before a face
/// encoder renders it, recursing into tool-result and custom-tool output
/// content. An invalid non-empty message phase or unknown thinking kind is a
/// structural error (spec/11 N-R-13/N-R-13a).
pub fn validate_block_standard_fields(block: &Block, path: &str) -> Result<(), String> {
    match block {
        Block::Text { phase, .. } | Block::Refusal { phase, .. } => {
            if let Some(phase) = phase
                && !valid_message_phase(phase)
            {
                return Err(format!("{path}.phase {phase:?} is not supported"));
            }
        }
        Block::Thinking { kind, .. } => {
            if let Some(kind) = kind
                && !valid_thinking_kind(kind)
            {
                return Err(format!("{path}.kind {kind:?} is not supported"));
            }
        }
        Block::ToolResult { content, .. } => {
            validate_block_standard_fields_list(content, &format!("{path}.content"))?;
        }
        Block::CustomToolResult {
            output: crate::request::CustomToolOutput::Content(content),
            ..
        } => {
            validate_block_standard_fields_list(content, &format!("{path}.output"))?;
        }
        _ => {}
    }
    Ok(())
}

fn validate_block_standard_fields_list(blocks: &[Block], path: &str) -> Result<(), String> {
    for (i, block) in blocks.iter().enumerate() {
        validate_block_standard_fields(block, &format!("{path}[{i}]"))?;
    }
    Ok(())
}

/// Enforces IR usage invariants shared by face codecs: every present count is
/// non-negative, `input_tokens_details` carries `cached_tokens` whenever
/// present, and `output_tokens_details` carries `reasoning_tokens` whenever
/// present (spec/01 §4.2).
pub fn validate_usage(usage: &Usage) -> Result<(), String> {
    if usage.input_tokens < 0 {
        return Err("usage.input_tokens must be a non-negative integer".to_string());
    }
    if usage.output_tokens < 0 {
        return Err("usage.output_tokens must be a non-negative integer".to_string());
    }
    if let Some(value) = usage.cache_read_input_tokens
        && value < 0
    {
        return Err("usage.cache_read_input_tokens must be a non-negative integer".into());
    }
    if let Some(value) = usage.cache_creation_input_tokens
        && value < 0
    {
        return Err("usage.cache_creation_input_tokens must be a non-negative integer".into());
    }
    if let Some(details) = &usage.input_tokens_details {
        validate_input_tokens_details(details)?;
    }
    if let Some(details) = &usage.output_tokens_details
        && details.reasoning_tokens < 0
    {
        return Err(
            "usage.output_tokens_details.reasoning_tokens must be a non-negative integer".into(),
        );
    }
    Ok(())
}

/// Enforces the IR usage-detail shape shared by all face encoders and the IR
/// JSON codec: when the object is present, `cached_tokens` is required and
/// every present count is non-negative (spec/01 §4.2).
pub fn validate_input_tokens_details(details: &InputTokensDetails) -> Result<(), String> {
    if details.cached_tokens < 0 {
        return Err(
            "usage.input_tokens_details.cached_tokens must be a non-negative integer".into(),
        );
    }
    if let Some(value) = details.cache_write_tokens
        && value < 0
    {
        return Err(
            "usage.input_tokens_details.cache_write_tokens must be a non-negative integer".into(),
        );
    }
    if let Some(cw) = &details.cache_write_tokens_details {
        if let Some(value) = cw.ttl_30m_tokens
            && value < 0
        {
            return Err(
                "usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens must be a non-negative integer"
                    .into(),
            );
        }
        if let Some(value) = cw.ttl_12h_tokens
            && value < 0
        {
            return Err(
                "usage.input_tokens_details.cache_write_tokens_details.ttl_12h_tokens must be a non-negative integer"
                    .into(),
            );
        }
    }
    Ok(())
}

fn standard_field_loss(path: &str, field: &str, detail: &str) -> Loss {
    Loss {
        path: path.to_string(),
        field: field.to_string(),
        reason: LossReason::UnmappedField,
        detail: detail.to_string(),
    }
}

/// Reports a Responses message phase omitted by a face that has no
/// message-phase field. Absent or empty phases produce no loss.
pub fn phase_omissions(path: &str, phase: Option<&str>) -> Vec<Loss> {
    if phase.is_none_or(str::is_empty) {
        return Vec::new();
    }
    vec![standard_field_loss(
        path,
        "phase",
        "Responses message phase has no representation on the target face",
    )]
}

/// Reports a Responses reasoning part kind omitted by a face whose reasoning
/// channel has no summary/content distinction. Absent or empty kinds produce
/// no loss.
pub fn thinking_kind_omissions(path: &str, kind: Option<&str>) -> Vec<Loss> {
    if kind.is_none_or(str::is_empty) {
        return Vec::new();
    }
    vec![standard_field_loss(
        path,
        "kind",
        "Responses reasoning part kind has no representation on the target face",
    )]
}

/// Reports cache-write token detail breakdowns omitted by a face with no
/// equivalent usage detail member.
pub fn cache_write_details_omissions(usage: &Usage) -> Vec<Loss> {
    let Some(details) = &usage.input_tokens_details else {
        return Vec::new();
    };
    if details.cache_write_tokens_details.is_none() {
        return Vec::new();
    }
    vec![standard_field_loss(
        "usage.input_tokens_details.cache_write_tokens_details",
        "cache_write_tokens_details",
        "cache-write token detail breakdown has no representation on the target face",
    )]
}

/// Reports cache-write usage fields omitted by a face that has no equivalent
/// usage detail members.
pub fn cache_write_usage_omissions(usage: &Usage) -> Vec<Loss> {
    let Some(details) = &usage.input_tokens_details else {
        return Vec::new();
    };
    let mut losses = Vec::new();
    if details.cache_write_tokens.is_some() {
        losses.push(standard_field_loss(
            "usage.input_tokens_details.cache_write_tokens",
            "cache_write_tokens",
            "cache-write token usage has no representation on the target face",
        ));
    }
    losses.extend(cache_write_details_omissions(usage));
    losses
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn phase_and_kind_accept_only_the_documented_values() {
        assert!(valid_message_phase(""));
        assert!(valid_message_phase(MESSAGE_PHASE_COMMENTARY));
        assert!(valid_message_phase(MESSAGE_PHASE_FINAL_ANSWER));
        assert!(!valid_message_phase("draft"));
        assert!(valid_thinking_kind(""));
        assert!(valid_thinking_kind(THINKING_KIND_SUMMARY));
        assert!(valid_thinking_kind(THINKING_KIND_REASONING_TEXT));
        assert!(!valid_thinking_kind("encrypted"));
    }

    #[test]
    fn omission_helpers_stay_silent_without_the_field() {
        assert!(phase_omissions("content[0].phase", None).is_empty());
        assert!(phase_omissions("content[0].phase", Some("")).is_empty());
        assert!(thinking_kind_omissions("content[0].kind", None).is_empty());
        assert!(thinking_kind_omissions("content[0].kind", Some("")).is_empty());
        let usage = Usage::default();
        assert!(cache_write_usage_omissions(&usage).is_empty());
        assert_eq!(
            phase_omissions("content[0].phase", Some("final_answer")).len(),
            1
        );
        assert_eq!(
            thinking_kind_omissions("content[0].kind", Some("summary")).len(),
            1
        );
    }

    #[test]
    fn cache_write_omissions_cover_tokens_and_details() {
        let usage = Usage {
            input_tokens_details: Some(InputTokensDetails {
                cached_tokens: 4,
                cache_write_tokens: Some(2),
                cache_write_tokens_details: Some(crate::response::CacheWriteTokensDetails {
                    ttl_30m_tokens: Some(1),
                    ttl_12h_tokens: Some(1),
                }),
            }),
            ..Default::default()
        };
        let losses = cache_write_usage_omissions(&usage);
        assert_eq!(losses.len(), 2);
        assert_eq!(
            losses[0].path,
            "usage.input_tokens_details.cache_write_tokens"
        );
        assert_eq!(
            losses[1].path,
            "usage.input_tokens_details.cache_write_tokens_details"
        );
    }

    #[test]
    fn block_validation_rejects_unknown_phase_and_kind() {
        let bad_phase = Block::Text {
            text: "hi".into(),
            citations: None,
            logprobs: None,
            signature: None,
            phase: Some("draft".into()),
            native: Vec::new(),
        };
        assert_eq!(
            validate_block_standard_fields(&bad_phase, "content[0]"),
            Err("content[0].phase \"draft\" is not supported".to_string())
        );
        let bad_kind = Block::Thinking {
            thinking: "hmm".into(),
            signature: None,
            kind: Some("encrypted".into()),
            native: Vec::new(),
        };
        assert_eq!(
            validate_block_standard_fields(&bad_kind, "content[0]"),
            Err("content[0].kind \"encrypted\" is not supported".to_string())
        );
    }

    #[test]
    fn block_validation_recurses_into_tool_results() {
        let nested = Block::ToolResult {
            tool_use_id: "t1".into(),
            status: None,
            content: vec![Block::Text {
                text: "ok".into(),
                citations: None,
                logprobs: None,
                signature: None,
                phase: Some("nope".into()),
                native: Vec::new(),
            }],
            is_error: None,
            native: Vec::new(),
        };
        assert!(validate_block_standard_fields(&nested, "content[0]").is_err());
    }

    #[test]
    fn usage_validation_requires_non_negative_counts() {
        let usage = Usage {
            input_tokens: -1,
            ..Default::default()
        };
        assert!(validate_usage(&usage).is_err());
        let usage = Usage {
            output_tokens_details: Some(crate::response::OutputTokensDetails {
                reasoning_tokens: -2,
            }),
            ..Default::default()
        };
        assert!(validate_usage(&usage).is_err());
        let usage = Usage {
            input_tokens_details: Some(InputTokensDetails {
                cached_tokens: 3,
                cache_write_tokens: Some(-1),
                cache_write_tokens_details: None,
            }),
            ..Default::default()
        };
        assert!(validate_usage(&usage).is_err());
    }
}
