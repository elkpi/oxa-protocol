//! Signature origin bindings and the checked request gate (spec/01 §3.10,
//! spec/02 §4.3, spec/20 §2.6). Bindings are caller-held companion data:
//! they are never serialized into IR documents or events, and they never
//! carry signature bytes — only 64-bit FNV-1a fingerprints of them.

use std::collections::HashMap;

use crate::codec::Error;
use crate::event::{Delta, Event};
use crate::loss::{Loss, LossReason};
use crate::request::{Block, Request};
use crate::response::Response;

/// Anthropic async tool-result lifecycle values (spec/12 N-AN-24).
pub const TOOL_RESULT_STATUS_RUNNING: &str = "running";
pub const TOOL_RESULT_STATUS_COMPLETED: &str = "completed";
pub const TOOL_RESULT_STATUS_FAILED: &str = "failed";
use crate::schema_dialect::StrictRequestPlan;

/// The replay protocol a signature credential belongs to (spec/01 §3.10).
/// The set is closed; unknown tokens cannot be represented, so a diagnostic
/// never needs to interpolate a caller token.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum SignatureOrigin {
    Anthropic,
    GenerateContent,
    Interactions,
}

impl SignatureOrigin {
    pub fn as_str(&self) -> &'static str {
        match self {
            SignatureOrigin::Anthropic => "anthropic",
            SignatureOrigin::GenerateContent => "generate_content",
            SignatureOrigin::Interactions => "interactions",
        }
    }

    /// Parses a protocol token; anything else is `None`.
    pub fn parse(token: &str) -> Option<Self> {
        match token {
            "anthropic" => Some(SignatureOrigin::Anthropic),
            "generate_content" => Some(SignatureOrigin::GenerateContent),
            "interactions" => Some(SignatureOrigin::Interactions),
            _ => None,
        }
    }
}

/// A face's accepted signature target: the protocol it replays and the target
/// label used in loss details (spec/02 §4.3).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct SignatureTarget {
    pub origin: SignatureOrigin,
    pub name: &'static str,
}

/// The original IR position of a signed block (spec/01 §3.10). Response
/// positions use `message_index == -1`; request positions use `>= 0`.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub struct SignatureRef {
    pub message_index: i64,
    pub block_index: i64,
}

pub fn response_signature_ref(block_index: i64) -> SignatureRef {
    SignatureRef {
        message_index: -1,
        block_index,
    }
}

pub fn request_signature_ref(message_index: i64, block_index: i64) -> SignatureRef {
    SignatureRef {
        message_index,
        block_index,
    }
}

impl SignatureRef {
    /// The original IR path used by per-block loss reports.
    pub fn block_path(&self) -> String {
        if self.message_index == -1 {
            format!("content[{}]", self.block_index)
        } else {
            format!(
                "messages[{}].content[{}]",
                self.message_index, self.block_index
            )
        }
    }

    fn valid_request_position(&self) -> bool {
        self.message_index >= 0 && self.block_index >= 0
    }
}

const BLOCK_TYPE_TEXT: &str = "text";
const BLOCK_TYPE_THINKING: &str = "thinking";
const BLOCK_TYPE_TOOL_USE: &str = "tool_use";

/// Caller-held companion data for one signed block (spec/01 §3.10). The
/// fingerprints are change checks within a trusted caller context; they do
/// not authenticate anything.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SignatureBinding {
    pub origin: SignatureOrigin,
    /// The original position. (`ref` is a Rust keyword.)
    pub position: SignatureRef,
    pub block_type: &'static str,
    pub call_id: String,
    pub call_fingerprint: String,
    pub signature_fingerprint: String,
}

impl SignatureBinding {
    /// Moves a copy of this binding to another position without refreshing
    /// any fingerprint (spec/01 §3.10).
    pub fn at(&self, position: SignatureRef) -> SignatureBinding {
        let mut moved = self.clone();
        moved.position = position;
        moved
    }

    /// Checks the exact position, block type, signature and the complete
    /// call against a current block.
    pub fn matches(&self, position: SignatureRef, block: &Block) -> bool {
        bind_signature(self.origin, position, block).as_ref() == Some(self)
    }
}

