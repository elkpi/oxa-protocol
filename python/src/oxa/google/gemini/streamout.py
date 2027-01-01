"""IR events → Gemini stream chunks (N-S-12, spec/18 §7)."""

from __future__ import annotations

import json
from typing import Any

from oxa.google.gemini.decode import DEFAULT_TOOL_ID_PREFIX
from oxa.google.gemini.encode import _dump_wire, _RawObject, _encode_usage
from oxa.ir import (
    COMPACTION_ITEM_LOSS_DETAIL,
    CompactionItemBlock,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    Event,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    TextBlock,
    ThinkingBlock,
    ToolUseBlock,
    Terminal,
    terminal_not_encodable_loss,
    validate_terminal,
    validate_usage,
)
from oxa.ir.native import RESUMPTION_LOSS_DETAIL
from oxa.ir.standard_fields import (
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
)
from oxa.modelmap import Table


class GeminiStreamEncodeError(ValueError):
    pass


class StreamEncoder:
    """Incrementally renders ordered IR events as Gemini stream chunks."""

    def __init__(self, table: Table | None = None, *, terminal_facts: bool = False) -> None:
        self._table = table
        self._terminal_facts = terminal_facts
        self._tool_seen = False
        self._started = False
        self._finished = False
        self._done = False
        self._id = ""
        self._model = ""
        self._next_index = 0
        self._drop_block = False
        self._index = -1
        self._kind: str | None = None
        self._block: Any = None
        self._signature = ""
        self._signature_delta = False
        self._fragments: list[str] = []
        self._fragment_seen = False
        self._citation_loss_seen = False
        self._ordinal = 0

    def _error(self, message: str) -> Any:
        raise GeminiStreamEncodeError(f"gemini: {message}")

    def _chunk(self, part: dict[str, Any]) -> dict[str, Any]:
        return {
            "responseId": self._id,
            "modelVersion": self._model,
            "candidates": [
                {"index": 0, "content": {"role": "model", "parts": [part]}}
            ],
        }

    def apply_json(self, ev: Event) -> tuple[list[str], list[Loss]]:
        """Render chunks as JSON while preserving opaque payload text."""
        chunks, losses = self.apply(ev)
        return [_dump_wire(chunk) for chunk in chunks], losses

    def apply(self, ev: Event) -> tuple[list[dict[str, Any]], list[Loss]]:
        if not self._started and not isinstance(ev, (MessageStart, MessageDone)):
            self._error("stream must start with message_start")
        ordinal = self._ordinal
        self._ordinal += 1
        if self._done or (self._finished and not isinstance(ev, MessageDone)):
            self._error("event applied after stream termination")
        if isinstance(ev, MessageStart):
            if self._started:
                self._error("duplicate message_start")
            self._started = True
            self._id = ev.id
            self._model = (
                self._table.map(ev.model) if self._table is not None else ev.model
            )
            return [], []
        if isinstance(ev, ContentBlockStart):
            if not self._started or self._kind is not None or ev.index != self._next_index:
                self._error("content_block_start out of grammar order")
            block = ev.block
            validate_block_standard_fields(block, f"events[{ordinal}].block")
            if isinstance(block, CompactionItemBlock):
                if not block.encrypted_content:
                    self._error("compaction item encrypted_content is required")
                self._drop_block = True
                self._kind = "drop"
                self._index = ev.index
                self._signature = ""
                self._signature_delta = False
                return [], [
                    Loss(
                        path=f"events[{ordinal}].block",
                        field="type",
                        reason=LOSS_UNSUPPORTED_SEMANTIC,
                        detail=COMPACTION_ITEM_LOSS_DETAIL,
                    )
                ]
            block_losses: list[Loss] = []
            initial_chunks: list[dict[str, Any]] = []
            if isinstance(block, TextBlock):
                self._kind = "text"
                block_losses.extend(
                    phase_omissions(
                        f"events[{ordinal}].block.phase", block.phase
                    )
                )
                if block.text != "":
                    initial_chunks.append(self._chunk({"text": block.text}))
            elif isinstance(block, ThinkingBlock):
                self._kind = "thinking"
                block_losses.extend(
                    thinking_kind_omissions(
                        f"events[{ordinal}].block.kind", block.kind
                    )
                )
                if block.thinking != "":
                    initial_chunks.append(
                        self._chunk({"text": block.thinking, "thought": True})
                    )
            elif isinstance(block, ToolUseBlock):
                if not block.id or not block.name:
                    self._error("functionCall requires non-empty id and name")
                self._kind = "tool"
                self._tool_seen = True
            else:
                self._error(f"unsupported stream block type {getattr(block, 'type', '?')}")
            self._index = ev.index
            self._block = block
            self._signature = block.signature or ""
            self._signature_delta = False
            self._fragments = []
            self._fragment_seen = False
            self._citation_loss_seen = False
            return initial_chunks, block_losses
        if isinstance(ev, ContentBlockDelta):
            if self._kind is None or ev.index != self._index:
                self._error("delta does not match open block")
            if self._kind == "drop":
                self._error("compaction item does not accept deltas")
            if self._signature_delta:
                self._error("delta after signature_delta")
            delta = ev.delta
            if delta.type == "signature_delta":
                self._signature_delta = True
                self._signature = delta.signature
                return [], []
            if delta.type == "text_delta" and self._kind == "text":
                return [self._chunk({"text": delta.text})], []
            if delta.type == "thinking_delta" and self._kind == "thinking":
                return [self._chunk({"text": delta.text, "thought": True})], []
            if delta.type == "input_json_delta" and self._kind == "tool":
                self._fragments.append(delta.partial_json)
                self._fragment_seen = True
                return [], []
            if delta.type == "citation_delta" and self._kind == "text":
                if self._citation_loss_seen:
                    return [], []
                self._citation_loss_seen = True
                return [], [
                    Loss(
                        path=f"events[{ordinal}].delta.citation",
                        field="citations",
                        reason=LOSS_UNSUPPORTED_SEMANTIC,
                        detail="Gemini has no text citations field",
                    )
                ]
            self._error("delta does not match block")
        if isinstance(ev, ContentBlockStop):
            if self._kind is None or ev.index != self._index:
                self._error("stop does not match open block")
            if self._kind == "drop":
                self._kind = None
                self._block = None
                self._drop_block = False
                self._next_index += 1
                return [], []
            part: dict[str, Any] | None = None
            if self._kind == "tool":
                block = self._block
                args = _parse_object(block.input, "functionCall args")
                if self._fragment_seen and "".join(self._fragments) != block.input:
                    self._error("tool input does not match delta fragments")
                call: dict[str, Any] = {"name": block.name, "args": _RawObject(args, block.input)}
                if not block.id.startswith(DEFAULT_TOOL_ID_PREFIX):
                    call["id"] = block.id
                part = {"functionCall": call}
            if self._signature:
                if part is None and self._kind in ("text", "thinking"):
                    part = {"text": ""}
                    if self._kind == "thinking":
                        part["thought"] = True
                if part is None:
                    self._error("signature on an unsupported block")
                part["thoughtSignature"] = self._signature
            self._kind = None
            self._block = None
            self._next_index += 1
            self._signature = ""
            return ([self._chunk(part)] if part is not None else []), []
        if isinstance(ev, MessageDelta):
            if self._kind is not None:
                self._error("message_delta with an open block")
            if self._terminal_facts and ev.terminal is not None:
                try:
                    gated = self._terminal_gate(ev)
                except ValueError:
                    self._ordinal -= 1
                    raise
                if gated is not None:
                    return gated
            losses: list[Loss] = []
            reason = _finish_reason(ev.stop_reason, losses)
            usage_metadata, usage_losses = _encode_usage(ev.usage)
            losses.extend(usage_losses)
            if ev.resumption is not None:
                losses.append(
                    Loss(
                        "stop_details.resumption",
                        "resumption",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        RESUMPTION_LOSS_DETAIL,
                    )
                )
            self._finished = True
            return (
                [
                    {
                        "responseId": self._id,
                        "modelVersion": self._model,
                        "candidates": [{"index": 0, "finishReason": reason}],
                        "usageMetadata": usage_metadata,
                    }
                ],
                losses,
            )
        if isinstance(ev, MessageDone):
            if not self._finished:
                self._error("message_done without message_delta")
            self._done = True
            return [], []
        self._error("unsupported event")
        return [], []

    def _terminal_gate(
        self, ev: MessageDelta
    ) -> tuple[list[dict[str, Any]], list[Loss]] | None:
        comp = ev.terminal
        assert comp is not None
        # Structural validation before any state mutation (spec/20 §2.2).
        try:
            validate_usage(ev.usage)
            validate_terminal(comp, ev.stop_reason)
        except ValueError as exc:
            raise GeminiStreamEncodeError(str(exc)) from exc
        category = comp.category
        if category in ("completed", "refusal"):
            return None
        if category == "requires_action":
            if not self._tool_seen:
                self._error("requires_action terminal has no tool call block")
            return None
        self._finished = True
        return [], [terminal_not_encodable_loss(comp)]


