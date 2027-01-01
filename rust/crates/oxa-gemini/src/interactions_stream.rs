//! Interactions SSE events ↔ IR events (spec/22 §6).

use oxa_ir::{
    Block, Delta, Event, Loss, LossReason, StopReason, Terminal, TerminalCategory, Usage,
    terminal_not_encodable_loss, validate_terminal, validate_usage,
};
use serde_json::{Map, Value, json};

use super::{audit_unknown, decode_terminal_status, usage_losses};
use crate::{Config, Error};

const SERVERS: &[&str] = &[
    "google_search_call",
    "google_search_result",
    "code_execution_call",
    "code_execution_result",
    "file_search_call",
    "file_search_result",
    "url_context_call",
    "url_context_result",
    "google_maps_call",
    "google_maps_result",
    "mcp_server_tool_call",
    "mcp_server_tool_result",
    "retrieval_call",
    "retrieval_result",
    "processing_call",
    "processing_result",
];

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.into(),
        field: field.into(),
        reason,
        detail: detail.into(),
    }
}

fn object<'a>(value: &'a Value, path: &str) -> Result<&'a Map<String, Value>, Error> {
    value
        .as_object()
        .ok_or_else(|| Error::new(format!("interactions: {path} must be an object")))
}

fn required_str(value: Option<&Value>, path: &str) -> Result<String, Error> {
    match value.and_then(Value::as_str) {
        Some(text) if !text.is_empty() => Ok(text.to_string()),
        _ => Err(Error::new(format!("interactions: {path} is required"))),
    }
}

/// The event kind. `type` is only a fallback when the `event_type` key is
/// absent; a present `event_type` that is null or not a string is an error.
fn stream_event_kind(event: &Value) -> Result<&str, Error> {
    let object = event
        .as_object()
        .ok_or_else(|| Error::new("interactions: stream event must be an object"))?;
    if let Some(value) = object.get("event_type") {
        return value
            .as_str()
            .filter(|kind| !kind.is_empty())
            .ok_or_else(|| {
                Error::new("interactions: stream event event_type must be a non-empty string")
            });
    }
    object
        .get("type")
        .and_then(Value::as_str)
        .filter(|kind| !kind.is_empty())
        .ok_or_else(|| Error::new("interactions: stream event type is required"))
}

fn usage_of(value: Option<&Value>, losses: &mut Vec<Loss>) -> Result<Usage, Error> {
    let Some(value) = value else {
        return Ok(Usage::default());
    };
    let fields = object(value, "usage")?;
    let mut usage = Usage::default();
    let mut keys: Vec<_> = fields.keys().cloned().collect();
    keys.sort();
    for key in keys {
        match key.as_str() {
            "total_input_tokens" | "total_output_tokens" => {
                let count = fields[&key].as_i64().ok_or_else(|| {
                    Error::new(format!("interactions: usage {key} must be an integer"))
                })?;
                if key == "total_input_tokens" {
                    usage.input_tokens = count;
                } else {
                    usage.output_tokens = count;
                }
            }
            "total_thought_tokens" => losses.push(loss(
                "interaction.usage.total_thought_tokens",
                "total_thought_tokens",
                LossReason::UnmappedField,
                "Interactions total_thought_tokens has no confirmed IR equivalent",
            )),
            other => losses.push(loss(
                &format!("interaction.usage.{other}"),
                other,
                LossReason::UnmappedField,
                &format!("Interactions {other} has no IR equivalent"),
            )),
        }
    }
    oxa_ir::validate_usage(&usage).map_err(|error| Error::new(format!("interactions: {error}")))?;
    Ok(usage)
}

/// Incrementally converts parsed Interactions events into IR events.
#[derive(Debug, Default)]
pub struct StreamDecoder {
    config: Config,
    id: String,
    model: String,
    started: bool,
    completed: bool,
    flushed: bool,
    next: i64,
    native_index: i64,
    open: String,
    tool_id: String,
    tool_name: String,
    args: Vec<String>,
    pending: Vec<Event>,
    calls: i64,
    signature_seen: bool,
    losses: Vec<Loss>,
    terminal_facts: bool,
    signature_collector: Option<oxa_ir::SignatureCollector>,
    terminal: Option<Terminal>,
}

impl StreamDecoder {
    pub fn new() -> Self {
        Self::default()
    }

    /// Installs a caller-supplied configuration (spec/03 model table).
    pub fn with_config(config: Config) -> Self {
        Self {
            config,
            ..Self::default()
        }
    }

