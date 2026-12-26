use crate::Error;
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
    // Object member positions keyed by parent path and exact key, so a literal
    // root key that spells a nested path cannot collide with it. `blocks` holds
    // the same key for every visited node, so a dropped block's semantic loss
    // (whose field is `type`, not the member name) resolves through the same
    // collision-free lookup.
    fields: BTreeMap<(String, String), usize>,
}

fn join(path: &str, key: &str) -> String {
    if path.is_empty() {
        key.to_owned()
    } else {
        format!("{path}.{key}")
    }
}

fn walk(
    raw: &RawValue,
    name: &str,
    path: &str,
    base: usize,
    audit: &mut Audit,
    dropped: &BTreeSet<String>,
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
                // Register the element under its parent path and bracket key,
                // so a literal member name that spells the element path cannot
                // steal its position (spec/02 §4.1 rule 6).
                if collect_positions {
                    audit.fields.insert(
                        (path.to_owned(), format!("[{index}]")),
                        item.get().as_ptr() as usize - base,
                    );
                }
                walk(
                    item,
                    item_kind,
                    &format!("{path}[{index}]"),
                    base,
                    audit,
                    dropped,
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
            audit
                .fields
                .insert((path.to_owned(), key.clone()), position);
        }
        if let Some((_, child)) = fields.iter().find(|(field, _)| *field == key) {
            walk(
                value,
                child,
                &field_path,
                base,
                audit,
                dropped,
                collect_positions,
            )?;
        } else if !(name == "input_item"
            && tag(&object, "type").as_deref() == Some("additional_tools"))
        {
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

/// Lists the source-document paths a logical loss path may anchor at: the
/// path itself, its nested response/delta spellings, and the item/part
/// remappings streaming events use (spec/02 §7).
fn source_path_candidates(path: &str) -> Vec<String> {
    let mut candidates = vec![path.to_owned(), join("response", path), join("delta", path)];
    if let Some(close) = path.strip_prefix("output[").and_then(|rest| rest.find(']')) {
        let tail = &path["output[".len() + close + 1..];
        candidates.push(format!("item{tail}"));
        if let Some(after) = tail
            .strip_prefix(".content[")
            .or_else(|| tail.strip_prefix(".summary["))
            .and_then(|value| value.find(']').map(|close| &value[close + 1..]))
        {
            candidates.push(format!("part{after}"));
        }
    }
    if let Some((_, tail)) = path.split_once(".content_block") {
        candidates.push(format!("content_block{tail}"));
    }
    candidates
}

/// Maps a logical `output[i].content[j]` or `output[i].summary[j]` path to the
/// event's `part` member.
fn part_source_path(path: &str) -> Option<String> {
    let rest = path.strip_prefix("output[")?;
    let close = rest.find(']')?;
    let tail = &rest[close + 1..];
    let after = tail
        .strip_prefix(".content[")
        .or_else(|| tail.strip_prefix(".summary["))?;
    let part_close = after.find(']')?;
    Some(format!("part{}", &after[part_close + 1..]))
}

fn node_position_key(path: &str) -> Option<(String, String)> {
    if path.ends_with(']') {
        path.rsplit_once('[').map(|(parent, index)| {
            (
                parent.to_owned(),
                format!("[{}]", index.trim_end_matches(']')),
            )
        })
    } else if let Some((parent, member)) = path.rsplit_once('.') {
        Some((parent.to_owned(), member.to_owned()))
    } else if !path.is_empty() {
        // A single-segment path is a root member (for example a streaming
        // event's `part`); key it under the empty parent so a literal root key
        // that spells the alias cannot collide with it.
        Some((String::new(), path.to_owned()))
    } else {
        None
    }
}

/// Resolves a loss's source position. `path` is the normalized loss path and
/// `field` its field. Structured `(parent, member)` lookups run over every
/// candidate first — they are collision-free, since a literal key lands under
/// its own parent tuple. The string-position fallback tries mapped aliases
/// before the raw path, because a literal root key that spells a nested path
/// overwrites the raw entry (spec/02 §4.1 rule 6).
fn loss_position(path: &str, field: &str, audit: &Audit) -> usize {
    let candidates = source_path_candidates(path);
    for candidate in &candidates {
        let structured = if candidate == field {
            Some((String::new(), field.to_string()))
        } else {
            candidate
                .strip_suffix(&format!(".{field}"))
                .map(|parent| (parent.to_string(), field.to_string()))
        };
        if let Some(position) = structured.and_then(|key| audit.fields.get(&key)) {
            return *position;
        }
        if let Some(position) = node_position_key(candidate).and_then(|key| audit.fields.get(&key))
        {
            return *position;
        }
    }
    for candidate in candidates.iter().skip(1) {
        if let Some(position) = audit.positions.get(candidate) {
            return *position;
        }
    }
    audit
        .positions
        .get(candidates[0].as_str())
        .copied()
        .unwrap_or(usize::MAX)
}

pub(crate) fn clean_json(raw: &RawValue, name: &str) -> Result<String, Error> {
    if name.is_empty() {
        return Ok(raw.get().to_string());
    }
    if let Some(item_kind) = name.strip_suffix("[]") {
        if raw.get().starts_with('[') {
            let items: Vec<&RawValue> =
                serde_json::from_str(raw.get()).map_err(|error| Error::new(error.to_string()))?;
            let mut out = String::from("[");
            for (i, item) in items.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                out.push_str(&clean_json(item, item_kind)?);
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
    if name == "tool"
        && let Some(tool_type) = tag(&object, "type")
        && !tool_type.is_empty()
        && tool_type != "function"
        && tool_type != "custom"
        && tool_type != "apply_patch"
        && tool_type != "namespace"
        && tool_type != "toolbox"
        && is_responses_native_tool(&tool_type, &object)
    {
        return Ok(raw.get().to_string());
    }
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
    let mut out = String::from("{");
    let mut first = true;
    for (key, value) in &object.0 {
        if let Some((_, child_kind)) = fields.iter().find(|(f, _)| f == key) {
            if !first {
                out.push(',');
            }
            first = false;
            let key_json =
                serde_json::to_string(key).map_err(|error| Error::new(error.to_string()))?;
            out.push_str(&key_json);
            out.push(':');
            out.push_str(&clean_json(value, child_kind)?);
        } else if name == "input_item"
            && tag(&object, "type").as_deref() == Some("additional_tools")
        {
            if !first {
                out.push(',');
            }
            first = false;
            out.push_str(
                &serde_json::to_string(key).map_err(|error| Error::new(error.to_string()))?,
            );
            out.push(':');
            out.push_str(value.get());
        }
    }
    out.push('}');
    Ok(out)
}

pub(crate) fn audit_losses(
    raw: &str,
    name: &str,
    losses: Vec<Loss>,
    absorbed: &[String],
) -> Result<Vec<Loss>, Error> {
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    let mut audit = Audit::default();
    let mut dropped: BTreeSet<String> = losses
        .iter()
        .filter(|loss| loss.reason == LossReason::UnsupportedSemantic)
        .map(|loss| loss.path.clone())
        .collect();
    // A skipped part is carried as the event's `part` member; absorb its
    // children so an unmodeled field inside the dropped unit does not produce
    // a second loss (spec/02 §4, spec/20 N-S-3).
    let part_sources: Vec<String> = dropped
        .iter()
        .filter_map(|path| part_source_path(path))
        .collect();
    dropped.extend(part_sources);
    // A skipped unit stays open across its done and snapshot events; absorb
    // its source members for as long as the decoder holds that state
    // (spec/20 N-S-3).
    dropped.extend(absorbed.iter().cloned());
    let base = root.get().as_ptr() as usize;
    // Detect unknown-field losses without building the position/field maps; build
    // them only when a loss needs a source offset. Clean streaming events (the
    // hot path) carry no losses and skip the per-node bookkeeping.
    walk(root, name, "", base, &mut audit, &dropped, false)?;
    if losses.is_empty() && audit.losses.is_empty() {
        return Ok(losses);
    }
    let mut audit = Audit::default();
    walk(root, name, "", base, &mut audit, &dropped, true)?;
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
            let position = loss_position(&loss.path, &loss.field, &audit);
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

/// Members that are standard for this position but that the IR does not
/// model; they report unmapped-standard-field (spec/02 §4.1).
fn standard_members(name: &str) -> Option<&'static [&'static str]> {
    match name {
        "response" => Some(&["service_tier"]),
        _ => None,
    }
}

fn shape(name: &str, object: &RawObject<'_>) -> Option<&'static [(&'static str, &'static str)]> {
    match name {
        "request" => Some(&[
            ("model", ""),
            ("input", "input_item[]"),
            ("instructions", ""),
            ("temperature", ""),
            ("top_p", ""),
            ("max_output_tokens", ""),
            ("top_logprobs", ""),
            ("tools", "tool[]"),
            ("tool_choice", "tool_choice"),
            ("parallel_tool_calls", ""),
            ("prompt_cache_key", ""),
            ("prompt_cache_options", "prompt_cache_options_def"),
            ("context_management", "context_management_entry[]"),
            ("text", "text_params"),
            ("reasoning", "reasoning"),
            ("metadata", ""),
        ]),
        "prompt_cache_options_def" => Some(&[("mode", ""), ("ttl", "")]),
        "context_management_entry" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "compaction" => Some(&[("type", ""), ("compact_threshold", "")]),
                _ => None,
            },
            None => None,
        },
        "prompt_cache_breakpoint_def" => Some(&[("mode", ""), ("ttl", "")]),
        "response" => Some(&[
            ("id", ""),
            ("object", ""),
            ("status", ""),
            ("model", ""),
            ("output", "output_item[]"),
            ("usage", "usage"),
            ("incomplete_details", "incomplete"),
            ("error", ""),
        ]),
        "input_item" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "" => shape("input_message", object),
                "message" => shape("input_message", object),
                "function_call" => shape("function_call", object),
                "function_call_output" => shape("function_output", object),
                "custom_tool_call" => shape("custom_tool_call", object),
                "custom_tool_call_output" => shape("custom_tool_output", object),
                "apply_patch_call" => shape("apply_patch_call", object),
                "apply_patch_call_output" => shape("apply_patch_call_output", object),
                "reasoning" => shape("reasoning_item", object),
                "web_search_call" => shape("web_search_call", object),
                "compaction" => shape("compaction_item", object),
                "additional_tools" => shape("additional_tools_item", object),
                _ => None,
            },
            None => shape("input_message", object),
        },
        "additional_tools_item" => Some(&[
            ("type", ""),
            ("role", ""),
            ("id", ""),
            ("status", ""),
            ("tools", "tool[]"),
        ]),
        "web_search_call" => Some(&[("type", ""), ("id", ""), ("status", ""), ("action", "")]),
        "compaction_item" => Some(&[
            ("type", ""),
            ("id", ""),
            ("encrypted_content", ""),
            ("created_by", ""),
        ]),
        "input_message" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("role", ""),
            ("content", "input_part[]"),
            ("phase", ""),
        ]),
        "function_call" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("call_id", ""),
            ("name", ""),
            ("namespace", ""),
            ("arguments", ""),
        ]),
        "custom_tool_call" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("call_id", ""),
            ("name", ""),
            ("namespace", ""),
            ("input", ""),
        ]),
        "custom_tool_output" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("call_id", ""),
            ("output", "custom_output[]"),
        ]),
        "custom_output" => match tag(object, "type").as_deref() {
            Some("input_text") => Some(&[("type", ""), ("text", "")]),
            Some("input_image") => Some(&[
                ("type", ""),
                ("image_url", ""),
                ("file_id", ""),
                ("detail", ""),
            ]),
            Some("input_audio") => Some(&[
                ("type", ""),
                ("audio_url", ""),
                ("file_id", ""),
                ("input_audio", "input_audio_payload"),
            ]),
            _ => None,
        },
        "function_output" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("call_id", ""),
            ("output", "function_output_part[]"),
        ]),
        "function_output_part" => match tag(object, "type").as_deref() {
            Some("input_text") => Some(&[("type", ""), ("text", "")]),
            Some("input_audio") => Some(&[
                ("type", ""),
                ("audio_url", ""),
                ("file_id", ""),
                ("input_audio", "input_audio_payload"),
            ]),
            _ => None,
        },
        "apply_patch_call" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("call_id", ""),
            ("operation", "apply_patch_operation"),
        ]),
        "apply_patch_call_output" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("call_id", ""),
            ("output", ""),
        ]),
        "apply_patch_operation" => match tag(object, "type").as_deref() {
            Some("create_file" | "update_file") => {
                Some(&[("type", ""), ("path", ""), ("diff", "")])
            }
            Some("delete_file") => Some(&[("type", ""), ("path", "")]),
            _ => None,
        },
        "reasoning_item" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("summary", "summary_part[]"),
            ("content", "output_part[]"),
            ("encrypted_content", ""),
        ]),
        "input_part" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "input_text" => shape("plain_part", object),
                "output_text" => shape("plain_part", object),
                "input_image" => shape("input_image", object),
                "input_file" => shape("input_file", object),
                "input_audio" => shape("input_audio", object),
                "refusal" => shape("refusal_part", object),
                _ => None,
            },
            None => None,
        },
        "plain_part" => Some(&[
            ("type", ""),
            ("text", ""),
            ("annotations", ""),
            ("logprobs", ""),
            ("prompt_cache_breakpoint", "prompt_cache_breakpoint_def"),
        ]),
        "refusal_part" => Some(&[("type", ""), ("refusal", "")]),
        "input_image" => Some(&[
            ("type", ""),
            ("image_url", ""),
            ("prompt_cache_breakpoint", "prompt_cache_breakpoint_def"),
        ]),
        "input_file" => Some(&[
            ("type", ""),
            ("file_id", ""),
            ("file_url", ""),
            ("file_data", ""),
            ("filename", ""),
            ("detail", ""),
            ("prompt_cache_breakpoint", "prompt_cache_breakpoint_def"),
        ]),
        "input_audio" => Some(&[
            ("type", ""),
            ("audio_url", ""),
            ("file_id", ""),
            ("input_audio", "input_audio_payload"),
        ]),
        "input_audio_payload" => Some(&[("data", ""), ("format", "")]),
        "summary_part" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "summary_text" => shape("plain_part", object),
                "output_text" => shape("plain_part", object),
                _ => None,
            },
            None => None,
        },
        "output_part" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "output_text" => shape("plain_part", object),
                "refusal" => shape("refusal_part", object),
                "reasoning_text" => Some(&[("type", ""), ("text", "")]),
                _ => None,
            },
            None => None,
        },
        "output_item" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "message" => shape("output_message", object),
                "function_call" => shape("function_call", object),
                "custom_tool_call" => shape("custom_tool_call", object),
                "custom_tool_call_output" => shape("custom_tool_output", object),
                "apply_patch_call" => shape("apply_patch_call", object),
                "apply_patch_call_output" => shape("apply_patch_call_output", object),
                "reasoning" => shape("reasoning_item", object),
                "web_search_call" => shape("web_search_call", object),
                "compaction" => shape("compaction_item", object),
                _ => None,
            },
            None => None,
        },
        "output_message" => Some(&[
            ("type", ""),
            ("id", ""),
            ("status", ""),
            ("role", ""),
            ("content", "output_part[]"),
            ("phase", ""),
        ]),
        "tool" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "apply_patch" => shape("apply_patch_tool", object),
                "function" => shape("function_tool", object),
                "custom" => shape("custom_tool", object),
                "namespace" | "toolbox" => shape("container_tool", object),
                _ => None,
            },
            None => None,
        },
        "container_tool" => Some(&[
            ("type", ""),
            ("name", ""),
            ("description", ""),
            ("tools", "tool[]"),
        ]),
        "apply_patch_tool" => Some(&[("type", "")]),
        "function_tool" => Some(&[
            ("type", ""),
            ("name", ""),
            ("description", ""),
            ("parameters", ""),
            ("strict", ""),
            ("defer_loading", ""),
        ]),
        "custom_tool" => Some(&[
            ("type", ""),
            ("name", ""),
            ("description", ""),
            ("format", "custom_format"),
            ("defer_loading", ""),
        ]),
        "custom_format" => match tag(object, "type").as_deref() {
            Some("text") => Some(&[("type", "")]),
            Some("grammar") => Some(&[("type", ""), ("syntax", ""), ("definition", "")]),
            _ => Some(&[("type", "")]),
        },
        "tool_choice" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "apply_patch" => shape("apply_patch_choice", object),
                "function" | "custom" => shape("named_choice", object),
                _ => None,
            },
            None => None,
        },
        "apply_patch_choice" => Some(&[("type", "")]),
        "named_choice" => Some(&[("type", ""), ("name", ""), ("namespace", "")]),
        "text_params" => Some(&[("format", "format"), ("verbosity", "")]),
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
        "schema_format" => Some(&[
            ("type", ""),
            ("name", ""),
            ("description", ""),
            ("schema", ""),
            ("strict", ""),
        ]),
        "reasoning" => Some(&[("effort", ""), ("summary", "")]),
        "usage" => Some(&[
            ("input_tokens", ""),
            ("output_tokens", ""),
            ("total_tokens", ""),
            ("input_tokens_details", "input_detail"),
            ("input_token_details", "legacy_input_detail"),
            ("output_tokens_details", "output_detail"),
            ("output_token_details", "output_detail"),
        ]),
        "input_detail" | "legacy_input_detail" => Some(&[
            ("cached_tokens", ""),
            ("cache_write_tokens", ""),
            ("cache_write_tokens_details", "cache_write_detail"),
        ]),
        "cache_write_detail" => Some(&[("ttl_30m_tokens", ""), ("ttl_12h_tokens", "")]),
        "output_detail" => Some(&[("reasoning_tokens", "")]),
        "incomplete" => Some(&[("reason", "")]),
        "event" => match tag(object, "type") {
            Some(value) => match value.as_str() {
                "response.created" => shape("response_event", object),
                "response.completed" => shape("response_event", object),
                "response.incomplete" => shape("response_event", object),
                "response.failed" => shape("response_event", object),
                "response.output_item.added" => shape("item_event", object),
                "response.output_item.done" => shape("item_event", object),
                "response.content_part.added" => shape("part_event", object),
                "response.content_part.done" => shape("part_event", object),
                "response.reasoning_summary_part.added" => shape("summary_part_event", object),
                "response.reasoning_summary_part.done" => shape("summary_part_event", object),
                "response.output_text.delta" => shape("text_delta_event", object),
                "response.reasoning_summary_text.delta" => shape("text_delta_event", object),
                "response.reasoning_text.delta" => shape("text_delta_event", object),
                "response.output_text.done" => shape("text_done_event", object),
                "response.reasoning_summary_text.done" => shape("text_done_event", object),
                "response.reasoning_text.done" => shape("text_done_event", object),
                "response.function_call_arguments.delta" => shape("args_delta_event", object),
                "response.function_call_arguments.done" => shape("args_done_event", object),
                "response.custom_tool_call_input.delta" => shape("args_delta_event", object),
                "response.custom_tool_call_input.done" => shape("custom_input_done_event", object),
                _ => None,
            },
            None => None,
        },
        "response_event" => Some(&[
            ("type", ""),
            ("response", "response"),
            ("sequence_number", ""),
        ]),
        "item_event" => Some(&[
            ("type", ""),
            ("output_index", ""),
            ("item", "output_item"),
            ("sequence_number", ""),
        ]),
        "part_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("content_index", ""),
            ("part", "output_part"),
            ("sequence_number", ""),
        ]),
        "summary_part_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("content_index", ""),
            ("part", "summary_part"),
            ("sequence_number", ""),
        ]),
        "text_delta_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("content_index", ""),
            ("delta", ""),
            ("sequence_number", ""),
        ]),
        "text_done_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("content_index", ""),
            ("text", ""),
            ("sequence_number", ""),
        ]),
        "args_delta_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("delta", ""),
            ("sequence_number", ""),
        ]),
        "args_done_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("call_id", ""),
            ("name", ""),
            ("arguments", ""),
            ("sequence_number", ""),
        ]),
        "custom_input_done_event" => Some(&[
            ("type", ""),
            ("item_id", ""),
            ("output_index", ""),
            ("input", ""),
            ("sequence_number", ""),
        ]),
        _ => None,
    }
}

pub(crate) fn is_known_openai_native_type(kind: &str) -> bool {
    matches!(
        kind,
        "web_search"
            | "file_search"
            | "code_interpreter"
            | "computer"
            | "computer_use_preview"
            | "mcp"
            | "tool_search"
            | "image_generation"
            | "local_shell"
            | "shell"
            | "programmatic_tool_calling"
    ) || kind.starts_with("web_search_")
        || kind.starts_with("file_search_")
        || kind.starts_with("computer_")
}

fn is_responses_native_tool(tool_type: &str, object: &RawObject<'_>) -> bool {
    let has_name = object
        .0
        .iter()
        .any(|(k, v)| k == "name" && v.get() != "\"\"");
    let has_server_label = object
        .0
        .iter()
        .any(|(k, v)| k == "server_label" && v.get() != "\"\"");
    has_name || has_server_label || is_known_openai_native_type(tool_type)
}