/// FNV-1a 64 over the exact UTF-8 bytes, rendered as 16 lower-case hex
/// digits (spec/01 §3.10).
pub fn signature_fingerprint(token: &str) -> String {
    let mut hash: u64 = 0xcbf29ce484222325;
    for byte in token.as_bytes() {
        hash ^= u64::from(*byte);
        hash = hash.wrapping_mul(0x100000001b3);
    }
    format!("{hash:016x}")
}

/// Hashes the tool name, one NUL byte, then the exact unwrapped argument
/// text, whitespace included (spec/01 §3.10).
pub fn call_fingerprint(name: &str, input: &str) -> String {
    signature_fingerprint(&format!("{name}\0{input}"))
}

/// The signature of a supported host block, `None` for every other block.
pub fn block_signature(block: &Block) -> Option<&str> {
    match block {
        Block::Text { signature, .. }
        | Block::Thinking { signature, .. }
        | Block::ToolUse { signature, .. } => signature.as_deref(),
        _ => None,
    }
}

/// The non-empty signature of a supported host block.
fn host_signature(block: &Block) -> Option<&str> {
    block_signature(block).filter(|signature| !signature.is_empty())
}

/// Builds a binding-shaped record for any supported host, including unsigned
/// starts that may receive a signature delta (spec/20 §2.6). The argument
/// text stays opaque: the fingerprint reads the raw text only.
fn signature_record(
    origin: SignatureOrigin,
    position: SignatureRef,
    block: &Block,
) -> Option<SignatureBinding> {
    signature_record_subject(origin, position, signature_subject(block)?)
}

fn signature_record_subject(
    origin: SignatureOrigin,
    position: SignatureRef,
    subject: SignatureSubject<'_>,
) -> Option<SignatureBinding> {
    let (block_type, call_id, call_fingerprint) = match subject.block_type {
        BLOCK_TYPE_TEXT => (BLOCK_TYPE_TEXT, String::new(), String::new()),
        BLOCK_TYPE_THINKING => (BLOCK_TYPE_THINKING, String::new(), String::new()),
        BLOCK_TYPE_TOOL_USE => {
            if subject.call_id.is_empty() || subject.call_name.is_empty() {
                return None;
            }
            (
                BLOCK_TYPE_TOOL_USE,
                subject.call_id.to_string(),
                call_fingerprint(subject.call_name, subject.call_input),
            )
        }
        _ => return None,
    };
    Some(SignatureBinding {
        origin,
        position,
        block_type,
        call_id,
        call_fingerprint,
        signature_fingerprint: subject
            .signature
            .filter(|signature| !signature.is_empty())
            .map(signature_fingerprint)
            .unwrap_or_default(),
    })
}

/// Records the caller-asserted protocol for a signed block. Returns `None`
/// for invalid positions, unknown hosts, and unsigned blocks.
pub fn bind_signature(
    origin: SignatureOrigin,
    position: SignatureRef,
    block: &Block,
) -> Option<SignatureBinding> {
    host_signature(block)?;
    if position.message_index < -1 || position.block_index < 0 {
        return None;
    }
    let binding = signature_record(origin, position, block)?;
    if binding.signature_fingerprint.is_empty() {
        return None;
    }
    Some(binding)
}

/// Binds the signed response blocks at their final IR positions
/// (spec/01 §3.10); face-specific filtering has already been applied.
pub fn response_signature_bindings(
    response: &Response,
    origin: SignatureOrigin,
) -> Vec<SignatureBinding> {
    let mut bindings = Vec::new();
    for (index, block) in response.content.iter().enumerate() {
        if let Some(binding) = bind_signature(origin, response_signature_ref(index as i64), block) {
            bindings.push(binding);
        }
    }
    bindings
}

/// Explicit signature options shared by the faces. `bindings == Some(..)`
/// (including an empty list) or `expected_origin == Some(..)` selects checked
/// request encoding; the default keeps legacy conversion untouched.
#[derive(Clone, Default, PartialEq, Eq)]
pub struct SignatureOptions {
    pub bindings: Option<Vec<SignatureBinding>>,
    pub expected_origin: Option<SignatureOrigin>,
}

