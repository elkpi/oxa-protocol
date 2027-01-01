"""Interactions SSE events ↔ IR events (spec/22 §6, N-IX-18 through N-IX-21)."""

from __future__ import annotations

import json
from typing import Any

from oxa._wire import _reject_constant
from oxa.google.interactions.decode import _audit_unknown, _order_json_losses, _source_document
from oxa.google.interactions.encode import _usage_losses
from oxa.ir.native import CodecError, RESUMPTION_LOSS_DETAIL
from oxa.ir.standard_fields import (
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.ir import (
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    SIGNATURE_ORIGIN_INTERACTIONS,
    STOP_END_TURN,
    STOP_OTHER,
    STOP_TOOL_USE,
    ApplyPatchToolUseBlock,
    COMPACTION_ITEM_LOSS_DETAIL,
    CitationDelta,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolInputDelta,
    CustomToolUseBlock,
    CompactionItemBlock,
    DocumentBlock,
    Event,
    ImageBlock,
    InputJsonDelta,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    RedactedThinkingBlock,
    SignatureBinding,
    SignatureCollector,
    SignatureDelta,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    ToolUseBlock,
    Usage,
    Terminal,
)
from oxa.ir.terminal import (
    terminal_not_encodable_loss,
    validate_terminal,
)
from oxa.modelmap import Table

_SERVERS = {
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
}


class InteractionsStreamError(ValueError):
    pass


def _object(value: Any, path: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise InteractionsStreamError(f"interactions: {path} must be an object")
    return value


def _string(value: Any, path: str) -> str:
    if not isinstance(value, str) or value == "":
        raise InteractionsStreamError(f"interactions: {path} is required")
    return value


def _usage(fields: Any) -> tuple[Usage, list[Loss]]:
    usage_obj = _object(fields, "usage")
    losses: list[Loss] = []
    input_tokens = 0
    output_tokens = 0
    for key in sorted(usage_obj):
        if key in ("total_input_tokens", "total_output_tokens"):
            value = usage_obj[key]
            if isinstance(value, bool) or not isinstance(value, int):
                raise InteractionsStreamError(f"interactions: usage {key} must be an integer")
            if key == "total_input_tokens":
                input_tokens = value
            else:
                output_tokens = value
        elif key == "total_thought_tokens":
            losses.append(
                Loss(
                    "interaction.usage.total_thought_tokens",
                    "total_thought_tokens",
                    LOSS_UNMAPPED_FIELD,
                    "Interactions total_thought_tokens has no confirmed IR equivalent",
                )
            )
        else:
            losses.append(
                Loss(
                    f"interaction.usage.{key}",
                    key,
                    LOSS_UNMAPPED_FIELD,
                    f"Interactions {key} has no IR equivalent",
                )
            )
    usage = Usage(input_tokens=input_tokens, output_tokens=output_tokens)
    try:
        validate_usage(usage)
    except CodecError as exc:
        raise InteractionsStreamError(f"interactions: {exc}") from exc
    return usage, losses


class StreamDecoder:
    """Incrementally converts parsed Interactions events into IR events."""

    def __init__(
        self,
        table: Table | None = None,
        *,
        terminal_facts: bool = False,
        signature_bindings: bool = False,
    ) -> None:
        self._table = table
        self._terminal_facts = terminal_facts
        self._terminal: Terminal | None = None
        self._id = ""
        self._model = ""
        self._started = False
        self._completed = False
        self._flushed = False
        self._next = 0
        self._native_index: int | None = None
        self._open = ""
        self._tool_id = ""
        self._tool_name = ""
        self._args: list[str] = []
        self._pending: list[Event] = []
        self._calls = 0
        self._sig_seen = False
        self._losses: list[Loss] = []
        self._signature_collector = (
            SignatureCollector(SIGNATURE_ORIGIN_INTERACTIONS)
            if signature_bindings
            else None
        )

    def losses(self) -> list[Loss]:
        return list(self._losses)

    def signature_bindings(self) -> list[SignatureBinding]:
        if self._signature_collector is None:
            return []
        return self._signature_collector.bindings()

    @property
    def terminal(self) -> Terminal | None:
        """The final terminal companion observed when ``terminal_facts`` is on."""
        return self._terminal

    def feed(self, event: dict[str, Any], raw_text: str = "") -> list[Event]:
        try:
            document = _source_document(event, raw_text)
        except ValueError as error:
            raise InteractionsStreamError(str(error)) from error
        if not isinstance(event, dict):
            raise InteractionsStreamError("interactions: stream event must be an object")
        before = len(self._losses)
        was_dropped = self._open == "drop"
        kind = self._event_kind(event)
        try:
            events = self._feed(event, kind)
        except InteractionsStreamError:
            del self._losses[before:]
            raise
        self._audit_event(event, kind, was_dropped)
        if document is not None:
            losses = self._losses[before:]
            _order_json_losses(document, losses)
            self._losses[before:] = losses
        if self._signature_collector is not None:
            self._signature_collector.observe(events)
        return events

    @staticmethod
    def _event_kind(payload: dict[str, Any]) -> str:
        if "event_type" in payload:
            kind = payload["event_type"]
            if not isinstance(kind, str) or kind == "":
                raise InteractionsStreamError("interactions: stream event event_type must be a non-empty string")
            return kind
        kind = payload.get("type")
        if not isinstance(kind, str) or kind == "":
            raise InteractionsStreamError("interactions: stream event type is required")
        return kind
    def _audit_event(self, event: dict[str, Any], kind: str, was_dropped: bool) -> None:
        envelope = {"event_type", "type"}
        if kind in ("interaction.created", "interaction.completed"):
            _audit_unknown(event, envelope | {"interaction"}, "", self._losses)
            _audit_unknown(event["interaction"], {"id", "model", "status", "object", "usage"}, "interaction", self._losses)
        elif kind == "step.start":
            _audit_unknown(event, envelope | {"index", "step"}, "", self._losses)
            if self._open == "drop":
                return
            step = event["step"]
            fields = {
                "function_call": {"type", "id", "name", "arguments"},
                "model_output": {"type", "content"},
                "thought": {"type", "summary", "signature"},
            }
            _audit_unknown(step, fields[step["type"]], "step", self._losses)
        elif kind == "step.delta" and not was_dropped:
            _audit_unknown(event, envelope | {"index", "delta"}, "", self._losses)
            delta = event["delta"]
            fields = {
                "text": {"type", "text"},
                "thought_summary": {"type", "content"},
                "thought_signature": {"type", "signature"},
                "arguments_delta": {"type", "arguments"},
            }.get(delta["type"])
            if fields is not None:
                _audit_unknown(delta, fields, "delta", self._losses)
            if delta["type"] == "thought_summary":
                _audit_unknown(delta["content"], {"type", "text"}, "delta.content", self._losses)
        elif kind == "step.stop" and not was_dropped:
            _audit_unknown(event, envelope | {"index"}, "", self._losses)

    def _feed(self, event: dict[str, Any], kind: str) -> list[Event]:
        if self._flushed:
            raise InteractionsStreamError("interactions: event after Flush")
        if self._completed:
            raise InteractionsStreamError("interactions: event after completion")
        payload = _object(event, "stream event")
        if kind == "interaction.created":
            return self._created(payload.get("interaction"))
        if kind == "interaction.status_update":
            return []
        if kind == "step.start":
            return self._start(payload)
        if kind == "step.delta":
            return self._delta(payload)
        if kind == "step.stop":
            self._check_index(payload)
            return self._stop()
        if kind == "interaction.completed":
            return self._complete(payload.get("interaction"))
        self._losses.append(
            Loss(
                "event_type",
                "event_type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Interactions stream event {kind} has no IR equivalent",
            )
        )
        return []

    def flush(self) -> list[Event]:
        if self._flushed:
            raise InteractionsStreamError("interactions: Flush called twice")
        self._flushed = True
        if not self._completed:
            raise InteractionsStreamError("interactions: stream ended before interaction.completed")
        return []

    def _created(self, raw: Any) -> list[Event]:
        interaction = _object(raw, "interaction")
        identity = _string(interaction.get("id"), "interaction.id")
        model = _string(interaction.get("model"), "interaction.model")
        if self._started and (identity != self._id or model != self._model):
            raise InteractionsStreamError("interactions: stream identity changed")
        if self._started:
            return []
        self._started = True
        self._id, self._model = identity, model
        mapped = self._table.map(self._model) if self._table is not None else self._model
        return [MessageStart(id=self._id, model=mapped)]

    def _start(self, event: dict[str, Any]) -> list[Event]:
        if not self._started:
            raise InteractionsStreamError("interactions: step before interaction.created")
        if self._open:
            raise InteractionsStreamError("interactions: step.start before step.stop")
        index = event.get("index")
        if isinstance(index, bool) or not isinstance(index, int) or index < 0:
            raise InteractionsStreamError("interactions: step.start requires a non-negative index")
        step = _object(event.get("step"), "step")
        kind = _string(step.get("type"), "step.type")
        tool_id = tool_name = ""
        if kind == "function_call":
            tool_id = _string(step.get("id"), "function_call.id")
            tool_name = _string(step.get("name"), "function_call.name")
        # Commit state only after the event fully validates: a failed step.start
        # leaves the decoder untouched, so the caller can correct and retry.
        self._native_index = index
        self._sig_seen = False
        if kind == "model_output":
            self._open = "text"
            return [ContentBlockStart(index=self._next, block=TextBlock(text=""))]
        if kind == "thought":
            self._open = "thinking"
            return [ContentBlockStart(index=self._next, block=ThinkingBlock(thinking=""))]
        if kind == "function_call":
            self._tool_id = tool_id
            self._tool_name = tool_name
            self._open = "tool"
            self._args = []
            self._pending = []
            return []
        detail = (
            "Interactions server tool step has no IR equivalent"
            if kind in _SERVERS
            else f"Interactions stream step {kind} has no IR equivalent"
        )
        self._losses.append(Loss("step", "type", LOSS_UNSUPPORTED_SEMANTIC, detail))
        self._open = "drop"
        return []

    def _delta(self, event: dict[str, Any]) -> list[Event]:
        if not self._open:
            raise InteractionsStreamError("interactions: step.delta without an open step")
        self._check_index(event)
        if self._open == "drop":
            return []
        delta = _object(event.get("delta"), "delta")
        kind = _string(delta.get("type"), "delta.type")
        if kind == "text":
            if self._open != "text":
                raise InteractionsStreamError("interactions: text delta outside model_output")
            if self._sig_seen:
                raise InteractionsStreamError("interactions: text delta after signature")
            text = delta.get("text")
            if not isinstance(text, str):
                raise InteractionsStreamError("interactions: text delta must be a string")
            return [ContentBlockDelta(index=self._next, delta=TextDelta(text=text))]
        if kind == "thought_summary":
            if self._open != "thinking":
                raise InteractionsStreamError("interactions: thought summary outside thought")
            if self._sig_seen:
                raise InteractionsStreamError("interactions: thought summary after signature")
            content = delta.get("content")
            if not isinstance(content, dict) or not isinstance(content.get("text"), str):
                raise InteractionsStreamError("interactions: thought summary requires content.text")
            summary = content["text"]
            return [ContentBlockDelta(index=self._next, delta=ThinkingDelta(text=summary))]
        if kind == "thought_signature":
            if self._open not in ("thinking", "text", "tool"):
                raise InteractionsStreamError("interactions: signature has no open block")
            signature = delta.get("signature")
            if not isinstance(signature, str) or signature == "":
                raise InteractionsStreamError("interactions: signature must be a non-empty string")
            if self._sig_seen:
                raise InteractionsStreamError("interactions: second signature on one block")
            self._sig_seen = True
            pending = ContentBlockDelta(index=self._next, delta=SignatureDelta(signature=signature))
            if self._open == "tool":
                self._pending.append(pending)
                return []
            return [pending]
        if kind == "arguments_delta":
            if self._open != "tool":
                raise InteractionsStreamError("interactions: arguments delta outside function_call")
            if self._sig_seen:
                raise InteractionsStreamError("interactions: arguments delta after signature")
            arguments = delta.get("arguments")
            if not isinstance(arguments, str):
                raise InteractionsStreamError("interactions: arguments delta must be a string")
            self._args.append(arguments)
            return []
        self._losses.append(
            Loss(
                "delta.type",
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Interactions stream delta {kind} has no IR equivalent",
            )
        )
        return []

    def _check_index(self, event: dict[str, Any]) -> None:
        index = event.get("index")
        if not self._open or isinstance(index, bool) or not isinstance(index, int) or index != self._native_index:
            raise InteractionsStreamError("interactions: step index does not match open step")

    def _stop(self) -> list[Event]:
        if not self._open:
            raise InteractionsStreamError("interactions: step.stop without an open step")
        if self._open == "drop":
            self._open = ""
            return []
        events: list[Event] = []
        if self._open == "tool":
            fragments = self._args or ["{}"]
            events.append(
                ContentBlockStart(
                    index=self._next,
                    block=ToolUseBlock(id=self._tool_id, name=self._tool_name, input="".join(fragments)),
                )
            )
            events.extend(
                ContentBlockDelta(index=self._next, delta=InputJsonDelta(partial_json=fragment))
                for fragment in fragments
            )
            events.extend(self._pending)
            self._pending = []
            self._calls += 1
        events.append(ContentBlockStop(index=self._next))
        self._next += 1
        self._open = ""
        self._sig_seen = False
        return events

    def _complete(self, raw: Any) -> list[Event]:
        if not self._started:
            raise InteractionsStreamError("interactions: completion before interaction.created")
        interaction = _object(raw, "interaction")
        status = _string(interaction.get("status"), "status")
        identity = interaction.get("id")
        if identity is not None:
            if not isinstance(identity, str):
                raise InteractionsStreamError("interactions: interaction.completed id must be a string")
            if self._id and identity != self._id:
                raise InteractionsStreamError("interactions: interaction.completed id does not match the stream identity")
        model = interaction.get("model")
        if model is not None:
            if not isinstance(model, str):
                raise InteractionsStreamError("interactions: interaction.completed model must be a string")
            if self._model and model != self._model:
                raise InteractionsStreamError("interactions: interaction.completed model does not match the stream identity")
        retained_calls = self._calls + (1 if self._open == "tool" else 0)
        if status == "completed":
            if retained_calls:
                raise InteractionsStreamError("interactions: completed stream contains a function call")
            stop = STOP_END_TURN
        elif status == "requires_action":
            if not retained_calls:
                raise InteractionsStreamError("interactions: requires_action stream has no function call")
            stop = STOP_TOOL_USE
        else:
            stop = STOP_OTHER
            self._losses.append(
                Loss("interaction.status", "status", LOSS_UNMAPPED_VALUE, f"unmapped interaction status {status}")
            )
        usage = Usage()
        if "usage" in interaction:
            usage, losses = _usage(interaction["usage"])
            self._losses.extend(losses)
        try:
            validate_usage(usage)
        except ValueError as exc:
            raise InteractionsStreamError(str(exc)) from exc
        events: list[Event] = []
        if self._open:
            events.extend(self._stop())
        terminal = None
        if self._terminal_facts:
            category = {
                "completed": "completed",
                "requires_action": "requires_action",
                "failed": "failed",
                "cancelled": "cancelled",
                "incomplete": "incomplete",
                "budget_exceeded": "budget_exceeded",
            }.get(status)
            terminal = Terminal(category, status) if category is not None else None
            self._terminal = terminal
        self._completed = True
        events.append(MessageDelta(stop_reason=stop, usage=usage, terminal=terminal))
        events.append(MessageDone())
        return events


def _stream_block_kind(block: Any) -> str:
    if isinstance(block, TextBlock):
        return "text"
    if isinstance(block, ThinkingBlock):
        return "thinking"
    if isinstance(block, ToolUseBlock):
        return "tool"
    if isinstance(block, CustomToolUseBlock):
        return "custom"
    if isinstance(block, ApplyPatchToolUseBlock):
        return "apply_patch"
    if isinstance(block, ImageBlock):
        return "image"
    if isinstance(block, DocumentBlock):
        return "document"
    if isinstance(block, RedactedThinkingBlock):
        return "redacted"
    return "other"


def _delta_fits_block(kind: str, delta: Any) -> bool:
    if kind == "text":
        return isinstance(delta, (TextDelta, CitationDelta, SignatureDelta))
    if kind == "thinking":
        return isinstance(delta, (ThinkingDelta, SignatureDelta))
    if kind == "tool":
        return isinstance(delta, (InputJsonDelta, SignatureDelta))
    if kind == "custom":
        return isinstance(delta, CustomToolInputDelta)
    return False


def _citation_loss() -> Loss:
    return Loss("block", "citations", LOSS_UNSUPPORTED_SEMANTIC, "Interactions has no text citation representation")


class StreamEncoder:
    """Renders IR events as parsed Interactions SSE payloads."""

    def __init__(self, table: Table | None = None, *, terminal_facts: bool = False) -> None:
        self._table = table
        self._terminal_facts = terminal_facts
        self._id = ""
        self._model = ""
        self._next = 0
        self._wire_next = 0
        self._open = ""
        self._block_kind = ""
        self._citation_lossed = False
        self._signature = ""
        self._signature_seen = False
        self._signature_pending = ""
        self._tool_input = ""
        self._custom_input = ""
        self._fragments: list[str] = []
        self._calls = 0
        self._call_blocks_seen = False
        self._started = False
        self._finished = False
        self._done = False
        self._ordinal = 0

    def apply(self, event: Event) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._done or (self._finished and not isinstance(event, MessageDone)):
            raise InteractionsStreamError("interactions: event after stream termination")
        if not self._started and not isinstance(event, MessageStart):
            raise InteractionsStreamError("interactions: stream must start with message_start")
        ordinal = self._ordinal
        self._ordinal += 1
        if isinstance(event, MessageStart):
            if self._started:
                raise InteractionsStreamError("interactions: duplicate message_start")
            if not event.id or not event.model:
                raise InteractionsStreamError("interactions: message_start requires id and model")
            self._started = True
            self._id, self._model = event.id, event.model
            mapped = self._table.map(self._model) if self._table is not None else self._model
            return [
                {
                    "event_type": "interaction.created",
                    "interaction": {
                        "id": self._id,
                        "model": mapped,
                        "status": "in_progress",
                        "object": "interaction",
                    },
                }
            ], []
        if isinstance(event, ContentBlockStart):
            if self._open:
                raise InteractionsStreamError("interactions: content block started before the previous block stopped")
            if event.index != self._next:
                raise InteractionsStreamError(
                    f"interactions: content block index {event.index}, want {self._next}"
                )
            validate_block_standard_fields(
                event.block, f"events[{ordinal}].block"
            )
            self._signature_seen = False
            self._block_kind = _stream_block_kind(event.block)
            self._citation_lossed = False
            losses: list[Loss] = []
            block = event.block
            if isinstance(block, (ToolUseBlock, CustomToolUseBlock, ApplyPatchToolUseBlock)):
                self._call_blocks_seen = True
            if isinstance(block, (TextBlock, ThinkingBlock, ToolUseBlock)):
                self._signature = block.signature or ""
            if isinstance(block, TextBlock):
                self._open = "model_output"
                losses.extend(
                    phase_omissions(
                        f"events[{ordinal}].block.phase", block.phase
                    )
                )
            elif isinstance(block, ThinkingBlock):
                self._open = "thought"
                losses.extend(
                    thinking_kind_omissions(
                        f"events[{ordinal}].block.kind", block.kind
                    )
                )
            elif isinstance(block, ToolUseBlock):
                if not block.id or not block.name:
                    raise InteractionsStreamError("interactions: tool block requires id and name")
                try:
                    parsed_input = json.loads(block.input, parse_constant=_reject_constant)
                except (TypeError, ValueError) as exc:
                    raise InteractionsStreamError("interactions: tool input must be a JSON object") from exc
                if not isinstance(parsed_input, dict):
                    raise InteractionsStreamError("interactions: tool input must be a JSON object")
                self._tool_input = block.input
                self._fragments = []
                self._open = "function_call"
                return [
                    {
                        "event_type": "step.start",
                        "index": self._wire_next,
                        "step": {"type": "function_call", "id": block.id, "name": block.name, "arguments": {}},
                    }
                ], []
            elif isinstance(block, CompactionItemBlock):
                if not block.encrypted_content:
                    raise InteractionsStreamError("interactions: compaction item encrypted_content is required")
                self._open = "drop"
                self._block_kind = "other"
                return [], [Loss(f"events[{ordinal}].block", "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL)]
            elif isinstance(block, CustomToolUseBlock):
                self._custom_input = block.input
                self._fragments = []
                self._open = "drop"
                return [], [Loss("block", "type", LOSS_UNSUPPORTED_SEMANTIC, "Interactions has no representation for this block")]
            else:
                self._open = "drop"
                return [], [Loss("block", "type", LOSS_UNSUPPORTED_SEMANTIC, "Interactions has no representation for this block")]
            start = {"event_type": "step.start", "index": self._wire_next, "step": {"type": self._open}}
            events = [start]
            if isinstance(block, TextBlock) and block.citations:
                losses.append(_citation_loss())
                self._citation_lossed = True
            if isinstance(block, TextBlock) and block.text:
                events.append({"event_type": "step.delta", "index": self._wire_next, "delta": {"type": "text", "text": block.text}})
            elif isinstance(block, ThinkingBlock) and block.thinking:
                events.append({"event_type": "step.delta", "index": self._wire_next, "delta": {"type": "thought_summary", "content": {"type": "text", "text": block.thinking}}})
            return events, losses
        if isinstance(event, ContentBlockDelta):
            if not self._open or event.index != self._next:
                raise InteractionsStreamError("interactions: delta does not match open block")
            if not _delta_fits_block(self._block_kind, event.delta):
                raise InteractionsStreamError("interactions: delta type does not match the open block")
            if self._open == "drop":
                if self._block_kind == "custom":
                    delta = event.delta
                    if not isinstance(delta, CustomToolInputDelta):
                        raise InteractionsStreamError("interactions: delta type does not match the open block")
                    self._fragments.append(delta.text)
                return [], []
            if self._signature_seen:
                raise InteractionsStreamError("interactions: delta after signature")
            delta = event.delta
            if isinstance(delta, TextDelta):
                payload: dict[str, Any] = {"type": "text", "text": delta.text}
            elif isinstance(delta, ThinkingDelta):
                payload = {"type": "thought_summary", "content": {"type": "text", "text": delta.text}}
            elif isinstance(delta, SignatureDelta):
                if not delta.signature:
                    raise InteractionsStreamError("interactions: signature delta requires a non-empty signature")
                self._signature, self._signature_seen = "", True
                if self._open == "function_call":
                    self._signature_pending = delta.signature
                    return [], []
                payload = {"type": "thought_signature", "signature": delta.signature}
            elif isinstance(delta, InputJsonDelta):
                self._fragments.append(delta.partial_json)
                payload = {"type": "arguments_delta", "arguments": delta.partial_json}
            elif isinstance(delta, CitationDelta):
                if self._citation_lossed:
                    return [], []
                self._citation_lossed = True
                return [], [_citation_loss()]
            else:
                raise InteractionsStreamError("interactions: unsupported delta for the open block")
            return [{"event_type": "step.delta", "index": self._wire_next, "delta": payload}], []
        if isinstance(event, ContentBlockStop):
            if not self._open or event.index != self._next:
                raise InteractionsStreamError("interactions: stop does not match open block")
            if self._open == "drop":
                if self._block_kind == "custom" and self._fragments and "".join(self._fragments) != self._custom_input:
                    raise InteractionsStreamError("interactions: custom tool input does not match delta fragments")
                self._next += 1
                self._open, self._block_kind, self._signature, self._signature_seen, self._signature_pending, self._citation_lossed = "", "", "", False, "", False
                self._custom_input, self._fragments = "", []
                return [], []
            events = []
            if self._open == "function_call":
                self._calls += 1
                if self._fragments and "".join(self._fragments) != self._tool_input:
                    raise InteractionsStreamError("interactions: tool input does not match delta fragments")
                if not self._fragments:
                    events.append({"event_type": "step.delta", "index": self._wire_next, "delta": {"type": "arguments_delta", "arguments": self._tool_input}})
            if self._signature:
                events.append({"event_type": "step.delta", "index": self._wire_next, "delta": {"type": "thought_signature", "signature": self._signature}})
            if self._signature_pending:
                events.append({"event_type": "step.delta", "index": self._wire_next, "delta": {"type": "thought_signature", "signature": self._signature_pending}})
            events.append({"event_type": "step.stop", "index": self._wire_next})
            self._next += 1
            self._wire_next += 1
            self._open, self._block_kind, self._signature, self._signature_seen, self._signature_pending, self._citation_lossed = "", "", "", False, "", False
            return events, []
        if isinstance(event, MessageDelta):
            if self._open:
                raise InteractionsStreamError("interactions: message_delta with an open block")
            if self._finished:
                raise InteractionsStreamError("interactions: duplicate message_delta")
            resumption_losses = (
                [
                    Loss(
                        "stop_details.resumption",
                        "resumption",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        RESUMPTION_LOSS_DETAIL,
                    )
                ]
                if event.resumption is not None
                else []
            )
            if self._terminal_facts and event.terminal is not None:
                return self._terminal_companion(event, resumption_losses)
            if event.stop_reason == STOP_TOOL_USE:
                if self._calls == 0:
                    raise InteractionsStreamError("interactions: tool_use stream has no function call")
                status = "requires_action"
            elif event.stop_reason == STOP_END_TURN:
                if self._calls:
                    raise InteractionsStreamError("interactions: end_turn stream contains a function call")
                status = "completed"
            else:
                raise InteractionsStreamError(f"interactions: stop reason {event.stop_reason} cannot be encoded")
            try:
                validate_usage(event.usage)
            except CodecError as exc:
                raise InteractionsStreamError(f"interactions: {exc}") from exc
            self._finished = True
            losses = [*_usage_losses(event.usage), *resumption_losses]
            return [
                {
                    "event_type": "interaction.completed",
                    "interaction": {
                        "id": self._id,
                        "status": status,
                        "usage": {
                            "total_input_tokens": event.usage.input_tokens,
                            "total_output_tokens": event.usage.output_tokens,
                        },
                    },
                }
            ], losses
        if isinstance(event, MessageDone):
            if not self._finished:
                raise InteractionsStreamError("interactions: message_done before message_delta")
            self._done = True
            return [], []
        raise InteractionsStreamError("interactions: unsupported IR stream event")

    def _terminal_companion(
        self, event: MessageDelta, resumption_losses: list[Loss]
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        comp = event.terminal
        assert comp is not None
        try:
            validate_usage(event.usage)
            validate_terminal(comp, event.stop_reason)
        except ValueError as exc:
            raise InteractionsStreamError(str(exc)) from exc
        category = comp.category
        status: str
        if category == "completed":
            if self._calls:
                raise InteractionsStreamError(
                    "interactions: completed stream contains a function call"
                )
            status = "completed"
        elif category == "requires_action":
            if not self._call_blocks_seen:
                raise InteractionsStreamError(
                    "interactions: requires_action stream has no function call"
                )
            if self._calls == 0:
                self._finished = True
                return [], [terminal_not_encodable_loss(comp), *resumption_losses]
            status = "requires_action"
        elif category in ("failed", "cancelled", "incomplete"):
            status = category
        elif category == "budget_exceeded":
            status = "incomplete"
        else:  # refusal / unknown
            self._finished = True
            return [], [terminal_not_encodable_loss(comp), *resumption_losses]
        self._finished = True
        losses = [*_usage_losses(event.usage), *resumption_losses]
        return [
            {
                "event_type": "interaction.completed",
                "interaction": {
                    "id": self._id,
                    "status": status,
                    "usage": {
                        "total_input_tokens": event.usage.input_tokens,
                        "total_output_tokens": event.usage.output_tokens,
                    },
                },
            }
        ], losses
