"""Anthropic Messages streaming encoder: converts IR events into wire stream events (IR → face)."""

from __future__ import annotations

import json
from typing import Any

from oxa.anthropic.messages.constants import (
    BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING,
    BLOCK_TYPE_REDACTED_THINKING,
    BLOCK_TYPE_TOOL_USE,
    DELTA_TYPE_INPUT_JSON_DELTA,
    DELTA_TYPE_SIGNATURE_DELTA,
    DELTA_TYPE_TEXT_DELTA,
    DELTA_TYPE_THINKING_DELTA,
    DELTA_TYPE_CITATIONS,
    EVENT_TYPE_CONTENT_BLOCK_DELTA,
    EVENT_TYPE_CONTENT_BLOCK_START,
    EVENT_TYPE_CONTENT_BLOCK_STOP,
    EVENT_TYPE_MESSAGE_DELTA,
    EVENT_TYPE_MESSAGE_START,
    EVENT_TYPE_MESSAGE_STOP,
    ROLE_ASSISTANT,
    TYPE_MESSAGE,
)
from oxa.anthropic.messages.encode import encode_stop_reason
from oxa.anthropic.messages.normalize import loss
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_TOOL_USE,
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
    SignatureDelta,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    RedactedThinkingBlock,
    EncryptedContentBlock,
    ENCRYPTED_CONTENT_LOSS_DETAIL,
    COMPACTION_ITEM_LOSS_DETAIL,
    WEB_SEARCH_HISTORY_LOSS_DETAIL,
    WebSearchCallBlock,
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
    cache_write_usage_omissions,
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.modelmap import Table


