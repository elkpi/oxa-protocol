//! Responses standard-field helpers shared by the non-streaming and
//! streaming codecs: message phase, reasoning content, and cache-write usage
//! (spec/11 N-R-13/N-R-13a, spec/20 N-S-11, since 4.2.0).

use oxa_ir::{
    CacheWriteTokensDetails, InputTokensDetails, Loss, LossReason, MESSAGE_PHASE_COMMENTARY,
    MESSAGE_PHASE_FINAL_ANSWER, OutputTokensDetails, THINKING_KIND_REASONING_TEXT, Usage,
};

use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    CacheWriteTokensDetailsWire, ContentPart, ContentValue, InputItem, InputTokenDetailsWire,
    OutputPart, OutputTokenDetailsWire, PART_TYPE_OUTPUT_TEXT, PART_TYPE_REASONING_TEXT, UsageWire,
};

/// Decodes an optional Responses message-item phase (spec/11 N-R-13a). An
/// absent or unknown phase reports one `unmapped-value` loss; a known phase
/// comes back as a non-empty string.
pub(crate) fn decode_message_phase(
    phase: Option<&str>,
    path: &str,
    losses: &mut Vec<Loss>,
) -> String {
    let Some(phase) = phase else {
        return String::new();
    };
    if phase == MESSAGE_PHASE_COMMENTARY || phase == MESSAGE_PHASE_FINAL_ANSWER {
        return phase.to_string();
    }
    losses.push(loss(
        format!("{path}.phase"),
        "phase",
        LossReason::UnmappedValue,
        format!("unknown Responses message phase {phase:?}"),
    ));
    String::new()
}

/// Applies a decoded phase to every text and refusal block of a message; a
/// carrier-less phase is reported by the caller (spec/11 N-R-13a).
pub(crate) fn apply_phase_to_blocks(blocks: &mut [oxa_ir::Block], phase: &str) -> bool {
    if phase.is_empty() {
        return false;
    }
    let mut applied = false;
    for block in blocks.iter_mut() {
        match block {
            oxa_ir::Block::Text { phase: slot, .. }
            | oxa_ir::Block::Refusal { phase: slot, .. } => {
                *slot = Some(phase.to_string());
                applied = true;
            }
            _ => {}
        }
    }
    applied
}

/// The loss for a phase with no text or refusal block carrier.
pub(crate) fn message_phase_no_carrier_loss(path: &str) -> Loss {
    loss(
        format!("{path}.phase"),
        "phase",
        LossReason::UnmappedField,
        "Responses message phase has no text or refusal block carrier",
    )
}

/// A wire phase pointer; an empty phase stays absent.
pub(crate) fn phase_ptr(phase: &str) -> Option<String> {
    if phase.is_empty() {
        None
    } else {
        Some(phase.to_string())
    }
}

/// One run of same-phase parts or blocks, for phase-grouped message encoding.
#[derive(Clone, Debug)]
pub(crate) struct PhaseRun<T> {
    pub phase: String,
    pub items: Vec<T>,
}

impl<T> Default for PhaseRun<T> {
    fn default() -> Self {
        Self {
            phase: String::new(),
            items: Vec::new(),
        }
    }
}

pub(crate) fn append_phase_run<T>(runs: &mut Vec<PhaseRun<T>>, phase: &str, item: T) {
    if runs.is_empty() || runs.last().is_none_or(|run| run.phase != phase) {
        runs.push(PhaseRun {
            phase: phase.to_string(),
            items: Vec::new(),
        });
    }
    runs.last_mut().expect("run just pushed").items.push(item);
}

/// Renders a thinking block as a reasoning part: reasoning content parts keep
/// their own `reasoning_text` type; summary parts render as output text
/// (spec/11 N-R-13a).
pub(crate) fn thinking_part(kind: Option<&str>, text: &str) -> OutputPart {
    if kind == Some(THINKING_KIND_REASONING_TEXT) {
        OutputPart {
            kind: PART_TYPE_REASONING_TEXT.to_string(),
            text: text.to_string(),
            ..OutputPart::default()
        }
    } else {
        OutputPart {
            kind: PART_TYPE_OUTPUT_TEXT.to_string(),
            text: text.to_string(),
            annotations: Vec::new(),
            ..OutputPart::default()
        }
    }
}

fn push_reasoning_content_block(blocks: &mut Vec<oxa_ir::Block>, text: &str) {
    blocks.push(oxa_ir::Block::Thinking {
        thinking: text.to_string(),
        signature: None,
        kind: Some(THINKING_KIND_REASONING_TEXT.to_string()),
        native: Vec::new(),
    });
}

fn reasoning_content_loss(path: &str, index: usize, kind: &str) -> Loss {
    loss(
        format!("{path}[{index}]"),
        "type",
        LossReason::UnsupportedSemantic,
        format!("Responses reasoning content type {kind:?} has no IR equivalent"),
    )
}

fn decode_reasoning_parts<'a>(
    parts: impl IntoIterator<Item = (&'a str, &'a str)>,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Vec<oxa_ir::Block> {
    let mut blocks = Vec::new();
    for (index, (kind, text)) in parts.into_iter().enumerate() {
        if kind != PART_TYPE_REASONING_TEXT {
            losses.push(reasoning_content_loss(path, index, kind));
            continue;
        }
        push_reasoning_content_block(&mut blocks, text);
    }
    blocks
}

/// Decodes reasoning-item `content` parts of a non-streaming response item.
pub(crate) fn decode_reasoning_content(
    parts: &[OutputPart],
    path: &str,
    losses: &mut Vec<Loss>,
) -> Vec<oxa_ir::Block> {
    decode_reasoning_parts(
        parts
            .iter()
            .map(|part| (part.kind.as_str(), part.text.as_str())),
        path,
        losses,
    )
}

