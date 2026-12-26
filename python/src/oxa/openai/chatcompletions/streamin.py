"""Chat Completions streaming decoder: converts chunks into IR events (face → IR)."""

from __future__ import annotations

import json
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
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    OutputTokensDetails,
    SignatureBinding,
    SignatureCollector,
    SignatureOrigin,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    ToolUseBlock,
    Usage,
    is_signature_origin,
)
from oxa.modelmap import Table
from oxa.ir.standard_fields import validate_usage
from oxa.openai.chatcompletions.constants import TOOL_TYPE_FUNCTION
from oxa.openai.chatcompletions.usage_details import decode_prompt_tokens_details
from oxa.openai.chatcompletions.decode import decode_finish_reason
from oxa.openai.chatcompletions.normalize import _classify_extra_content, loss


@dataclass(slots=True)
class _ToolExtensionOccurrence:
    # The marker index stays valid because resolution hides entries instead of
    # moving them (spec/02 §4).
    marker: int
    children: list[int]
    parent: Loss


@dataclass(slots=True)
class _StreamToolCall:
    index: int
    id: str = ""
    name: str = ""
    fragments: list[str] = field(default_factory=list)
    skipped: bool = False
    tool_type: str = ""
    signature: str = ""
    extensions: list[_ToolExtensionOccurrence] = field(default_factory=list)
    dirty: bool = False


def _tool_extension_loss(path: str) -> Loss:
    return loss(path, "extra_content", LOSS_UNMAPPED_FIELD,
                "unrecognized extra_content shape; only google.thought_signature is modeled")


@dataclass(slots=True)
class _StreamToolCallSnapshot:
    id: str
    name: str
    fragments_len: int
    skipped: bool
    tool_type: str
    signature: str
    # Stored by reference: a failed chunk never mutates extensions (only the
    # post-success finish does), so the original list is the exact snapshot.
    extensions: list[_ToolExtensionOccurrence]
    dirty: bool


@dataclass(slots=True)
class _ChatSnapshot:
    """Feed-path state only: the finish step and its hidden/fresh bookkeeping
    run after a successful feed, so they can never need rolling back."""
    losses_len: int
    skipped_tool_positions: tuple[str, ...]
    tool_call_shapes: dict[tuple[str | int, ...], str] | None
    staged_extensions: dict[str, _StreamToolCall] | None
    resolution_queue_len: int
    dropped_paths: tuple[str, ...]
    started: bool
    role: str
    thinking_open: bool
    thinking_index: int
    text_open: bool
    text_index: int
    next_ir_index: int
    id: str
    model: str
    finish_seen: bool
    stop: str | None
    usage: Usage | None
    tool_calls_len: int


