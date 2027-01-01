//! Response-side IR types (spec/01 §4).

use serde::{Deserialize, Serialize};

use crate::request::Block;

/// Opaque Anthropic Messages resumption token (spec/12 N-AN-25, since 4.6.0).
/// Token presence is preserved: `Some(String::new())` is present.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Resumption {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "token", default, skip_serializing_if = "Option::is_none")]
    pub token: Option<String>,
}

/// A model response, face-neutral (spec/01 §4.1). `content` MAY be empty
/// (an event stream with zero blocks aggregates to this); it is always
/// serialized, even as `[]`.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Response {
    #[serde(rename = "id")]
    pub id: String,
    #[serde(rename = "model")]
    pub model: String,
    #[serde(rename = "content")]
    pub content: Vec<Block>,
    #[serde(rename = "stop_reason")]
    pub stop_reason: StopReason,
    #[serde(
        rename = "stop_sequence",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub stop_sequence: Option<String>,
    #[serde(rename = "usage")]
    pub usage: Usage,
    #[serde(
        rename = "resumption",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub resumption: Option<Resumption>,
}

/// Terminal reason (spec/01 §4.1). `other` is the escape hatch for
/// face-native stop reasons with no IR equivalent; mapping to it MUST
/// record a loss (spec/02).
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum StopReason {
    #[serde(rename = "end_turn")]
    EndTurn,
    #[serde(rename = "max_tokens")]
    MaxTokens,
    #[serde(rename = "stop_sequence")]
    StopSequence,
    #[serde(rename = "tool_use")]
    ToolUse,
    #[serde(rename = "refusal")]
    Refusal,
    #[serde(rename = "other")]
    Other,
}

/// Fine-grained input token usage (spec/01 §4.2).
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct InputTokensDetails {
    #[serde(rename = "cached_tokens")]
    pub cached_tokens: i64,
    /// Input tokens written to the prompt cache (since 4.2.0).
    #[serde(
        rename = "cache_write_tokens",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub cache_write_tokens: Option<i64>,
    /// Cache-write retention breakdown (since 4.2.0).
    #[serde(
        rename = "cache_write_tokens_details",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub cache_write_tokens_details: Option<CacheWriteTokensDetails>,
}

/// TTL breakdown of cache-write input tokens (spec/01 §4.2, since 4.2.0).
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct CacheWriteTokensDetails {
    #[serde(
        rename = "ttl_30m_tokens",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub ttl_30m_tokens: Option<i64>,
    #[serde(
        rename = "ttl_12h_tokens",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub ttl_12h_tokens: Option<i64>,
}

/// Fine-grained output token usage (spec/01 §4.2).
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct OutputTokensDetails {
    #[serde(rename = "reasoning_tokens")]
    pub reasoning_tokens: i64,
}

/// Token usage totals and optional granularity details (spec/01 §4.2).
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Usage {
    #[serde(rename = "input_tokens")]
    pub input_tokens: i64,
    #[serde(rename = "output_tokens")]
    pub output_tokens: i64,
    #[serde(
        rename = "cache_read_input_tokens",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub cache_read_input_tokens: Option<i64>,
    #[serde(
        rename = "cache_creation_input_tokens",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub cache_creation_input_tokens: Option<i64>,
    #[serde(
        rename = "input_tokens_details",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub input_tokens_details: Option<InputTokensDetails>,
    #[serde(
        rename = "output_tokens_details",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub output_tokens_details: Option<OutputTokensDetails>,
}