    pub fn losses(&self) -> &[Loss] {
        &self.losses
    }

    /// Creates a decoder that attaches the non-document terminal companion to
    /// the final `MessageDelta` (spec/22 N-IX-13 extension).
    pub fn with_terminal_facts() -> Self {
        Self {
            terminal_facts: true,
            ..Self::default()
        }
    }

    /// Installs a configuration and enables terminal facts.
    pub fn with_config_and_terminal_facts(config: Config) -> Self {
        Self {
            config,
            terminal_facts: true,
            ..Self::default()
        }
    }

    /// Opts this decoder into collecting signature bindings for closed
    /// blocks (spec/20 §2.6). The native origin is `interactions`.
    pub fn with_signature_bindings() -> Self {
        Self {
            signature_collector: Some(oxa_ir::SignatureCollector::new(
                oxa_ir::SignatureOrigin::Interactions,
            )),
            ..Self::default()
        }
    }

    /// A caller-owned snapshot of the bindings collected so far. Without
    /// [`StreamDecoder::with_signature_bindings`] this is always empty.
    pub fn signature_bindings(&self) -> Vec<oxa_ir::SignatureBinding> {
        self.signature_collector
            .as_ref()
            .map_or_else(Vec::new, oxa_ir::SignatureCollector::bindings)
    }

    fn observe(&mut self, events: &[Event]) {
        if let Some(collector) = self.signature_collector.as_mut() {
            collector.observe(events);
        }
    }

    /// The companion of the final terminal delta, when enabled.
    pub fn terminal(&self) -> Option<&Terminal> {
        self.terminal.as_ref()
    }

    pub fn feed_json(&mut self, raw: &str) -> Result<Vec<Event>, Error> {
        oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
        let before = self.losses.len();
        let events = self.feed(&serde_json::from_str(raw)?)?;
        crate::decode::order_json_losses(raw, &mut self.losses[before..])?;
        Ok(events)
    }

    pub fn feed(&mut self, event: &Value) -> Result<Vec<Event>, Error> {
        let before = self.losses.len();
        let was_dropped = self.open == "drop";
        let kind = stream_event_kind(event)?.to_string();
        match self.feed_event(event, &kind) {
            Ok(events) => {
                self.audit_event(event, &kind, was_dropped);
                self.observe(&events);
                Ok(events)
            }
            Err(error) => {
                self.losses.truncate(before);
                Err(error)
            }
        }
    }

    fn audit_event(&mut self, event: &Value, kind: &str, was_dropped: bool) {
        let losses = &mut self.losses;
        match kind {
            "interaction.created" | "interaction.completed" => {
                audit_unknown(event, &["event_type", "type", "interaction"], "", losses);
                audit_unknown(
                    &event["interaction"],
                    &["id", "model", "status", "object", "usage"],
                    "interaction",
                    losses,
                );
            }
            "step.start" => {
                audit_unknown(event, &["event_type", "type", "index", "step"], "", losses);
                let step = &event["step"];
                let fields: &[&str] = match step["type"].as_str() {
                    Some("function_call") => &["type", "id", "name", "arguments"],
                    Some("thought") => &["type", "summary", "signature"],
                    Some("model_output") => &["type", "content"],
                    _ => return,
                };
                audit_unknown(step, fields, "step", losses);
            }
            "step.delta" if !was_dropped => {
                audit_unknown(event, &["event_type", "type", "index", "delta"], "", losses);
                let delta = &event["delta"];
                let fields: &[&str] = match delta["type"].as_str() {
                    Some("text") => &["type", "text"],
                    Some("thought_summary") => {
                        audit_unknown(
                            &delta["content"],
                            &["type", "text"],
                            "delta.content",
                            losses,
                        );
                        &["type", "content"]
                    }
                    Some("thought_signature") => &["type", "signature"],
                    Some("arguments_delta") => &["type", "arguments"],
                    _ => return,
                };
                audit_unknown(delta, fields, "delta", losses);
            }
            "step.stop" if !was_dropped => {
                audit_unknown(event, &["event_type", "type", "index"], "", losses);
            }
            _ => {}
        }
    }

