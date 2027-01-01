//! Chat Completions streaming decoder: converts chunks into IR events (face → IR).

use std::collections::{BTreeMap, HashSet};
use std::sync::{Mutex, OnceLock};

use oxa_ir::{Block, Delta, Event, Loss, LossReason, StopReason, Usage};

use crate::audit::ToolPayload;
use crate::config::Config;
use crate::decode::{decode_finish_reason, decode_usage};
use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    Chunk, INVALID_STREAM_TOOL_TYPE, TOOL_TYPE_CUSTOM, TOOL_TYPE_FUNCTION, ToolCallDelta,
};

#[derive(Default, Clone)]
struct StreamToolCall {
    index: usize,
    id: String,
    name: String,
    fragments: Vec<String>,
    skipped: bool,
    tool_type: String,
    signature: Option<String>,
    extensions: Vec<ToolExtensionOccurrence>,
    dirty: bool,
}

/// One staged extension anchored by index into `losses`. Indices stay valid
/// because resolution hides entries instead of moving them (spec/02 §4).
#[derive(Clone)]
struct ToolExtensionOccurrence {
    marker: usize,
    children: Vec<usize>,
    parent: Loss,
}

fn tool_extension_loss(path: String) -> Loss {
    loss(
        path,
        "extra_content",
        LossReason::UnmappedField,
        "unrecognized extra_content shape; only google.thought_signature is modeled",
    )
}

/// Incrementally converts a Chat Completions chunk stream into IR events.
pub struct StreamDecoder {
    config: Config,
    losses: Vec<Loss>,
    started: bool,
    role: String,
    text_open: bool,
    text_index: i64,
    thinking_open: bool,
    thinking_index: i64,
    next_ir_index: i64,
    id: String,
    model: String,
    finish_seen: bool,
    stop: Option<StopReason>,
    usage: Option<Usage>,
    flushed: bool,
    tool_calls: Vec<StreamToolCall>,
    staged_extensions: BTreeMap<String, usize>,
    resolution_queue: Vec<usize>,
    hidden: Vec<bool>,
    signature_collector: Option<oxa_ir::SignatureCollector>,
    collect_signature_bindings: bool,
    expected_signature_origin: Option<oxa_ir::SignatureOrigin>,
    dropped_paths: Vec<String>,
    visible: OnceLock<Vec<Loss>>,
    fresh: Mutex<FreshLosses>,
}

#[derive(Default)]
struct FreshLosses {
    seen: HashSet<usize>,
    items: Vec<(usize, Loss)>,
}

/// One buffered call record's pre-chunk state (spec/20 §2.6). `name_len` and
/// `fragments_len` unwind append-only growth in place, so a failed chunk
/// never copies the accumulated argument text.
struct ToolCallSnapshot {
    id: String,
    name_len: usize,
    fragments_len: usize,
    skipped: bool,
    tool_type: String,
    signature: Option<String>,
    extensions: Vec<ToolExtensionOccurrence>,
    dirty: bool,
}

/// The mutable decoder state one chunk may change (spec/20 §2.6: a failed
/// feed commits nothing, so buffered call records, terminal state, and
/// losses all roll back).
struct Snapshot {
    losses_len: usize,
    started: bool,
    role: String,
    text_open: bool,
    text_index: i64,
    thinking_open: bool,
    thinking_index: i64,
    next_ir_index: i64,
    id: String,
    model: String,
    finish_seen: bool,
    stop: Option<StopReason>,
    usage: Option<Usage>,
    tool_calls: Vec<ToolCallSnapshot>,
    staged_extensions: BTreeMap<String, usize>,
    resolution_queue: Vec<usize>,
    hidden: Vec<bool>,
    dropped_paths: Vec<String>,
}

