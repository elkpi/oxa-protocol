use crate::Error;
use crate::types::INVALID_STREAM_TOOL_TYPE;
use oxa_ir::{Loss, LossReason};
use serde::de::{MapAccess, Visitor};
use serde::{Deserialize, Deserializer};
use serde_json::value::RawValue;
use std::collections::{BTreeMap, BTreeSet};
use std::fmt;

struct RawObject<'a>(Vec<(String, &'a RawValue)>);

impl<'de> Deserialize<'de> for RawObject<'de> {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct ObjectVisitor;
        impl<'de> Visitor<'de> for ObjectVisitor {
            type Value = RawObject<'de>;
            fn expecting(&self, formatter: &mut fmt::Formatter) -> fmt::Result {
                formatter.write_str("a JSON object")
            }
            fn visit_map<M: MapAccess<'de>>(self, mut map: M) -> Result<Self::Value, M::Error> {
                let mut entries = Vec::new();
                while let Some(key) = map.next_key::<String>()? {
                    entries.push((key, map.next_value::<&'de RawValue>()?));
                }
                Ok(RawObject(entries))
            }
        }
        deserializer.deserialize_map(ObjectVisitor)
    }
}

fn tag<'a>(object: &'a RawObject<'a>, key: &str) -> Option<String> {
    object
        .0
        .iter()
        .rev()
        .find(|(name, _)| name == key)
        .and_then(|(_, raw)| serde_json::from_str(raw.get()).ok())
}

#[derive(Default)]
struct Audit {
    losses: Vec<(Loss, usize)>,
    positions: BTreeMap<String, usize>,
}

fn join(path: &str, key: &str) -> String {
    if path.is_empty() {
        key.to_owned()
    } else {
        format!("{path}.{key}")
    }
}

#[allow(clippy::too_many_arguments)]
fn walk(
    raw: &RawValue,
    name: &str,
    path: &str,
    base: usize,
    audit: &mut Audit,
    dropped: &BTreeSet<String>,
    overrides: &BTreeMap<String, &str>,
    collect_positions: bool,
) -> Result<(), Error> {
    if collect_positions {
        audit
            .positions
            .insert(path.to_owned(), raw.get().as_ptr() as usize - base);
    }
    if name.is_empty() {
        return Ok(());
    }
    if !path.is_empty() && dropped.contains(path) {
        return Ok(());
    }
    if let Some(item_kind) = name.strip_suffix("[]") {
        if raw.get().starts_with('[') {
            let items: Vec<&RawValue> =
                serde_json::from_str(raw.get()).map_err(|error| Error::new(error.to_string()))?;
            for (index, item) in items.iter().enumerate() {
                walk(
                    item,
                    item_kind,
                    &format!("{path}[{index}]"),
                    base,
                    audit,
                    dropped,
                    overrides,
                    collect_positions,
                )?;
            }
        }
        return Ok(());
    }
    if !raw.get().starts_with('{') {
        return Ok(());
    }
    let object: RawObject<'_> =
        serde_json::from_str(raw.get()).map_err(|error| Error::new(error.to_string()))?;
    let name = overrides.get(path).copied().unwrap_or(name);
    let Some(fields) = shape(name, &object) else {
        return Ok(());
    };
    for (key, value) in &object.0 {
        let field_path = join(path, key);
        let position = if collect_positions {
            value.get().as_ptr() as usize - base
        } else {
            0
        };
        if collect_positions {
            audit.positions.insert(field_path.clone(), position);
        }
        if let Some((_, child)) = fields.iter().find(|(field, _)| *field == key) {
            walk(
                value,
                child,
                &field_path,
                base,
                audit,
                dropped,
                overrides,
                collect_positions,
            )?;
        } else {
            let reason =
                if standard_members(name).is_some_and(|names| names.contains(&key.as_str())) {
                    LossReason::UnmappedStandardField
                } else {
                    LossReason::UnmappedField
                };
            audit.losses.push((
                Loss {
                    path: field_path,
                    field: key.clone(),
                    reason,
                    detail: String::new(),
                },
                position,
            ));
        }
    }
    Ok(())
}

