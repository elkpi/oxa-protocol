"""Signature origin bindings and the checked request gate (spec/01 §3.10, spec/02 §4.3).

Bindings are caller-held companion data: they are never serialized into IR
documents or events, and they never carry signature bytes — only 64-bit
FNV-1a fingerprints of them.
"""

from __future__ import annotations

from collections.abc import Iterable, Sequence
from dataclasses import dataclass, replace
from typing import Final, Literal

from oxa.ir.constants import (
    BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING,
    BLOCK_TYPE_TOOL_USE,
    LOSS_UNMAPPED_FIELD,
)
from oxa.ir.loss import Loss
from oxa.ir.types import (
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    Block,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolResultBlock,
    CustomToolUseBlock,
    Event,
    Request,
    Response,
    SignatureDelta,
    TextBlock,
    ThinkingBlock,
    ToolResultBlock,
    ToolUseBlock,
)

SIGNATURE_ORIGIN_ANTHROPIC: Final = "anthropic"
SIGNATURE_ORIGIN_GENERATE_CONTENT: Final = "generate_content"
SIGNATURE_ORIGIN_INTERACTIONS: Final = "interactions"
SignatureOrigin = Literal["anthropic", "generate_content", "interactions"]

_SIGNATURE_ORIGINS = frozenset(
    (
        SIGNATURE_ORIGIN_ANTHROPIC,
        SIGNATURE_ORIGIN_GENERATE_CONTENT,
        SIGNATURE_ORIGIN_INTERACTIONS,
    )
)

_FNV_OFFSET: Final = 0xCBF29CE484222325
_FNV_PRIME: Final = 0x100000001B3
_FNV_MASK: Final = 0xFFFFFFFFFFFFFFFF


def is_signature_origin(value: object) -> bool:
    """Whether ``value`` is one of the three closed-set origin tokens."""
    return isinstance(value, str) and value in _SIGNATURE_ORIGINS


@dataclass(frozen=True, slots=True)
class SignatureRef:
    """Original IR position: responses use message_index -1, requests >= 0."""

    message_index: int
    block_index: int

    def block_path(self) -> str:
        """The original IR path used by per-block loss reports."""
        if self.message_index == -1:
            return f"content[{self.block_index}]"
        return f"messages[{self.message_index}].content[{self.block_index}]"


def response_signature_ref(block_index: int) -> SignatureRef:
    return SignatureRef(message_index=-1, block_index=block_index)


def request_signature_ref(message_index: int, block_index: int) -> SignatureRef:
    return SignatureRef(message_index=message_index, block_index=block_index)


@dataclass(frozen=True, slots=True)
class SignatureBinding:
    """Caller-held companion data for one signed block (spec/01 §3.10).

    The fingerprints are change checks within a trusted caller context; they
    do not authenticate anything.
    """

    origin: SignatureOrigin
    ref: SignatureRef
    block_type: str
    call_id: str = ""
    call_fingerprint: str = ""
    signature_fingerprint: str = ""

    def at(self, ref: SignatureRef) -> SignatureBinding:
        """Moves a copy of this binding without refreshing any fingerprint."""
        return replace(self, ref=ref)

    def matches(self, ref: SignatureRef, block: Block) -> bool:
        """Checks exact position, block type, signature and complete call metadata."""
        current = bind_signature(self.origin, ref, block)
        return current is not None and current == self


def signature_fingerprint(signature: str) -> str:
    """FNV-1a 64 over the exact UTF-8 bytes, as 16 lower-case hex digits."""
    hash_value = _FNV_OFFSET
    for byte in signature.encode("utf-8"):
        hash_value ^= byte
        hash_value = (hash_value * _FNV_PRIME) & _FNV_MASK
    return f"{hash_value:016x}"


def call_fingerprint(name: str, input_text: str) -> str:
    """Hashes the tool name, one NUL byte, and the exact input text."""
    return signature_fingerprint(f"{name}\x00{input_text}")