impl StreamDecoder {
    pub fn feed_json(&mut self, raw: &str) -> Result<Vec<Event>, Error> {
        let root: &serde_json::value::RawValue =
            serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
        oxa_ir::reject_duplicate_keys(raw)
            .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
        let cleaned =
            crate::audit::clean_stream_json(root, &|index| match self.tool_calls.get(index) {
                Some(call) if call.skipped => ToolPayload::Dropped,
                Some(call) if call.tool_type == TOOL_TYPE_CUSTOM => ToolPayload::Custom,
                Some(call) if call.tool_type == TOOL_TYPE_FUNCTION => ToolPayload::Function,
                _ => ToolPayload::Unbound,
            })?;
        let event: Chunk =
            serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
        let snapshot = self.snapshot();
        let before = self.losses.len();
        let events = match self.feed_chunk(&event) {
            Ok(events) => events,
            Err(error) => {
                self.restore(snapshot);
                return Err(error);
            }
        };
        let native_losses = self.losses.split_off(before);
        // Slots reported unsupported during this chunk (including entries
        // that continue one already dropped) are absorbed by its audit
        // (spec/20 N-S-10).
        // Every position of a slot that is unsupported after this chunk is
        // absorbed, including earlier entries of the same chunk.
        let skipped_positions = self.dropped_paths.clone();
        let mut overrides = BTreeMap::new();
        if let Some(calls) = event
            .choices
            .first()
            .and_then(|choice| choice.delta.tool_calls.as_ref())
        {
            for (position, call) in calls.iter().enumerate() {
                let Some(record) = self.tool_calls.get(call.index) else {
                    continue;
                };
                let shape = match record.tool_type.as_str() {
                    TOOL_TYPE_FUNCTION => "function_tool_delta",
                    TOOL_TYPE_CUSTOM => "custom_tool_delta",
                    _ => continue,
                };
                overrides.insert(format!("choices[0].delta.tool_calls[{position}]"), shape);
            }
        }
        let audited = crate::audit::audit_losses_with_dropped(
            raw,
            "event",
            native_losses,
            &skipped_positions,
            &overrides,
        );
        match audited {
            Ok(losses) => {
                self.losses.extend(losses);
                self.finish_tool_extensions(before);
                self.observe(&events);
                Ok(events)
            }
            Err(error) => {
                self.restore(snapshot);
                Err(error)
            }
        }
    }

    /// Creates a new decoder for a chunk stream.
    pub fn new(config: &Config) -> Self {
        StreamDecoder {
            config: config.clone(),
            losses: Vec::new(),
            started: false,
            role: String::new(),
            text_open: false,
            text_index: 0,
            thinking_open: false,
            thinking_index: 0,
            next_ir_index: 0,
            id: String::new(),
            model: String::new(),
            finish_seen: false,
            stop: None,
            usage: None,
            flushed: false,
            tool_calls: Vec::new(),
            staged_extensions: BTreeMap::new(),
            resolution_queue: Vec::new(),
            hidden: Vec::new(),
            dropped_paths: Vec::new(),
            visible: OnceLock::new(),
            fresh: Mutex::new(FreshLosses::default()),
            signature_collector: None,
            collect_signature_bindings: false,
            expected_signature_origin: None,
        }
    }

    /// Opts this decoder into collecting signature bindings for closed
    /// blocks (spec/20 §2.6). The compatibility channel has no native
    /// origin: bindings appear only with an expected origin too.
    pub fn with_signature_bindings(mut self) -> Self {
        self.collect_signature_bindings = true;
        self
    }

    /// Declares the protocol context of the compat channel. A declaration
    /// labels binding provenance; it is not a cryptographic verification.
    pub fn with_expected_signature_origin(mut self, origin: oxa_ir::SignatureOrigin) -> Self {
        self.expected_signature_origin = Some(origin);
        self
    }

    /// A caller-owned snapshot of the bindings collected so far. Without
    /// [`StreamDecoder::with_signature_bindings`] plus an expected origin
    /// this is always empty.
    pub fn signature_bindings(&self) -> Vec<oxa_ir::SignatureBinding> {
        self.signature_collector
            .as_ref()
            .map_or_else(Vec::new, oxa_ir::SignatureCollector::bindings)
    }