def _finish_reason(stop: str, losses: list[Loss]) -> str:
    if stop in (STOP_END_TURN, STOP_TOOL_USE):
        return "STOP"
    if stop == STOP_MAX_TOKENS:
        return "MAX_TOKENS"
    if stop == STOP_REFUSAL:
        return "SAFETY"
    if stop == STOP_STOP_SEQUENCE:
        losses.append(
            Loss(
                path="stop_reason",
                field="stop_reason",
                reason=LOSS_UNMAPPED_VALUE,
                detail="Gemini has no stop sequence name",
            )
        )
        return "STOP"
    if stop == STOP_OTHER:
        raise GeminiStreamEncodeError(
            "gemini: IR stop_reason other has no Gemini equivalent"
        )
    raise GeminiStreamEncodeError(f"gemini: unsupported stop reason {stop!r}")


def _parse_object(text: str, what: str) -> dict[str, Any]:
    from oxa._wire import _reject_constant

    try:
        value = json.loads(text, parse_constant=_reject_constant)
    except (json.JSONDecodeError, ValueError) as exc:
        raise GeminiStreamEncodeError(f"gemini: {what}: {exc}") from exc
    if not isinstance(value, dict):
        raise GeminiStreamEncodeError(f"gemini: {what} must be a JSON object")
    return value