class StreamDecoder:
    """Incrementally converts a Chat Completions chunk stream into IR events."""

    __slots__ = (
        "_table",
        "_losses",
        "_skipped_tool_positions",
        "_tool_call_shapes",
        "_staged_extensions",
        "_resolution_queue",
        "_hidden",
        "_hidden_refs",
        "_visible",
        "_fresh",
        "_fresh_seen",
        "_dropped_paths",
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
        "_feed_record_snapshots",
        "_feed_record_saved",
        "_feed_snapshot",
        "_collect_signature_bindings",
        "_expected_signature_origin",
        "_signature_collector",
    )

    def __init__(
        self,
        table: Table | None = None,
        *,
        signature_bindings: bool = False,
        expected_signature_origin: SignatureOrigin | None = None,
    ) -> None:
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
        # Lazy per-record snapshots for the chunk being fed; a record is
        # captured the first time this feed touches it.
        self._feed_record_snapshots: list[tuple[_StreamToolCall, _StreamToolCallSnapshot]] = []
        self._feed_record_saved: set[int] = set()
        self._skipped_tool_positions: list[str] = []
        self._tool_call_shapes: dict[tuple[str | int, ...], str] = {}
        self._staged_extensions: dict[str, _StreamToolCall] = {}
        self._resolution_queue: list[_StreamToolCall] = []
        # Object ids are pinned with references so a replaced marker's id
        # cannot be reused by a later loss and hidden accidentally.
        self._hidden: set[int] = set()
        self._hidden_refs: dict[int, Loss] = {}
        self._visible: list[Loss] | None = None
        self._fresh: list[tuple[int, Loss]] = []
        self._fresh_seen: set[int] = set()
        self._dropped_paths: list[str] = []
        self._collect_signature_bindings = signature_bindings
        self._expected_signature_origin = expected_signature_origin
        self._signature_collector: SignatureCollector | None = None
        self._feed_snapshot = _ChatSnapshot(
            losses_len=0,
            skipped_tool_positions=(),
            tool_call_shapes=None,
            staged_extensions=None,
            resolution_queue_len=0,
            dropped_paths=(),
            started=False,
            role="",
            thinking_open=False,
            thinking_index=0,
            text_open=False,
            text_index=0,
            next_ir_index=0,
            id="",
            model="",
            finish_seen=False,
            stop=None,
            usage=None,
            tool_calls_len=0,
        )

    def signature_bindings(self) -> list[SignatureBinding]:
        if self._signature_collector is None:
            return []
        return self._signature_collector.bindings()

    def _observe(self, events: list[Event]) -> None:
        if not self._collect_signature_bindings:
            return
        if self._signature_collector is None:
            origin = self._expected_signature_origin
            if origin is not None and is_signature_origin(origin):
                self._signature_collector = SignatureCollector(origin)
        if self._signature_collector is not None:
            self._signature_collector.observe(events)

    def _begin_feed(self) -> _ChatSnapshot:
        self._feed_record_snapshots.clear()
        self._feed_record_saved.clear()
        snapshot = self._feed_snapshot
        snapshot.losses_len = len(self._losses)
        snapshot.skipped_tool_positions = (
            tuple(self._skipped_tool_positions) if self._skipped_tool_positions else ()
        )
        snapshot.tool_call_shapes = (
            dict(self._tool_call_shapes) if self._tool_call_shapes else None
        )
        snapshot.staged_extensions = (
            dict(self._staged_extensions) if self._staged_extensions else None
        )
        snapshot.resolution_queue_len = len(self._resolution_queue)
        snapshot.dropped_paths = (
            tuple(self._dropped_paths) if self._dropped_paths else ()
        )
        snapshot.started = self._started
        snapshot.role = self._role
        snapshot.thinking_open = self._thinking_open
        snapshot.thinking_index = self._thinking_index
        snapshot.text_open = self._text_open
        snapshot.text_index = self._text_index
        snapshot.next_ir_index = self._next_ir_index
        snapshot.id = self._id
        snapshot.model = self._model
        snapshot.finish_seen = self._finish_seen
        snapshot.stop = self._stop
        snapshot.usage = self._usage
        snapshot.tool_calls_len = len(self._tool_calls)
        return snapshot

    def _restore_feed(self, snapshot: _ChatSnapshot | None) -> None:
        assert snapshot is not None
        del self._losses[snapshot.losses_len:]
        self._skipped_tool_positions = list(snapshot.skipped_tool_positions)
        self._tool_call_shapes = (
            dict(snapshot.tool_call_shapes)
            if snapshot.tool_call_shapes is not None
            else {}
        )
        self._staged_extensions = (
            dict(snapshot.staged_extensions)
            if snapshot.staged_extensions is not None
            else {}
        )
        del self._resolution_queue[snapshot.resolution_queue_len:]
        self._dropped_paths = list(snapshot.dropped_paths)
        self._started = snapshot.started
        self._role = snapshot.role
        self._thinking_open = snapshot.thinking_open
        self._thinking_index = snapshot.thinking_index
        self._text_open = snapshot.text_open
        self._text_index = snapshot.text_index
        self._next_ir_index = snapshot.next_ir_index
        self._id = snapshot.id
        self._model = snapshot.model
        self._finish_seen = snapshot.finish_seen
        self._stop = snapshot.stop
        self._usage = snapshot.usage
        del self._tool_calls[snapshot.tool_calls_len:]
        # Restore only the records this feed touched, in place, so the object
        # identity the staged-extension map relies on survives the rollback.
        for record, saved in self._feed_record_snapshots:
            record.id = saved.id
            record.name = saved.name
            del record.fragments[saved.fragments_len:]
            record.skipped = saved.skipped
            record.tool_type = saved.tool_type
            record.signature = saved.signature
            record.extensions = saved.extensions
            record.dirty = saved.dirty
        self._feed_record_snapshots.clear()
        self._feed_record_saved.clear()
        self._visible = None

    def _observe_feed(self, events: list[Event]) -> None:
        self._observe(events)

    def _push_fresh(self, index: int, item: Loss) -> None:
        if index in self._fresh_seen:
            return
        self._fresh_seen.add(index)
        self._fresh.append((index, item))

    def losses(self) -> list[Loss]:
        if self._visible is None:
            self._visible = [
                item for item in self._losses if id(item) not in self._hidden
            ]
        self._fresh = []
        return list(self._visible)

    def losses_since(self) -> list[Loss]:
        """Losses that became visible since the previous read, in source order."""
        ordered = sorted(self._fresh, key=lambda entry: entry[0])
        self._fresh = []
        return [item for _, item in ordered]

    def _hide(self, item: Loss) -> None:
        self._hidden.add(id(item))
        self._hidden_refs[id(item)] = item

    def _show(self, item: Loss) -> None:
        self._hidden.discard(id(item))

    def feed_json(self, raw_text: str) -> list[Event]:
        document = RawDocument(raw_text)
        return self.feed(document.data, document)

    @audit_feed("chatcompletions")
    def feed(self, chunk: dict[str, Any], raw_text: str = "") -> list[Event]:
        """Pushes one wire chunk and returns any IR events it completes."""
        if self._flushed:
            raise ValueError("chatcompletions: chunk fed after stream flush")

        # Array positions of slots reported unsupported in this chunk are
        # collected while recording and absorbed by the audit (spec/20 N-S-10).
        self._skipped_tool_positions.clear()
        self._tool_call_shapes.clear()

        usage_raw = chunk.get("usage")
        if isinstance(usage_raw, dict):
            prompt_details = usage_raw.get("prompt_tokens_details")
            completion_details = usage_raw.get("completion_tokens_details")
            usage = Usage(
                input_tokens=int(usage_raw.get("prompt_tokens", 0)),
                output_tokens=int(usage_raw.get("completion_tokens", 0)),
                input_tokens_details=decode_prompt_tokens_details(prompt_details),
                output_tokens_details=(
                    OutputTokensDetails(
                        reasoning_tokens=int(completion_details["reasoning_tokens"])
                    )
                    if isinstance(completion_details, dict)
                    and completion_details.get("reasoning_tokens") is not None
                    else None
                ),
            )
            validate_usage(usage)
            self._usage = usage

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

    def _finish_tool_extensions(self, before: int) -> None:
        if (
            not self._staged_extensions
            and not self._dropped_paths
            and not self._resolution_queue
            and before == len(self._losses)
        ):
            return
        if self._staged_extensions:
            index = before
            occurrences: list[tuple[_StreamToolCall, _ToolExtensionOccurrence]] = []
            while index < len(self._losses):
                item = self._losses[index]
                slot = self._staged_extensions.get(item.path) if not item.field else None
                if slot is None:
                    index += 1
                    continue
                children: list[int] = []
                child = index + 1
                while child < len(self._losses):
                    entry = self._losses[child]
                    parent = entry.path.removesuffix(f".{entry.field}")
                    if parent not in (item.path, f"{item.path}.google"):
                        break
                    children.append(child)
                    child += 1
                # Withhold the marker and its children until the slot binds.
                self._hide(item)
                for position in children:
                    self._hide(self._losses[position])
                occurrences.append((
                    slot,
                    _ToolExtensionOccurrence(
                        index,
                        children,
                        _tool_extension_loss(item.path.removesuffix(".extra_content")),
                    ),
                ))
                index += 1 + len(children)
            for slot, occurrence in occurrences:
                slot.extensions.append(occurrence)
            self._staged_extensions.clear()

        # Native extension losses for an earlier entry of a slot dropped later
        # in this chunk are absorbed with the unit (spec/20 N-S-10).
        if self._dropped_paths:
            dropped = set(self._dropped_paths)
            for index in range(before, len(self._losses)):
                item = self._losses[index]
                if item.field == "extra_content" and item.path in dropped:
                    self._hide(item)
            self._dropped_paths = []

        cross_visible = False
        for slot in self._resolution_queue:
            slot.dirty = False
            extensions = list(slot.extensions)
            slot.extensions = []
            if slot.skipped:
                for occurrence in extensions:
                    self._hide(self._losses[occurrence.marker])
                    for child in occurrence.children:
                        self._hide(self._losses[child])
                continue
            for occurrence in extensions:
                if slot.tool_type == "custom":
                    self._losses[occurrence.marker] = occurrence.parent
                    self._push_fresh(occurrence.marker, occurrence.parent)
                    if occurrence.marker < before:
                        cross_visible = True
                    for child in occurrence.children:
                        self._hide(self._losses[child])
                else:
                    for child in occurrence.children:
                        self._show(self._losses[child])
                        self._push_fresh(child, self._losses[child])
                        if child < before:
                            cross_visible = True
        self._resolution_queue = []
        for index in range(before, len(self._losses)):
            item = self._losses[index]
            if id(item) not in self._hidden:
                self._push_fresh(index, item)
        if cross_visible:
            # Invalidate; the next read rebuilds once, so binding n deferred
            # units stays linear when losses are read at the end.
            self._visible = None
            return
        if self._visible is None:
            return
        for index in range(before, len(self._losses)):
            item = self._losses[index]
            if id(item) not in self._hidden:
                self._visible.append(item)

    def _record_tool_calls(self, calls: list[dict[str, Any]]) -> None:
        for position, call in enumerate(calls):
            idx = call.get("index")
            if type(idx) is not int or idx < 0:
                raise ValueError("chatcompletions: tool_calls index must be a non-negative integer")
            if idx > len(self._tool_calls):
                raise ValueError(
                    f"chatcompletions: tool_calls index {idx} is not the next consecutive native index"
                )
            if idx == len(self._tool_calls):
                self._tool_calls.append(_StreamToolCall(index=idx))

            record = self._tool_calls[idx]
            if id(record) not in self._feed_record_saved:
                self._feed_record_saved.add(id(record))
                self._feed_record_snapshots.append(
                    (
                        record,
                        _StreamToolCallSnapshot(
                            id=record.id,
                            name=record.name,
                            fragments_len=len(record.fragments),
                            skipped=record.skipped,
                            tool_type=record.tool_type,
                            signature=record.signature,
                            extensions=record.extensions,
                            dirty=record.dirty,
                        ),
                    )
                )
            was_bound = bool(record.tool_type)
            call_id = call.get("id")
            if call_id is not None and not isinstance(call_id, str):
                raise ValueError(f"chatcompletions: tool_calls[{idx}] id must be a string")
            if call_id:
                if record.id and record.id != call_id:
                    raise ValueError(
                        f"chatcompletions: tool_calls[{idx}] has conflicting IDs {record.id!r} and {call_id!r}"
                    )
                record.id = call_id

            # A string type binds the variant; an explicit non-string value
            # (including null) is one unsupported unit; an omitted type never
            # rebinds a bound slot (spec/20 N-S-10).
            has_type = "type" in call
            kind = call.get("type")
            if has_type and not isinstance(kind, str):
                if not record.skipped:
                    self._losses.append(
                        loss(
                            f"choices[0].delta.tool_calls[{position}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "Chat Completions streamed tool type must be a string",
                        )
                    )
                    record.skipped = True
            elif has_type and kind != TOOL_TYPE_FUNCTION and kind != "custom":
                # Loss paths follow the chunk's array position, not the native
                # index (spec/02 §4 source encounter order).
                if not record.skipped:
                    self._losses.append(
                        loss(
                            f"choices[0].delta.tool_calls[{position}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            f"Chat Completions streamed tool type {kind!r} has no IR equivalent",
                        )
                    )
                    record.skipped = True
            elif has_type and not record.skipped:
                if record.tool_type and record.tool_type != kind:
                    raise ValueError(f"chatcompletions: tool_calls[{idx}] has conflicting tool types")
                record.tool_type = kind
            elif not record.tool_type:
                if isinstance(call.get("custom"), dict):
                    record.tool_type = "custom"
                elif isinstance(call.get("function"), dict):
                    record.tool_type = TOOL_TYPE_FUNCTION

            if record.skipped or (not was_bound and record.tool_type):
                if not record.dirty:
                    record.dirty = True
                    self._resolution_queue.append(record)
            if record.skipped:
                continue

            if record.tool_type:
                path = ("choices", 0, "delta", "tool_calls", position)
                self._tool_call_shapes[path] = f"{record.tool_type}_tool_delta"

            if "extra_content" in call:
                sig, invalid = _classify_extra_content(call)
                path = f"choices[0].delta.tool_calls[{position}]"
                if invalid or record.tool_type == "custom":
                    self._losses.append(_tool_extension_loss(path))
                else:
                    if not record.tool_type:
                        marker = f"{path}.extra_content"
                        self._staged_extensions[marker] = record
                        self._losses.append(loss(marker, "", LOSS_UNMAPPED_FIELD, ""))
                    if sig:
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

        # A slot dropped later in the same chunk absorbs losses recorded for its
        # earlier entries (spec/20 N-S-10).
        self._dropped_paths = [
            f"choices[0].delta.tool_calls[{position}]"
            for position, call in enumerate(calls)
            if self._tool_calls[call["index"]].skipped
        ]
        self._skipped_tool_positions = list(self._dropped_paths)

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
        self._observe(events)
        return events
