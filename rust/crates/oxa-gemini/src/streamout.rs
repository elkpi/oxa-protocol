//! IR → Gemini stream chunk encoder (N-S-12, spec/18 §7).

use oxa_ir::{
    Block, Event, Loss, LossReason, StopReason, Terminal, TerminalCategory,
    terminal_not_encodable_loss, validate_terminal, validate_usage,
};
use serde_json::{Value, value::RawValue};

use crate::config::Config;
use crate::error::Error;
use crate::types::{Candidate, Content, FunctionCall, Part, Response as Chunk};

fn loss(path: String, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path,
        field: field.to_string(),
        reason,
        detail: detail.to_string(),
    }
}

#[derive(Clone, Copy, PartialEq)]
enum Kind {
    Text,
    Thinking,
    Tool,
    Drop,
}

/// Incrementally renders ordered IR events as Gemini stream chunks.
pub struct StreamEncoder {
    config: Config,
    started: bool,
    finished: bool,
    done: bool,
    id: String,
    model: String,
    next_index: i64,
    index: i64,
    kind: Option<Kind>,
    signature: String,
    signature_delta_seen: bool,
    fragments: String,
    fragment_seen: bool,
    citation_loss_seen: bool,
    ordinal: usize,
    active_tool: Option<StashedTool>,
    tool_seen: bool,
}

#[derive(Clone)]
struct StashedTool {
    id: String,
    name: String,
    input: String,
}

impl StreamEncoder {
    pub fn new(config: &Config) -> Self {
        StreamEncoder {
            config: config.clone(),
            started: false,
            finished: false,
            done: false,
            id: String::new(),
            model: String::new(),
            next_index: 0,
            index: -1,
            kind: None,
            signature: String::new(),
            signature_delta_seen: false,
            fragments: String::new(),
            fragment_seen: false,
            citation_loss_seen: false,
            ordinal: 0,
            active_tool: None,
            tool_seen: false,
        }
    }

    fn base(&self) -> Chunk {
        Chunk {
            response_id: self.id.clone(),
            model_version: self.model.clone(),
            ..Chunk::default()
        }
    }

    fn chunk(&self, part: Part) -> Vec<Chunk> {
        let mut chunk = self.base();
        chunk.candidates = vec![Candidate {
            index: 0,
            content: Some(Content {
                role: "model".into(),
                parts: vec![part],
                extra: Vec::new(),
            }),
            ..Candidate::default()
        }];
        vec![chunk]
    }

    /// Pushes one IR event, returning the chunks it produced.
    pub fn apply(&mut self, event: &Event) -> Result<(Vec<Chunk>, Vec<Loss>), Error> {
        self.apply_with_terminal(event, None)
    }

    /// Pushes one IR event with an optional non-document terminal companion on
    /// the final `MessageDelta`.
    pub fn apply_with_terminal(
        &mut self,
        event: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<Chunk>, Vec<Loss>), Error> {
        let before = self.ordinal;
        let result = self.apply_with_terminal_inner(event, terminal);
        if result.is_err() {
            self.ordinal = before;
        }
        result
    }

