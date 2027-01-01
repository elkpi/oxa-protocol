//! Normalization rules N-R-1 through N-R-10 (spec/11 §5).

use serde_json::{Value, json};
use std::collections::{BTreeMap, BTreeSet};

use oxa_ir::{
    ApplyPatchCallStatus, ApplyPatchOperation, ApplyPatchResultStatus, AudioSource, Block,
    CustomToolOutput, Loss, LossReason, Message as IrMessage, Role, SystemBlock,
    TOOL_RESULT_STATUS_FAILED, ToolChoice, ToolChoiceMode, ToolType,
};

use crate::error::Error;
use crate::types::{
    AudioInputWire, ContentPart, ContentValue, ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT, ITEM_TYPE_FUNCTION_CALL, ITEM_TYPE_FUNCTION_CALL_OUTPUT,
    ITEM_TYPE_MESSAGE, ITEM_TYPE_REASONING, InputItem, OutputPart, OutputValue,
    PART_TYPE_INPUT_AUDIO, PART_TYPE_INPUT_FILE, PART_TYPE_INPUT_IMAGE, PART_TYPE_INPUT_TEXT,
    PART_TYPE_OUTPUT_TEXT, ROLE_ASSISTANT, ROLE_USER, TOOL_CHOICE_AUTO, TOOL_CHOICE_NONE,
    TOOL_CHOICE_REQUIRED, TOOL_TYPE_CUSTOM, TOOL_TYPE_FUNCTION,
};

pub(crate) fn loss(
    path: impl Into<String>,
    field: impl Into<String>,
    reason: LossReason,
    detail: impl Into<String>,
) -> Loss {
    Loss {
        path: path.into(),
        field: field.into(),
        reason,
        detail: detail.into(),
    }
}

/// N-R-3 normalizes Responses string and parts-array content into IR blocks.
pub(crate) fn decode_content(
    content: Option<&ContentValue>,
    path: &str,
    is_user: bool,
) -> Result<(Vec<Block>, Vec<Loss>), Error> {
    let Some(content) = content else {
        return Ok((
            vec![Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        ));
    };
    match content {
        ContentValue::Text(text) => Ok((
            vec![Block::Text {
                logprobs: None,
                text: text.clone(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        )),
        ContentValue::Parts(parts) => {
            let mut blocks = Vec::with_capacity(parts.len());
            let mut losses = Vec::new();
            for (index, part) in parts.iter().enumerate() {
                let (decoded, part_losses) = decode_content_part(part, path, index, is_user)?;
                blocks.extend(decoded);
                losses.extend(part_losses);
            }
            Ok((blocks, losses))
        }
    }
}

fn decode_content_part(
    part: &ContentPart,
    path: &str,
    index: usize,
    is_user: bool,
) -> Result<(Vec<Block>, Vec<Loss>), Error> {
    let pcb_ann = if let Some(ref pcb) = part.prompt_cache_breakpoint {
        let Some(pcb_obj) = pcb.as_object() else {
            return Err(Error::new(format!(
                "responses: {path}[{index}].prompt_cache_breakpoint must be an object"
            )));
        };
        if let Some(m) = pcb_obj.get("mode") {
            let Some(s) = m.as_str() else {
                return Err(Error::new(format!(
                    "responses: {path}[{index}].prompt_cache_breakpoint.mode must be a string"
                )));
            };
            if s != "explicit" {
                return Err(Error::new(format!(
                    "responses: {path}[{index}].prompt_cache_breakpoint.mode must be 'explicit'"
                )));
            }
        }
        if let Some(t) = pcb_obj.get("ttl") {
            let Some(s) = t.as_str() else {
                return Err(Error::new(format!(
                    "responses: {path}[{index}].prompt_cache_breakpoint.ttl must be a string"
                )));
            };
            if s != "30m" && s != "12h" {
                return Err(Error::new(format!(
                    "responses: {path}[{index}].prompt_cache_breakpoint.ttl must be '30m' or '12h'"
                )));
            }
        }
        let val_str = serde_json::to_string(pcb_obj).map_err(|e| Error::new(e.to_string()))?;
        Some(oxa_ir::NativeAnnotation {
            source: oxa_ir::NATIVE_SOURCE_OPENAI.into(),
            kind: oxa_ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT.into(),
            value: val_str,
            omission: Some(oxa_ir::NativeOmission {
                field: "prompt_cache_breakpoint".into(),
                reason: LossReason::UnmappedField,
                detail: Some(oxa_ir::PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL.into()),
            }),
            projection: None,
        })
    } else {
        None
    };

    let (mut blocks, losses) = match part.kind.as_str() {
        "refusal" => {
            if is_user {
                return Ok((
                    Vec::new(),
                    vec![loss(
                        format!("{path}[{index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Responses content part type \"refusal\" has no IR equivalent in user messages",
                    )],
                ));
            }
            let refusal = part.refusal.as_deref().ok_or_else(|| {
                Error::new(format!("responses: {path}[{index}].refusal is required"))
            })?;
            (
                vec![Block::Refusal {
                    refusal: refusal.to_string(),
                    category: None,
                    native: Vec::new(),
                    phase: None,
                }],
                Vec::new(),
            )
        }
        PART_TYPE_INPUT_TEXT | PART_TYPE_OUTPUT_TEXT => (
            vec![Block::Text {
                logprobs: None,
                text: part.text.clone(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        ),
        PART_TYPE_INPUT_IMAGE => {
            match decode_image_url(&part.image_url, &format!("{path}[{index}].image_url")) {
                Ok(block) => (vec![block], Vec::new()),
                Err(image_loss) => (Vec::new(), vec![image_loss]),
            }
        }
        "input_audio" => {
            if !is_user {
                return Ok((
                    Vec::new(),
                    vec![loss(
                        format!("{path}[{index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "audio input has no representation on the target face",
                    )],
                ));
            }
            match decode_audio_part(part, &format!("{path}[{index}]"))? {
                (Some(block), _) => (vec![block], Vec::new()),
                (None, Some(l)) => (Vec::new(), vec![l]),
                (None, None) => (Vec::new(), Vec::new()),
            }
        }
        PART_TYPE_INPUT_FILE => {
            if !is_user {
                return Ok((
                    Vec::new(),
                    vec![loss(
                        format!("{path}[{index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Responses content part type \"input_file\" has no IR equivalent",
                    )],
                ));
            }
            let mut count = 0;
            if part.file_id.is_some() {
                count += 1;
            }
            if part.file_url.is_some() {
                count += 1;
            }
            if part.file_data.is_some() {
                count += 1;
            }
            if count != 1 {
                return Err(Error::new(format!(
                    "responses: {path}[{index}]: input_file must specify exactly one of file_id, file_url, or file_data"
                )));
            }
            let mut losses = Vec::new();
            if part.filename.is_some() {
                losses.push(loss(
                    format!("{path}[{index}].filename"),
                    "filename",
                    LossReason::UnmappedField,
                    "Responses input_file filename has no IR equivalent",
                ));
            }
            if part.detail.is_some() {
                losses.push(loss(
                    format!("{path}[{index}].detail"),
                    "detail",
                    LossReason::UnmappedField,
                    "Responses input_file detail has no IR equivalent",
                ));
            }
            if let Some(ref fid) = part.file_id {
                if fid.is_empty() {
                    return Err(Error::new(format!(
                        "responses: {path}[{index}].file_id cannot be empty"
                    )));
                }
                (
                    vec![Block::Document {
                        media_type: None,
                        data: None,
                        url: None,
                        file_id: Some(fid.clone()),
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }],
                    losses,
                )
            } else if let Some(ref furl) = part.file_url {
                if furl.is_empty() {
                    return Err(Error::new(format!(
                        "responses: {path}[{index}].file_url cannot be empty"
                    )));
                }
                (
                    vec![Block::Document {
                        media_type: None,
                        data: None,
                        url: Some(furl.clone()),
                        file_id: None,
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }],
                    losses,
                )
            } else if let Some(ref fdata) = part.file_data {
                if fdata.is_empty() {
                    return Err(Error::new(format!(
                        "responses: {path}[{index}].file_data cannot be empty"
                    )));
                }
                let (data, media_type) = if let Some(rest) = fdata.strip_prefix("data:") {
                    let Some(idx) = rest.find(";base64,") else {
                        return Err(Error::new(format!(
                            "responses: {path}[{index}].file_data: malformed data file URL"
                        )));
                    };
                    let mt = if idx == 0 {
                        "application/pdf".to_string()
                    } else {
                        rest[..idx].to_string()
                    };
                    let payload = rest[idx + ";base64,".len()..].to_string();
                    (payload, mt)
                } else {
                    (fdata.clone(), "application/pdf".to_string())
                };
                (
                    vec![Block::Document {
                        media_type: Some(media_type),
                        data: Some(data),
                        url: None,
                        file_id: None,
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }],
                    losses,
                )
            } else {
                unreachable!()
            }
        }
        other => (
            Vec::new(),
            vec![loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                format!("Responses input content part type {other:?} has no IR equivalent"),
            )],
        ),
    };

    if let Some(ann) = pcb_ann {
        for block in &mut blocks {
            match block {
                Block::Text { native, .. }
                | Block::Image { native, .. }
                | Block::Document { native, .. } => native.push(ann.clone()),
                _ => {}
            }
        }
    }
    Ok((blocks, losses))
}

pub(crate) fn decode_image_url(raw: &str, path: &str) -> Result<Block, Loss> {
    if raw.starts_with("https:") {
        if is_valid_https_url(raw) {
            return Ok(Block::Image {
                media_type: None,
                data: None,
                url: Some(raw.to_string()),
                native: Vec::new(),
            });
        }
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "malformed https image URL has no IR equivalent",
        ));
    }
    let Some(data_part) = raw.strip_prefix("data:") else {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "only https and base64 data image URLs are supported",
        ));
    };
    let Some((metadata, data)) = data_part.split_once(',') else {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "malformed data image URL has no IR equivalent",
        ));
    };
    let Some(media_type) = metadata.strip_suffix(";base64") else {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "malformed data image URL has no IR equivalent",
        ));
    };
    if !media_type.to_lowercase().starts_with("image/") || media_type == "image/" {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "non-image data URL has no IR equivalent",
        ));
    }
    Ok(Block::Image {
        media_type: Some(media_type.to_string()),
        data: Some(data.to_string()),
        url: None,
        native: Vec::new(),
    })
}

