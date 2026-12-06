//! OpenAI Responses streaming decoder: converts Responses streaming events into IR events (face → IR).

use oxa_ir::{
    Block, Delta, Event, InputTokensDetails, Loss, LossReason, OutputTokensDetails, Usage,
};

use crate::config::Config;
use crate::decode::decode_status;
use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    EVENT_TYPE_RESPONSE_COMPLETED, EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
    EVENT_TYPE_RESPONSE_CONTENT_PART_DONE, EVENT_TYPE_RESPONSE_CREATED,
    EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA, EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE,
    EVENT_TYPE_RESPONSE_FAILED, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA,
    EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE, EVENT_TYPE_RESPONSE_INCOMPLETE,
    EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED, EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
    EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE, ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_FUNCTION_CALL, ITEM_TYPE_FUNCTION_CALL_OUTPUT, ITEM_TYPE_MESSAGE,
    ITEM_TYPE_REASONING, OutputValue, PART_TYPE_OUTPUT_TEXT, ROLE_ASSISTANT, StreamEvent,
};

struct StreamFunctionCall {
    call_id: String,
    name: String,
    fragments: Vec<String>,
    arguments_done: bool,
    custom: bool,
    snapshot: Option<String>,
}

/// Incrementally converts an OpenAI Responses event stream into IR events.
#[derive(Clone)]
struct CompletedCustomCall {
    _item_id: String,
    call_id: String,
    name: String,
    input: String,
}

struct StreamApplyPatchCall {
    call_id: String,
}

struct StreamApplyPatchResult {
    call_id: String,
}

pub struct StreamDecoder {
    config: Config,
    losses: Vec<Loss>,
    started: bool,
    terminated: bool,
    flushed: bool,
    next_output_index: i64,
    next_block_index: i64,
    item_open: bool,
    skipped_item: bool,
    item_type: String,
    item_id: String,
    skipped_call_id: String,
    output_index: i64,
    next_content_index: i64,
    function_call: Option<StreamFunctionCall>,
    apply_patch_call: Option<StreamApplyPatchCall>,
    apply_patch_result: Option<StreamApplyPatchResult>,
    completed_custom_calls: Vec<CompletedCustomCall>,
    completed_items: Vec<crate::types::OutputItem>,
    tool_use_seen: bool,
    encrypted_content_loss_recorded: bool,
    block_open: bool,
    skipped_part: bool,
    block_index: i64,
    content_index: i64,
    text_done: bool,
}

impl StreamDecoder {
    pub fn feed_json(&mut self, raw: &str) -> Result<Vec<Event>, Error> {
        oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
        let root: &serde_json::value::RawValue =
            serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
        let cleaned = crate::audit::clean_json(root, "event")?;
        let event: StreamEvent =
            serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
        let before = self.losses.len();
        let events = self.feed(&event)?;
        let native_losses = self.losses.split_off(before);
        self.losses
            .extend(crate::audit::audit_losses(raw, "event", native_losses)?);
        Ok(events)
    }

    /// Creates a new decoder for a Responses event stream.
    pub fn new(config: &Config) -> Self {
        StreamDecoder {
            config: config.clone(),
            losses: Vec::new(),
            started: false,
            terminated: false,
            flushed: false,
            next_output_index: 0,
            next_block_index: 0,
            item_open: false,
            skipped_item: false,
            item_type: String::new(),
            item_id: String::new(),
            skipped_call_id: String::new(),
            output_index: 0,
            next_content_index: 0,
            function_call: None,
            apply_patch_call: None,
            apply_patch_result: None,
            completed_custom_calls: Vec::new(),
            completed_items: Vec::new(),
            tool_use_seen: false,
            encrypted_content_loss_recorded: false,
            block_open: false,
            skipped_part: false,
            block_index: 0,
            content_index: 0,
            text_done: false,
        }
    }