def block_signature(block: Block) -> str:
    """The non-empty signature of a supported host block, or ``""``.

    A non-string signature is a structural error: it can never be carried,
    fingerprinted, or replayed (spec/01 §3.4).
    """
    if isinstance(block, (TextBlock, ThinkingBlock, ToolUseBlock)):
        signature = block.signature
        if signature is not None and not isinstance(signature, str):
            raise ValueError("ir: signature must be a string")
        return signature or ""
    return ""


def _signature_record(
    origin: SignatureOrigin,
    ref: SignatureRef,
    block: Block,
) -> SignatureBinding | None:
    """Builds a record for any supported host, including unsigned starts that
    may later receive a signature delta (spec/20 §2.6)."""
    if isinstance(block, TextBlock):
        block_type = BLOCK_TYPE_TEXT
        call_id = ""
        call_fp = ""
    elif isinstance(block, ThinkingBlock):
        block_type = BLOCK_TYPE_THINKING
        call_id = ""
        call_fp = ""
    elif isinstance(block, ToolUseBlock):
        if not block.id or not block.name:
            return None
        block_type = BLOCK_TYPE_TOOL_USE
        call_id = block.id
        call_fp = call_fingerprint(block.name, block.input)
    else:
        return None
    signature = block_signature(block)
    return SignatureBinding(
        origin=origin,
        ref=ref,
        block_type=block_type,
        call_id=call_id,
        call_fingerprint=call_fp,
        signature_fingerprint=signature_fingerprint(signature) if signature else "",
    )


def _is_int(value: object) -> bool:
    return type(value) is int


def bind_signature(
    origin: SignatureOrigin,
    ref: SignatureRef,
    block: Block,
) -> SignatureBinding | None:
    """Records the caller-asserted protocol for a signed block.

    Returns ``None`` for invalid positions, unknown origins, unknown hosts,
    and unsigned blocks. A non-string signature on a supported host is a
    structural error and raises ``ValueError``.
    """
    if (
        not is_signature_origin(origin)
        or not _is_int(ref.message_index)
        or not _is_int(ref.block_index)
        or ref.message_index < -1
        or ref.block_index < 0
        or not block_signature(block)
    ):
        return None
    binding = _signature_record(origin, ref, block)
    if binding is None or not binding.signature_fingerprint:
        return None
    return binding


def response_signature_bindings(
    response: Response | None,
    origin: SignatureOrigin,
) -> list[SignatureBinding]:
    """Binds signed response blocks at their final IR positions."""
    if response is None or not is_signature_origin(origin):
        return []
    bindings: list[SignatureBinding] = []
    for index, block in enumerate(response.content):
        binding = bind_signature(origin, response_signature_ref(index), block)
        if binding is not None:
            bindings.append(binding)
    return bindings