fn source_path(path: &str, positions: &BTreeMap<String, usize>) -> String {
    if positions.contains_key(path) {
        return path.to_owned();
    }
    let response = join("response", path);
    if positions.contains_key(&response) {
        return response;
    }
    let delta = join("delta", path);
    if positions.contains_key(&delta) {
        return delta;
    }
    if path.starts_with("output[")
        && let Some(close) = path.find(']')
    {
        let tail = &path[close + 1..];
        let item = format!("item{tail}");
        if positions.contains_key(&item) {
            return item;
        }
        if let Some(after) = tail
            .strip_prefix(".content[")
            .and_then(|value| value.find(']').map(|close| &value[close + 1..]))
        {
            let part = format!("part{after}");
            if positions.contains_key(&part) {
                return part;
            }
        }
    }
    if let Some((_, tail)) = path.split_once(".content_block") {
        let block = format!("content_block{tail}");
        if positions.contains_key(&block) {
            return block;
        }
    }
    path.to_owned()
}

#[derive(Clone, Copy, PartialEq)]
pub(crate) enum ToolPayload {
    Unbound,
    Function,
    Custom,
    Dropped,
}

struct ToolPayloads<'a> {
    previous: &'a dyn Fn(usize) -> ToolPayload,
    touched: BTreeMap<usize, ToolPayload>,
}

pub(crate) fn clean_stream_json(
    raw: &RawValue,
    previous: &dyn Fn(usize) -> ToolPayload,
) -> Result<String, Error> {
    let mut slots = ToolPayloads {
        previous,
        touched: BTreeMap::new(),
    };
    clean_json_with_slots(raw, "event", Some(&mut slots))
}

pub(crate) fn clean_json(raw: &RawValue, name: &str) -> Result<String, Error> {
    clean_json_with_slots(raw, name, None)
}

fn clean_json_with_slots(
    raw: &RawValue,
    name: &str,
    mut slots: Option<&mut ToolPayloads<'_>>,
) -> Result<String, Error> {
    if name.is_empty() {
        return Ok(raw.get().to_string());
    }
    if let Some(item_kind) = name.strip_suffix("[]") {
        if raw.get().starts_with('[') {
            let items: Vec<&RawValue> =
                serde_json::from_str(raw.get()).map_err(|error| Error::new(error.to_string()))?;
            let mut out = String::from("[");
            for (i, item) in items.iter().enumerate() {
                // Only choices[0] is decoded (spec/20 N-S-5).
                if item_kind == "choice_delta" && i != 0 {
                    continue;
                }
                if i > 0 {
                    out.push(',');
                }
                // Only the retained choice participates in slot aggregation.
                let item_slots = if item_kind == "choice_delta" && i != 0 {
                    None
                } else {
                    slots.as_deref_mut()
                };
                out.push_str(&clean_json_with_slots(item, item_kind, item_slots)?);
            }
            out.push(']');
            return Ok(out);
        }
        return Ok(raw.get().to_string());
    }
    if !raw.get().starts_with('{') {
        return Ok(raw.get().to_string());
    }
    let object: RawObject<'_> =
        serde_json::from_str(raw.get()).map_err(|error| Error::new(error.to_string()))?;
    let Some(fields) = shape(name, &object) else {
        let mut out = String::from("{");
        let mut first = true;
        for (k, v) in &object.0 {
            let keep = if name == "event" {
                [
                    "type",
                    "item_id",
                    "output_index",
                    "content_index",
                    "call_id",
                    "name",
                ]
                .contains(&k.as_str())
            } else {
                k == "type"
            };
            if keep {
                if !first {
                    out.push(',');
                }
                first = false;
                let k_json =
                    serde_json::to_string(k).map_err(|error| Error::new(error.to_string()))?;
                out.push_str(&k_json);
                out.push(':');
                out.push_str(v.get());
            }
        }
        out.push('}');
        return Ok(out);
    };
    let mut payload = ToolPayload::Unbound;
    let mut invalid_type = false;
    if name == "tool_delta" {
        let kind = tag(&object, "type");
        invalid_type = kind.is_none() && object.0.iter().any(|(key, _)| key == "type");
        let declared = match kind.as_deref() {
            Some("function") => ToolPayload::Function,
            Some("custom") => ToolPayload::Custom,
            Some(_) => ToolPayload::Dropped,
            None if invalid_type => ToolPayload::Dropped,
            None => ToolPayload::Unbound,
        };
        payload = declared;
        if let Some(slots) = &mut slots {
            // Leave invalid or missing identity fields intact for typed decoding.
            let index: Option<usize> = object
                .0
                .iter()
                .rev()
                .find(|(key, _)| key == "index")
                .and_then(|(_, raw)| serde_json::from_str(raw.get()).ok());
            if let Some(index) = index {
                let prior = *slots
                    .touched
                    .entry(index)
                    .or_insert_with(|| (slots.previous)(index));
                if prior == ToolPayload::Dropped || declared == ToolPayload::Dropped {
                    payload = ToolPayload::Dropped;
                } else if prior != ToolPayload::Unbound {
                    // The decoder checks conflicts against the retained type.
                    payload = prior;
                } else if declared == ToolPayload::Unbound {
                    for (key, candidate) in [
                        ("custom", ToolPayload::Custom),
                        ("function", ToolPayload::Function),
                    ] {
                        if object
                            .0
                            .iter()
                            .rev()
                            .find(|(name, _)| name == key)
                            .is_some_and(|(_, value)| value.get().starts_with('{'))
                        {
                            payload = candidate;
                            break;
                        }
                    }
                }
                slots.touched.insert(index, payload);
            }
        }
    }
    let mut out = String::from("{");
    let mut first = true;
    for (key, value) in &object.0 {
        match (payload, key.as_str()) {
            (ToolPayload::Dropped, "index" | "id" | "type") => (),
            (ToolPayload::Dropped, _)
            | (ToolPayload::Function, "custom")
            | (ToolPayload::Custom, "function") => continue,
            _ => (),
        }
        if let Some((_, child_kind)) = fields.iter().find(|(f, _)| f == key) {
            if !first {
                out.push(',');
            }
            first = false;
            let key_json =
                serde_json::to_string(key).map_err(|error| Error::new(error.to_string()))?;
            out.push_str(&key_json);
            out.push(':');
            if key == "type" && invalid_type {
                out.push_str(
                    &serde_json::to_string(INVALID_STREAM_TOOL_TYPE)
                        .map_err(|error| Error::new(error.to_string()))?,
                );
            } else {
                out.push_str(&clean_json_with_slots(
                    value,
                    child_kind,
                    slots.as_deref_mut(),
                )?);
            }
        }
    }
    out.push('}');
    Ok(out)
}

