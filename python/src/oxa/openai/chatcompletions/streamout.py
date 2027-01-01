"""Chat Completions streaming encoder: converts IR events into chunks (IR → face)."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolInputDelta,
    CustomToolUseBlock,
    Event,
    InputJsonDelta,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    RedactedThinkingBlock,
    EncryptedContentBlock,
    ENCRYPTED_CONTENT_LOSS_DETAIL,
    COMPACTION_ITEM_LOSS_DETAIL,
    WEB_SEARCH_HISTORY_LOSS_DETAIL,
    WebSearchCallBlock,
    SignatureDelta,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    CitationDelta,
    ToolUseBlock,
    CompactionItemBlock,
    ServerToolUseBlock,
    WebSearchToolResultBlock,
    Terminal,
    terminal_not_encodable_loss,
    validate_terminal,
)
from oxa.ir.standard_fields import (
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.ir.native import RESUMPTION_LOSS_DETAIL
from oxa.modelmap import Table
from oxa.openai.chatcompletions.constants import (
    OBJECT_CHAT_COMPLETION_CHUNK,
    ROLE_ASSISTANT,
    TOOL_TYPE_FUNCTION,
)
from oxa.openai.chatcompletions.encode import encode_finish_reason
from oxa.openai.chatcompletions.normalize import loss
from oxa.openai.chatcompletions.usage_details import encode_prompt_tokens_details


@dataclass(slots=True)
class _StreamEncodeBlock:
    kind: str  # "text" or "tool"
    index: int
    tool_id: str = ""
    tool_name: str = ""
    tool_input: str = ""
    fragments: list[str] = field(default_factory=list)
    native_index: int = 0
    tool_started: bool = False
    tool_type: str = "function"
    citation_loss_seen: bool = False
    # A text or tool_use part-level signature reports once per block; later
    # carriers in the same block are absorbed.
    part_signature_reported: bool = False
    part_signature_delta_seen: bool = False
    signature: str | None = None
    signature_emitted: bool = False
    signature_loss_emitted: bool = False


_PART_SIGNATURE_DETAIL = (
    "Chat Completions carries no signature field on content parts or tool_calls"
)


class StreamEncoder:
    """Incrementally converts an IR event stream into Chat Completions chunks."""

    __slots__ = (
        "_table",
        "_id",
        "_model",
        "_started",
        "_active",
        "_next_ir_index",
        "_next_native_tool",
        "_tool_seen",
        "_ordering_degrade",
        "_pending_tools",
        "_finished",
        "_done",
        "_event_ordinal",
        "_gemini_compat_output",
        "_terminal_facts",
        "_call_blocks_seen",
    )

    def __init__(
        self,
        table: Table | None = None,
        gemini_compat_output: bool = False,
        *,
        terminal_facts: bool = False,
    ) -> None:
        self._table = table
        self._gemini_compat_output = gemini_compat_output
        self._terminal_facts = terminal_facts
        self._call_blocks_seen = False
        self._id = ""
        self._model = ""
        self._started = False
        self._active: _StreamEncodeBlock | None = None
        self._next_ir_index = 0
        self._next_native_tool = 0
        self._tool_seen = False
        self._ordering_degrade = False
        self._pending_tools: list[dict[str, Any]] = []
        self._finished = False
        self._done = False
        self._event_ordinal = 0

    def apply(self, ev: Event) -> tuple[list[dict[str, Any]], list[Loss]]:
        """Pushes one IR event and returns the chunks and losses it produces."""
        if self._done or (self._finished and not isinstance(ev, MessageDone)):
            raise ValueError("chatcompletions: event applied after stream termination")

        ordinal = self._event_ordinal
        self._event_ordinal += 1

        # A part-level signature on a text or tool_use block reports once per
        # block: the first carrier (start block, else first signature_delta)
        # reports and later carriers in the same block are absorbed.
        if isinstance(ev, ContentBlockDelta) and isinstance(ev.delta, SignatureDelta):
            active = self._active
            if (
                active is not None
                and ev.index == active.index
                and (
                    active.kind in ("text", "thinking")
                    or (active.kind == "tool" and active.tool_type != "custom")
                )
            ):
                if active.part_signature_delta_seen:
                    raise ValueError("chatcompletions: duplicate signature_delta")
                active.part_signature_delta_seen = True
                if active.kind == "tool":
                    return self._queue_tool_signature(
                        active, ev.delta.signature, ordinal
                    )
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
                raise ValueError("chatcompletions: duplicate MessageStart")
            self._started = True
            self._id = ev.id
            self._model = self._table.map(ev.model) if self._table else ev.model
            chunk = self._chunk({"role": ROLE_ASSISTANT})
            return [chunk], []

        if isinstance(ev, ContentBlockStart):
            if not self._started or self._active is not None:
                raise ValueError("chatcompletions: ContentBlockStart out of grammar order")
            if ev.index != self._next_ir_index:
                raise ValueError(
                    f"chatcompletions: ContentBlockStart index {ev.index}, want {self._next_ir_index}"
                )
            validate_block_standard_fields(ev.block, f"events[{ordinal}].block")
            self._next_ir_index += 1
            if isinstance(ev.block, (ToolUseBlock, CustomToolUseBlock, ApplyPatchToolUseBlock)):
                self._call_blocks_seen = True

            if isinstance(ev.block, TextBlock):
                if self._tool_seen:
                    self._ordering_degrade = True
                self._active = _StreamEncodeBlock(
                    kind="text",
                    index=ev.index,
                )
                losses: list[Loss] = []
                if ev.block.signature:
                    self._active.part_signature_reported = True
                    losses.append(
                        loss(
                            f"events[{ordinal}].block",
                            "signature",
                            LOSS_UNMAPPED_FIELD,
                            _PART_SIGNATURE_DETAIL,
                        )
                    )
                losses.extend(
                    phase_omissions(
                        f"events[{ordinal}].block.phase", ev.block.phase
                    )
                )
                if ev.block.citations:
                    self._active.citation_loss_seen = True
                    losses.append(
                        loss(
                            f"events[{ordinal}].block.citations",
                            "citations",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        )
                    )
                if ev.block.text != "":
                    return [self._chunk({"content": ev.block.text})], losses
                return [], losses
            if isinstance(ev.block, WebSearchCallBlock):
                self._active = _StreamEncodeBlock(kind="redacted", index=ev.index)
                return [], [loss(f"events[{ordinal}].block", "type", LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Chat Completions equivalent")]
            if isinstance(ev.block, EncryptedContentBlock):
                self._active = _StreamEncodeBlock(kind="redacted", index=ev.index)
                return [], [
                    loss(
                        f"events[{ordinal}].block",
                        "type",
                        "unsupported-semantic",
                        ENCRYPTED_CONTENT_LOSS_DETAIL,
                    )
                ]
            if isinstance(ev.block, RedactedThinkingBlock):
                self._active = _StreamEncodeBlock(kind="redacted", index=ev.index)
                return [], [
                    loss(
                        f"events[{ordinal}].block",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                    )
                ]
            if isinstance(ev.block, (CompactionItemBlock, ServerToolUseBlock, WebSearchToolResultBlock)):
                self._active = _StreamEncodeBlock(kind="redacted", index=ev.index)
                detail = (
                    COMPACTION_ITEM_LOSS_DETAIL
                    if isinstance(ev.block, CompactionItemBlock)
                    else WEB_SEARCH_HISTORY_LOSS_DETAIL
                )
                return [], [loss(f"events[{ordinal}].block", "type", LOSS_UNSUPPORTED_SEMANTIC, detail)]
            if isinstance(ev.block, ThinkingBlock):
                self._active = _StreamEncodeBlock(kind="thinking", index=ev.index)
                start_losses: list[Loss] = []
                if ev.block.signature:
                    self._active.part_signature_reported = True
                    start_losses.append(
                        loss(
                            f"events[{ordinal}].block",
                            "signature",
                            LOSS_UNMAPPED_FIELD,
                            _PART_SIGNATURE_DETAIL,
                        )
                    )
                start_losses.extend(
                    thinking_kind_omissions(
                        f"events[{ordinal}].block.kind", ev.block.kind
                    )
                )
                if ev.block.thinking != "":
                    return [
                        self._chunk({"reasoning_content": ev.block.thinking})
                    ], start_losses
                return [], start_losses
            if isinstance(ev.block, CustomToolUseBlock):
                if not ev.block.id or not ev.block.name:
                    raise ValueError("chatcompletions: CustomToolUseBlock requires nonempty ID and name")
                native_idx = self._next_native_tool
                self._next_native_tool += 1
                self._tool_seen = True
                self._active = _StreamEncodeBlock(
                    kind="tool",
                    index=ev.index,
                    tool_id=ev.block.id,
                    tool_name=ev.block.name,
                    tool_input=ev.block.input,
                    native_index=native_idx,
                    tool_type="custom",
                )
                return [], []
            if isinstance(ev.block, (ApplyPatchToolUseBlock, ApplyPatchToolResultBlock)):
                self._active = _StreamEncodeBlock(kind="apply_patch", index=ev.index)
                return [], []
            if isinstance(ev.block, ToolUseBlock):
                if not ev.block.id or not ev.block.name:
                    raise ValueError("chatcompletions: ToolUseBlock requires nonempty ID and name")
                native_idx = self._next_native_tool
                self._next_native_tool += 1
                self._tool_seen = True
                self._active = _StreamEncodeBlock(
                    kind="tool",
                    index=ev.index,
                    tool_id=ev.block.id,
                    tool_name=ev.block.name,
                    tool_input=ev.block.input,
                    native_index=native_idx,
                    tool_type="function",
                    signature=(ev.block.signature or None),
                )
                if self._active.signature and not self._gemini_compat_output:
                    self._active.signature_loss_emitted = True
                    return [], [
                        loss(
                            f"events[{ordinal}].block",
                            "signature",
                            LOSS_UNMAPPED_FIELD,
                            "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)",
                        )
                    ]
                return [], []
            raise ValueError("chatcompletions: ContentBlockStart carries unsupported block")

        if isinstance(ev, ContentBlockDelta):
            if self._active is None or ev.index != self._active.index:
                raise ValueError("chatcompletions: ContentBlockDelta out of grammar order")
            if self._active.part_signature_delta_seen:
                raise ValueError("chatcompletions: content delta after signature_delta")

            if self._active.kind == "redacted":
                raise ValueError("chatcompletions: RedactedThinkingBlock received unexpected delta")
            if self._active.kind == "text":
                if isinstance(ev.delta, CitationDelta):
                    if not self._active.citation_loss_seen:
                        self._active.citation_loss_seen = True
                        return [], [
                            loss(
                                f"events[{ordinal}].delta.citation",
                                "citations",
                                LOSS_UNSUPPORTED_SEMANTIC,
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                            )
                        ]
                    return [], []
                if not isinstance(ev.delta, TextDelta):
                    raise ValueError("chatcompletions: TextBlock received non-text delta")
                chunk = self._chunk({"content": ev.delta.text})
                return [chunk], []
            if self._active.kind == "thinking":
                if isinstance(ev.delta, ThinkingDelta):
                    return [self._chunk({"reasoning_content": ev.delta.text})], []
                raise ValueError("chatcompletions: ThinkingBlock received non-thinking delta")
            if self._active.kind == "apply_patch":
                raise ValueError("chatcompletions: apply patch block does not accept deltas")
            if self._active.kind == "tool":
                if self._active.tool_type == "custom":
                    if not isinstance(ev.delta, CustomToolInputDelta):
                        raise ValueError("chatcompletions: CustomToolUseBlock received non-custom-input delta")
                    self._active.fragments.append(ev.delta.text)
                    chunk = self._make_custom_tool_argument_chunk(self._active, ev.delta.text)
                    self._pending_tools.append(chunk)
                    return [], []
                if not isinstance(ev.delta, InputJsonDelta):
                    raise ValueError("chatcompletions: ToolUseBlock received non-input-json delta")
                self._active.fragments.append(ev.delta.partial_json)
                chunk = self._make_tool_argument_chunk(self._active, ev.delta.partial_json)
                self._pending_tools.append(chunk)
                return [], []

        if isinstance(ev, ContentBlockStop):
            if self._active is None or ev.index != self._active.index:
                raise ValueError("chatcompletions: ContentBlockStop out of grammar order")

            active = self._active
            self._active = None

            if active.kind == "redacted":
                return [], []
            if active.kind == "apply_patch":
                return [], [loss(f"events[{ev.index}].block", "type", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool calls have no Chat Completions streaming mapping")]
            if active.kind == "tool":
                if not active.fragments:
                    # Synthesize full argument delta
                    full = active.tool_input
                    active.fragments.append(full)
                    if active.tool_type == "custom":
                        chunk = self._make_custom_tool_argument_chunk(active, full)
                    else:
                        chunk = self._make_tool_argument_chunk(active, full)
                    self._pending_tools.append(chunk)

                if "".join(active.fragments) != active.tool_input:
                    raise ValueError(
                        "chatcompletions: ToolUseBlock input does not equal concatenated fragments"
                    )
            return [], []

        if isinstance(ev, MessageDelta):
            if not self._started or self._active is not None:
                raise ValueError("chatcompletions: MessageDelta out of grammar order")
            if self._terminal_facts and ev.terminal is not None:
                try:
                    gated = self._terminal_gate(ev)
                except ValueError:
                    self._event_ordinal -= 1
                    raise
                if gated is not None:
                    return gated

            stop_reason = ev.stop_reason
            losses: list[Loss] = []
            if stop_reason == "tool_use" and not self._tool_seen:
                stop_reason = STOP_END_TURN
                losses.append(loss("stop_reason", "stop_reason", LOSS_DEGRADED, "tool_use was degraded because no native function call was retained"))
            finish, finish_loss = encode_finish_reason(stop_reason)
            if finish_loss is not None:
                losses.append(finish_loss)
            if ev.resumption is not None:
                losses.append(
                    loss(
                        "stop_details.resumption",
                        "resumption",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        RESUMPTION_LOSS_DETAIL,
                    )
                )

            validate_usage(ev.usage)
            usage: dict[str, Any] = {
                "prompt_tokens": ev.usage.input_tokens,
                "completion_tokens": ev.usage.output_tokens,
                "total_tokens": ev.usage.input_tokens + ev.usage.output_tokens,
            }
            prompt_details, detail_losses = encode_prompt_tokens_details(ev.usage)
            if prompt_details is not None:
                usage["prompt_tokens_details"] = prompt_details
            losses.extend(detail_losses)
            if ev.usage.output_tokens_details is not None:
                usage["completion_tokens_details"] = {
                    "reasoning_tokens": ev.usage.output_tokens_details.reasoning_tokens
                }

            if self._ordering_degrade:
                losses.append(
                    loss(
                        "events",
                        "ordering",
                        LOSS_DEGRADED,
                        "N-S-10: the text block after a tool block is normalized ahead of the tool calls; IR source order is not preserved",
                    )
                )

            self._finished = True
            chunks = list(self._pending_tools)
            self._pending_tools.clear()

            chunks.append(
                {
                    "id": self._id,
                    "object": OBJECT_CHAT_COMPLETION_CHUNK,
                    "created": 0,
                    "model": self._model,
                    "choices": [
                        {
                            "index": 0,
                            "delta": {},
                            "finish_reason": finish,
                        }
                    ],
                    "usage": usage,
                }
            )
            return chunks, losses

        if isinstance(ev, MessageDone):
            if not self._finished:
                raise ValueError("chatcompletions: MessageDone out of grammar order")
            self._done = True
            return [], []

        raise ValueError(f"chatcompletions: unknown event type {type(ev)}")

    def _chunk(self, delta: dict[str, Any]) -> dict[str, Any]:
        return {
            "id": self._id,
            "object": OBJECT_CHAT_COMPLETION_CHUNK,
            "created": 0,
            "model": self._model,
            "choices": [
                {
                    "index": 0,
                    "delta": delta,
                    "finish_reason": None,
                }
            ],
        }

    def _make_tool_argument_chunk(self, block: _StreamEncodeBlock, fragment: str) -> dict[str, Any]:
        call_delta: dict[str, Any] = {
            "index": block.native_index,
        }
        func: dict[str, Any] = {"arguments": fragment}

        if not block.tool_started:
            call_delta["id"] = block.tool_id
            call_delta["type"] = TOOL_TYPE_FUNCTION
            func["name"] = block.tool_name
            if (
                block.signature
                and not block.signature_emitted
                and not block.signature_loss_emitted
            ):
                block.signature_emitted = self._gemini_compat_output
                block.signature_loss_emitted = not self._gemini_compat_output
                if block.signature_emitted:
                    call_delta["extra_content"] = {
                        "google": {"thought_signature": block.signature}
                    }

        call_delta["function"] = func
        block.tool_started = True

        return {
            "id": self._id,
            "object": OBJECT_CHAT_COMPLETION_CHUNK,
            "created": 0,
            "model": self._model,
            "choices": [
                {
                    "index": 0,
                    "delta": {
                        "tool_calls": [call_delta],
                    },
                    "finish_reason": None,
                }
            ],
        }

    def _queue_tool_signature(
        self, block: _StreamEncodeBlock, signature: str, ordinal: int
    ) -> tuple[list[dict[str, Any]], list[Loss]]:
        """Carries a tool-block signature that arrives as a signature_delta.

        A block-start signature is authoritative, so the delta is absorbed when
        the block already carries one; the rendered signature never depends on
        how the arguments were chunked. Default output omits the signature with
        one unmapped-field loss; gemini-compat output renders extra_content.
        """
        if not signature or block.signature or block.signature_emitted:
            return [], []
        if not self._gemini_compat_output:
            if not block.signature_loss_emitted:
                block.signature_loss_emitted = True
                return [], [
                    loss(
                        f"events[{ordinal}].delta",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)",
                    )
                ]
            return [], []
        if not block.tool_started:
            # No declaration emitted yet: attach to the first synthesized delta.
            block.signature = signature
            return [], []
        block.signature_emitted = True
        call_delta: dict[str, Any] = {
            "index": block.native_index,
            "extra_content": {"google": {"thought_signature": signature}},
        }
        self._pending_tools.append({
            "id": self._id,
            "object": OBJECT_CHAT_COMPLETION_CHUNK,
            "created": 0,
            "model": self._model,
            "choices": [
                {
                    "index": 0,
                    "delta": {"tool_calls": [call_delta]},
                    "finish_reason": None,
                }
            ],
        })
        return [], []

    def _make_custom_tool_argument_chunk(self, block: _StreamEncodeBlock, input_delta: str) -> dict[str, Any]:
        call_delta: dict[str, Any] = {
            "index": block.native_index,
        }
        custom: dict[str, Any] = {"input": input_delta}

        if not block.tool_started:
            call_delta["id"] = block.tool_id
            call_delta["type"] = "custom"
            custom["name"] = block.tool_name

        call_delta["custom"] = custom
        block.tool_started = True

        return {
            "id": self._id,
            "object": OBJECT_CHAT_COMPLETION_CHUNK,
            "created": 0,
            "model": self._model,
            "choices": [
                {
                    "index": 0,
                    "delta": {
                        "tool_calls": [call_delta],
                    },
                    "finish_reason": None,
                }
            ],
        }

    def _terminal_gate(
        self, ev: MessageDelta
    ) -> tuple[list[dict[str, Any]], list[Loss]] | None:
        comp = ev.terminal
        assert comp is not None
        # Structural validation before any state mutation (spec/20 §2.2).
        validate_usage(ev.usage)
        validate_terminal(comp, ev.stop_reason)
        category = comp.category
        if category in ("completed", "refusal"):
            return None
        if category == "requires_action":
            if not self._call_blocks_seen:
                raise ValueError(
                    "chatcompletions: requires_action terminal has no tool call block"
                )
            if not self._tool_seen:
                self._finished = True
                return [], [terminal_not_encodable_loss(comp)]
            return None
        self._finished = True
        return [], [terminal_not_encodable_loss(comp)]