    /// Pushes one Responses streaming event and returns any completed IR events.
    pub fn feed(&mut self, ev: &StreamEvent) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("responses: event fed after stream flush"));
        }
        if self.terminated {
            return Err(Error::new("responses: event fed after terminal response"));
        }

        if (self.apply_patch_call.is_some() || self.apply_patch_result.is_some())
            && (ev.kind.starts_with("response.content_part.")
                || ev.kind.starts_with("response.output_text.")
                || ev.kind.starts_with("response.reasoning_summary_")
                || ev.kind.starts_with("response.function_call_arguments.")
                || ev.kind.starts_with("response.custom_tool_call_input."))
        {
            return Err(Error::new(
                "responses: content or delta event on apply patch item",
            ));
        }

        match ev.kind.as_str() {
            EVENT_TYPE_RESPONSE_CREATED => {
                if self.started {
                    return Err(Error::new("responses: duplicate response.created"));
                }
                let Some(response) = &ev.response else {
                    return Err(Error::new("responses: response.created without response"));
                };
                self.started = true;
                Ok(vec![Event::MessageStart {
                    id: response.id.clone(),
                    model: self.config.map_model(&response.model),
                }])
            }
            EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED => {
                self.require_started(EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED)?;
                if self.item_open {
                    return Err(Error::new(
                        "responses: response.output_item.added with an item still open",
                    ));
                }
                let output_index = ev.output_index.unwrap_or(-1);
                if output_index != self.next_output_index {
                    return Err(Error::new(format!(
                        "responses: output_item.added output_index {}, want {}",
                        output_index, self.next_output_index
                    )));
                }
                let Some(item) = &ev.item else {
                    return Err(Error::new(
                        "responses: response.output_item.added without item",
                    ));
                };
                self.next_output_index += 1;
                self.item_open = true;
                self.item_type = item.kind.clone();
                self.output_index = output_index;
                self.item_id = item.id.clone();
                self.skipped_call_id.clear();
                self.next_content_index = 0;
                self.function_call = None;
                self.encrypted_content_loss_recorded = false;

                if item.kind == ITEM_TYPE_MESSAGE && item.role == ROLE_ASSISTANT {
                    return Ok(Vec::new());
                }
                if item.kind == ITEM_TYPE_REASONING {
                    self.record_encrypted_content_loss(output_index, &item.encrypted_content);
                    return Ok(Vec::new());
                }
                if item.kind == crate::types::ITEM_TYPE_APPLY_PATCH_CALL {
                    if item.id.is_empty()
                        || item.call_id.is_empty()
                        || item.status.is_empty()
                        || item.operation.is_none()
                    {
                        return Err(Error::new(
                            "responses: apply_patch_call requires id, call_id, status and operation",
                        ));
                    }
                    self.apply_patch_call = Some(StreamApplyPatchCall {
                        call_id: item.call_id.clone(),
                    });
                    return Ok(Vec::new());
                }
                if item.kind == crate::types::ITEM_TYPE_APPLY_PATCH_CALL_OUTPUT {
                    if item.id.is_empty() || item.call_id.is_empty() || item.status.is_empty() {
                        return Err(Error::new(
                            "responses: apply_patch_call_output requires id, call_id and status",
                        ));
                    }
                    self.apply_patch_result = Some(StreamApplyPatchResult {
                        call_id: item.call_id.clone(),
                    });
                    return Ok(Vec::new());
                }
                if item.kind == ITEM_TYPE_FUNCTION_CALL {
                    if item.id.is_empty() || item.call_id.is_empty() || item.name.is_empty() {
                        return Err(Error::new(
                            "responses: function_call item requires id, call_id, and name",
                        ));
                    }
                    let raw_name = &item.name;
                    let ns = item.namespace.as_deref().unwrap_or("");
                    let name = if !ns.is_empty() && !raw_name.starts_with(&format!("{ns}.")) {
                        format!("{ns}.{raw_name}")
                    } else {
                        raw_name.clone()
                    };
                    self.function_call = Some(StreamFunctionCall {
                        call_id: item.call_id.clone(),
                        name,
                        fragments: vec![item.arguments.clone()],
                        arguments_done: false,
                        custom: false,
                        snapshot: None,
                    });
                    return Ok(Vec::new());
                }
                if item.kind == ITEM_TYPE_CUSTOM_TOOL_CALL {
                    if item.id.is_empty() || item.call_id.is_empty() || item.name.is_empty() {
                        return Err(Error::new(
                            "responses: custom_tool_call item requires id, call_id, and name",
                        ));
                    }
                    if item.input.as_deref() != Some("") {
                        return Err(Error::new(
                            "responses: custom_tool_call added item must carry input empty string",
                        ));
                    }
                    let raw_name = &item.name;
                    let ns = item.namespace.as_deref().unwrap_or("");
                    let name = if !ns.is_empty() && !raw_name.starts_with(&format!("{ns}.")) {
                        format!("{ns}.{raw_name}")
                    } else {
                        raw_name.clone()
                    };
                    self.function_call = Some(StreamFunctionCall {
                        call_id: item.call_id.clone(),
                        name,
                        fragments: Vec::new(),
                        arguments_done: false,
                        custom: true,
                        snapshot: None,
                    });
                    return Ok(Vec::new());
                }
                if item.kind == "web_search_call" || item.kind == crate::types::ITEM_TYPE_COMPACTION
                {
                    return Ok(Vec::new());
                }

                self.skipped_item = true;
                if item.kind == ITEM_TYPE_FUNCTION_CALL_OUTPUT {
                    self.skipped_call_id = item.call_id.clone();
                }
                self.losses
                    .push(unsupported_item_loss(output_index, &item.kind));
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED)?;
                if self.function_call.is_some() {
                    return Err(Error::new(
                        "responses: response.content_part.added on function_call item",
                    ));
                }
                if self.block_open || self.skipped_part {
                    return Err(Error::new(
                        "responses: response.content_part.added with a part still open",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if content_index != self.next_content_index {
                    return Err(Error::new(format!(
                        "responses: content_part.added content_index {}, want {}",
                        content_index, self.next_content_index
                    )));
                }
                self.next_content_index += 1;
                self.content_index = content_index;
                let Some(part) = &ev.part else {
                    return Err(Error::new(
                        "responses: response.content_part.added without part",
                    ));
                };
                if self.skipped_item {
                    self.skipped_part = true;
                    return Ok(Vec::new());
                }
                if part.kind != PART_TYPE_OUTPUT_TEXT {
                    self.skipped_part = true;
                    self.losses.push(loss(
                        format!(
                            "output[{}].content[{}]",
                            ev.output_index.unwrap_or(-1),
                            content_index
                        ),
                        "type",
                        LossReason::UnsupportedSemantic,
                        format!(
                            "Responses streaming content type {:?} is not decoded in the Responses stream profile",
                            part.kind
                        ),
                    ));
                    return Ok(Vec::new());
                }
                self.block_open = true;
                self.block_index = self.next_block_index;
                self.next_block_index += 1;
                self.text_done = false;
                Ok(vec![Event::ContentBlockStart {
                    index: self.block_index,
                    block: Block::Text {
                        logprobs: None,
                        text: part.text.clone(),
                        citations: None,
                        native: Vec::new(),
                        signature: None,
                    },
                }])
            }
            EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA => {
                self.require_custom_tool_call(ev, EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA)?;
                let fragment = ev.delta.as_ref().ok_or_else(|| {
                    Error::new("responses: custom input delta missing delta field")
                })?;
                let call = self.function_call.as_mut().expect("validated custom call");
                if call.arguments_done {
                    return Err(Error::new("responses: custom input delta after input.done"));
                }
                call.fragments.push(fragment.clone());
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE => {
                self.require_custom_tool_call(ev, EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE)?;
                let snapshot = ev.input.as_ref().ok_or_else(|| {
                    Error::new("responses: custom input.done missing input field")
                })?;
                let call = self.function_call.as_mut().expect("validated custom call");
                if !call.fragments.is_empty() && call.fragments.concat() != *snapshot {
                    return Err(Error::new(
                        "responses: custom input.done snapshot does not match input deltas",
                    ));
                }
                if call
                    .snapshot
                    .as_ref()
                    .is_some_and(|previous| previous != snapshot)
                {
                    return Err(Error::new(
                        "responses: conflicting custom input.done snapshots",
                    ));
                }
                call.snapshot = Some(snapshot.clone());
                call.arguments_done = true;
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA => {
                if self.skipped_item {
                    self.require_active_item(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA)?;
                    return Ok(Vec::new());
                }
                self.require_function_call(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA)?;
                let fc = self.function_call.as_mut().unwrap();
                if fc.custom {
                    return Err(Error::new(
                        "responses: function arguments event on custom_tool_call item",
                    ));
                }
                if fc.arguments_done {
                    return Err(Error::new(
                        "responses: response.function_call_arguments.delta after arguments.done",
                    ));
                }
                fc.fragments.push(ev.delta.clone().unwrap_or_default());
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE => {
                if self.skipped_item {
                    self.require_active_item(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE)?;
                    return Ok(Vec::new());
                }
                self.require_function_call(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE)?;
                let fc = self.function_call.as_mut().unwrap();
                if fc.custom {
                    return Err(Error::new(
                        "responses: function arguments event on custom_tool_call item",
                    ));
                }
                if fc.arguments_done {
                    return Err(Error::new(
                        "responses: duplicate response.function_call_arguments.done",
                    ));
                }
                let call_id = ev.call_id.as_deref().unwrap_or("");
                let raw_name = ev.name.as_deref().unwrap_or("");
                let ns = ev.namespace.as_deref().unwrap_or("");
                let full_name = if !ns.is_empty() && !raw_name.starts_with(&format!("{ns}.")) {
                    format!("{ns}.{raw_name}")
                } else {
                    raw_name.to_string()
                };
                let name_matches = raw_name == fc.name
                    || full_name == fc.name
                    || fc.name.ends_with(&format!(".{raw_name}"));
                let arguments = ev.arguments.as_deref().unwrap_or("");
                if call_id != fc.call_id || !name_matches || arguments != fc.fragments.concat() {
                    return Err(Error::new(
                        "responses: response.function_call_arguments.done does not match the active function call",
                    ));
                }
                fc.arguments_done = true;
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA)?;
                if self.function_call.is_some() {
                    return Err(Error::new(
                        "responses: response.output_text.delta on function_call item",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if self.skipped_item || self.skipped_part {
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: output_text.delta content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                if !self.block_open || content_index != self.content_index {
                    return Err(Error::new(
                        "responses: output_text.delta does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new(
                        "responses: output_text.delta after output_text.done",
                    ));
                }
                Ok(vec![Event::ContentBlockDelta {
                    index: self.block_index,
                    delta: Delta::TextDelta {
                        text: ev.delta.clone().unwrap_or_default(),
                    },
                }])
            }
            EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE)?;
                if self.function_call.is_some() {
                    return Err(Error::new(
                        "responses: response.output_text.done on function_call item",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if self.skipped_item || self.skipped_part {
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: output_text.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                if !self.block_open || content_index != self.content_index {
                    return Err(Error::new(
                        "responses: output_text.done does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new("responses: duplicate output_text.done"));
                }
                self.text_done = true;
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED)?;
                if self.skipped_item {
                    if self.block_open || self.skipped_part {
                        return Err(Error::new(
                            "responses: reasoning_summary_part.added with a part still open",
                        ));
                    }
                    let content_index = ev.content_index.unwrap_or(-1);
                    if content_index != self.next_content_index {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_part.added content_index {}, want {}",
                            content_index, self.next_content_index
                        )));
                    }
                    self.next_content_index += 1;
                    self.content_index = content_index;
                    self.skipped_part = true;
                    return Ok(Vec::new());
                }
                if self.block_open || self.skipped_part {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.added with a part still open",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if content_index != self.next_content_index {
                    return Err(Error::new(format!(
                        "responses: reasoning_summary_part.added content_index {}, want {}",
                        content_index, self.next_content_index
                    )));
                }
                self.next_content_index += 1;
                self.content_index = content_index;
                let Some(part) = &ev.part else {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.added without part",
                    ));
                };
                if part.kind != PART_TYPE_OUTPUT_TEXT {
                    self.skipped_part = true;
                    self.losses.push(loss(
                        format!(
                            "output[{}].summary[{}]",
                            self.output_index, content_index
                        ),
                        "type",
                        LossReason::UnsupportedSemantic,
                        format!(
                            "Responses reasoning summary type {:?} is not decoded in the stream profile",
                            part.kind
                        ),
                    ));
                    return Ok(Vec::new());
                }
                self.block_open = true;
                self.block_index = self.next_block_index;
                self.next_block_index += 1;
                self.text_done = false;
                Ok(vec![Event::ContentBlockStart {
                    index: self.block_index,
                    block: Block::Thinking {
                        thinking: String::new(),
                        signature: None,
                        native: Vec::new(),
                    },
                }])
            }
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA)?;
                if self.skipped_item || self.skipped_part {
                    let content_index = ev.content_index.unwrap_or(-1);
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_text.delta content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if !self.block_open || content_index != self.content_index {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.delta does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.delta after text.done",
                    ));
                }
                Ok(vec![Event::ContentBlockDelta {
                    index: self.block_index,
                    delta: Delta::ThinkingDelta {
                        text: ev.delta.clone().unwrap_or_default(),
                    },
                }])
            }
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE)?;
                if self.skipped_item || self.skipped_part {
                    let content_index = ev.content_index.unwrap_or(-1);
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_text.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if !self.block_open || content_index != self.content_index {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.done does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new(
                        "responses: duplicate reasoning_summary_text.done",
                    ));
                }
                self.text_done = true;
                Ok(Vec::new())
            }
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE)?;
                if ev.part.is_none() {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.done without part",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if self.skipped_item || self.skipped_part {
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_part.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    self.skipped_part = false;
                    return Ok(Vec::new());
                }
                if !self.block_open || content_index != self.content_index {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.done does not match the open content part",
                    ));
                }
                self.block_open = false;
                Ok(vec![Event::ContentBlockStop {
                    index: self.block_index,
                }])
            }
            EVENT_TYPE_RESPONSE_CONTENT_PART_DONE => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_CONTENT_PART_DONE)?;
                if self.function_call.is_some() {
                    return Err(Error::new(
                        "responses: response.content_part.done on function_call item",
                    ));
                }
                if ev.part.is_none() {
                    return Err(Error::new(
                        "responses: response.content_part.done without part",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if self.skipped_item || self.skipped_part {
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: content_part.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    self.skipped_part = false;
                    return Ok(Vec::new());
                }
                if !self.block_open || content_index != self.content_index {
                    return Err(Error::new(
                        "responses: content_part.done does not match the open content part",
                    ));
                }
                if !self.text_done {
                    return Err(Error::new(
                        "responses: content_part.done before output_text.done",
                    ));
                }
                self.block_open = false;
                Ok(vec![Event::ContentBlockStop {
                    index: self.block_index,
                }])
            }
            EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE => {
                self.require_started(EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE)?;
                let output_index = ev.output_index.unwrap_or(-1);
                if !self.item_open || output_index != self.output_index {
                    return Err(Error::new(
                        "responses: response.output_item.done does not match the open item",
                    ));
                }
                let Some(item) = &ev.item else {
                    return Err(Error::new(
                        "responses: response.output_item.done does not match the open item",
                    ));
                };
                if item.id != self.item_id || item.kind != self.item_type {
                    return Err(Error::new(
                        "responses: response.output_item.done does not match the open item",
                    ));
                }
                let mut events = Vec::new();
                if self.item_type == ITEM_TYPE_REASONING && !item.encrypted_content.is_empty() {
                    let index = self.next_block_index;
                    self.next_block_index += 1;
                    events.push(Event::ContentBlockStart {
                        index,
                        block: Block::EncryptedContent {
                            data: item.encrypted_content.clone(),
                            native: Vec::new(),
                        },
                    });
                    events.push(Event::ContentBlockStop { index });
                }
                if self.item_type == crate::types::ITEM_TYPE_COMPACTION {
                    if item.encrypted_content.is_empty() {
                        return Err(Error::new(
                            "responses: compaction item encrypted_content is required",
                        ));
                    }
                    let index = self.next_block_index;
                    self.next_block_index += 1;
                    events.push(Event::ContentBlockStart {
                        index,
                        block: Block::CompactionItem {
                            encrypted_content: item.encrypted_content.clone(),
                            id: item.id.clone(),
                            created_by: item.created_by.clone(),
                        },
                    });
                    events.push(Event::ContentBlockStop { index });
                }
                if self.item_type == "web_search_call" {
                    let action = item
                        .action
                        .as_ref()
                        .ok_or_else(|| Error::new("responses: web_search_call missing action"))?;
                    oxa_ir::validate_web_search_extra(&item.extra)
                        .map_err(|error| Error::new(error.to_string()))?;
                    let call_losses = oxa_ir::inspect_web_search_call(
                        &item.id,
                        &item.status,
                        action,
                        &format!("output[{output_index}]"),
                    )
                    .map_err(|error| Error::new(error.to_string()))?;
                    self.losses.extend(call_losses);
                    let index = self.next_block_index;
                    self.next_block_index += 1;
                    events.push(Event::ContentBlockStart {
                        index,
                        block: Block::WebSearchCall {
                            id: item.id.clone(),
                            status: item.status.clone(),
                            action: action.clone(),
                            extra: item.extra.clone(),
                        },
                    });
                    events.push(Event::ContentBlockStop { index });
                }
                if self.skipped_item
                    && self.item_type == ITEM_TYPE_FUNCTION_CALL_OUTPUT
                    && item.call_id != self.skipped_call_id
                {
                    return Err(Error::new(
                        "responses: response.output_item.done does not match the active function_call_output",
                    ));
                }
                if self.block_open || self.skipped_part {
                    return Err(Error::new(
                        "responses: response.output_item.done with a content part still open",
                    ));
                }
                if let Some(ap) = self.apply_patch_call.take() {
                    if item.call_id != ap.call_id {
                        return Err(Error::new(
                            "responses: output_item.done does not match active apply_patch_call",
                        ));
                    }
                    let status = crate::normalize::decode_apply_patch_call_status(
                        &item.status,
                        &format!("output[{output_index}]"),
                        &mut self.losses,
                    )?;
                    let op = crate::normalize::decode_apply_patch_operation(
                        item.operation.as_ref(),
                        &format!("output[{output_index}].operation"),
                        &mut self.losses,
                    )?;
                    let events = if let (Some(status), Some(op)) = (status, op) {
                        let index = self.next_block_index;
                        self.next_block_index += 1;
                        self.tool_use_seen = true;
                        vec![
                            Event::ContentBlockStart {
                                index,
                                block: Block::ApplyPatchToolUse {
                                    id: ap.call_id,
                                    status,
                                    operation: op,
                                    native: Vec::new(),
                                },
                            },
                            Event::ContentBlockStop { index },
                        ]
                    } else {
                        Vec::new()
                    };
                    self.completed_items.push(item.clone());
                    return self.close_stream_item(events);
                }
                if let Some(apr) = self.apply_patch_result.take() {
                    if item.call_id != apr.call_id {
                        return Err(Error::new(
                            "responses: output_item.done does not match active apply_patch_call_output",
                        ));
                    }
                    let status = crate::normalize::decode_apply_patch_result_status(
                        &item.status,
                        &format!("output[{output_index}]"),
                        &mut self.losses,
                    )?;
                    let output = match &item.output {
                        None => None,
                        Some(OutputValue::Text(s)) => Some(s.clone()),
                        Some(_) => return Err(Error::new("responses: output must be a string")),
                    };
                    let events = if let Some(status) = status {
                        let index = self.next_block_index;
                        self.next_block_index += 1;
                        vec![
                            Event::ContentBlockStart {
                                index,
                                block: Block::ApplyPatchToolResult {
                                    tool_use_id: apr.call_id,
                                    status,
                                    output,
                                    native: Vec::new(),
                                },
                            },
                            Event::ContentBlockStop { index },
                        ]
                    } else {
                        Vec::new()
                    };
                    self.completed_items.push(item.clone());
                    return self.close_stream_item(events);
                }
                if let Some(mut fc) = self.function_call.take() {
                    let index = self.next_block_index;
                    self.next_block_index += 1;
                    if fc.custom {
                        let input = item.input.as_ref().ok_or_else(|| {
                            Error::new("responses: custom_tool_call output_item.done missing input")
                        })?;
                        let raw_name = &item.name;
                        let ns = item.namespace.as_deref().unwrap_or("");
                        let full_name =
                            if !ns.is_empty() && !raw_name.starts_with(&format!("{ns}.")) {
                                format!("{ns}.{raw_name}")
                            } else {
                                raw_name.to_string()
                            };
                        let name_matches = raw_name == &fc.name
                            || full_name == fc.name
                            || fc.name.ends_with(&format!(".{raw_name}"));
                        if item.call_id != fc.call_id || !name_matches {
                            return Err(Error::new(
                                "responses: output_item.done does not match active custom_tool_call",
                            ));
                        }
                        if fc
                            .snapshot
                            .as_ref()
                            .is_some_and(|snapshot| snapshot != input)
                        {
                            return Err(Error::new(
                                "responses: custom input.done and item.done snapshots conflict",
                            ));
                        }
                        if fc.fragments.is_empty() {
                            fc.fragments.push(input.clone());
                        } else if fc.fragments.concat() != *input {
                            return Err(Error::new(
                                "responses: custom item.done input does not match input deltas",
                            ));
                        }
                        self.completed_custom_calls.push(CompletedCustomCall {
                            _item_id: item.id.clone(),
                            call_id: fc.call_id.clone(),
                            name: fc.name.clone(),
                            input: input.clone(),
                        });
                        let mut events = vec![Event::ContentBlockStart {
                            index,
                            block: Block::CustomToolUse {
                                id: fc.call_id,
                                name: fc.name,
                                input: input.clone(),
                                native: Vec::new(),
                            },
                        }];
                        for fragment in fc.fragments {
                            events.push(Event::ContentBlockDelta {
                                index,
                                delta: Delta::CustomToolInputDelta { text: fragment },
                            });
                        }
                        events.push(Event::ContentBlockStop { index });
                        self.tool_use_seen = true;
                        return self.close_stream_item(events);
                    }
                    let joined = fc.fragments.concat();
                    let raw_name = &item.name;
                    let ns = item.namespace.as_deref().unwrap_or("");
                    let full_name = if !ns.is_empty() && !raw_name.starts_with(&format!("{ns}.")) {
                        format!("{ns}.{raw_name}")
                    } else {
                        raw_name.to_string()
                    };
                    let name_matches = raw_name == &fc.name
                        || full_name == fc.name
                        || fc.name.ends_with(&format!(".{raw_name}"));
                    if item.call_id != fc.call_id || !name_matches || item.arguments != joined {
                        return Err(Error::new(
                            "responses: response.output_item.done does not match the active function call",
                        ));
                    }
                    let mut events = vec![Event::ContentBlockStart {
                        index,
                        block: Block::ToolUse {
                            id: fc.call_id,
                            name: fc.name,
                            input: joined,
                            native: Vec::new(),
                            signature: None,
                        },
                    }];
                    for fragment in fc.fragments {
                        events.push(Event::ContentBlockDelta {
                            index,
                            delta: Delta::InputJsonDelta {
                                partial_json: fragment,
                            },
                        });
                    }
                    events.push(Event::ContentBlockStop { index });
                    self.tool_use_seen = true;
                    return self.close_stream_item(events);
                }
                self.close_stream_item(events)
            }
            EVENT_TYPE_RESPONSE_COMPLETED
            | EVENT_TYPE_RESPONSE_INCOMPLETE
            | EVENT_TYPE_RESPONSE_FAILED => {
                self.require_started(&ev.kind)?;
                if self.item_open || self.block_open || self.skipped_part {
                    return Err(Error::new(format!(
                        "responses: {} before output lifecycle completed",
                        ev.kind
                    )));
                }
                let Some(response) = &ev.response else {
                    return Err(Error::new(format!(
                        "responses: {} without response",
                        ev.kind
                    )));
                };
                validate_custom_terminal(response, &self.completed_custom_calls)?;
                for it in &response.output {
                    if it.kind == crate::types::ITEM_TYPE_APPLY_PATCH_CALL
                        || it.kind == crate::types::ITEM_TYPE_APPLY_PATCH_CALL_OUTPUT
                    {
                        let prior = self.completed_items.iter().find(|p| p.id == it.id);
                        let Some(prior) = prior else {
                            return Err(Error::new(
                                "responses: terminal apply patch snapshot mismatch",
                            ));
                        };
                        if it.call_id != prior.call_id || it.status != prior.status {
                            return Err(Error::new(
                                "responses: terminal apply patch snapshot mismatch",
                            ));
                        }
                        if it.kind == crate::types::ITEM_TYPE_APPLY_PATCH_CALL {
                            let (op1, op2) = (&it.operation, &prior.operation);
                            let mismatch = match (op1, op2) {
                                (Some(o1), Some(o2)) => {
                                    o1.kind != o2.kind
                                        || o1.path != o2.path
                                        || (o1.kind != "delete_file" && o1.diff != o2.diff)
                                }
                                (None, None) => false,
                                _ => true,
                            };
                            if mismatch {
                                return Err(Error::new(
                                    "responses: terminal apply patch operation mismatch",
                                ));
                            }
                        } else {
                            if it.output != prior.output {
                                return Err(Error::new(
                                    "responses: terminal apply patch output mismatch",
                                ));
                            }
                        }
                    }
                }
                let (stop, status_losses) = decode_status(response, self.tool_use_seen)?;
                self.losses.extend(status_losses);
                self.terminated = true;
                let usage = response
                    .usage
                    .map(|u| Usage {
                        input_tokens: u.input_tokens,
                        output_tokens: u.output_tokens,
                        input_tokens_details: u.input_token_details.map(|details| {
                            InputTokensDetails {
                                cached_tokens: details.cached_tokens,
                            }
                        }),
                        output_tokens_details: u.output_token_details.map(|details| {
                            OutputTokensDetails {
                                reasoning_tokens: details.reasoning_tokens,
                            }
                        }),
                        ..Usage::default()
                    })
                    .unwrap_or_default();
                Ok(vec![
                    Event::MessageDelta {
                        stop_reason: stop,
                        stop_sequence: None,
                        usage,
                    },
                    Event::MessageDone {},
                ])
            }
            _ => {
                // Unknown event types: absorb identity-matching descendants of
                // an active skipped unit (N-S-3); validate identity against the
                // open supported unit otherwise; keep at most one loss.
                let has_identity =
                    ev.output_index.is_some() || ev.item_id.is_some() || ev.content_index.is_some();
                if self.skipped_item || self.skipped_part {
                    if has_identity {
                        self.require_active_item(ev, &ev.kind)?;
                        if self.skipped_part && !self.skipped_item {
                            let content_index = ev.content_index.unwrap_or(-1);
                            if content_index != self.content_index {
                                return Err(Error::new(format!(
                                    "responses: {} content_index {} does not match the skipped part",
                                    ev.kind, content_index
                                )));
                            }
                        }
                        return Ok(Vec::new());
                    }
                } else if has_identity {
                    self.require_active_item(ev, &ev.kind)?;
                    if self.block_open {
                        let content_index = ev.content_index.unwrap_or(-1);
                        if content_index != self.content_index {
                            return Err(Error::new(format!(
                                "responses: {} content_index {} does not match the open content part",
                                ev.kind, content_index
                            )));
                        }
                    } else if ev.content_index.is_some() {
                        return Err(Error::new(format!(
                            "responses: {} has no open content part",
                            ev.kind
                        )));
                    }
                }
                self.losses.push(loss(
                    "type",
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!(
                        "Responses stream event type {:?} is not decoded in the Responses stream profile",
                        ev.kind
                    ),
                ));
                Ok(Vec::new())
            }
        }
    }

    fn close_stream_item(&mut self, events: Vec<Event>) -> Result<Vec<Event>, Error> {
        self.item_open = false;
        self.item_type.clear();
        self.item_id.clear();
        self.skipped_call_id.clear();
        self.skipped_item = false;
        self.function_call = None;
        Ok(events)
    }

    fn require_custom_tool_call(&self, ev: &StreamEvent, event_type: &str) -> Result<(), Error> {
        self.require_active_item(ev, event_type)?;
        if !self.function_call.as_ref().is_some_and(|call| call.custom) {
            return Err(Error::new(format!(
                "responses: {event_type} without an active custom_tool_call item"
            )));
        }
        Ok(())
    }

    fn record_encrypted_content_loss(&mut self, output_index: i64, encrypted_content: &str) {
        if encrypted_content.is_empty() || self.encrypted_content_loss_recorded {
            return;
        }
        self.losses.push(loss(
            format!("output[{output_index}].encrypted_content"),
            "encrypted_content",
            LossReason::UnmappedField,
            "Responses reasoning encrypted_content has no IR equivalent",
        ));
        self.encrypted_content_loss_recorded = true;
    }

    fn require_started(&self, event_type: &str) -> Result<(), Error> {
        if !self.started {
            return Err(Error::new(format!(
                "responses: {event_type} before response.created"
            )));
        }
        Ok(())
    }

    fn require_active_item(&self, ev: &StreamEvent, event_type: &str) -> Result<(), Error> {
        self.require_started(event_type)?;
        let output_index = ev.output_index.unwrap_or(-1);
        let item_id = ev.item_id.as_deref().unwrap_or("");
        if !self.item_open || output_index != self.output_index || item_id != self.item_id {
            return Err(Error::new(format!(
                "responses: {event_type} does not match the open output item"
            )));
        }
        Ok(())
    }

    fn require_function_call(&self, ev: &StreamEvent, event_type: &str) -> Result<(), Error> {
        self.require_active_item(ev, event_type)?;
        if self.function_call.is_none() {
            return Err(Error::new(format!(
                "responses: {event_type} without an active function_call item"
            )));
        }
        Ok(())
    }

    /// Confirms that the stream completed with a terminal response event.
    pub fn flush(&mut self) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("responses: stream flushed twice"));
        }
        if !self.terminated {
            return Err(Error::new(
                "responses: stream ended without a terminal response event",
            ));
        }
        self.flushed = true;
        Ok(Vec::new())
    }

    /// Returns the accumulated losses across the stream.
    pub fn losses(&self) -> &[Loss] {
        &self.losses
    }
}