pub(crate) fn audit_losses_with_dropped(
    raw: &str,
    name: &str,
    losses: Vec<Loss>,
    extra_dropped: &[String],
    overrides: &BTreeMap<String, &str>,
) -> Result<Vec<Loss>, Error> {
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    let mut audit = Audit::default();
    let mut dropped: BTreeSet<String> = losses
        .iter()
        .filter(|loss| loss.reason == LossReason::UnsupportedSemantic)
        .map(|loss| loss.path.clone())
        .collect();
    // A parent-level extra_content loss already covers the whole extension
    // unit; do not additionally audit its child keys (spec/10 N-CC-18).
    for loss in &losses {
        if loss.field == "extra_content" {
            dropped.insert(format!("{}.extra_content", loss.path));
        }
    }
    // Positions of tool-call slots already reported as unsupported are
    // absorbed too, so a later delta of that native index adds no losses
    // (spec/20 N-S-10).
    for path in extra_dropped {
        dropped.insert(path.clone());
        dropped.insert(format!("{path}.extra_content"));
    }
    let base = root.get().as_ptr() as usize;
    // Detect unknown-field losses without building the path->offset map; build
    // it only when a loss actually needs a source offset. A clean chunk, the
    // streaming hot path, has no losses and skips the per-node bookkeeping.
    walk(root, name, "", base, &mut audit, &dropped, overrides, false)?;
    if losses.is_empty() && audit.losses.is_empty() {
        return Ok(losses);
    }
    let mut audit = Audit::default();
    walk(root, name, "", base, &mut audit, &dropped, overrides, true)?;
    let existing: BTreeSet<_> = losses
        .iter()
        .map(|loss| {
            (
                loss.path.clone(),
                loss.field.clone(),
                format!("{:?}", loss.reason),
            )
        })
        .collect();
    let mut entries: Vec<_> = losses
        .into_iter()
        .map(|loss| {
            let path = source_path(&loss.path, &audit.positions);
            let position = if loss.reason == LossReason::UnsupportedSemantic {
                audit.positions.get(&path).copied()
            } else {
                audit
                    .positions
                    .get(&join(&path, &loss.field))
                    .or_else(|| audit.positions.get(&path))
                    .copied()
            }
            .unwrap_or(usize::MAX);
            (loss, position)
        })
        .collect();
    for (loss, position) in audit.losses {
        if !existing.contains(&(
            loss.path.clone(),
            loss.field.clone(),
            format!("{:?}", loss.reason),
        )) {
            entries.push((loss, position));
        }
    }
    entries.sort_by_key(|(_, position)| *position);
    Ok(entries.into_iter().map(|(loss, _)| loss).collect())
}

