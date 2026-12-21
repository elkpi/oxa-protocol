//! Shared Gemini usage metadata codec (spec/18 §5, N-GM-52).

use oxa_ir::{InputTokensDetails, Loss, LossReason, OutputTokensDetails, Usage};

use crate::error::Error;
use crate::types::UsageMetadata;

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.to_string(),
        field: field.to_string(),
        reason,
        detail: detail.to_string(),
    }
}

fn non_negative(value: Option<i64>, name: &str) -> Result<Option<i64>, Error> {
    if let Some(count) = value
        && count < 0
    {
        return Err(Error::new(format!(
            "gemini: usageMetadata.{name} must be non-negative"
        )));
    }
    Ok(value)
}

pub(crate) fn decode_usage_metadata(
    meta: Option<&UsageMetadata>,
    losses: &mut Vec<Loss>,
) -> Result<Usage, Error> {
    let Some(meta) = meta else {
        return Ok(Usage::default());
    };
    let known: [&str; 5] = [
        "promptTokenCount",
        "candidatesTokenCount",
        "thoughtsTokenCount",
        "cachedContentTokenCount",
        "totalTokenCount",
    ];
    for (key, present) in [
        (
            "toolUsePromptTokenCount",
            meta.tool_use_prompt_token_count.is_some(),
        ),
        ("promptTokensDetails", meta.prompt_tokens_details.is_some()),
        (
            "candidatesTokensDetails",
            meta.candidates_tokens_details.is_some(),
        ),
    ] {
        if present {
            losses.push(loss(
                &format!("usageMetadata.{key}"),
                key,
                LossReason::UnmappedField,
                &format!("Gemini usage field {key} has no IR equivalent"),
            ));
        }
    }
    for (key, _) in &meta.extra {
        if !known.contains(&key.as_str()) {
            losses.push(loss(
                &format!("usageMetadata.{key}"),
                key,
                LossReason::UnmappedField,
                &format!("Gemini usage field {key} has no IR equivalent"),
            ));
        }
    }
    let prompt = non_negative(meta.prompt_token_count, "promptTokenCount")?;
    let candidates = non_negative(meta.candidates_token_count, "candidatesTokenCount")?;
    let thoughts = non_negative(meta.thoughts_token_count, "thoughtsTokenCount")?;
    let cached = non_negative(meta.cached_content_token_count, "cachedContentTokenCount")?;
    let _ = non_negative(meta.total_token_count, "totalTokenCount")?;
    let output_tokens = candidates
        .unwrap_or(0)
        .checked_add(thoughts.unwrap_or(0))
        .ok_or_else(|| {
            Error::new(
                "gemini: usageMetadata candidatesTokenCount + thoughtsTokenCount exceeds int64",
            )
        })?;
    let usage = Usage {
        input_tokens: prompt.unwrap_or(0),
        output_tokens,
        cache_read_input_tokens: None,
        cache_creation_input_tokens: None,
        input_tokens_details: cached.map(|cached| InputTokensDetails {
            cached_tokens: cached,
            cache_write_tokens: None,
            cache_write_tokens_details: None,
        }),
        output_tokens_details: thoughts.map(|thoughts| OutputTokensDetails {
            reasoning_tokens: thoughts,
        }),
    };
    oxa_ir::validate_usage(&usage).map_err(|error| Error::new(format!("gemini: {error}")))?;
    Ok(usage)
}

pub(crate) fn encode_usage_metadata(usage: &Usage) -> Result<(UsageMetadata, Vec<Loss>), Error> {
    oxa_ir::validate_usage(usage).map_err(|error| Error::new(format!("gemini: {error}")))?;
    let reasoning = usage
        .output_tokens_details
        .map(|details| details.reasoning_tokens)
        .unwrap_or(0);
    if reasoning > usage.output_tokens {
        return Err(Error::new("gemini: reasoning tokens exceed output tokens"));
    }
    let candidates = usage.output_tokens - reasoning;
    let total = usage
        .input_tokens
        .checked_add(usage.output_tokens)
        .ok_or_else(|| Error::new("gemini: usage total exceeds int64"))?;
    let metadata = UsageMetadata {
        prompt_token_count: Some(usage.input_tokens),
        candidates_token_count: Some(candidates),
        total_token_count: Some(total),
        thoughts_token_count: if usage.output_tokens_details.is_some() {
            Some(reasoning)
        } else {
            None
        },
        cached_content_token_count: usage
            .input_tokens_details
            .map(|details| details.cached_tokens),
        ..UsageMetadata::default()
    };
    Ok((metadata, oxa_ir::cache_write_usage_omissions(usage)))
}