impl SignatureOptions {
    pub fn enabled(&self) -> bool {
        self.bindings.is_some() || self.expected_origin.is_some()
    }

    /// Constructs the request gate when the options are present, validating
    /// tool pairing first (spec/01 §3.10). `None` keeps default conversion.
    pub fn request_gate(
        &self,
        request: &Request,
        target: SignatureOrigin,
        target_name: &str,
    ) -> Result<Option<SignatureGate>, Error> {
        if !self.enabled() {
            return Ok(None);
        }
        validate_tool_pairs(request)?;
        Ok(Some(SignatureGate::new(
            target,
            target_name,
            self.bindings.as_deref().unwrap_or(&[]),
            self.expected_origin,
        )?))
    }
}

/// Runs the shared strict-schema pipeline for a checked request: gate
/// construction, the face's structural probe (spec/24 N-SC-12), strict
/// planning, the refusal early-return, and the planned encode. Each face
/// supplies only its own plan, probe, and encode steps (spec/01 §3.10).
///
/// The probe's value is discarded so a structural error outranks a schema
/// refusal; a refused plan returns `(None, refusal_losses)` and no document.
pub fn encode_strict_request_with_signatures<W, E>(
    request: &Request,
    options: &SignatureOptions,
    target: SignatureTarget,
    plan: impl FnOnce(&Request) -> Result<StrictRequestPlan, E>,
    probe: impl FnOnce(Option<&SignatureGate>) -> Result<(), E>,
    encode: impl FnOnce(
        &Request,
        &StrictRequestPlan,
        Option<&SignatureGate>,
    ) -> Result<(W, Vec<Loss>), E>,
    map_gate_error: impl FnOnce(Error) -> E,
) -> Result<(Option<W>, Vec<Loss>), E> {
    let gate = options
        .request_gate(request, target.origin, target.name)
        .map_err(map_gate_error)?;
    probe(gate.as_ref())?;
    let plan = plan(request)?;
    if plan.request.is_none() {
        return Ok((None, plan.losses));
    }
    let planned = plan.request.as_ref().expect("checked above");
    let (value, losses) = encode(planned, &plan, gate.as_ref())?;
    Ok((Some(value), losses))
}

