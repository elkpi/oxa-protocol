//! Gemini stream chunks → IR events (N-S-12, spec/18 §7).

use oxa_ir::{
    Block, Delta, Event, InputTokensDetails, Loss, LossReason, OutputTokensDetails, StopReason,
    Usage,
};
use serde_json::Value;

use crate::config::Config;
use crate::error::Error;
use crate::types::{Part, Response as Chunk, UsageMetadata};

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.to_string(),
        field: field.to_string(),
        reason,
        detail: detail.to_string(),
    }
}

#[derive(Clone)]
struct BufferedCall {
    id: String,
    name: String,
    input: String,
    signature: String,
}

/// The mutable decoder state one chunk may change (spec/20 §2.6: a failed
/// feed commits nothing, so its buffered calls, identities, open-block
/// position, terminal flag, and losses are all restored).
struct Snapshot {
    id: String,
    model: String,
    started: bool,
    done: bool,
    next_index: i64,
    open_index: i64,
    open_kind: &'static str,
    buffered_calls: Vec<BufferedCall>,
    skipped_calls: std::collections::HashSet<String>,
    used_call_ids: std::collections::HashSet<String>,
    usage: Usage,
    losses_len: usize,
    loss_seen: Vec<String>,
}

/// Incrementally converts Gemini response chunks into ordered IR events.
pub struct StreamDecoder {
    config: Config,
    id: String,
    model: String,
    started: bool,
    done: bool,
    flushed: bool,
    next_index: i64,
    open_index: i64,
    open_kind: &'static str, // "" | text | thinking
    buffered_calls: Vec<BufferedCall>,
    skipped_calls: std::collections::HashSet<String>,
    used_call_ids: std::collections::HashSet<String>,
    usage: Usage,
    losses: Vec<Loss>,
    loss_seen: Vec<String>,
    signature_collector: Option<oxa_ir::SignatureCollector>,
}

impl StreamDecoder {
    pub fn new(config: &Config) -> Self {
        StreamDecoder {
            config: config.clone(),
            id: String::new(),
            model: String::new(),
            started: false,
            done: false,
            flushed: false,
            next_index: 0,
            open_index: -1,
            open_kind: "",
            buffered_calls: Vec::new(),
            skipped_calls: std::collections::HashSet::new(),
            used_call_ids: std::collections::HashSet::new(),
            usage: Usage::default(),
            losses: Vec::new(),
            loss_seen: Vec::new(),
            signature_collector: None,
        }
    }