def validate_tool_pairs(request: Request) -> None:
    """Validates INV-3/4 tool pairing before checked replay (spec/01 §3.10)."""
    if request is None:
        raise ValueError("ir: nil request for signature replay")

    def kind_of(block: object) -> tuple[str, str, str] | None:
        if isinstance(block, ToolUseBlock):
            return "function", block.id, "call"
        if isinstance(block, CustomToolUseBlock):
            return "custom", block.id, "call"
        if isinstance(block, ApplyPatchToolUseBlock):
            return "apply_patch", block.id, "call"
        if isinstance(block, ToolResultBlock):
            return "function", block.tool_use_id, "result"
        if isinstance(block, CustomToolResultBlock):
            return "custom", block.tool_use_id, "result"
        if isinstance(block, ApplyPatchToolResultBlock):
            return "apply_patch", block.tool_use_id, "result"
        return None

    pending: list[tuple[str, str]] = []
    open_calls: dict[str, str] = {}
    for index, message in enumerate(request.messages):
        calls: list[tuple[str, str]] = []
        results: list[tuple[str, str, bool]] = []
        for block in message.content:
            entry = kind_of(block)
            if entry is None:
                continue
            kind, call_id, side = entry
            if side == "call":
                calls.append((kind, call_id))
            else:
                running = isinstance(block, (ToolResultBlock, CustomToolResultBlock)) and (
                    block.status == "running"
                )
                results.append((kind, call_id, running))
        if calls and message.role != "assistant":
            raise ValueError("ir: tool calls require assistant role (INV-3)")
        seen: set[str] = set()
        for _kind, call_id in calls:
            if not call_id or call_id in seen:
                raise ValueError("ir: duplicate or empty call id (INV-3)")
            seen.add(call_id)
        if results or pending:
            if message.role != "user":
                raise ValueError(
                    f"ir: messages[{index}] tool results do not match preceding calls (INV-3)"
                )
            answered = [False] * len(pending)
            answer_order = 0
            seen_late: set[str] = set()
            for rkind, rid, running in results:
                match = next((pi for pi, p in enumerate(pending) if p[1] == rid), -1)
                if match >= 0:
                    if answered[match]:
                        raise ValueError(
                            f'ir: messages[{index}] duplicate tool result for call "{rid}" (INV-3)'
                        )
                    if pending[match][0] != rkind or match < answer_order:
                        raise ValueError(
                            f"ir: messages[{index}] tool result identity/type/order mismatch (INV-3)"
                        )
                    answered[match] = True
                    answer_order = match + 1
                    if running:
                        open_calls[rid] = rkind
                    continue
                okind = open_calls.get(rid)
                if okind is None or rid in seen_late:
                    raise ValueError(
                        f'ir: messages[{index}] orphan tool result for call "{rid}" (INV-3)'
                    )
                if okind != rkind:
                    raise ValueError(
                        f"ir: messages[{index}] tool result identity/type/order mismatch (INV-3)"
                    )
                seen_late.add(rid)
                if not running:
                    del open_calls[rid]
            if not all(answered):
                raise ValueError(
                    f"ir: messages[{index}] tool results do not match preceding calls (INV-3)"
                )
        pending = calls
    if pending:
        raise ValueError("ir: tool calls require following results (INV-3)")


@dataclass(frozen=True, slots=True)
class SignatureOptions:
    """Explicit signature options shared by the faces.

    ``bindings is not None`` (including an empty sequence) or
    ``expected_origin is not None`` selects checked request encoding; the
    default keeps legacy conversion untouched.
    """

    bindings: Sequence[SignatureBinding] | None = None
    expected_origin: SignatureOrigin | None = None

    @property
    def enabled(self) -> bool:
        return self.bindings is not None or self.expected_origin is not None

    def request_gate(
        self,
        request: Request,
        target: SignatureOrigin,
        target_name: str,
    ) -> SignatureGate | None:
        """Constructs the request gate when the options are present."""
        if not self.enabled:
            return None
        validate_tool_pairs(request)
        return SignatureGate(target, target_name, self.bindings, self.expected_origin)


def checked_request_gate(
    req: Request,
    target: SignatureOrigin,
    target_name: str,
    bindings: Sequence[SignatureBinding] | None = None,
    expected_origin: SignatureOrigin | None = None,
) -> SignatureGate | None:
    """Builds the shared checked-request gate, or ``None`` for legacy conversion.

    ``bindings is None and expected_origin is None`` keeps the default path.
    Structural gate errors raise ``ValueError``; faces wrap them in their own
    error type where their contract requires one.
    """
    options = SignatureOptions(
        bindings=None if bindings is None else tuple(bindings),
        expected_origin=expected_origin,
    )
    if not options.enabled:
        return None
    return options.request_gate(req, target, target_name)


def resolve_signature(
    gate: SignatureGate,
    ref: SignatureRef,
    block: Block,
    path: str,
    losses: list[Loss],
) -> tuple[str, bool]:
    """Resolves one signature host through the gate, appending any rejection
    loss to ``losses``. Returns ``(signature, rejected)``; a rejected
    signature is ``""`` and the caller must not write a credential."""
    resolved, gate_loss = gate.resolve(ref, block, path)
    if gate_loss is not None:
        losses.append(gate_loss)
        return "", True
    return resolved, False


