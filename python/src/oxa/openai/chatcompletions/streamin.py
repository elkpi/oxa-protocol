"""Chat Completions streaming decoder: converts chunks into IR events (face → IR)."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

from oxa._wire import RawDocument, audit_feed
from oxa.ir import (
    LOSS_UNSUPPORTED_SEMANTIC,
    LOSS_UNMAPPED_FIELD,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolInputDelta,
    CustomToolUseBlock,
    Event,
    InputJsonDelta,
    InputTokensDetails,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    OutputTokensDetails,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    ToolUseBlock,
    Usage,
)
from oxa.modelmap import Table
from oxa.openai.chatcompletions.constants import TOOL_TYPE_FUNCTION
from oxa.openai.chatcompletions.decode import decode_finish_reason
from oxa.openai.chatcompletions.normalize import _classify_extra_content, loss


@dataclass(slots=True)
class _StreamToolCall:
    index: int
    id: str = ""
    name: str = ""
    fragments: list[str] = field(default_factory=list)
    skipped: bool = False
    tool_type: str = "function"
    signature: str = ""


class StreamDecoder:
    """Incrementally converts a Chat Completions chunk stream into IR events."""

    __slots__ = (
        "_table",
        "_losses",
        "_started",
        "_role",
        "_thinking_open",
        "_thinking_index",
        "_text_open",
        "_text_index",
        "_next_ir_index",
        "_id",
        "_model",
        "_finish_seen",
        "_stop",
        "_usage",
        "_flushed",
        "_tool_calls",
    )

    def __init__(self, table: Table | None = None) -> None:
        self._table = table
        self._losses: list[Loss] = []
        self._started = False
        self._role = ""
        self._thinking_open = False
        self._thinking_index = 0
        self._text_open = False
        self._text_index = 0
        self._next_ir_index = 0
        self._id = ""
        self._model = ""
        self._finish_seen = False
        self._stop: str | None = None
        self._usage: Usage | None = None
        self._flushed = False
        self._tool_calls: list[_StreamToolCall] = []

    def losses(self) -> list[Loss]:
        return list(self._losses)

    def feed_json(self, raw_text: str) -> list[Event]:
        document = RawDocument(raw_text)
        return self.feed(document.data, document)

    @audit_feed("chatcompletions")
    def feed(self, chunk: dict[str, Any], raw_text: str = "") -> list[Event]:
        """Pushes one wire chunk and returns any IR events it completes."""
        if self._flushed:
            raise ValueError("chatcompletions: chunk fed after stream flush")

        usage_raw = chunk.get("usage")
        if isinstance(usage_raw, dict):
            prompt_details = usage_raw.get("prompt_tokens_details")
            completion_details = usage_raw.get("completion_tokens_details")
            self._usage = Usage(
                input_tokens=int(usage_raw.get("prompt_tokens", 0)),
                output_tokens=int(usage_raw.get("completion_tokens", 0)),
                input_tokens_details=(
                    InputTokensDetails(cached_tokens=int(prompt_details["cached_tokens"]))
                    if isinstance(prompt_details, dict)
                    and prompt_details.get("cached_tokens") is not None
                    else None
                ),
                output_tokens_details=(
                    OutputTokensDetails(
                        reasoning_tokens=int(completion_details["reasoning_tokens"])
                    )
                    if isinstance(completion_details, dict)
                    and completion_details.get("reasoning_tokens") is not None
                    else None
                ),
            )

        choices = chunk.get("choices")
        if not choices or not isinstance(choices, list):
            return []

        choice = choices[0]
        delta = choice.get("delta", {})

        role = delta.get("role")
        if not self._started:
            # delta.role is envelope metadata (spec/20 §3): the opening chunk
            # establishes the stream role; a later identical role is tolerated,
            # while any other non-empty role after start is a genuine conflict.
            self._role = role or ""
        elif role and role != self._role:
            if self._finish_seen:
                raise ValueError(
                    "chatcompletions: chunk stream restarted after finish_reason"
                )
            raise ValueError("chatcompletions: chunk stream already started")

        events: list[Event] = []
        if not self._started:
            self._started = True
            self._id = str(chunk.get("id", ""))
            raw_model = str(chunk.get("model", ""))
            self._model = self._table.map(raw_model) if self._table else raw_model
            events.append(MessageStart(id=self._id, model=self._model))

        if "tool_calls" in delta and delta["tool_calls"] is not None:
            self._record_tool_calls(delta["tool_calls"])

        reasoning_content = delta.get("reasoning_content")
        if reasoning_content is not None:
            if not isinstance(reasoning_content, str):
                raise ValueError("chatcompletions: delta.reasoning_content must be a string")
            if self._text_open:
                events.append(ContentBlockStop(index=self._text_index))
                self._text_open = False
            if not self._thinking_open:
                self._thinking_open = True
                self._thinking_index = self._next_ir_index
                self._next_ir_index += 1
                events.append(
                    ContentBlockStart(
                        index=self._thinking_index,
                        block=ThinkingBlock(thinking=""),
                    )
                )
            events.append(
                ContentBlockDelta(
                    index=self._thinking_index,
                    delta=ThinkingDelta(text=reasoning_content),
                )
            )

        content = delta.get("content")
        if content is not None:
            if self._thinking_open:
                events.append(ContentBlockStop(index=self._thinking_index))
                self._thinking_open = False
            if not self._text_open:
                self._text_open = True
                self._text_index = self._next_ir_index
                self._next_ir_index += 1
                events.append(ContentBlockStart(index=self._text_index, block=TextBlock(text="")))
            events.append(ContentBlockDelta(index=self._text_index, delta=TextDelta(text=content)))

        finish_reason = choice.get("finish_reason")
        if finish_reason is not None:
            if self._finish_seen:
                raise ValueError("chatcompletions: duplicate finish_reason")
            stop, finish_loss = decode_finish_reason(finish_reason)
            if finish_loss is not None:
                self._losses.append(finish_loss)
            self._stop = stop
            self._finish_seen = True

        return events

    def _record_tool_calls(self, calls: list[dict[str, Any]]) -> None:
        for position, call in enumerate(calls):
            idx = int(call.get("index", 0))
            if idx > len(self._tool_calls):
                raise ValueError(
                    f"chatcompletions: tool_calls index {idx} is not the next consecutive native index"
                )
            if idx == len(self._tool_calls):
                self._tool_calls.append(_StreamToolCall(index=idx))

            record = self._tool_calls[idx]
            call_id = call.get("id")
            if call_id:
                if record.id and record.id != call_id:
                    raise ValueError(
                        f"chatcompletions: tool_calls[{idx}] has conflicting IDs {record.id!r} and {call_id!r}"
                    )
                record.id = call_id

            kind = call.get("type")
            if kind == "custom" or (isinstance(call.get("custom"), dict) and kind is None):
                record.tool_type = "custom"

            if kind is not None and kind != TOOL_TYPE_FUNCTION and kind != "custom" and not record.skipped:
                # Loss paths follow the chunk's array position, not the native
                # index (spec/02 §4 source encounter order).
                self._losses.append(
                    loss(
                        f"choices[0].delta.tool_calls[{position}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"Chat Completions streamed tool type {kind!r} has no IR equivalent",
                    )
                )
                record.skipped = True

            if record.skipped:
                continue

            if "extra_content" in call:
                sig, invalid = _classify_extra_content(call)
                if invalid or record.tool_type == "custom":
                    # Report once per occurrence: presence alone is a loss and a
                    # stream may repeat the extension across chunks
                    # (spec/10 N-CC-18). Loss paths follow the chunk's array
                    # position, not the native index (spec/02 §4 source
                    # encounter order).
                    self._losses.append(
                        loss(
                            f"choices[0].delta.tool_calls[{position}]",
                            "extra_content",
                            LOSS_UNMAPPED_FIELD,
                            "unrecognized extra_content shape; only google.thought_signature is modeled",
                        )
                    )
                elif sig:
                    record.signature = sig

            if record.tool_type == "custom":
                custom = call.get("custom")
                if isinstance(custom, dict):
                    if custom.get("name"):
                        record.name += custom["name"]
                    if custom.get("input") is not None:
                        record.fragments.append(custom["input"])
                continue

            func = call.get("function")
            if isinstance(func, dict):
                if func.get("name"):
                    record.name += func["name"]
                if func.get("arguments") is not None:
                    record.fragments.append(func["arguments"])

    def flush(self) -> list[Event]:
        """Closes the stream and returns terminal stop and message events."""
        if self._flushed:
            raise ValueError("chatcompletions: stream flushed twice")
        if self._stop is None:
            raise ValueError("chatcompletions: stream ended without finish_reason")
        self._flushed = True

        events: list[Event] = []
        if self._thinking_open:
            events.append(ContentBlockStop(index=self._thinking_index))
            self._thinking_open = False
        if self._text_open:
            events.append(ContentBlockStop(index=self._text_index))
            self._text_open = False

        for call in self._tool_calls:
            if call.skipped:
                continue
            if not call.id:
                raise ValueError(f"chatcompletions: tool_calls[{call.index}] is missing final ID")
            if not call.name:
                raise ValueError(
                    f"chatcompletions: tool_calls[{call.index}] is missing final function name"
                )
            idx = self._next_ir_index
            self._next_ir_index += 1
            full_input = "".join(call.fragments)
            if call.tool_type == "custom":
                events.append(
                    ContentBlockStart(
                        index=idx,
                        block=CustomToolUseBlock(
                            id=call.id,
                            name=call.name,
                            input=full_input,
                        ),
                    )
                )
                for fragment in call.fragments:
                    events.append(
                        ContentBlockDelta(
                            index=idx,
                            delta=CustomToolInputDelta(text=fragment),
                        )
                    )
                events.append(ContentBlockStop(index=idx))
            else:
                events.append(
                    ContentBlockStart(
                        index=idx,
                        block=ToolUseBlock(
                            id=call.id,
                            name=call.name,
                            input=full_input,
                            signature=(call.signature or None),
                        ),
                    )
                )
                for fragment in call.fragments:
                    events.append(
                        ContentBlockDelta(
                            index=idx,
                            delta=InputJsonDelta(partial_json=fragment),
                        )
                    )
                events.append(ContentBlockStop(index=idx))

        usage = self._usage or Usage(input_tokens=0, output_tokens=0)
        events.append(
            MessageDelta(
                stop_reason=self._stop,
                usage=usage,
            )
        )
        events.append(MessageDone())
        return events
