//! Anthropic Messages streaming encoder: converts IR events into wire events (IR → face).

use oxa_ir::{
    Block, Delta, Event, Loss, LossReason, StopReason, Terminal, TerminalCategory,
    terminal_not_encodable_loss, validate_terminal, validate_usage,
};
use serde_json::value::RawValue;

use crate::config::Config;
use crate::encode::encode_stop_reason;
use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    BLOCK_TYPE_REDACTED_THINKING, BLOCK_TYPE_TEXT, BLOCK_TYPE_THINKING, BLOCK_TYPE_TOOL_USE,
    BlockWire, DELTA_TYPE_CITATIONS, DELTA_TYPE_INPUT_JSON_DELTA, DELTA_TYPE_SIGNATURE_DELTA,
    DELTA_TYPE_TEXT_DELTA, DELTA_TYPE_THINKING_DELTA, EVENT_TYPE_CONTENT_BLOCK_DELTA,
    EVENT_TYPE_CONTENT_BLOCK_START, EVENT_TYPE_CONTENT_BLOCK_STOP, EVENT_TYPE_MESSAGE_DELTA,
    EVENT_TYPE_MESSAGE_START, EVENT_TYPE_MESSAGE_STOP, MessageStartWire, ROLE_ASSISTANT,
    StreamDelta, StreamEvent, TYPE_MESSAGE, UsageWire,
};

/// Incrementally converts an IR event stream into Anthropic Messages wire events.
pub struct StreamEncoder {
    config: Config,
    id: String,
    model: String,
    started: bool,
    next_index: i64,
    next_wire_index: i64,
    open_index: i64,
    open_ir_index: i64,
    block_open: bool,
    open_tool: bool,
    open_thinking: bool,
    open_redacted: bool,
    open_custom: bool,
    open_atomic: bool,
    custom_seen: bool,
    tool_seen: bool,
    call_blocks_seen: bool,
    thinking_input: String,
    thinking_signature: Option<String>,
    thinking_parts: Vec<String>,
    signature_seen: bool,
    tool_input: String,
    tool_parts: Vec<String>,
    citation_loss_seen: bool,
    delta_seen: bool,
    done: bool,
    refused: bool,
    event_ordinal: usize,
    part_signature_reported: bool,
    part_signature_delta_seen: bool,
}

impl StreamEncoder {
    /// Creates a new encoder for an event stream.
    pub fn new(config: &Config) -> Self {
        StreamEncoder {
            config: config.clone(),
            id: String::new(),
            model: String::new(),
            started: false,
            next_index: 0,
            next_wire_index: 0,
            open_index: 0,
            open_ir_index: 0,
            block_open: false,
            open_tool: false,
            open_thinking: false,
            open_redacted: false,
            open_custom: false,
            open_atomic: false,
            custom_seen: false,
            tool_seen: false,
            call_blocks_seen: false,
            thinking_input: String::new(),
            thinking_signature: None,
            thinking_parts: Vec::new(),
            signature_seen: false,
            tool_input: String::new(),
            tool_parts: Vec::new(),
            citation_loss_seen: false,
            delta_seen: false,
            done: false,
            refused: false,
            event_ordinal: 0,
            part_signature_reported: false,
            part_signature_delta_seen: false,
        }
    }