class SignatureGate:
    """Resolves checked request signatures at exact request positions only.

    A stale or foreign binding never falls back to the declaration.
    """

    def __init__(
        self,
        target: SignatureOrigin,
        target_name: str,
        bindings: Sequence[SignatureBinding] | None = None,
        declaration: SignatureOrigin | None = None,
    ) -> None:
        required = {
            "gemini": SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "chatcompletions": SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "anthropic": SIGNATURE_ORIGIN_ANTHROPIC,
            "interactions": SIGNATURE_ORIGIN_INTERACTIONS,
        }.get(target_name)
        if required is None or target != required:
            raise ValueError("ir: invalid signature target")
        self._target = target
        self._name = target_name
        self._declared = declaration is not None
        self._expected: object = declaration
        self._bindings: dict[SignatureRef, SignatureBinding] = {}
        for binding in bindings or ():
            ref = binding.ref
            if (
                not _is_int(ref.message_index)
                or not _is_int(ref.block_index)
                or ref.message_index < 0
                or ref.block_index < 0
            ):
                raise ValueError("ir: invalid request signature position")
            if ref in self._bindings:
                raise ValueError(
                    "ir: duplicate signature binding at "
                    f"messages[{ref.message_index}].content[{ref.block_index}]"
                )
            self._bindings[ref] = binding

    def resolve(
        self,
        ref: SignatureRef,
        block: Block,
        block_path: str,
    ) -> tuple[str, Loss | None]:
        """Returns either the original signature or one safe omission loss."""
        signature = block_signature(block)
        if not signature:
            return "", None
        binding = self._bindings.get(ref)
        bound = binding is not None
        origin: object = binding.origin if binding is not None else self._expected
        if not bound and not self._declared:
            detail = f'signature origin is not verified for target "{self._name}"'
        elif origin != self._target:
            rendered = origin if is_signature_origin(origin) else "unknown"
            detail = f'signature origin "{rendered}" is not accepted by target "{self._name}"'
        elif binding is not None and not binding.matches(ref, block):
            detail = "signature binding does not match this block"
        else:
            return signature, None
        return "", Loss(
            path=f"{block_path}.signature",
            field="signature",
            reason=LOSS_UNMAPPED_FIELD,
            detail=detail,
        )


class SignatureCollector:
    """Observes successful decoder batches and publishes bindings at
    ``content_block_stop`` only (spec/20 §2.6)."""

    def __init__(self, origin: SignatureOrigin) -> None:
        if not is_signature_origin(origin):
            raise ValueError("ir: invalid signature origin")
        self._origin = origin
        self._pending: SignatureBinding | None = None
        self._closed: list[SignatureBinding] = []

    def observe(self, events: Iterable[Event]) -> None:
        """Records bindings in emitted IR order."""
        for event in events:
            if isinstance(event, ContentBlockStart):
                self._pending = _signature_record(
                    self._origin, response_signature_ref(event.index), event.block
                )
            elif isinstance(event, ContentBlockDelta):
                delta = event.delta
                pending = self._pending
                if (
                    isinstance(delta, SignatureDelta)
                    and delta.signature
                    and pending is not None
                    and pending.ref == response_signature_ref(event.index)
                    and pending.signature_fingerprint == ""
                ):
                    self._pending = replace(
                        pending,
                        signature_fingerprint=signature_fingerprint(delta.signature),
                    )
            elif isinstance(event, ContentBlockStop):
                pending = self._pending
                if (
                    pending is not None
                    and pending.ref == response_signature_ref(event.index)
                    and pending.signature_fingerprint
                ):
                    self._closed.append(pending)
                self._pending = None

    def bindings(self) -> list[SignatureBinding]:
        """Returns a caller-owned snapshot of closed blocks only."""
        return list(self._closed)


__all__ = [
    "SIGNATURE_ORIGIN_ANTHROPIC",
    "SIGNATURE_ORIGIN_GENERATE_CONTENT",
    "SIGNATURE_ORIGIN_INTERACTIONS",
    "SignatureOrigin",
    "SignatureRef",
    "SignatureBinding",
    "SignatureOptions",
    "SignatureGate",
    "SignatureCollector",
    "is_signature_origin",
    "response_signature_ref",
    "request_signature_ref",
    "signature_fingerprint",
    "call_fingerprint",
    "block_signature",
    "bind_signature",
    "response_signature_bindings",
    "checked_request_gate",
    "resolve_signature",
    "validate_tool_pairs",
]