/// Validates INV-3/4 tool pairing before checked replay (spec/01 §3.10).
pub fn validate_tool_pairs(request: &Request) -> Result<(), Error> {
    #[derive(Clone, Debug)]
    struct Call {
        id: String,
        kind: &'static str,
    }
    #[derive(Clone, Debug)]
    struct ResultItem {
        id: String,
        kind: &'static str,
        running: bool,
    }
    let mut pending: Vec<Call> = Vec::new();
    let mut open: std::collections::HashMap<String, &'static str> =
        std::collections::HashMap::new();
    for (index, message) in request.messages.iter().enumerate() {
        let mut calls: Vec<Call> = Vec::new();
        let mut results: Vec<ResultItem> = Vec::new();
        for block in &message.content {
            match block {
                Block::ToolUse { id, .. } => calls.push(Call {
                    id: id.clone(),
                    kind: "function",
                }),
                Block::CustomToolUse { id, .. } => calls.push(Call {
                    id: id.clone(),
                    kind: "custom",
                }),
                Block::ApplyPatchToolUse { id, .. } => calls.push(Call {
                    id: id.clone(),
                    kind: "apply_patch",
                }),
                Block::ToolResult {
                    tool_use_id,
                    status,
                    ..
                } => results.push(ResultItem {
                    id: tool_use_id.clone(),
                    kind: "function",
                    running: status.as_deref() == Some(TOOL_RESULT_STATUS_RUNNING),
                }),
                Block::CustomToolResult {
                    tool_use_id,
                    status,
                    ..
                } => results.push(ResultItem {
                    id: tool_use_id.clone(),
                    kind: "custom",
                    running: status.as_deref() == Some(TOOL_RESULT_STATUS_RUNNING),
                }),
                Block::ApplyPatchToolResult { tool_use_id, .. } => results.push(ResultItem {
                    id: tool_use_id.clone(),
                    kind: "apply_patch",
                    running: false,
                }),
                _ => {}
            }
        }
        if !calls.is_empty() && message.role != crate::request::Role::Assistant {
            return Err(Error::Custom(
                "ir: tool calls require assistant role (INV-3)".to_string(),
            ));
        }
        let mut seen = std::collections::HashSet::new();
        for call in &calls {
            if call.id.is_empty() || !seen.insert(call.id.clone()) {
                return Err(Error::Custom(
                    "ir: duplicate or empty call id (INV-3)".to_string(),
                ));
            }
        }
        if !results.is_empty() || !pending.is_empty() {
            if message.role != crate::request::Role::User {
                return Err(Error::Custom(format!(
                    "ir: messages[{index}] tool results do not match preceding calls (INV-3)"
                )));
            }
            let mut answered = vec![false; pending.len()];
            let mut answer_order = 0usize;
            let mut seen_late = std::collections::HashSet::new();
            for r in &results {
                let matched = pending.iter().position(|p| p.id == r.id);
                if let Some(match_idx) = matched {
                    if answered[match_idx] {
                        return Err(Error::Custom(format!(
                            "ir: messages[{index}] duplicate tool result for call {:?} (INV-3)",
                            r.id
                        )));
                    }
                    if pending[match_idx].kind != r.kind || match_idx < answer_order {
                        return Err(Error::Custom(format!(
                            "ir: messages[{index}] tool result identity/type/order mismatch (INV-3)"
                        )));
                    }
                    answered[match_idx] = true;
                    answer_order = match_idx + 1;
                    if r.running {
                        open.insert(r.id.clone(), r.kind);
                    }
                    continue;
                }
                let Some(&kind) = open.get(&r.id).filter(|_| !seen_late.contains(&r.id)) else {
                    return Err(Error::Custom(format!(
                        "ir: messages[{index}] orphan tool result for call {:?} (INV-3)",
                        r.id
                    )));
                };
                if kind != r.kind {
                    return Err(Error::Custom(format!(
                        "ir: messages[{index}] tool result identity/type/order mismatch (INV-3)"
                    )));
                }
                seen_late.insert(r.id.clone());
                if !r.running {
                    open.remove(&r.id);
                }
            }
            if answered.iter().any(|a| !a) {
                return Err(Error::Custom(format!(
                    "ir: messages[{index}] tool results do not match preceding calls (INV-3)"
                )));
            }
        }
        pending = calls;
    }
    if !pending.is_empty() {
        return Err(Error::Custom(
            "ir: tool calls require following results (INV-3)".to_string(),
        ));
    }
    Ok(())
}

pub(crate) fn has_status_or_custom(req: &Request) -> bool {
    req.messages.iter().any(|m| {
        m.content.iter().any(|b| match b {
            Block::CustomToolUse { .. }
            | Block::CustomToolResult { .. }
            | Block::ApplyPatchToolUse { .. }
            | Block::ApplyPatchToolResult { .. } => true,
            Block::ToolResult { status, .. } => status.as_deref().is_some_and(|s| !s.is_empty()),
            _ => false,
        })
    })
}

/// Enforces INV-3a pairing when any tool result carries a status.
pub fn validate_async_tool_pairing(request: &Request) -> Result<(), Error> {
    let has_status = request.messages.iter().any(|m| {
        m.content.iter().any(|b| match b {
            Block::ToolResult { status, .. } | Block::CustomToolResult { status, .. } => {
                status.as_deref().is_some_and(|s| !s.is_empty())
            }
            _ => false,
        })
    });
    if has_status {
        validate_tool_pairs(request)?;
    }
    Ok(())
}

/// Mirrors Go's `ValidateCustomConversation`: custom / apply-patch / status
/// histories enforce INV-2 (first message) and INV-3a pairing.
pub fn validate_custom_conversation(request: &Request) -> Result<(), Error> {
    if !has_status_or_custom(request) {
        return Ok(());
    }
    let mut valid_first = request
        .messages
        .first()
        .is_some_and(|m| m.role == crate::request::Role::User);
    if !valid_first
        && let Some(first) = request.messages.first()
        && first.role == crate::request::Role::Assistant
    {
        valid_first = first
            .content
            .iter()
            .any(|b| matches!(b, Block::WebSearchCall { .. }));
    }
    if !valid_first {
        return Err(Error::Custom(
            "ir: first message must be user or assistant web search history (INV-2)".to_string(),
        ));
    }
    validate_tool_pairs(request)
}

