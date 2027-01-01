//! Chat Completions streaming encoder: converts IR events into chunks (IR → face).

use oxa_ir::{
    Block, Delta, Event, Loss, LossReason, Terminal, TerminalCategory, terminal_not_encodable_loss,
    validate_terminal,
};

use crate::config::Config;
use crate::encode::{encode_finish_reason, validate_usage};
use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    ChoiceDelta, Chunk, CompletionTokensDetailsWire, CustomCallWire, DeltaPayload, FunctionDelta,
    OBJECT_CHAT_COMPLETION_CHUNK, ROLE_ASSISTANT, TOOL_TYPE_CUSTOM, TOOL_TYPE_FUNCTION,
    ToolCallDelta, UsageWire,
};

#[derive(Copy, Clone, PartialEq, Eq)]
enum StreamBlockKind {
    Text,
    Thinking,
    Redacted,
    Tool,
    CustomTool,
    Custom,
    Atomic,
}

struct StreamEncodeBlock {
    kind: StreamBlockKind,
    index: i64,
    tool_id: String,
    tool_name: String,
    tool_input: String,
    fragments: Vec<String>,
    native_index: usize,
    tool_started: bool,
    citation_loss_seen: bool,
}

/// Incrementally converts an IR event stream into Chat Completions chunks.
pub struct StreamEncoder {
    config: Config,
    id: String,
    model: String,
    started: bool,
    active: Option<StreamEncodeBlock>,
    next_ir_index: i64,
    next_native_tool: usize,
    tool_seen: bool,
    custom_seen: bool,
    call_blocks_seen: bool,
    ordering_degrade: bool,
    pending_tools: Vec<Chunk>,
    finished: bool,
    done: bool,
    event_ordinal: usize,
    part_signature_reported: bool,
    part_signature_delta_seen: bool,
    tool_signature: Option<String>,
    tool_signature_emitted: bool,
    // Deferred unmapped-field losses for omitted tool signatures (default
    // output); emitted with the next returned result.
    deferred_losses: Vec<Loss>,
}

impl StreamEncoder {
    /// Creates a new encoder for an event stream.
    pub fn new(config: &Config) -> Self {
        StreamEncoder {
            config: config.clone(),
            id: String::new(),
            model: String::new(),
            started: false,
            active: None,
            next_ir_index: 0,
            next_native_tool: 0,
            tool_seen: false,
            custom_seen: false,
            call_blocks_seen: false,
            ordering_degrade: false,
            pending_tools: Vec::new(),
            finished: false,
            done: false,
            event_ordinal: 0,
            part_signature_reported: false,
            part_signature_delta_seen: false,
            tool_signature: None,
            tool_signature_emitted: false,
            deferred_losses: Vec::new(),
        }
    }

    fn queue_tool_signature(&mut self, signature: &str, ordinal: usize) {
        // A block-start signature is authoritative; a later SignatureDelta is
        // absorbed so the rendered signature never depends on argument chunking.
        // Default output omits signatures with a deferred unmapped-field loss;
        // only gemini-compat output renders extra_content.
        if signature.is_empty() || self.tool_signature.is_some() {
            return;
        }
        if !self.config.gemini_compat_output {
            if self.tool_signature_emitted {
                return;
            }
            self.tool_signature_emitted = true;
            self.deferred_losses.push(loss(
                format!("events[{ordinal}].delta"),
                "signature",
                LossReason::UnmappedField,
                "Chat Completions carries no signature field on text content parts or tool_calls; enable gemini_compat_output to render extra_content (N-CC-18)",
            ));
            return;
        }
        let tool_started = self.active.as_ref().is_some_and(|a| a.tool_started);
        if !tool_started {
            // No declaration emitted yet: attach to the first synthesized delta.
            self.tool_signature = Some(signature.to_string());
            return;
        }
        if self.tool_signature_emitted {
            return;
        }
        self.tool_signature_emitted = true;
        let native_index = self.active.as_ref().map(|a| a.native_index).unwrap_or(0);
        let call = ToolCallDelta {
            index: native_index,
            id: None,
            kind: None,
            function: None,
            custom: None,
            extra_content: Some(extra_content_for(signature)),
        };
        self.pending_tools.push(Chunk {
            id: self.id.clone(),
            object: OBJECT_CHAT_COMPLETION_CHUNK.to_string(),
            created: 0,
            model: self.model.clone(),
            choices: vec![ChoiceDelta {
                index: 0,
                delta: DeltaPayload {
                    tool_calls: Some(vec![call]),
                    ..Default::default()
                },
                finish_reason: None,
            }],
            usage: None,
        });
    }

