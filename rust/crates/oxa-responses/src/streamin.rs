//! OpenAI Responses streaming decoder: converts Responses streaming events into IR events (face → IR).

use std::collections::{BTreeMap, BTreeSet};

use oxa_ir::{Block, Delta, Event, Loss, LossReason, StopReason, Terminal};

use crate::config::Config;
use crate::decode::{decode_status, derive_terminal};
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
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE, EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE, ITEM_TYPE_CUSTOM_TOOL_CALL, ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_FUNCTION_CALL_OUTPUT, ITEM_TYPE_MESSAGE, ITEM_TYPE_REASONING, OutputItem,
    OutputValue, PART_TYPE_OUTPUT_TEXT, PART_TYPE_REASONING_TEXT, PART_TYPE_SUMMARY_TEXT,
    ROLE_ASSISTANT, StreamEvent,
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
    item_id: String,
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

/// Key of a skipped part inside one output item: the part member ("content"
/// or "summary") and its member-local index (spec/20 N-S-3).
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
struct SkippedPartKey {
    member: &'static str,
    index: i64,
}

#[derive(Clone, Default)]
struct ReasoningPartState {
    text: String,
}

type PendingSkippedPart = (i64, SkippedPartKey, String);

struct ReasoningSnapshotResult {
    losses: Vec<Loss>,
    pending: Vec<PendingSkippedPart>,
}

struct TerminalSnapshotLookup {
    identities: BTreeMap<(String, String), Vec<i64>>,
    snapshot_counts: BTreeMap<(String, String), usize>,
}

#[derive(Clone, Default)]
struct MessagePhaseState {
    phase: String,
    set: bool,
    unknown_reported: bool,
    late_reported: bool,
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
    next_summary_index: i64,
    reasoning_parts_seen: bool,
    /// "content" or "summary" while a content part is open.
    active_member: String,
    item_phase: String,
    item_phases: BTreeMap<i64, MessagePhaseState>,
    function_call: Option<StreamFunctionCall>,
    apply_patch_call: Option<StreamApplyPatchCall>,
    apply_patch_result: Option<StreamApplyPatchResult>,
    completed_custom_calls: Vec<CompletedCustomCall>,
    completed_items: Vec<crate::types::OutputItem>,
    tool_use_seen: bool,
    encrypted_content_loss_recorded: bool,
    block_open: bool,
    skipped_part: bool,
    /// "content" or "summary" while a skipped part is open, so only the
    /// matching done event can close it (spec/20 N-S-3).
    open_skipped_member: String,
    /// Streamed item identities let a terminal snapshot be matched by id and
    /// type rather than array position. Skipped items and parts are keyed by
    /// output index; a skipped part also remembers its native type so a
    /// reused snapshot position is not absorbed (spec/20 N-S-3).
    item_identities: BTreeMap<i64, (String, String)>,
    skipped_items: BTreeSet<i64>,
    skipped_parts: BTreeMap<i64, BTreeMap<SkippedPartKey, String>>,
    /// Delivered recognized reasoning parts and their accumulated text, keyed
    /// by output index and member-local part index (spec/20 N-S-11).
    reasoning_parts: BTreeMap<i64, BTreeMap<SkippedPartKey, ReasoningPartState>>,
    block_index: i64,
    content_index: i64,
    text_done: bool,
    terminal_facts: bool,
    terminal: Option<Terminal>,
    refusal_seen: bool,
}