/// Reports whether any tool result carries `status: "running"`.
pub fn has_running_tool_results(request: &Request) -> bool {
    request.messages.iter().any(|m| {
        m.content.iter().any(|b| match b {
            Block::ToolResult { status, .. } | Block::CustomToolResult { status, .. } => {
                status.as_deref() == Some(TOOL_RESULT_STATUS_RUNNING)
            }
            _ => false,
        })
    })
}

/// The fields the gate needs from one block, so faces that convert through
/// JSON values can join the check without re-parsing into typed IR.
#[derive(Clone, Copy, Debug)]
pub struct SignatureSubject<'a> {
    pub block_type: &'a str,
    pub signature: Option<&'a str>,
    pub call_id: &'a str,
    pub call_name: &'a str,
    pub call_input: &'a str,
}

pub fn signature_subject(block: &Block) -> Option<SignatureSubject<'_>> {
    match block {
        Block::Text { signature, .. } => Some(SignatureSubject {
            block_type: BLOCK_TYPE_TEXT,
            signature: signature.as_deref(),
            call_id: "",
            call_name: "",
            call_input: "",
        }),
        Block::Thinking { signature, .. } => Some(SignatureSubject {
            block_type: BLOCK_TYPE_THINKING,
            signature: signature.as_deref(),
            call_id: "",
            call_name: "",
            call_input: "",
        }),
        Block::ToolUse {
            id,
            name,
            input,
            signature,
            ..
        } => Some(SignatureSubject {
            block_type: BLOCK_TYPE_TOOL_USE,
            signature: signature.as_deref(),
            call_id: id,
            call_name: name,
            call_input: input,
        }),
        _ => None,
    }
}

/// Resolves checked request signatures at exact request positions only
/// (spec/01 §3.10). The first applicable outcome wins: unbound blocks may
/// use the caller's declaration; a bound block never falls back to one.
pub struct SignatureGate {
    target: SignatureOrigin,
    name: &'static str,
    bindings: HashMap<(i64, i64), SignatureBinding>,
    declared: bool,
    expected: Option<SignatureOrigin>,
}

impl std::fmt::Debug for SignatureGate {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        // Gate diagnostics carry only the target pair and binding count;
        // bindings themselves are fingerprint data, never signature bytes.
        f.debug_struct("SignatureGate")
            .field("target", &self.target.as_str())
            .field("name", &self.name)
            .field("bindings", &self.bindings.len())
            .field("declared", &self.declared)
            .finish()
    }
}

impl SignatureGate {
    /// Validates the target pair and indexes the bindings by request
    /// position. Duplicate positions and non-request coordinates are
    /// structural errors (spec/01 §3.10).
    pub fn new(
        target: SignatureOrigin,
        target_name: &str,
        bindings: &[SignatureBinding],
        declaration: Option<SignatureOrigin>,
    ) -> Result<Self, Error> {
        let (required, name) = match target_name {
            "gemini" => (SignatureOrigin::GenerateContent, "gemini"),
            "chatcompletions" => (SignatureOrigin::GenerateContent, "chatcompletions"),
            "anthropic" => (SignatureOrigin::Anthropic, "anthropic"),
            "interactions" => (SignatureOrigin::Interactions, "interactions"),
            _ => return Err(Error::Custom("ir: invalid signature target".to_string())),
        };
        if required != target {
            return Err(Error::Custom("ir: invalid signature target".to_string()));
        }
        let mut indexed = HashMap::with_capacity(bindings.len());
        for binding in bindings {
            if !binding.position.valid_request_position() {
                return Err(Error::Custom(
                    "ir: invalid request signature position".to_string(),
                ));
            }
            let key = (binding.position.message_index, binding.position.block_index);
            if indexed.contains_key(&key) {
                return Err(Error::Custom(format!(
                    "ir: duplicate signature binding at messages[{}].content[{}]",
                    key.0, key.1
                )));
            }
            indexed.insert(key, binding.clone());
        }
        Ok(SignatureGate {
            target,
            name,
            bindings: indexed,
            declared: declaration.is_some(),
            expected: declaration,
        })
    }