    fn apply_with_terminal_inner(
        &mut self,
        event: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<Chunk>, Vec<Loss>), Error> {
        if !self.started && !matches!(event, Event::MessageStart { .. } | Event::MessageDone {}) {
            return Err(Error::new("gemini: stream must start with message_start"));
        }
        if let Event::MessageDelta {
            stop_reason, usage, ..
        } = event
            && let Some(terminal) = terminal
        {
            validate_usage(usage).map_err(|error| Error::new(error.to_string()))?;
            validate_terminal(terminal, *stop_reason)
                .map_err(|error| Error::new(error.to_string()))?;
            if terminal.category == TerminalCategory::RequiresAction && !self.tool_seen {
                return Err(Error::new(
                    "gemini: requires_action terminal has no tool block",
                ));
            }
        }
        let ordinal = self.ordinal;
        self.ordinal += 1;
        if self.done || (self.finished && !matches!(event, Event::MessageDone {})) {
            return Err(Error::new("gemini: event applied after stream termination"));
        }
        match event {
            Event::MessageStart { id, model } => {
                if self.started {
                    return Err(Error::new("gemini: duplicate message_start"));
                }
                self.started = true;
                self.id = id.clone();
                self.model = self.config.map_model(model);
                Ok((Vec::new(), Vec::new()))
            }
            Event::ContentBlockStart { index, block } => {
                if !self.started || self.kind.is_some() || *index != self.next_index {
                    return Err(Error::new(
                        "gemini: content_block_start out of grammar order",
                    ));
                }
                oxa_ir::validate_block_standard_fields(block, &format!("events[{ordinal}].block"))
                    .map_err(|error| Error::new(format!("gemini: {error}")))?;
                let mut block_losses = Vec::new();
                let mut initial_part: Option<Part> = None;
                match block {
                    Block::Text {
                        text,
                        signature,
                        phase,
                        ..
                    } => {
                        self.kind = Some(Kind::Text);
                        self.signature = signature.clone().unwrap_or_default();
                        block_losses.extend(oxa_ir::phase_omissions(
                            &format!("events[{ordinal}].block.phase"),
                            phase.as_deref(),
                        ));
                        if !text.is_empty() {
                            initial_part = Some(Part {
                                text: Some(text.clone()),
                                ..Part::default()
                            });
                        }
                    }
                    Block::Thinking {
                        thinking,
                        signature,
                        kind,
                        ..
                    } => {
                        self.kind = Some(Kind::Thinking);
                        self.signature = signature.clone().unwrap_or_default();
                        block_losses.extend(oxa_ir::thinking_kind_omissions(
                            &format!("events[{ordinal}].block.kind"),
                            kind.as_deref(),
                        ));
                        if !thinking.is_empty() {
                            initial_part = Some(Part {
                                text: Some(thinking.clone()),
                                thought: Some(true),
                                ..Part::default()
                            });
                        }
                    }
                    Block::CompactionItem {
                        encrypted_content, ..
                    } => {
                        if encrypted_content.is_empty() {
                            return Err(Error::new(
                                "gemini: compaction item encrypted_content is required",
                            ));
                        }
                        self.kind = Some(Kind::Drop);
                        self.index = *index;
                        self.signature.clear();
                        self.signature_delta_seen = false;
                        self.fragments.clear();
                        self.fragment_seen = false;
                        return Ok((
                            Vec::new(),
                            vec![loss(
                                format!("events[{ordinal}].block"),
                                "type",
                                LossReason::UnsupportedSemantic,
                                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
                            )],
                        ));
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
                                "gemini: functionCall requires non-empty id and name",
                            ));
                        }
                        self.kind = Some(Kind::Tool);
                        self.tool_seen = true;
                        self.active_tool = Some(StashedTool {
                            id: id.clone(),
                            name: name.clone(),
                            input: input.clone(),
                        });
                        self.signature = signature.clone().unwrap_or_default();
                    }
                    _ => {
                        return Err(Error::new(format!(
                            "gemini: unsupported stream block {}",
                            block_type(block)
                        )));
                    }
                }
                self.index = *index;
                self.signature_delta_seen = false;
                self.fragments.clear();
                self.fragment_seen = false;
                self.citation_loss_seen = false;
                let chunks = initial_part
                    .map(|part| self.chunk(part))
                    .unwrap_or_default();
                Ok((chunks, block_losses))
            }
            Event::ContentBlockDelta { index, delta } => {
                if self.kind.is_none() || *index != self.index {
                    return Err(Error::new("gemini: delta does not match open block"));
                }
                if self.signature_delta_seen {
                    return Err(Error::new("gemini: delta after signature_delta"));
                }
                match delta {
                    oxa_ir::Delta::TextDelta { text } => {
                        if self.kind != Some(Kind::Text) {
                            return Err(Error::new("gemini: text delta on non-text block"));
                        }
                        let part = Part {
                            text: Some(text.clone()),
                            ..Part::default()
                        };
                        Ok((self.chunk(part), Vec::new()))
                    }
                    oxa_ir::Delta::ThinkingDelta { text } => {
                        if self.kind != Some(Kind::Thinking) {
                            return Err(Error::new("gemini: thinking delta on non-thinking block"));
                        }
                        let part = Part {
                            text: Some(text.clone()),
                            thought: Some(true),
                            ..Part::default()
                        };
                        Ok((self.chunk(part), Vec::new()))
                    }
                    oxa_ir::Delta::SignatureDelta { signature } => {
                        self.signature_delta_seen = true;
                        self.signature = signature.clone();
                        Ok((Vec::new(), Vec::new()))
                    }
                    oxa_ir::Delta::InputJsonDelta { partial_json } => {
                        if self.kind != Some(Kind::Tool) {
                            return Err(Error::new("gemini: input delta on non-tool block"));
                        }
                        self.fragments.push_str(partial_json);
                        self.fragment_seen = true;
                        Ok((Vec::new(), Vec::new()))
                    }
                    oxa_ir::Delta::CitationDelta { .. } => {
                        if self.kind != Some(Kind::Text) {
                            return Err(Error::new("gemini: citation delta on non-text block"));
                        }
                        let losses = if self.citation_loss_seen {
                            Vec::new()
                        } else {
                            self.citation_loss_seen = true;
                            vec![loss(
                                format!("events[{ordinal}].delta.citation"),
                                "citations",
                                LossReason::UnsupportedSemantic,
                                "Gemini has no text citations field",
                            )]
                        };
                        Ok((Vec::new(), losses))
                    }
                    _ => Err(Error::new("gemini: unsupported delta")),
                }
            }
            Event::ContentBlockStop { index } => {
                let Some(kind) = self.kind else {
                    return Err(Error::new("gemini: stop does not match open block"));
                };
                if *index != self.index {
                    return Err(Error::new("gemini: stop does not match open block"));
                }
                let mut chunks = Vec::new();
                match kind {
                    Kind::Drop => {}
                    Kind::Text => {
                        if !self.signature.is_empty() {
                            let part = Part {
                                text: Some(String::new()),
                                thought_signature: Some(self.signature.clone()),
                                ..Part::default()
                            };
                            chunks = self.chunk(part);
                        }
                    }
                    Kind::Thinking => {
                        if !self.signature.is_empty() {
                            let part = Part {
                                text: Some(String::new()),
                                thought: Some(true),
                                thought_signature: Some(self.signature.clone()),
                                ..Part::default()
                            };
                            chunks = self.chunk(part);
                        }
                    }
                    Kind::Tool => {
                        // Recover the active tool block from the start event is
                        // impossible; it was stashed below.
                        let tool = self.active_tool.clone().ok_or_else(|| {
                            Error::new("gemini: tool block without a start block")
                        })?;
                        let args = raw_object(&tool.input, "functionCall args")?;
                        if self.fragment_seen && self.fragments != args.get().trim() {
                            return Err(Error::new(
                                "gemini: tool input does not match delta fragments",
                            ));
                        }
                        let part = Part {
                            function_call: Some(FunctionCall {
                                id: if self.config.is_synthetic_id(&tool.id) {
                                    String::new()
                                } else {
                                    tool.id.clone()
                                },
                                name: tool.name.clone(),
                                args: Some(args),
                                extra: Vec::new(),
                            }),
                            thought_signature: if self.signature.is_empty() {
                                None
                            } else {
                                Some(self.signature.clone())
                            },
                            ..Part::default()
                        };
                        chunks = self.chunk(part);
                    }
                }
                self.kind = None;
                self.next_index += 1;
                self.active_tool = None;
                self.signature.clear();
                Ok((chunks, Vec::new()))
            }
            Event::MessageDelta {
                stop_reason,
                stop_sequence,
                usage,
                resumption,
            } => {
                if self.kind.is_some() {
                    return Err(Error::new("gemini: message_delta with an open block"));
                }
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
                let mut local_losses: Vec<Loss> = Vec::new();
                let reason = encode_finish_reason(
                    *stop_reason,
                    stop_sequence.as_deref(),
                    &mut local_losses,
                )?;
                let (usage_metadata, usage_losses) = crate::usage::encode_usage_metadata(usage)?;
                local_losses.extend(usage_losses);
                if resumption.is_some() {
                    local_losses.push(loss(
                        "stop_details.resumption".to_string(),
                        "resumption",
                        LossReason::UnsupportedSemantic,
                        oxa_ir::RESUMPTION_LOSS_DETAIL,
                    ));
                }
                let mut chunk = self.base();
                chunk.candidates = vec![Candidate {
                    index: 0,
                    finish_reason: reason,
                    ..Candidate::default()
                }];
                chunk.usage_metadata = Some(usage_metadata);
                self.finished = true;
                Ok((vec![chunk], local_losses))
            }
            Event::MessageDone {} => {
                if !self.finished {
                    return Err(Error::new("gemini: message_done without message_delta"));
                }
                self.done = true;
                Ok((Vec::new(), Vec::new()))
            }
        }
    }
}