    fn feed_event(&mut self, event: &Value, kind: &str) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("interactions: event after Flush"));
        }
        if self.completed {
            return Err(Error::new("interactions: event after completion"));
        }
        let payload = object(event, "stream event")?;
        match kind {
            "interaction.created" => {
                self.created(payload.get("interaction").unwrap_or(&Value::Null))
            }
            "interaction.status_update" => Ok(Vec::new()),
            "step.start" => self.start(payload),
            "step.delta" => self.delta(payload),
            "step.stop" => {
                self.check_index(payload)?;
                self.stop()
            }
            "interaction.completed" => {
                self.complete(payload.get("interaction").unwrap_or(&Value::Null))
            }
            other => {
                self.losses.push(loss(
                    "event_type",
                    "event_type",
                    LossReason::UnsupportedSemantic,
                    &format!("Interactions stream event {other} has no IR equivalent"),
                ));
                Ok(Vec::new())
            }
        }
    }

    pub fn flush(&mut self) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("interactions: Flush called twice"));
        }
        self.flushed = true;
        if !self.completed {
            return Err(Error::new(
                "interactions: stream ended before interaction.completed",
            ));
        }
        Ok(Vec::new())
    }

    fn created(&mut self, raw: &Value) -> Result<Vec<Event>, Error> {
        let interaction = object(raw, "interaction")?;
        let id = required_str(interaction.get("id"), "interaction.id")?;
        let model = required_str(interaction.get("model"), "interaction.model")?;
        if self.started && (id != self.id || model != self.model) {
            return Err(Error::new("interactions: stream identity changed"));
        }
        if self.started {
            return Ok(Vec::new());
        }
        self.started = true;
        self.id = id.clone();
        self.model = model.clone();
        let mapped = self.config.map_model(&model);
        Ok(vec![Event::MessageStart { id, model: mapped }])
    }

    fn start(&mut self, event: &Map<String, Value>) -> Result<Vec<Event>, Error> {
        if !self.started {
            return Err(Error::new("interactions: step before interaction.created"));
        }
        if !self.open.is_empty() {
            return Err(Error::new("interactions: step.start before step.stop"));
        }
        self.native_index = event
            .get("index")
            .and_then(Value::as_i64)
            .filter(|i| *i >= 0)
            .ok_or_else(|| Error::new("interactions: step.start requires a non-negative index"))?;
        let step = object(event.get("step").unwrap_or(&Value::Null), "step")?;
        let kind = required_str(step.get("type"), "step.type")?;
        self.signature_seen = false;
        let block = match kind.as_str() {
            "model_output" => {
                self.open = "text".into();
                Block::Text {
                    text: String::new(),
                    citations: None,
                    logprobs: None,
                    signature: None,
                    native: Vec::new(),
                    phase: None,
                }
            }
            "thought" => {
                self.open = "thinking".into();
                Block::Thinking {
                    thinking: String::new(),
                    signature: None,
                    native: Vec::new(),
                    kind: None,
                }
            }
            "function_call" => {
                self.tool_id = required_str(step.get("id"), "function_call.id")?;
                self.tool_name = required_str(step.get("name"), "function_call.name")?;
                self.open = "tool".into();
                self.args.clear();
                self.pending.clear();
                return Ok(Vec::new());
            }
            other => {
                let detail = if SERVERS.contains(&other) {
                    "Interactions server tool step has no IR equivalent".to_string()
                } else {
                    format!("Interactions stream step {other} has no IR equivalent")
                };
                self.losses.push(loss(
                    "step",
                    "type",
                    LossReason::UnsupportedSemantic,
                    &detail,
                ));
                self.open = "drop".into();
                return Ok(Vec::new());
            }
        };
        Ok(vec![Event::ContentBlockStart {
            index: self.next,
            block,
        }])
    }

    fn delta(&mut self, event: &Map<String, Value>) -> Result<Vec<Event>, Error> {
        if self.open.is_empty() {
            return Err(Error::new("interactions: step.delta without an open step"));
        }
        self.check_index(event)?;
        if self.open == "drop" {
            return Ok(Vec::new());
        }
        let delta = object(event.get("delta").unwrap_or(&Value::Null), "delta")?;
        let kind = required_str(delta.get("type"), "delta.type")?;
        let body = match kind.as_str() {
            "text" => {
                if self.open != "text" {
                    return Err(Error::new("interactions: text delta outside model_output"));
                }
                if self.signature_seen {
                    return Err(Error::new("interactions: text delta after signature"));
                }
                Delta::TextDelta {
                    text: delta
                        .get("text")
                        .and_then(Value::as_str)
                        .ok_or_else(|| Error::new("interactions: text delta must be a string"))?
                        .to_string(),
                }
            }
            "thought_summary" => {
                if self.open != "thinking" {
                    return Err(Error::new("interactions: thought summary outside thought"));
                }
                if self.signature_seen {
                    return Err(Error::new("interactions: thought summary after signature"));
                }
                let text = delta
                    .get("content")
                    .and_then(Value::as_object)
                    .and_then(|content| content.get("text"))
                    .and_then(Value::as_str)
                    .ok_or_else(|| {
                        Error::new("interactions: thought summary requires content.text")
                    })?
                    .to_string();
                Delta::ThinkingDelta { text }
            }
            "thought_signature" => {
                if self.open != "thinking" && self.open != "text" && self.open != "tool" {
                    return Err(Error::new("interactions: signature has no open block"));
                }
                let signature = delta
                    .get("signature")
                    .and_then(Value::as_str)
                    .filter(|value| !value.is_empty())
                    .ok_or_else(|| {
                        Error::new("interactions: signature must be a non-empty string")
                    })?
                    .to_string();
                if self.signature_seen {
                    return Err(Error::new("interactions: second signature on one block"));
                }
                self.signature_seen = true;
                let event = Event::ContentBlockDelta {
                    index: self.next,
                    delta: Delta::SignatureDelta { signature },
                };
                if self.open == "tool" {
                    self.pending.push(event);
                    return Ok(Vec::new());
                }
                return Ok(vec![event]);
            }
            "arguments_delta" => {
                if self.open != "tool" {
                    return Err(Error::new(
                        "interactions: arguments delta outside function_call",
                    ));
                }
                if self.signature_seen {
                    return Err(Error::new("interactions: arguments delta after signature"));
                }
                self.args.push(
                    delta
                        .get("arguments")
                        .and_then(Value::as_str)
                        .ok_or_else(|| {
                            Error::new("interactions: arguments delta must be a string")
                        })?
                        .to_string(),
                );
                return Ok(Vec::new());
            }
            other => {
                self.losses.push(loss(
                    "delta.type",
                    "type",
                    LossReason::UnsupportedSemantic,
                    &format!("Interactions stream delta {other} has no IR equivalent"),
                ));
                return Ok(Vec::new());
            }
        };
        Ok(vec![Event::ContentBlockDelta {
            index: self.next,
            delta: body,
        }])
    }

    fn check_index(&self, event: &Map<String, Value>) -> Result<(), Error> {
        if self.open.is_empty()
            || event.get("index").and_then(Value::as_i64) != Some(self.native_index)
        {
            return Err(Error::new(
                "interactions: step index does not match open step",
            ));
        }
        Ok(())
    }

    fn stop(&mut self) -> Result<Vec<Event>, Error> {
        if self.open.is_empty() {
            return Err(Error::new("interactions: step.stop without an open step"));
        }
        if self.open == "drop" {
            self.open.clear();
            return Ok(Vec::new());
        }
        let mut events = Vec::new();
        if self.open == "tool" {
            self.calls += 1;
            let frags = if self.args.is_empty() {
                vec!["{}".to_string()]
            } else {
                self.args.clone()
            };
            events.push(Event::ContentBlockStart {
                index: self.next,
                block: Block::ToolUse {
                    id: self.tool_id.clone(),
                    name: self.tool_name.clone(),
                    input: frags.concat(),
                    signature: None,
                    native: Vec::new(),
                },
            });
            for frag in &frags {
                events.push(Event::ContentBlockDelta {
                    index: self.next,
                    delta: Delta::InputJsonDelta {
                        partial_json: frag.clone(),
                    },
                });
            }
            events.append(&mut self.pending);
        }
        events.push(Event::ContentBlockStop { index: self.next });
        self.next += 1;
        self.open.clear();
        self.signature_seen = false;
        Ok(events)
    }

    fn complete(&mut self, raw: &Value) -> Result<Vec<Event>, Error> {
        if !self.started {
            return Err(Error::new(
                "interactions: completion before interaction.created",
            ));
        }
        let interaction = object(raw, "interaction")?;
        let status = required_str(interaction.get("status"), "status")?;
        if let Some(value) = interaction.get("id").filter(|value| !value.is_null()) {
            let id = value.as_str().ok_or_else(|| {
                Error::new("interactions: interaction.completed id must be a string")
            })?;
            if !self.id.is_empty() && id != self.id {
                return Err(Error::new(
                    "interactions: interaction.completed id does not match the stream identity",
                ));
            }
        }
        if let Some(value) = interaction.get("model").filter(|value| !value.is_null()) {
            let model = value.as_str().ok_or_else(|| {
                Error::new("interactions: interaction.completed model must be a string")
            })?;
            if !self.model.is_empty() && model != self.model {
                return Err(Error::new(
                    "interactions: interaction.completed model does not match the stream identity",
                ));
            }
        }
        let mut usage_losses = Vec::new();
        let usage = usage_of(interaction.get("usage"), &mut usage_losses)?;
        if self.terminal_facts {
            validate_usage(&usage).map_err(|error| Error::new(error.to_string()))?;
        }
        let retained_calls = self.calls + if self.open == "tool" { 1 } else { 0 };
        let stop_reason = match status.as_str() {
            "completed" => {
                if retained_calls > 0 {
                    return Err(Error::new(
                        "interactions: completed stream contains a function call",
                    ));
                }
                StopReason::EndTurn
            }
            "requires_action" => {
                if retained_calls == 0 {
                    return Err(Error::new(
                        "interactions: requires_action stream has no function call",
                    ));
                }
                StopReason::ToolUse
            }
            other => {
                self.losses.push(loss(
                    "interaction.status",
                    "status",
                    LossReason::UnmappedValue,
                    &format!("unmapped interaction status {other}"),
                ));
                StopReason::Other
            }
        };
        let mut events = Vec::new();
        if !self.open.is_empty() {
            events.extend(self.stop()?);
        }
        self.losses.extend(usage_losses);
        self.completed = true;
        let terminal = if self.terminal_facts {
            decode_terminal_status(status.as_str())
        } else {
            None
        };
        self.terminal = terminal;
        events.push(Event::MessageDelta {
            stop_reason,
            stop_sequence: None,
            usage,
            resumption: None,
        });
        events.push(Event::MessageDone {});
        Ok(events)
    }
}