    fn observe(&mut self, events: &[Event]) {
        if !self.collect_signature_bindings {
            return;
        }
        if self.signature_collector.is_none()
            && let Some(origin) = self.expected_signature_origin
        {
            self.signature_collector = Some(oxa_ir::SignatureCollector::new(origin));
        }
        if let Some(collector) = self.signature_collector.as_mut() {
            collector.observe(events);
        }
    }

    fn snapshot(&self) -> Snapshot {
        Snapshot {
            losses_len: self.losses.len(),
            started: self.started,
            role: self.role.clone(),
            text_open: self.text_open,
            text_index: self.text_index,
            thinking_open: self.thinking_open,
            thinking_index: self.thinking_index,
            next_ir_index: self.next_ir_index,
            id: self.id.clone(),
            model: self.model.clone(),
            finish_seen: self.finish_seen,
            stop: self.stop,
            usage: self.usage,
            tool_calls: self
                .tool_calls
                .iter()
                .map(|call| ToolCallSnapshot {
                    id: call.id.clone(),
                    name_len: call.name.len(),
                    fragments_len: call.fragments.len(),
                    skipped: call.skipped,
                    tool_type: call.tool_type.clone(),
                    signature: call.signature.clone(),
                    extensions: call.extensions.clone(),
                    dirty: call.dirty,
                })
                .collect(),
            staged_extensions: self.staged_extensions.clone(),
            resolution_queue: self.resolution_queue.clone(),
            hidden: self.hidden.clone(),
            dropped_paths: self.dropped_paths.clone(),
        }
    }

    fn restore(&mut self, snapshot: Snapshot) {
        self.losses.truncate(snapshot.losses_len);
        self.started = snapshot.started;
        self.role = snapshot.role;
        self.text_open = snapshot.text_open;
        self.text_index = snapshot.text_index;
        self.thinking_open = snapshot.thinking_open;
        self.thinking_index = snapshot.thinking_index;
        self.next_ir_index = snapshot.next_ir_index;
        self.id = snapshot.id;
        self.model = snapshot.model;
        self.finish_seen = snapshot.finish_seen;
        self.stop = snapshot.stop;
        self.usage = snapshot.usage;
        let tool_call_count = snapshot.tool_calls.len();
        self.tool_calls.truncate(tool_call_count);
        for (record, snap) in self.tool_calls.iter_mut().zip(snapshot.tool_calls) {
            record.id = snap.id;
            record.name.truncate(snap.name_len);
            record.fragments.truncate(snap.fragments_len);
            record.skipped = snap.skipped;
            record.tool_type = snap.tool_type;
            record.signature = snap.signature;
            record.extensions = snap.extensions;
            record.dirty = snap.dirty;
        }
        self.staged_extensions = snapshot.staged_extensions;
        self.resolution_queue = snapshot.resolution_queue;
        self.hidden = snapshot.hidden;
        self.dropped_paths = snapshot.dropped_paths;
        // The visible-loss cache and incremental readers must not observe
        // rolled-back entries.
        self.visible.take();
        let keep = snapshot.losses_len;
        let mut fresh = self.fresh.lock().expect("fresh losses lock");
        fresh.seen.retain(|index| *index < keep);
        fresh.items.retain(|(index, _)| *index < keep);
    }

    /// Pushes one wire chunk and returns any IR events it completes. A chunk
    /// whose processing fails commits nothing: buffered call records,
    /// terminal state, and losses roll back so the caller can correct and
    /// retry (spec/20 §2.6).
    pub fn feed(&mut self, chunk: &Chunk) -> Result<Vec<Event>, Error> {
        let snapshot = self.snapshot();
        let before = self.losses.len();
        let events = match self.feed_chunk(chunk) {
            Ok(events) => events,
            Err(error) => {
                self.restore(snapshot);
                return Err(error);
            }
        };
        self.finish_tool_extensions(before);
        self.observe(&events);
        Ok(events)
    }