    /// Opts this decoder into collecting signature bindings for closed
    /// blocks (spec/20 §2.6). The native origin is `generate_content`.
    pub fn with_signature_bindings(mut self) -> Self {
        self.signature_collector = Some(oxa_ir::SignatureCollector::new(
            oxa_ir::SignatureOrigin::GenerateContent,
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

    fn add(&mut self, item: Loss) {
        let key = format!("{}|{}", dedupe_path(&item.path), item.reason.as_str());
        if self.loss_seen.contains(&key) {
            return;
        }
        self.loss_seen.push(key);
        self.losses.push(item);
    }

    fn add_loss(&mut self, path: &str, field: &str, reason: LossReason, detail: &str) {
        self.add(loss(path, field, reason, detail));
    }

    fn snapshot(&self) -> Snapshot {
        Snapshot {
            id: self.id.clone(),
            model: self.model.clone(),
            started: self.started,
            done: self.done,
            next_index: self.next_index,
            open_index: self.open_index,
            open_kind: self.open_kind,
            buffered_calls: self.buffered_calls.clone(),
            skipped_calls: self.skipped_calls.clone(),
            used_call_ids: self.used_call_ids.clone(),
            usage: self.usage,
            losses_len: self.losses.len(),
            loss_seen: self.loss_seen.clone(),
        }
    }

    fn restore(&mut self, snapshot: Snapshot) {
        self.id = snapshot.id;
        self.model = snapshot.model;
        self.started = snapshot.started;
        self.done = snapshot.done;
        self.next_index = snapshot.next_index;
        self.open_index = snapshot.open_index;
        self.open_kind = snapshot.open_kind;
        self.buffered_calls = snapshot.buffered_calls;
        self.skipped_calls = snapshot.skipped_calls;
        self.used_call_ids = snapshot.used_call_ids;
        self.usage = snapshot.usage;
        self.losses.truncate(snapshot.losses_len);
        self.loss_seen = snapshot.loss_seen;
    }

    /// Pushes one parsed chunk. A chunk whose processing fails commits
    /// nothing: buffered calls, identities, and losses roll back so the
    /// caller can correct and retry (spec/20 §2.6).
    pub fn feed(&mut self, chunk: &Chunk) -> Result<Vec<Event>, Error> {
        if self.done {
            return Err(Error::new("gemini: chunk after message_done"));
        }
        if self.flushed {
            return Err(Error::new("gemini: chunk after flush"));
        }
        if !self.started {
            let snapshot = self.snapshot();
            self.started = true;
            self.id = chunk.response_id.clone();
            self.model = self.config.map_model(&chunk.model_version);
            let mut events = vec![Event::MessageStart {
                id: self.id.clone(),
                model: self.model.clone(),
            }];
            match self.process(chunk) {
                Ok(processed) => {
                    events.extend(processed);
                    self.observe(&events);
                    return Ok(events);
                }
                Err(error) => {
                    self.restore(snapshot);
                    return Err(error);
                }
            }
        }
        if chunk.response_id != self.id || self.config.map_model(&chunk.model_version) != self.model
        {
            return Err(Error::new("gemini: chunk identity changed"));
        }
        let snapshot = self.snapshot();
        match self.process(chunk) {
            Ok(events) => {
                self.observe(&events);
                Ok(events)
            }
            Err(error) => {
                self.restore(snapshot);
                Err(error)
            }
        }
    }

    /// Parses one chunk and feeds it.
    pub fn feed_json(&mut self, raw: &str) -> Result<Vec<Event>, Error> {
        oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
        let chunk = Chunk::from_text_retained_candidate(raw)
            .map_err(|err| Error::new(format!("gemini: chunk: {err}")))?;
        self.feed(&chunk)
    }

    fn process(&mut self, chunk: &Chunk) -> Result<Vec<Event>, Error> {
        let mut events = Vec::new();
        let blocked = chunk
            .prompt_feedback
            .as_ref()
            .is_some_and(|feedback| !feedback.block_reason.is_empty());
        if blocked && chunk.candidates.is_empty() {
            self.add_loss(
                "promptFeedback.blockReason",
                "blockReason",
                LossReason::Degraded,
                "promptFeedback block reason degrades to refusal",
            );
            if let Some(feedback) = &chunk.prompt_feedback {
                decode_safety_ratings(
                    "promptFeedback.safetyRatings",
                    &feedback.safety_ratings,
                    &mut self.losses,
                );
            }
            events.extend(self.close_open());
            events.push(Event::MessageDelta {
                stop_reason: StopReason::Refusal,
                stop_sequence: None,
                usage: self.usage,
            });
            events.push(Event::MessageDone {});
            self.done = true;
            return Ok(events);
        }
        if let Some(meta) = &chunk.usage_metadata {
            let mut losses = Vec::new();
            self.usage = usage_of(Some(meta), &mut losses);
            for item in losses {
                self.add(item);
            }
        }
        if chunk.candidates.is_empty() {
            return Ok(events);
        }
        for i in 1..chunk.candidates.len() {
            self.add_loss(
                &format!("candidates[{i}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "additional candidates are not represented",
            );
        }
        let candidate = &chunk.candidates[0];
        if let Some(content) = &candidate.content {
            for (j, part) in content.parts.iter().enumerate() {
                let path = format!("candidates[0].content.parts[{j}]");
                self.part(part, &path, &mut events)?;
            }
        }
        if !candidate.finish_reason.is_empty() {
            let stop = match candidate.finish_reason.as_str() {
                "STOP" if !self.buffered_calls.is_empty() => StopReason::ToolUse,
                "STOP" => StopReason::EndTurn,
                "MAX_TOKENS" => StopReason::MaxTokens,
                reason if is_filter_reason(reason) => {
                    self.add_loss(
                        "candidates[0].finishReason",
                        "finishReason",
                        LossReason::Degraded,
                        &format!("filtered finish reason {reason} has no IR equivalent"),
                    );
                    StopReason::Refusal
                }
                reason => {
                    self.add_loss(
                        "candidates[0].finishReason",
                        "finishReason",
                        LossReason::UnmappedValue,
                        &format!("unmapped finish reason {reason}"),
                    );
                    StopReason::Other
                }
            };
            events.extend(self.close_open());
            events.extend(self.replay_calls());
            events.push(Event::MessageDelta {
                stop_reason: stop,
                stop_sequence: None,
                usage: self.usage,
            });
            events.push(Event::MessageDone {});
            self.done = true;
        }
        Ok(events)
    }

    fn part(&mut self, part: &Part, path: &str, events: &mut Vec<Event>) -> Result<(), Error> {
        if let Some(call) = &part.function_call {
            let key = if call.id.is_empty() {
                format!("name:{}", call.name)
            } else {
                format!("id:{}", call.id)
            };
            let preview = call
                .extra
                .iter()
                .any(|(key, _)| key == "partialArgs" || key == "willContinue");
            if self.skipped_calls.contains(&key) || preview {
                if self.skipped_calls.insert(key) {
                    self.losses.push(loss(
                        path,
                        "functionCall",
                        LossReason::UnsupportedSemantic,
                        "streamed function call arguments are not supported",
                    ));
                }
                return Ok(());
            }
            if call.name.is_empty() {
                return Err(Error::new(format!(
                    "gemini: {path} functionCall requires a name"
                )));
            }
            let input = match &call.args {
                Some(raw) => {
                    let trimmed = raw.get().trim();
                    if !trimmed.starts_with('{') {
                        return Err(Error::new(format!(
                            "gemini: {path} functionCall args must be a JSON object"
                        )));
                    }
                    trimmed.to_string()
                }
                None => "{}".to_string(),
            };
            let mut id = if call.id.is_empty() {
                format!(
                    "{}0_{}",
                    self.config.prefix(),
                    path.rsplit('[').next().unwrap_or("0").trim_end_matches(']')
                )
            } else {
                call.id.clone()
            };
            if call.id.is_empty() {
                let part_index = path.rsplit('[').next().unwrap_or("0").trim_end_matches(']');
                let mut suffix = 1;
                while self.used_call_ids.contains(&id) {
                    id = format!("{}{suffix}_{part_index}", self.config.prefix());
                    suffix += 1;
                }
            } else if self.used_call_ids.contains(&id) {
                return Err(Error::new("gemini: duplicate function call id"));
            }
            self.used_call_ids.insert(id.clone());
            self.buffered_calls.push(BufferedCall {
                id,
                name: call.name.clone(),
                input,
                signature: part.thought_signature.clone().unwrap_or_default(),
            });
            return Ok(());
        }
        if part.inline_data.is_some() || part.file_data.is_some() {
            self.add_loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "Gemini part has no supported IR representation",
            );
            return Ok(());
        }
        if part.tool_call.is_some()
            || part.tool_response.is_some()
            || part.executable_code.is_some()
            || part.code_execution_result.is_some()
        {
            self.add_loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "Gemini server tool history has no IR equivalent",
            );
            return Ok(());
        }
        let Some(text_value) = &part.text else {
            return Err(Error::new(format!("gemini: {path} carries no content")));
        };
        let thought = part.thought.unwrap_or(false);
        let signature = part.thought_signature.clone().unwrap_or_default();
        if text_value.is_empty() && signature.is_empty() {
            return Ok(());
        }
        let kind = if thought { "thinking" } else { "text" };
        if text_value.is_empty() && !signature.is_empty() && self.open_kind != kind {
            self.add_loss(
                path,
                "thoughtSignature",
                LossReason::UnsupportedSemantic,
                "stream part signature has no open block",
            );
            return Ok(());
        }
        if thought && self.open_kind != "thinking" {
            events.extend(self.close_open());
            events.push(Event::ContentBlockStart {
                index: self.next_index,
                block: Block::Thinking {
                    thinking: String::new(),
                    signature: None,
                    native: Vec::new(),
                },
            });
            self.open_kind = "thinking";
            self.open_index = self.next_index;
            self.next_index += 1;
        }
        if !thought && self.open_kind == "thinking" {
            events.extend(self.close_open());
        }
        if !thought && self.open_kind != "text" && (!text_value.is_empty() || !signature.is_empty())
        {
            events.push(Event::ContentBlockStart {
                index: self.next_index,
                block: Block::Text {
                    text: String::new(),
                    citations: None,
                    logprobs: None,
                    signature: None,
                    native: Vec::new(),
                },
            });
            self.open_kind = "text";
            self.open_index = self.next_index;
            self.next_index += 1;
        }
        if !text_value.is_empty() {
            let delta = if thought {
                Delta::ThinkingDelta {
                    text: text_value.clone(),
                }
            } else {
                Delta::TextDelta {
                    text: text_value.clone(),
                }
            };
            events.push(Event::ContentBlockDelta {
                index: self.open_index,
                delta,
            });
        }
        if !signature.is_empty() {
            if self.open_kind.is_empty() {
                self.add_loss(
                    path,
                    "thoughtSignature",
                    LossReason::UnsupportedSemantic,
                    "stream part signature has no open block",
                );
                return Ok(());
            }
            events.push(Event::ContentBlockDelta {
                index: self.open_index,
                delta: Delta::SignatureDelta {
                    signature: signature.clone(),
                },
            });
            events.extend(self.close_open());
        }
        Ok(())
    }

    fn close_open(&mut self) -> Vec<Event> {
        if self.open_kind.is_empty() {
            return Vec::new();
        }
        let events = vec![Event::ContentBlockStop {
            index: self.open_index,
        }];
        self.open_kind = "";
        events
    }

    fn replay_calls(&mut self) -> Vec<Event> {
        let mut events = Vec::new();
        for call in self.buffered_calls.drain(..) {
            let block = Block::ToolUse {
                id: call.id,
                name: call.name,
                input: call.input.clone(),
                signature: if call.signature.is_empty() {
                    None
                } else {
                    Some(call.signature)
                },
                native: Vec::new(),
            };
            events.push(Event::ContentBlockStart {
                index: self.next_index,
                block,
            });
            if !call.input.is_empty() && call.input != "{}" {
                events.push(Event::ContentBlockDelta {
                    index: self.next_index,
                    delta: Delta::InputJsonDelta {
                        partial_json: call.input,
                    },
                });
            }
            events.push(Event::ContentBlockStop {
                index: self.next_index,
            });
            self.next_index += 1;
        }
        events
    }

    /// Confirms the stream reached a terminal condition.
    pub fn flush(&mut self) -> Result<Vec<Event>, Error> {
        if self.flushed {
            return Err(Error::new("gemini: flush called twice"));
        }
        self.flushed = true;
        if !self.done {
            return Err(Error::new(
                "gemini: stream ended without a terminal finishReason",
            ));
        }
        Ok(Vec::new())
    }

    /// Returns the losses recorded so far.
    pub fn losses(&self) -> &[Loss] {
        &self.losses
    }
}

fn is_filter_reason(reason: &str) -> bool {
    matches!(
        reason,
        "SAFETY"
            | "RECITATION"
            | "LANGUAGE"
            | "BLOCKLIST"
            | "PROHIBITED_CONTENT"
            | "SPII"
            | "ESCALATION"
            | "PUP_LIMITED_DISABLED"
    ) || reason.starts_with("IMAGE_")
}

fn dedupe_path(path: &str) -> String {
    // Strip array indexes so repeated per-index losses report once per field.
    path.split(['[', ']'])
        .filter(|segment| segment.parse::<i64>().is_err())
        .collect::<Vec<_>>()
        .join("[]")
}

fn decode_safety_ratings(path: &str, raw: &Option<Value>, losses: &mut Vec<Loss>) {
    let Some(Value::Array(ratings)) = raw else {
        return;
    };
    for (i, rating) in ratings.iter().enumerate() {
        if let Value::Object(map) = rating {
            for key in map.keys() {
                losses.push(loss(
                    &format!("{path}[{i}].{key}"),
                    key,
                    LossReason::UnmappedField,
                    &format!("Gemini safety rating field {key} has no IR equivalent"),
                ));
            }
        }
    }
}

fn usage_of(meta: Option<&UsageMetadata>, losses: &mut Vec<Loss>) -> Usage {
    let Some(meta) = meta else {
        return Usage::default();
    };
    let known: [&str; 5] = [
        "promptTokenCount",
        "candidatesTokenCount",
        "thoughtsTokenCount",
        "cachedContentTokenCount",
        "totalTokenCount",
    ];
    for (key, _) in &meta.extra {
        if !known.contains(&key.as_str()) {
            losses.push(loss(
                &format!("usageMetadata.{key}"),
                key,
                LossReason::UnmappedField,
                &format!("Gemini usage field {key} has no IR equivalent"),
            ));
        }
    }
    Usage {
        input_tokens: meta.prompt_token_count.unwrap_or(0),
        output_tokens: meta.candidates_token_count.unwrap_or(0)
            + meta.thoughts_token_count.unwrap_or(0),
        cache_read_input_tokens: None,
        cache_creation_input_tokens: None,
        input_tokens_details: meta
            .cached_content_token_count
            .map(|cached| InputTokensDetails {
                cached_tokens: cached,
            }),
        output_tokens_details: meta
            .thoughts_token_count
            .map(|thoughts| OutputTokensDetails {
                reasoning_tokens: thoughts,
            }),
    }
}
