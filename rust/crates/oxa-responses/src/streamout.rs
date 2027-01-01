//! OpenAI Responses streaming encoder: converts IR events into Responses streaming events (IR → face).

use oxa_ir::{
    Block, Delta, Event, Loss, LossReason, StopReason, Terminal, TerminalCategory, WebCitation,
    terminal_not_encodable_loss, validate_terminal, validate_usage,
};

use crate::config::Config;
use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    ERROR_CODE_REFUSAL, EVENT_TYPE_RESPONSE_COMPLETED, EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
    EVENT_TYPE_RESPONSE_CONTENT_PART_DONE, EVENT_TYPE_RESPONSE_CREATED,
    EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA, EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE,
    EVENT_TYPE_RESPONSE_FAILED, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA,
    EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE, EVENT_TYPE_RESPONSE_INCOMPLETE,
    EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED, EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
    EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA, EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE, ErrorWire, INCOMPLETE_REASON_MAX_OUTPUT_TOKENS,
    ITEM_TYPE_CUSTOM_TOOL_CALL, ITEM_TYPE_FUNCTION_CALL, ITEM_TYPE_MESSAGE, ITEM_TYPE_REASONING,
    IncompleteWire, OBJECT_RESPONSE, OutputItem, OutputPart, OutputValue, PART_TYPE_OUTPUT_TEXT,
    PART_TYPE_REASONING_TEXT, ROLE_ASSISTANT, Response, STATUS_COMPLETED, STATUS_FAILED,
    STATUS_IN_PROGRESS, STATUS_INCOMPLETE, StreamEvent,
};

#[derive(Copy, Clone, PartialEq, Eq)]
enum StreamOutputItemKind {
    Message,
    Reasoning,
    Redacted,
    FunctionCall,
    CustomToolCall,
    ApplyPatchCall,
    ApplyPatchResult,
    EncryptedContent,
    WebSearchCall,
    Compaction,
}

struct StreamOutputItem {
    kind: StreamOutputItemKind,
    id: String,
    output_index: i64,
    summary: Vec<OutputPart>,
    content: Vec<OutputPart>,
    next_summary_index: i64,
    next_content_index: i64,
    phase: String,
    call_id: String,
    name: String,
    namespace: String,
    encrypted_content: String,
    web_search_item: Option<OutputItem>,
    compaction_item: Option<OutputItem>,
}

struct StreamEncodeBlock {
    index: i64,
    kind: StreamOutputItemKind,
    content_index: i64,
    text: String,
    tool_input: String,
    fragments: Vec<String>,
    citation_loss_seen: bool,
    reasoning_content: bool,
}

/// Incrementally converts an IR event stream into OpenAI Responses streaming events.
pub struct StreamEncoder {
    config: Config,
    id: String,
    model: String,
    started: bool,
    delta: bool,
    done: bool,
    next_block_index: i64,
    next_output_index: i64,
    next_message_item: usize,
    next_function_item: usize,
    next_custom_item: usize,
    next_apply_patch_call_item: usize,
    next_apply_patch_result_item: usize,
    next_reasoning_item: usize,
    active_item: Option<StreamOutputItem>,
    active_block: Option<StreamEncodeBlock>,
    active_apply_patch_call: Option<Block>,
    active_apply_patch_result: Option<Block>,
    completed: Vec<OutputItem>,
    event_ordinal: usize,
    part_signature_reported: bool,
    part_signature_delta_seen: bool,
    tool_calls: usize,
}

impl StreamEncoder {
    /// Creates a new encoder for an IR event stream.
    pub fn new(config: &Config) -> Self {
        StreamEncoder {
            config: config.clone(),
            id: String::new(),
            model: String::new(),
            started: false,
            delta: false,
            done: false,
            next_block_index: 0,
            next_output_index: 0,
            next_message_item: 0,
            next_function_item: 0,
            next_custom_item: 0,
            next_apply_patch_call_item: 0,
            next_apply_patch_result_item: 0,
            next_reasoning_item: 0,
            active_item: None,
            active_block: None,
            active_apply_patch_call: None,
            active_apply_patch_result: None,
            completed: Vec::new(),
            event_ordinal: 0,
            part_signature_reported: false,
            part_signature_delta_seen: false,
            tool_calls: 0,
        }
    }