// Tool block details need to survive between start and stop; keep a stashed
// copy owned by the encoder.
impl StreamEncoder {}

fn block_type(block: &Block) -> &'static str {
    match block {
        Block::Text { .. } => "text",
        Block::Thinking { .. } => "thinking",
        Block::ToolUse { .. } => "tool_use",
        _ => "unknown",
    }
}

fn raw_object(token: &str, what: &str) -> Result<Box<RawValue>, Error> {
    let trimmed = token.trim();
    let value: Value = serde_json::from_str(trimmed)
        .map_err(|err| Error::new(format!("gemini: {what}: {err}")))?;
    if !value.is_object() {
        return Err(Error::new(format!("gemini: {what} must be a JSON object")));
    }
    RawValue::from_string(trimmed.to_string()).map_err(|err| Error::new(err.to_string()))
}

fn encode_finish_reason(
    stop: StopReason,
    sequence: Option<&str>,
    losses: &mut Vec<Loss>,
) -> Result<String, Error> {
    match stop {
        StopReason::EndTurn | StopReason::ToolUse => Ok("STOP".into()),
        StopReason::MaxTokens => Ok("MAX_TOKENS".into()),
        StopReason::Refusal => Ok("SAFETY".into()),
        StopReason::StopSequence => {
            losses.push(loss(
                "stop_reason".into(),
                "stop_reason",
                LossReason::UnmappedValue,
                "Gemini has no stop sequence name",
            ));
            let _ = sequence;
            Ok("STOP".into())
        }
        StopReason::Other => Err(Error::new(
            "gemini: IR stop_reason other has no Gemini equivalent",
        )),
    }
}
