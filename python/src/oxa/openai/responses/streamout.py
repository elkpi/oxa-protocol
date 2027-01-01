"""OpenAI Responses streaming encoder: converts IR events into Responses streaming events (IR → face)."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

from oxa.ir import (
    EncryptedContentBlock,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    LOSS_UNMAPPED_VALUE,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    Event,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    CustomToolInputDelta,
    CustomToolUseBlock,
    InputJsonDelta,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    RedactedThinkingBlock,
    SignatureDelta,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    CitationDelta,
    ToolUseBlock,
    CompactionItemBlock,
    Usage,
    WebSearchCallBlock,
    Terminal,
    validate_terminal,
    validate_usage,
    validate_web_citation,
    terminal_not_encodable_loss,
)
from oxa.modelmap import Table
from oxa.openai.responses.constants import (
    ERROR_CODE_REFUSAL,
    EVENT_TYPE_RESPONSE_COMPLETED,
    EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
    EVENT_TYPE_RESPONSE_CONTENT_PART_DONE,
    EVENT_TYPE_RESPONSE_CREATED,
    EVENT_TYPE_RESPONSE_FAILED,
    EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA,
    EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE,
    EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DELTA,
    EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DONE,
    EVENT_TYPE_RESPONSE_INCOMPLETE,
    EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
    EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
    EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE,
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE,
    INCOMPLETE_REASON_MAX_OUTPUT_TOKENS,
    ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_MESSAGE,
    ITEM_TYPE_REASONING,
    OBJECT_RESPONSE,
    PART_TYPE_OUTPUT_TEXT,
    PART_TYPE_REASONING_TEXT,
    ROLE_ASSISTANT,
    STATUS_COMPLETED,
    STATUS_FAILED,
    STATUS_IN_PROGRESS,
    STATUS_INCOMPLETE,
)
from oxa.openai.responses.standard_fields import encode_usage
from oxa.ir.native import CodecError, RESUMPTION_LOSS_DETAIL
from oxa.ir.standard_fields import validate_block_standard_fields
from oxa.openai.responses.normalize import (
    encode_apply_patch_operation,
    loss,
)


@dataclass(slots=True)
class _StreamOutputItem:
    kind: str  # "message", "reasoning", or "function_call"
    id: str
    output_index: int
    summary: list[dict[str, Any]] = field(default_factory=list)
    content: list[dict[str, Any]] = field(default_factory=list)
    next_summary_index: int = 0
    next_content_index: int = 0
    phase: str = ""
    call_id: str = ""
    name: str = ""
    namespace: str = ""
    encrypted_content: str = ""
    web_search_item: dict[str, Any] | None = None
    compaction_item: dict[str, Any] | None = None


@dataclass(slots=True)
class _StreamEncodeBlock:
    index: int
    kind: str
    content_index: int
    tool_input: str = ""
    text_fragments: list[str] = field(default_factory=list)
    fragments: list[str] = field(default_factory=list)
    signature: str = ""
    reasoning_content: bool = False
    signature_seen: bool = False
    citation_loss_seen: bool = False
    # A text or tool_use part-level signature reports once per block; later
    # carriers in the same block are absorbed.
    part_signature_reported: bool = False
    part_signature_delta_seen: bool = False


_PART_SIGNATURE_DETAIL = (
    "Responses carries no signature on message content parts or function_call items"
)


def _stream_generated_item_id(prefix: str, ordinal: int) -> str:
    return f"{prefix}_abc{123 + 333 * ordinal:03}"


def _part_signature_loss(block: object, ordinal: int) -> Loss | None:
    """The loss for a signature carried by a text or tool_use start block."""
    signature = getattr(block, "signature", None)
    if not signature:
        return None
    return loss(
        f"events[{ordinal}].block", "signature", LOSS_UNMAPPED_FIELD, _PART_SIGNATURE_DETAIL
    )


def _terminal_stop_reason(stop_reason: str) -> None:
    """A terminal stop reason without a Responses equivalent is structural and
    must fail before any state changes (spec/11 §4, spec/20 §2.2)."""
    if stop_reason not in (
        STOP_END_TURN,
        STOP_TOOL_USE,
        STOP_MAX_TOKENS,
        STOP_REFUSAL,
        STOP_STOP_SEQUENCE,
    ):
        raise ValueError(
            f"responses: stop reason {stop_reason!r} has no Responses equivalent"
        )


def _terminal_usage(usage: Usage) -> dict[str, Any]:
    """Build and validate terminal usage before any state changes (spec/01
    §4.2, spec/20 §2.2). Invalid shapes fail as structural TypeErrors."""
    if not isinstance(usage, Usage):
        raise TypeError("responses: usage must be a Usage value")
    try:
        return encode_usage(usage)
    except CodecError as exc:
        raise TypeError(str(exc)) from exc


class StreamEncoder:
    """Incrementally converts an IR event stream into OpenAI Responses streaming events."""

    __slots__ = (
        "_table",
        "_id",
        "_model",
        "_started",
        "_delta",
        "_done",
        "_next_block_index",
        "_next_output_index",
        "_next_message_item",
        "_next_function_item",
        "_next_custom_item",
        "_next_apply_patch_call_item",
        "_next_apply_patch_result_item",
        "_next_reasoning_item",
        "_active_item",
        "_active_block",
        "_active_apply_patch_call",
        "_active_apply_patch_result",
        "_completed",
        "_event_ordinal",
        "_terminal_facts",
        "_citations",
    )

    def __init__(
        self,
        table: Table | None = None,
        *,
        terminal_facts: bool = False,
        citations: bool = False,
    ) -> None:
        self._table = table
        self._terminal_facts = terminal_facts
        self._citations = citations
        self._id = ""
        self._model = ""
        self._started = False
        self._delta = False
        self._done = False
        self._next_block_index = 0
        self._next_output_index = 0
        self._next_message_item = 0
        self._next_function_item = 0
        self._next_custom_item = 0
        self._next_apply_patch_call_item = 0
        self._next_apply_patch_result_item = 0
        self._next_reasoning_item = 0
        self._active_item: _StreamOutputItem | None = None
        self._active_block: _StreamEncodeBlock | None = None
        self._active_apply_patch_call: ApplyPatchToolUseBlock | None = None
        self._active_apply_patch_result: ApplyPatchToolResultBlock | None = None
        self._completed: list[dict[str, Any]] = []
        self._event_ordinal = 0

    def _with_part_signature(
        self,
        events: list[dict[str, Any]],
        losses: list[Loss],
        part_signature: Loss | None,
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        """Marks the active block as having reported its signature, if it has one."""
        if part_signature is None or self._active_block is None:
            return events, losses
        self._active_block.part_signature_reported = True
        return events, [*losses, part_signature]

    def apply(self, ev: Event) -> tuple[list[dict[str, Any]], list[Loss]]:
        """Pushes one IR event and returns the emitted wire events and losses."""
        if self._done or (self._delta and not isinstance(ev, MessageDone)):
            raise ValueError("responses: event applied after stream termination")

        ordinal = self._event_ordinal
        self._event_ordinal += 1

        if isinstance(ev, ContentBlockDelta) and isinstance(ev.delta, SignatureDelta):
            active = self._active_block
            if (
                active is not None
                and ev.index == active.index
                and active.kind in ("message", "function_call")
            ):
                if active.part_signature_delta_seen:
                    raise ValueError("responses: duplicate signature_delta")
                active.part_signature_delta_seen = True
                if active.part_signature_reported:
                    return [], []
                active.part_signature_reported = True
                return [], [
                    loss(
                        f"events[{ordinal}].delta",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        _PART_SIGNATURE_DETAIL,
                    )
                ]

        if isinstance(ev, MessageStart):
            if self._started:
                raise ValueError("responses: duplicate MessageStart")
            self._started = True
            self._id = ev.id
            self._model = self._table.map(ev.model) if self._table else ev.model
            return [
                {
                    "type": EVENT_TYPE_RESPONSE_CREATED,
                    "response": {
                        "id": self._id,
                        "object": OBJECT_RESPONSE,
                        "status": STATUS_IN_PROGRESS,
                        "model": self._model,
                        "output": [],
                    },
                }
            ], []

        if isinstance(ev, ContentBlockStart):
            if not self._started or self._active_block is not None or self._delta:
                raise ValueError("responses: ContentBlockStart out of grammar order")
            if ev.index != self._next_block_index:
                raise ValueError(
                    f"responses: ContentBlockStart index {ev.index}, want {self._next_block_index}"
                )
            validate_block_standard_fields(
                ev.block, f"events[{ordinal}].block"
            )
            self._next_block_index += 1
            part_signature = _part_signature_loss(ev.block, ordinal)
            if isinstance(ev.block, TextBlock):
                events, losses = self._start_text_block(
                    ev.index,
                    ev.block.text,
                    ordinal,
                    ev.block.citations,
                    ev.block.phase,
                )
                return self._with_part_signature(events, losses, part_signature)
            if isinstance(ev.block, RedactedThinkingBlock):
                self._active_block = _StreamEncodeBlock(index=ev.index, kind="redacted", content_index=0)
                return [], [
                    loss(
                        f"events[{ordinal}].block",
                        "type",
                        "unsupported-semantic",
                        "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                    )
                ]
            if isinstance(ev.block, ThinkingBlock):
                events, losses = self._start_thinking_block(ev.index, ev.block)
                return self._with_part_signature(events, losses, part_signature)
            if isinstance(ev.block, ApplyPatchToolUseBlock):
                return self._start_apply_patch_call_block(ev.index, ev.block)
            if isinstance(ev.block, ApplyPatchToolResultBlock):
                return self._start_apply_patch_result_block(ev.index, ev.block)
            if isinstance(ev.block, ToolUseBlock):
                events, losses = self._start_function_call_block(
                    ev.index, ev.block.id, ev.block.name, ev.block.input
                )
                return self._with_part_signature(events, losses, part_signature)
            if isinstance(ev.block, CustomToolUseBlock):
                return self._start_custom_tool_block(ev.index, ev.block.id, ev.block.name, ev.block.input)
            if isinstance(ev.block, WebSearchCallBlock):
                return self._start_web_search_block(ev.index, ev.block)
            if isinstance(ev.block, CompactionItemBlock):
                return self._start_compaction_block(ev.index, ev.block)
            if isinstance(ev.block, EncryptedContentBlock):
                return self._start_encrypted_content_block(ev.index, ev.block)
            raise ValueError("responses: ContentBlockStart carries unsupported block")

        if isinstance(ev, ContentBlockDelta):
            if self._active_block is None or ev.index != self._active_block.index:
                raise ValueError("responses: ContentBlockDelta out of grammar order")
            if self._active_block.part_signature_delta_seen:
                raise ValueError("responses: content delta after signature_delta")
            active_item = self._active_item
            assert active_item is not None

            if self._active_block.kind in ("apply_patch_call", "apply_patch_call_output"):
                raise ValueError("responses: apply patch item does not accept deltas")

            if self._active_block.kind in ("redacted", "encrypted_content", "web_search_call", "compaction"):
                raise ValueError("responses: block received unexpected delta")

            if self._active_block.kind == "message":
                if isinstance(ev.delta, CitationDelta):
                    if not self._active_block.citation_loss_seen:
                        self._active_block.citation_loss_seen = True
                        return [], [
                            loss(
                                f"events[{ordinal}].delta.citation",
                                "citations",
                                "unsupported-semantic",
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                            )
                        ]
                    return [], []
                if not isinstance(ev.delta, TextDelta):
                    raise ValueError("responses: TextBlock received non-text delta")
                self._active_block.text_fragments.append(ev.delta.text)
                return [
                    {
                        "type": EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA,
                        "item_id": active_item.id,
                        "output_index": active_item.output_index,
                        "content_index": self._active_block.content_index,
                        "delta": ev.delta.text,
                    }
                ], []

            if self._active_block.kind == "reasoning":
                if isinstance(ev.delta, ThinkingDelta):
                    self._active_block.text_fragments.append(ev.delta.text)
                    event_type = (
                        EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA
                        if self._active_block.reasoning_content
                        else EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA
                    )
                    return [
                        {
                            "type": event_type,
                            "item_id": active_item.id,
                            "output_index": active_item.output_index,
                            "content_index": self._active_block.content_index,
                            "delta": ev.delta.text,
                        }
                    ], []
                if isinstance(ev.delta, SignatureDelta):
                    if self._active_block.part_signature_delta_seen:
                        raise ValueError("responses: duplicate signature_delta")
                    self._active_block.part_signature_delta_seen = True
                    self._active_block.signature_seen = True
                    if self._active_block.part_signature_reported:
                        return [], []
                    self._active_block.part_signature_reported = True
                    return [], [
                        loss(
                            f"events[{ordinal}].delta",
                            "signature",
                            LOSS_UNMAPPED_FIELD,
                            "Responses carries no signature delta in streaming reasoning",
                        )
                    ]
                raise ValueError("responses: ThinkingBlock received non-thinking delta")

            if self._active_block.kind == "function_call":
                if not isinstance(ev.delta, InputJsonDelta):
                    raise ValueError("responses: ToolUseBlock received non-input-json delta")
                self._active_block.fragments.append(ev.delta.partial_json)
                return [{"type": EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA, "item_id": active_item.id, "output_index": active_item.output_index, "delta": ev.delta.partial_json}], []
            if self._active_block.kind == "custom_tool_call":
                if not isinstance(ev.delta, CustomToolInputDelta):
                    raise ValueError("responses: CustomToolUseBlock received non-custom-input delta")
                self._active_block.fragments.append(ev.delta.text)
                return [{"type": EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DELTA, "item_id": active_item.id, "output_index": active_item.output_index, "delta": ev.delta.text}], []

        if isinstance(ev, ContentBlockStop):
            if self._active_block is None or ev.index != self._active_block.index:
                raise ValueError("responses: ContentBlockStop out of grammar order")
            if self._active_block.kind in ("redacted", "encrypted_content"):
                self._active_block = None
                return [], []
            if self._active_block.kind == "web_search_call":
                return self._stop_web_search_block()
            if self._active_block.kind == "compaction":
                return self._stop_compaction_block()
            if self._active_block.kind == "message":
                return self._stop_text_block()
            if self._active_block.kind == "reasoning":
                return self._stop_thinking_block()
            if self._active_block.kind == "apply_patch_call":
                return self._stop_apply_patch_call_block()
            if self._active_block.kind == "apply_patch_call_output":
                return self._stop_apply_patch_result_block()
            if self._active_block.kind == "custom_tool_call":
                return self._stop_custom_tool_block()
            return self._stop_function_call_block()

        if isinstance(ev, MessageDelta):
            try:
                # Build and fully validate the terminal event before mutating
                # any state, so a rejected event — grammar order, usage shape,
                # counts, derived total, or stop reason — leaves no partial
                # output, rolls the loss ordinal back, and can be retried
                # (spec/20 §2.2).
                if (
                    not self._started
                    or self._active_block is not None
                    or self._delta
                ):
                    raise ValueError("responses: MessageDelta out of grammar order")
                citation_losses = self._citation_losses(ev)
                if self._terminal_facts and ev.terminal is not None:
                    out, losses = self._terminal_companion(ev)
                    return out, [*losses, *citation_losses]
                terminal, losses = self._terminal(ev)
                out = self._close_active_item_for_terminal()
                resp = terminal.get("response")
                if isinstance(resp, dict):
                    resp["output"] = list(self._completed)
                self._delta = True
                out.append(terminal)
                return out, [*losses, *citation_losses]
            except (TypeError, ValueError):
                self._event_ordinal -= 1
                raise

        if isinstance(ev, MessageDone):
            if not self._delta:
                raise ValueError("responses: MessageDone out of grammar order")
            self._done = True
            return [], []

        raise ValueError(f"responses: unknown event type {type(ev)}")

    def _start_text_block(
        self,
        index: int,
        text: str,
        ordinal: int = 0,
        citations: Any = None,
        phase: str | None = None,
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        phase = phase or ""
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind == "reasoning":
                out.append(self._close_reasoning_item())
            elif self._active_item.kind == "message":
                if self._active_item.phase != phase:
                    out.append(self._close_message_item())
            else:
                raise ValueError(
                    "responses: TextBlock cannot open before the active function_call item completes"
                )
        if self._active_item is None:
            item, added = self._open_message_item(phase)
            self._active_item = item
            out.append(added)

        active = self._active_item
        assert active is not None

        content_index = active.next_content_index
        active.next_content_index += 1
        part: dict[str, Any] = {
            "type": PART_TYPE_OUTPUT_TEXT,
            "text": text,
            "annotations": [],
        }
        active.content.append(dict(part))
        self._active_block = _StreamEncodeBlock(
            index=index,
            kind="message",
            content_index=content_index,
            text_fragments=[text] if text else [],
        )
        out.append(
            {
                "type": EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
                "item_id": active.id,
                "output_index": active.output_index,
                "content_index": content_index,
                "part": dict(part),
            }
        )
        losses: list[Loss] = []
        if citations:
            self._active_block.citation_loss_seen = True
            losses.append(
                loss(
                    f"events[{ordinal}].block.citations",
                    "citations",
                    "unsupported-semantic",
                    "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                )
            )
        return out, losses

    def _start_thinking_block(
        self,
        index: int,
        block: ThinkingBlock,
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind == "message":
                out.append(self._close_message_item())
            elif self._active_item.kind != "reasoning":
                raise ValueError(
                    "responses: ThinkingBlock cannot open before the active function_call item completes"
                )
        if self._active_item is None:
            item, added = self._open_reasoning_item()
            self._active_item = item
            out.append(added)

        active = self._active_item
        assert active is not None
        reasoning_content = block.kind == "reasoning_text"
        if reasoning_content:
            content_index = active.next_content_index
            active.next_content_index += 1
            part = {
                "type": PART_TYPE_REASONING_TEXT,
                "text": block.thinking,
            }
            active.content.append(dict(part))
            part_added = {
                "type": EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
                "item_id": active.id,
                "output_index": active.output_index,
                "content_index": content_index,
                "part": dict(part),
            }
        else:
            content_index = active.next_summary_index
            active.next_summary_index += 1
            part = {
                "type": PART_TYPE_OUTPUT_TEXT,
                "text": block.thinking,
                "annotations": [],
            }
            active.summary.append(dict(part))
            part_added = {
                "type": EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED,
                "item_id": active.id,
                "output_index": active.output_index,
                "content_index": content_index,
                "part": dict(part),
            }
        self._active_block = _StreamEncodeBlock(
            index=index,
            kind="reasoning",
            content_index=content_index,
            text_fragments=[block.thinking] if block.thinking else [],
            signature=block.signature or "",
            reasoning_content=reasoning_content,
        )
        out.append(part_added)
        return out, []

    def _start_function_call_block(
        self,
        index: int,
        tool_id: str,
        name: str,
        input_text: str,
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        if not tool_id or not name:
            raise ValueError("responses: ToolUseBlock requires nonempty ID and name")
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind in ("message", "reasoning"):
                out.append(
                    self._close_message_item()
                    if self._active_item.kind == "message"
                    else self._close_reasoning_item()
                )
            else:
                raise ValueError(
                    "responses: ToolUseBlock cannot open before the active function_call item completes"
                )

        item, added = self._open_function_call_item(tool_id, name)
        self._active_item = item
        self._active_block = _StreamEncodeBlock(
            index=index,
            kind="function_call",
            content_index=0,
            tool_input=input_text,
        )
        out.append(added)
        return out, []

    def _stop_text_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._active_item is None or self._active_item.kind != "message":
            raise ValueError("responses: text block without an active message item")
        assert self._active_block is not None
        block = self._active_block
        self._active_block = None

        content_idx = block.content_index
        text = "".join(block.text_fragments)
        part = {
            "type": PART_TYPE_OUTPUT_TEXT,
            "text": text,
            "annotations": [],
        }
        self._active_item.content[content_idx] = part
        item_id = self._active_item.id
        output_index = self._active_item.output_index

        return [
            {
                "type": EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE,
                "item_id": item_id,
                "output_index": output_index,
                "content_index": block.content_index,
                "text": text,
            },
            {
                "type": EVENT_TYPE_RESPONSE_CONTENT_PART_DONE,
                "item_id": item_id,
                "output_index": output_index,
                "content_index": block.content_index,
                "part": part,
            },
        ], []

    def _stop_thinking_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._active_item is None or self._active_item.kind != "reasoning":
            raise ValueError("responses: thinking block without an active reasoning item")
        assert self._active_block is not None
        block = self._active_block
        active = self._active_item
        text = "".join(block.text_fragments)
        if block.reasoning_content:
            active.content[block.content_index]["text"] = text
            part = dict(active.content[block.content_index])
            self._active_block = None
            return [
                {
                    "type": EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE,
                    "item_id": active.id,
                    "output_index": active.output_index,
                    "content_index": block.content_index,
                    "text": text,
                },
                {
                    "type": EVENT_TYPE_RESPONSE_CONTENT_PART_DONE,
                    "item_id": active.id,
                    "output_index": active.output_index,
                    "content_index": block.content_index,
                    "part": part,
                },
            ], []
        active.summary[block.content_index]["text"] = text
        part = dict(active.summary[block.content_index])
        losses: list[Loss] = []
        self._active_block = None
        return [
            {
                "type": EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE,
                "item_id": active.id,
                "output_index": active.output_index,
                "content_index": block.content_index,
                "part": part,
            }
        ], losses

    def _start_custom_tool_block(self, index: int, call_id: str, name: str, input_text: str) -> tuple[list[dict[str, Any]], list[Loss]]:
        if not call_id or not name:
            raise ValueError("responses: CustomToolUseBlock requires nonempty ID and name")
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind in ("message", "reasoning"):
                out.append(self._close_message_item() if self._active_item.kind == "message" else self._close_reasoning_item())
            else:
                raise ValueError("responses: custom_tool_call cannot open before the active tool item completes")
        item_id = f"ctc_{self._next_custom_item}"
        self._next_custom_item += 1
        output_index = self._next_output_index
        self._next_output_index += 1
        dot_idx = name.find(".")
        raw_name = name[dot_idx + 1:] if dot_idx > 0 else name
        namespace = name[:dot_idx] if dot_idx > 0 else ""
        item = _StreamOutputItem(kind="custom_tool_call", id=item_id, output_index=output_index, call_id=call_id, name=raw_name, namespace=namespace)
        self._active_item = item
        self._active_block = _StreamEncodeBlock(index=index, kind="custom_tool_call", content_index=0, tool_input=input_text)
        added_item: dict[str, Any] = {"id": item_id, "type": ITEM_TYPE_CUSTOM_TOOL_CALL, "call_id": call_id, "name": raw_name, "input": ""}
        if namespace:
            added_item["namespace"] = namespace
        out.append({"type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED, "output_index": output_index, "item": added_item})
        return out, []

    def _stop_custom_tool_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._active_item is None or self._active_item.kind != "custom_tool_call":
            raise ValueError("responses: custom tool block without an active custom_tool_call item")
        assert self._active_block is not None
        block = self._active_block
        self._active_block = None
        synthetic = not block.fragments
        fragments = block.fragments if block.fragments else [block.tool_input]
        if "".join(fragments) != block.tool_input:
            raise ValueError("responses: CustomToolUseBlock input does not equal concatenated custom-input deltas")
        out: list[dict[str, Any]] = []
        if synthetic:
            out.extend({"type": EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DELTA, "item_id": self._active_item.id, "output_index": self._active_item.output_index, "delta": part} for part in fragments)
        item: dict[str, Any] = {"id": self._active_item.id, "type": ITEM_TYPE_CUSTOM_TOOL_CALL, "call_id": self._active_item.call_id, "name": self._active_item.name, "input": block.tool_input}
        if self._active_item.namespace:
            item["namespace"] = self._active_item.namespace
        out.append({"type": EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DONE, "item_id": self._active_item.id, "output_index": self._active_item.output_index, "input": block.tool_input})
        out.append({"type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE, "output_index": self._active_item.output_index, "item": item})
        self._completed.append(item)
        self._active_item = None
        return out, []

    def _start_apply_patch_call_block(self, index: int, block: ApplyPatchToolUseBlock) -> tuple[list[dict[str, Any]], list[Loss]]:
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind in ("message", "reasoning"):
                out.append(self._close_message_item() if self._active_item.kind == "message" else self._close_reasoning_item())
            else:
                raise ValueError("responses: apply_patch_call cannot open before the active tool item completes")
        item_id = f"apc_{self._next_apply_patch_call_item}"
        self._next_apply_patch_call_item += 1
        output_index = self._next_output_index
        self._next_output_index += 1
        item = _StreamOutputItem(kind="apply_patch_call", id=item_id, output_index=output_index, call_id=block.id)
        self._active_item = item
        self._active_block = _StreamEncodeBlock(index=index, kind="apply_patch_call", content_index=0)
        self._active_apply_patch_call = block
        out.append({
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": {
                "id": item_id,
                "type": "apply_patch_call",
                "call_id": block.id,
                "status": "in_progress",
                "operation": encode_apply_patch_operation(block.operation),
            },
        })
        return out, []

    def _stop_apply_patch_call_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        block = self._active_apply_patch_call
        self._active_apply_patch_call = None
        self._active_block = None
        item = {
            "id": self._active_item.id,
            "type": "apply_patch_call",
            "call_id": block.id,
            "status": block.status,
            "operation": encode_apply_patch_operation(block.operation),
        }
        out = [{
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
            "output_index": self._active_item.output_index,
            "item": item,
        }]
        self._completed.append(item)
        self._active_item = None
        return out, []

    def _start_apply_patch_result_block(self, index: int, block: ApplyPatchToolResultBlock) -> tuple[list[dict[str, Any]], list[Loss]]:
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind in ("message", "reasoning"):
                out.append(self._close_message_item() if self._active_item.kind == "message" else self._close_reasoning_item())
            else:
                raise ValueError("responses: apply_patch_call_output cannot open before the active tool item completes")
        item_id = f"apco_{self._next_apply_patch_result_item}"
        self._next_apply_patch_result_item += 1
        output_index = self._next_output_index
        self._next_output_index += 1
        item = _StreamOutputItem(kind="apply_patch_call_output", id=item_id, output_index=output_index, call_id=block.tool_use_id)
        self._active_item = item
        self._active_block = _StreamEncodeBlock(index=index, kind="apply_patch_call_output", content_index=0)
        self._active_apply_patch_result = block
        added_item: dict[str, Any] = {
            "id": item_id,
            "type": "apply_patch_call_output",
            "call_id": block.tool_use_id,
            "status": block.status,
        }
        if block.output is not None:
            added_item["output"] = block.output
        out.append({
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": added_item,
        })
        return out, []

    def _stop_apply_patch_result_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        block = self._active_apply_patch_result
        self._active_apply_patch_result = None
        self._active_block = None
        item: dict[str, Any] = {
            "id": self._active_item.id,
            "type": "apply_patch_call_output",
            "call_id": block.tool_use_id,
            "status": block.status,
        }
        if block.output is not None:
            item["output"] = block.output
        out = [{
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
            "output_index": self._active_item.output_index,
            "item": item,
        }]
        self._completed.append(item)
        self._active_item = None
        return out, []

    def _stop_function_call_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._active_item is None or self._active_item.kind != "function_call":
            raise ValueError("responses: tool block without an active function_call item")
        assert self._active_block is not None
        block = self._active_block
        self._active_block = None

        out: list[dict[str, Any]] = []
        if not block.fragments:
            block.fragments.append(block.tool_input)
            out.append(
                {
                    "type": EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA,
                    "item_id": self._active_item.id,
                    "output_index": self._active_item.output_index,
                    "delta": block.tool_input,
                }
            )

        arguments = "".join(block.fragments)
        if arguments != block.tool_input:
            raise ValueError(
                "responses: ToolUseBlock input does not equal concatenated InputJSONDelta fragments"
            )

        completed: dict[str, Any] = {
            "id": self._active_item.id,
            "type": ITEM_TYPE_FUNCTION_CALL,
            "status": STATUS_COMPLETED,
            "call_id": self._active_item.call_id,
            "name": self._active_item.name,
            "arguments": arguments,
        }
        if self._active_item.namespace:
            completed["namespace"] = self._active_item.namespace
        out.append(
            {
                "type": EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE,
                "item_id": self._active_item.id,
                "output_index": self._active_item.output_index,
                "call_id": self._active_item.call_id,
                "name": self._active_item.name,
                "arguments": arguments,
            }
        )
        out.append(
            {
                "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
                "output_index": self._active_item.output_index,
                "item": completed,
            }
        )
        self._completed.append(completed)
        self._active_item = None
        return out, []

    def _open_message_item(
        self, phase: str = ""
    ) -> tuple[_StreamOutputItem, dict[str, Any]]:
        item_id = _stream_generated_item_id("msg", self._next_message_item)
        self._next_message_item += 1
        output_index = self._next_output_index
        self._next_output_index += 1
        item = _StreamOutputItem(
            kind="message",
            id=item_id,
            output_index=output_index,
            phase=phase,
        )
        wire_item: dict[str, Any] = {
            "id": item_id,
            "type": ITEM_TYPE_MESSAGE,
            "status": STATUS_IN_PROGRESS,
            "role": ROLE_ASSISTANT,
        }
        if phase:
            wire_item["phase"] = phase
        event = {
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": wire_item,
        }
        return item, event

    def _open_function_call_item(
        self, call_id: str, name: str
    ) -> tuple[_StreamOutputItem, dict[str, Any]]:
        item_id = _stream_generated_item_id("fc", self._next_function_item)
        self._next_function_item += 1
        output_index = self._next_output_index
        self._next_output_index += 1
        dot_idx = name.find(".")
        raw_name = name[dot_idx + 1:] if dot_idx > 0 else name
        namespace = name[:dot_idx] if dot_idx > 0 else ""
        item = _StreamOutputItem(
            kind="function_call",
            id=item_id,
            output_index=output_index,
            call_id=call_id,
            name=raw_name,
            namespace=namespace,
        )
        added_item: dict[str, Any] = {
            "id": item_id,
            "type": ITEM_TYPE_FUNCTION_CALL,
            "status": STATUS_IN_PROGRESS,
            "call_id": call_id,
            "name": raw_name,
        }
        if namespace:
            added_item["namespace"] = namespace
        event = {
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": added_item,
        }
        return item, event

    def _open_reasoning_item(self) -> tuple[_StreamOutputItem, dict[str, Any]]:
        item_id = _stream_generated_item_id("rs", self._next_reasoning_item)
        self._next_reasoning_item += 1
        output_index = self._next_output_index
        self._next_output_index += 1
        item = _StreamOutputItem(
            kind="reasoning",
            id=item_id,
            output_index=output_index,
        )
        event = {
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": {
                "id": item_id,
                "type": ITEM_TYPE_REASONING,
                "status": STATUS_IN_PROGRESS,
            },
        }
        return item, event

    def _close_reasoning_item(self) -> dict[str, Any]:
        item = self._active_item
        assert item is not None
        self._active_item = None
        completed: dict[str, Any] = {
            "id": item.id,
            "type": ITEM_TYPE_REASONING,
            "status": STATUS_COMPLETED,
        }
        if item.summary:
            completed["summary"] = item.summary
        if item.content:
            completed["content"] = item.content
        if item.encrypted_content:
            completed["encrypted_content"] = item.encrypted_content
        event = {
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
            "output_index": item.output_index,
            "item": completed,
        }
        self._completed.append(completed)
        return event

    def _close_message_item(self) -> dict[str, Any]:
        item = self._active_item
        assert item is not None
        self._active_item = None
        completed: dict[str, Any] = {
            "id": item.id,
            "type": ITEM_TYPE_MESSAGE,
            "status": STATUS_COMPLETED,
            "role": ROLE_ASSISTANT,
            "content": item.content,
        }
        if item.phase:
            completed["phase"] = item.phase
        event = {
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
            "output_index": item.output_index,
            "item": completed,
        }
        self._completed.append(completed)
        return event

    def _citation_losses(self, ev: MessageDelta) -> list[Loss]:
        losses: list[Loss] = []
        if self._citations and ev.citations:
            ordinal = self._event_ordinal - 1
            for k, citation in enumerate(ev.citations):
                validate_web_citation(citation)
                losses.append(
                    loss(
                        f"events[{ordinal}].delta.citations[{k}]",
                        "citations",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses streaming cannot attach citations after the text block closed",
                    )
                )
        if ev.resumption is not None:
            losses.append(
                loss(
                    "stop_details.resumption",
                    "resumption",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    RESUMPTION_LOSS_DETAIL,
                )
            )
        return losses

    def _terminal(self, delta: MessageDelta) -> tuple[dict[str, Any], list[Loss]]:
        _terminal_stop_reason(delta.stop_reason)
        _terminal_usage(delta.usage)
        usage = self._usage_wire(delta.usage)
        resp: dict[str, Any] = {
            "id": self._id,
            "object": OBJECT_RESPONSE,
            "model": self._model,
            "output": [],
            "usage": usage,
        }

        if delta.stop_reason in (STOP_END_TURN, STOP_TOOL_USE):
            resp["status"] = STATUS_COMPLETED
            return {"type": EVENT_TYPE_RESPONSE_COMPLETED, "response": resp}, []

        if delta.stop_reason == STOP_MAX_TOKENS:
            resp["status"] = STATUS_INCOMPLETE
            resp["incomplete_details"] = {"reason": INCOMPLETE_REASON_MAX_OUTPUT_TOKENS}
            return {"type": EVENT_TYPE_RESPONSE_INCOMPLETE, "response": resp}, []

        if delta.stop_reason == STOP_REFUSAL:
            resp["status"] = STATUS_FAILED
            resp["error"] = {"code": ERROR_CODE_REFUSAL, "message": ""}
            return {"type": EVENT_TYPE_RESPONSE_FAILED, "response": resp}, []

        if delta.stop_reason == STOP_STOP_SEQUENCE:
            resp["status"] = STATUS_COMPLETED
            return {
                "type": EVENT_TYPE_RESPONSE_COMPLETED,
                "response": resp,
            }, [
                loss(
                    "status",
                    "stop_sequence",
                    LOSS_UNMAPPED_VALUE,
                    "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
                )
            ]

        raise AssertionError("unreachable: stop reason validated")

    def _close_active_item_for_terminal(self) -> list[dict[str, Any]]:
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind == "message":
                out.append(self._close_message_item())
            elif self._active_item.kind == "reasoning":
                out.append(self._close_reasoning_item())
            else:
                raise ValueError(
                    "responses: MessageDelta with an uncompleted function_call item"
                )
        return out

    def _usage_wire(self, usage: Usage) -> dict[str, Any]:
        return encode_usage(usage)

    def _retained_call_count(self) -> int:
        return sum(
            1
            for item in self._completed
            if item.get("type")
            in (ITEM_TYPE_FUNCTION_CALL, ITEM_TYPE_CUSTOM_TOOL_CALL, "apply_patch_call")
        )

    def _failed_event(self, ev: MessageDelta) -> tuple[dict[str, Any], list[Loss]]:
        resp: dict[str, Any] = {
            "id": self._id,
            "object": OBJECT_RESPONSE,
            "status": STATUS_FAILED,
            "model": self._model,
            "output": [],
            "usage": self._usage_wire(ev.usage),
        }
        return {"type": EVENT_TYPE_RESPONSE_FAILED, "response": resp}, []

    def _incomplete_event(
        self, ev: MessageDelta, reason: str
    ) -> tuple[dict[str, Any], list[Loss]]:
        resp: dict[str, Any] = {
            "id": self._id,
            "object": OBJECT_RESPONSE,
            "status": STATUS_INCOMPLETE,
            "model": self._model,
            "output": [],
            "usage": self._usage_wire(ev.usage),
            "incomplete_details": {"reason": reason},
        }
        return {"type": EVENT_TYPE_RESPONSE_INCOMPLETE, "response": resp}, []

    def _terminal_companion(
        self, ev: MessageDelta
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        comp = ev.terminal
        assert comp is not None
        # Structural validation before any state mutation (spec/20 §2.2).
        validate_usage(ev.usage)
        validate_terminal(comp, ev.stop_reason)
        category = comp.category
        if category == "requires_action":
            if self._retained_call_count() == 0:
                raise ValueError(
                    "responses: requires_action terminal has no tool call block"
                )
            terminal, losses = self._terminal(ev)
        elif category in ("completed", "refusal"):
            terminal, losses = self._terminal(ev)
        elif category == "incomplete":
            if comp.native == INCOMPLETE_REASON_MAX_OUTPUT_TOKENS:
                terminal, losses = self._terminal(ev)
            elif comp.native == "content_filter":
                terminal, losses = self._incomplete_event(ev, "content_filter")
            else:
                self._delta = True
                return [], [terminal_not_encodable_loss(comp)]
        elif category == "failed":
            terminal, losses = self._failed_event(ev)
        else:  # cancelled / budget_exceeded
            self._delta = True
            return [], [terminal_not_encodable_loss(comp)]
        out = self._close_active_item_for_terminal()
        resp = terminal.get("response")
        if isinstance(resp, dict):
            resp["output"] = list(self._completed)
        self._delta = True
        out.append(terminal)
        return out, losses

    def _start_encrypted_content_block(
        self, index: int, block: EncryptedContentBlock
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        if not block.data:
            raise ValueError("responses: encrypted_content data is required")
        out: list[dict[str, Any]] = []
        if self._active_item is not None and self._active_item.kind == "message":
            out.append(self._close_message_item())
        if self._active_item is not None and self._active_item.kind != "reasoning":
            raise ValueError("responses: encrypted_content cannot open before active item completes")
        if self._active_item is not None and self._active_item.encrypted_content:
            out.append(self._close_reasoning_item())
        if self._active_item is None:
            item, added = self._open_reasoning_item()
            self._active_item = item
            out.append(added)
        self._active_item.encrypted_content = block.data
        self._active_block = _StreamEncodeBlock(index=index, kind="encrypted_content", content_index=0)
        return out, []

    def _start_compaction_block(
        self, index: int, block: CompactionItemBlock
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        if not block.encrypted_content:
            raise ValueError("responses: compaction item encrypted_content is required")
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind == "message":
                out.append(self._close_message_item())
            elif self._active_item.kind == "reasoning":
                out.append(self._close_reasoning_item())
            else:
                raise ValueError("responses: compaction cannot open before the active item completes")
        output_index = self._next_output_index
        self._next_output_index += 1
        ident = block.id or "cmp_abc123"
        item_dict: dict[str, Any] = {
            "type": "compaction",
            "id": ident,
            "encrypted_content": block.encrypted_content,
        }
        if block.created_by:
            item_dict["created_by"] = block.created_by
        self._active_item = _StreamOutputItem(
            kind="compaction",
            id=ident,
            output_index=output_index,
            compaction_item=item_dict,
        )
        self._active_block = _StreamEncodeBlock(index=index, kind="compaction", content_index=0)
        out.append({
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": item_dict,
        })
        return out, []

    def _stop_compaction_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._active_item is None or self._active_item.kind != "compaction":
            raise ValueError("responses: compaction stop without an active item")
        item = self._active_item
        wire_item = item.compaction_item
        assert wire_item is not None
        self._completed.append(wire_item)
        output_index = item.output_index
        self._active_item = None
        self._active_block = None
        return [{
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
            "output_index": output_index,
            "item": wire_item,
        }], []

    def _start_web_search_block(
        self, index: int, block: WebSearchCallBlock
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        from oxa.ir.web_search import inspect_web_search, validate_web_search_extra
        inspect_web_search(block.id, block.status, block.action)
        validate_web_search_extra(block.extra)
        out: list[dict[str, Any]] = []
        if self._active_item is not None:
            if self._active_item.kind == "message":
                out.append(self._close_message_item())
            elif self._active_item.kind == "reasoning":
                out.append(self._close_reasoning_item())
            else:
                raise ValueError("responses: web_search_call cannot open before active item completes")
        output_index = self._next_output_index
        self._next_output_index += 1
        item_dict = {
            "type": "web_search_call",
            "id": block.id,
            "status": block.status,
            "action": block.action,
            **block.extra,
        }
        item = _StreamOutputItem(
            kind="web_search_call",
            id=block.id,
            output_index=output_index,
            web_search_item=item_dict,
        )
        self._active_item = item
        self._active_block = _StreamEncodeBlock(index=index, kind="web_search_call", content_index=0)
        out.append({
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
            "output_index": output_index,
            "item": item_dict,
        })
        return out, []

    def _stop_web_search_block(self) -> tuple[list[dict[str, Any]], list[Loss]]:
        if self._active_item is None or self._active_item.kind != "web_search_call":
            raise ValueError("responses: web_search_call stop without active item")
        item = self._active_item
        wire_item = item.web_search_item
        assert wire_item is not None
        self._completed.append(wire_item)
        self._active_item = None
        self._active_block = None
        return [{
            "type": EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE,
            "output_index": item.output_index,
            "item": wire_item,
        }], []