    /// Pushes one IR event and returns the emitted wire events and losses.
    pub fn apply(&mut self, ev: &Event) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        self.apply_with_companions(ev, None, None)
    }

    /// Pushes one IR event with an optional non-document terminal companion on
    /// the final `MessageDelta` (spec/11 N-R-11 extension). `None` is exactly
    /// the default entry.
    pub fn apply_with_terminal(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        self.apply_with_companions(ev, terminal, None)
    }

    /// Pushes one IR event with an optional non-document WebCitation companion
    /// on the final `MessageDelta` (spec/11 N-R-25). The encoder cannot attach
    /// annotations after the text block closed, so each citation reports one
    /// encoding-gap loss. `None` is exactly the default entry.
    pub fn apply_with_citations(
        &mut self,
        ev: &Event,
        citations: Option<&[WebCitation]>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        self.apply_with_companions(ev, None, citations)
    }

    /// Pushes one IR event with both non-document companions. Default entries
    /// pass `None` for both and ignore any companion.
    pub fn apply_with_companions(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
        citations: Option<&[WebCitation]>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if self.done || (self.delta && !matches!(ev, Event::MessageDone {})) {
            return Err(Error::new(
                "responses: event applied after stream termination",
            ));
        }

        let ordinal = self.event_ordinal;
        self.event_ordinal += 1;

        match ev {
            Event::MessageStart { id, model } => {
                if self.started {
                    return Err(Error::new("responses: duplicate MessageStart"));
                }
                self.started = true;
                self.id = id.clone();
                self.model = self.config.map_model(model);
                Ok((
                    vec![StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_CREATED.to_string(),
                        response: Some(Response {
                            id: self.id.clone(),
                            object: OBJECT_RESPONSE.to_string(),
                            status: STATUS_IN_PROGRESS.to_string(),
                            model: self.model.clone(),
                            output: Vec::new(),
                            ..Default::default()
                        }),
                        ..Default::default()
                    }],
                    Vec::new(),
                ))
            }
            Event::ContentBlockStart { index, block } => {
                if !self.started || self.active_block.is_some() || self.delta {
                    return Err(Error::new(
                        "responses: ContentBlockStart out of grammar order",
                    ));
                }
                if *index != self.next_block_index {
                    return Err(Error::new(format!(
                        "responses: ContentBlockStart index {}, want {}",
                        index, self.next_block_index
                    )));
                }
                oxa_ir::validate_block_standard_fields(block, &format!("events[{ordinal}].block"))
                    .map_err(|error| Error::new(format!("responses: {error}")))?;
                self.next_block_index += 1;
                self.part_signature_reported = false;
                self.part_signature_delta_seen = false;
                match block {
                    Block::Text {
                        text,
                        citations,
                        signature,
                        phase,
                        ..
                    } => {
                        let (events, mut losses) = self.start_text_block(
                            *index,
                            text,
                            citations.as_deref(),
                            phase.as_deref().unwrap_or(""),
                            ordinal,
                        )?;
                        if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                            self.part_signature_reported = true;
                            losses.push(loss(format!("events[{ordinal}].block"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                        }
                        Ok((events, losses))
                    }
                    Block::WebSearchCall {
                        id,
                        status,
                        action,
                        extra,
                    } => self.start_web_search_block(*index, id, status, action, extra, ordinal),
                    Block::CompactionItem {
                        encrypted_content,
                        id,
                        created_by,
                    } => self.start_compaction_block(*index, id, encrypted_content, created_by),
                    Block::EncryptedContent { data, .. } => {
                        self.start_encrypted_content_block(*index, data)
                    }
                    Block::RedactedThinking { .. } => {
                        self.active_block = Some(StreamEncodeBlock {
                            index: *index,
                            kind: StreamOutputItemKind::Redacted,
                            content_index: 0,
                            text: String::new(),
                            tool_input: String::new(),
                            fragments: Vec::new(),
                            citation_loss_seen: false,
                            reasoning_content: false,
                        });
                        let l = loss(
                            format!("events[{ordinal}].block"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                        );
                        Ok((Vec::new(), vec![l]))
                    }
                    Block::Thinking {
                        thinking,
                        signature,
                        kind,
                        ..
                    } => self.start_thinking_block(
                        *index,
                        thinking,
                        signature.as_deref(),
                        kind.as_deref(),
                        ordinal,
                    ),
                    Block::ToolUse {
                        id,
                        name,
                        input,
                        signature,
                        ..
                    } => {
                        let (events, mut losses) =
                            self.start_function_call_block(*index, id, name, input)?;
                        if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                            self.part_signature_reported = true;
                            losses.push(loss(format!("events[{ordinal}].block"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                        }
                        Ok((events, losses))
                    }
                    Block::CustomToolUse {
                        id, name, input, ..
                    } => self.start_custom_tool_call_block(*index, id, name, input),
                    Block::ApplyPatchToolUse { .. } => {
                        self.start_apply_patch_call_block(*index, block)
                    }
                    Block::ApplyPatchToolResult { .. } => {
                        self.start_apply_patch_result_block(*index, block)
                    }
                    _ => Err(Error::new(
                        "responses: ContentBlockStart carries unsupported block",
                    )),
                }
            }
            Event::ContentBlockDelta { index, delta } => {
                let Some(active_block) = &mut self.active_block else {
                    return Err(Error::new(
                        "responses: ContentBlockDelta out of grammar order",
                    ));
                };
                if *index != active_block.index {
                    return Err(Error::new(
                        "responses: ContentBlockDelta out of grammar order",
                    ));
                }
                if active_block.kind == StreamOutputItemKind::Redacted
                    || active_block.kind == StreamOutputItemKind::EncryptedContent
                    || active_block.kind == StreamOutputItemKind::WebSearchCall
                    || active_block.kind == StreamOutputItemKind::Compaction
                {
                    return Err(Error::new("responses: block received unexpected delta"));
                }
                if matches!(
                    active_block.kind,
                    StreamOutputItemKind::Message | StreamOutputItemKind::FunctionCall
                ) {
                    if matches!(delta, Delta::SignatureDelta { .. }) {
                        if self.part_signature_delta_seen {
                            return Err(Error::new("responses: duplicate signature_delta"));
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
                                "Responses carries no signature on message content parts or function_call items",
                            )],
                        ));
                    }
                    if self.part_signature_delta_seen {
                        return Err(Error::new("responses: content delta after signature_delta"));
                    }
                }
                let active_item = self.active_item.as_ref().expect("active item");
                match active_block.kind {
                    StreamOutputItemKind::Redacted
                    | StreamOutputItemKind::EncryptedContent
                    | StreamOutputItemKind::WebSearchCall
                    | StreamOutputItemKind::Compaction => unreachable!(),
                    StreamOutputItemKind::Message => match delta {
                        Delta::TextDelta { text } => {
                            active_block.text.push_str(text);
                            Ok((
                                vec![StreamEvent {
                                    kind: EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA.to_string(),
                                    item_id: Some(active_item.id.clone()),
                                    output_index: Some(active_item.output_index),
                                    content_index: Some(active_block.content_index),
                                    delta: Some(text.clone()),
                                    ..Default::default()
                                }],
                                Vec::new(),
                            ))
                        }
                        Delta::CitationDelta { .. } => {
                            if !active_block.citation_loss_seen {
                                active_block.citation_loss_seen = true;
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
                        _ => Err(Error::new("responses: TextBlock received non-text delta")),
                    },
                    StreamOutputItemKind::Reasoning => match delta {
                        Delta::ThinkingDelta { text } => {
                            if self.part_signature_delta_seen {
                                return Err(Error::new(
                                    "responses: content delta after signature_delta",
                                ));
                            }
                            active_block.text.push_str(text);
                            let event_type = if active_block.reasoning_content {
                                EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA
                            } else {
                                EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA
                            };
                            Ok((
                                vec![StreamEvent {
                                    kind: event_type.to_string(),
                                    item_id: Some(active_item.id.clone()),
                                    output_index: Some(active_item.output_index),
                                    content_index: Some(active_block.content_index),
                                    delta: Some(text.clone()),
                                    ..Default::default()
                                }],
                                Vec::new(),
                            ))
                        }
                        Delta::SignatureDelta { .. } => {
                            if self.part_signature_delta_seen {
                                return Err(Error::new("responses: duplicate signature_delta"));
                            }
                            self.part_signature_delta_seen = true;
                            let losses = if self.part_signature_reported {
                                Vec::new()
                            } else {
                                self.part_signature_reported = true;
                                vec![loss(
                                    format!("events[{ordinal}].delta"),
                                    "signature",
                                    LossReason::UnmappedField,
                                    "Responses carries no signature delta in streaming reasoning",
                                )]
                            };
                            Ok((Vec::new(), losses))
                        }
                        _ => Err(Error::new(
                            "responses: ThinkingBlock received non-thinking delta",
                        )),
                    },
                    StreamOutputItemKind::FunctionCall => {
                        let Delta::InputJsonDelta { partial_json } = delta else {
                            return Err(Error::new(
                                "responses: ToolUseBlock received non-input-json delta",
                            ));
                        };
                        active_block.fragments.push(partial_json.clone());
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA.to_string(),
                                item_id: Some(active_item.id.clone()),
                                output_index: Some(active_item.output_index),
                                delta: Some(partial_json.clone()),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    StreamOutputItemKind::CustomToolCall => {
                        let Delta::CustomToolInputDelta { text } = delta else {
                            return Err(Error::new(
                                "responses: CustomToolUseBlock received non-custom-input delta",
                            ));
                        };
                        active_block.fragments.push(text.clone());
                        Ok((
                            vec![StreamEvent {
                                kind: EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA.to_string(),
                                item_id: Some(active_item.id.clone()),
                                output_index: Some(active_item.output_index),
                                delta: Some(text.clone()),
                                ..Default::default()
                            }],
                            Vec::new(),
                        ))
                    }
                    StreamOutputItemKind::ApplyPatchCall
                    | StreamOutputItemKind::ApplyPatchResult => Err(Error::new(
                        "responses: apply patch item does not accept deltas",
                    )),
                }
            }
            Event::ContentBlockStop { index } => {
                let Some(active_block) = &self.active_block else {
                    return Err(Error::new(
                        "responses: ContentBlockStop out of grammar order",
                    ));
                };
                if *index != active_block.index {
                    return Err(Error::new(
                        "responses: ContentBlockStop out of grammar order",
                    ));
                }
                match active_block.kind {
                    StreamOutputItemKind::Redacted | StreamOutputItemKind::EncryptedContent => {
                        self.active_block = None;
                        Ok((Vec::new(), Vec::new()))
                    }
                    StreamOutputItemKind::WebSearchCall => self.stop_web_search_block(),
                    StreamOutputItemKind::Compaction => self.stop_compaction_block(),
                    StreamOutputItemKind::Message => self.stop_text_block(),
                    StreamOutputItemKind::Reasoning => self.stop_thinking_block(),
                    StreamOutputItemKind::FunctionCall => self.stop_function_call_block(),
                    StreamOutputItemKind::CustomToolCall => self.stop_custom_tool_call_block(),
                    StreamOutputItemKind::ApplyPatchCall => self.stop_apply_patch_call_block(),
                    StreamOutputItemKind::ApplyPatchResult => self.stop_apply_patch_result_block(),
                }
            }
            Event::MessageDelta { .. } => match self.terminal_delta(ev, terminal, citations) {
                Ok(result) => Ok(result),
                Err(error) => {
                    self.event_ordinal -= 1;
                    Err(error)
                }
            },
            Event::MessageDone {} => {
                if !self.delta {
                    return Err(Error::new("responses: MessageDone out of grammar order"));
                }
                self.done = true;
                Ok((Vec::new(), Vec::new()))
            }
        }
    }

    /// Builds, validates, and commits the terminal event. Any rejection —
    /// grammar order, usage shape, counts, derived total, or stop reason —
    /// happens before any state mutation, so the caller rolls the loss
    /// ordinal back and the event can be retried (spec/20 §2.2).
    fn citation_losses(&self, citations: Option<&[WebCitation]>) -> Result<Vec<Loss>, Error> {
        let Some(citations) = citations else {
            return Ok(Vec::new());
        };
        let ordinal = self.event_ordinal.saturating_sub(1);
        let mut losses = Vec::new();
        for (k, citation) in citations.iter().enumerate() {
            oxa_ir::validate_web_citation(citation)
                .map_err(|error| Error::new(error.to_string()))?;
            losses.push(loss(
                format!("events[{ordinal}].delta.citations[{k}]"),
                "citations",
                LossReason::UnsupportedSemantic,
                "Responses streaming cannot attach citations after the text block closed",
            ));
        }
        Ok(losses)
    }

    fn terminal_delta(
        &mut self,
        ev: &Event,
        terminal: Option<&Terminal>,
        citations: Option<&[WebCitation]>,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if !self.started || self.active_block.is_some() || self.delta {
            return Err(Error::new("responses: MessageDelta out of grammar order"));
        }
        let Event::MessageDelta {
            stop_reason,
            usage,
            resumption,
            ..
        } = ev
        else {
            return Err(Error::new("responses: expected MessageDelta"));
        };
        let resumption_loss = resumption.as_ref().map(|_| {
            loss(
                "stop_details.resumption",
                "resumption",
                LossReason::UnsupportedSemantic,
                oxa_ir::RESUMPTION_LOSS_DETAIL,
            )
        });
        if let Some(terminal) = terminal {
            validate_usage(usage).map_err(|error| Error::new(error.to_string()))?;
            validate_terminal(terminal, *stop_reason)
                .map_err(|error| Error::new(error.to_string()))?;
            match terminal.category {
                TerminalCategory::Completed | TerminalCategory::Refusal => {}
                TerminalCategory::RequiresAction => {
                    if self.tool_calls == 0 {
                        return Err(Error::new(
                            "responses: requires_action terminal has no retained call",
                        ));
                    }
                }
                TerminalCategory::Incomplete
                    if !matches!(
                        terminal.native.as_deref(),
                        Some("max_output_tokens" | "content_filter")
                    ) =>
                {
                    let mut losses = vec![terminal_not_encodable_loss(terminal)];
                    losses.extend(self.citation_losses(citations)?);
                    if let Some(l) = resumption_loss.clone() {
                        losses.push(l);
                    }
                    self.delta = true;
                    return Ok((Vec::new(), losses));
                }
                TerminalCategory::Failed | TerminalCategory::Incomplete => {}
                TerminalCategory::Cancelled | TerminalCategory::BudgetExceeded => {
                    let mut losses = vec![terminal_not_encodable_loss(terminal)];
                    losses.extend(self.citation_losses(citations)?);
                    if let Some(l) = resumption_loss.clone() {
                        losses.push(l);
                    }
                    self.delta = true;
                    return Ok((Vec::new(), losses));
                }
            }
        }
        let (mut terminal, mut losses) = self.terminal(ev, terminal)?;
        losses.extend(self.citation_losses(citations)?);
        if let Some(l) = resumption_loss {
            losses.push(l);
        }
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                StreamOutputItemKind::FunctionCall
                | StreamOutputItemKind::CustomToolCall
                | StreamOutputItemKind::ApplyPatchCall
                | StreamOutputItemKind::ApplyPatchResult
                | StreamOutputItemKind::WebSearchCall
                | StreamOutputItemKind::Compaction => {
                    return Err(Error::new(
                        "responses: MessageDelta with an uncompleted tool-call item",
                    ));
                }
                StreamOutputItemKind::Redacted | StreamOutputItemKind::EncryptedContent => {}
            }
        }
        if let Some(resp) = &mut terminal.response {
            resp.output = self.completed.clone();
        }
        self.delta = true;
        out.push(terminal);
        Ok((out, losses))
    }

    fn start_text_block(
        &mut self,
        index: i64,
        text: &str,
        citations: Option<&[oxa_ir::TextCitation]>,
        phase: &str,
        ordinal: usize,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let mut out = Vec::new();
        let mut losses = Vec::new();
        let mut citation_loss_seen = false;
        if let Some(cites) = citations
            && !cites.is_empty()
        {
            citation_loss_seen = true;
            losses.push(loss(
                format!("events[{ordinal}].block.citations"),
                "citations",
                LossReason::UnsupportedSemantic,
                "anthropic text citations; the target face cannot preserve source locations and replay metadata",
            ));
        }
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => {
                    if active.phase != phase {
                        out.push(self.close_message_item());
                    }
                }
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                StreamOutputItemKind::FunctionCall
                | StreamOutputItemKind::CustomToolCall
                | StreamOutputItemKind::ApplyPatchCall
                | StreamOutputItemKind::ApplyPatchResult
                | StreamOutputItemKind::WebSearchCall
                | StreamOutputItemKind::Compaction => {
                    return Err(Error::new(
                        "responses: TextBlock cannot open before the active tool item completes",
                    ));
                }
                StreamOutputItemKind::Redacted | StreamOutputItemKind::EncryptedContent => {}
            }
        }
        if self.active_item.is_none() {
            let (item, added) = self.open_message_item(phase);
            self.active_item = Some(item);
            out.push(added);
        }
        let active = self.active_item.as_mut().expect("message item opened");
        let content_index = active.next_content_index;
        active.next_content_index += 1;
        let part = OutputPart {
            kind: PART_TYPE_OUTPUT_TEXT.to_string(),
            text: text.to_string(),
            annotations: Vec::new(),
            ..Default::default()
        };
        active.content.push(part.clone());
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::Message,
            content_index,
            text: text.to_string(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen,
            reasoning_content: false,
        });
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED.to_string(),
            item_id: Some(active.id.clone()),
            output_index: Some(active.output_index),
            content_index: Some(content_index),
            part: Some(part),
            ..Default::default()
        });
        Ok((out, losses))
    }

    fn start_thinking_block(
        &mut self,
        index: i64,
        thinking: &str,
        signature: Option<&str>,
        kind: Option<&str>,
        ordinal: usize,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                // Consecutive thinking blocks merge into one reasoning item,
                // mirroring the Go reference encoder.
                StreamOutputItemKind::Reasoning => {}
                StreamOutputItemKind::FunctionCall
                | StreamOutputItemKind::CustomToolCall
                | StreamOutputItemKind::ApplyPatchCall
                | StreamOutputItemKind::ApplyPatchResult
                | StreamOutputItemKind::WebSearchCall
                | StreamOutputItemKind::Compaction => {
                    return Err(Error::new(
                        "responses: ThinkingBlock cannot open before the active tool item completes",
                    ));
                }
                StreamOutputItemKind::Redacted | StreamOutputItemKind::EncryptedContent => {}
            }
        }
        if self.active_item.is_none() {
            let (item, added) = self.open_reasoning_item();
            self.active_item = Some(item);
            out.push(added);
        }
        let active = self.active_item.as_mut().expect("reasoning item active");
        let reasoning_content = kind == Some(oxa_ir::THINKING_KIND_REASONING_TEXT);
        let (content_index, part_added) = if reasoning_content {
            let content_index = active.next_content_index;
            active.next_content_index += 1;
            let part = OutputPart {
                kind: PART_TYPE_REASONING_TEXT.to_string(),
                text: thinking.to_string(),
                ..Default::default()
            };
            active.content.push(part.clone());
            let part_added = StreamEvent {
                kind: EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED.to_string(),
                item_id: Some(active.id.clone()),
                output_index: Some(active.output_index),
                content_index: Some(content_index),
                part: Some(part.clone()),
                ..Default::default()
            };
            (content_index, part_added)
        } else {
            let content_index = active.next_summary_index;
            active.next_summary_index += 1;
            let part = OutputPart {
                kind: PART_TYPE_OUTPUT_TEXT.to_string(),
                text: thinking.to_string(),
                annotations: Vec::new(),
                ..Default::default()
            };
            active.summary.push(part.clone());
            let part_added = StreamEvent {
                kind: EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED.to_string(),
                item_id: Some(active.id.clone()),
                output_index: Some(active.output_index),
                content_index: Some(content_index),
                part: Some(part.clone()),
                ..Default::default()
            };
            (content_index, part_added)
        };
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::Reasoning,
            content_index,
            text: thinking.to_string(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content,
        });
        out.push(part_added);
        let losses = if signature.is_some_and(|signature| !signature.is_empty()) {
            self.part_signature_reported = true;
            vec![loss(
                format!("events[{ordinal}].block"),
                "signature",
                LossReason::UnmappedField,
                "Responses carries no signature on message content parts or function_call items",
            )]
        } else {
            Vec::new()
        };
        Ok((out, losses))
    }

    fn start_function_call_block(
        &mut self,
        index: i64,
        id: &str,
        name: &str,
        input: &str,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if id.is_empty() || name.is_empty() {
            return Err(Error::new(
                "responses: ToolUseBlock requires nonempty ID and name",
            ));
        }
        self.tool_calls += 1;
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                StreamOutputItemKind::FunctionCall
                | StreamOutputItemKind::CustomToolCall
                | StreamOutputItemKind::ApplyPatchCall
                | StreamOutputItemKind::ApplyPatchResult
                | StreamOutputItemKind::WebSearchCall
                | StreamOutputItemKind::Compaction => {
                    return Err(Error::new(
                        "responses: ToolUseBlock cannot open before the active tool item completes",
                    ));
                }
                StreamOutputItemKind::Redacted | StreamOutputItemKind::EncryptedContent => {}
            }
        }
        let (item, added) = self.open_function_call_item(id, name);
        self.active_item = Some(item);
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::FunctionCall,
            content_index: 0,
            text: String::new(),
            tool_input: input.to_string(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        out.push(added);
        Ok((out, Vec::new()))
    }

    fn stop_text_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Some(active_item) = &mut self.active_item else {
            return Err(Error::new(
                "responses: text block without an active message item",
            ));
        };
        if active_item.kind != StreamOutputItemKind::Message {
            return Err(Error::new(
                "responses: text block without an active message item",
            ));
        }
        let block = self.active_block.take().expect("active block");
        let content_idx = block.content_index as usize;
        active_item.content[content_idx].text = block.text.clone();
        let part = active_item.content[content_idx].clone();
        let item_id = active_item.id.clone();
        let output_index = active_item.output_index;
        Ok((
            vec![
                StreamEvent {
                    kind: EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE.to_string(),
                    item_id: Some(item_id.clone()),
                    output_index: Some(output_index),
                    content_index: Some(block.content_index),
                    text: Some(block.text),
                    ..Default::default()
                },
                StreamEvent {
                    kind: EVENT_TYPE_RESPONSE_CONTENT_PART_DONE.to_string(),
                    item_id: Some(item_id),
                    output_index: Some(output_index),
                    content_index: Some(block.content_index),
                    part: Some(part),
                    ..Default::default()
                },
            ],
            Vec::new(),
        ))
    }

    fn stop_thinking_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if self
            .active_item
            .as_ref()
            .is_none_or(|item| item.kind != StreamOutputItemKind::Reasoning)
        {
            return Err(Error::new(
                "responses: thinking block without an active reasoning item",
            ));
        }
        let block = self.active_block.take().expect("active block");
        let content_index = usize::try_from(block.content_index)
            .map_err(|_| Error::new("responses: negative reasoning content index"))?;
        let active_item = self.active_item.as_mut().expect("reasoning item");
        // The shared reasoning item stays open across consecutive thinking
        // blocks; close_reasoning_item emits output_item.done at the next
        // non-thinking block or at MessageDelta.
        if block.reasoning_content {
            active_item.content[content_index].text = block.text.clone();
            let part = active_item.content[content_index].clone();
            let item_id = active_item.id.clone();
            let output_index = active_item.output_index;
            return Ok((
                vec![
                    StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE.to_string(),
                        item_id: Some(item_id.clone()),
                        output_index: Some(output_index),
                        content_index: Some(block.content_index),
                        text: Some(block.text),
                        ..Default::default()
                    },
                    StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_CONTENT_PART_DONE.to_string(),
                        item_id: Some(item_id),
                        output_index: Some(output_index),
                        content_index: Some(block.content_index),
                        part: Some(part),
                        ..Default::default()
                    },
                ],
                Vec::new(),
            ));
        }
        active_item.summary[content_index].text = block.text;
        let part = active_item.summary[content_index].clone();
        let item_id = active_item.id.clone();
        let output_index = active_item.output_index;
        Ok((
            vec![StreamEvent {
                kind: EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE.to_string(),
                item_id: Some(item_id),
                output_index: Some(output_index),
                content_index: Some(block.content_index),
                part: Some(part),
                ..Default::default()
            }],
            Vec::new(),
        ))
    }

    fn start_custom_tool_call_block(
        &mut self,
        index: i64,
        id: &str,
        name: &str,
        input: &str,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if id.is_empty() || name.is_empty() {
            return Err(Error::new(
                "responses: CustomToolUseBlock requires nonempty ID and name",
            ));
        }
        self.tool_calls += 1;
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                _ => {
                    return Err(Error::new(
                        "responses: custom tool call cannot open before active tool call completes",
                    ));
                }
            }
        }
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let item_id = format!("ctc_{}", self.next_custom_item);
        self.next_custom_item += 1;
        let dot_idx = name.find('.');
        let raw_name = if let Some(idx) = dot_idx {
            &name[idx + 1..]
        } else {
            name
        };
        let namespace = if let Some(idx) = dot_idx {
            &name[..idx]
        } else {
            ""
        };
        self.active_item = Some(StreamOutputItem {
            kind: StreamOutputItemKind::CustomToolCall,
            id: item_id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: id.to_string(),
            name: raw_name.to_string(),
            namespace: namespace.to_string(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: None,
        });
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::CustomToolCall,
            content_index: 0,
            text: String::new(),
            tool_input: input.to_string(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(OutputItem {
                id: item_id,
                kind: ITEM_TYPE_CUSTOM_TOOL_CALL.to_string(),
                call_id: id.to_string(),
                name: raw_name.to_string(),
                namespace: if namespace.is_empty() {
                    None
                } else {
                    Some(namespace.to_string())
                },
                input: Some(String::new()),
                ..OutputItem::default()
            }),
            ..Default::default()
        });
        Ok((out, Vec::new()))
    }

    fn stop_function_call_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Some(active_item) = &mut self.active_item else {
            return Err(Error::new(
                "responses: tool block without an active function_call item",
            ));
        };
        if active_item.kind != StreamOutputItemKind::FunctionCall {
            return Err(Error::new(
                "responses: tool block without an active function_call item",
            ));
        }
        let mut block = self.active_block.take().expect("active block");
        let mut out = Vec::new();
        if block.fragments.is_empty() {
            block.fragments.push(block.tool_input.clone());
            out.push(StreamEvent {
                kind: EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA.to_string(),
                item_id: Some(active_item.id.clone()),
                output_index: Some(active_item.output_index),
                delta: Some(block.tool_input.clone()),
                ..Default::default()
            });
        }
        let arguments = block.fragments.concat();
        if arguments != block.tool_input {
            return Err(Error::new(
                "responses: ToolUseBlock input does not equal concatenated InputJSONDelta fragments",
            ));
        }
        let completed = OutputItem {
            id: active_item.id.clone(),
            kind: ITEM_TYPE_FUNCTION_CALL.to_string(),
            status: STATUS_COMPLETED.to_string(),
            call_id: active_item.call_id.clone(),
            name: active_item.name.clone(),
            namespace: if active_item.namespace.is_empty() {
                None
            } else {
                Some(active_item.namespace.clone())
            },
            arguments: arguments.clone(),
            ..Default::default()
        };
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE.to_string(),
            item_id: Some(active_item.id.clone()),
            output_index: Some(active_item.output_index),
            call_id: Some(active_item.call_id.clone()),
            name: Some(active_item.name.clone()),
            arguments: Some(arguments),
            ..Default::default()
        });
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
            output_index: Some(active_item.output_index),
            item: Some(completed.clone()),
            ..Default::default()
        });
        self.completed.push(completed);
        self.active_item = None;
        Ok((out, Vec::new()))
    }

    fn stop_custom_tool_call_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Some(active_item) = &mut self.active_item else {
            return Err(Error::new(
                "responses: custom tool block without an active item",
            ));
        };
        if active_item.kind != StreamOutputItemKind::CustomToolCall {
            return Err(Error::new(
                "responses: custom tool block without an active custom item",
            ));
        }
        let mut block = self.active_block.take().expect("active block");
        let mut out = Vec::new();
        if block.fragments.is_empty() {
            block.fragments.push(block.tool_input.clone());
            out.push(StreamEvent {
                kind: EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA.to_string(),
                item_id: Some(active_item.id.clone()),
                output_index: Some(active_item.output_index),
                delta: Some(block.tool_input.clone()),
                ..Default::default()
            });
        }
        let input = block.fragments.concat();
        if input != block.tool_input {
            return Err(Error::new(
                "responses: CustomToolUseBlock input does not equal concatenated custom input deltas",
            ));
        }
        let completed = OutputItem {
            id: active_item.id.clone(),
            kind: ITEM_TYPE_CUSTOM_TOOL_CALL.to_string(),
            call_id: active_item.call_id.clone(),
            name: active_item.name.clone(),
            namespace: if active_item.namespace.is_empty() {
                None
            } else {
                Some(active_item.namespace.clone())
            },
            input: Some(input.clone()),
            ..OutputItem::default()
        };
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE.to_string(),
            item_id: Some(active_item.id.clone()),
            output_index: Some(active_item.output_index),
            input: Some(input),
            ..Default::default()
        });
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
            output_index: Some(active_item.output_index),
            item: Some(completed.clone()),
            ..Default::default()
        });
        self.completed.push(completed);
        self.active_item = None;
        Ok((out, Vec::new()))
    }

    fn start_apply_patch_call_block(
        &mut self,
        index: i64,
        block: &Block,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Block::ApplyPatchToolUse { id, operation, .. } = block else {
            unreachable!()
        };
        if id.is_empty() {
            return Err(Error::new(
                "responses: apply_patch_call requires nonempty id",
            ));
        }
        let op_wire = crate::normalize::encode_apply_patch_operation(operation);
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                _ => {
                    return Err(Error::new(
                        "responses: apply_patch_call cannot open before active item completes",
                    ));
                }
            }
        }
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let item_id = format!("apc_{}", self.next_apply_patch_call_item);
        self.next_apply_patch_call_item += 1;
        self.active_item = Some(StreamOutputItem {
            kind: StreamOutputItemKind::ApplyPatchCall,
            id: item_id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: id.clone(),
            name: String::new(),
            namespace: String::new(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: None,
        });
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::ApplyPatchCall,
            content_index: 0,
            text: String::new(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        self.active_apply_patch_call = Some(block.clone());
        self.tool_calls += 1;
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(OutputItem {
                id: item_id,
                kind: "apply_patch_call".to_string(),
                call_id: id.clone(),
                status: "in_progress".to_string(),
                operation: Some(op_wire),
                ..OutputItem::default()
            }),
            ..Default::default()
        });
        Ok((out, Vec::new()))
    }

    fn stop_apply_patch_call_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Some(active_item) = &mut self.active_item else {
            return Err(Error::new(
                "responses: apply_patch_call block without active item",
            ));
        };
        let Some(Block::ApplyPatchToolUse {
            id,
            status,
            operation,
            ..
        }) = self.active_apply_patch_call.take()
        else {
            return Err(Error::new("responses: apply_patch_call missing block"));
        };
        self.active_block = None;
        let status_str = match status {
            oxa_ir::ApplyPatchCallStatus::InProgress => "in_progress",
            oxa_ir::ApplyPatchCallStatus::Completed => "completed",
        };
        let op_wire = crate::normalize::encode_apply_patch_operation(&operation);
        let completed = OutputItem {
            id: active_item.id.clone(),
            kind: "apply_patch_call".to_string(),
            call_id: id,
            status: status_str.to_string(),
            operation: Some(op_wire),
            ..OutputItem::default()
        };
        let out = vec![StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
            output_index: Some(active_item.output_index),
            item: Some(completed.clone()),
            ..Default::default()
        }];
        self.completed.push(completed);
        self.active_item = None;
        Ok((out, Vec::new()))
    }

    fn start_apply_patch_result_block(
        &mut self,
        index: i64,
        block: &Block,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Block::ApplyPatchToolResult {
            tool_use_id,
            status,
            output,
            ..
        } = block
        else {
            unreachable!()
        };
        if tool_use_id.is_empty() {
            return Err(Error::new(
                "responses: apply_patch_call_output requires nonempty tool_use_id",
            ));
        }
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                _ => {
                    return Err(Error::new(
                        "responses: apply_patch_call_output cannot open before active item completes",
                    ));
                }
            }
        }
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let item_id = format!("apco_{}", self.next_apply_patch_result_item);
        self.next_apply_patch_result_item += 1;
        self.active_item = Some(StreamOutputItem {
            kind: StreamOutputItemKind::ApplyPatchResult,
            id: item_id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: tool_use_id.clone(),
            name: String::new(),
            namespace: String::new(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: None,
        });
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::ApplyPatchResult,
            content_index: 0,
            text: String::new(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        self.active_apply_patch_result = Some(block.clone());
        let status_str = match status {
            oxa_ir::ApplyPatchResultStatus::Completed => "completed",
            oxa_ir::ApplyPatchResultStatus::Failed => "failed",
        };
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(OutputItem {
                id: item_id,
                kind: "apply_patch_call_output".to_string(),
                call_id: tool_use_id.clone(),
                status: status_str.to_string(),
                output: output.as_ref().map(|s| OutputValue::Text(s.clone())),
                ..OutputItem::default()
            }),
            ..Default::default()
        });
        Ok((out, Vec::new()))
    }

    fn stop_apply_patch_result_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let Some(active_item) = &mut self.active_item else {
            return Err(Error::new(
                "responses: apply_patch_call_output block without active item",
            ));
        };
        let Some(Block::ApplyPatchToolResult {
            tool_use_id,
            status,
            output,
            ..
        }) = self.active_apply_patch_result.take()
        else {
            return Err(Error::new(
                "responses: apply_patch_call_output missing block",
            ));
        };
        self.active_block = None;
        let status_str = match status {
            oxa_ir::ApplyPatchResultStatus::Completed => "completed",
            oxa_ir::ApplyPatchResultStatus::Failed => "failed",
        };
        let completed = OutputItem {
            id: active_item.id.clone(),
            kind: "apply_patch_call_output".to_string(),
            call_id: tool_use_id,
            status: status_str.to_string(),
            output: output.map(OutputValue::Text),
            ..OutputItem::default()
        };
        let out = vec![StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
            output_index: Some(active_item.output_index),
            item: Some(completed.clone()),
            ..Default::default()
        }];
        self.completed.push(completed);
        self.active_item = None;
        Ok((out, Vec::new()))
    }

    fn open_message_item(&mut self, phase: &str) -> (StreamOutputItem, StreamEvent) {
        let id = stream_generated_item_id("msg", self.next_message_item);
        self.next_message_item += 1;
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let item = StreamOutputItem {
            kind: StreamOutputItemKind::Message,
            id: id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: phase.to_string(),
            call_id: String::new(),
            name: String::new(),
            namespace: String::new(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: None,
        };
        let event = StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(OutputItem {
                id,
                kind: ITEM_TYPE_MESSAGE.to_string(),
                status: STATUS_IN_PROGRESS.to_string(),
                role: ROLE_ASSISTANT.to_string(),
                phase: crate::standard_fields::phase_ptr(phase),
                ..Default::default()
            }),
            ..Default::default()
        };
        (item, event)
    }

    fn open_function_call_item(
        &mut self,
        call_id: &str,
        name: &str,
    ) -> (StreamOutputItem, StreamEvent) {
        let id = stream_generated_item_id("fc", self.next_function_item);
        self.next_function_item += 1;
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let dot_idx = name.find('.');
        let raw_name = if let Some(idx) = dot_idx {
            &name[idx + 1..]
        } else {
            name
        };
        let namespace = if let Some(idx) = dot_idx {
            &name[..idx]
        } else {
            ""
        };
        let item = StreamOutputItem {
            kind: StreamOutputItemKind::FunctionCall,
            id: id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: call_id.to_string(),
            name: raw_name.to_string(),
            namespace: namespace.to_string(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: None,
        };
        let event = StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(OutputItem {
                id,
                kind: ITEM_TYPE_FUNCTION_CALL.to_string(),
                status: STATUS_IN_PROGRESS.to_string(),
                call_id: call_id.to_string(),
                name: raw_name.to_string(),
                namespace: if namespace.is_empty() {
                    None
                } else {
                    Some(namespace.to_string())
                },
                arguments: String::new(),
                ..Default::default()
            }),
            ..Default::default()
        };
        (item, event)
    }

    fn open_reasoning_item(&mut self) -> (StreamOutputItem, StreamEvent) {
        let id = stream_generated_item_id("rs", self.next_reasoning_item);
        self.next_reasoning_item += 1;
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let item = StreamOutputItem {
            kind: StreamOutputItemKind::Reasoning,
            id: id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: String::new(),
            name: String::new(),
            namespace: String::new(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: None,
        };
        let event = StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(OutputItem {
                id,
                kind: ITEM_TYPE_REASONING.to_string(),
                status: STATUS_IN_PROGRESS.to_string(),
                ..Default::default()
            }),
            ..Default::default()
        };
        (item, event)
    }

    fn close_reasoning_item(&mut self) -> StreamEvent {
        let item = self
            .active_item
            .take()
            .expect("active reasoning item to close");
        let completed = OutputItem {
            id: item.id,
            kind: ITEM_TYPE_REASONING.to_string(),
            status: STATUS_COMPLETED.to_string(),
            summary: item.summary,
            content: item.content,
            encrypted_content: item.encrypted_content,
            ..Default::default()
        };
        let event = StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
            output_index: Some(item.output_index),
            item: Some(completed.clone()),
            ..Default::default()
        };
        self.completed.push(completed);
        event
    }

    fn close_message_item(&mut self) -> StreamEvent {
        let item = self
            .active_item
            .take()
            .expect("active message item to close");
        let completed = OutputItem {
            id: item.id,
            kind: ITEM_TYPE_MESSAGE.to_string(),
            status: STATUS_COMPLETED.to_string(),
            role: ROLE_ASSISTANT.to_string(),
            content: item.content,
            phase: crate::standard_fields::phase_ptr(&item.phase),
            ..Default::default()
        };
        let event = StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
            output_index: Some(item.output_index),
            item: Some(completed.clone()),
            ..Default::default()
        };
        self.completed.push(completed);
        event
    }

    fn terminal(
        &self,
        delta: &Event,
        terminal: Option<&Terminal>,
    ) -> Result<(StreamEvent, Vec<Loss>), Error> {
        let Event::MessageDelta {
            stop_reason, usage, ..
        } = delta
        else {
            return Err(Error::new("expected MessageDelta"));
        };
        let usage = crate::standard_fields::encode_usage(usage)?;
        let mut response = Response {
            id: self.id.clone(),
            object: OBJECT_RESPONSE.to_string(),
            model: self.model.clone(),
            output: Vec::new(),
            usage: Some(usage),
            ..Default::default()
        };
        if let Some(terminal) = terminal {
            match terminal.category {
                TerminalCategory::Incomplete => {
                    response.status = STATUS_INCOMPLETE.to_string();
                    response.incomplete_details = Some(IncompleteWire {
                        reason: terminal.native.clone().unwrap_or_default(),
                    });
                    return Ok((
                        StreamEvent {
                            kind: EVENT_TYPE_RESPONSE_INCOMPLETE.to_string(),
                            response: Some(response),
                            ..Default::default()
                        },
                        Vec::new(),
                    ));
                }
                TerminalCategory::Failed => {
                    response.status = STATUS_FAILED.to_string();
                    let has_refusal = self
                        .completed
                        .iter()
                        .any(|item| item.content.iter().any(|part| part.kind == "refusal"));
                    if has_refusal {
                        response.error = Some(ErrorWire {
                            code: "server_error".to_string(),
                            message: String::new(),
                        });
                    }
                    return Ok((
                        StreamEvent {
                            kind: EVENT_TYPE_RESPONSE_FAILED.to_string(),
                            response: Some(response),
                            ..Default::default()
                        },
                        Vec::new(),
                    ));
                }
                _ => {}
            }
        }
        match stop_reason {
            StopReason::EndTurn | StopReason::ToolUse => {
                response.status = STATUS_COMPLETED.to_string();
                Ok((
                    StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_COMPLETED.to_string(),
                        response: Some(response),
                        ..Default::default()
                    },
                    Vec::new(),
                ))
            }
            StopReason::MaxTokens => {
                response.status = STATUS_INCOMPLETE.to_string();
                response.incomplete_details = Some(IncompleteWire {
                    reason: INCOMPLETE_REASON_MAX_OUTPUT_TOKENS.to_string(),
                });
                Ok((
                    StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_INCOMPLETE.to_string(),
                        response: Some(response),
                        ..Default::default()
                    },
                    Vec::new(),
                ))
            }
            StopReason::Refusal => {
                response.status = STATUS_FAILED.to_string();
                response.error = Some(ErrorWire {
                    code: ERROR_CODE_REFUSAL.to_string(),
                    message: String::new(),
                });
                Ok((
                    StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_FAILED.to_string(),
                        response: Some(response),
                        ..Default::default()
                    },
                    Vec::new(),
                ))
            }
            StopReason::StopSequence => {
                response.status = STATUS_COMPLETED.to_string();
                Ok((
                    StreamEvent {
                        kind: EVENT_TYPE_RESPONSE_COMPLETED.to_string(),
                        response: Some(response),
                        ..Default::default()
                    },
                    vec![loss(
                        "status",
                        "stop_sequence",
                        LossReason::UnmappedValue,
                        "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
                    )],
                ))
            }
            StopReason::Other => Err(Error::new(
                "responses: stop reason \"other\" has no Responses equivalent",
            )),
        }
    }
    fn start_encrypted_content_block(
        &mut self,
        index: i64,
        data: &str,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if data.is_empty() {
            return Err(Error::new("responses: encrypted_content data is required"));
        }
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => {
                    if !active.encrypted_content.is_empty() {
                        out.push(self.close_reasoning_item());
                    }
                }
                _ => {
                    return Err(Error::new(
                        "responses: encrypted_content cannot open before active item completes",
                    ));
                }
            }
        }
        if self.active_item.is_none() {
            let (item, added) = self.open_reasoning_item();
            self.active_item = Some(item);
            out.push(added);
        }
        if let Some(active) = &mut self.active_item {
            active.encrypted_content = data.to_string();
        }
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::EncryptedContent,
            content_index: 0,
            text: String::new(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        Ok((out, Vec::new()))
    }

    fn start_compaction_block(
        &mut self,
        index: i64,
        id: &str,
        encrypted_content: &str,
        created_by: &str,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        if encrypted_content.is_empty() {
            return Err(Error::new(
                "responses: compaction item encrypted_content is required",
            ));
        }
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                _ => {
                    return Err(Error::new(
                        "responses: compaction cannot open before the active item completes",
                    ));
                }
            }
        }
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let wire_item = OutputItem {
            kind: crate::types::ITEM_TYPE_COMPACTION.to_string(),
            id: if id.is_empty() {
                "cmp_abc123".to_string()
            } else {
                id.to_string()
            },
            encrypted_content: encrypted_content.to_string(),
            created_by: created_by.to_string(),
            ..OutputItem::default()
        };
        self.active_item = Some(StreamOutputItem {
            kind: StreamOutputItemKind::Compaction,
            id: wire_item.id.clone(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: String::new(),
            name: String::new(),
            namespace: String::new(),
            encrypted_content: String::new(),
            web_search_item: None,
            compaction_item: Some(wire_item.clone()),
        });
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::Compaction,
            content_index: 0,
            text: String::new(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(wire_item),
            ..StreamEvent::default()
        });
        Ok((out, Vec::new()))
    }

    fn stop_compaction_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let item = self
            .active_item
            .take()
            .ok_or_else(|| Error::new("responses: compaction stop without active item"))?;
        let wire_item = item
            .compaction_item
            .ok_or_else(|| Error::new("responses: compaction item missing"))?;
        self.completed.push(wire_item.clone());
        self.active_block = None;
        Ok((
            vec![StreamEvent {
                kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
                output_index: Some(item.output_index),
                item: Some(wire_item),
                ..StreamEvent::default()
            }],
            Vec::new(),
        ))
    }

    fn start_web_search_block(
        &mut self,
        index: i64,
        id: &str,
        status: &str,
        action: &serde_json::Value,
        extra: &std::collections::BTreeMap<String, serde_json::Value>,
        ordinal: usize,
    ) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        oxa_ir::validate_web_search_extra(extra).map_err(|e| Error::new(e.to_string()))?;
        oxa_ir::inspect_web_search_call(id, status, action, &format!("events[{ordinal}].block"))
            .map_err(|e| Error::new(e.to_string()))?;
        let mut out = Vec::new();
        if let Some(active) = &self.active_item {
            match active.kind {
                StreamOutputItemKind::Message => out.push(self.close_message_item()),
                StreamOutputItemKind::Reasoning => out.push(self.close_reasoning_item()),
                _ => {
                    return Err(Error::new(
                        "responses: web_search_call cannot open before active item completes",
                    ));
                }
            }
        }
        let output_index = self.next_output_index;
        self.next_output_index += 1;
        let mut extra_map = extra.clone();
        extra_map.remove("type");
        extra_map.remove("id");
        extra_map.remove("status");
        extra_map.remove("action");
        let wire_item = OutputItem {
            kind: "web_search_call".to_string(),
            id: id.to_string(),
            status: status.to_string(),
            action: Some(action.clone()),
            extra: extra_map,
            ..OutputItem::default()
        };
        self.active_item = Some(StreamOutputItem {
            kind: StreamOutputItemKind::WebSearchCall,
            id: id.to_string(),
            output_index,
            summary: Vec::new(),
            content: Vec::new(),
            next_summary_index: 0,
            next_content_index: 0,
            phase: String::new(),
            call_id: String::new(),
            name: String::new(),
            namespace: String::new(),
            encrypted_content: String::new(),
            web_search_item: Some(wire_item.clone()),
            compaction_item: None,
        });
        self.active_block = Some(StreamEncodeBlock {
            index,
            kind: StreamOutputItemKind::WebSearchCall,
            content_index: 0,
            text: String::new(),
            tool_input: String::new(),
            fragments: Vec::new(),
            citation_loss_seen: false,
            reasoning_content: false,
        });
        out.push(StreamEvent {
            kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED.to_string(),
            output_index: Some(output_index),
            item: Some(wire_item),
            ..StreamEvent::default()
        });
        Ok((out, Vec::new()))
    }

    fn stop_web_search_block(&mut self) -> Result<(Vec<StreamEvent>, Vec<Loss>), Error> {
        let item = self
            .active_item
            .take()
            .ok_or_else(|| Error::new("responses: web_search_call stop without active item"))?;
        let wire_item = item
            .web_search_item
            .ok_or_else(|| Error::new("responses: web_search_call item missing"))?;
        self.completed.push(wire_item.clone());
        self.active_block = None;
        Ok((
            vec![StreamEvent {
                kind: EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE.to_string(),
                output_index: Some(item.output_index),
                item: Some(wire_item),
                ..StreamEvent::default()
            }],
            Vec::new(),
        ))
    }
}

fn stream_generated_item_id(prefix: &str, ordinal: usize) -> String {
    format!("{prefix}_abc{:03}", 123 + 333 * ordinal)
}
