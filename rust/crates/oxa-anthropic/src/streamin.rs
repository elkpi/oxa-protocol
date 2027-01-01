//! Anthropic Messages streaming decoder: converts wire stream events into IR events (face → IR).

use std::collections::HashSet;

use oxa_ir::{Block, Delta, Event, Loss, LossReason, StopReason, Usage};

use crate::config::Config;
use crate::decode::decode_stop_reason;
use crate::error::Error;
use crate::normalize::loss;
use crate::types::{
    BLOCK_TYPE_REDACTED_THINKING, BLOCK_TYPE_TEXT, BLOCK_TYPE_THINKING, BLOCK_TYPE_TOOL_USE,
    DELTA_TYPE_CITATIONS, DELTA_TYPE_INPUT_JSON_DELTA, DELTA_TYPE_SIGNATURE_DELTA,
    DELTA_TYPE_TEXT_DELTA, DELTA_TYPE_THINKING_DELTA, EVENT_TYPE_CONTENT_BLOCK_DELTA,
    EVENT_TYPE_CONTENT_BLOCK_START, EVENT_TYPE_CONTENT_BLOCK_STOP, EVENT_TYPE_MESSAGE_DELTA,
    EVENT_TYPE_MESSAGE_START, EVENT_TYPE_MESSAGE_STOP, StreamEvent,
};

/// Incrementally converts an Anthropic Messages event stream into IR events.
pub struct StreamDecoder {
    config: Config,
    losses: Vec<Loss>,
    started: bool,
    next_index: i64,
    next_ir_index: i64,
    open_index: i64,
    open_ir_index: i64,
    block_open: bool,
    open_tool: bool,
    open_thinking: bool,
    open_redacted: bool,
    thinking_signature_seen: bool,
    tool_id: String,
    tool_name: String,
    tool_input: String,
    tool_parts: Vec<String>,
    skipped_open: bool,
    skipped: HashSet<i64>,
    delta_seen: bool,
    stop: Option<StopReason>,
    stop_seq: Option<String>,
    resumption: Option<oxa_ir::Resumption>,
    usage: Usage,
    stopped: bool,
    flushed: bool,
    signature_collector: Option<oxa_ir::SignatureCollector>,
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

    /// Creates a new decoder for an Anthropic Messages stream.
    pub fn new(config: &Config) -> Self {
        StreamDecoder {
            config: config.clone(),
            losses: Vec::new(),
            started: false,
            next_index: 0,
            next_ir_index: 0,
            open_index: 0,
            open_ir_index: 0,
            block_open: false,
            open_tool: false,
            open_thinking: false,
            open_redacted: false,
            thinking_signature_seen: false,
            tool_id: String::new(),
            tool_name: String::new(),
            tool_input: String::new(),
            tool_parts: Vec::new(),
            skipped_open: false,
            skipped: HashSet::new(),
            delta_seen: false,
            stop: None,
            stop_seq: None,
            resumption: None,
            usage: Usage::default(),
            stopped: false,
            flushed: false,
            signature_collector: None,
        }
    }