fn is_valid_https_url(raw: &str) -> bool {
    let Some(rest) = raw.strip_prefix("https://") else {
        return false;
    };
    if rest.chars().any(|c| c.is_whitespace() || c.is_control()) {
        return false;
    }
    let host = rest.split(['/', '?', '#']).next().unwrap_or_default();
    !host.is_empty()
}

pub(crate) fn decode_apply_patch_call_status(
    status: &str,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<Option<ApplyPatchCallStatus>, Error> {
    if status.is_empty() {
        return Err(Error::new(format!("responses: {path}.status is required")));
    }
    match status {
        "in_progress" => Ok(Some(ApplyPatchCallStatus::InProgress)),
        "completed" => Ok(Some(ApplyPatchCallStatus::Completed)),
        other => {
            losses.push(loss(
                format!("{path}.status"),
                "status",
                LossReason::UnmappedValue,
                format!("unknown apply_patch_call status {other:?}"),
            ));
            Ok(None)
        }
    }
}

pub(crate) fn decode_apply_patch_result_status(
    status: &str,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<Option<ApplyPatchResultStatus>, Error> {
    if status.is_empty() {
        return Err(Error::new(format!("responses: {path}.status is required")));
    }
    match status {
        "completed" => Ok(Some(ApplyPatchResultStatus::Completed)),
        "failed" => Ok(Some(ApplyPatchResultStatus::Failed)),
        other => {
            losses.push(loss(
                format!("{path}.status"),
                "status",
                LossReason::UnmappedValue,
                format!("unknown apply_patch_call_output status {other:?}"),
            ));
            Ok(None)
        }
    }
}

pub(crate) fn decode_apply_patch_operation(
    op: Option<&crate::types::ApplyPatchOperationWire>,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<Option<ApplyPatchOperation>, Error> {
    let Some(op) = op else {
        return Err(Error::new(format!(
            "responses: {path}.operation is required"
        )));
    };
    if op.kind.is_empty() {
        return Err(Error::new(format!(
            "responses: {path}.operation.type is required"
        )));
    }
    match op.kind.as_str() {
        "create_file" => {
            let path_str = op.path.as_ref().and_then(|v| v.as_str()).ok_or_else(|| {
                Error::new(format!("responses: {path}.operation.path must be a string"))
            })?;
            let diff_str = op.diff.as_ref().and_then(|v| v.as_str()).ok_or_else(|| {
                Error::new(format!(
                    "responses: {path}.diff is required for create_file"
                ))
            })?;
            Ok(Some(ApplyPatchOperation::CreateFile {
                path: path_str.to_string(),
                diff: diff_str.to_string(),
            }))
        }
        "update_file" => {
            let path_str = op.path.as_ref().and_then(|v| v.as_str()).ok_or_else(|| {
                Error::new(format!("responses: {path}.operation.path must be a string"))
            })?;
            let diff_str = op.diff.as_ref().and_then(|v| v.as_str()).ok_or_else(|| {
                Error::new(format!(
                    "responses: {path}.diff is required for update_file"
                ))
            })?;
            Ok(Some(ApplyPatchOperation::UpdateFile {
                path: path_str.to_string(),
                diff: diff_str.to_string(),
            }))
        }
        "delete_file" => {
            let path_str = op.path.as_ref().and_then(|v| v.as_str()).ok_or_else(|| {
                Error::new(format!("responses: {path}.operation.path must be a string"))
            })?;
            Ok(Some(ApplyPatchOperation::DeleteFile {
                path: path_str.to_string(),
            }))
        }
        other => {
            losses.push(loss(
                path,
                "operation",
                LossReason::UnsupportedSemantic,
                format!("unsupported operation type {other:?}"),
            ));
            Ok(None)
        }
    }
}

pub(crate) fn encode_apply_patch_operation(
    op: &ApplyPatchOperation,
) -> crate::types::ApplyPatchOperationWire {
    match op {
        ApplyPatchOperation::CreateFile { path, diff } => crate::types::ApplyPatchOperationWire {
            kind: "create_file".to_string(),
            path: Some(serde_json::Value::String(path.clone())),
            diff: Some(serde_json::Value::String(diff.clone())),
        },
        ApplyPatchOperation::UpdateFile { path, diff } => crate::types::ApplyPatchOperationWire {
            kind: "update_file".to_string(),
            path: Some(serde_json::Value::String(path.clone())),
            diff: Some(serde_json::Value::String(diff.clone())),
        },
        ApplyPatchOperation::DeleteFile { path } => crate::types::ApplyPatchOperationWire {
            kind: "delete_file".to_string(),
            path: Some(serde_json::Value::String(path.clone())),
            diff: None,
        },
    }
}

#[allow(clippy::type_complexity)]
pub(crate) fn precheck_apply_patch_pairs(
    items: &[InputItem],
) -> Result<
    (
        BTreeMap<usize, Block>,
        BTreeMap<usize, Block>,
        BTreeSet<usize>,
        Vec<Loss>,
    ),
    Error,
> {
    let mut decoded_calls = BTreeMap::new();
    let mut decoded_results = BTreeMap::new();
    let mut dropped = BTreeSet::new();
    let mut losses = Vec::new();

    let mut i = 0;
    while i < items.len() {
        let item = &items[i];
        if item.kind == "apply_patch_call_output" {
            return Err(Error::new(format!(
                "responses: input[{i}]: apply_patch tool result without preceding tool calls (INV-3)"
            )));
        }
        let is_assistant = (item.kind.is_empty() || item.kind == ITEM_TYPE_MESSAGE)
            && item.role == ROLE_ASSISTANT
            || item.kind == ITEM_TYPE_FUNCTION_CALL
            || item.kind == ITEM_TYPE_CUSTOM_TOOL_CALL
            || item.kind == "apply_patch_call"
            || item.kind == ITEM_TYPE_REASONING
            || item.kind == "web_search_call";

        if !is_assistant {
            i += 1;
            continue;
        }

        let mut calls: Vec<(String, String, usize)> = Vec::new();
        let mut seen_call_ids: BTreeSet<String> = BTreeSet::new();
        let mut a_start = i;
        while a_start < items.len() {
            let it = &items[a_start];
            if it.kind == "additional_tools" {
                a_start += 1;
                continue;
            }
            let kind = match it.kind.as_str() {
                ITEM_TYPE_FUNCTION_CALL => "function",
                ITEM_TYPE_CUSTOM_TOOL_CALL => "custom",
                "apply_patch_call" => "apply_patch",
                ITEM_TYPE_REASONING | "web_search_call" => "",
                "" | ITEM_TYPE_MESSAGE if it.role == ROLE_ASSISTANT => "",
                _ => break,
            };
            if !kind.is_empty() {
                if kind == "apply_patch" && it.call_id.is_empty() {
                    return Err(Error::new(format!(
                        "responses: input[{a_start}]: apply_patch tool call requires nonempty call_id (INV-3)"
                    )));
                }
                if seen_call_ids.contains(&it.call_id) {
                    return Err(Error::new(format!(
                        "responses: input[{a_start}]: duplicate call_id {:?} in turn (INV-3)",
                        it.call_id
                    )));
                }
                seen_call_ids.insert(it.call_id.clone());
                calls.push((it.call_id.clone(), kind.to_string(), a_start));
            }
            a_start += 1;
        }

        let mut results: Vec<(String, String, usize)> = Vec::new();
        let mut o_start = a_start;
        while o_start < items.len() {
            let it = &items[o_start];
            if it.kind == "additional_tools" {
                o_start += 1;
                continue;
            }
            let kind = match it.kind.as_str() {
                ITEM_TYPE_FUNCTION_CALL_OUTPUT => "function",
                ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT => "custom",
                "apply_patch_call_output" => "apply_patch",
                _ => break,
            };
            if kind == "apply_patch" && it.call_id.is_empty() {
                return Err(Error::new(format!(
                    "responses: input[{o_start}]: apply_patch tool result requires nonempty call_id (INV-3)"
                )));
            }
            results.push((it.call_id.clone(), kind.to_string(), o_start));
            o_start += 1;
        }

        let has_apply_patch = calls.iter().any(|c| c.1 == "apply_patch")
            || results.iter().any(|r| r.1 == "apply_patch");

        if has_apply_patch {
            if calls.len() != results.len() {
                return Err(Error::new(format!(
                    "responses: tool calls count ({}) and results count ({}) mismatch (INV-3)",
                    calls.len(),
                    results.len()
                )));
            }
            let matched = calls
                .iter()
                .zip(&results)
                .all(|(c, r)| c.0 == r.0 && c.1 == r.1);
            if !matched {
                return Err(Error::new(
                    "responses: tool result identity/type/order mismatch (INV-3)",
                ));
            }
            for (c, r) in calls.iter().zip(&results) {
                if c.1 != "apply_patch" {
                    continue;
                }
                let c_idx = c.2;
                let o_idx = r.2;
                let c_item = &items[c_idx];
                let o_item = &items[o_idx];

                let mut call_losses = Vec::new();
                let op = decode_apply_patch_operation(
                    c_item.operation.as_ref(),
                    &format!("input[{c_idx}]"),
                    &mut call_losses,
                )?;
                let call_status = decode_apply_patch_call_status(
                    &c_item.status,
                    &format!("input[{c_idx}]"),
                    &mut call_losses,
                )?;

                let mut res_losses = Vec::new();
                let res_status = decode_apply_patch_result_status(
                    &o_item.status,
                    &format!("input[{o_idx}]"),
                    &mut res_losses,
                )?;

                let output_str = match &o_item.output {
                    None => None,
                    Some(OutputValue::Text(s)) => Some(s.clone()),
                    Some(_) => {
                        return Err(Error::new(format!(
                            "responses: input[{o_idx}].output must be a string"
                        )));
                    }
                };

                let has_call_loss = op.is_none() || call_status.is_none();
                let has_res_loss = res_status.is_none();

                if has_call_loss || has_res_loss {
                    dropped.insert(c_idx);
                    dropped.insert(o_idx);
                    if has_call_loss {
                        losses.extend(call_losses);
                    } else {
                        losses.push(loss(
                            format!("input[{c_idx}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "paired apply_patch result has unsupported semantic",
                        ));
                    }
                    if has_res_loss {
                        losses.extend(res_losses);
                    } else {
                        losses.push(loss(
                            format!("input[{o_idx}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "paired apply_patch call has unsupported semantic",
                        ));
                    }
                } else if let (Some(op), Some(cs), Some(rs)) = (op, call_status, res_status) {
                    decoded_calls.insert(
                        c_idx,
                        Block::ApplyPatchToolUse {
                            id: c_item.call_id.clone(),
                            status: cs,
                            operation: op,
                            native: Vec::new(),
                        },
                    );
                    decoded_results.insert(
                        o_idx,
                        Block::ApplyPatchToolResult {
                            tool_use_id: o_item.call_id.clone(),
                            status: rs,
                            output: output_str,
                            native: Vec::new(),
                        },
                    );
                }
            }
        }

        i = o_start;
    }

    Ok((decoded_calls, decoded_results, dropped, losses))
}

/// N-R-5 merges assistant items and function-call items into one assistant
/// message, with ordinary content before tool-use blocks.
pub(crate) fn decode_assistant_run(
    items: &[InputItem],
    start: usize,
    decoded_calls: &BTreeMap<usize, Block>,
    dropped: &BTreeSet<usize>,
    markers: &mut Vec<(usize, Option<usize>)>,
) -> Result<(Option<IrMessage>, usize, Vec<Loss>), Error> {
    let mut thinkings = Vec::new();
    let mut text = Vec::new();
    let mut calls = Vec::new();
    let mut origins = [Vec::new(), Vec::new(), Vec::new()];
    let mut previous = start;
    let mut marker_indices = Vec::new();
    let mut losses = Vec::new();
    let mut index = start;
    while index < items.len() {
        for (origins, len) in origins
            .iter_mut()
            .zip([thinkings.len(), text.len(), calls.len()])
        {
            origins.resize(len, previous);
        }
        let item = &items[index];
        if item.kind == "additional_tools" {
            marker_indices.push(index);
            index += 1;
            continue;
        }
        previous = index;
        if item.kind == "apply_patch_call" {
            if dropped.contains(&index) {
                index += 1;
                continue;
            }
            if let Some(block) = decoded_calls.get(&index) {
                calls.push(block.clone());
                index += 1;
                continue;
            }
            return Err(Error::new(format!(
                "responses: input[{index}]: unpaired apply_patch_call (INV-3)"
            )));
        }
        if item.kind == "web_search_call" {
            let action = item.action.as_ref().unwrap_or(&Value::Null);
            losses.extend(
                oxa_ir::inspect_web_search_call(
                    &item.id,
                    &item.status,
                    action,
                    &format!("input[{index}]"),
                )
                .map_err(|error| Error::new(error.to_string()))?,
            );
            calls.push(Block::WebSearchCall {
                id: item.id.clone(),
                status: item.status.clone(),
                action: action.clone(),
                extra: item.extra.clone(),
            });
            index += 1;
            continue;
        }
        if item.kind == ITEM_TYPE_REASONING {
            for (part_index, part) in item.summary.iter().enumerate() {
                if part.kind == PART_TYPE_OUTPUT_TEXT || part.kind == "summary_text" {
                    if !part.annotations.is_empty() {
                        losses.push(loss(
                            format!("input[{index}].summary[{part_index}].annotations"),
                            "annotations",
                            LossReason::UnmappedField,
                            "Responses reasoning summary annotations have no IR equivalent",
                        ));
                    }
                    if !part.text.is_empty() {
                        thinkings.push(Block::Thinking {
                            thinking: part.text.clone(),
                            signature: None,
                            native: Vec::new(),
                            kind: None,
                        });
                    }
                } else {
                    losses.push(loss(
                        format!("input[{index}].summary[{part_index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        format!(
                            "Responses reasoning summary type {:?} has no IR equivalent",
                            part.kind
                        ),
                    ));
                }
            }
            let content_parts =
                crate::standard_fields::input_reasoning_content(item, &format!("input[{index}]"))?;
            thinkings.extend(crate::standard_fields::decode_reasoning_content_input(
                content_parts,
                &format!("input[{index}].content"),
                &mut losses,
            ));
            if !item.encrypted_content.is_empty() {
                thinkings.push(Block::EncryptedContent {
                    data: item.encrypted_content.clone(),
                    native: Vec::new(),
                });
            }
            index += 1;
            continue;
        }
        if item.kind == ITEM_TYPE_FUNCTION_CALL {
            let ns = item.namespace.as_deref().unwrap_or_default();
            let final_name = if !ns.is_empty() && !item.name.starts_with(&format!("{ns}.")) {
                format!("{ns}.{}", item.name)
            } else {
                item.name.clone()
            };
            calls.push(Block::ToolUse {
                id: item.call_id.clone(),
                name: final_name,
                input: item.arguments.clone(),
                native: Vec::new(),
                signature: None,
            });
            index += 1;
            continue;
        }
        if item.kind == ITEM_TYPE_CUSTOM_TOOL_CALL {
            let input = item.input.as_ref().ok_or_else(|| {
                Error::new(format!(
                    "responses: input[{index}].input is required for custom_tool_call"
                ))
            })?;
            if item.call_id.is_empty() || item.name.is_empty() {
                return Err(Error::new(format!(
                    "responses: input[{index}] custom_tool_call requires call_id and name"
                )));
            }
            let ns = item.namespace.as_deref().unwrap_or_default();
            let final_name = if !ns.is_empty() && !item.name.starts_with(&format!("{ns}.")) {
                format!("{ns}.{}", item.name)
            } else {
                item.name.clone()
            };
            calls.push(Block::CustomToolUse {
                id: item.call_id.clone(),
                name: final_name,
                input: input.clone(),
                native: Vec::new(),
            });
            index += 1;
            continue;
        }
        if !(item.kind.is_empty() || item.kind == ITEM_TYPE_MESSAGE) || item.role != ROLE_ASSISTANT
        {
            break;
        }
        let phase = crate::standard_fields::decode_message_phase(
            item.phase.as_deref(),
            &format!("input[{index}]"),
            &mut losses,
        );
        let (mut blocks, block_losses) = decode_content(
            item.content.as_ref(),
            &format!("input[{index}].content"),
            false,
        )?;
        if !phase.is_empty() && !crate::standard_fields::apply_phase_to_blocks(&mut blocks, &phase)
        {
            losses.push(crate::standard_fields::message_phase_no_carrier_loss(
                &format!("input[{index}]"),
            ));
        }
        text.extend(blocks);
        losses.extend(block_losses);
        index += 1;
    }
    for (origins, len) in origins
        .iter_mut()
        .zip([thinkings.len(), text.len(), calls.len()])
    {
        origins.resize(len, previous);
    }
    let origins: Vec<usize> = origins.into_iter().flatten().collect();
    for marker in marker_indices {
        let position = origins
            .iter()
            .enumerate()
            .filter(|(_, origin)| **origin > marker)
            .min_by_key(|(_, origin)| **origin)
            .map(|(i, _)| i);
        markers.push((marker, position));
    }
    let mut content = thinkings;
    content.extend(text);
    content.extend(calls);
    if content.is_empty() {
        return Ok((None, index, losses));
    }
    Ok((
        Some(IrMessage {
            role: Role::Assistant,
            content,
        }),
        index,
        losses,
    ))
}

/// N-R-6 merges a maximal function_call_output run into one user message.
pub(crate) fn decode_output_run(
    items: &[InputItem],
    start: usize,
    decoded_results: &BTreeMap<usize, Block>,
    dropped: &BTreeSet<usize>,
    markers: &mut Vec<(usize, Option<usize>)>,
) -> Result<(Option<IrMessage>, usize, Vec<Loss>), Error> {
    let mut content = Vec::new();
    let mut origins = Vec::new();
    let mut previous = start;
    let mut marker_indices = Vec::new();
    let mut losses = Vec::new();
    let mut index = start;
    while index < items.len() {
        origins.resize(content.len(), previous);
        let item = &items[index];
        if item.kind == "additional_tools" {
            marker_indices.push(index);
            index += 1;
            continue;
        }
        previous = index;
        if item.kind != ITEM_TYPE_FUNCTION_CALL_OUTPUT
            && item.kind != ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT
            && item.kind != "apply_patch_call_output"
        {
            break;
        }
        if item.kind == "apply_patch_call_output" {
            if dropped.contains(&index) {
                index += 1;
                continue;
            }
            if let Some(block) = decoded_results.get(&index) {
                content.push(block.clone());
                index += 1;
                continue;
            }
            return Err(Error::new(format!(
                "responses: input[{index}]: unpaired apply_patch_call_output (INV-3)"
            )));
        }
        let output = item.output.as_ref().ok_or_else(|| {
            Error::new(format!(
                "responses: input[{index}].output is required for tool output"
            ))
        })?;
        if item.kind == ITEM_TYPE_FUNCTION_CALL_OUTPUT {
            let content_blocks = match output {
                OutputValue::Other(_) => {
                    return Err(Error::new(format!(
                        "responses: input[{index}].output must be a string or content list"
                    )));
                }
                OutputValue::Text(text) => vec![Block::Text {
                    logprobs: None,
                    text: text.clone(),
                    citations: None,
                    native: Vec::new(),
                    signature: None,
                    phase: None,
                }],
                OutputValue::Parts(parts) => {
                    let mut blocks = Vec::new();
                    for (j, p) in parts.iter().enumerate() {
                        let path = format!("input[{index}].output[{j}]");
                        match p.kind.as_str() {
                            PART_TYPE_INPUT_TEXT => blocks.push(Block::Text {
                                logprobs: None,
                                text: p.text.clone(),
                                citations: None,
                                native: Vec::new(),
                                signature: None,
                                phase: None,
                            }),
                            PART_TYPE_INPUT_AUDIO => {
                                let (block, item_loss) = decode_audio_part(p, &path)?;
                                if let Some(block) = block {
                                    blocks.push(block);
                                }
                                if let Some(item_loss) = item_loss {
                                    losses.push(item_loss);
                                }
                            }
                            _ => losses.push(loss(
                                path,
                                "type",
                                LossReason::UnsupportedSemantic,
                                "function tool output content is not supported",
                            )),
                        }
                    }
                    blocks
                }
            };
            content.push(Block::ToolResult {
                tool_use_id: item.call_id.clone(),
                content: content_blocks,
                is_error: None,
                status: None,
                native: Vec::new(),
            });
        } else {
            if item.call_id.is_empty() {
                return Err(Error::new(format!(
                    "responses: input[{index}].call_id is required for custom_tool_call_output"
                )));
            }
            let custom = match output {
                OutputValue::Other(_) => {
                    return Err(Error::new(format!(
                        "responses: input[{index}].output must be a string or content list"
                    )));
                }
                OutputValue::Text(text) => CustomToolOutput::Text(text.clone()),
                OutputValue::Parts(parts) => {
                    let mut blocks = Vec::new();
                    for (j, p) in parts.iter().enumerate() {
                        let path = format!("input[{index}].output[{j}]");
                        match p.kind.as_str() {
                            PART_TYPE_INPUT_TEXT => {
                                if !p.image_url.is_empty() {
                                    losses.push(loss(
                                        format!("{path}.image_url"),
                                        "image_url",
                                        LossReason::UnmappedField,
                                        "input_text has no image_url field",
                                    ));
                                }
                                blocks.push(Block::Text {
                                    logprobs: None,
                                    text: p.text.clone(),
                                    citations: None,
                                    native: Vec::new(),
                                    signature: None,
                                    phase: None,
                                });
                            }
                            PART_TYPE_INPUT_AUDIO => {
                                let (block, item_loss) = decode_audio_part(p, &path)?;
                                if let Some(block) = block {
                                    blocks.push(block);
                                }
                                if let Some(item_loss) = item_loss {
                                    losses.push(item_loss);
                                }
                            }
                            PART_TYPE_INPUT_IMAGE if !p.image_url.is_empty() => {
                                match decode_image_url(&p.image_url, &format!("{path}.image_url")) {
                                    Ok(b) => blocks.push(b),
                                    Err(l) => losses.push(l),
                                }
                                if p.detail.is_some() {
                                    losses.push(loss(
                                        format!("{path}.detail"),
                                        "detail",
                                        LossReason::UnmappedField,
                                        "input_image detail has no IR equivalent",
                                    ));
                                }
                            }
                            _ => losses.push(loss(
                                path,
                                "type",
                                LossReason::UnsupportedSemantic,
                                "custom tool output content is not supported",
                            )),
                        }
                    }
                    CustomToolOutput::Content(blocks)
                }
            };
            content.push(Block::CustomToolResult {
                tool_use_id: item.call_id.clone(),
                output: custom,
                status: None,
                native: Vec::new(),
            });
        }
        index += 1;
    }
    origins.resize(content.len(), previous);
    for marker in marker_indices {
        let position = origins
            .iter()
            .enumerate()
            .filter(|(_, origin)| **origin > marker)
            .min_by_key(|(_, origin)| **origin)
            .map(|(i, _)| i);
        markers.push((marker, position));
    }
    if content.is_empty() {
        return Ok((None, index, losses));
    }
    Ok((
        Some(IrMessage {
            role: Role::User,
            content,
        }),
        index,
        losses,
    ))
}

/// N-R-9 maps Responses tool choice forms to the IR modes.
pub(crate) fn decode_tool_choice(value: Option<&Value>) -> (Option<ToolChoice>, Vec<Loss>) {
    let Some(value) = value else {
        return (None, Vec::new());
    };
    match value {
        Value::String(choice) => match choice.as_str() {
            TOOL_CHOICE_AUTO => (
                Some(ToolChoice {
                    mode: ToolChoiceMode::Auto,
                    name: None,
                    tool_type: None,
                    disable_parallel: None,
                }),
                Vec::new(),
            ),
            TOOL_CHOICE_NONE => (
                Some(ToolChoice {
                    mode: ToolChoiceMode::None,
                    name: None,
                    tool_type: None,
                    disable_parallel: None,
                }),
                Vec::new(),
            ),
            TOOL_CHOICE_REQUIRED => (
                Some(ToolChoice {
                    mode: ToolChoiceMode::Any,
                    name: None,
                    tool_type: None,
                    disable_parallel: None,
                }),
                Vec::new(),
            ),
            other => (
                None,
                vec![loss(
                    "tool_choice",
                    "tool_choice",
                    LossReason::UnsupportedSemantic,
                    format!("Responses tool_choice {other:?} has no IR equivalent"),
                )],
            ),
        },
        Value::Object(choice) => {
            let kind = choice
                .get("type")
                .and_then(Value::as_str)
                .unwrap_or_default();
            if kind == "apply_patch" {
                return (
                    Some(ToolChoice {
                        mode: ToolChoiceMode::Tool,
                        name: None,
                        tool_type: Some(ToolType::ApplyPatch),
                        disable_parallel: None,
                    }),
                    Vec::new(),
                );
            }
            let raw_name = choice
                .get("name")
                .and_then(Value::as_str)
                .unwrap_or_default();
            let ns = choice
                .get("namespace")
                .and_then(Value::as_str)
                .unwrap_or_default();
            let name = if !ns.is_empty() && !raw_name.starts_with(&format!("{ns}.")) {
                format!("{ns}.{raw_name}")
            } else {
                raw_name.to_string()
            };
            if (kind == TOOL_TYPE_FUNCTION || kind == TOOL_TYPE_CUSTOM) && !name.is_empty() {
                (
                    Some(ToolChoice {
                        mode: ToolChoiceMode::Tool,
                        name: Some(name),
                        tool_type: if kind == TOOL_TYPE_CUSTOM {
                            Some(ToolType::Custom)
                        } else {
                            None
                        },
                        disable_parallel: None,
                    }),
                    Vec::new(),
                )
            } else {
                (
                    None,
                    vec![loss(
                        "tool_choice",
                        "tool_choice",
                        LossReason::UnsupportedSemantic,
                        "only named function Responses tool_choice values are supported",
                    )],
                )
            }
        }
        _ => (
            None,
            vec![loss(
                "tool_choice",
                "tool_choice",
                LossReason::UnsupportedSemantic,
                "Responses tool_choice has no IR equivalent",
            )],
        ),
    }
}

/// N-R-9 renders the IR's four tool-choice modes in Responses form.
pub(crate) fn encode_tool_choice(choice: Option<&ToolChoice>) -> (Option<Value>, Option<Loss>) {
    let Some(choice) = choice else {
        return (None, None);
    };
    match choice.mode {
        ToolChoiceMode::Auto => (Some(json!(TOOL_CHOICE_AUTO)), None),
        ToolChoiceMode::None => (Some(json!(TOOL_CHOICE_NONE)), None),
        ToolChoiceMode::Any => (Some(json!(TOOL_CHOICE_REQUIRED)), None),
        ToolChoiceMode::Tool => {
            if choice.tool_type == Some(ToolType::ApplyPatch) {
                return (Some(json!({ "type": "apply_patch" })), None);
            }
            match choice.name.as_deref() {
                Some(name) if !name.is_empty() => {
                    let kind = if choice.tool_type == Some(ToolType::Custom) {
                        TOOL_TYPE_CUSTOM
                    } else {
                        TOOL_TYPE_FUNCTION
                    };
                    let dot_idx = name.find('.');
                    let val = if let Some(idx) = dot_idx {
                        json!({
                            "type": kind,
                            "namespace": &name[..idx],
                            "name": &name[idx + 1..]
                        })
                    } else {
                        json!({ "type": kind, "name": name })
                    };
                    (Some(val), None)
                }
                _ => (
                    None,
                    Some(loss(
                        "tool_choice",
                        "tool_choice",
                        LossReason::UnsupportedSemantic,
                        "IR named tool choice has no function name",
                    )),
                ),
            }
        }
    }
}

/// Renders an IR image as a Responses input_image part.
pub(crate) fn encode_image_block(
    media_type: Option<&str>,
    data: Option<&str>,
    url: Option<&str>,
    path: &str,
) -> Result<ContentPart, Loss> {
    let data = data.filter(|value| !value.is_empty());
    let url = url.filter(|value| !value.is_empty());
    if data.is_some() && url.is_some() {
        return Err(loss(
            path,
            "image",
            LossReason::UnsupportedSemantic,
            "IR image contains both data and URL",
        ));
    }
    if let Some(data) = data {
        let media_type = media_type.unwrap_or_default();
        if !media_type.to_lowercase().starts_with("image/") || media_type == "image/" {
            return Err(loss(
                path,
                "media_type",
                LossReason::UnsupportedSemantic,
                "IR image media type has no Responses input_image equivalent",
            ));
        }
        return Ok(ContentPart {
            kind: PART_TYPE_INPUT_IMAGE.to_string(),
            image_url: format!("data:{media_type};base64,{data}"),
            ..Default::default()
        });
    }
    if let Some(url) = url
        && is_valid_https_url(url)
    {
        return Ok(ContentPart {
            kind: PART_TYPE_INPUT_IMAGE.to_string(),
            image_url: url.to_string(),
            ..Default::default()
        });
    }
    Err(loss(
        path,
        "image",
        LossReason::UnsupportedSemantic,
        "IR image has no supported Responses input_image equivalent",
    ))
}

/// N-R-3 and N-R-4 render user content as string shorthand only for exactly
/// one text block; otherwise the supported content parts array is used.
fn encode_user_content(
    blocks: &[Block],
    positions: &[usize],
    path: &str,
    official_audio_output: bool,
) -> (ContentValue, Vec<Loss>) {
    let has_pcb = blocks.iter().any(|b| match b {
        Block::Text { native, .. }
        | Block::Image { native, .. }
        | Block::Document { native, .. } => oxa_ir::openai_breakpoint_wire(native).is_some(),
        _ => false,
    });
    if !has_pcb
        && let [
            Block::Text {
                text,
                citations,
                signature,
                ..
            },
        ] = blocks
    {
        let mut losses = Vec::new();
        let index = positions[0];
        if signature.as_ref().is_some_and(|s| !s.is_empty()) {
            losses.push(loss(
                format!("{path}[{index}].signature"),
                "signature",
                LossReason::UnmappedField,
                "Responses carries no signature on message content parts or function_call items",
            ));
        }
        if let Some(cites) = citations
            && !cites.is_empty()
        {
            let has_anthropic = cites.iter().any(|c| c.source != "openai");
            let has_openai = cites.iter().any(|c| c.source == "openai");
            if has_anthropic {
                losses.push(loss(
                    format!("{path}[{index}].citations"),
                    "citations",
                    LossReason::UnsupportedSemantic,
                    "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                ));
            }
            if has_openai {
                losses.push(loss(
                    format!("{path}[{index}].citations"),
                    "citations",
                    LossReason::UnsupportedSemantic,
                    "openai text annotations; the target face cannot preserve source locations and replay metadata",
                ));
            }
        }
        return (ContentValue::Text(text.clone()), losses);
    }
    let mut parts = Vec::new();
    let mut losses = Vec::new();
    let mut has_non_text = false;
    for (&index, block) in positions.iter().zip(blocks) {
        match block {
            Block::Text { text, citations, native, signature, .. } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("{path}[{index}].signature"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                }
                let pcb = oxa_ir::openai_breakpoint_wire(native);
                parts.push(ContentPart {
                    kind: PART_TYPE_INPUT_TEXT.to_string(),
                    text: text.clone(),
                    prompt_cache_breakpoint: pcb,
                    ..Default::default()
                });
                if let Some(cites) = citations && !cites.is_empty() {
                    let has_anthropic = cites.iter().any(|c| c.source != "openai");
                    let has_openai = cites.iter().any(|c| c.source == "openai");
                    if has_anthropic {
                        losses.push(loss(
                            format!("{path}[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                    if has_openai {
                        losses.push(loss(
                            format!("{path}[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                }
            }
            Block::EncryptedContent { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL,
            )),
            Block::Compaction { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic compaction block cannot be represented on the target face",
            )),
            Block::ServerToolUse { .. } | Block::WebSearchToolResult { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL,
            )),
            Block::CompactionItem { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
            )),
            Block::RedactedThinking { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "anthropic encrypted thinking replay state; the target face cannot preserve this block",
            )),
            Block::Image {
                media_type,
                data,
                url,
                native,
                ..
            } => match encode_image_block(
                media_type.as_deref(),
                data.as_deref(),
                url.as_deref(),
                &format!("{path}[{index}]"),
            ) {
                Ok(mut part) => {
                    if let Some(v) = oxa_ir::openai_breakpoint_wire(native) {
                        part.prompt_cache_breakpoint = Some(v);
                    }
                    has_non_text = true;
                    parts.push(part);
                }
                Err(image_loss) => losses.push(image_loss),
            },
            Block::Audio { .. } => {
                if let Some(part) = encode_audio_part(
                    block,
                    &format!("{path}[{index}]"),
                    &mut losses,
                    official_audio_output,
                ) {
                    has_non_text = true;
                    parts.push(part);
                }
            }
            Block::Document { file_id, url, data, text, content_text, content, native, .. } => {
                let mut count = 0;
                if file_id.as_ref().is_some_and(|s| !s.is_empty()) { count += 1; }
                if url.as_ref().is_some_and(|s| !s.is_empty()) { count += 1; }
                if data.as_ref().is_some_and(|s| !s.is_empty()) { count += 1; }
                let alt = text.as_ref().is_some_and(|s| !s.is_empty())
                    || content_text.as_ref().is_some_and(|s| !s.is_empty())
                    || !content.is_empty();
                if alt {
                    has_non_text = true;
                    losses.push(loss(
                        format!("{path}[{index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        if count > 0 {
                            "IR DocumentBlock carries conflicting file sources"
                        } else {
                            "IR DocumentBlock carries no supported file source"
                        },
                    ));
                } else if count == 0 {
                    losses.push(loss(
                        format!("{path}[{index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        "IR DocumentBlock carries no supported file source",
                    ));
                } else if count > 1 {
                    losses.push(loss(
                        format!("{path}[{index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        "IR DocumentBlock carries conflicting file sources",
                    ));
                } else {
                    let pcb = oxa_ir::openai_breakpoint_wire(native);
                    let mut cp = ContentPart {
                        kind: PART_TYPE_INPUT_FILE.to_string(),
                        prompt_cache_breakpoint: pcb,
                        ..Default::default()
                    };
                    if let Some(id) = file_id {
                        cp.file_id = Some(id.clone());
                    } else if let Some(u) = url {
                        cp.file_url = Some(u.clone());
                    } else if let Some(d) = data {
                        cp.file_data = Some(d.clone());
                    }
                    has_non_text = true;
                    parts.push(cp);
                }
            }
            _ => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in a Responses user message",
            )),
        }
    }
    if !has_non_text
        && parts.len() == 1
        && parts[0].kind == PART_TYPE_INPUT_TEXT
        && parts[0].prompt_cache_breakpoint.is_none()
    {
        return (ContentValue::Text(parts[0].text.clone()), losses);
    }
    (ContentValue::Parts(parts), losses)
}

/// N-R-10 hoists function_call_output items ahead of regular user content.
pub(crate) fn encode_user_message(
    message: &IrMessage,
    path: &str,
    offset: usize,
    official_audio_output: bool,
) -> Result<(Vec<InputItem>, Vec<Loss>), Error> {
    let mut normal = Vec::new();
    let mut results = Vec::new();
    let mut first = None;
    let mut last = None;
    for (i, b) in message.content.iter().enumerate() {
        oxa_ir::validate_block_standard_fields(b, &format!("{path}.content[{}]", i + offset))
            .map_err(|error| Error::new(format!("responses: {error}")))?;
        if matches!(
            b,
            Block::ToolResult { .. }
                | Block::CustomToolResult { .. }
                | Block::ApplyPatchToolResult { .. }
        ) {
            results.push((i + offset, b));
            last = Some(i);
        } else {
            first.get_or_insert(i);
            normal.push((b, i + offset));
        }
    }
    let mut losses = Vec::new();
    if let (Some(a), Some(b)) = (first, last)
        && a < b
    {
        losses.push(loss(
            format!("{path}.content"),
            "ordering",
            LossReason::Degraded,
            "tool output items are hoisted ahead of trailing user content",
        ));
    }
    let mut items = Vec::new();
    for &(i, b) in &results {
        match b {
            Block::ToolResult {
                tool_use_id,
                content,
                is_error,
                ..
            } => {
                let mut out = String::new();
                let mut output_parts = Vec::new();
                let mut has_non_text = false;
                for (inner_idx, inner) in content.iter().enumerate() {
                    if let Block::Text {
                        text,
                        signature,
                        phase,
                        ..
                    } = inner
                    {
                        out.push_str(text);
                        output_parts.push(ContentPart {
                            kind: PART_TYPE_INPUT_TEXT.to_string(),
                            text: text.clone(),
                            ..Default::default()
                        });
                        if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                            losses.push(loss(format!("{path}.content[{i}].content[{inner_idx}].signature"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                        }
                        losses.extend(oxa_ir::phase_omissions(
                            &format!("{path}.content[{i}].content[{inner_idx}].phase"),
                            phase.as_deref(),
                        ));
                    } else if matches!(inner, Block::Audio { .. }) {
                        if let Some(part) = encode_audio_part(
                            inner,
                            &format!("{path}.content[{i}].content[{inner_idx}]"),
                            &mut losses,
                            official_audio_output,
                        ) {
                            has_non_text = true;
                            output_parts.push(part);
                        }
                    } else {
                        losses.push(loss(
                            format!("{path}.content[{i}].content[{inner_idx}]"),
                            "content",
                            LossReason::UnsupportedSemantic,
                            "this IR block cannot be rendered in a Responses function_call_output item",
                        ));
                    }
                }
                if *is_error == Some(true) {
                    losses.push(loss(
                        format!("{path}.content[{i}].is_error"),
                        "is_error",
                        LossReason::UnmappedField,
                        "Responses function output has no is_error",
                    ));
                }
                items.push(InputItem {
                    kind: ITEM_TYPE_FUNCTION_CALL_OUTPUT.to_string(),
                    call_id: tool_use_id.clone(),
                    output: Some(if has_non_text {
                        OutputValue::Parts(output_parts)
                    } else {
                        OutputValue::Text(out)
                    }),
                    ..InputItem::default()
                });
            }
            Block::CustomToolResult {
                tool_use_id,
                output,
                status,
                ..
            } => {
                let out = match output {
                    CustomToolOutput::Text(s) => OutputValue::Text(s.clone()),
                    CustomToolOutput::Content(bs) => {
                        let mut parts = Vec::new();
                        for (j, b) in bs.iter().enumerate() {
                            match b {
                                Block::Text { text, phase, .. } => {
                                    parts.push(ContentPart {
                                        kind: PART_TYPE_INPUT_TEXT.to_string(),
                                        text: text.clone(),
                                        ..Default::default()
                                    });
                                    losses.extend(oxa_ir::phase_omissions(
                                        &format!("{path}.content[{i}].output[{j}].phase"),
                                        phase.as_deref(),
                                    ));
                                }
                                Block::Image {
                                    media_type,
                                    data,
                                    url,
                                    ..
                                } => match encode_image_block(
                                    media_type.as_deref(),
                                    data.as_deref(),
                                    url.as_deref(),
                                    &format!("{path}.content[{i}].output[{j}]"),
                                ) {
                                    Ok(p) => parts.push(p),
                                    Err(l) => losses.push(l),
                                },
                                Block::Audio { .. } => {
                                    if let Some(part) = encode_audio_part(
                                        b,
                                        &format!("{path}.content[{i}].output[{j}]"),
                                        &mut losses,
                                        official_audio_output,
                                    ) {
                                        parts.push(part);
                                    }
                                }
                                _ => losses.push(loss(
                                    format!("{path}.content[{i}].output[{j}]"),
                                    "type",
                                    LossReason::UnsupportedSemantic,
                                    "custom tool output content is not supported",
                                )),
                            }
                        }
                        OutputValue::Parts(parts)
                    }
                };
                if status.as_deref() == Some(TOOL_RESULT_STATUS_FAILED) {
                    losses.push(loss(
                        format!("{path}.content[{i}].status"),
                        "status",
                        LossReason::UnmappedField,
                        "Responses custom_tool_call_output items have no status field",
                    ));
                }
                items.push(InputItem {
                    kind: ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT.to_string(),
                    call_id: tool_use_id.clone(),
                    output: Some(out),
                    ..InputItem::default()
                });
            }
            Block::ApplyPatchToolResult {
                tool_use_id,
                status,
                output,
                ..
            } => {
                let status_str = match status {
                    ApplyPatchResultStatus::Completed => "completed",
                    ApplyPatchResultStatus::Failed => "failed",
                };
                items.push(InputItem {
                    kind: "apply_patch_call_output".to_string(),
                    call_id: tool_use_id.clone(),
                    status: status_str.to_string(),
                    output: output.as_ref().map(|s| OutputValue::Text(s.clone())),
                    ..InputItem::default()
                });
            }
            Block::ServerToolUse { .. } | Block::WebSearchToolResult { .. } => losses.push(loss(
                format!("{path}.content[{i}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL,
            )),
            Block::CompactionItem { .. } => losses.push(loss(
                format!("{path}[{i}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
            )),
            _ => unreachable!(),
        }
    }
    if !normal.is_empty() || results.is_empty() {
        let mut groups: Vec<crate::standard_fields::PhaseRun<(&Block, usize)>> = Vec::new();
        for &(block, position) in &normal {
            let phase = match block {
                Block::Text { phase, .. } | Block::Refusal { phase, .. } => {
                    phase.as_deref().unwrap_or("")
                }
                _ => "",
            };
            crate::standard_fields::append_phase_run(&mut groups, phase, (block, position));
        }
        if groups.is_empty() {
            groups.push(crate::standard_fields::PhaseRun::default());
        }
        for group in groups {
            let blocks: Vec<Block> = group
                .items
                .iter()
                .map(|(block, _)| (**block).clone())
                .collect();
            let positions: Vec<usize> = group.items.iter().map(|(_, position)| *position).collect();
            let (c, l) = encode_user_content(
                &blocks,
                &positions,
                &format!("{path}.content"),
                official_audio_output,
            );
            items.push(InputItem {
                role: ROLE_USER.to_string(),
                content: Some(c),
                phase: crate::standard_fields::phase_ptr(&group.phase),
                ..InputItem::default()
            });
            losses.extend(l);
        }
    }
    Ok((items, losses))
}

#[derive(Clone)]
struct AssistantMessagePart {
    part: ContentPart,
    text: String,
    is_text: bool,
    is_refusal: bool,
}

/// N-R-5 renders assistant text before function_call items and preserves the
/// opaque arguments text without parsing or re-serializing it.
pub(crate) fn encode_assistant_message(
    blocks: &[Block],
    path: &str,
) -> Result<(Vec<InputItem>, Vec<Loss>), Error> {
    let mut reasoning = ReasoningBuilder::new();
    let mut groups: Vec<crate::standard_fields::PhaseRun<AssistantMessagePart>> = Vec::new();
    let mut calls = Vec::new();
    let mut losses = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        oxa_ir::validate_block_standard_fields(block, &format!("{path}[{index}]"))
            .map_err(|error| Error::new(format!("responses: {error}")))?;
        match block {
            Block::Text {
                text: value,
                citations,
                signature,
                phase,
                ..
            } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("{path}[{index}].signature"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                }
                if let Some(cites) = citations
                    && !cites.is_empty()
                {
                    let has_anthropic = cites.iter().any(|c| c.source != "openai");
                    let has_openai = cites.iter().any(|c| c.source == "openai");
                    if has_anthropic {
                        losses.push(loss(
                            format!("{path}[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                    if has_openai {
                        losses.push(loss(
                            format!("{path}[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                }
                crate::standard_fields::append_phase_run(
                    &mut groups,
                    phase.as_deref().unwrap_or(""),
                    AssistantMessagePart {
                        part: ContentPart {
                            kind: PART_TYPE_OUTPUT_TEXT.to_string(),
                            text: value.clone(),
                            ..Default::default()
                        },
                        text: value.clone(),
                        is_text: true,
                        is_refusal: false,
                    },
                );
            }
            Block::Compaction { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic compaction block cannot be represented on the target face",
            )),
            Block::CompactionItem { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
            )),
            Block::RedactedThinking { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "anthropic encrypted thinking replay state; the target face cannot preserve this block",
            )),
            Block::EncryptedContent { data, .. } => {
                if !data.is_empty() {
                    reasoning.add_cipher(data.clone());
                }
            }
            Block::Thinking {
                thinking,
                signature,
                kind,
                ..
            } => {
                reasoning.add_thinking(crate::standard_fields::thinking_part(
                    kind.as_deref(),
                    thinking,
                ));
                if signature
                    .as_deref()
                    .is_some_and(|signature| !signature.is_empty())
                {
                    losses.push(loss(
                        format!("{path}[{index}].signature"),
                        "signature",
                        LossReason::UnmappedField,
                        "Responses request reasoning items carry no provider signature",
                    ));
                }
            }
            Block::ApplyPatchToolUse {
                id,
                status,
                operation,
                ..
            } => {
                let status_str = match status {
                    ApplyPatchCallStatus::InProgress => "in_progress",
                    ApplyPatchCallStatus::Completed => "completed",
                };
                calls.push(InputItem {
                    kind: "apply_patch_call".to_string(),
                    call_id: id.clone(),
                    status: status_str.to_string(),
                    operation: Some(encode_apply_patch_operation(operation)),
                    ..InputItem::default()
                });
            }
            Block::ToolUse {
                id, name, input, signature, ..
            } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("{path}[{index}].signature"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                }
                let dot_idx = name.find('.');
                let (ns, nm) = if let Some(idx) = dot_idx {
                    (Some(name[..idx].to_string()), name[idx + 1..].to_string())
                } else {
                    (None, name.clone())
                };
                calls.push(InputItem {
                    kind: ITEM_TYPE_FUNCTION_CALL.to_string(),
                    call_id: id.clone(),
                    name: nm,
                    namespace: ns,
                    arguments: input.clone(),
                    ..InputItem::default()
                });
            }
            Block::CustomToolUse {
                id, name, input, ..
            } => {
                let dot_idx = name.find('.');
                let (ns, nm) = if let Some(idx) = dot_idx {
                    (Some(name[..idx].to_string()), name[idx + 1..].to_string())
                } else {
                    (None, name.clone())
                };
                calls.push(InputItem {
                    kind: ITEM_TYPE_CUSTOM_TOOL_CALL.to_string(),
                    call_id: id.clone(),
                    name: nm,
                    namespace: ns,
                    input: Some(input.clone()),
                    ..InputItem::default()
                });
            }
            Block::WebSearchCall { id, status, action, extra } => calls.push(InputItem {
                kind: "web_search_call".into(), id: id.clone(), status: status.clone(), action: Some(action.clone()), extra: extra.clone(), ..InputItem::default()
            }),
            Block::Refusal {
                refusal,
                category,
                phase,
                ..
            } => {
                if category.is_some() {
                    losses.push(loss(
                        format!("{path}[{index}].category"),
                        "category",
                        LossReason::UnsupportedSemantic,
                        "Anthropic refusal category has no Responses equivalent",
                    ));
                }
                crate::standard_fields::append_phase_run(
                    &mut groups,
                    phase.as_deref().unwrap_or(""),
                    AssistantMessagePart {
                        part: ContentPart {
                            kind: "refusal".to_string(),
                            refusal: Some(refusal.clone()),
                            ..Default::default()
                        },
                        text: String::new(),
                        is_text: false,
                        is_refusal: true,
                    },
                );
            }
            Block::ToolReference { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in a Responses item",
            )),
            Block::ServerToolUse { .. } | Block::WebSearchToolResult { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL,
            )),
            Block::Image { .. }
            | Block::Document { .. }
            | Block::Audio { .. }
            | Block::ToolResult { .. }
            | Block::CustomToolResult { .. }
            | Block::ApplyPatchToolResult { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in a Responses assistant input item",
            )),
        }
    }
    let mut items = Vec::new();
    for item in reasoning.items {
        let content = if item.content.is_empty() {
            None
        } else {
            Some(ContentValue::Parts(
                item.content
                    .into_iter()
                    .map(|part| ContentPart {
                        kind: part.kind,
                        text: part.text,
                        ..ContentPart::default()
                    })
                    .collect(),
            ))
        };
        items.push(InputItem {
            kind: ITEM_TYPE_REASONING.to_string(),
            summary: item.summary,
            content,
            encrypted_content: item.cipher.unwrap_or_default(),
            ..InputItem::default()
        });
    }
    let groups_empty = groups.is_empty();
    for run in groups {
        let mut parts = Vec::new();
        let mut text = String::new();
        let mut has_refusal = false;
        let mut has_text = false;
        for item in run.items {
            parts.push(item.part);
            has_refusal = has_refusal || item.is_refusal;
            if item.is_text {
                has_text = true;
                text.push_str(&item.text);
            }
        }
        if has_refusal {
            items.push(InputItem {
                role: ROLE_ASSISTANT.to_string(),
                content: Some(ContentValue::Parts(parts)),
                phase: crate::standard_fields::phase_ptr(&run.phase),
                ..InputItem::default()
            });
        } else if has_text {
            items.push(InputItem {
                role: ROLE_ASSISTANT.to_string(),
                content: Some(ContentValue::Text(text)),
                phase: crate::standard_fields::phase_ptr(&run.phase),
                ..InputItem::default()
            });
        }
    }
    if groups_empty && blocks.is_empty() && items.is_empty() {
        items.push(InputItem {
            role: ROLE_ASSISTANT.to_string(),
            content: Some(ContentValue::Text(String::new())),
            ..InputItem::default()
        });
    }
    items.extend(calls);
    Ok((items, losses))
}

pub(crate) fn content_system(blocks: Vec<Block>, path: &str) -> (Vec<SystemBlock>, Vec<Loss>) {
    let mut out = Vec::new();
    let mut losses = Vec::new();
    for (index, block) in blocks.into_iter().enumerate() {
        match block {
            Block::Text { text, native, .. } => out.push(SystemBlock::Text {
                text,
                role: String::new(),
                native,
            }),
            _ => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in the IR system field",
            )),
        }
    }
    (out, losses)
}

pub(crate) struct ReasoningItem {
    pub(crate) summary: Vec<OutputPart>,
    pub(crate) content: Vec<OutputPart>,
    pub(crate) cipher: Option<String>,
}

pub(crate) struct ReasoningBuilder {
    pub(crate) items: Vec<ReasoningItem>,
    cur: Option<usize>,
}

impl ReasoningBuilder {
    pub(crate) fn new() -> Self {
        Self {
            items: Vec::new(),
            cur: None,
        }
    }

    pub(crate) fn add_thinking(&mut self, part: OutputPart) {
        if let Some(idx) = self.cur
            && self.items[idx].cipher.is_some()
        {
            self.cur = None;
        }
        let idx = match self.cur {
            Some(i) => i,
            None => {
                self.items.push(ReasoningItem {
                    summary: Vec::new(),
                    content: Vec::new(),
                    cipher: None,
                });
                let i = self.items.len() - 1;
                self.cur = Some(i);
                i
            }
        };
        if part.kind == crate::types::PART_TYPE_REASONING_TEXT {
            self.items[idx].content.push(part);
            return;
        }
        self.items[idx].summary.push(part);
    }

    pub(crate) fn add_cipher(&mut self, cipher: String) {
        if let Some(idx) = self.cur
            && self.items[idx].cipher.is_some()
        {
            self.cur = None;
        }
        let idx = match self.cur {
            Some(i) => i,
            None => {
                self.items.push(ReasoningItem {
                    summary: Vec::new(),
                    content: Vec::new(),
                    cipher: None,
                });
                self.items.len() - 1
            }
        };
        self.items[idx].cipher = Some(cipher);
        self.cur = None;
    }
}

fn decode_audio_part(
    part: &ContentPart,
    path: &str,
) -> Result<(Option<Block>, Option<Loss>), Error> {
    // The two flags are complementary: a well-formed object is held in
    // input_audio, any other present member in input_audio_present.
    let has_nested = part.input_audio.is_some() || part.input_audio_present;
    let has_url = part.audio_url.is_some() || part.audio_url_present;
    let has_file = part.file_id.is_some() || part.file_id_present;
    if (has_nested as u8) + (has_url as u8) + (has_file as u8) != 1 {
        return Err(Error::new(format!(
            "responses: {path}: input_audio requires exactly one source"
        )));
    }
    if has_nested {
        let Some(nested) = &part.input_audio else {
            return Err(Error::new(format!(
                "responses: {path}.input_audio must be an object"
            )));
        };
        if nested.data.is_empty() || nested.format.is_empty() {
            return Err(Error::new(format!(
                "responses: {path}.input_audio requires data and format"
            )));
        }
        let media = match nested.format.as_str() {
            "wav" => "audio/wav",
            "mp3" => "audio/mpeg",
            _ => return Ok((None, Some(audio_loss(path)))),
        };
        return Ok((
            Some(Block::Audio {
                source: AudioSource::Inline {
                    media_type: media.to_string(),
                    data: nested.data.clone(),
                },
                native: Vec::new(),
            }),
            None,
        ));
    }
    if has_file {
        let Some(id) = &part.file_id else {
            return Err(Error::new(format!(
                "responses: {path}.file_id must be a string"
            )));
        };
        if id.is_empty() {
            return Err(Error::new(format!("responses: {path}.file_id is empty")));
        }
        return Ok((
            Some(Block::Audio {
                source: AudioSource::Reference {
                    provider: "openai".into(),
                    reference_type: "file_id".into(),
                    value: id.clone(),
                    media_type: None,
                },
                native: Vec::new(),
            }),
            None,
        ));
    }
    let Some(raw) = part.audio_url.as_deref() else {
        return Err(Error::new(format!(
            "responses: {path}.audio_url must be a string"
        )));
    };
    let Some(comma) = raw.find(',') else {
        return Ok((None, Some(audio_loss(path))));
    };
    let marker = ";base64";
    if !raw
        .get(..5)
        .is_some_and(|prefix| prefix.eq_ignore_ascii_case("data:"))
        || comma <= 5 + marker.len()
        || !raw
            .get(comma - marker.len()..comma)
            .is_some_and(|suffix| suffix.eq_ignore_ascii_case(marker))
    {
        return Ok((None, Some(audio_loss(path))));
    }
    let Some(media) = unescape_audio_mime(&raw[5..comma - marker.len()]) else {
        return Ok((None, Some(audio_loss(path))));
    };
    let data = &raw[comma + 1..];
    if !media.to_ascii_lowercase().starts_with("audio/") || media.len() <= 6 || data.is_empty() {
        return Ok((None, Some(audio_loss(path))));
    }
    Ok((
        Some(Block::Audio {
            source: AudioSource::Inline {
                media_type: media,
                data: data.to_string(),
            },
            native: Vec::new(),
        }),
        None,
    ))
}

fn unescape_audio_mime(media: &str) -> Option<String> {
    let mut decoded = Vec::with_capacity(media.len());
    let mut bytes = media.bytes();
    while let Some(byte) = bytes.next() {
        if byte == b'%' {
            let high = char::from(bytes.next()?).to_digit(16)? as u8;
            let low = char::from(bytes.next()?).to_digit(16)? as u8;
            decoded.push(high << 4 | low);
        } else {
            decoded.push(byte);
        }
    }
    String::from_utf8(decoded).ok()
}

fn escape_mime_token(value: &str, extra: &str) -> String {
    const HEX: &[u8] = b"0123456789ABCDEF";
    let mut encoded = String::with_capacity(value.len());
    for byte in value.bytes() {
        if byte.is_ascii_alphanumeric()
            || b"-_.!~*'()".contains(&byte)
            || extra.as_bytes().contains(&byte)
        {
            encoded.push(char::from(byte));
        } else {
            encoded.push('%');
            encoded.push(char::from(HEX[(byte >> 4) as usize]));
            encoded.push(char::from(HEX[(byte & 15) as usize]));
        }
    }
    encoded
}

/// Splits on semicolons outside quoted strings, so a semicolon inside a
/// parameter value stays part of that value.
fn split_mime_parameters(mime: &str) -> Vec<&str> {
    let mut segments = Vec::new();
    let mut start = 0;
    let mut in_quotes = false;
    let mut escaped = false;
    for (index, char) in mime.char_indices() {
        if in_quotes {
            if escaped {
                escaped = false;
            } else if char == '\\' {
                escaped = true;
            } else if char == '"' {
                in_quotes = false;
            }
            continue;
        }
        if char == '"' {
            in_quotes = true;
        } else if char == ';' {
            segments.push(&mime[start..index]);
            start = index + 1;
        }
    }
    segments.push(&mime[start..]);
    segments
}

/// Remove ASCII padding around MIME separators (spec/19).
fn trim_mime_space(value: &str) -> &str {
    value.trim_matches(|c: char| matches!(c, ' ' | '\t' | '\r' | '\n'))
}

fn escape_audio_mime(mime: &str) -> String {
    let segments = split_mime_parameters(mime);
    let mut encoded = escape_mime_token(trim_mime_space(segments[0]), "/");
    for segment in &segments[1..] {
        encoded.push(';');
        match trim_mime_space(segment).split_once('=') {
            Some((name, value)) => {
                encoded.push_str(&escape_mime_token(trim_mime_space(name), ""));
                encoded.push('=');
                encoded.push_str(&escape_mime_token(trim_mime_space(value), "/="));
            }
            None => encoded.push_str(&escape_mime_token(trim_mime_space(segment), "")),
        }
    }
    encoded
}

fn audio_loss(path: &str) -> Loss {
    loss(
        path.to_string(),
        "type",
        LossReason::UnsupportedSemantic,
        "audio input has no representation on the target face",
    )
}

fn inline_audio_nested_format(media_type: &str) -> Option<&'static str> {
    match media_type.to_ascii_lowercase().as_str() {
        "audio/wav" | "audio/x-wav" | "audio/wave" | "audio/vnd.wave" => Some("wav"),
        "audio/mpeg" | "audio/mp3" => Some("mp3"),
        _ => None,
    }
}

fn encode_audio_part(
    block: &Block,
    path: &str,
    losses: &mut Vec<Loss>,
    official_audio_output: bool,
) -> Option<ContentPart> {
    let Block::Audio { source, .. } = block else {
        return None;
    };
    match source {
        AudioSource::Inline { media_type, data } => {
            let format = official_audio_output
                .then(|| inline_audio_nested_format(media_type))
                .flatten();
            if let Some(format) = format {
                return Some(ContentPart {
                    kind: PART_TYPE_INPUT_AUDIO.to_string(),
                    input_audio: Some(AudioInputWire {
                        data: data.clone(),
                        format: format.to_string(),
                    }),
                    ..Default::default()
                });
            }
            Some(ContentPart {
                kind: PART_TYPE_INPUT_AUDIO.to_string(),
                audio_url: Some(format!(
                    "data:{};base64,{data}",
                    escape_audio_mime(media_type)
                )),
                ..Default::default()
            })
        }
        AudioSource::Reference {
            provider,
            reference_type,
            value,
            media_type,
        } if provider == "openai" && reference_type == "file_id" => {
            if media_type.is_some() {
                losses.push(loss(
                    path.to_string(),
                    "media_type",
                    LossReason::UnmappedField,
                    "OpenAI audio file references carry no media_type",
                ));
            }
            Some(ContentPart {
                kind: PART_TYPE_INPUT_AUDIO.to_string(),
                file_id: Some(value.clone()),
                ..Default::default()
            })
        }
        _ => {
            losses.push(audio_loss(path));
            None
        }
    }
}