class StreamEncoder:
    """Incrementally converts an IR event stream into Anthropic Messages wire events."""

    __slots__ = (
        "_table",
        "_id",
        "_model",
        "_started",
        "_open_index",
        "_open_tool",
        "_open_custom",
        "_open_apply_patch",
        "_open_redacted",
        "_open_omitted",
        "_custom_input",
        "_custom_parts",
        "_tool_seen",
        "_native_index",
        "_next_native_index",
        "_open_thinking",
        "_thinking_input",
        "_thinking_signature",
        "_thinking_parts",
        "_signature_seen",
        "_tool_input",
        "_tool_parts",
        "_citation_loss_seen",
        "_delta_seen",
        "_done",
        # A text or tool_use part-level signature reports once per block; the
        # ordinal is the event's index in the IR stream.
        "_event_ordinal",
        "_part_signature_reported",
        "_part_signature_delta_seen",
        "_terminal_facts",
        "_call_blocks_seen",
        "_refused",
    )

    _PART_SIGNATURE_DETAIL = "Anthropic carries no signature field on text or tool_use blocks"

    def __init__(self, table: Table | None = None, *, terminal_facts: bool = False) -> None:
        self._table = table
        self._terminal_facts = terminal_facts
        self._refused = False
        self._call_blocks_seen = False
        self._id = ""
        self._model = ""
        self._started = False
        self._open_index = -1
        self._open_tool = False
        self._open_custom = False
        self._open_apply_patch = False
        self._open_redacted = False
        self._open_omitted = False
        self._custom_input = ""
        self._custom_parts: list[str] = []
        self._tool_seen = False
        self._native_index = -1
        self._next_native_index = 0
        self._open_thinking = False
        self._thinking_input = ""
        self._thinking_signature: str | None = None
        self._thinking_parts: list[str] = []
        self._signature_seen = False
        self._tool_input = ""
        self._tool_parts: list[str] = []
        self._citation_loss_seen = False
        self._delta_seen = False
        self._done = False
        self._event_ordinal = 0
        self._part_signature_reported = False
        self._part_signature_delta_seen = False

    def _part_signature_loss(self, carrier: str, ordinal: int) -> Loss:
        return loss(
            f"events[{ordinal}].{carrier}",
            "signature",
            LOSS_UNMAPPED_FIELD,
            self._PART_SIGNATURE_DETAIL,
        )

    def apply(self, ev: Event) -> tuple[list[dict[str, Any]], list[Loss]]:
        """Pushes one IR event and returns the emitted wire events and losses."""
        if self._done:
            raise ValueError("anthropic: event applied after message_done")

        ordinal = self._event_ordinal
        self._event_ordinal += 1

        # A signature_delta on an open text or tool_use block reports once and
        # emits nothing; later carriers in the same block are absorbed.
        if (
            isinstance(ev, ContentBlockDelta)
            and isinstance(ev.delta, SignatureDelta)
            and self._open_index >= 0
            and ev.index == self._open_index
            and not self._open_thinking
            and not self._open_custom
            and not self._open_redacted
            and not self._open_omitted
            and not self._open_apply_patch
        ):
            if self._part_signature_delta_seen:
                raise ValueError("anthropic: duplicate signature_delta")
            self._part_signature_delta_seen = True
            if self._part_signature_reported:
                return [], []
            self._part_signature_reported = True
            return [], [self._part_signature_loss("delta", ordinal)]

        if isinstance(ev, MessageStart):
            if self._started:
                raise ValueError("anthropic: duplicate MessageStart")
            self._started = True
            self._id = ev.id
            self._model = self._table.map(ev.model) if self._table else ev.model
            return [
                {
                    "type": EVENT_TYPE_MESSAGE_START,
                    "message": {
                        "id": self._id,
                        "type": TYPE_MESSAGE,
                        "role": ROLE_ASSISTANT,
                        "model": self._model,
                        "content": [],
                        "stop_reason": None,
                        "usage": {"input_tokens": 0, "output_tokens": 0},
                    },
                }
            ], []

        if isinstance(ev, ContentBlockStart):
            if not self._started or self._open_index >= 0:
                raise ValueError("anthropic: ContentBlockStart out of grammar order")
            validate_block_standard_fields(ev.block, f"events[{ordinal}].block")
            if isinstance(ev.block, (ToolUseBlock, CustomToolUseBlock, ApplyPatchToolUseBlock)):
                self._call_blocks_seen = True

            if isinstance(ev.block, TextBlock):
                self._open_index = ev.index
                self._native_index = self._next_native_index
                self._next_native_index += 1
                self._open_tool = False
                self._citation_loss_seen = False
                content_block = {"type": BLOCK_TYPE_TEXT}
                if ev.block.text:
                    content_block["text"] = ev.block.text
                self._part_signature_delta_seen = False
                self._part_signature_reported = bool(ev.block.signature)
                losses = []
                if ev.block.signature:
                    losses.append(self._part_signature_loss("block", ordinal))
                losses.extend(
                    phase_omissions(
                        f"events[{ordinal}].block.phase", ev.block.phase
                    )
                )
                if ev.block.citations:
                    has_openai = any(c.source == "openai" for c in ev.block.citations)
                    if has_openai:
                        self._citation_loss_seen = True
                        losses.append(
                            loss(
                                f"content[{ev.index}].citations",
                                "citations",
                                LOSS_UNSUPPORTED_SEMANTIC,
                                "openai text annotations; the target face cannot preserve source locations and replay metadata",
                            )
                        )
                    valid_anthropic = [c for c in ev.block.citations if c.source == "anthropic"]
                    if valid_anthropic:
                        content_block["citations"] = [json.loads(c.value) for c in valid_anthropic]
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_START,
                        "index": self._native_index,
                        "content_block": content_block,
                    }
                ], losses

            if isinstance(ev.block, ThinkingBlock):
                self._open_index = ev.index
                self._native_index = self._next_native_index
                self._next_native_index += 1
                self._open_tool = False
                self._open_thinking = True
                self._thinking_signature = ev.block.signature
                self._thinking_input = ""
                self._thinking_parts.clear()
                self._signature_seen = False
                events: list[dict[str, Any]] = [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_START,
                        "index": self._native_index,
                        "content_block": {"type": BLOCK_TYPE_THINKING},
                    }
                ]
                kind_losses = thinking_kind_omissions(
                    f"events[{ordinal}].block.kind", ev.block.kind
                )
                if ev.block.thinking != "":
                    events.append(
                        {
                            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                            "index": self._native_index,
                            "delta": {
                                "type": DELTA_TYPE_THINKING_DELTA,
                                "thinking": ev.block.thinking,
                            },
                        }
                    )
                    self._thinking_input = ""
                return events, kind_losses

            if isinstance(ev.block, EncryptedContentBlock):
                self._open_index = ev.index
                self._native_index = -1
                self._open_apply_patch = True
                return [], [
                    loss(
                        f"events[{ev.index}].block",
                        "type",
                        "unsupported-semantic",
                        ENCRYPTED_CONTENT_LOSS_DETAIL,
                    )
                ]
            if isinstance(ev.block, RedactedThinkingBlock):
                self._open_index = ev.index
                self._native_index = self._next_native_index
                self._next_native_index += 1
                self._open_redacted = True
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_START,
                        "index": self._native_index,
                        "content_block": {
                            "type": BLOCK_TYPE_REDACTED_THINKING,
                            "data": ev.block.data,
                        },
                    }
                ], []

            if isinstance(ev.block, CustomToolUseBlock):
                if not ev.block.id or not ev.block.name:
                    raise ValueError("anthropic: CustomToolUseBlock requires nonempty ID and name")
                self._open_index = ev.index
                self._native_index = self._next_native_index
                self._next_native_index += 1
                self._open_custom = True
                self._tool_seen = True
                self._custom_input = ev.block.input
                self._custom_parts.clear()
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_START,
                        "index": self._native_index,
                        "content_block": {
                            "type": BLOCK_TYPE_TOOL_USE,
                            "id": ev.block.id,
                            "name": ev.block.name,
                            "input": {},
                        },
                    }
                ], []

            if isinstance(ev.block, WebSearchCallBlock):
                self._open_index = ev.index
                self._native_index = -1
                self._open_apply_patch = True
                return [], [loss(f"events[{ev.index}].block", "type", "unsupported-semantic", "Responses web_search_call has no Anthropic equivalent")]
            if isinstance(ev.block, (CompactionItemBlock, ServerToolUseBlock, WebSearchToolResultBlock)):
                detail = (
                    COMPACTION_ITEM_LOSS_DETAIL
                    if isinstance(ev.block, CompactionItemBlock)
                    else WEB_SEARCH_HISTORY_LOSS_DETAIL
                )
                self._open_index = ev.index
                self._native_index = -1
                self._open_omitted = True
                return [], [loss(f"events[{ev.index}].block", "type", LOSS_UNSUPPORTED_SEMANTIC, detail)]
            if isinstance(ev.block, (ApplyPatchToolUseBlock, ApplyPatchToolResultBlock)):
                self._open_index = ev.index
                self._native_index = -1
                self._open_apply_patch = True
                return [], []

            if isinstance(ev.block, ToolUseBlock):
                if not ev.block.id or not ev.block.name:
                    raise ValueError("anthropic: ToolUseBlock requires nonempty ID and name")
                try:
                    parsed_input = json.loads(ev.block.input)
                except (TypeError, ValueError) as exc:
                    raise ValueError(
                        "anthropic: ToolUseBlock input must be a JSON object"
                    ) from exc
                if not isinstance(parsed_input, dict):
                    raise ValueError(
                        "anthropic: ToolUseBlock input must be a JSON object"
                    )
                self._open_index = ev.index
                self._native_index = self._next_native_index
                self._next_native_index += 1
                self._open_tool = True
                self._tool_seen = True
                self._tool_input = ev.block.input
                self._tool_parts.clear()
                self._part_signature_delta_seen = False
                self._part_signature_reported = bool(ev.block.signature)
                losses = [self._part_signature_loss("block", ordinal)] if ev.block.signature else []
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_START,
                        "index": self._native_index,
                        "content_block": {
                            "type": BLOCK_TYPE_TOOL_USE,
                            "id": ev.block.id,
                            "name": ev.block.name,
                            "input": {},
                        },
                    }
                ], losses

            raise ValueError("anthropic: ContentBlockStart carries unsupported block")

        if isinstance(ev, ContentBlockDelta):
            if self._open_index != ev.index:
                raise ValueError("anthropic: ContentBlockDelta out of grammar order")
            if (
                self._part_signature_delta_seen
                and not self._open_thinking
                and not self._open_custom
                and not self._open_redacted
                and not self._open_omitted
                and not self._open_apply_patch
            ):
                raise ValueError("anthropic: content delta after signature_delta")

            if self._open_apply_patch:
                raise ValueError("anthropic: apply patch block does not accept deltas")

            if self._open_redacted:
                raise ValueError("anthropic: redacted_thinking block does not accept deltas")

            if self._open_omitted:
                raise ValueError("anthropic: omitted block does not accept deltas")

            if self._open_custom:
                if not isinstance(ev.delta, CustomToolInputDelta):
                    raise ValueError("anthropic: CustomToolUseBlock received non-custom-input delta")
                self._custom_parts.append(ev.delta.text)
                return [], []

            if self._open_tool:
                if not isinstance(ev.delta, InputJsonDelta):
                    raise ValueError("anthropic: ToolUseBlock received non-input-json delta")
                self._tool_parts.append(ev.delta.partial_json)
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                        "index": self._native_index,
                        "delta": {
                            "type": DELTA_TYPE_INPUT_JSON_DELTA,
                            "partial_json": ev.delta.partial_json,
                        },
                    }
                ], []

            if self._open_thinking:
                if isinstance(ev.delta, ThinkingDelta):
                    if self._signature_seen:
                        raise ValueError("anthropic: thinking_delta after signature_delta")
                    self._thinking_parts.append(ev.delta.text)
                    return [
                        {
                            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                            "index": self._native_index,
                            "delta": {
                                "type": DELTA_TYPE_THINKING_DELTA,
                                "thinking": ev.delta.text,
                            },
                        }
                    ], []
                if isinstance(ev.delta, SignatureDelta):
                    if self._signature_seen:
                        raise ValueError("anthropic: duplicate signature_delta")
                    self._signature_seen = True
                    return [
                        {
                            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                            "index": self._native_index,
                            "delta": {
                                "type": DELTA_TYPE_SIGNATURE_DELTA,
                                "signature": ev.delta.signature,
                            },
                        }
                    ], []
                raise ValueError("anthropic: ThinkingBlock received non-thinking delta")

            if isinstance(ev.delta, CitationDelta):
                if ev.delta.citation.source == "openai":
                    delta_losses = []
                    if not self._citation_loss_seen:
                        self._citation_loss_seen = True
                        delta_losses.append(
                            loss(
                                f"content[{self._open_index}].citations",
                                "citations",
                                LOSS_UNSUPPORTED_SEMANTIC,
                                "openai text annotations; the target face cannot preserve source locations and replay metadata",
                            )
                        )
                    return [], delta_losses
                try:
                    cite_obj = json.loads(ev.delta.citation.value)
                except Exception as e:
                    raise ValueError(f"anthropic: citation value is not valid JSON: {e}") from e
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                        "index": self._native_index,
                        "delta": {
                            "type": DELTA_TYPE_CITATIONS,
                            "citation": cite_obj,
                        },
                    }
                ], []

            if not isinstance(ev.delta, TextDelta):
                raise ValueError("anthropic: TextBlock received non-text delta")
            return [
                {
                    "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                    "index": self._native_index,
                    "delta": {
                        "type": DELTA_TYPE_TEXT_DELTA,
                        "text": ev.delta.text,
                    },
                }
            ], []

        if isinstance(ev, ContentBlockStop):
            if self._open_index != ev.index:
                raise ValueError("anthropic: ContentBlockStop out of grammar order")

            if self._open_redacted:
                self._open_redacted = False
                self._open_index = -1
                idx = self._native_index
                self._native_index = -1
                return [
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_STOP,
                        "index": idx,
                    }
                ], []

            events: list[dict[str, Any]] = []
            if self._open_thinking:
                if not self._thinking_parts and self._thinking_input:
                    events.append(
                        {
                            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                            "index": self._native_index,
                            "delta": {
                                "type": DELTA_TYPE_THINKING_DELTA,
                                "thinking": self._thinking_input,
                            },
                        }
                    )
                if not self._signature_seen and self._thinking_signature:
                    events.append(
                        {
                            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                            "index": self._native_index,
                            "delta": {
                                "type": DELTA_TYPE_SIGNATURE_DELTA,
                                "signature": self._thinking_signature,
                            },
                        }
                    )
                self._open_thinking = False
                self._thinking_input = ""
                self._thinking_signature = None
                self._thinking_parts.clear()
                self._signature_seen = False

            if self._open_omitted:
                self._open_omitted = False
                self._open_index = -1
                self._native_index = -1
                return [], []

            if self._open_apply_patch:
                self._open_apply_patch = False
                self._open_index = -1
                self._native_index = -1
                return [], [loss(f"events[{ev.index}].block", "type", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool has no Anthropic Messages streaming mapping")]

            if self._open_custom:
                if not self._custom_parts:
                    full_input = self._custom_input
                else:
                    full_input = "".join(self._custom_parts)
                    if full_input != self._custom_input:
                        raise ValueError(
                            "anthropic: CustomToolUseBlock input does not equal custom input deltas"
                        )
                wrapped = json.dumps(
                    {"input": full_input},
                    separators=(",", ":"),
                    ensure_ascii=False,
                )
                events.append(
                    {
                        "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                        "index": self._native_index,
                        "delta": {
                            "type": DELTA_TYPE_INPUT_JSON_DELTA,
                            "partial_json": wrapped,
                        },
                    }
                )
                self._open_custom = False
                self._custom_input = ""
                self._custom_parts.clear()

            if self._open_tool:
                if not self._tool_parts:
                    events.append(
                        {
                            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
                            "index": self._native_index,
                            "delta": {
                                "type": DELTA_TYPE_INPUT_JSON_DELTA,
                                "partial_json": self._tool_input,
                            },
                        }
                    )
                else:
                    if "".join(self._tool_parts) != self._tool_input:
                        raise ValueError(
                            "anthropic: ToolUseBlock input does not equal concatenated InputJSONDelta fragments"
                        )
                self._open_tool = False
                self._tool_input = ""
                self._tool_parts.clear()

            self._open_index = -1
            events.append(
                {
                    "type": EVENT_TYPE_CONTENT_BLOCK_STOP,
                    "index": self._native_index,
                }
            )
            self._native_index = -1
            return events, []

        if isinstance(ev, MessageDelta):
            if not self._started or self._open_index >= 0:
                raise ValueError("anthropic: MessageDelta out of grammar order")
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
            if stop_reason == STOP_TOOL_USE and not self._tool_seen:
                stop_reason = STOP_END_TURN
                losses.append(loss("stop_reason", "stop_reason", LOSS_DEGRADED, "tool_use was degraded because no native function call was retained"))
            reason, seq = encode_stop_reason(stop_reason, ev.stop_sequence)
            validate_usage(ev.usage)
            self._delta_seen = True
            delta_dict: dict[str, Any] = {"stop_reason": reason}
            if seq is not None:
                delta_dict["stop_sequence"] = seq
            if ev.resumption is not None:
                if not isinstance(ev.resumption.type, str) or not ev.resumption.type:
                    raise ValueError("anthropic: resumption type cannot be empty")
                if ev.resumption.token is not None and not isinstance(ev.resumption.token, str):
                    raise ValueError("anthropic: resumption token must be a string")
                wire_resumption: dict[str, Any] = {"type": ev.resumption.type}
                if ev.resumption.token is not None:
                    wire_resumption["token"] = ev.resumption.token
                delta_dict["stop_details"] = {
                    "type": reason,
                    "category": None,
                    "explanation": None,
                    "resumption": wire_resumption,
                }
            usage = {
                "input_tokens": ev.usage.input_tokens,
                "output_tokens": ev.usage.output_tokens,
            }
            if ev.usage.cache_read_input_tokens is not None:
                usage["cache_read_input_tokens"] = ev.usage.cache_read_input_tokens
            if ev.usage.cache_creation_input_tokens is not None:
                usage["cache_creation_input_tokens"] = ev.usage.cache_creation_input_tokens
            losses.extend(cache_write_usage_omissions(ev.usage))
            return [
                {
                    "type": EVENT_TYPE_MESSAGE_DELTA,
                    "delta": delta_dict,
                    "usage": usage,
                }
            ], losses

        if isinstance(ev, MessageDone):
            if not self._delta_seen:
                raise ValueError("anthropic: MessageDone out of grammar order")
            self._done = True
            if self._refused:
                return [], []
            return [{"type": EVENT_TYPE_MESSAGE_STOP}], []

        raise ValueError(f"anthropic: unknown event type {type(ev)}")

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
                    "anthropic: requires_action terminal has no tool call block"
                )
            if not self._tool_seen:
                self._delta_seen = True
                self._refused = True
                return [], [terminal_not_encodable_loss(comp)]
            return None
        self._delta_seen = True
        self._refused = True
        return [], [terminal_not_encodable_loss(comp)]