    /// Opts this decoder into collecting signature bindings for closed
    /// blocks (spec/20 §2.6). The native origin is `anthropic`.
    pub fn with_signature_bindings(mut self) -> Self {
        self.signature_collector = Some(oxa_ir::SignatureCollector::new(
            oxa_ir::SignatureOrigin::Anthropic,
        ));
        self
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

    /// Pushes one wire stream event and returns any completed IR events.
    /// Successful batches feed the signature binding collector (spec/20
    /// §2.6), so typed and raw entries behave identically.
    pub fn feed(&mut self, ev: &StreamEvent) -> Result<Vec<Event>, Error> {
        let events = self.feed_inner(ev)?;
        self.observe(&events);
        Ok(events)
    }

    fn feed_inner(&mut self, ev: &StreamEvent) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("anthropic: event fed after stream flush"));
        }
        if self.stopped {
            return Err(Error::new("anthropic: event fed after message_stop"));
        }

        match ev.kind.as_str() {
            EVENT_TYPE_MESSAGE_START => {
                if self.started {
                    return Err(Error::new("anthropic: duplicate message_start"));
                }
                let Some(msg) = &ev.message else {
                    return Err(Error::new("anthropic: message_start without message"));
                };
                self.started = true;
                Ok(vec![Event::MessageStart {
                    id: msg.id.clone(),
                    model: self.config.map_model(&msg.model),
                }])
            }
            EVENT_TYPE_CONTENT_BLOCK_START => {
                if !self.started {
                    return Err(Error::new(
                        "anthropic: content_block_start before message_start",
                    ));
                }
                if self.block_open || self.skipped_open {
                    return Err(Error::new(
                        "anthropic: content_block_start with a block still open",
                    ));
                }
                let index = ev.index.unwrap_or(-1);
                if index != self.next_index {
                    return Err(Error::new(format!(
                        "anthropic: content_block_start index {}, want {}",
                        index, self.next_index
                    )));
                }
                let Some(block) = &ev.content_block else {
                    self.next_index += 1;
                    self.skipped.insert(index);
                    self.skipped_open = true;
                    self.losses.push(loss(
                        format!("content_block_start[{index}].content_block.type"),
                        "content_block.type",
                        LossReason::UnsupportedSemantic,
                        "Anthropic streaming block has no content_block payload; the index is skipped",
                    ));
                    return Ok(Vec::new());
                };
                if block.kind == BLOCK_TYPE_TOOL_USE {
                    if block.id.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: content_block_start[{index}].content_block.id is required"
                        )));
                    }
                    if block.name.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: content_block_start[{index}].content_block.name is required"
                        )));
                    }
                    self.next_index += 1;
                    self.block_open = true;
                    self.open_tool = true;
                    self.open_thinking = false;
                    self.open_index = index;
                    self.open_ir_index = self.next_ir_index;
                    self.next_ir_index += 1;
                    self.tool_id = block.id.clone();
                    self.tool_name = block.name.clone();
                    self.tool_input = block
                        .input
                        .as_deref()
                        .map(serde_json::value::RawValue::get)
                        .unwrap_or("")
                        .to_string();
                    self.tool_parts.clear();
                    return Ok(Vec::new());
                }
                if block.kind == BLOCK_TYPE_THINKING {
                    let thinking = block.thinking.as_deref().unwrap_or_default();
                    self.next_index += 1;
                    self.block_open = true;
                    self.open_tool = false;
                    self.open_thinking = true;
                    self.thinking_signature_seen = false;
                    self.open_index = index;
                    self.open_ir_index = self.next_ir_index;
                    self.next_ir_index += 1;
                    return Ok(vec![Event::ContentBlockStart {
                        index: self.open_ir_index,
                        block: Block::Thinking {
                            thinking: thinking.to_string(),
                            signature: block.signature.clone(),
                            native: Vec::new(),
                            kind: None,
                        },
                    }]);
                }
                if block.kind == BLOCK_TYPE_REDACTED_THINKING {
                    let Some(data) = block.data.as_deref() else {
                        return Err(Error::new(format!(
                            "anthropic: content_block_start[{index}].content_block.data is required"
                        )));
                    };
                    self.next_index += 1;
                    self.block_open = true;
                    self.open_tool = false;
                    self.open_thinking = false;
                    self.open_redacted = true;
                    self.open_index = index;
                    self.open_ir_index = self.next_ir_index;
                    self.next_ir_index += 1;
                    return Ok(vec![Event::ContentBlockStart {
                        index: self.open_ir_index,
                        block: Block::RedactedThinking {
                            data: data.to_string(),
                            native: Vec::new(),
                        },
                    }]);
                }
                if block.kind != BLOCK_TYPE_TEXT {
                    self.next_index += 1;
                    self.skipped.insert(index);
                    self.skipped_open = true;
                    self.losses.push(loss(
                        format!("content_block_start[{index}].content_block.type"),
                        "content_block.type",
                        LossReason::UnsupportedSemantic,
                        format!(
                            "Anthropic streaming block type {:?} is not decodable in M7; the index is skipped",
                            block.kind
                        ),
                    ));
                    return Ok(Vec::new());
                }
                self.next_index += 1;
                self.block_open = true;
                self.open_tool = false;
                self.open_thinking = false;
                self.open_redacted = false;
                self.open_index = index;
                self.open_ir_index = self.next_ir_index;
                self.next_ir_index += 1;
                let (cites, cite_losses) = if block.citations.is_some() {
                    crate::normalize::decode_text_citations(
                        block.citations.as_ref(),
                        &format!("content_block_start[{index}].content_block.citations"),
                        false,
                    )?
                } else {
                    (None, Vec::new())
                };
                self.losses.extend(cite_losses);
                Ok(vec![Event::ContentBlockStart {
                    index: self.open_ir_index,
                    block: Block::Text {
                        logprobs: None,
                        text: block.text.clone(),
                        citations: cites,
                        native: Vec::new(),
                        signature: None,
                        phase: None,
                    },
                }])
            }
            EVENT_TYPE_CONTENT_BLOCK_DELTA => {
                if !self.started {
                    return Err(Error::new(
                        "anthropic: content_block_delta before message_start",
                    ));
                }
                let Some(delta) = &ev.delta else {
                    return Err(Error::new("anthropic: content_block_delta without delta"));
                };
                let index = ev.index.unwrap_or(-1);
                if self.skipped.contains(&index) {
                    return Ok(Vec::new());
                }
                if !self.block_open || index != self.open_index {
                    return Err(Error::new(format!(
                        "anthropic: content_block_delta index {} does not match the open block",
                        index
                    )));
                }
                if self.open_redacted {
                    return Err(Error::new(
                        "anthropic: content_block_delta on redacted_thinking block",
                    ));
                }
                if self.open_tool {
                    match delta.kind.as_str() {
                        DELTA_TYPE_TEXT_DELTA => {
                            return Err(Error::new("anthropic: text_delta on tool_use block"));
                        }
                        DELTA_TYPE_INPUT_JSON_DELTA => {
                            self.tool_parts
                                .push(delta.partial_json.clone().unwrap_or_default());
                            return Ok(Vec::new());
                        }
                        _ => {}
                    }
                }
                if self.open_thinking {
                    return match delta.kind.as_str() {
                        DELTA_TYPE_THINKING_DELTA => {
                            if self.thinking_signature_seen {
                                return Err(Error::new(
                                    "anthropic: thinking_delta after signature_delta",
                                ));
                            }
                            let Some(thinking) = delta.thinking.as_deref() else {
                                return Err(Error::new(
                                    "anthropic: thinking_delta without thinking",
                                ));
                            };
                            Ok(vec![Event::ContentBlockDelta {
                                index: self.open_ir_index,
                                delta: Delta::ThinkingDelta {
                                    text: thinking.to_string(),
                                },
                            }])
                        }
                        DELTA_TYPE_SIGNATURE_DELTA => {
                            if self.thinking_signature_seen {
                                return Err(Error::new("anthropic: duplicate signature_delta"));
                            }
                            let Some(signature) = delta.signature.as_deref() else {
                                return Err(Error::new(
                                    "anthropic: signature_delta without signature",
                                ));
                            };
                            self.thinking_signature_seen = true;
                            Ok(vec![Event::ContentBlockDelta {
                                index: self.open_ir_index,
                                delta: Delta::SignatureDelta {
                                    signature: signature.to_string(),
                                },
                            }])
                        }
                        other => Err(Error::new(format!(
                            "anthropic: delta {other} on thinking block"
                        ))),
                    };
                }
                match delta.kind.as_str() {
                    DELTA_TYPE_TEXT_DELTA => Ok(vec![Event::ContentBlockDelta {
                        index: self.open_ir_index,
                        delta: Delta::TextDelta {
                            text: delta.text.clone(),
                        },
                    }]),
                    DELTA_TYPE_CITATIONS => {
                        let Some(ref raw_cite) = delta.citation else {
                            return Err(Error::new("anthropic: citations_delta without citation"));
                        };
                        let cite_arr = serde_json::Value::Array(vec![raw_cite.clone()]);
                        let (cites, cite_losses) = crate::normalize::decode_text_citations(
                            Some(&cite_arr),
                            &format!("content_block_delta[{index}].delta.citation"),
                            false,
                        )?;
                        self.losses.extend(cite_losses);
                        if let Some(cites) = cites
                            && !cites.is_empty()
                        {
                            Ok(vec![Event::ContentBlockDelta {
                                index: self.open_ir_index,
                                delta: Delta::CitationDelta {
                                    citation: cites.into_iter().next().unwrap(),
                                },
                            }])
                        } else {
                            Ok(Vec::new())
                        }
                    }
                    DELTA_TYPE_INPUT_JSON_DELTA => {
                        Err(Error::new("anthropic: input_json_delta on non-tool block"))
                    }
                    DELTA_TYPE_THINKING_DELTA | DELTA_TYPE_SIGNATURE_DELTA => Err(Error::new(
                        "anthropic: thinking delta on non-thinking block",
                    )),
                    other => {
                        self.losses.push(loss(
                            format!("content_block_delta[{index}].delta.type"),
                            "delta.type",
                            LossReason::UnsupportedSemantic,
                            format!("Anthropic delta type {other:?} has no IR equivalent"),
                        ));
                        Ok(Vec::new())
                    }
                }
            }
            EVENT_TYPE_CONTENT_BLOCK_STOP => {
                if !self.started {
                    return Err(Error::new(
                        "anthropic: content_block_stop before message_start",
                    ));
                }
                let index = ev.index.unwrap_or(-1);
                if self.skipped.remove(&index) {
                    self.skipped_open = false;
                    return Ok(Vec::new());
                }
                if !self.block_open || index != self.open_index {
                    return Err(Error::new(format!(
                        "anthropic: content_block_stop index {} does not match the open block",
                        index
                    )));
                }
                if self.open_redacted {
                    self.block_open = false;
                    self.open_redacted = false;
                    return Ok(vec![Event::ContentBlockStop {
                        index: self.open_ir_index,
                    }]);
                }
                if self.open_tool {
                    let full_input = if !self.tool_parts.is_empty() {
                        self.tool_parts.concat()
                    } else {
                        if self.tool_input.is_empty() {
                            return Err(Error::new("anthropic: tool_use input is required"));
                        }
                        self.tool_input.clone()
                    };

                    let custom_input = crate::normalize::extract_custom_input(&full_input);
                    if let Some(custom_text) = custom_input {
                        let id = std::mem::take(&mut self.tool_id);
                        let name = std::mem::take(&mut self.tool_name);
                        let events = vec![
                            Event::ContentBlockStart {
                                index: self.open_ir_index,
                                block: Block::CustomToolUse {
                                    id,
                                    name,
                                    input: custom_text.clone(),
                                    native: Vec::new(),
                                },
                            },
                            Event::ContentBlockDelta {
                                index: self.open_ir_index,
                                delta: Delta::CustomToolInputDelta { text: custom_text },
                            },
                            Event::ContentBlockStop {
                                index: self.open_ir_index,
                            },
                        ];
                        self.block_open = false;
                        self.open_tool = false;
                        self.tool_input.clear();
                        self.tool_parts.clear();
                        return Ok(events);
                    }

                    let deltas = if !self.tool_parts.is_empty() {
                        self.tool_parts
                            .iter()
                            .map(|part| Event::ContentBlockDelta {
                                index: self.open_ir_index,
                                delta: Delta::InputJsonDelta {
                                    partial_json: part.clone(),
                                },
                            })
                            .collect::<Vec<_>>()
                    } else {
                        vec![Event::ContentBlockDelta {
                            index: self.open_ir_index,
                            delta: Delta::InputJsonDelta {
                                partial_json: full_input.clone(),
                            },
                        }]
                    };

                    let mut events = vec![Event::ContentBlockStart {
                        index: self.open_ir_index,
                        block: Block::ToolUse {
                            id: std::mem::take(&mut self.tool_id),
                            name: std::mem::take(&mut self.tool_name),
                            input: full_input,
                            native: Vec::new(),
                            signature: None,
                        },
                    }];
                    events.extend(deltas);
                    events.push(Event::ContentBlockStop {
                        index: self.open_ir_index,
                    });
                    self.block_open = false;
                    self.open_tool = false;
                    self.tool_input.clear();
                    self.tool_parts.clear();
                    return Ok(events);
                }
                self.block_open = false;
                self.open_thinking = false;
                self.thinking_signature_seen = false;
                Ok(vec![Event::ContentBlockStop {
                    index: self.open_ir_index,
                }])
            }
            EVENT_TYPE_MESSAGE_DELTA => {
                if !self.started {
                    return Err(Error::new("anthropic: message_delta before message_start"));
                }
                if self.block_open || self.skipped_open {
                    return Err(Error::new(
                        "anthropic: message_delta with a block still open",
                    ));
                }
                let Some(delta) = &ev.delta else {
                    return Err(Error::new("anthropic: message_delta without delta"));
                };
                let (stop, stop_loss) =
                    decode_stop_reason(delta.stop_reason.as_deref().unwrap_or(""))?;
                let usage = if let Some(usage) = &ev.usage {
                    let parsed = Usage {
                        input_tokens: usage.input_tokens,
                        output_tokens: usage.output_tokens,
                        cache_creation_input_tokens: usage.cache_creation_input_tokens,
                        cache_read_input_tokens: usage.cache_read_input_tokens,
                        ..Usage::default()
                    };
                    oxa_ir::validate_usage(&parsed)
                        .map_err(|error| Error::new(format!("anthropic: {error}")))?;
                    Some(parsed)
                } else {
                    None
                };
                if let Some(l) = stop_loss {
                    self.losses.push(l);
                }
                if let Some(ref stop_details) = delta.stop_details {
                    let Some(obj) = stop_details.as_object() else {
                        return Err(Error::new(
                            "anthropic: delta.stop_details must be an object",
                        ));
                    };
                    if let Some(raw_resumption) = obj.get("resumption") {
                        let Some(robj) = raw_resumption.as_object() else {
                            return Err(Error::new(
                                "anthropic: delta.stop_details.resumption must be an object",
                            ));
                        };
                        let Some(kind) = robj
                            .get("type")
                            .and_then(serde_json::Value::as_str)
                            .filter(|value| !value.is_empty())
                        else {
                            return Err(Error::new(
                                "anthropic: delta.stop_details.resumption.type must be a non-empty string",
                            ));
                        };
                        let token = match robj.get("token") {
                            None | Some(serde_json::Value::Null) => None,
                            Some(serde_json::Value::String(value)) => Some(value.clone()),
                            Some(_) => {
                                return Err(Error::new(
                                    "anthropic: delta.stop_details.resumption.token must be a string or null",
                                ));
                            }
                        };
                        if kind != "available"
                            && kind != "unavailable"
                            && kind != "available_on_other_model"
                        {
                            self.losses.push(loss(
                                "delta.stop_details.resumption.type",
                                "type",
                                LossReason::UnmappedValue,
                                oxa_ir::RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL,
                            ));
                        }
                        self.resumption = Some(oxa_ir::Resumption {
                            kind: kind.to_string(),
                            token,
                        });
                    } else {
                        self.losses.push(loss(
                            "delta.stop_details",
                            "stop_details",
                            LossReason::UnmappedField,
                            "stop_details is not mapped on the streaming path without a resumption object",
                        ));
                    }
                }
                self.stop = Some(stop);
                self.stop_seq = delta.stop_sequence.clone();
                if let Some(usage) = usage {
                    self.usage = usage;
                }
                self.delta_seen = true;
                Ok(Vec::new())
            }
            EVENT_TYPE_MESSAGE_STOP => {
                if !self.started {
                    return Err(Error::new("anthropic: message_stop before message_start"));
                }
                if self.block_open || self.skipped_open {
                    return Err(Error::new(
                        "anthropic: message_stop with a block still open",
                    ));
                }
                if !self.delta_seen {
                    return Err(Error::new(
                        "anthropic: message_stop without a preceding message_delta",
                    ));
                }
                self.stopped = true;
                let stop = self.stop.unwrap_or(StopReason::EndTurn);
                let stop_sequence = if stop == StopReason::StopSequence {
                    self.stop_seq.clone()
                } else {
                    None
                };
                Ok(vec![
                    Event::MessageDelta {
                        stop_reason: stop,
                        stop_sequence,
                        usage: self.usage,
                        resumption: self.resumption.clone(),
                    },
                    Event::MessageDone {},
                ])
            }
            other => {
                self.losses.push(loss(
                    "type",
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!(
                        "Anthropic stream event type {other:?} is not decoded in this milestone"
                    ),
                ));
                Ok(Vec::new())
            }
        }
    }

    /// Confirms that the stream completed normally with `message_stop`.
    pub fn flush(&mut self) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("anthropic: stream flushed twice"));
        }
        if !self.stopped {
            return Err(Error::new("anthropic: stream ended without message_stop"));
        }
        self.flushed = true;
        Ok(Vec::new())
    }

    /// Returns the losses accumulated so far across the stream.
    pub fn losses(&self) -> &[Loss] {
        &self.losses
    }
}