    /// Pushes one IR event and returns the wire events and losses it produces.
    pub fn apply(&mut self, ev: &Event) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        self.apply_with_terminal(ev, None)
    }

    /// Pushes one IR event with an optional non-document terminal companion on
    /// the final `MessageDelta`.
    pub fn apply_with_terminal(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let before = self.event_ordinal;
        let result = self.apply_with_terminal_inner(ev, terminal);
        if result.is_err() {
            self.event_ordinal = before;
        }
        result
    }

    fn apply_with_terminal_inner(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if self.refused && !matches!(ev, Event::MessageDone {}) {
            return Err(Error::new("anthropic: event after a refused terminal"));
        }
        if let Event::MessageDelta {
            stop_reason, usage, ..
        } = ev
            && let Some(terminal) = terminal
        {
            validate_usage(usage).map_err(|error| Error::new(error.to_string()))?;
            validate_terminal(terminal, *stop_reason)
                .map_err(|error| Error::new(error.to_string()))?;
            if terminal.category == TerminalCategory::RequiresAction && !self.call_blocks_seen {
                return Err(Error::new(
                    "anthropic: requires_action terminal has no call block",
                ));
            }
        }
        let ordinal = self.event_ordinal;
        self.event_ordinal += 1;
        if let Event::ContentBlockDelta { index, delta } = ev
            && self.block_open
            && *index == self.open_ir_index
            && !self.open_thinking
            && !self.open_redacted
            && !self.open_custom
            && !self.open_atomic
        {
            if matches!(delta, Delta::SignatureDelta { .. }) {
                if self.part_signature_delta_seen {
                    return Err(Error::new("anthropic: duplicate signature_delta"));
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
                        "Anthropic carries no signature field on text or tool_use blocks",
                    )],
                ));
            }
            if self.part_signature_delta_seen {
                return Err(Error::new("anthropic: content delta after signature_delta"));
            }
        }
        if let Event::ContentBlockStart { block, .. } = ev {
            oxa_ir::validate_block_standard_fields(block, &format!("events[{ordinal}].block"))
                .map_err(|error| Error::new(format!("anthropic: {error}")))?;
        }
        let (events, mut losses) = self.apply_inner(ev, terminal)?;
        if let Event::ContentBlockStart { block, .. } = ev {
            self.part_signature_delta_seen = false;
            let signature = match block {
                Block::Text { signature, .. } | Block::ToolUse { signature, .. } => {
                    signature.as_ref()
                }
                _ => None,
            };
            self.part_signature_reported = signature.is_some_and(|s| !s.is_empty());
            if self.part_signature_reported {
                losses.push(loss(
                    format!("events[{ordinal}].block"),
                    "signature",
                    LossReason::UnmappedField,
                    "Anthropic carries no signature field on text or tool_use blocks",
                ));
            }
            match block {
                Block::Text { phase, .. } => losses.extend(oxa_ir::phase_omissions(
                    &format!("events[{ordinal}].block.phase"),
                    phase.as_deref(),
                )),
                Block::Thinking { kind, .. } => losses.extend(oxa_ir::thinking_kind_omissions(
                    &format!("events[{ordinal}].block.kind"),
                    kind.as_deref(),
                )),
                _ => {}
            }
        }
        Ok((events, losses))
    }

    fn apply_inner(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if self.done {
            return Err(Error::new("anthropic: event applied after MessageDone"));
        }

        match ev {
            Event::MessageStart { id, model } => {
                if self.started {
                    return Err(Error::new("anthropic: duplicate MessageStart"));
                }
                self.started = true;
                self.id = id.clone();
                self.model = self.config.map_model(model);
                Ok((
                    vec![StreamEvent {
                        kind: EVENT_TYPE_MESSAGE_START.to_string(),
                        message: Some(MessageStartWire {
                            id: self.id.clone(),
                            kind: TYPE_MESSAGE.to_string(),
                            role: ROLE_ASSISTANT.to_string(),
                            model: self.model.clone(),
                            content: Vec::new(),
                            stop_reason: None,
                            usage: Some(UsageWire {
                                input_tokens: 0,
                                output_tokens: 0,
                                ..UsageWire::default()
                            }),
                        }),
                        ..Default::default()
                    }],
                    Vec::new(),
                ))
            }
            Event::ContentBlockStart { index, block } => {
                if !self.started || self.block_open {
                    return Err(Error::new(
                        "anthropic: ContentBlockStart out of grammar order",
                    ));
                }
                if *index != self.next_index {
                    return Err(Error::new(format!(
                        "anthropic: ContentBlockStart index {}, want {}",
                        index, self.next_index
                    )));
                }
                match block {
                    Block::Text {
                        text, citations, ..
                    } => {
                        self.next_index += 1;
                        self.block_open = true;
                        self.open_tool = false;
                        self.open_thinking = false;
                        self.open_custom = false;
                        self.open_ir_index = *index;
                        self.open_index = self.next_wire_index;
                        self.next_wire_index += 1;
                        self.citation_loss_seen = false;
                        let (wire_cites, cite_losses) = if let Some(cites) = citations {
                            let (wc, cl) = crate::encode::encode_response_citations(
                                cites,
                                &format!("content[{}].citations", self.open_index),
                            )?;
                            if cl.iter().any(|l| l.field == "citations") {
                                self.citation_loss_seen = true;
                            }
                            (wc, cl)
                        } else {
                            (None, Vec::new())
                        };
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_START.to_string(),
                                index: Some(self.open_index),
                                content_block: Some(BlockWire {
                                    kind: BLOCK_TYPE_TEXT.to_string(),
                                    text: text.clone(),
                                    citations: wire_cites,
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            cite_losses,
                        ))
                    }
                    Block::Thinking {
                        thinking,
                        signature,
                        ..
                    } => {
                        self.next_index += 1;
                        self.block_open = true;
                        self.open_tool = false;
                        self.open_thinking = true;
                        self.open_redacted = false;
                        self.open_custom = false;
                        self.open_ir_index = *index;
                        self.open_index = self.next_wire_index;
                        self.next_wire_index += 1;
                        self.thinking_input = thinking.clone();
                        self.thinking_signature = signature.clone();
                        self.thinking_parts.clear();
                        self.signature_seen = false;
                        let mut events = vec![StreamEvent {
                            kind: EVENT_TYPE_CONTENT_BLOCK_START.to_string(),
                            index: Some(self.open_index),
                            content_block: Some(BlockWire {
                                kind: BLOCK_TYPE_THINKING.to_string(),
                                thinking: None,
                                ..Default::default()
                            }),
                            ..Default::default()
                        }];
                        if !thinking.is_empty() {
                            events.push(StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                                index: Some(self.open_index),
                                delta: Some(StreamDelta {
                                    kind: DELTA_TYPE_THINKING_DELTA.to_string(),
                                    thinking: Some(thinking.clone()),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            });
                            self.thinking_input.clear();
                        }
                        Ok((events, Vec::new()))
                    }
                    Block::RedactedThinking { data, .. } => {
                        self.next_index += 1;
                        self.block_open = true;
                        self.open_tool = false;
                        self.open_thinking = false;
                        self.open_custom = false;
                        self.open_atomic = false;
                        self.open_redacted = true;
                        self.open_ir_index = *index;
                        self.open_index = self.next_wire_index;
                        self.next_wire_index += 1;
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_START.to_string(),
                                index: Some(self.open_index),
                                content_block: Some(BlockWire {
                                    kind: BLOCK_TYPE_REDACTED_THINKING.to_string(),
                                    data: Some(data.clone()),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Block::ToolUse {
                        id, name, input, ..
                    } => {
                        if id.is_empty() {
                            return Err(Error::new(
                                "anthropic: ContentBlockStart tool_use id is required",
                            ));
                        }
                        if name.is_empty() {
                            return Err(Error::new(
                                "anthropic: ContentBlockStart tool_use name is required",
                            ));
                        }
                        self.next_index += 1;
                        self.block_open = true;
                        self.open_tool = true;
                        self.open_thinking = false;
                        self.open_custom = false;
                        self.tool_seen = true;
                        self.call_blocks_seen = true;
                        self.open_ir_index = *index;
                        self.open_index = self.next_wire_index;
                        self.next_wire_index += 1;
                        self.tool_input = input.clone();
                        self.tool_parts.clear();
                        let empty_object = RawValue::from_string("{}".to_string())
                            .expect("empty JSON object is valid");
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_START.to_string(),
                                index: Some(self.open_index),
                                content_block: Some(BlockWire {
                                    kind: BLOCK_TYPE_TOOL_USE.to_string(),
                                    id: id.clone(),
                                    name: name.clone(),
                                    input: Some(empty_object),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Block::CustomToolUse {
                        id, name, input, ..
                    } => {
                        if id.is_empty() {
                            return Err(Error::new(
                                "anthropic: ContentBlockStart custom_tool_use id is required",
                            ));
                        }
                        if name.is_empty() {
                            return Err(Error::new(
                                "anthropic: ContentBlockStart custom_tool_use name is required",
                            ));
                        }
                        self.next_index += 1;
                        self.block_open = true;
                        self.open_tool = false;
                        self.open_thinking = false;
                        self.open_custom = true;
                        self.open_atomic = false;
                        self.tool_seen = true;
                        self.call_blocks_seen = true;
                        self.open_ir_index = *index;
                        self.open_index = self.next_wire_index;
                        self.next_wire_index += 1;
                        self.tool_input = input.clone();
                        self.tool_parts.clear();
                        let empty_object = RawValue::from_string("{}".to_string())
                            .expect("empty JSON object is valid");
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_START.to_string(),
                                index: Some(self.open_index),
                                content_block: Some(BlockWire {
                                    kind: BLOCK_TYPE_TOOL_USE.to_string(),
                                    id: id.clone(),
                                    name: name.clone(),
                                    input: Some(empty_object),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Block::WebSearchCall { .. }
                    | Block::EncryptedContent { .. }
                    | Block::ApplyPatchToolUse { .. }
                    | Block::ApplyPatchToolResult { .. }
                    | Block::CompactionItem { .. }
                    | Block::ServerToolUse { .. }
                    | Block::WebSearchToolResult { .. } => {
                        self.next_index += 1;
                        self.block_open = true;
                        self.open_tool = false;
                        self.open_thinking = false;
                        self.open_custom = false;
                        self.open_atomic = true;
                        self.custom_seen |= !matches!(
                            block,
                            Block::WebSearchCall { .. }
                                | Block::EncryptedContent { .. }
                                | Block::CompactionItem { .. }
                                | Block::ServerToolUse { .. }
                                | Block::WebSearchToolResult { .. }
                        );
                        if matches!(block, Block::ApplyPatchToolUse { .. }) {
                            self.call_blocks_seen = true;
                        }
                        self.open_ir_index = *index;
                        let detail = if matches!(block, Block::WebSearchCall { .. }) {
                            "Responses web_search_call has no Anthropic equivalent"
                        } else if matches!(block, Block::EncryptedContent { .. }) {
                            oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL
                        } else if matches!(block, Block::CompactionItem { .. }) {
                            oxa_ir::COMPACTION_ITEM_LOSS_DETAIL
                        } else if matches!(block, Block::ServerToolUse { .. })
                            || matches!(block, Block::WebSearchToolResult { .. })
                        {
                            oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL
                        } else if matches!(block, Block::ApplyPatchToolUse { .. }) {
                            "Anthropic Messages streaming does not support apply_patch tools"
                        } else {
                            "apply_patch tools have no equivalent in Anthropic Messages"
                        };
                        Ok((
                            Vec::new(),
                            vec![loss(
                                format!("events[{index}].block"),
                                "type",
                                LossReason::UnsupportedSemantic,
                                detail,
                            )],
                        ))
                    }
                    _ => Err(Error::new(
                        "anthropic: ContentBlockStart carries an unsupported block",
                    )),
                }
            }
            Event::ContentBlockDelta { index, delta } => {
                if !self.block_open || *index != self.open_ir_index {
                    return Err(Error::new(
                        "anthropic: ContentBlockDelta out of grammar order",
                    ));
                }
                if self.open_redacted {
                    return Err(Error::new(
                        "anthropic: ContentBlockDelta on redacted_thinking block",
                    ));
                }
                if self.open_atomic {
                    return Err(Error::new("anthropic: atomic block does not accept deltas"));
                }
                if self.open_custom {
                    let Delta::CustomToolInputDelta { text } = delta else {
                        return Err(Error::new(
                            "anthropic: CustomToolUseBlock received non-custom-input delta",
                        ));
                    };
                    self.tool_parts.push(text.clone());
                    return Ok((Vec::new(), Vec::new()));
                }
                match delta {
                    Delta::ThinkingDelta { text } => {
                        if !self.open_thinking {
                            return Err(Error::new(
                                "anthropic: ThinkingDelta on non-thinking block",
                            ));
                        }
                        if self.signature_seen {
                            return Err(Error::new(
                                "anthropic: thinking_delta after signature_delta",
                            ));
                        }
                        self.thinking_parts.push(text.clone());
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                                index: Some(self.open_index),
                                delta: Some(StreamDelta {
                                    kind: DELTA_TYPE_THINKING_DELTA.to_string(),
                                    thinking: Some(text.clone()),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Delta::SignatureDelta { signature } => {
                        if !self.open_thinking {
                            return Err(Error::new(
                                "anthropic: SignatureDelta on non-thinking block",
                            ));
                        }
                        if self.signature_seen {
                            return Err(Error::new("anthropic: duplicate signature_delta"));
                        }
                        self.signature_seen = true;
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                                index: Some(self.open_index),
                                delta: Some(StreamDelta {
                                    kind: DELTA_TYPE_SIGNATURE_DELTA.to_string(),
                                    signature: Some(signature.clone()),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Delta::TextDelta { text } => {
                        if self.open_tool || self.open_thinking {
                            return Err(Error::new("anthropic: TextDelta on non-text block"));
                        }
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                                index: Some(self.open_index),
                                delta: Some(StreamDelta {
                                    kind: DELTA_TYPE_TEXT_DELTA.to_string(),
                                    text: text.clone(),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Delta::CitationDelta { citation } => {
                        if self.open_tool || self.open_thinking {
                            return Err(Error::new("anthropic: CitationDelta on non-text block"));
                        }
                        if citation.source == "openai" {
                            let mut losses = Vec::new();
                            if !self.citation_loss_seen {
                                self.citation_loss_seen = true;
                                losses.push(Loss {
                                    path: format!("content[{}].citations", self.open_index),
                                    field: "citations".to_string(),
                                    reason: LossReason::UnsupportedSemantic,
                                    detail: "openai text annotations; the target face cannot preserve source locations and replay metadata".to_string(),
                                });
                            }
                            return Ok((Vec::new(), losses));
                        }
                        if citation.source != "anthropic" {
                            return Err(Error::new(format!(
                                "anthropic: unknown citation source {:?}",
                                citation.source
                            )));
                        }
                        let cite_val: serde_json::Value = serde_json::from_str(&citation.value)
                            .map_err(|e| Error::new(e.to_string()))?;
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                                index: Some(self.open_index),
                                delta: Some(StreamDelta {
                                    kind: DELTA_TYPE_CITATIONS.to_string(),
                                    citation: Some(cite_val),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Delta::InputJsonDelta { partial_json } => {
                        if !self.open_tool {
                            return Err(Error::new("anthropic: InputJSONDelta on text block"));
                        }
                        self.tool_parts.push(partial_json.clone());
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                                index: Some(self.open_index),
                                delta: Some(StreamDelta {
                                    kind: DELTA_TYPE_INPUT_JSON_DELTA.to_string(),
                                    partial_json: Some(partial_json.clone()),
                                    ..Default::default()
                                }),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    Delta::CustomToolInputDelta { .. } => Ok((Vec::new(), Vec::new())),
                }
            }
            Event::ContentBlockStop { index } => {
                if !self.block_open || *index != self.open_ir_index {
                    return Err(Error::new(
                        "anthropic: ContentBlockStop out of grammar order",
                    ));
                }
                if self.open_redacted {
                    self.block_open = false;
                    self.open_redacted = false;
                    return Ok((
                        vec![StreamEvent {
                            kind: EVENT_TYPE_CONTENT_BLOCK_STOP.to_string(),
                            index: Some(self.open_index),
                            ..Default::default()
                        }],
                        Vec::new(),
                    ));
                }
                if self.open_atomic {
                    self.block_open = false;
                    self.open_atomic = false;
                    return Ok((Vec::new(), Vec::new()));
                }
                if self.open_custom {
                    let mut events = Vec::new();
                    let full_input = if self.tool_parts.is_empty() {
                        self.tool_input.clone()
                    } else {
                        let full = self.tool_parts.concat();
                        if full != self.tool_input {
                            return Err(Error::new(
                                "anthropic: custom tool input fragments do not match CustomToolUseBlock input",
                            ));
                        }
                        full
                    };
                    let wrapped = serde_json::json!({"input": full_input}).to_string();
                    events.push(StreamEvent {
                        kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                        index: Some(self.open_index),
                        delta: Some(StreamDelta {
                            kind: DELTA_TYPE_INPUT_JSON_DELTA.to_string(),
                            partial_json: Some(wrapped),
                            ..Default::default()
                        }),
                        ..Default::default()
                    });
                    events.push(StreamEvent {
                        kind: EVENT_TYPE_CONTENT_BLOCK_STOP.to_string(),
                        index: Some(self.open_index),
                        ..Default::default()
                    });
                    self.block_open = false;
                    self.open_custom = false;
                    self.tool_input.clear();
                    self.tool_parts.clear();
                    return Ok((events, Vec::new()));
                }
                if self.open_thinking {
                    let mut events = Vec::new();
                    if self.thinking_parts.is_empty() && !self.thinking_input.is_empty() {
                        events.push(StreamEvent {
                            kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                            index: Some(self.open_index),
                            delta: Some(StreamDelta {
                                kind: DELTA_TYPE_THINKING_DELTA.to_string(),
                                thinking: Some(self.thinking_input.clone()),
                                ..Default::default()
                            }),
                            ..Default::default()
                        });
                    }
                    if !self.signature_seen
                        && self
                            .thinking_signature
                            .as_deref()
                            .is_some_and(|signature| !signature.is_empty())
                    {
                        events.push(StreamEvent {
                            kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                            index: Some(self.open_index),
                            delta: Some(StreamDelta {
                                kind: DELTA_TYPE_SIGNATURE_DELTA.to_string(),
                                signature: self.thinking_signature.clone(),
                                ..Default::default()
                            }),
                            ..Default::default()
                        });
                    }
                    events.push(StreamEvent {
                        kind: EVENT_TYPE_CONTENT_BLOCK_STOP.to_string(),
                        index: Some(self.open_index),
                        ..Default::default()
                    });
                    self.block_open = false;
                    self.open_thinking = false;
                    self.thinking_input.clear();
                    self.thinking_signature = None;
                    self.thinking_parts.clear();
                    self.signature_seen = false;
                    return Ok((events, Vec::new()));
                }
                let mut events = Vec::new();
                if self.open_tool {
                    if self.tool_parts.is_empty() {
                        events.push(StreamEvent {
                            kind: EVENT_TYPE_CONTENT_BLOCK_DELTA.to_string(),
                            index: Some(self.open_index),
                            delta: Some(StreamDelta {
                                kind: DELTA_TYPE_INPUT_JSON_DELTA.to_string(),
                                partial_json: Some(self.tool_input.clone()),
                                ..Default::default()
                            }),
                            ..Default::default()
                        });
                    } else if self.tool_parts.concat() != self.tool_input {
                        return Err(Error::new(
                            "anthropic: tool input fragments do not match ToolUseBlock input",
                        ));
                    }
                }
                events.push(StreamEvent {
                    kind: EVENT_TYPE_CONTENT_BLOCK_STOP.to_string(),
                    index: Some(self.open_index),
                    ..Default::default()
                });
                self.block_open = false;
                self.open_tool = false;
                self.open_thinking = false;
                self.tool_input.clear();
                self.tool_parts.clear();
                Ok((events, Vec::new()))
            }
            Event::MessageDelta {
                stop_reason,
                stop_sequence,
                usage,
                resumption,
            } => {
                if !self.started || self.block_open || self.delta_seen {
                    return Err(Error::new("anthropic: MessageDelta out of grammar order"));
                }
                if let Some(terminal) = terminal {
                    let supported = matches!(
                        terminal.category,
                        TerminalCategory::Completed | TerminalCategory::Refusal
                    ) || (terminal.category == TerminalCategory::RequiresAction
                        && self.tool_seen);
                    if !supported {
                        self.delta_seen = true;
                        self.refused = true;
                        return Ok((Vec::new(), vec![terminal_not_encodable_loss(terminal)]));
                    }
                }
                oxa_ir::validate_usage(usage)
                    .map_err(|error| Error::new(format!("anthropic: {error}")))?;
                let effective_stop = if *stop_reason == StopReason::ToolUse && !self.tool_seen {
                    StopReason::EndTurn
                } else {
                    *stop_reason
                };
                let (reason, seq) = encode_stop_reason(effective_stop, stop_sequence.as_deref())?;
                let mut losses = oxa_ir::cache_write_usage_omissions(usage);
                if *stop_reason == StopReason::ToolUse && !self.tool_seen && self.custom_seen {
                    losses.push(loss(
                        "stop_reason",
                        "stop_reason",
                        LossReason::Degraded,
                        "custom tool calls were dropped; stop_reason was degraded to end_turn",
                    ));
                }
                self.delta_seen = true;
                let stop_details = if let Some(resumption) = resumption {
                    if resumption.kind.is_empty() {
                        return Err(Error::new("anthropic: resumption type cannot be empty"));
                    }
                    let mut wire_resumption = serde_json::Map::new();
                    wire_resumption.insert(
                        "type".into(),
                        serde_json::Value::String(resumption.kind.clone()),
                    );
                    if let Some(ref token) = resumption.token {
                        wire_resumption
                            .insert("token".into(), serde_json::Value::String(token.clone()));
                    }
                    let mut details = serde_json::Map::new();
                    details.insert("type".into(), serde_json::Value::String(reason.to_string()));
                    details.insert("category".into(), serde_json::Value::Null);
                    details.insert("explanation".into(), serde_json::Value::Null);
                    details.insert(
                        "resumption".into(),
                        serde_json::Value::Object(wire_resumption),
                    );
                    Some(serde_json::Value::Object(details))
                } else {
                    None
                };
                Ok((
                    vec![StreamEvent {
                        kind: EVENT_TYPE_MESSAGE_DELTA.to_string(),
                        delta: Some(StreamDelta {
                            stop_reason: Some(reason.to_string()),
                            stop_sequence: seq,
                            stop_details,
                            ..Default::default()
                        }),
                        usage: Some(UsageWire {
                            input_tokens: usage.input_tokens,
                            output_tokens: usage.output_tokens,
                            cache_creation_input_tokens: usage.cache_creation_input_tokens,
                            cache_read_input_tokens: usage.cache_read_input_tokens,
                        }),
                        ..Default::default()
                    }],
                    losses,
                ))
            }
            Event::MessageDone {} => {
                if !self.delta_seen {
                    return Err(Error::new("anthropic: MessageDone out of grammar order"));
                }
                self.done = true;
                if self.refused {
                    return Ok((Vec::new(), Vec::new()));
                }
                Ok((
                    vec![StreamEvent {
                        kind: EVENT_TYPE_MESSAGE_STOP.to_string(),
                        ..Default::default()
                    }],
                    Vec::new(),
                ))
            }
        }
    }
}