/// Decodes reasoning-item `content` parts carried as input message parts.
pub(crate) fn decode_reasoning_content_input(
    parts: &[ContentPart],
    path: &str,
    losses: &mut Vec<Loss>,
) -> Vec<oxa_ir::Block> {
    decode_reasoning_parts(
        parts
            .iter()
            .map(|part| (part.kind.as_str(), part.text.as_str())),
        path,
        losses,
    )
}

/// The reasoning parts of a request input item: the `content` member of a
/// reasoning item is an array of output parts (spec/11 N-R-13a); any other
/// shape is a structural error.
pub(crate) fn input_reasoning_content<'a>(
    item: &'a InputItem,
    path: &str,
) -> Result<&'a [ContentPart], Error> {
    match &item.content {
        None => Ok(&[]),
        Some(ContentValue::Parts(parts)) => Ok(parts.as_slice()),
        Some(ContentValue::Text(_)) => Err(Error::new(format!(
            "responses: {path}: reasoning content is not an array"
        ))),
    }
}

/// Decodes Responses usage into the IR, enforcing the shared IR usage shape
/// (spec/01 §4.2, spec/11 §4).
pub(crate) fn decode_usage(wire: Option<&UsageWire>) -> Result<Usage, Error> {
    let Some(wire) = wire else {
        return Ok(Usage::default());
    };
    let mut usage = Usage {
        input_tokens: wire.input_tokens,
        output_tokens: wire.output_tokens,
        ..Usage::default()
    };
    if let Some(details) = &wire.input_token_details {
        usage.input_tokens_details = Some(InputTokensDetails {
            cached_tokens: details.cached_tokens,
            cache_write_tokens: details.cache_write_tokens,
            cache_write_tokens_details: details.cache_write_tokens_details.map(|cw| {
                CacheWriteTokensDetails {
                    ttl_30m_tokens: cw.ttl_30m_tokens,
                    ttl_12h_tokens: cw.ttl_12h_tokens,
                }
            }),
        });
    }
    if let Some(details) = &wire.output_token_details {
        usage.output_tokens_details = Some(OutputTokensDetails {
            reasoning_tokens: details.reasoning_tokens,
        });
    }
    oxa_ir::validate_usage(&usage).map_err(|error| Error::new(format!("responses: {error}")))?;
    Ok(usage)
}

/// Encodes IR usage into the Responses wire shape, deriving `total_tokens`
/// and enforcing the shared IR usage shape (spec/01 §4.2, spec/11 §5).
pub(crate) fn encode_usage(usage: &Usage) -> Result<UsageWire, Error> {
    oxa_ir::validate_usage(usage).map_err(|error| Error::new(format!("responses: {error}")))?;
    let total_tokens = usage
        .input_tokens
        .checked_add(usage.output_tokens)
        .ok_or_else(|| Error::new("responses: derived total_tokens exceeds int64"))?;
    Ok(UsageWire {
        input_tokens: usage.input_tokens,
        output_tokens: usage.output_tokens,
        total_tokens,
        input_token_details: usage
            .input_tokens_details
            .map(|details| InputTokenDetailsWire {
                cached_tokens: details.cached_tokens,
                cache_write_tokens: details.cache_write_tokens,
                cache_write_tokens_details: details.cache_write_tokens_details.map(|cw| {
                    CacheWriteTokensDetailsWire {
                        ttl_30m_tokens: cw.ttl_30m_tokens,
                        ttl_12h_tokens: cw.ttl_12h_tokens,
                    }
                }),
            }),
        output_token_details: usage
            .output_tokens_details
            .map(|details| OutputTokenDetailsWire {
                reasoning_tokens: details.reasoning_tokens,
            }),
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decode_message_phase_reports_unknown_values_once() {
        let mut losses = Vec::new();
        assert_eq!(decode_message_phase(None, "output[0]", &mut losses), "");
        assert_eq!(
            decode_message_phase(Some("commentary"), "output[0]", &mut losses),
            "commentary"
        );
        assert_eq!(
            decode_message_phase(Some("final_answer"), "output[0]", &mut losses),
            "final_answer"
        );
        assert!(losses.is_empty());
        assert_eq!(
            decode_message_phase(Some("draft"), "output[0]", &mut losses),
            ""
        );
        assert_eq!(losses.len(), 1);
        assert_eq!(losses[0].reason, LossReason::UnmappedValue);
        assert_eq!(losses[0].path, "output[0].phase");
    }

    #[test]
    fn phase_runs_group_consecutive_same_phase_items() {
        let mut runs: Vec<PhaseRun<u8>> = Vec::new();
        append_phase_run(&mut runs, "a", 1);
        append_phase_run(&mut runs, "a", 2);
        append_phase_run(&mut runs, "", 3);
        append_phase_run(&mut runs, "a", 4);
        assert_eq!(runs.len(), 3);
        assert_eq!(runs[0].items, vec![1, 2]);
        assert_eq!(runs[1].items, vec![3]);
        assert_eq!(runs[2].items, vec![4]);
    }

    #[test]
    fn thinking_part_distinguishes_content_from_summary() {
        let content = thinking_part(Some("reasoning_text"), "step");
        assert_eq!(content.kind, PART_TYPE_REASONING_TEXT);
        assert_eq!(content.text, "step");
        let summary = thinking_part(None, "sum");
        assert_eq!(summary.kind, PART_TYPE_OUTPUT_TEXT);
        assert!(summary.annotations.is_empty());
    }

    #[test]
    fn phase_ptr_keeps_empty_absent() {
        assert!(phase_ptr("").is_none());
        assert_eq!(phase_ptr("commentary").as_deref(), Some("commentary"));
    }
}