/// Renders IR events as parsed Interactions SSE payloads.
#[derive(Debug, Default)]
pub struct StreamEncoder {
    config: Config,
    id: String,
    model: String,
    next: i64,
    wire_next: i64,
    open: String,
    block_kind: String,
    citation_lossed: bool,
    signature: Option<String>,
    signature_seen: bool,
    signature_pending: Option<String>,
    tool_input: String,
    custom_input: String,
    fragments: Vec<String>,
    calls: i64,
    ordinal: usize,
    call_blocks_seen: bool,
    started: bool,
    finished: bool,
    done: bool,
}

fn stream_block_kind(block: &Block) -> &'static str {
    match block {
        Block::Text { .. } => "text",
        Block::Thinking { .. } => "thinking",
        Block::ToolUse { .. } => "tool",
        Block::CustomToolUse { .. } => "custom",
        Block::ApplyPatchToolUse { .. } => "apply_patch",
        Block::Image { .. } => "image",
        Block::Document { .. } => "document",
        Block::RedactedThinking { .. } => "redacted",
        _ => "other",
    }
}

fn delta_fits_block(kind: &str, delta: &Delta) -> bool {
    match kind {
        "text" => matches!(
            delta,
            Delta::TextDelta { .. } | Delta::CitationDelta { .. } | Delta::SignatureDelta { .. }
        ),
        "thinking" => matches!(
            delta,
            Delta::ThinkingDelta { .. } | Delta::SignatureDelta { .. }
        ),
        "tool" => matches!(
            delta,
            Delta::InputJsonDelta { .. } | Delta::SignatureDelta { .. }
        ),
        "custom" => matches!(delta, Delta::CustomToolInputDelta { .. }),
        _ => false,
    }
}