/// Reads the native type of a snapshot part at index.
fn snapshot_part_type<'a>(item: &'a OutputItem, member: &str, index: i64) -> Option<&'a str> {
    if index < 0 {
        return None;
    }
    let parts = match member {
        "content" => &item.content,
        "summary" => &item.summary,
        _ => return None,
    };
    parts.get(index as usize).map(|part| part.kind.as_str())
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
        let absorbed = self.absorbed_event_paths(&event);
        let native_losses = self.losses.split_off(before);
        self.losses.extend(crate::audit::audit_losses(
            raw,
            "event",
            native_losses,
            &absorbed,
        )?);
        Ok(events)
    }

    /// Source members of already-dropped units that this event carries, so the
    /// raw audit does not report their unmodeled members again (spec/20
    /// N-S-3). Absorption is scoped to the unit's own payload and verified
    /// against the snapshot identity and part type: a reused position, a later
    /// supported part, or an event-level extension still reports its losses.
    fn absorbed_event_paths(&self, ev: &StreamEvent) -> Vec<String> {
        let output_index = ev.output_index.unwrap_or(-1);
        let mut paths = Vec::new();
        match ev.kind.as_str() {
            EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED | EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE => {
                if self.skipped_items.contains(&output_index) {
                    paths.push("item".to_string());
                    return paths;
                }
                if let (Some(item), Some(parts)) = (&ev.item, self.skipped_parts.get(&output_index))
                {
                    for (key, part_type) in parts {
                        if snapshot_part_type(item, key.member, key.index)
                            == Some(part_type.as_str())
                        {
                            paths.push(format!("item.{}[{}]", key.member, key.index));
                        }
                    }
                }
            }
            EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED
            | EVENT_TYPE_RESPONSE_CONTENT_PART_DONE
            | EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED
            | EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE => {
                if self.skipped_items.contains(&output_index) {
                    paths.push("part".to_string());
                    return paths;
                }
                let content_index = ev.content_index.unwrap_or(-1);
                let member = if ev.kind.starts_with("response.reasoning_summary_part.") {
                    "summary"
                } else {
                    "content"
                };
                let record = self.skipped_parts.get(&output_index).and_then(|parts| {
                    parts.get(&SkippedPartKey {
                        member,
                        index: content_index,
                    })
                });
                if record.is_some_and(|part_type| {
                    ev.part.as_ref().is_some_and(|part| part.kind == *part_type)
                }) {
                    paths.push("part".to_string());
                }
            }
            EVENT_TYPE_RESPONSE_COMPLETED
            | EVENT_TYPE_RESPONSE_INCOMPLETE
            | EVENT_TYPE_RESPONSE_FAILED => {
                if self.skipped_items.is_empty() && self.skipped_parts.is_empty() {
                    return paths;
                }
                let Some(response) = &ev.response else {
                    return paths;
                };
                let TerminalSnapshotLookup {
                    identities,
                    snapshot_counts,
                } = self.terminal_snapshot_lookup(response);
                for (position, item) in response.output.iter().enumerate() {
                    let position = position as i64;
                    let Some(streamed) =
                        Self::streamed_output_index(&identities, &snapshot_counts, item)
                    else {
                        continue;
                    };
                    if self.skipped_items.contains(&streamed) {
                        paths.push(format!("response.output[{position}]"));
                        continue;
                    }
                    if let Some(parts) = self.skipped_parts.get(&streamed) {
                        for (key, part_type) in parts {
                            if snapshot_part_type(item, key.member, key.index)
                                == Some(part_type.as_str())
                            {
                                paths.push(format!(
                                    "response.output[{position}].{}[{}]",
                                    key.member, key.index
                                ));
                            }
                        }
                    }
                }
            }
            _ => {}
        }
        paths
    }

    /// Groups the streamed output indexes by native identity so a terminal
    /// snapshot entry is absorbed only when that identity is unique.
    fn streamed_identities(&self) -> BTreeMap<(String, String), Vec<i64>> {
        let mut identities: BTreeMap<(String, String), Vec<i64>> = BTreeMap::new();
        for index in 0..self.next_output_index {
            if let Some((id, kind)) = self.item_identities.get(&index) {
                if id.is_empty() {
                    continue;
                }
                identities
                    .entry((id.clone(), kind.clone()))
                    .or_default()
                    .push(index);
            }
        }
        identities
    }

    /// Matches a terminal snapshot entry to the output index the stream
    /// assigned to that item. A missing or duplicated identity is ambiguous
    /// and is not absorbed; the snapshot member is audited normally.
    fn streamed_output_index(
        identities: &BTreeMap<(String, String), Vec<i64>>,
        snapshot_counts: &BTreeMap<(String, String), usize>,
        item: &OutputItem,
    ) -> Option<i64> {
        if item.id.is_empty() {
            return None;
        }
        let key = (item.id.clone(), item.kind.clone());
        let matches = identities.get(&key)?;
        if matches.len() != 1 || snapshot_counts.get(&key).copied() != Some(1) {
            return None;
        }
        Some(matches[0])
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
            next_summary_index: 0,
            reasoning_parts_seen: false,
            active_member: String::new(),
            item_phase: String::new(),
            item_phases: BTreeMap::new(),
            function_call: None,
            apply_patch_call: None,
            apply_patch_result: None,
            completed_custom_calls: Vec::new(),
            completed_items: Vec::new(),
            tool_use_seen: false,
            encrypted_content_loss_recorded: false,
            block_open: false,
            skipped_part: false,
            open_skipped_member: String::new(),
            item_identities: BTreeMap::new(),
            skipped_items: BTreeSet::new(),
            skipped_parts: BTreeMap::new(),
            reasoning_parts: BTreeMap::new(),
            block_index: 0,
            content_index: 0,
            text_done: false,
            terminal_facts: false,
            terminal: None,
            refusal_seen: false,
        }
    }

    /// Creates a decoder that attaches the non-document terminal companion to
    /// the final `MessageDelta` (spec/11 N-R-11 extension).
    pub fn with_terminal_facts(config: &Config) -> Self {
        let mut decoder = Self::new(config);
        decoder.terminal_facts = true;
        decoder
    }

    /// The companion of the final terminal delta, when enabled.
    pub fn terminal(&self) -> Option<&Terminal> {
        self.terminal.as_ref()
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
                || ev.kind.starts_with("response.reasoning_text.")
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
                self.item_identities
                    .insert(output_index, (item.id.clone(), item.kind.clone()));
                self.skipped_call_id.clear();
                self.next_content_index = 0;
                self.next_summary_index = 0;
                self.reasoning_parts_seen = false;
                self.active_member.clear();
                self.item_phase.clear();
                self.function_call = None;
                self.encrypted_content_loss_recorded = false;

                if item.kind == ITEM_TYPE_MESSAGE && item.role == ROLE_ASSISTANT {
                    let mut state = MessagePhaseState::default();
                    if let Some(phase) = item.phase.as_deref() {
                        let mut phase_losses = Vec::new();
                        let decoded = crate::standard_fields::decode_message_phase(
                            Some(phase),
                            &format!("output[{output_index}]"),
                            &mut phase_losses,
                        );
                        state.unknown_reported = !phase_losses.is_empty();
                        self.losses.extend(phase_losses);
                        self.item_phase = decoded.clone();
                        state.phase = decoded;
                        state.set = !state.phase.is_empty();
                    }
                    self.set_phase_state(output_index, state);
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
                // The skipped item is carried as the event's `item` member;
                // its snapshot stays absorbed for the whole lifecycle
                // (spec/20 N-S-3).
                self.skipped_items.insert(output_index);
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
                self.active_member = "content".to_string();
                let Some(part) = &ev.part else {
                    return Err(Error::new(
                        "responses: response.content_part.added without part",
                    ));
                };
                if self.skipped_item {
                    self.skipped_part = true;
                    self.open_skipped_member = "content".to_string();
                    if self.item_type == ITEM_TYPE_REASONING {
                        self.reasoning_parts_seen = true;
                    }
                    return Ok(Vec::new());
                }
                let output_index = ev.output_index.unwrap_or(-1);
                if self.item_type == ITEM_TYPE_REASONING {
                    self.reasoning_parts_seen = true;
                    if part.kind != PART_TYPE_REASONING_TEXT {
                        self.record_skipped_part(
                            output_index,
                            content_index,
                            "content",
                            &part.kind,
                        );
                        self.losses.push(loss(
                            format!("output[{output_index}].content[{content_index}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            format!(
                                "Responses reasoning content type {:?} is not decoded in the Responses stream profile",
                                part.kind
                            ),
                        ));
                        return Ok(Vec::new());
                    }
                    self.block_open = true;
                    self.block_index = self.next_block_index;
                    self.next_block_index += 1;
                    self.text_done = false;
                    self.record_reasoning_part(output_index, content_index, "content", &part.text);
                    return Ok(vec![Event::ContentBlockStart {
                        index: self.block_index,
                        block: Block::Thinking {
                            thinking: part.text.clone(),
                            signature: None,
                            native: Vec::new(),
                            kind: Some(oxa_ir::THINKING_KIND_REASONING_TEXT.to_string()),
                        },
                    }]);
                }
                if part.kind != PART_TYPE_OUTPUT_TEXT {
                    if self.terminal_facts && part.kind == "refusal" {
                        self.refusal_seen = true;
                    }
                    self.record_skipped_part(output_index, content_index, "content", &part.kind);
                    self.losses.push(loss(
                        format!("output[{output_index}].content[{content_index}]"),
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
                        phase: crate::standard_fields::phase_ptr(&self.item_phase),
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
                    if self.open_skipped_member != "content" || content_index != self.content_index
                    {
                        return Err(Error::new(format!(
                            "responses: output_text.delta content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                if self.item_type == ITEM_TYPE_REASONING {
                    return Err(Error::new(
                        "responses: response.output_text.delta on reasoning item",
                    ));
                }
                if !self.block_open
                    || self.active_member != "content"
                    || content_index != self.content_index
                {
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
                    if self.open_skipped_member != "content" || content_index != self.content_index
                    {
                        return Err(Error::new(format!(
                            "responses: output_text.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                if self.item_type == ITEM_TYPE_REASONING {
                    return Err(Error::new(
                        "responses: response.output_text.done on reasoning item",
                    ));
                }
                if !self.block_open
                    || self.active_member != "content"
                    || content_index != self.content_index
                {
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
                if self.item_type != ITEM_TYPE_REASONING {
                    return Err(Error::new(
                        "responses: response.reasoning_summary_part.added on non-reasoning item",
                    ));
                }
                if self.block_open || self.skipped_part {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.added with a part still open",
                    ));
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if content_index != self.next_summary_index {
                    return Err(Error::new(format!(
                        "responses: reasoning_summary_part.added content_index {}, want {}",
                        content_index, self.next_summary_index
                    )));
                }
                let Some(part) = &ev.part else {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.added without part",
                    ));
                };
                self.next_summary_index += 1;
                self.content_index = content_index;
                self.active_member = "summary".to_string();
                self.reasoning_parts_seen = true;
                if self.skipped_item {
                    self.skipped_part = true;
                    self.open_skipped_member = "summary".to_string();
                    return Ok(Vec::new());
                }
                if part.kind != PART_TYPE_OUTPUT_TEXT && part.kind != "summary_text" {
                    self.record_skipped_part(
                        self.output_index,
                        content_index,
                        "summary",
                        &part.kind,
                    );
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
                self.record_reasoning_part(self.output_index, content_index, "summary", &part.text);
                Ok(vec![Event::ContentBlockStart {
                    index: self.block_index,
                    block: Block::Thinking {
                        thinking: part.text.clone(),
                        signature: None,
                        native: Vec::new(),
                        kind: None,
                    },
                }])
            }
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA)?;
                if self.skipped_item || self.skipped_part {
                    let content_index = ev.content_index.unwrap_or(-1);
                    if self.open_skipped_member != "summary" || content_index != self.content_index
                    {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_text.delta content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if !self.block_open
                    || self.active_member != "summary"
                    || content_index != self.content_index
                {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.delta does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.delta after text.done",
                    ));
                }
                self.append_reasoning_part_text(
                    self.output_index,
                    content_index,
                    "summary",
                    ev.delta.as_deref().unwrap_or(""),
                );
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
                    if self.open_skipped_member != "summary" || content_index != self.content_index
                    {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_text.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if !self.block_open
                    || self.active_member != "summary"
                    || content_index != self.content_index
                {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.done does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new(
                        "responses: duplicate reasoning_summary_text.done",
                    ));
                }
                let mismatch = self
                    .reasoning_part_text(self.output_index, content_index, "summary")
                    .is_some_and(|text| ev.text.as_deref().unwrap_or("") != text);
                if mismatch {
                    return Err(Error::new(
                        "responses: reasoning_summary_text.done text does not match the streamed reasoning summary",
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
                if self.skipped_part {
                    if self.open_skipped_member != "summary" {
                        return Err(Error::new(
                            "responses: reasoning_summary_part.done does not match the open content part",
                        ));
                    }
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: reasoning_summary_part.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    self.skipped_part = false;
                    self.open_skipped_member.clear();
                    return Ok(Vec::new());
                }
                if !self.block_open
                    || self.active_member != "summary"
                    || content_index != self.content_index
                {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.done does not match the open content part",
                    ));
                }
                let mismatch = self
                    .reasoning_part_text(self.output_index, content_index, "summary")
                    .is_some_and(|text| {
                        ev.part
                            .as_ref()
                            .is_some_and(|part| part.text.as_str() != text)
                    });
                if mismatch {
                    return Err(Error::new(
                        "responses: reasoning_summary_part.done part text does not match the streamed reasoning summary",
                    ));
                }
                self.block_open = false;
                Ok(vec![Event::ContentBlockStop {
                    index: self.block_index,
                }])
            }
            EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA)?;
                if self.item_type != ITEM_TYPE_REASONING {
                    return Err(Error::new(
                        "responses: response.reasoning_text.delta on non-reasoning item",
                    ));
                }
                if self.skipped_item || self.skipped_part {
                    let content_index = ev.content_index.unwrap_or(-1);
                    if self.open_skipped_member != "content" || content_index != self.content_index
                    {
                        return Err(Error::new(format!(
                            "responses: reasoning_text.delta content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if !self.block_open
                    || self.active_member != "content"
                    || content_index != self.content_index
                {
                    return Err(Error::new(
                        "responses: reasoning_text.delta does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new(
                        "responses: reasoning_text.delta after reasoning_text.done",
                    ));
                }
                self.append_reasoning_part_text(
                    self.output_index,
                    content_index,
                    "content",
                    ev.delta.as_deref().unwrap_or(""),
                );
                Ok(vec![Event::ContentBlockDelta {
                    index: self.block_index,
                    delta: Delta::ThinkingDelta {
                        text: ev.delta.clone().unwrap_or_default(),
                    },
                }])
            }
            EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE => {
                self.require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE)?;
                if self.item_type != ITEM_TYPE_REASONING {
                    return Err(Error::new(
                        "responses: response.reasoning_text.done on non-reasoning item",
                    ));
                }
                if self.skipped_item || self.skipped_part {
                    let content_index = ev.content_index.unwrap_or(-1);
                    if self.open_skipped_member != "content" || content_index != self.content_index
                    {
                        return Err(Error::new(format!(
                            "responses: reasoning_text.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    return Ok(Vec::new());
                }
                let content_index = ev.content_index.unwrap_or(-1);
                if !self.block_open
                    || self.active_member != "content"
                    || content_index != self.content_index
                {
                    return Err(Error::new(
                        "responses: reasoning_text.done does not match the open content part",
                    ));
                }
                if self.text_done {
                    return Err(Error::new("responses: duplicate reasoning_text.done"));
                }
                let mismatch = self
                    .reasoning_part_text(self.output_index, content_index, "content")
                    .is_some_and(|text| ev.text.as_deref().unwrap_or("") != text);
                if mismatch {
                    return Err(Error::new(
                        "responses: reasoning_text.done text does not match the streamed reasoning content",
                    ));
                }
                self.text_done = true;
                Ok(Vec::new())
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
                if self.skipped_part {
                    if self.open_skipped_member != "content" {
                        return Err(Error::new(
                            "responses: content_part.done does not match the open content part",
                        ));
                    }
                    if content_index != self.content_index {
                        return Err(Error::new(format!(
                            "responses: content_part.done content_index {} does not match the skipped part",
                            content_index
                        )));
                    }
                    self.skipped_part = false;
                    self.open_skipped_member.clear();
                    return Ok(Vec::new());
                }
                if !self.block_open
                    || self.active_member != "content"
                    || content_index != self.content_index
                {
                    return Err(Error::new(
                        "responses: content_part.done does not match the open content part",
                    ));
                }
                if !self.text_done {
                    if self.item_type == ITEM_TYPE_REASONING {
                        return Err(Error::new(
                            "responses: content_part.done before reasoning_text.done",
                        ));
                    }
                    return Err(Error::new(
                        "responses: content_part.done before output_text.done",
                    ));
                }
                if self.item_type == ITEM_TYPE_REASONING {
                    let mismatch = self
                        .reasoning_part_text(self.output_index, content_index, "content")
                        .is_some_and(|text| {
                            ev.part
                                .as_ref()
                                .is_some_and(|part| part.text.as_str() != text)
                        });
                    if mismatch {
                        return Err(Error::new(
                            "responses: content_part.done part text does not match the streamed reasoning content",
                        ));
                    }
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
                if self.item_type == ITEM_TYPE_REASONING {
                    let snapshot = self.inspect_reasoning_snapshot(
                        item,
                        output_index,
                        &format!("output[{output_index}]"),
                        "output item snapshot",
                    )?;
                    self.losses.extend(snapshot.losses);
                    for (pending_output, key, part_type) in snapshot.pending {
                        self.add_skipped_part_record(pending_output, key, &part_type);
                    }
                    if !item.summary.is_empty() || !item.content.is_empty() {
                        self.reasoning_parts_seen = true;
                    }
                    if item.encrypted_content.is_empty() && !self.reasoning_parts_seen {
                        // No summary part and no ciphertext: the same loss as
                        // the non-streaming response (spec/11 N-R-13, spec/20
                        // N-S-11).
                        self.losses.push(loss(
                            format!("output[{output_index}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "Responses reasoning output item with empty summary carries no convertible content",
                        ));
                    } else if !item.encrypted_content.is_empty() {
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
                if self.item_type == ITEM_TYPE_MESSAGE {
                    let mut state = self.phase_state(output_index);
                    if let Some(phase_value) = item.phase.as_deref() {
                        let mut phase_losses = Vec::new();
                        let phase = crate::standard_fields::decode_message_phase(
                            Some(phase_value),
                            &format!("output[{output_index}]"),
                            &mut phase_losses,
                        );
                        if !phase_losses.is_empty() && !state.unknown_reported {
                            self.losses.extend(phase_losses);
                            state.unknown_reported = true;
                        }
                        if !phase.is_empty() {
                            if state.set {
                                if state.phase != phase {
                                    return Err(Error::new(format!(
                                        "responses: response.output_item.done message phase {:?} does not match {:?}",
                                        phase, state.phase
                                    )));
                                }
                            } else {
                                if !state.late_reported {
                                    self.losses.push(loss(
                                        format!("output[{output_index}].phase"),
                                        "phase",
                                        LossReason::UnsupportedSemantic,
                                        "Responses message phase arrived after content blocks were emitted",
                                    ));
                                    state.late_reported = true;
                                }
                                state.phase = phase.clone();
                                state.set = true;
                                self.item_phase = phase;
                            }
                        }
                    } else if state.set {
                        return Err(Error::new(format!(
                            "responses: response.output_item.done message phase is absent but output_item.added had {:?}",
                            state.phase
                        )));
                    }
                    self.set_phase_state(output_index, state);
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
                            item_id: item.id.clone(),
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
                if self.terminal_facts && !response.status.is_empty() {
                    let expected = match ev.kind.as_str() {
                        EVENT_TYPE_RESPONSE_COMPLETED => Some("completed"),
                        EVENT_TYPE_RESPONSE_INCOMPLETE => Some("incomplete"),
                        EVENT_TYPE_RESPONSE_FAILED => Some("failed"),
                        _ => None,
                    };
                    if let Some(expected) = expected
                        && response.status != expected
                    {
                        return Err(Error::new(format!(
                            "responses: {} with status {:?}",
                            ev.kind, response.status
                        )));
                    }
                }
                let mut snapshot_refusal = false;
                if self.terminal_facts {
                    for item in &response.output {
                        if item.kind == ITEM_TYPE_MESSAGE
                            && item.content.iter().any(|part| part.kind == "refusal")
                        {
                            snapshot_refusal = true;
                        }
                    }
                }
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
                let phase_losses = self.terminal_message_phase_losses(response)?;
                let reasoning_snapshot = self.terminal_reasoning_part_losses(response)?;
                let (mut stop, status_losses) =
                    decode_status(response, self.tool_use_seen, "response.")?;
                if self.terminal_facts
                    && (self.refusal_seen || snapshot_refusal)
                    && response.error.is_none()
                {
                    stop = StopReason::Refusal;
                }
                let terminal = if self.terminal_facts {
                    derive_terminal(response, stop)
                } else {
                    None
                };
                // The terminal state and its losses commit only after usage
                // validates, so a rejected terminal event can be retried.
                let usage = crate::standard_fields::decode_usage(response.usage.as_ref())?;
                self.losses.extend(phase_losses);
                self.losses.extend(reasoning_snapshot.losses);
                for (pending_output, key, part_type) in reasoning_snapshot.pending {
                    self.add_skipped_part_record(pending_output, key, &part_type);
                }
                self.losses.extend(status_losses);
                self.refusal_seen |= snapshot_refusal;
                self.terminal = terminal;
                self.terminated = true;
                Ok(vec![
                    Event::MessageDelta {
                        stop_reason: stop,
                        stop_sequence: None,
                        usage,
                        resumption: None,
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
        self.next_content_index = 0;
        self.next_summary_index = 0;
        self.reasoning_parts_seen = false;
        self.active_member.clear();
        self.item_phase.clear();
        self.function_call = None;
        Ok(events)
    }

    fn phase_state(&self, output_index: i64) -> MessagePhaseState {
        self.item_phases
            .get(&output_index)
            .cloned()
            .unwrap_or_default()
    }

    fn set_phase_state(&mut self, output_index: i64, state: MessagePhaseState) {
        self.item_phases.insert(output_index, state);
    }

    fn record_skipped_part(
        &mut self,
        output_index: i64,
        content_index: i64,
        member: &'static str,
        part_type: &str,
    ) {
        self.skipped_part = true;
        self.open_skipped_member = member.to_string();
        self.add_skipped_part_record(
            output_index,
            SkippedPartKey {
                member,
                index: content_index,
            },
            part_type,
        );
    }

    fn add_skipped_part_record(&mut self, output_index: i64, key: SkippedPartKey, part_type: &str) {
        self.skipped_parts
            .entry(output_index)
            .or_default()
            .insert(key, part_type.to_string());
    }

    fn reasoning_part_type_recognized(member: &str, part_type: &str) -> bool {
        match member {
            "summary" => part_type == PART_TYPE_OUTPUT_TEXT || part_type == PART_TYPE_SUMMARY_TEXT,
            "content" => part_type == PART_TYPE_REASONING_TEXT,
            _ => false,
        }
    }

    fn record_reasoning_part(
        &mut self,
        output_index: i64,
        content_index: i64,
        member: &'static str,
        text: &str,
    ) {
        self.reasoning_parts
            .entry(output_index)
            .or_default()
            .insert(
                SkippedPartKey {
                    member,
                    index: content_index,
                },
                ReasoningPartState {
                    text: text.to_string(),
                },
            );
    }

    fn append_reasoning_part_text(
        &mut self,
        output_index: i64,
        content_index: i64,
        member: &'static str,
        delta: &str,
    ) {
        if let Some(state) = self
            .reasoning_parts
            .get_mut(&output_index)
            .and_then(|parts| {
                parts.get_mut(&SkippedPartKey {
                    member,
                    index: content_index,
                })
            })
        {
            state.text.push_str(delta);
        }
    }

    fn reasoning_part_text(
        &self,
        output_index: i64,
        content_index: i64,
        member: &'static str,
    ) -> Option<&str> {
        self.reasoning_parts
            .get(&output_index)?
            .get(&SkippedPartKey {
                member,
                index: content_index,
            })
            .map(|state| state.text.as_str())
    }

    fn inspect_reasoning_snapshot(
        &self,
        item: &OutputItem,
        output_index: i64,
        prefix: &str,
        snapshot_label: &str,
    ) -> Result<ReasoningSnapshotResult, Error> {
        let mut losses = Vec::new();
        let mut pending = Vec::new();
        for member in ["summary", "content"] {
            let parts = if member == "summary" {
                &item.summary
            } else {
                &item.content
            };
            for (index, part) in parts.iter().enumerate() {
                let key = SkippedPartKey {
                    member,
                    index: index as i64,
                };
                if self
                    .skipped_parts
                    .get(&output_index)
                    .is_some_and(|skipped| skipped.contains_key(&key))
                {
                    continue;
                }
                if let Some(state) = self
                    .reasoning_parts
                    .get(&output_index)
                    .and_then(|parts| parts.get(&key))
                {
                    if !Self::reasoning_part_type_recognized(member, &part.kind)
                        || part.text.as_str() != state.text.as_str()
                    {
                        return Err(Error::new(format!(
                            "responses: {prefix}.{member}[{index}] does not match the streamed reasoning {member}"
                        )));
                    }
                    continue;
                }
                losses.push(loss(
                    format!("{prefix}.{member}[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!(
                        "Responses reasoning {member} part appears only in the {snapshot_label} and is not decoded from the stream"
                    ),
                ));
                pending.push((output_index, key, part.kind.clone()));
            }
        }
        Ok(ReasoningSnapshotResult { losses, pending })
    }

    fn terminal_reasoning_part_losses(
        &self,
        response: &crate::types::Response,
    ) -> Result<ReasoningSnapshotResult, Error> {
        if response.output.is_empty() {
            return Ok(ReasoningSnapshotResult {
                losses: Vec::new(),
                pending: Vec::new(),
            });
        }
        let TerminalSnapshotLookup {
            identities,
            snapshot_counts,
        } = self.terminal_snapshot_lookup(response);
        let mut losses = Vec::new();
        let mut pending = Vec::new();
        for (position, item) in response.output.iter().enumerate() {
            if item.kind != ITEM_TYPE_REASONING {
                continue;
            }
            let Some(streamed) = Self::streamed_output_index(&identities, &snapshot_counts, item)
            else {
                continue;
            };
            let snapshot = self.inspect_reasoning_snapshot(
                item,
                streamed,
                &format!("response.output[{position}]"),
                "terminal response snapshot",
            )?;
            losses.extend(snapshot.losses);
            pending.extend(snapshot.pending);
        }
        Ok(ReasoningSnapshotResult { losses, pending })
    }

    fn terminal_snapshot_lookup(
        &self,
        response: &crate::types::Response,
    ) -> TerminalSnapshotLookup {
        let identities = self.streamed_identities();
        let mut snapshot_counts: BTreeMap<(String, String), usize> = BTreeMap::new();
        for item in &response.output {
            if item.id.is_empty() {
                continue;
            }
            *snapshot_counts
                .entry((item.id.clone(), item.kind.clone()))
                .or_default() += 1;
        }
        TerminalSnapshotLookup {
            identities,
            snapshot_counts,
        }
    }

    fn terminal_message_phase_losses(
        &self,
        response: &crate::types::Response,
    ) -> Result<Vec<Loss>, Error> {
        if response.output.is_empty() {
            return Ok(Vec::new());
        }
        let TerminalSnapshotLookup {
            identities,
            snapshot_counts,
        } = self.terminal_snapshot_lookup(response);
        let mut losses = Vec::new();
        for (position, item) in response.output.iter().enumerate() {
            if item.kind != ITEM_TYPE_MESSAGE {
                continue;
            }
            let matched = Self::streamed_output_index(&identities, &snapshot_counts, item);
            let state = matched
                .map(|index| self.phase_state(index))
                .unwrap_or_default();
            let Some(phase_value) = item.phase.as_deref() else {
                if matched.is_some() && state.set {
                    return Err(Error::new(format!(
                        "responses: terminal message phase is absent but streamed item had {:?}",
                        state.phase
                    )));
                }
                continue;
            };
            let mut phase_losses = Vec::new();
            let phase = crate::standard_fields::decode_message_phase(
                Some(phase_value),
                &format!("response.output[{position}]"),
                &mut phase_losses,
            );
            if !phase_losses.is_empty() && (matched.is_none() || !state.unknown_reported) {
                losses.extend(phase_losses);
            }
            if phase.is_empty() || matched.is_none() {
                continue;
            }
            if state.set {
                if state.phase != phase {
                    return Err(Error::new(format!(
                        "responses: terminal message phase {:?} does not match {:?}",
                        phase, state.phase
                    )));
                }
                continue;
            }
            if !state.late_reported {
                losses.push(loss(
                    format!("response.output[{position}].phase"),
                    "phase",
                    LossReason::UnsupportedSemantic,
                    "Responses message phase arrived after content blocks were emitted",
                ));
            }
        }
        Ok(losses)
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
    for item in response
        .output
        .iter()
        .filter(|item| item.kind == ITEM_TYPE_CUSTOM_TOOL_CALL)
    {
        // A terminal snapshot may repeat only some streamed items, in any
        // order (spec/20). Each repeated entry is matched by its native id,
        // falling back to a unique call_id when the id is absent.
        let mut matches = expected.iter().filter(|saved| {
            if item.id.is_empty() {
                saved.call_id == item.call_id
            } else {
                saved.item_id == item.id
            }
        });
        let Some(saved) = matches.next() else {
            return Err(Error::new(
                "responses: terminal custom_tool_call snapshot does not match a completed item",
            ));
        };
        if matches.next().is_some() {
            return Err(Error::new(
                "responses: terminal custom_tool_call snapshot identity is ambiguous",
            ));
        }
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