    fn feed_chunk(&mut self, chunk: &Chunk) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("chatcompletions: chunk fed after stream flush"));
        }
        if let Some(usage) = &chunk.usage {
            self.usage = Some(decode_usage(Some(usage))?);
        }
        if chunk.choices.is_empty() {
            return Ok(Vec::new());
        }

        let choice = &chunk.choices[0];
        // delta.role is envelope metadata (spec/20 §3): the opening chunk
        // establishes the stream role; a later identical role is tolerated,
        // while any other non-empty role after start is a genuine conflict.
        if !self.started {
            self.role = choice.delta.role.clone();
        } else if !choice.delta.role.is_empty() && choice.delta.role != self.role {
            if self.finish_seen {
                return Err(Error::new(
                    "chatcompletions: chunk stream restarted after finish_reason",
                ));
            }
            return Err(Error::new("chatcompletions: chunk stream already started"));
        }

        let mut events = Vec::new();
        if !self.started {
            self.started = true;
            self.id = chunk.id.clone();
            self.model = self.config.map_model(&chunk.model);
            events.push(Event::MessageStart {
                id: self.id.clone(),
                model: self.model.clone(),
            });
        }

        if let Some(calls) = &choice.delta.tool_calls {
            self.record_tool_calls(calls)?;
        }

        if let Some(reasoning) = choice
            .delta
            .reasoning_content
            .as_ref()
            .filter(|reasoning| !reasoning.is_empty())
        {
            if self.text_open {
                events.push(Event::ContentBlockStop {
                    index: self.text_index,
                });
                self.text_open = false;
            }
            if !self.thinking_open {
                self.thinking_open = true;
                self.thinking_index = self.next_ir_index;
                self.next_ir_index += 1;
                events.push(Event::ContentBlockStart {
                    index: self.thinking_index,
                    block: Block::Thinking {
                        thinking: String::new(),
                        signature: None,
                        native: Vec::new(),
                        kind: None,
                    },
                });
            }
            events.push(Event::ContentBlockDelta {
                index: self.thinking_index,
                delta: Delta::ThinkingDelta {
                    text: reasoning.clone(),
                },
            });
        }

        if let Some(content) = &choice.delta.content {
            if self.thinking_open {
                events.push(Event::ContentBlockStop {
                    index: self.thinking_index,
                });
                self.thinking_open = false;
            }
            if !self.text_open {
                self.text_open = true;
                self.text_index = self.next_ir_index;
                self.next_ir_index += 1;
                events.push(Event::ContentBlockStart {
                    index: self.text_index,
                    block: Block::Text {
                        logprobs: None,
                        text: String::new(),
                        citations: None,
                        native: Vec::new(),
                        signature: None,
                        phase: None,
                    },
                });
            }
            events.push(Event::ContentBlockDelta {
                index: self.text_index,
                delta: Delta::TextDelta {
                    text: content.clone(),
                },
            });
        }

        if let Some(finish_reason) = &choice.finish_reason {
            if self.finish_seen {
                return Err(Error::new("chatcompletions: duplicate finish_reason"));
            }
            let (stop, finish_loss) = decode_finish_reason(finish_reason)?;
            if let Some(loss) = finish_loss {
                self.losses.push(loss);
            }
            self.stop = Some(stop);
            self.finish_seen = true;
        }

        Ok(events)
    }

    fn record_tool_calls(&mut self, calls: &[ToolCallDelta]) -> Result<(), Error> {
        for (position, call) in calls.iter().enumerate() {
            if call.index > self.tool_calls.len() {
                return Err(Error::new(format!(
                    "chatcompletions: tool_calls index {} is not the next consecutive native index",
                    call.index
                )));
            }
            if call.index == self.tool_calls.len() {
                self.tool_calls.push(StreamToolCall {
                    index: call.index,
                    ..Default::default()
                });
            }
            let record = &mut self.tool_calls[call.index];
            let was_bound = !record.tool_type.is_empty();
            let was_skipped = record.skipped;
            if let Some(id) = &call.id
                && !id.is_empty()
            {
                if !record.id.is_empty() && record.id != *id {
                    return Err(Error::new(format!(
                        "chatcompletions: tool_calls[{}] has conflicting IDs {:?} and {:?}",
                        call.index, record.id, id
                    )));
                }
                record.id = id.clone();
            }
            // A non-string `type` reaches the decoder as INVALID_STREAM_TOOL_TYPE
            // and is one unsupported unit; an omitted `type` is not a loss —
            // only an unbound slot infers the variant from its own data, and a
            // bound slot never changes variant (spec/20 N-S-10).
            if call.kind.as_deref() == Some(INVALID_STREAM_TOOL_TYPE) {
                if !record.skipped {
                    self.losses.push(loss(
                        format!("choices[0].delta.tool_calls[{position}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Chat Completions streamed tool type must be a string".to_string(),
                    ));
                    record.skipped = true;
                }
            } else if let Some(kind) = &call.kind
                && kind != TOOL_TYPE_FUNCTION
                && kind != TOOL_TYPE_CUSTOM
                && !record.skipped
            {
                self.losses.push(loss(
                    format!("choices[0].delta.tool_calls[{position}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!(
                        "Chat Completions streamed tool type {:?} has no IR equivalent",
                        kind
                    ),
                ));
                record.skipped = true;
            } else if let Some(kind) = &call.kind
                && !record.skipped
            {
                if !record.tool_type.is_empty() && record.tool_type != *kind {
                    return Err(Error::new(format!(
                        "chatcompletions: tool_calls[{}] has conflicting tool types",
                        call.index
                    )));
                }
                record.tool_type.clone_from(kind);
            }
            if record.tool_type.is_empty() {
                if call.custom.is_some() {
                    record.tool_type = TOOL_TYPE_CUSTOM.to_string();
                } else if call.function.is_some() {
                    record.tool_type = TOOL_TYPE_FUNCTION.to_string();
                }
            }
            if (record.skipped != was_skipped || (!record.tool_type.is_empty() && !was_bound))
                && !record.dirty
            {
                record.dirty = true;
                self.resolution_queue.push(call.index);
            }
            if record.skipped {
                continue;
            }
            if call.extra_content.is_some() {
                let (sig, invalid) =
                    crate::normalize::classify_extra_content(call.extra_content.as_ref());
                let path = format!("choices[0].delta.tool_calls[{position}]");
                if invalid || record.tool_type == TOOL_TYPE_CUSTOM {
                    self.losses.push(tool_extension_loss(path));
                } else {
                    if record.tool_type.is_empty() {
                        // Reserve the wire position without suppressing raw children.
                        let marker = format!("{path}.extra_content");
                        self.staged_extensions.insert(marker.clone(), call.index);
                        self.losses
                            .push(loss(marker, "", LossReason::UnmappedField, ""));
                    }
                    if let Some(sig) = sig {
                        record.signature = Some(sig);
                    }
                }
            }
            if record.tool_type == TOOL_TYPE_CUSTOM {
                if let Some(custom) = &call.custom {
                    if let Some(name) = &custom.name {
                        record.name.push_str(name);
                    }
                    if let Some(input) = &custom.input {
                        record.fragments.push(input.clone());
                    }
                }
                continue;
            }
            if let Some(function) = &call.function {
                if let Some(name) = &function.name {
                    record.name.push_str(name);
                }
                if let Some(arguments) = &function.arguments {
                    record.fragments.push(arguments.clone());
                }
            }
        }
        // A slot dropped later in the same chunk absorbs losses already
        // recorded for its earlier entries (spec/20 N-S-10).
        self.dropped_paths.clear();
        for (position, call) in calls.iter().enumerate() {
            if self
                .tool_calls
                .get(call.index)
                .is_some_and(|record| record.skipped)
            {
                self.dropped_paths
                    .push(format!("choices[0].delta.tool_calls[{position}]"));
            }
        }
        Ok(())
    }

    /// Closes the stream and returns terminal stop and message events.
    pub fn flush(&mut self) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("chatcompletions: stream flushed twice"));
        }
        let Some(stop) = self.stop else {
            return Err(Error::new(
                "chatcompletions: stream ended without finish_reason",
            ));
        };
        self.flushed = true;

        let mut events = Vec::new();
        if self.thinking_open {
            events.push(Event::ContentBlockStop {
                index: self.thinking_index,
            });
            self.thinking_open = false;
        }
        if self.text_open {
            events.push(Event::ContentBlockStop {
                index: self.text_index,
            });
            self.text_open = false;
        }

        for call in &self.tool_calls {
            if call.skipped {
                continue;
            }
            if call.id.is_empty() {
                return Err(Error::new(format!(
                    "chatcompletions: tool_calls[{}] is missing final ID",
                    call.index
                )));
            }
            if call.name.is_empty() {
                return Err(Error::new(format!(
                    "chatcompletions: tool_calls[{}] is missing final function name",
                    call.index
                )));
            }
            let index = self.next_ir_index;
            self.next_ir_index += 1;
            let full_input = call.fragments.concat();
            if call.tool_type == TOOL_TYPE_CUSTOM {
                events.push(Event::ContentBlockStart {
                    index,
                    block: Block::CustomToolUse {
                        id: call.id.clone(),
                        name: call.name.clone(),
                        input: full_input,
                        native: Vec::new(),
                    },
                });
                for fragment in &call.fragments {
                    events.push(Event::ContentBlockDelta {
                        index,
                        delta: Delta::CustomToolInputDelta {
                            text: fragment.clone(),
                        },
                    });
                }
                events.push(Event::ContentBlockStop { index });
            } else {
                events.push(Event::ContentBlockStart {
                    index,
                    block: Block::ToolUse {
                        id: call.id.clone(),
                        name: call.name.clone(),
                        input: full_input,
                        native: Vec::new(),
                        signature: call.signature.clone(),
                    },
                });
                for fragment in &call.fragments {
                    events.push(Event::ContentBlockDelta {
                        index,
                        delta: Delta::InputJsonDelta {
                            partial_json: fragment.clone(),
                        },
                    });
                }
                events.push(Event::ContentBlockStop { index });
            }
        }

        let usage = self.usage.unwrap_or_default();

        events.push(Event::MessageDelta {
            stop_reason: stop,
            stop_sequence: None,
            usage,
            resumption: None,
        });
        events.push(Event::MessageDone {});
        self.observe(&events);

        Ok(events)
    }

    fn sync_hidden(&mut self) {
        if self.hidden.len() > self.losses.len() {
            self.hidden.truncate(self.losses.len());
        }
        if self.hidden.len() < self.losses.len() {
            self.hidden.resize(self.losses.len(), false);
        }
    }

    fn finish_tool_extensions(&mut self, before: usize) {
        self.sync_hidden();
        if !self.staged_extensions.is_empty() {
            let staged = std::mem::take(&mut self.staged_extensions);
            let mut occurrences = Vec::new();
            let mut index = before;
            while index < self.losses.len() {
                let item = &self.losses[index];
                let slot = if item.field.is_empty() {
                    staged.get(&item.path).copied()
                } else {
                    None
                };
                let Some(slot) = slot else {
                    index += 1;
                    continue;
                };
                let mut children = Vec::new();
                let mut child = index + 1;
                while child < self.losses.len() {
                    let entry = &self.losses[child];
                    let parent = entry
                        .path
                        .strip_suffix(&format!(".{}", entry.field))
                        .unwrap_or(&entry.path);
                    if parent != item.path
                        && parent.strip_suffix(".google") != Some(item.path.as_str())
                    {
                        break;
                    }
                    children.push(child);
                    child += 1;
                }
                occurrences.push((
                    slot,
                    ToolExtensionOccurrence {
                        marker: index,
                        children: children.clone(),
                        parent: tool_extension_loss(
                            item.path.trim_end_matches(".extra_content").to_owned(),
                        ),
                    },
                ));
                // Withhold the marker and its children until the slot binds.
                self.hidden[index] = true;
                for child in children {
                    self.hidden[child] = true;
                }
                index += 1 + occurrences.last().unwrap().1.children.len();
            }
            for (slot, occurrence) in occurrences {
                self.tool_calls[slot].extensions.push(occurrence);
            }
        }

        // Native extension losses for an earlier entry of a slot dropped later
        // in this chunk are absorbed with the unit (spec/20 N-S-10).
        if !self.dropped_paths.is_empty() {
            let dropped = std::mem::take(&mut self.dropped_paths);
            for index in before..self.losses.len() {
                let item = &self.losses[index];
                if item.field == "extra_content" && dropped.contains(&item.path) {
                    self.hidden[index] = true;
                }
            }
        }

        let queue = std::mem::take(&mut self.resolution_queue);
        let mut cross_visible = false;
        for index in queue {
            let (skipped, tool_type, extensions) = {
                let slot = &mut self.tool_calls[index];
                slot.dirty = false;
                (
                    slot.skipped,
                    slot.tool_type.clone(),
                    std::mem::take(&mut slot.extensions),
                )
            };
            if skipped {
                for occurrence in extensions {
                    for child in occurrence.children {
                        self.hidden[child] = true;
                    }
                }
                continue;
            }
            for occurrence in extensions {
                if tool_type == TOOL_TYPE_CUSTOM {
                    let parent = occurrence.parent.clone();
                    self.losses[occurrence.marker] = occurrence.parent;
                    self.hidden[occurrence.marker] = false;
                    self.push_fresh(occurrence.marker, parent);
                    if occurrence.marker < before {
                        cross_visible = true;
                    }
                    for child in occurrence.children {
                        self.hidden[child] = true;
                    }
                } else {
                    for child in occurrence.children {
                        self.hidden[child] = false;
                        self.push_fresh(child, self.losses[child].clone());
                        if child < before {
                            cross_visible = true;
                        }
                    }
                }
            }
        }
        self.sync_visible(before, cross_visible);
    }

    fn push_fresh(&self, index: usize, loss: Loss) {
        let mut fresh = self.fresh.lock().expect("fresh loss queue poisoned");
        if fresh.seen.insert(index) {
            fresh.items.push((index, loss));
        }
    }

    /// Keeps the cached loss view in step with new losses. A cross-chunk
    /// visibility change only invalidates the cache; it is rebuilt on the next
    /// read, so binding n deferred units stays linear when losses are read at
    /// the end.
    fn sync_visible(&mut self, before: usize, cross: bool) {
        for index in before..self.losses.len() {
            if !self.hidden.get(index).copied().unwrap_or(false) {
                self.push_fresh(index, self.losses[index].clone());
            }
        }
        if cross {
            self.visible.take();
            return;
        }
        if let Some(visible) = self.visible.get_mut() {
            for index in before..self.losses.len() {
                if !self.hidden.get(index).copied().unwrap_or(false) {
                    visible.push(self.losses[index].clone());
                }
            }
        }
    }

    /// Returns the accumulated losses across the stream, excluding entries
    /// absorbed by unit resolution (spec/20 N-S-10).
    #[allow(clippy::misnamed_getters)] // reports the filtered view, not `losses`
    pub fn losses(&self) -> &[Loss] {
        self.fresh
            .lock()
            .expect("fresh loss queue poisoned")
            .items
            .clear();
        self.visible.get_or_init(|| {
            self.losses
                .iter()
                .enumerate()
                .filter(|(index, _)| !self.hidden.get(*index).copied().unwrap_or(false))
                .map(|(_, loss)| loss.clone())
                .collect()
        })
    }

    /// Returns the losses that became visible since the previous `losses` or
    /// `losses_since` call, in cumulative source order (spec/20 §2.1).
    pub fn losses_since(&self) -> Vec<Loss> {
        let mut fresh = self.fresh.lock().expect("fresh loss queue poisoned");
        fresh.items.sort_by_key(|(index, _)| *index);
        fresh.items.drain(..).map(|(_, loss)| loss).collect()
    }
}