fn citation_loss() -> Loss {
    loss(
        "block",
        "citations",
        LossReason::UnsupportedSemantic,
        "Interactions has no text citation representation",
    )
}

impl StreamEncoder {
    pub fn new() -> Self {
        Self::default()
    }

    /// Installs a caller-supplied configuration (spec/03 model table).
    pub fn with_config(config: Config) -> Self {
        Self {
            config,
            ..Self::default()
        }
    }

    pub fn apply(&mut self, event: &Event) -> Result<(Vec<Value>, Vec<Loss>), Error> {
        self.apply_with_terminal(event, None)
    }

    /// Pushes one IR event with an optional non-document terminal companion on
    /// the final `MessageDelta` (spec/22 N-IX-13 extension).
    pub fn apply_with_terminal(
        &mut self,
        event: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<Value>, Vec<Loss>), Error> {
        let is_start = matches!(event, Event::MessageStart { .. });
        let is_done = matches!(event, Event::MessageDone { .. });
        if self.done || (self.finished && !is_done) {
            return Err(Error::new("interactions: event after stream termination"));
        }
        if !self.started && !is_start {
            return Err(Error::new(
                "interactions: stream must start with message_start",
            ));
        }
        let ordinal = self.ordinal;
        self.ordinal += 1;
        match event {
            Event::MessageStart { id, model } => {
                if self.started {
                    return Err(Error::new("interactions: duplicate message_start"));
                }
                if id.is_empty() || model.is_empty() {
                    return Err(Error::new(
                        "interactions: message_start requires id and model",
                    ));
                }
                self.started = true;
                self.id = id.clone();
                self.model = model.clone();
                let mapped = self.config.map_model(model);
                Ok((
                    vec![
                        json!({"event_type":"interaction.created","interaction":{"id":self.id,"model":mapped,"status":"in_progress","object":"interaction"}}),
                    ],
                    Vec::new(),
                ))
            }
            Event::ContentBlockStart { block, index } => {
                if !self.open.is_empty() {
                    return Err(Error::new(
                        "interactions: content block started before the previous block stopped",
                    ));
                }
                if *index != self.next {
                    return Err(Error::new(format!(
                        "interactions: content block index {index}, want {}",
                        self.next
                    )));
                }
                oxa_ir::validate_block_standard_fields(block, &format!("events[{ordinal}].block"))
                    .map_err(|error| Error::new(format!("interactions: {error}")))?;
                self.signature_seen = false;
                self.block_kind = stream_block_kind(block).into();
                self.citation_lossed = false;
                let mut start_losses = Vec::new();
                let mut initial: Option<Value> = None;
                match block {
                    Block::Text {
                        text,
                        citations,
                        signature,
                        phase,
                        ..
                    } => {
                        self.open = "model_output".into();
                        self.signature = signature.clone();
                        start_losses.extend(oxa_ir::phase_omissions(
                            &format!("events[{ordinal}].block.phase"),
                            phase.as_deref(),
                        ));
                        if citations.as_ref().is_some_and(|items| !items.is_empty()) {
                            start_losses.push(citation_loss());
                            self.citation_lossed = true;
                        }
                        if !text.is_empty() {
                            initial = Some(
                                json!({"event_type":"step.delta","index":self.wire_next,"delta":{"type":"text","text":text}}),
                            );
                        }
                    }
                    Block::Thinking {
                        thinking,
                        signature,
                        kind,
                        ..
                    } => {
                        self.open = "thought".into();
                        self.signature = signature.clone();
                        start_losses.extend(oxa_ir::thinking_kind_omissions(
                            &format!("events[{ordinal}].block.kind"),
                            kind.as_deref(),
                        ));
                        if !thinking.is_empty() {
                            initial = Some(
                                json!({"event_type":"step.delta","index":self.wire_next,"delta":{"type":"thought_summary","content":{"type":"text","text":thinking}}}),
                            );
                        }
                    }
                    Block::ToolUse {
                        id,
                        name,
                        signature,
                        input,
                        ..
                    } => {
                        if id.is_empty() || name.is_empty() {
                            return Err(Error::new(
                                "interactions: tool block requires id and name",
                            ));
                        }
                        match serde_json::from_str::<Value>(input) {
                            Ok(Value::Object(_)) => {}
                            _ => {
                                return Err(Error::new(
                                    "interactions: tool input must be a JSON object",
                                ));
                            }
                        }
                        self.tool_input = input.clone();
                        self.fragments.clear();
                        self.open = "function_call".into();
                        self.signature = signature.clone();
                        self.call_blocks_seen = true;
                        return Ok((
                            vec![
                                json!({"event_type":"step.start","index":self.wire_next,"step":{"type":"function_call","id":id,"name":name,"arguments":{}}}),
                            ],
                            Vec::new(),
                        ));
                    }
                    Block::CompactionItem {
                        encrypted_content, ..
                    } => {
                        if encrypted_content.is_empty() {
                            return Err(Error::new(
                                "interactions: compaction item encrypted_content is required",
                            ));
                        }
                        self.open = "drop".into();
                        self.block_kind = "other".into();
                        return Ok((
                            Vec::new(),
                            vec![loss(
                                &format!("events[{ordinal}].block"),
                                "type",
                                LossReason::UnsupportedSemantic,
                                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
                            )],
                        ));
                    }
                    Block::CustomToolUse { input, .. } => {
                        self.custom_input = input.clone();
                        self.fragments.clear();
                        self.open = "drop".into();
                        self.call_blocks_seen = true;
                        return Ok((
                            Vec::new(),
                            vec![loss(
                                "block",
                                "type",
                                LossReason::UnsupportedSemantic,
                                "Interactions has no representation for this block",
                            )],
                        ));
                    }
                    _ => {
                        self.open = "drop".into();
                        if self.block_kind == "apply_patch" {
                            self.call_blocks_seen = true;
                        }
                        return Ok((
                            Vec::new(),
                            vec![loss(
                                "block",
                                "type",
                                LossReason::UnsupportedSemantic,
                                "Interactions has no representation for this block",
                            )],
                        ));
                    }
                }
                let mut events = vec![
                    json!({"event_type":"step.start","index":self.wire_next,"step":{"type":self.open}}),
                ];
                if let Some(delta) = initial {
                    events.push(delta);
                }
                Ok((events, start_losses))
            }
            Event::ContentBlockDelta { index, delta } => {
                if self.open.is_empty() || *index != self.next {
                    return Err(Error::new("interactions: delta does not match open block"));
                }
                if !delta_fits_block(&self.block_kind, delta) {
                    return Err(Error::new(
                        "interactions: delta type does not match the open block",
                    ));
                }
                if self.open == "drop" {
                    if self.block_kind == "custom" {
                        match delta {
                            Delta::CustomToolInputDelta { text } => {
                                self.fragments.push(text.clone());
                            }
                            _ => {
                                return Err(Error::new(
                                    "interactions: delta type does not match the open block",
                                ));
                            }
                        }
                    }
                    return Ok((Vec::new(), Vec::new()));
                }
                if self.signature_seen {
                    return Err(Error::new("interactions: delta after signature"));
                }
                let payload = match delta {
                    Delta::TextDelta { text } => json!({"type":"text","text":text}),
                    Delta::ThinkingDelta { text } => {
                        json!({"type":"thought_summary","content":{"type":"text","text":text}})
                    }
                    Delta::SignatureDelta { signature } => {
                        if signature.is_empty() {
                            return Err(Error::new(
                                "interactions: signature delta requires a non-empty signature",
                            ));
                        }
                        self.signature = None;
                        self.signature_seen = true;
                        if self.open == "function_call" {
                            self.signature_pending = Some(signature.clone());
                            return Ok((Vec::new(), Vec::new()));
                        }
                        json!({"type":"thought_signature","signature":signature})
                    }
                    Delta::InputJsonDelta { partial_json } => {
                        self.fragments.push(partial_json.clone());
                        json!({"type":"arguments_delta","arguments":partial_json})
                    }
                    Delta::CitationDelta { .. } => {
                        if self.citation_lossed {
                            return Ok((Vec::new(), Vec::new()));
                        }
                        self.citation_lossed = true;
                        return Ok((Vec::new(), vec![citation_loss()]));
                    }
                    _ => {
                        return Err(Error::new(
                            "interactions: unsupported delta for the open block",
                        ));
                    }
                };
                Ok((
                    vec![json!({"event_type":"step.delta","index":self.wire_next,"delta":payload})],
                    Vec::new(),
                ))
            }
            Event::ContentBlockStop { index } => {
                if self.open.is_empty() || *index != self.next {
                    return Err(Error::new("interactions: stop does not match open block"));
                }
                if self.open == "drop" {
                    if self.block_kind == "custom"
                        && !self.fragments.is_empty()
                        && self.fragments.concat() != self.custom_input
                    {
                        return Err(Error::new(
                            "interactions: custom tool input does not match delta fragments",
                        ));
                    }
                    self.next += 1;
                    self.open.clear();
                    self.block_kind.clear();
                    self.citation_lossed = false;
                    self.signature = None;
                    self.signature_seen = false;
                    self.custom_input.clear();
                    self.fragments.clear();
                    return Ok((Vec::new(), Vec::new()));
                }
                let mut events = Vec::new();
                if self.open == "function_call" {
                    self.calls += 1;
                    if !self.fragments.is_empty() && self.fragments.concat() != self.tool_input {
                        return Err(Error::new(
                            "interactions: tool input does not match delta fragments",
                        ));
                    }
                    if self.fragments.is_empty() {
                        events.push(json!({"event_type":"step.delta","index":self.wire_next,"delta":{"type":"arguments_delta","arguments":self.tool_input}}));
                    }
                }
                if let Some(signature) = self.signature.take().filter(|s| !s.is_empty()) {
                    events.push(json!({"event_type":"step.delta","index":self.wire_next,"delta":{"type":"thought_signature","signature":signature}}));
                }
                if let Some(signature) = self.signature_pending.take().filter(|s| !s.is_empty()) {
                    events.push(json!({"event_type":"step.delta","index":self.wire_next,"delta":{"type":"thought_signature","signature":signature}}));
                }
                events.push(json!({"event_type":"step.stop","index":self.wire_next}));
                self.next += 1;
                self.wire_next += 1;
                self.open.clear();
                self.block_kind.clear();
                self.citation_lossed = false;
                self.signature_seen = false;
                Ok((events, Vec::new()))
            }
            Event::MessageDelta {
                stop_reason,
                usage,
                resumption,
                ..
            } => {
                if !self.open.is_empty() {
                    return Err(Error::new("interactions: message_delta with an open block"));
                }
                if self.finished {
                    return Err(Error::new("interactions: duplicate message_delta"));
                }
                validate_usage(usage).map_err(|error| Error::new(error.to_string()))?;
                let resumption_loss = resumption.as_ref().map(|_| {
                    loss(
                        "stop_details.resumption",
                        "resumption",
                        LossReason::UnsupportedSemantic,
                        oxa_ir::RESUMPTION_LOSS_DETAIL,
                    )
                });
                if let Some(terminal) = terminal {
                    validate_terminal(terminal, *stop_reason)
                        .map_err(|error| Error::new(error.to_string()))?;
                    match terminal.category {
                        TerminalCategory::Completed => {}
                        TerminalCategory::RequiresAction => {
                            if !self.call_blocks_seen {
                                return Err(Error::new(
                                    "interactions: requires_action terminal has no call block",
                                ));
                            }
                            if self.calls == 0 {
                                self.finished = true;
                                let mut losses = vec![terminal_not_encodable_loss(terminal)];
                                if let Some(l) = resumption_loss.clone() {
                                    losses.push(l);
                                }
                                return Ok((Vec::new(), losses));
                            }
                        }
                        TerminalCategory::Failed
                        | TerminalCategory::Cancelled
                        | TerminalCategory::Incomplete
                        | TerminalCategory::BudgetExceeded => {
                            let status = if terminal.category == TerminalCategory::BudgetExceeded {
                                "incomplete"
                            } else {
                                terminal.category.as_str()
                            };
                            self.finished = true;
                            let mut losses = usage_losses(usage);
                            if let Some(l) = resumption_loss.clone() {
                                losses.push(l);
                            }
                            return Ok((vec![self.completed_event(status, usage)], losses));
                        }
                        TerminalCategory::Refusal => {
                            self.finished = true;
                            let mut losses = vec![terminal_not_encodable_loss(terminal)];
                            if let Some(l) = resumption_loss.clone() {
                                losses.push(l);
                            }
                            return Ok((Vec::new(), losses));
                        }
                    }
                }
                let status = match stop_reason {
                    StopReason::ToolUse => {
                        if self.calls == 0 {
                            return Err(Error::new(
                                "interactions: tool_use stream has no function call",
                            ));
                        }
                        "requires_action"
                    }
                    StopReason::EndTurn => {
                        if self.calls > 0 {
                            return Err(Error::new(
                                "interactions: end_turn stream contains a function call",
                            ));
                        }
                        "completed"
                    }
                    other => {
                        return Err(Error::new(format!(
                            "interactions: stop reason {other:?} cannot be encoded"
                        )));
                    }
                };
                oxa_ir::validate_usage(usage)
                    .map_err(|error| Error::new(format!("interactions: {error}")))?;
                self.finished = true;
                let mut losses = usage_losses(usage);
                if let Some(l) = resumption_loss {
                    losses.push(l);
                }
                Ok((vec![self.completed_event(status, usage)], losses))
            }
            Event::MessageDone {} => {
                if !self.finished {
                    return Err(Error::new(
                        "interactions: message_done before message_delta",
                    ));
                }
                self.done = true;
                Ok((Vec::new(), Vec::new()))
            }
        }
    }

    fn completed_event(&self, status: &str, usage: &Usage) -> Value {
        json!({
            "event_type": "interaction.completed",
            "interaction": {
                "id": self.id,
                "status": status,
                "usage": {
                    "total_input_tokens": usage.input_tokens,
                    "total_output_tokens": usage.output_tokens,
                }
            }
        })
    }
}