pub(crate) fn audit_losses(raw: &str, name: &str, losses: Vec<Loss>) -> Result<Vec<Loss>, Error> {
    audit_losses_with_dropped(raw, name, losses, &[], &BTreeMap::new())
}

/// Members that are standard for this position but that the IR does not
/// model; they report unmapped-standard-field (spec/02 §4.1).
fn standard_members(name: &str) -> Option<&'static [&'static str]> {
    match name {
        "response" | "event" => Some(&["service_tier", "system_fingerprint"]),
        "choice" | "choice_delta" => Some(&["logprobs"]),
        "input_detail" => Some(&["audio_tokens", "image_tokens", "text_tokens"]),
        "output_detail" => Some(&[
            "accepted_prediction_tokens",
            "audio_tokens",
            "rejected_prediction_tokens",
            "text_tokens",
        ]),
        _ => None,
    }
}

fn shape(name: &str, object: &RawObject<'_>) -> Option<&'static [(&'static str, &'static str)]> {
    match name {
        "request" => Some(&[
            ("model", ""),
            ("messages", "message[]"),
            ("temperature", ""),
            ("top_p", ""),
            ("max_tokens", ""),
            ("max_completion_tokens", ""),
            ("store", ""),
            ("stream", ""),
            ("stream_options", "stream_options"),
            ("stop", ""),
            ("reasoning_effort", ""),
            ("verbosity", ""),
            ("tools", "tool[]"),
            ("tool_choice", "tool_choice"),
            ("parallel_tool_calls", ""),
            ("prompt_cache_key", ""),
            ("prompt_cache_options", "prompt_cache_options_def"),
            ("response_format", "format"),
            ("logprobs", ""),
            ("top_logprobs", ""),
            ("metadata", ""),
        ]),
        "prompt_cache_options_def" => Some(&[("mode", ""), ("ttl", "")]),
        "prompt_cache_breakpoint_def" => Some(&[("mode", ""), ("ttl", "")]),
        "response" => Some(&[
            ("id", ""),
            ("object", ""),
            ("created", ""),
            ("model", ""),
            ("choices", "choice[]"),
            ("usage", "usage"),
        ]),
        "event" => Some(&[
            ("id", ""),
            ("object", ""),
            ("created", ""),
            ("model", ""),
            ("choices", "choice_delta[]"),
            ("usage", "usage"),
        ]),
        "message" => Some(&[
            ("role", ""),
            ("content", "part[]"),
            ("refusal", ""),
            ("reasoning_content", ""),
            ("tool_calls", "tool_call[]"),
            ("tool_call_id", ""),
        ]),
        "stream_options" => Some(&[("include_usage", ""), ("include_obfuscation", "")]),
        "part" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "text" => shape("text", object),
                "image_url" => shape("image", object),
                "file" => shape("file_part", object),
                "input_audio" => shape("input_audio_part", object),
                _ => None,
            },
            None => None,
        },
        "text" => Some(&[
            ("type", ""),
            ("text", ""),
            ("prompt_cache_breakpoint", "prompt_cache_breakpoint_def"),
        ]),
        "image" => Some(&[
            ("type", ""),
            ("image_url", "image_url"),
            ("prompt_cache_breakpoint", "prompt_cache_breakpoint_def"),
        ]),
        "image_url" => Some(&[("url", "")]),
        "file_part" => Some(&[
            ("type", ""),
            ("file", "file_def"),
            ("prompt_cache_breakpoint", "prompt_cache_breakpoint_def"),
        ]),
        "file_def" => Some(&[("file_id", ""), ("file_data", ""), ("filename", "")]),
        "input_audio_part" => Some(&[("type", ""), ("input_audio", "input_audio_def")]),
        "input_audio_def" => Some(&[("data", ""), ("format", "")]),
        "tool" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "function" => shape("function_tool", object),
                "custom" => shape("custom_tool", object),
                _ => None,
            },
            None => None,
        },
        "function_tool" => Some(&[("type", ""), ("function", "function_definition")]),
        "custom_tool" => Some(&[("type", ""), ("custom", "custom_decl")]),
        "custom_decl" => Some(&[
            ("name", ""),
            ("description", ""),
            ("format", "custom_format"),
        ]),
        "custom_format" => Some(&[("type", ""), ("syntax", ""), ("definition", "")]),
        "function" => Some(&[
            ("name", ""),
            ("description", ""),
            ("parameters", ""),
            ("arguments", ""),
        ]),
        "function_definition" => Some(&[
            ("name", ""),
            ("description", ""),
            ("parameters", ""),
            ("strict", ""),
            ("arguments", ""),
        ]),
        "tool_call" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "function" => shape("function_call", object),
                "custom" => shape("custom_call", object),
                _ => None,
            },
            None => shape("function_call", object),
        },
        "function_call" => Some(&[
            ("id", ""),
            ("type", ""),
            ("function", "function"),
            ("extra_content", "extra_content"),
        ]),
        "custom_call" => Some(&[
            ("id", ""),
            ("type", ""),
            ("custom", "custom_args"),
            // N-CC-18: extra_content on a custom tool call reports one
            // parent-level loss; its children are not audited separately.
            ("extra_content", ""),
        ]),
        "custom_args" => Some(&[("name", ""), ("input", "")]),
        "extra_content" => Some(&[("google", "google_extra")]),
        "google_extra" => Some(&[("thought_signature", "")]),
        "tool_choice" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "function" => shape("named_choice", object),
                "custom" => shape("named_custom_choice", object),
                _ => None,
            },
            None => None,
        },
        "named_choice" => Some(&[("type", ""), ("function", "named_function")]),
        "named_custom_choice" => Some(&[("type", ""), ("custom", "named_function")]),
        "named_function" => Some(&[("name", "")]),
        "format" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "text" => shape("plain_format", object),
                "json_object" => shape("plain_format", object),
                "json_schema" => shape("schema_format", object),
                _ => None,
            },
            None => None,
        },
        "plain_format" => Some(&[("type", "")]),
        "schema_format" => Some(&[("type", ""), ("json_schema", "json_schema")]),
        "json_schema" => Some(&[
            ("name", ""),
            ("description", ""),
            ("schema", ""),
            ("strict", ""),
        ]),
        "choice" => Some(&[("index", ""), ("message", "message"), ("finish_reason", "")]),
        "choice_delta" => Some(&[("index", ""), ("delta", "delta"), ("finish_reason", "")]),
        "delta" => Some(&[
            ("role", ""),
            ("content", ""),
            ("reasoning_content", ""),
            ("tool_calls", "tool_delta[]"),
        ]),
        "function_tool_delta" => Some(&[
            ("index", ""),
            ("id", ""),
            ("type", ""),
            ("function", "function_delta"),
            ("extra_content", "extra_content"),
        ]),
        "custom_tool_delta" => Some(&[
            ("index", ""),
            ("id", ""),
            ("type", ""),
            ("custom", "custom_args"),
            ("extra_content", "extra_content"),
        ]),
        "tool_delta" => Some(&[
            ("index", ""),
            ("id", ""),
            ("type", ""),
            ("function", "function_delta"),
            ("custom", "custom_args"),
            ("extra_content", "extra_content"),
        ]),
        "function_delta" => Some(&[("name", ""), ("arguments", "")]),
        "usage" => Some(&[
            ("prompt_tokens", ""),
            ("completion_tokens", ""),
            ("total_tokens", ""),
            ("prompt_tokens_details", "input_detail"),
            ("completion_tokens_details", "output_detail"),
        ]),
        "input_detail" => Some(&[("cached_tokens", ""), ("cache_write_tokens", "")]),
        "output_detail" => Some(&[("reasoning_tokens", "")]),
        _ => None,
    }
}