    /// Pushes one IR event and returns the chunks and losses it produces.
    pub fn apply(&mut self, ev: &Event) -> Result<(Vec<Chunk>, Vec<Loss>), Error> {
        self.apply_with_terminal(ev, None)
    }

    /// Pushes one IR event with an optional non-document terminal companion on
    /// the final `MessageDelta`.
    pub fn apply_with_terminal(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<Chunk>, Vec<Loss>), Error> {
        if let (
            Event::MessageDelta {
                stop_reason, usage, ..
            },
            Some(terminal),
        ) = (ev, terminal)
        {
            validate_usage(usage)?;
            validate_terminal(terminal, *stop_reason)
                .map_err(|error| Error::new(error.to_string()))?;
            if terminal.category == TerminalCategory::RequiresAction && !self.call_blocks_seen {
                return Err(Error::new(
                    "chatcompletions: requires_action terminal has no call block",
                ));
            }
        }
        let before = self.event_ordinal;
        let mut result = match self.apply_inner(ev, terminal) {
            Ok(result) => result,
            Err(error) => {
                self.event_ordinal = before;
                return Err(error);
            }
        };
        result.1.extend(std::mem::take(&mut self.deferred_losses));
        Ok(result)
    }

    fn apply_inner(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<Chunk>, Vec<Loss>), Error> {
        if self.done || (self.finished && !matches!(ev, Event::MessageDone {})) {
            return Err(Error::new(
                "chatcompletions: event applied after stream termination",
            ));
        }

        let ordinal = self.event_ordinal;
        self.event_ordinal += 1;

        match ev {
            Event::MessageStart { id, model } => {
                if self.started {
                    return Err(Error::new("chatcompletions: duplicate MessageStart"));
                }
                self.started = true;
                self.id = id.clone();
                self.model = self.config.map_model(model);
                Ok((
                    vec![self.chunk(DeltaPayload {
                        role: ROLE_ASSISTANT.to_string(),
                        ..Default::default()
                    })],
                    Vec::new(),
                ))
            }
            Event::ContentBlockStart { index, block } => {
                if !self.started || self.active.is_some() {
                    return Err(Error::new(
                        "chatcompletions: ContentBlockStart out of grammar order",
                    ));
                }
                if *index != self.next_ir_index {
                    return Err(Error::new(format!(
                        "chatcompletions: ContentBlockStart index {}, want {}",
                        index, self.next_ir_index
                    )));
                }
                oxa_ir::validate_block_standard_fields(block, &format!("events[{ordinal}].block"))
                    .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
                self.next_ir_index += 1;
                self.part_signature_reported = false;
                self.part_signature_delta_seen = false;
                self.tool_signature = None;
                self.tool_signature_emitted = false;
                self.deferred_losses.clear();
                match block {
                    Block::Text {
                        text,
                        citations,
                        signature,
                        phase,
                        ..
                    } => {
                        if self.tool_seen {
                            self.ordering_degrade = true;
                        }
                        let mut start_losses = Vec::new();
                        if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                            self.part_signature_reported = true;
                            start_losses.push(loss(format!("events[{ordinal}].block"), "signature", LossReason::UnmappedField, "Chat Completions carries no signature field on content parts or tool_calls"));
                        }
                        start_losses.extend(oxa_ir::phase_omissions(
                            &format!("events[{ordinal}].block.phase"),
                            phase.as_deref(),
                        ));
                        let mut citation_loss_seen = false;
                        if let Some(cites) = citations
                            && !cites.is_empty()
                        {
                            citation_loss_seen = true;
                            start_losses.push(loss(
                                format!("events[{ordinal}].block.citations"),
                                "citations",
                                LossReason::UnsupportedSemantic,
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                            ));
                        }
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::Text,
                            index: *index,
                            tool_id: String::new(),
                            tool_name: String::new(),
                            tool_input: String::new(),
                            fragments: Vec::new(),
                            native_index: 0,
                            tool_started: false,
                            citation_loss_seen,
                        });
                        let value = if text.is_empty() {
                            Vec::new()
                        } else {
                            vec![self.chunk(DeltaPayload {
                                content: Some(text.clone()),
                                ..Default::default()
                            })]
                        };
                        Ok((value, start_losses))
                    }
                    Block::RedactedThinking { .. }
                    | Block::EncryptedContent { .. }
                    | Block::WebSearchCall { .. } => {
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::Redacted,
                            index: *index,
                            tool_id: String::new(),
                            tool_name: String::new(),
                            tool_input: String::new(),
                            fragments: Vec::new(),
                            native_index: 0,
                            tool_started: false,
                            citation_loss_seen: false,
                        });
                        let detail = if matches!(block, Block::WebSearchCall { .. }) {
                            "Responses web_search_call has no Chat Completions equivalent"
                        } else if matches!(block, Block::EncryptedContent { .. }) {
                            oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL
                        } else {
                            "anthropic encrypted thinking replay state; the target face cannot preserve this block"
                        };
                        let l = loss(
                            format!("events[{ordinal}].block"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            detail,
                        );
                        Ok((Vec::new(), vec![l]))
                    }
                    Block::Thinking {
                        thinking,
                        signature,
                        kind,
                        ..
                    } => {
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::Thinking,
                            index: *index,
                            tool_id: String::new(),
                            tool_name: String::new(),
                            tool_input: String::new(),
                            fragments: Vec::new(),
                            native_index: 0,
                            tool_started: false,
                            citation_loss_seen: false,
                        });
                        let mut losses = Vec::new();
                        if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                            self.part_signature_reported = true;
                            losses.push(loss(
                                format!("events[{ordinal}].block"),
                                "signature",
                                LossReason::UnmappedField,
                                "Chat Completions carries no signature field on content parts or tool_calls",
                            ));
                        }
                        losses.extend(oxa_ir::thinking_kind_omissions(
                            &format!("events[{ordinal}].block.kind"),
                            kind.as_deref(),
                        ));
                        let value = if thinking.is_empty() {
                            Vec::new()
                        } else {
                            vec![self.chunk(DeltaPayload {
                                reasoning_content: Some(thinking.clone()),
                                ..Default::default()
                            })]
                        };
                        Ok((value, losses))
                    }
                    Block::ToolUse {
                        id,
                        name,
                        input,
                        signature,
                        ..
                    } => {
                        if id.is_empty() || name.is_empty() {
                            return Err(Error::new(
                                "chatcompletions: ToolUseBlock requires nonempty ID and name",
                            ));
                        }
                        let native_index = self.next_native_tool;
                        self.next_native_tool += 1;
                        self.tool_seen = true;
                        self.call_blocks_seen = true;
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::Tool,
                            index: *index,
                            tool_id: id.clone(),
                            tool_name: name.clone(),
                            tool_input: input.clone(),
                            fragments: Vec::new(),
                            native_index,
                            tool_started: false,
                            citation_loss_seen: false,
                        });
                        self.tool_signature = signature.clone().filter(|s| !s.is_empty());
                        if self.tool_signature.is_some() && !self.config.gemini_compat_output {
                            self.deferred_losses.push(loss(
                                format!("events[{ordinal}].block"),
                                "signature",
                                LossReason::UnmappedField,
                                "Chat Completions carries no signature field on text content parts or tool_calls; enable gemini_compat_output to render extra_content (N-CC-18)",
                            ));
                        }
                        Ok((Vec::new(), Vec::new()))
                    }
                    Block::CustomToolUse {
                        id, name, input, ..
                    } => {
                        if id.is_empty() || name.is_empty() {
                            return Err(Error::new(
                                "chatcompletions: CustomToolUse requires nonempty ID and name",
                            ));
                        }
                        let native_index = self.next_native_tool;
                        self.next_native_tool += 1;
                        self.tool_seen = true;
                        self.call_blocks_seen = true;
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::CustomTool,
                            index: *index,
                            tool_id: id.clone(),
                            tool_name: name.clone(),
                            tool_input: input.clone(),
                            fragments: Vec::new(),
                            native_index,
                            tool_started: false,
                            citation_loss_seen: false,
                        });
                        Ok((Vec::new(), Vec::new()))
                    }
                    Block::ApplyPatchToolUse { .. } | Block::ApplyPatchToolResult { .. } => {
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::Atomic,
                            index: *index,
                            tool_id: String::new(),
                            tool_name: String::new(),
                            tool_input: String::new(),
                            fragments: Vec::new(),
                            native_index: 0,
                            tool_started: false,
                            citation_loss_seen: false,
                        });
                        self.custom_seen = true;
                        if matches!(block, Block::ApplyPatchToolUse { .. }) {
                            self.call_blocks_seen = true;
                        }
                        let loss_detail = if matches!(block, Block::ApplyPatchToolUse { .. }) {
                            "apply_patch tools are not implemented by this profile"
                        } else {
                            "apply_patch tool results are not implemented by this profile"
                        };
                        Ok((
                            Vec::new(),
                            vec![loss(
                                format!("events[{ordinal}].block"),
                                "type",
                                LossReason::UnsupportedSemantic,
                                loss_detail,
                            )],
                        ))
                    }
                    Block::CompactionItem { .. }
                    | Block::ServerToolUse { .. }
                    | Block::WebSearchToolResult { .. } => {
                        self.active = Some(StreamEncodeBlock {
                            kind: StreamBlockKind::Atomic,
                            index: *index,
                            tool_id: String::new(),
                            tool_name: String::new(),
                            tool_input: String::new(),
                            fragments: Vec::new(),
                            native_index: 0,
                            tool_started: false,
                            citation_loss_seen: false,
                        });
                        let detail = if matches!(block, Block::CompactionItem { .. }) {
                            oxa_ir::COMPACTION_ITEM_LOSS_DETAIL
                        } else {
                            oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL
                        };
                        Ok((
                            Vec::new(),
                            vec![loss(
                                format!("events[{ordinal}].block"),
                                "type",
                                LossReason::UnsupportedSemantic,
                                detail,
                            )],
                        ))
                    }
                    _ => Err(Error::new(
                        "chatcompletions: ContentBlockStart carries unsupported block",
                    )),
                }
            }
            Event::ContentBlockDelta { index, delta } => {
                // A tool-block signature is rendered as extra_content, not a loss.
                if let Delta::SignatureDelta { signature } = delta
                    && self
                        .active
                        .as_ref()
                        .is_some_and(|a| a.index == *index && a.kind == StreamBlockKind::Tool)
                {
                    if self.part_signature_delta_seen {
                        return Err(Error::new("chatcompletions: duplicate signature_delta"));
                    }
                    self.part_signature_delta_seen = true;
                    self.queue_tool_signature(signature, ordinal);
                    return Ok((Vec::new(), Vec::new()));
                }
                let Some(active) = &mut self.active else {
                    return Err(Error::new(
                        "chatcompletions: ContentBlockDelta out of grammar order",
                    ));
                };
                if *index != active.index {
                    return Err(Error::new(
                        "chatcompletions: ContentBlockDelta out of grammar order",
                    ));
                }
                if matches!(
                    active.kind,
                    StreamBlockKind::Text | StreamBlockKind::Tool | StreamBlockKind::Thinking
                ) {
                    if matches!(delta, Delta::SignatureDelta { .. }) {
                        if self.part_signature_delta_seen {
                            return Err(Error::new("chatcompletions: duplicate signature_delta"));
                        }
                        self.part_signature_delta_seen = true;
                        if self.part_signature_reported {
                            return Ok((Vec::new(), Vec::new()));
                        }
                        self.part_signature_reported = true;
                        return Ok((
                            Vec::new(),
                            vec![loss(
                                format!("events[{ordinal}].delta"),
                                "signature",
                                LossReason::UnmappedField,
                                "Chat Completions carries no signature field on content parts or tool_calls",
                            )],
                        ));
                    }
                    if self.part_signature_delta_seen {
                        return Err(Error::new(
                            "chatcompletions: content delta after signature_delta",
                        ));
                    }
                }
                match active.kind {
                    StreamBlockKind::Atomic => Err(Error::new(
                        "chatcompletions: atomic block does not accept deltas",
                    )),
                    StreamBlockKind::Redacted => Err(Error::new(
                        "chatcompletions: RedactedThinkingBlock received unexpected delta",
                    )),
                    StreamBlockKind::Custom => Err(Error::new(
                        "chatcompletions: custom block does not accept deltas",
                    )),
                    StreamBlockKind::CustomTool => {
                        let Delta::CustomToolInputDelta { text } = delta else {
                            return Err(Error::new(
                                "chatcompletions: CustomToolUseBlock received non-custom-input delta",
                            ));
                        };
                        active.fragments.push(text.clone());
                        let chunk =
                            make_custom_tool_argument_chunk(&self.id, &self.model, active, text);
                        self.pending_tools.push(chunk);
                        Ok((Vec::new(), Vec::new()))
                    }
                    StreamBlockKind::Text => match delta {
                        Delta::TextDelta { text } => Ok((
                            vec![self.chunk(DeltaPayload {
                                content: Some(text.clone()),
                                ..Default::default()
                            })],
                            Vec::new(),
                        )),
                        Delta::CitationDelta { .. } => {
                            if !active.citation_loss_seen {
                                active.citation_loss_seen = true;
                                let l = loss(
                                    format!("events[{ordinal}].delta.citation"),
                                    "citations",
                                    LossReason::UnsupportedSemantic,
                                    "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                                );
                                Ok((Vec::new(), vec![l]))
                            } else {
                                Ok((Vec::new(), Vec::new()))
                            }
                        }
                        _ => Err(Error::new(
                            "chatcompletions: TextBlock received non-text delta",
                        )),
                    },
                    StreamBlockKind::Thinking => match delta {
                        Delta::ThinkingDelta { text } => Ok((
                            vec![self.chunk(DeltaPayload {
                                reasoning_content: Some(text.clone()),
                                ..Default::default()
                            })],
                            Vec::new(),
                        )),
                        _ => Err(Error::new(
                            "chatcompletions: ThinkingBlock received a non-thinking delta",
                        )),
                    },
                    StreamBlockKind::Tool => {
                        let Delta::InputJsonDelta { partial_json } = delta else {
                            return Err(Error::new(
                                "chatcompletions: ToolUseBlock received non-input-json delta",
                            ));
                        };
                        active.fragments.push(partial_json.clone());
                        let extra = if self.config.gemini_compat_output
                            && !active.tool_started
                            && !self.tool_signature_emitted
                        {
                            self.tool_signature.clone()
                        } else {
                            None
                        };
                        if extra.is_some() {
                            self.tool_signature_emitted = true;
                        }
                        let chunk = make_tool_argument_chunk(
                            &self.id,
                            &self.model,
                            active,
                            partial_json,
                            extra.as_deref(),
                        );
                        self.pending_tools.push(chunk);
                        Ok((Vec::new(), Vec::new()))
                    }
                }
            }
            Event::ContentBlockStop { index } => {
                let Some(active) = self.active.take() else {
                    return Err(Error::new(
                        "chatcompletions: ContentBlockStop out of grammar order",
                    ));
                };
                if *index != active.index {
                    return Err(Error::new(
                        "chatcompletions: ContentBlockStop out of grammar order",
                    ));
                }
                if active.kind == StreamBlockKind::Custom
                    || active.kind == StreamBlockKind::Atomic
                    || active.kind == StreamBlockKind::Redacted
                {
                    return Ok((Vec::new(), Vec::new()));
                }
                if active.kind == StreamBlockKind::CustomTool {
                    let mut act = active;
                    if act.fragments.is_empty() {
                        let full = act.tool_input.clone();
                        act.fragments.push(full.clone());
                        let chunk =
                            make_custom_tool_argument_chunk(&self.id, &self.model, &mut act, &full);
                        self.pending_tools.push(chunk);
                    }
                    if act.fragments.concat() != act.tool_input {
                        return Err(Error::new(
                            "chatcompletions: CustomToolUseBlock input does not equal custom input deltas",
                        ));
                    }
                    return Ok((Vec::new(), Vec::new()));
                }
                if active.kind == StreamBlockKind::Tool {
                    let mut act = active;
                    if act.fragments.is_empty() {
                        // Synthesize native argument delta
                        let full = act.tool_input.clone();
                        act.fragments.push(full.clone());
                        let extra = if self.config.gemini_compat_output
                            && !act.tool_started
                            && !self.tool_signature_emitted
                        {
                            self.tool_signature.clone()
                        } else {
                            None
                        };
                        if extra.is_some() {
                            self.tool_signature_emitted = true;
                        }
                        let chunk = make_tool_argument_chunk(
                            &self.id,
                            &self.model,
                            &mut act,
                            &full,
                            extra.as_deref(),
                        );
                        self.pending_tools.push(chunk);
                    }
                    if act.fragments.concat() != act.tool_input {
                        return Err(Error::new(
                            "chatcompletions: ToolUseBlock input does not equal concatenated InputJSONDelta fragments",
                        ));
                    }
                }
                Ok((Vec::new(), Vec::new()))
            }
            Event::MessageDelta {
                stop_reason,
                usage,
                resumption,
                ..
            } => {
                if !self.started || self.active.is_some() {
                    return Err(Error::new(
                        "chatcompletions: MessageDelta out of grammar order",
                    ));
                }
                validate_usage(usage)?;
                if let Some(terminal) = terminal {
                    let supported = matches!(
                        terminal.category,
                        TerminalCategory::Completed | TerminalCategory::Refusal
                    ) || (terminal.category == TerminalCategory::RequiresAction
                        && self.tool_seen);
                    if !supported {
                        self.finished = true;
                        return Ok((Vec::new(), vec![terminal_not_encodable_loss(terminal)]));
                    }
                }
                let total_tokens = usage
                    .input_tokens
                    .checked_add(usage.output_tokens)
                    .ok_or_else(|| {
                        Error::new("chatcompletions: derived total_tokens exceeds int64")
                    })?;
                let effective_stop =
                    if *stop_reason == oxa_ir::StopReason::ToolUse && !self.tool_seen {
                        oxa_ir::StopReason::EndTurn
                    } else {
                        *stop_reason
                    };
                let (finish, finish_loss) = encode_finish_reason(effective_stop)?;
                let mut losses = Vec::new();
                if *stop_reason == oxa_ir::StopReason::ToolUse
                    && !self.tool_seen
                    && self.custom_seen
                {
                    losses.push(loss(
                        "stop_reason",
                        "stop_reason",
                        LossReason::Degraded,
                        "custom tool calls were dropped; stop_reason was degraded to end_turn",
                    ));
                }
                if let Some(l) = finish_loss {
                    losses.push(l);
                }
                if resumption.is_some() {
                    losses.push(loss(
                        "stop_details.resumption",
                        "resumption",
                        LossReason::UnsupportedSemantic,
                        oxa_ir::RESUMPTION_LOSS_DETAIL,
                    ));
                }
                if self.ordering_degrade {
                    losses.push(loss(
                        "events",
                        "ordering",
                        LossReason::Degraded,
                        "N-S-10: the text block after a tool block is normalized ahead of the tool calls; IR source order is not preserved",
                    ));
                }
                let (prompt_details, detail_losses) =
                    crate::encode::encode_prompt_tokens_details(usage);
                losses.extend(detail_losses);
                self.finished = true;
                let mut chunks = std::mem::take(&mut self.pending_tools);
                chunks.push(Chunk {
                    id: self.id.clone(),
                    object: OBJECT_CHAT_COMPLETION_CHUNK.to_string(),
                    created: 0,
                    model: self.model.clone(),
                    choices: vec![ChoiceDelta {
                        index: 0,
                        delta: DeltaPayload::default(),
                        finish_reason: Some(finish.to_string()),
                    }],
                    usage: Some(UsageWire {
                        prompt_tokens: usage.input_tokens,
                        completion_tokens: usage.output_tokens,
                        total_tokens,
                        prompt_tokens_details: prompt_details,
                        completion_tokens_details: usage.output_tokens_details.map(|details| {
                            CompletionTokensDetailsWire {
                                reasoning_tokens: details.reasoning_tokens,
                            }
                        }),
                    }),
                });
                Ok((chunks, losses))
            }
            Event::MessageDone {} => {
                if !self.finished {
                    return Err(Error::new(
                        "chatcompletions: MessageDone out of grammar order",
                    ));
                }
                self.done = true;
                Ok((Vec::new(), Vec::new()))
            }
        }
    }

    fn chunk(&self, delta: DeltaPayload) -> Chunk {
        Chunk {
            id: self.id.clone(),
            object: OBJECT_CHAT_COMPLETION_CHUNK.to_string(),
            created: 0,
            model: self.model.clone(),
            choices: vec![ChoiceDelta {
                index: 0,
                delta,
                finish_reason: None,
            }],
            usage: None,
        }
    }
}

