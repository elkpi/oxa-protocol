"""OpenAI Responses streaming decoder: converts Responses streaming events into IR events (face → IR)."""

from __future__ import annotations

from oxa._wire import RawDocument, audit_feed

from dataclasses import dataclass, field
from typing import Any

from oxa.ir import (
    EncryptedContentBlock,
    LOSS_UNSUPPORTED_SEMANTIC,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    CustomToolInputDelta,
    CustomToolUseBlock,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    Event,
    InputJsonDelta,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    ToolUseBlock,
    CompactionItemBlock,
    WebSearchCallBlock,
    Terminal,
    STOP_REFUSAL,
)
from oxa.modelmap import Table
from oxa.openai.responses.constants import (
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
    EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE,
    ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_FUNCTION_CALL_OUTPUT,
    ITEM_TYPE_MESSAGE,
    ITEM_TYPE_REASONING,
    PART_TYPE_OUTPUT_TEXT,
    PART_TYPE_REASONING_TEXT,
    PART_TYPE_SUMMARY_TEXT,
    ROLE_ASSISTANT,
)
from oxa.openai.responses.decode import decode_status, derive_terminal
from oxa.openai.responses.standard_fields import decode_message_phase, decode_usage
from oxa.openai.responses.normalize import (
    decode_apply_patch_call_status,
    decode_apply_patch_operation,
    decode_apply_patch_result_status,
    loss,
)


@dataclass(slots=True)
class _StreamFunctionCall:
    call_id: str
    name: str
    fragments: list[str] = field(default_factory=list)
    arguments_done: bool = False


@dataclass(slots=True)
class _StreamCustomToolCall:
    call_id: str
    name: str
    fragments: list[str] = field(default_factory=list)
    snapshots: list[str] = field(default_factory=list)


@dataclass(slots=True)
class _StreamApplyPatchCall:
    item_id: str
    call_id: str
    status: str
    operation: dict[str, Any]


@dataclass(slots=True)
class _StreamApplyPatchResult:
    item_id: str
    call_id: str
    status: str
    output: str | None = None


@dataclass(slots=True)
class _PhaseState:
    phase: str = ""
    set: bool = False
    unknown_reported: bool = False
    late_reported: bool = False


@dataclass(slots=True)
class _PendingSkippedPart:
    output_index: int
    member: str
    index: int
    part_type: str