fn validate_custom_terminal(
    response: &crate::types::Response,
    expected: &[CompletedCustomCall],
) -> Result<(), Error> {
    let got: Vec<_> = response
        .output
        .iter()
        .filter(|item| item.kind == ITEM_TYPE_CUSTOM_TOOL_CALL)
        .collect();
    if got.len() != expected.len() {
        return Err(Error::new(
            "responses: terminal output custom_tool_call snapshot count does not match completed items",
        ));
    }
    for (item, saved) in got.iter().zip(expected.iter()) {
        let input = item.input.as_ref().ok_or_else(|| {
            Error::new("responses: terminal custom_tool_call snapshot is missing input")
        })?;
        if item.call_id != saved.call_id || item.name != saved.name || *input != saved.input {
            return Err(Error::new(
                "responses: terminal custom_tool_call snapshot does not match by call_id, name, and input",
            ));
        }
    }
    Ok(())
}

fn unsupported_item_loss(output_index: i64, item_type: &str) -> Loss {
    let detail = if item_type == ITEM_TYPE_FUNCTION_CALL_OUTPUT {
        "N-S-10: Responses function_call_output has no supported IR block mapping; response.output_item.done completes and is absorbed for this item-only lifecycle vector".to_string()
    } else {
        format!("Responses streaming output item type {item_type:?} is not decoded")
    };
    loss(
        format!("output[{output_index}]"),
        "type",
        LossReason::UnsupportedSemantic,
        detail,
    )
}