    /// Returns the signature to write (empty means omit) and at most one
    /// omission loss (spec/02 §4.3).
    pub fn resolve(
        &self,
        position: SignatureRef,
        block: &Block,
        block_path: &str,
    ) -> (String, Option<Loss>) {
        match signature_subject(block) {
            Some(subject) => self.resolve_subject(position, subject, block_path),
            None => (String::new(), None),
        }
    }

    /// [`SignatureGate::resolve`] for face converters that hold JSON values.
    pub fn resolve_subject(
        &self,
        position: SignatureRef,
        subject: SignatureSubject<'_>,
        block_path: &str,
    ) -> (String, Option<Loss>) {
        let Some(signature) = subject.signature.filter(|signature| !signature.is_empty()) else {
            return (String::new(), None);
        };
        let key = (position.message_index, position.block_index);
        let binding = self.bindings.get(&key);
        let bound = binding.is_some();
        let origin = binding.map_or(self.expected, |binding| Some(binding.origin));
        let detail = if !bound && !self.declared {
            format!(
                "signature origin is not verified for target \"{}\"",
                self.name
            )
        } else if origin != Some(self.target) {
            // Origins are a closed enum, so the rendered token is always a
            // known protocol name (spec/02 §4.3 renders unknown as such; the
            // typed API cannot construct one).
            let rendered = origin.map_or("unknown", |origin| origin.as_str());
            format!(
                "signature origin \"{rendered}\" is not accepted by target \"{}\"",
                self.name
            )
        } else if let Some(binding) = binding {
            let current = signature_record_subject(binding.origin, position, subject);
            if current.as_ref() != Some(binding) {
                "signature binding does not match this block".to_string()
            } else {
                return (signature.to_string(), None);
            }
        } else {
            return (signature.to_string(), None);
        };
        (
            String::new(),
            Some(Loss {
                path: format!("{block_path}.signature"),
                field: "signature".to_string(),
                reason: LossReason::UnmappedField,
                detail,
            }),
        )
    }
}

/// Observes successful decoder batches and publishes bindings at
/// `content_block_stop` only (spec/20 §2.6). The IR grammar keeps one block
/// open at a time, so one pending record suffices.
#[derive(Clone)]
pub struct SignatureCollector {
    origin: SignatureOrigin,
    pending: Option<SignatureBinding>,
    closed: Vec<SignatureBinding>,
}

impl std::fmt::Debug for SignatureCollector {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("SignatureCollector")
            .field("origin", &self.origin.as_str())
            .field("pending", &self.pending.is_some())
            .field("closed", &self.closed.len())
            .finish()
    }
}

impl SignatureCollector {
    pub fn new(origin: SignatureOrigin) -> Self {
        SignatureCollector {
            origin,
            pending: None,
            closed: Vec::new(),
        }
    }

    /// Records bindings in emitted IR order. Buffered calls already carry
    /// their complete input on the start, including when emitted by `Flush`.
    pub fn observe(&mut self, events: &[Event]) {
        for event in events {
            match event {
                Event::ContentBlockStart { index, block } => {
                    self.pending =
                        signature_record(self.origin, response_signature_ref(*index), block);
                }
                Event::ContentBlockDelta { index, delta } => {
                    if let Delta::SignatureDelta { signature } = delta
                        && !signature.is_empty()
                        && let Some(pending) = self.pending.as_mut()
                        && pending.position == response_signature_ref(*index)
                        && pending.signature_fingerprint.is_empty()
                    {
                        pending.signature_fingerprint = signature_fingerprint(signature);
                    }
                }
                Event::ContentBlockStop { index } => {
                    if let Some(pending) = self.pending.take()
                        && pending.position == response_signature_ref(*index)
                        && !pending.signature_fingerprint.is_empty()
                    {
                        self.closed.push(pending);
                    }
                }
                _ => {}
            }
        }
    }

    /// A caller-owned snapshot of closed blocks only, in IR order.
    pub fn bindings(&self) -> Vec<SignatureBinding> {
        self.closed.clone()
    }
}