class StreamDecoder:
    """Incrementally converts an OpenAI Responses event stream into IR events."""

    _skipped_tool_positions: tuple[str, ...] = ()
    _tool_call_shapes: dict[tuple[str | int, ...], str] | None = None

    __slots__ = (
        "_table",
        "_losses",
        "_started",
        "_terminated",
        "_flushed",
        "_next_output_index",
        "_next_block_index",
        "_item_open",
        "_skipped_item",
        "_item_type",
        "_item_id",
        "_skipped_call_id",
        "_output_index",
        "_next_content_index",
        "_next_summary_index",
        "_active_member",
        "_item_phase",
        "_item_phases",
        "_reasoning_parts_seen",
        "_reasoning_parts",
        "_function_call",
        "_custom_tool_call",
        "_apply_patch_call",
        "_apply_patch_result",
        "_completed_items",
        "_tool_use_seen",
        "_block_open",
        "_skipped_part",
        "_open_skipped_member",
        "_item_identities",
        "_skipped_items",
        "_skipped_parts",
        "_block_index",
        "_content_index",
        "_text_done",
        "_terminal_facts",
        "_terminal",
        "_refusal_seen",
    )

    def __init__(self, table: Table | None = None, *, terminal_facts: bool = False) -> None:
        self._table = table
        self._terminal_facts = terminal_facts
        self._terminal: Terminal | None = None
        self._refusal_seen = False
        self._losses: list[Loss] = []
        self._started = False
        self._terminated = False
        self._flushed = False
        self._next_output_index = 0
        self._next_block_index = 0
        self._item_open = False
        self._skipped_item = False
        self._item_type = ""
        self._item_id = ""
        self._skipped_call_id = ""
        self._output_index = 0
        self._next_content_index = 0
        self._next_summary_index = 0
        self._active_member = ""
        self._item_phase = ""
        self._item_phases: dict[int, _PhaseState] = {}
        self._reasoning_parts_seen = False
        self._reasoning_parts: dict[int, dict[tuple[str, int], list[str]]] = {}
        self._function_call: _StreamFunctionCall | None = None
        self._custom_tool_call: _StreamCustomToolCall | None = None
        self._apply_patch_call: _StreamApplyPatchCall | None = None
        self._apply_patch_result: _StreamApplyPatchResult | None = None
        self._completed_items: dict[str, dict[str, Any]] = {}
        self._tool_use_seen = False
        self._block_open = False
        self._skipped_part = False
        # "content" or "summary" while a skipped part is open, so only the
        # matching done event can close it (spec/20 N-S-3).
        self._open_skipped_member = ""
        # Streamed item identities let a terminal snapshot be matched by id
        # and type rather than array position. Skipped parts remember their
        # native type so a reused snapshot position is not absorbed (spec/20
        # N-S-3).
        self._item_identities: dict[int, tuple[str, str]] = {}
        self._skipped_items: set[int] = set()
        self._skipped_parts: dict[int, dict[tuple[str, int], str]] = {}
        self._block_index = 0
        self._content_index = 0
        self._text_done = False

    def losses(self) -> list[Loss]:
        return list(self._losses)

    @property
    def terminal(self) -> Terminal | None:
        """The final terminal companion observed when ``terminal_facts`` is on."""
        return self._terminal

    @staticmethod
    def _part_at(item: Any, member: str, index: int) -> dict[str, Any] | None:
        if not isinstance(item, dict) or index < 0:
            return None
        parts = item.get(member)
        if not isinstance(parts, list) or index >= len(parts):
            return None
        part = parts[index]
        return part if isinstance(part, dict) else None

    def _add_skipped_part_record(
        self, output_index: int, member: str, index: int, part_type: str
    ) -> None:
        self._skipped_parts.setdefault(output_index, {})[(member, index)] = part_type

    def _record_skipped_part(
        self, output_index: int, index: int, member: str, part_type: str
    ) -> None:
        self._skipped_part = True
        self._open_skipped_member = member
        self._add_skipped_part_record(output_index, member, index, part_type)

    def _record_reasoning_part(
        self,
        output_index: int,
        content_index: int,
        member: str,
        text: str,
    ) -> None:
        self._reasoning_parts.setdefault(output_index, {})[
            (member, content_index)
        ] = [text] if text else []

    def _append_reasoning_part_text(
        self, output_index: int, content_index: int, member: str, delta: str
    ) -> None:
        parts = self._reasoning_parts.get(output_index)
        if parts is None:
            return
        key = (member, content_index)
        segments = parts.get(key)
        if segments is not None:
            segments.append(delta)

    def _reasoning_part_text(
        self, output_index: int, content_index: int, member: str
    ) -> str | None:
        parts = self._reasoning_parts.get(output_index)
        if parts is None:
            return None
        segments = parts.get((member, content_index))
        return None if segments is None else "".join(segments)

    def _phase_state(self, output_index: int) -> _PhaseState:
        return self._item_phases.get(output_index, _PhaseState())

    def _set_phase_state(self, output_index: int, state: _PhaseState) -> None:
        self._item_phases[output_index] = state

    def _terminal_snapshot_counts(self, response: dict[str, Any]) -> dict[tuple[str, str], int]:
        counts: dict[tuple[str, str], int] = {}
        output = response.get("output")
        if not isinstance(output, list):
            return counts
        for item in output:
            if not isinstance(item, dict):
                continue
            item_id = item.get("id", "")
            kind = item.get("type")
            if isinstance(item_id, str) and item_id and isinstance(kind, str):
                key = (item_id, kind)
                counts[key] = counts.get(key, 0) + 1
        return counts

    @staticmethod
    def _reasoning_part_type_recognized(member: str, part_type: Any) -> bool:
        if member == "summary":
            return part_type in (PART_TYPE_OUTPUT_TEXT, PART_TYPE_SUMMARY_TEXT)
        if member == "content":
            return part_type == PART_TYPE_REASONING_TEXT
        return False

    def _inspect_reasoning_snapshot(
        self,
        item: dict[str, Any],
        output_index: int,
        prefix: str,
        snapshot_label: str,
    ) -> tuple[list[Loss], list[_PendingSkippedPart]]:
        losses: list[Loss] = []
        pending: list[_PendingSkippedPart] = []
        delivered = self._reasoning_parts.get(output_index, {})
        skipped = self._skipped_parts.get(output_index, {})
        for member in ("summary", "content"):
            parts = item.get(member)
            if parts is None:
                parts = []
            if not isinstance(parts, list):
                raise ValueError(f"responses: {prefix}.{member} must be an array")
            for index, part in enumerate(parts):
                if not isinstance(part, dict):
                    raise ValueError(f"responses: {prefix}.{member}[{index}] must be an object")
                key = (member, index)
                if key in skipped:
                    continue
                part_type = part.get("type", "")
                if key in delivered:
                    if (
                        not self._reasoning_part_type_recognized(member, part_type)
                        or part.get("text", "") != "".join(delivered[key])
                    ):
                        raise ValueError(
                            f"responses: {prefix}.{member}[{index}] does not match the streamed reasoning {member}"
                        )
                    continue
                losses.append(
                    loss(
                        f"{prefix}.{member}[{index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"Responses reasoning {member} part appears only in the {snapshot_label} and is not decoded from the stream",
                    )
                )
                pending.append(
                    _PendingSkippedPart(
                        output_index=output_index,
                        member=member,
                        index=index,
                        part_type=str(part_type),
                    )
                )
        return losses, pending

    def _terminal_message_phase_losses(self, response: dict[str, Any]) -> list[Loss]:
        output = response.get("output")
        if not isinstance(output, list) or not output:
            return []
        identities = self._streamed_identities()
        snapshot_counts = self._terminal_snapshot_counts(response)
        losses: list[Loss] = []
        for position, item in enumerate(output):
            if not isinstance(item, dict) or item.get("type") != ITEM_TYPE_MESSAGE:
                continue
            streamed_index = self._streamed_output_index(identities, snapshot_counts, item)
            matched = streamed_index is not None
            state = self._phase_state(streamed_index) if streamed_index is not None else _PhaseState()
            phase_raw = item.get("phase")
            if phase_raw is None:
                if matched and state.set:
                    raise ValueError(
                        f"responses: terminal message phase is absent but streamed item had {state.phase!r}"
                    )
                continue
            phase, phase_losses = decode_message_phase(
                phase_raw, f"response.output[{position}]"
            )
            if phase_losses and (not matched or not state.unknown_reported):
                losses.extend(phase_losses)
            if not phase or not matched:
                continue
            if state.set:
                if state.phase != phase:
                    raise ValueError(
                        f"responses: terminal message phase {phase!r} does not match {state.phase!r}"
                    )
                continue
            if not state.late_reported:
                losses.append(
                    loss(
                        f"response.output[{position}].phase",
                        "phase",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses message phase arrived after content blocks were emitted",
                    )
                )
        return losses

    def _terminal_reasoning_part_losses(
        self, response: dict[str, Any]
    ) -> tuple[list[Loss], list[_PendingSkippedPart]]:
        output = response.get("output")
        if not isinstance(output, list) or not output:
            return [], []
        identities = self._streamed_identities()
        snapshot_counts = self._terminal_snapshot_counts(response)
        losses: list[Loss] = []
        pending: list[_PendingSkippedPart] = []
        for position, item in enumerate(output):
            if not isinstance(item, dict) or item.get("type") != ITEM_TYPE_REASONING:
                continue
            streamed_index = self._streamed_output_index(identities, snapshot_counts, item)
            if streamed_index is None:
                continue
            snapshot_losses, snapshot_pending = self._inspect_reasoning_snapshot(
                item,
                streamed_index,
                f"response.output[{position}]",
                "terminal response snapshot",
            )
            losses.extend(snapshot_losses)
            pending.extend(snapshot_pending)
        return losses, pending

    def _streamed_identities(self) -> dict[tuple[str, str], list[int]]:
        identities: dict[tuple[str, str], list[int]] = {}
        for index in range(self._next_output_index):
            identity = self._item_identities.get(index)
            if (
                identity is not None
                and isinstance(identity[0], str)
                and identity[0]
                and isinstance(identity[1], str)
            ):
                identities.setdefault(identity, []).append(index)
        return identities

    @staticmethod
    def _streamed_output_index(
        identities: dict[tuple[str, str], list[int]],
        snapshot_counts: dict[tuple[str, str], int],
        item: dict[str, Any],
    ) -> int | None:
        """Matches a terminal snapshot entry only when its identity is unique."""
        item_id = item.get("id", "")
        kind = item.get("type")
        if not isinstance(item_id, str) or not item_id or not isinstance(kind, str):
            return None
        key = (item_id, kind)
        matches = identities.get(key)
        if matches is None or len(matches) != 1 or snapshot_counts.get(key) != 1:
            return None
        return matches[0]

    def _absorbed_event_paths(self, ev: dict[str, Any]) -> tuple[str, ...]:
        """Source members of already-dropped units that this event carries.

        Absorption is scoped to the unit's own payload and verified against
        the snapshot identity and part type: a reused position, a later
        supported part, or an event-level extension still reports its own
        losses (spec/20 N-S-3).
        """
        kind = ev.get("type")
        if not self._skipped_items and not self._skipped_parts:
            return ()
        output_index = ev.get("output_index")
        if not isinstance(output_index, int):
            output_index = -1
        if kind in (EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED, EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE):
            if output_index in self._skipped_items:
                return ("item",)
            item = ev.get("item")
            paths = []
            for (member, index), part_type in self._skipped_parts.get(output_index, {}).items():
                part = self._part_at(item, member, index)
                if part is not None and part.get("type", "") == part_type:
                    paths.append(f"item.{member}[{index}]")
            return tuple(paths)
        if kind in (
            EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
            EVENT_TYPE_RESPONSE_CONTENT_PART_DONE,
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED,
            EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE,
        ):
            if output_index in self._skipped_items:
                return ("part",)
            content_index = ev.get("content_index")
            member = "summary" if kind in (EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE) else "content"
            record = self._skipped_parts.get(output_index, {}).get((member, content_index))
            part = ev.get("part")
            if record is not None and isinstance(part, dict) and part.get("type", "") == record:
                return ("part",)
            return ()
        if kind in (
            EVENT_TYPE_RESPONSE_COMPLETED,
            EVENT_TYPE_RESPONSE_INCOMPLETE,
            EVENT_TYPE_RESPONSE_FAILED,
        ):
            paths = []
            if not self._skipped_items and not self._skipped_parts:
                return ()
            response = ev.get("response")
            output = response.get("output") if isinstance(response, dict) else None
            if isinstance(output, list):
                identities = self._streamed_identities()
                snapshot_counts: dict[tuple[str, str], int] = {}
                for item in output:
                    if not isinstance(item, dict):
                        continue
                    item_id = item.get("id", "")
                    item_kind = item.get("type")
                    if isinstance(item_id, str) and item_id and isinstance(item_kind, str):
                        key = (item_id, item_kind)
                        snapshot_counts[key] = snapshot_counts.get(key, 0) + 1
                for position, item in enumerate(output):
                    if not isinstance(item, dict):
                        continue
                    streamed = self._streamed_output_index(identities, snapshot_counts, item)
                    if streamed is None:
                        continue
                    if streamed in self._skipped_items:
                        paths.append(f"response.output[{position}]")
                        continue
                    for (member, index), part_type in self._skipped_parts.get(streamed, {}).items():
                        part = self._part_at(item, member, index)
                        if part is not None and part.get("type", "") == part_type:
                            paths.append(f"response.output[{position}].{member}[{index}]")
            return tuple(paths)
        return ()

    def feed_json(self, raw_text: str) -> list[Event]:
        document = RawDocument(raw_text)
        return self.feed(document.data, document)

    @audit_feed("responses")
    def feed(self, ev: dict[str, Any], raw_text: str = "") -> list[Event]:
        """Pushes one Responses streaming event and returns any completed IR events."""
        if self._flushed:
            raise ValueError("responses: event fed after stream flush")
        if self._terminated:
            raise ValueError("responses: event fed after terminal response")

        kind = ev.get("type", "")

        if self._custom_tool_call is not None and (
            kind.startswith("response.content_part.")
            or kind.startswith("response.output_text.")
            or kind.startswith("response.reasoning_summary_")
            or kind.startswith("response.reasoning_text.")
        ):
            raise ValueError("responses: content event on custom tool item")
        if (self._apply_patch_call is not None or self._apply_patch_result is not None) and (
            kind.startswith("response.content_part.")
            or kind.startswith("response.output_text.")
            or kind.startswith("response.reasoning_summary_")
            or kind.startswith("response.reasoning_text.")
            or kind.startswith("response.function_call_arguments.")
            or kind.startswith("response.custom_tool_call_input.")
        ):
            raise ValueError("responses: content or delta event on apply patch item")

        if kind == EVENT_TYPE_RESPONSE_CREATED:
            if self._started:
                raise ValueError("responses: duplicate response.created")
            resp = ev.get("response")
            if not isinstance(resp, dict):
                raise ValueError("responses: response.created without response")
            self._started = True
            raw_model = str(resp.get("model", ""))
            model = self._table.map(raw_model) if self._table else raw_model
            return [MessageStart(id=str(resp.get("id", "")), model=model)]

        if kind == EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED:
            self._require_started(EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED)
            if self._item_open:
                raise ValueError("responses: response.output_item.added with an item still open")
            out_idx = self._event_index(ev, "output_index")
            if out_idx != self._next_output_index:
                raise ValueError(
                    f"responses: output_item.added output_index {out_idx}, want {self._next_output_index}"
                )
            item = ev.get("item")
            if not isinstance(item, dict):
                raise ValueError("responses: response.output_item.added without item")

            self._next_output_index += 1
            self._item_open = True
            item_type = item.get("type", "")
            self._item_type = item_type
            self._output_index = out_idx
            self._item_id = item.get("id", "")
            self._item_identities[out_idx] = (self._item_id, item_type)
            self._skipped_call_id = ""
            self._next_content_index = 0
            self._next_summary_index = 0
            self._active_member = ""
            self._item_phase = ""
            self._reasoning_parts_seen = False
            self._function_call = None
            self._custom_tool_call = None

            if item_type == ITEM_TYPE_MESSAGE and item.get("role") == ROLE_ASSISTANT:
                state = _PhaseState()
                if item.get("phase") is not None:
                    phase, phase_losses = decode_message_phase(
                        item.get("phase"), f"output[{out_idx}]"
                    )
                    self._losses.extend(phase_losses)
                    self._item_phase = phase or ""
                    state.phase = self._item_phase
                    state.set = bool(self._item_phase)
                    state.unknown_reported = bool(phase_losses)
                self._set_phase_state(out_idx, state)
                return []
            if item_type == ITEM_TYPE_REASONING:
                return []
            if item_type == "apply_patch_call":
                call_id = item.get("call_id", "")
                if not self._item_id or not call_id or not item.get("status") or item.get("operation") is None:
                    raise ValueError("responses: apply_patch_call requires id, call_id, status, and operation")
                self._apply_patch_call = _StreamApplyPatchCall(
                    item_id=self._item_id,
                    call_id=call_id,
                    status=item["status"],
                    operation=item["operation"],
                )
                return []
            if item_type == "apply_patch_call_output":
                call_id = item.get("call_id", "")
                if not self._item_id or not call_id or not item.get("status"):
                    raise ValueError("responses: apply_patch_call_output requires id, call_id, and status")
                self._apply_patch_result = _StreamApplyPatchResult(
                    item_id=self._item_id,
                    call_id=call_id,
                    status=item["status"],
                    output=item.get("output"),
                )
                return []
            if item_type == ITEM_TYPE_FUNCTION_CALL:
                call_id = item.get("call_id", "")
                raw_name = item.get("name", "")
                item_id = item.get("id", "")
                if not item_id or not call_id or not raw_name:
                    raise ValueError("responses: function_call item requires id, call_id, and name")
                ns = item.get("namespace", "")
                name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
                self._function_call = _StreamFunctionCall(
                    call_id=call_id,
                    name=name,
                    fragments=[item.get("arguments", "")],
                )
                return []
            if item_type == ITEM_TYPE_CUSTOM_TOOL_CALL:
                call_id, raw_name = item.get("call_id", ""), item.get("name", "")
                if not self._item_id or not call_id or not raw_name:
                    raise ValueError("responses: custom_tool_call item requires id, call_id, and name")
                if not isinstance(item.get("input"), str) or item["input"] != "":
                    raise ValueError("responses: custom_tool_call added item requires input as an empty string")
                ns = item.get("namespace", "")
                name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
                self._custom_tool_call = _StreamCustomToolCall(call_id=call_id, name=name)
                return []

            if item_type == "web_search_call" or item_type == "compaction":
                return []
            self._skipped_item = True
            # The skipped item is carried as the event's `item` member; its
            # snapshot stays absorbed for the whole lifecycle (spec/20 N-S-3).
            self._skipped_items.add(out_idx)
            if item_type == ITEM_TYPE_FUNCTION_CALL_OUTPUT:
                self._skipped_call_id = item.get("call_id", "")
            self._losses.append(self._unsupported_item_loss(out_idx, item_type))
            return []

        if kind == EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED)
            if self._function_call is not None:
                raise ValueError("responses: response.content_part.added on function_call item")
            if self._block_open or self._skipped_part:
                raise ValueError("responses: response.content_part.added with a part still open")
            content_index = self._event_index(ev, "content_index")
            if content_index != self._next_content_index:
                raise ValueError(
                    f"responses: content_part.added content_index {content_index}, want {self._next_content_index}"
                )
            self._next_content_index += 1
            self._content_index = content_index
            self._active_member = "content"

            part = ev.get("part")
            if not isinstance(part, dict):
                raise ValueError("responses: response.content_part.added without part")
            if self._terminal_facts and part.get("type") == "refusal":
                self._refusal_seen = True
            if self._skipped_item:
                self._skipped_part = True
                self._open_skipped_member = "content"
                if self._item_type == ITEM_TYPE_REASONING:
                    self._reasoning_parts_seen = True
                return []
            if self._item_type == ITEM_TYPE_REASONING:
                self._reasoning_parts_seen = True
                if part.get("type") != PART_TYPE_REASONING_TEXT:
                    part_type = str(part.get("type", ""))
                    self._record_skipped_part(
                        self._output_index, content_index, "content", part_type
                    )
                    self._losses.append(
                        loss(
                            f"output[{ev.get('output_index', -1)}].content[{content_index}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            f"Responses reasoning content type {part.get('type')!r} is not decoded in the Responses stream profile",
                        )
                    )
                    return []
                initial_text = part.get("text", "")
                self._block_open = True
                self._block_index = self._next_block_index
                self._next_block_index += 1
                self._text_done = False
                self._record_reasoning_part(
                    self._output_index, content_index, "content", initial_text
                )
                return [
                    ContentBlockStart(
                        index=self._block_index,
                        block=ThinkingBlock(
                            thinking=initial_text, kind="reasoning_text"
                        ),
                    )
                ]
            if part.get("type") != PART_TYPE_OUTPUT_TEXT:
                part_type = str(part.get("type", ""))
                # The part is carried as the event's `part` member and, on the
                # item snapshot, as `item.content[i]`; both absorb the unit's
                # unmodeled members across its lifecycle (spec/20 N-S-3).
                self._record_skipped_part(
                    self._output_index, content_index, "content", part_type
                )
                self._losses.append(
                    loss(
                        f"output[{ev.get('output_index', -1)}].content[{content_index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"Responses streaming content type {part.get('type')!r} is not decoded in the Responses stream profile",
                    )
                )
                return []

            self._block_open = True
            self._block_index = self._next_block_index
            self._next_block_index += 1
            self._text_done = False
            return [
                ContentBlockStart(
                    index=self._block_index,
                    block=TextBlock(
                        text=part.get("text", ""),
                        phase=self._item_phase or None,
                    ),
                )
            ]

        if kind == EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA:
            if self._skipped_item:
                self._require_active_item(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA)
                return []
            self._require_function_call(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA)
            fc = self._function_call
            assert fc is not None
            if fc.arguments_done:
                raise ValueError(
                    "responses: response.function_call_arguments.delta after arguments.done"
                )
            fc.fragments.append(str(ev.get("delta", "")))
            return []

        if kind == EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE:
            if self._skipped_item:
                self._require_active_item(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE)
                return []
            self._require_function_call(ev, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE)
            fc = self._function_call
            assert fc is not None
            if fc.arguments_done:
                raise ValueError("responses: duplicate response.function_call_arguments.done")
            call_id = ev.get("call_id", "")
            raw_name = ev.get("name", "")
            ns = ev.get("namespace", "")
            full_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
            name_matches = ev.get("name") == fc.name or full_name == fc.name or fc.name.endswith("." + raw_name)
            arguments = ev.get("arguments", "")
            if call_id != fc.call_id or not name_matches or arguments != "".join(fc.fragments):
                raise ValueError(
                    "responses: response.function_call_arguments.done does not match the active function call"
                )
            fc.arguments_done = True
            return []

        if kind == EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DELTA:
            self._require_custom_tool_call(ev, kind)
            call = self._custom_tool_call
            assert call is not None
            if "delta" not in ev or not isinstance(ev["delta"], str):
                raise ValueError("responses: custom_tool_call_input.delta requires string delta")
            if call.snapshots:
                raise ValueError("responses: custom_tool_call_input.delta after input.done")
            call.fragments.append(ev["delta"])
            return []

        if kind == EVENT_TYPE_RESPONSE_CUSTOM_TOOL_CALL_INPUT_DONE:
            self._require_custom_tool_call(ev, kind)
            call = self._custom_tool_call
            assert call is not None
            snapshot = ev.get("input")
            if not isinstance(snapshot, str):
                raise ValueError("responses: custom_tool_call_input.done requires string input")
            if call.snapshots and call.snapshots[0] != snapshot:
                raise ValueError("responses: conflicting custom_tool_call_input.done snapshots")
            if call.fragments and "".join(call.fragments) != snapshot:
                raise ValueError("responses: custom_tool_call_input.done does not match input deltas")
            call.snapshots.append(snapshot)
            return []

        if kind == EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA)
            if self._function_call is not None:
                raise ValueError("responses: response.output_text.delta on function_call item")
            content_index = ev.get("content_index", -1)
            if not isinstance(content_index, int) or isinstance(content_index, bool):
                raise ValueError("responses: content_index must be an integer")
            if self._skipped_item or self._skipped_part:
                if (
                    self._open_skipped_member != "content"
                    or content_index != self._content_index
                ):
                    raise ValueError(
                        f"responses: output_text.delta content_index {content_index} does not match the skipped part"
                    )
                return []
            if self._item_type == ITEM_TYPE_REASONING:
                raise ValueError("responses: response.output_text.delta on reasoning item")
            if (
                not self._block_open
                or self._active_member != "content"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: output_text.delta does not match the open content part"
                )
            if self._text_done:
                raise ValueError("responses: output_text.delta after output_text.done")
            return [
                ContentBlockDelta(
                    index=self._block_index, delta=TextDelta(text=str(ev.get("delta", "")))
                )
            ]

        if kind == EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE)
            if self._function_call is not None:
                raise ValueError("responses: response.output_text.done on function_call item")
            content_index = self._event_index(ev, "content_index")
            if self._skipped_item or self._skipped_part:
                if (
                    self._open_skipped_member != "content"
                    or content_index != self._content_index
                ):
                    raise ValueError(
                        f"responses: output_text.done content_index {content_index} does not match the skipped part"
                    )
                return []
            if self._item_type == ITEM_TYPE_REASONING:
                raise ValueError("responses: response.output_text.done on reasoning item")
            if (
                not self._block_open
                or self._active_member != "content"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: output_text.done does not match the open content part"
                )
            if self._text_done:
                raise ValueError("responses: duplicate output_text.done")
            self._text_done = True
            return []

        if kind == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED)
            if self._item_type != ITEM_TYPE_REASONING:
                raise ValueError(
                    "responses: response.reasoning_summary_part.added on non-reasoning item"
                )
            if self._block_open or self._skipped_part:
                raise ValueError(
                    "responses: reasoning_summary_part.added with a part still open"
                )
            content_index = self._event_index(ev, "content_index")
            if content_index != self._next_summary_index:
                raise ValueError(
                    f"responses: reasoning_summary_part.added content_index {content_index}, want {self._next_summary_index}"
                )
            part = ev.get("part")
            if not isinstance(part, dict):
                raise ValueError(
                    "responses: reasoning_summary_part.added without part"
                )
            self._next_summary_index += 1
            self._content_index = content_index
            self._active_member = "summary"
            self._reasoning_parts_seen = True
            if self._skipped_item:
                self._skipped_part = True
                self._open_skipped_member = "summary"
                return []
            if part.get("type") not in (
                PART_TYPE_OUTPUT_TEXT,
                PART_TYPE_SUMMARY_TEXT,
            ):
                part_type = str(part.get("type", ""))
                self._record_skipped_part(
                    self._output_index, content_index, "summary", part_type
                )
                self._losses.append(
                    loss(
                        f"output[{self._output_index}].summary[{content_index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"Responses reasoning summary type {part.get('type')!r} is not decoded in the stream profile",
                    )
                )
                return []
            initial_text = part.get("text", "")
            self._block_open = True
            self._block_index = self._next_block_index
            self._next_block_index += 1
            self._text_done = False
            self._record_reasoning_part(
                self._output_index, content_index, "summary", initial_text
            )
            return [
                ContentBlockStart(
                    index=self._block_index,
                    block=ThinkingBlock(thinking=initial_text),
                )
            ]

        if kind == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA:
            self._require_active_item(
                ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA
            )
            content_index = self._event_index(ev, "content_index")
            if self._skipped_item or self._skipped_part:
                if (
                    self._open_skipped_member != "summary"
                    or content_index != self._content_index
                ):
                    raise ValueError(
                        f"responses: reasoning_summary_text.delta content_index {content_index} does not match the skipped part"
                    )
                return []
            if (
                not self._block_open
                or self._active_member != "summary"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: reasoning_summary_text.delta does not match the open content part"
                )
            if self._text_done:
                raise ValueError(
                    "responses: reasoning_summary_text.delta after reasoning_summary_text.done"
                )
            delta = str(ev.get("delta", ""))
            self._append_reasoning_part_text(
                self._output_index, content_index, "summary", delta
            )
            return [
                ContentBlockDelta(
                    index=self._block_index,
                    delta=ThinkingDelta(text=delta),
                )
            ]

        if kind == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE:
            self._require_active_item(
                ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE
            )
            content_index = self._event_index(ev, "content_index")
            if self._skipped_item or self._skipped_part:
                if (
                    self._open_skipped_member != "summary"
                    or content_index != self._content_index
                ):
                    raise ValueError(
                        f"responses: reasoning_summary_text.done content_index {content_index} does not match the skipped part"
                    )
                return []
            if (
                not self._block_open
                or self._active_member != "summary"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: reasoning_summary_text.done does not match the open content part"
                )
            if self._text_done:
                raise ValueError("responses: duplicate reasoning_summary_text.done")
            expected = self._reasoning_part_text(
                self._output_index, content_index, "summary"
            )
            if expected is not None and str(ev.get("text", "")) != expected:
                raise ValueError(
                    "responses: reasoning_summary_text.done text does not match the streamed reasoning summary"
                )
            self._text_done = True
            return []

        if kind == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE:
            self._require_active_item(
                ev, EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE
            )
            content_index = self._event_index(ev, "content_index")
            if self._skipped_part:
                if self._open_skipped_member != "summary":
                    raise ValueError(
                        "responses: reasoning_summary_part.done does not match the open content part"
                    )
                if content_index != self._content_index:
                    raise ValueError(
                        f"responses: reasoning_summary_part.done content_index {content_index} does not match the skipped part"
                    )
                self._skipped_part = False
                self._open_skipped_member = ""
                return []
            if (
                not self._block_open
                or self._active_member != "summary"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: reasoning_summary_part.done does not match the open content part"
                )
            part = ev.get("part")
            if part is not None:
                if not isinstance(part, dict):
                    raise ValueError(
                        "responses: reasoning_summary_part.done part must be an object"
                    )
                expected = self._reasoning_part_text(
                    self._output_index, content_index, "summary"
                )
                if expected is not None and part.get("text", "") != expected:
                    raise ValueError(
                        "responses: reasoning_summary_part.done part text does not match the streamed reasoning summary"
                    )
            self._block_open = False
            return [ContentBlockStop(index=self._block_index)]

        if kind == EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA)
            if self._item_type != ITEM_TYPE_REASONING:
                raise ValueError(
                    "responses: response.reasoning_text.delta on non-reasoning item"
                )
            content_index = self._event_index(ev, "content_index")
            if self._skipped_item or self._skipped_part:
                if (
                    self._open_skipped_member != "content"
                    or content_index != self._content_index
                ):
                    raise ValueError(
                        f"responses: reasoning_text.delta content_index {content_index} does not match the skipped part"
                    )
                return []
            if (
                not self._block_open
                or self._active_member != "content"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: reasoning_text.delta does not match the open content part"
                )
            if self._text_done:
                raise ValueError(
                    "responses: reasoning_text.delta after reasoning_text.done"
                )
            delta = str(ev.get("delta", ""))
            self._append_reasoning_part_text(
                self._output_index, content_index, "content", delta
            )
            return [
                ContentBlockDelta(
                    index=self._block_index,
                    delta=ThinkingDelta(text=delta),
                )
            ]

        if kind == EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE)
            if self._item_type != ITEM_TYPE_REASONING:
                raise ValueError(
                    "responses: response.reasoning_text.done on non-reasoning item"
                )
            content_index = self._event_index(ev, "content_index")
            if self._skipped_item or self._skipped_part:
                if (
                    self._open_skipped_member != "content"
                    or content_index != self._content_index
                ):
                    raise ValueError(
                        f"responses: reasoning_text.done content_index {content_index} does not match the skipped part"
                    )
                return []
            if (
                not self._block_open
                or self._active_member != "content"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: reasoning_text.done does not match the open content part"
                )
            if self._text_done:
                raise ValueError("responses: duplicate reasoning_text.done")
            expected = self._reasoning_part_text(
                self._output_index, content_index, "content"
            )
            if expected is not None and str(ev.get("text", "")) != expected:
                raise ValueError(
                    "responses: reasoning_text.done text does not match the streamed reasoning content"
                )
            self._text_done = True
            return []

        if kind == EVENT_TYPE_RESPONSE_CONTENT_PART_DONE:
            self._require_active_item(ev, EVENT_TYPE_RESPONSE_CONTENT_PART_DONE)
            if self._function_call is not None:
                raise ValueError("responses: response.content_part.done on function_call item")
            part = ev.get("part")
            if not isinstance(part, dict):
                raise ValueError("responses: response.content_part.done without part")
            content_index = self._event_index(ev, "content_index")
            if self._skipped_part:
                if self._open_skipped_member != "content":
                    raise ValueError(
                        "responses: content_part.done does not match the open content part"
                    )
                if content_index != self._content_index:
                    raise ValueError(
                        f"responses: content_part.done content_index {content_index} does not match the skipped part"
                    )
                self._skipped_part = False
                self._open_skipped_member = ""
                return []
            if (
                not self._block_open
                or self._active_member != "content"
                or content_index != self._content_index
            ):
                raise ValueError(
                    "responses: content_part.done does not match the open content part"
                )
            if not self._text_done:
                if self._item_type == ITEM_TYPE_REASONING:
                    raise ValueError(
                        "responses: content_part.done before reasoning_text.done"
                    )
                raise ValueError("responses: content_part.done before output_text.done")
            if self._item_type == ITEM_TYPE_REASONING:
                expected = self._reasoning_part_text(
                    self._output_index, content_index, "content"
                )
                if expected is not None and part.get("text", "") != expected:
                    raise ValueError(
                        "responses: content_part.done part text does not match the streamed reasoning content"
                    )
            self._block_open = False
            return [ContentBlockStop(index=self._block_index)]

        if kind == EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE:
            self._require_started(EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE)
            output_index = self._event_index(ev, "output_index")
            if not self._item_open or output_index != self._output_index:
                raise ValueError(
                    "responses: response.output_item.done does not match the open item"
                )
            item = ev.get("item")
            if not isinstance(item, dict):
                raise ValueError(
                    "responses: response.output_item.done does not match the open item"
                )
            if item.get("id") != self._item_id or item.get("type") != self._item_type:
                raise ValueError(
                    "responses: response.output_item.done does not match the open item"
                )
            if (
                self._skipped_item
                and self._item_type == ITEM_TYPE_FUNCTION_CALL_OUTPUT
                and item.get("call_id") != self._skipped_call_id
            ):
                raise ValueError(
                    "responses: response.output_item.done does not match the active function_call_output"
                )
            if self._block_open or self._skipped_part:
                raise ValueError(
                    "responses: response.output_item.done with a content part still open"
                )

            events: list[Event] = []
            if self._apply_patch_call is not None:
                ap = self._apply_patch_call
                self._apply_patch_call = None
                if item.get("call_id") != ap.call_id:
                    raise ValueError("responses: output_item.done call_id does not match active apply_patch_call")
                status, s_loss = decode_apply_patch_call_status(item.get("status"), f"output[{output_index}]")
                op, op_loss = decode_apply_patch_operation(item.get("operation"), f"output[{output_index}].operation")
                if s_loss is not None or op_loss is not None:
                    if s_loss is not None:
                        self._losses.append(s_loss)
                    if op_loss is not None:
                        self._losses.append(op_loss)
                else:
                    idx = self._next_block_index
                    self._next_block_index += 1
                    events.append(ContentBlockStart(index=idx, block=ApplyPatchToolUseBlock(id=ap.call_id, status=status, operation=op)))
                    events.append(ContentBlockStop(index=idx))
                    self._tool_use_seen = True
                self._completed_items[item.get("id", "")] = item

            if self._apply_patch_result is not None:
                apr = self._apply_patch_result
                self._apply_patch_result = None
                if item.get("call_id") != apr.call_id:
                    raise ValueError("responses: output_item.done call_id does not match active apply_patch_call_output")
                status, s_loss = decode_apply_patch_result_status(item.get("status"), f"output[{output_index}]")
                out = item.get("output")
                if out is not None and not isinstance(out, str):
                    raise ValueError("responses: apply_patch_call_output output must be a string")
                if s_loss is not None:
                    self._losses.append(s_loss)
                else:
                    idx = self._next_block_index
                    self._next_block_index += 1
                    events.append(ContentBlockStart(index=idx, block=ApplyPatchToolResultBlock(tool_use_id=apr.call_id, status=status, output=out)))
                    events.append(ContentBlockStop(index=idx))
                self._completed_items[item.get("id", "")] = item

            if self._function_call is not None:
                fc = self._function_call
                self._function_call = None
                joined = "".join(fc.fragments)
                raw_name = item.get("name", "")
                ns = item.get("namespace", "")
                full_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
                name_matches = item.get("name") == fc.name or full_name == fc.name or fc.name.endswith("." + raw_name)
                if (
                    item.get("call_id") != fc.call_id
                    or not name_matches
                    or item.get("arguments") != joined
                ):
                    raise ValueError(
                        "responses: response.output_item.done does not match the active function call"
                    )
                idx = self._next_block_index
                self._next_block_index += 1
                events.append(
                    ContentBlockStart(
                        index=idx,
                        block=ToolUseBlock(
                            id=fc.call_id,
                            name=fc.name,
                            input=joined,
                        ),
                    )
                )
                for frag in fc.fragments:
                    events.append(
                        ContentBlockDelta(
                            index=idx,
                            delta=InputJsonDelta(partial_json=frag),
                        )
                    )
                events.append(ContentBlockStop(index=idx))
                self._tool_use_seen = True

            if self._custom_tool_call is not None:
                cc = self._custom_tool_call
                raw_name = item.get("name", "")
                ns = item.get("namespace", "")
                full_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
                name_matches = item.get("name") == cc.name or full_name == cc.name or cc.name.endswith("." + raw_name)
                if item.get("call_id") != cc.call_id or not name_matches:
                    raise ValueError("responses: output_item.done does not match the active custom_tool_call")
                final_input = item.get("input")
                if not isinstance(final_input, str):
                    raise ValueError("responses: custom_tool_call output_item.done requires string input")
                if any(snapshot != final_input for snapshot in cc.snapshots):
                    raise ValueError("responses: conflicting custom_tool_call input snapshots")
                if cc.fragments:
                    if "".join(cc.fragments) != final_input:
                        raise ValueError("responses: custom_tool_call deltas do not match the final input snapshot")
                    fragments = cc.fragments
                else:
                    fragments = [final_input]
                idx = self._next_block_index
                self._next_block_index += 1
                events.append(ContentBlockStart(index=idx, block=CustomToolUseBlock(id=cc.call_id, name=cc.name, input=final_input)))
                events.extend(ContentBlockDelta(index=idx, delta=CustomToolInputDelta(text=part)) for part in fragments)
                events.append(ContentBlockStop(index=idx))
                self._custom_tool_call = None
                self._tool_use_seen = True

            if self._item_type == ITEM_TYPE_MESSAGE:
                state = self._phase_state(output_index)
                phase_raw = item.get("phase")
                if phase_raw is None:
                    if state.set:
                        raise ValueError(
                            f"responses: response.output_item.done message phase is absent but output_item.added had {state.phase!r}"
                        )
                else:
                    phase, phase_losses = decode_message_phase(
                        phase_raw, f"output[{output_index}]"
                    )
                    if phase_losses and not state.unknown_reported:
                        self._losses.extend(phase_losses)
                        state.unknown_reported = True
                    if phase:
                        if state.set:
                            if state.phase != phase:
                                raise ValueError(
                                    f"responses: response.output_item.done message phase {phase!r} does not match {state.phase!r}"
                                )
                        else:
                            if not state.late_reported:
                                self._losses.append(
                                    loss(
                                        f"output[{output_index}].phase",
                                        "phase",
                                        LOSS_UNSUPPORTED_SEMANTIC,
                                        "Responses message phase arrived after content blocks were emitted",
                                    )
                                )
                                state.late_reported = True
                            state.phase = phase
                            state.set = True
                            self._item_phase = phase
                self._set_phase_state(output_index, state)

            if self._item_type == ITEM_TYPE_REASONING:
                snapshot_losses, pending_parts = self._inspect_reasoning_snapshot(
                    item,
                    output_index,
                    f"output[{output_index}]",
                    "output item snapshot",
                )
                self._losses.extend(snapshot_losses)
                for pending_part in pending_parts:
                    self._add_skipped_part_record(
                        pending_part.output_index,
                        pending_part.member,
                        pending_part.index,
                        pending_part.part_type,
                    )
                if (
                    isinstance(item.get("summary"), list)
                    and len(item["summary"]) > 0
                ) or (
                    isinstance(item.get("content"), list)
                    and len(item["content"]) > 0
                ):
                    self._reasoning_parts_seen = True
                cipher = item.get("encrypted_content")
                if cipher is not None and not isinstance(cipher, str):
                    raise ValueError("responses: output_item.done encrypted_content must be a string")
                if isinstance(cipher, str) and cipher:
                    idx = self._next_block_index
                    self._next_block_index += 1
                    events.append(ContentBlockStart(index=idx, block=EncryptedContentBlock(data=cipher)))
                    events.append(ContentBlockStop(index=idx))
                elif not self._reasoning_parts_seen:
                    # No summary/content part and no ciphertext: the same loss as the
                    # non-streaming response (spec/11 N-R-13, spec/20 N-S-11).
                    self._losses.append(
                        loss(
                            f"output[{output_index}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "Responses reasoning output item with empty summary carries no convertible content",
                        )
                    )
            if self._item_type == "compaction":
                cipher = item.get("encrypted_content")
                if not isinstance(cipher, str) or not cipher:
                    raise ValueError("responses: compaction item encrypted_content is required")
                ident = item.get("id", "")
                created = item.get("created_by", "")
                if not isinstance(ident, str) or not isinstance(created, str):
                    raise ValueError("responses: compaction id and created_by must be strings")
                idx = self._next_block_index
                self._next_block_index += 1
                events.append(ContentBlockStart(index=idx, block=CompactionItemBlock(encrypted_content=cipher, id=ident, created_by=created)))
                events.append(ContentBlockStop(index=idx))
            if self._item_type == "web_search_call":
                from oxa.ir.web_search import inspect_web_search, validate_web_search_extra
                item_id = item.get("id", "")
                status = item.get("status", "")
                action = item.get("action", {})
                extra = {k: v for k, v in item.items() if k not in ("type", "id", "status", "action")}
                validate_web_search_extra(extra)
                call_losses = inspect_web_search(item_id, status, action, f"output[{output_index}]")
                self._losses.extend(call_losses)
                idx = self._next_block_index
                self._next_block_index += 1
                events.append(ContentBlockStart(index=idx, block=WebSearchCallBlock(id=item_id, status=status, action=action, extra=extra)))
                events.append(ContentBlockStop(index=idx))

            self._item_open = False
            self._item_type = ""
            self._item_id = ""
            self._skipped_call_id = ""
            self._skipped_item = False
            self._next_content_index = 0
            self._next_summary_index = 0
            self._reasoning_parts_seen = False
            self._active_member = ""
            self._item_phase = ""
            self._function_call = None
            self._custom_tool_call = None
            self._apply_patch_call = None
            self._apply_patch_result = None
            return events

        if kind in (
            EVENT_TYPE_RESPONSE_COMPLETED,
            EVENT_TYPE_RESPONSE_INCOMPLETE,
            EVENT_TYPE_RESPONSE_FAILED,
        ):
            self._require_started(kind)
            if self._item_open or self._block_open or self._skipped_part:
                raise ValueError(f"responses: {kind} before output lifecycle completed")
            response = ev.get("response")
            if not isinstance(response, dict):
                raise ValueError(f"responses: {kind} without response")

            if self._terminal_facts:
                expected_status = {
                    EVENT_TYPE_RESPONSE_COMPLETED: "completed",
                    EVENT_TYPE_RESPONSE_INCOMPLETE: "incomplete",
                    EVENT_TYPE_RESPONSE_FAILED: "failed",
                }[kind]
                actual_status = response.get("status")
                if actual_status != expected_status:
                    raise ValueError(
                        f"responses: {kind} carries status {actual_status!r}, want {expected_status!r}"
                    )

            for item in response.get("output", []):
                if not isinstance(item, dict):
                    continue
                itype = item.get("type")
                if itype in ("apply_patch_call", "apply_patch_call_output"):
                    prior = self._completed_items.get(item.get("id", ""))
                    if prior is None or item.get("call_id") != prior.get("call_id") or item.get("status") != prior.get("status"):
                        raise ValueError("responses: terminal apply patch snapshot mismatch")
                    if itype == "apply_patch_call":
                        op1 = item.get("operation")
                        op2 = prior.get("operation")
                        if not isinstance(op1, dict) or not isinstance(op2, dict) or op1.get("type") != op2.get("type"):
                            raise ValueError("responses: terminal apply patch operation mismatch")
                        if op1.get("type") not in ("create_file", "update_file", "delete_file"):
                            if op1 != op2:
                                raise ValueError("responses: terminal apply patch operation mismatch")
                        else:
                            if op1.get("path") != op2.get("path"):
                                raise ValueError("responses: terminal apply patch operation mismatch")
                            if op1.get("type") != "delete_file" and op1.get("diff") != op2.get("diff"):
                                raise ValueError("responses: terminal apply patch operation mismatch")
                    else:
                        if item.get("output") != prior.get("output"):
                            raise ValueError("responses: terminal apply patch output mismatch")

            phase_losses = self._terminal_message_phase_losses(response)
            reasoning_losses, pending_reasoning_parts = (
                self._terminal_reasoning_part_losses(response)
            )
            stop, status_losses = decode_status(response, self._tool_use_seen, "response.")

            snapshot_refusal = False
            if self._terminal_facts:
                for item in response.get("output", []):
                    if isinstance(item, dict) and item.get("type") == ITEM_TYPE_MESSAGE:
                        for part in item.get("content", []) or []:
                            if isinstance(part, dict) and part.get("type") == "refusal":
                                snapshot_refusal = True
                if (self._refusal_seen or snapshot_refusal) and response.get("error") is None:
                    stop = STOP_REFUSAL

            usage = decode_usage(response.get("usage"))
            losses = list(phase_losses)
            losses.extend(reasoning_losses)
            losses.extend(status_losses)
            # The terminal state and its losses commit only after the usage
            # payload validates, so a rejected event can be retried.
            for pending_part in pending_reasoning_parts:
                self._add_skipped_part_record(
                    pending_part.output_index,
                    pending_part.member,
                    pending_part.index,
                    pending_part.part_type,
                )
            self._losses.extend(losses)
            self._refusal_seen = self._refusal_seen or snapshot_refusal
            self._terminal = derive_terminal(response, stop) if self._terminal_facts else None
            self._terminated = True
            return [
                MessageDelta(stop_reason=stop, usage=usage, terminal=self._terminal),
                MessageDone(),
            ]

        # Unknown event types: absorb identity-matching descendants of an
        # active skipped unit (N-S-3); validate identity against the open
        # supported unit otherwise; always keep at most one loss per event.
        has_identity = "output_index" in ev or "item_id" in ev or "content_index" in ev
        if self._skipped_item or self._skipped_part:
            if has_identity:
                self._require_active_item(ev, kind)
                if self._skipped_part and not self._skipped_item:
                    content_index = self._event_index(ev, "content_index")
                    if content_index != self._content_index:
                        raise ValueError(
                            f"responses: {kind} content_index {content_index} does not match the skipped part"
                        )
                return []
        elif has_identity:
            self._require_active_item(ev, kind)
            if self._block_open:
                content_index = self._event_index(ev, "content_index")
                if content_index != self._content_index:
                    raise ValueError(
                        f"responses: {kind} content_index {content_index} does not match the open content part"
                    )
            elif "content_index" in ev:
                raise ValueError(f"responses: {kind} has no open content part")
        self._losses.append(
            loss(
                "type",
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Responses stream event type {kind!r} is not decoded in the Responses stream profile",
            )
        )
        return []

    def flush(self) -> list[Event]:
        if self._flushed:
            raise ValueError("responses: stream flushed twice")
        if not self._terminated:
            raise ValueError("responses: stream ended without a terminal response event")
        self._flushed = True
        return []

    def _require_started(self, event_type: str) -> None:
        if not self._started:
            raise ValueError(f"responses: {event_type} before response.created")

    @staticmethod
    def _event_index(ev: dict[str, Any], name: str) -> int:
        """Reads a lifecycle index; a non-integer value is a type violation."""
        value = ev.get(name, -1)
        if not isinstance(value, int) or isinstance(value, bool):
            raise ValueError(f"responses: {name} must be an integer")
        return value

    def _require_active_item(self, ev: dict[str, Any], event_type: str) -> None:
        if not self._started:
            raise ValueError(f"responses: {event_type} before response.created")
        out_idx = ev.get("output_index", -1)
        if not isinstance(out_idx, int) or isinstance(out_idx, bool):
            raise ValueError("responses: output_index must be an integer")
        item_id = ev.get("item_id", "")
        if not self._item_open or out_idx != self._output_index or item_id != self._item_id:
            raise ValueError(f"responses: {event_type} does not match the open output item")

    def _require_custom_tool_call(self, ev: dict[str, Any], event_type: str) -> None:
        self._require_active_item(ev, event_type)
        if self._custom_tool_call is None:
            raise ValueError(f"responses: {event_type} without an active custom_tool_call item")

    def _require_function_call(self, ev: dict[str, Any], event_type: str) -> None:
        self._require_active_item(ev, event_type)
        if self._function_call is None:
            raise ValueError(f"responses: {event_type} without an active function_call item")

    def _unsupported_item_loss(self, output_index: int, item_type: str) -> Loss:
        if item_type == ITEM_TYPE_FUNCTION_CALL_OUTPUT:
            detail = (
                "N-S-10: Responses function_call_output has no supported IR block mapping; "
                "response.output_item.done completes and is absorbed for this item-only lifecycle vector"
            )
        else:
            detail = f"Responses streaming output item type {item_type!r} is not decoded"
        return loss(f"output[{output_index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, detail)