fn extra_content_for(signature: &str) -> serde_json::Value {
    serde_json::json!({ "google": { "thought_signature": signature } })
}

fn make_tool_argument_chunk(
    id: &str,
    model: &str,
    block: &mut StreamEncodeBlock,
    arguments: &str,
    extra: Option<&str>,
) -> Chunk {
    let function = FunctionDelta {
        arguments: Some(arguments.to_string()),
        name: if !block.tool_started {
            Some(block.tool_name.clone())
        } else {
            None
        },
    };
    let extra_content = if !block.tool_started {
        extra.map(extra_content_for)
    } else {
        None
    };
    let call = ToolCallDelta {
        index: block.native_index,
        id: if !block.tool_started {
            Some(block.tool_id.clone())
        } else {
            None
        },
        kind: if !block.tool_started {
            Some(TOOL_TYPE_FUNCTION.to_string())
        } else {
            None
        },
        function: Some(function),
        custom: None,
        extra_content,
    };
    block.tool_started = true;
    Chunk {
        id: id.to_string(),
        object: OBJECT_CHAT_COMPLETION_CHUNK.to_string(),
        created: 0,
        model: model.to_string(),
        choices: vec![ChoiceDelta {
            index: 0,
            delta: DeltaPayload {
                tool_calls: Some(vec![call]),
                ..Default::default()
            },
            finish_reason: None,
        }],
        usage: None,
    }
}

fn make_custom_tool_argument_chunk(
    id: &str,
    model: &str,
    block: &mut StreamEncodeBlock,
    input: &str,
) -> Chunk {
    let custom = CustomCallWire {
        input: Some(input.to_string()),
        name: if !block.tool_started {
            Some(block.tool_name.clone())
        } else {
            None
        },
    };
    let call = ToolCallDelta {
        index: block.native_index,
        id: if !block.tool_started {
            Some(block.tool_id.clone())
        } else {
            None
        },
        kind: if !block.tool_started {
            Some(TOOL_TYPE_CUSTOM.to_string())
        } else {
            None
        },
        function: None,
        custom: Some(custom),
        extra_content: None,
    };
    block.tool_started = true;
    Chunk {
        id: id.to_string(),
        object: OBJECT_CHAT_COMPLETION_CHUNK.to_string(),
        created: 0,
        model: model.to_string(),
        choices: vec![ChoiceDelta {
            index: 0,
            delta: DeltaPayload {
                tool_calls: Some(vec![call]),
                ..Default::default()
            },
            finish_reason: None,
        }],
        usage: None,
    }
}
