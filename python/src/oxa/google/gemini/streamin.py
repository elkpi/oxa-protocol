"""Gemini stream chunks → IR events (spec/18 §7, N-S-12)."""

from __future__ import annotations

import copy
import json
from dataclasses import dataclass
from typing import Any

from oxa._wire import RawDocument
from oxa.google.gemini.citations import (
    ABSENT,
    CitationPart,
    PendingCitationMetadata,
    extract_web_citations,
)
from oxa.google.gemini.decode import (
    DEFAULT_TOOL_ID_PREFIX,
    FILTER_FINISH_REASONS,
    _GeminiError,
    _decode_usage,
    _validate_candidate_fields,
)
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    Event,
    InputJsonDelta,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    SignatureBinding,
    SignatureCollector,
    SignatureDelta,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    ToolUseBlock,
    Usage,
    WebCitation,
)
from oxa.modelmap import Table

FILTER = frozenset(FILTER_FINISH_REASONS)


class GeminiStreamError(ValueError):
    pass


@dataclass(slots=True)
class _GeminiSnapshot:
    """Lengths of the append-only feed state; keys added to the tracked sets
    during this chunk are recorded on the decoder and removed on rollback."""
    id: str
    model: str
    started: bool
    done: bool
    next_index: int
    open_index: int
    open_kind: str
    buffered_len: int
    losses_len: int
    usage: Usage
    pending_metadata_len: int
    text_block_seen: bool
    stream_text_len: int


class StreamDecoder:
    """Incrementally converts Gemini response chunks into ordered IR events."""

    def __init__(
        self,
        table: Table | None = None,
        *,
        signature_bindings: bool = False,
        citations: bool = False,
    ) -> None:
        self._table = table
        self._citations = citations
        self._id = ""
        self._model = ""
        self._started = False
        self._done = False
        self._flushed = False
        self._next_index = 0
        self._open_index = -1
        self._open_kind = ""
        self._buffered: list[tuple[str, str, str, str]] = []
        self._skipped_calls: set[str] = set()
        self._used_call_ids: set[str] = set()
        self._usage = Usage()
        self._pending_metadata: list[PendingCitationMetadata] = []
        self._text_block_seen = False
        self._stream_text: list[str] = []
        self._losses: list[Loss] = []
        self._loss_seen: set[str] = set()
        self._feed_added_skipped_calls: list[str] = []
        self._feed_added_used_call_ids: list[str] = []
        self._feed_added_loss_seen: list[str] = []
        self._snapshot_state = _GeminiSnapshot(
            id="",
            model="",
            started=False,
            done=False,
            next_index=0,
            open_index=-1,
            open_kind="",
            buffered_len=0,
            losses_len=0,
            usage=self._usage,
            pending_metadata_len=0,
            text_block_seen=False,
            stream_text_len=0,
        )
        self._signature_collector = (
            SignatureCollector(SIGNATURE_ORIGIN_GENERATE_CONTENT)
            if signature_bindings
            else None
        )

    def losses(self) -> list[Loss]:
        return list(self._losses)

    def signature_bindings(self) -> list[SignatureBinding]:
        if self._signature_collector is None:
            return []
        return self._signature_collector.bindings()

    def feed_json(self, raw_text: str) -> list[Event]:
        document = RawDocument(raw_text)
        return self._feed_document(document.data, document)

    def _snapshot(self) -> _GeminiSnapshot:
        snapshot = self._snapshot_state
        snapshot.id = self._id
        snapshot.model = self._model
        snapshot.started = self._started
        snapshot.done = self._done
        snapshot.next_index = self._next_index
        snapshot.open_index = self._open_index
        snapshot.open_kind = self._open_kind
        snapshot.buffered_len = len(self._buffered)
        snapshot.losses_len = len(self._losses)
        snapshot.usage = self._usage
        snapshot.pending_metadata_len = len(self._pending_metadata)
        snapshot.text_block_seen = self._text_block_seen
        snapshot.stream_text_len = len(self._stream_text)
        return snapshot

    def _reset_feed_additions(self) -> None:
        self._feed_added_skipped_calls.clear()
        self._feed_added_used_call_ids.clear()
        self._feed_added_loss_seen.clear()

    def _restore(self, snapshot: _GeminiSnapshot) -> None:
        self._id = snapshot.id
        self._model = snapshot.model
        self._started = snapshot.started
        self._done = snapshot.done
        self._next_index = snapshot.next_index
        self._open_index = snapshot.open_index
        self._open_kind = snapshot.open_kind
        del self._buffered[snapshot.buffered_len:]
        del self._losses[snapshot.losses_len:]
        self._skipped_calls.difference_update(self._feed_added_skipped_calls)
        self._used_call_ids.difference_update(self._feed_added_used_call_ids)
        self._loss_seen.difference_update(self._feed_added_loss_seen)
        self._reset_feed_additions()
        self._usage = snapshot.usage
        del self._pending_metadata[snapshot.pending_metadata_len:]
        self._text_block_seen = snapshot.text_block_seen
        del self._stream_text[snapshot.stream_text_len:]

    def feed(self, chunk: dict[str, Any], raw_text: str = "") -> list[Event]:
        """Pushes one parsed chunk. A failed chunk commits nothing so the
        caller can correct and retry (spec/20 §2.6)."""
        document = RawDocument(raw_text) if raw_text else None
        return self._feed_document(chunk, document)

    def _feed_document(
        self, chunk: dict[str, Any], document: RawDocument | None
    ) -> list[Event]:
        snapshot = self._snapshot()
        try:
            events = self._feed(chunk, document)
        except Exception:
            self._restore(snapshot)
            raise
        self._reset_feed_additions()
        if self._signature_collector is not None:
            self._signature_collector.observe(events)
        return events

    def _feed(
        self, chunk: dict[str, Any], document: RawDocument | None
    ) -> list[Event]:
        if self._done:
            raise GeminiStreamError("gemini: chunk after message_done")
        if self._flushed:
            raise GeminiStreamError("gemini: chunk after flush")
        response_id = _string(chunk.get("responseId", ""), "responseId")
        model_version = _string(chunk.get("modelVersion", ""), "modelVersion")
        mapped_model = (
            self._table.map(model_version) if self._table is not None else model_version
        )
        if self._started and (response_id != self._id or mapped_model != self._model):
            raise GeminiStreamError("gemini: chunk identity changed")
        usage_update: Usage | None = None
        usage_losses: list[Loss] = []
        usage_raw = chunk.get("usageMetadata")
        if usage_raw is not None:
            try:
                usage_update = _decode_usage(usage_raw, usage_losses)
            except _GeminiError as exc:
                raise GeminiStreamError(str(exc)) from exc
        # The first chunk and a terminal chunk are transactional; a rejected
        # non-terminal chunk after the first requires the caller to discard the
        # stream (spec/20 §2.2).
        if not self._started or _is_terminal_chunk(chunk):
            starting = not self._started
            next_decoder = self._transaction_copy()
            events = next_decoder._process(
                chunk, usage_update, usage_losses, document
            )
            if starting:
                next_decoder._started = True
                next_decoder._id = response_id
                next_decoder._model = mapped_model
                self.__dict__.update(next_decoder.__dict__)
                return [
                    MessageStart(id=response_id, model=mapped_model),
                    *events,
                ]
            self.__dict__.update(next_decoder.__dict__)
            return events
        return self._process(chunk, usage_update, usage_losses, document)

    def _transaction_copy(self) -> "StreamDecoder":
        clone = StreamDecoder(self._table, citations=self._citations)
        clone._id = self._id
        clone._model = self._model
        clone._started = self._started
        clone._done = self._done
        clone._flushed = self._flushed
        clone._next_index = self._next_index
        clone._open_index = self._open_index
        clone._open_kind = self._open_kind
        clone._buffered = list(self._buffered)
        clone._skipped_calls = set(self._skipped_calls)
        clone._used_call_ids = set(self._used_call_ids)
        clone._usage = self._usage
        clone._pending_metadata = list(self._pending_metadata)
        clone._text_block_seen = self._text_block_seen
        clone._stream_text = list(self._stream_text)
        clone._losses = list(self._losses)
        clone._loss_seen = set(self._loss_seen)
        clone._feed_added_skipped_calls = list(self._feed_added_skipped_calls)
        clone._feed_added_used_call_ids = list(self._feed_added_used_call_ids)
        clone._feed_added_loss_seen = list(self._feed_added_loss_seen)
        clone._signature_collector = self._signature_collector
        return clone

    def _process(
        self,
        chunk: dict[str, Any],
        usage_update: Usage | None,
        usage_losses: list[Loss],
        document: RawDocument | None,
    ) -> list[Event]:
        events: list[Event] = []
        candidates = chunk.get("candidates", [])
        if not isinstance(candidates, list):
            raise GeminiStreamError("gemini: candidates must be an array")
        if not candidates:
            feedback = chunk.get("promptFeedback")
            if isinstance(feedback, dict) and feedback.get("blockReason"):
                if usage_update is not None:
                    self._usage = usage_update
                for usage_loss in usage_losses:
                    self._add(usage_loss)
                self._add(
                    Loss(
                        path="promptFeedback.blockReason",
                        field="blockReason",
                        reason=LOSS_DEGRADED,
                        detail="promptFeedback block reason degrades to refusal",
                    )
                )
                events.extend(self._close_open())
                events.append(
                    MessageDelta(stop_reason=STOP_REFUSAL, usage=self._usage)
                )
                events.append(MessageDone())
                self._done = True
            return events
        if usage_update is not None:
            self._usage = usage_update
        for usage_loss in usage_losses:
            self._add(usage_loss)
        for i in range(1, len(candidates)):
            self._add(
                Loss(
                    path=f"candidates[{i}]",
                    field="type",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail="additional candidates are not represented",
                )
            )
        candidate = _object(candidates[0], "candidates[0]")
        _validate_candidate_fields(candidate, GeminiStreamError)
        if self._citations and (
            "groundingMetadata" in candidate or "citationMetadata" in candidate
        ):
            # The decoder retains metadata across chunks, so it deep-copies
            # the caller's objects: mutating a fed chunk afterwards must not
            # change the collected companion.
            self._pending_metadata.append(
                PendingCitationMetadata(
                    grounding=(
                        copy.deepcopy(candidate["groundingMetadata"])
                        if "groundingMetadata" in candidate
                        else ABSENT
                    ),
                    citation=(
                        copy.deepcopy(candidate["citationMetadata"])
                        if "citationMetadata" in candidate
                        else ABSENT
                    ),
                )
            )
        content = candidate.get("content")
        if content is not None:
            content = _object(content, "candidates[0].content")
            parts = content.get("parts", [])
            if not isinstance(parts, list):
                raise GeminiStreamError("gemini: candidate parts must be an array")
            for j, item in enumerate(parts):
                if not isinstance(item, dict):
                    raise GeminiStreamError(
                        f"gemini: candidates[0].content.parts[{j}] must be an object"
                    )
                if len(item) == 1 and "text" in item and type(item["text"]) is str:
                    self._text_part(item["text"], events)
                    continue
                path = f"candidates[0].content.parts[{j}]"
                self._part(
                    item,
                    path,
                    events,
                    document,
                    ("candidates", 0, "content", "parts", j),
                )
        finish = candidate.get("finishReason")
        if isinstance(finish, str) and finish:
            if finish == "STOP":
                stop = STOP_TOOL_USE if self._buffered else STOP_END_TURN
            elif finish == "MAX_TOKENS":
                stop = STOP_MAX_TOKENS
            elif finish in FILTER or finish.startswith("IMAGE_"):
                stop = STOP_REFUSAL
                self._add(
                    Loss(
                        path="candidates[0].finishReason",
                        field="finishReason",
                        reason=LOSS_DEGRADED,
                        detail=f"filtered finish reason {finish} has no IR equivalent",
                    )
                )
            else:
                stop = STOP_OTHER
                self._add(
                    Loss(
                        path="candidates[0].finishReason",
                        field="finishReason",
                        reason=LOSS_UNMAPPED_VALUE,
                        detail=f"unmapped finish reason {finish}",
                    )
                )
            citations: list[WebCitation] = []
            if self._citations:
                parts: list[CitationPart] = []
                if (
                    self._text_block_seen
                    and self._next_index == 1
                    and not self._buffered
                ):
                    parts.append(
                        CitationPart(
                            block_index=0,
                            text="".join(self._stream_text),
                            is_text=True,
                        )
                    )
                metadata_citations, metadata_losses = extract_web_citations(
                    self._pending_metadata, parts
                )
                for loss in metadata_losses:
                    self._add(loss)
                citations = metadata_citations
            events.extend(self._close_open())
            events.extend(self._replay_calls())
            events.append(
                MessageDelta(
                    stop_reason=stop,
                    usage=self._usage,
                    citations=tuple(citations) or None,
                )
            )
            events.append(MessageDone())
            self._done = True
        return events

    def _add(self, loss: Loss) -> None:
        key = f"{_dedupe_path(loss.path)}|{loss.field}|{loss.reason}"
        if key in self._loss_seen:
            return
        self._loss_seen.add(key)
        self._feed_added_loss_seen.append(key)
        self._losses.append(loss)

    def _part(
        self,
        part: dict[str, Any],
        path: str,
        events: list[Event],
        document: RawDocument | None,
        token_path: tuple[str | int, ...],
    ) -> None:
        status = part.get("functionCall")
        if status is not None:
            call = _object(status, f"{path}.functionCall")
            extra = set(call) - {"id", "name", "args"}
            key = f'id:{call["id"]}' if call.get("id") else f'name:{call.get("name", "")}'
            if key in self._skipped_calls or extra & {"partialArgs", "willContinue"}:
                if key not in self._skipped_calls:
                    self._skipped_calls.add(key)
                    self._feed_added_skipped_calls.append(key)
                    self._losses.append(
                        Loss(
                            path=path,
                            field="functionCall",
                            reason=LOSS_UNSUPPORTED_SEMANTIC,
                            detail="streamed function call arguments are not supported",
                        )
                    )
                return
            name = _string(call.get("name"), f"{path}.functionCall.name")
            if not name:
                raise GeminiStreamError(f"gemini: {path} functionCall requires a name")
            if "args" in call:
                args = _object(call["args"], f"{path}.functionCall.args")
                input_text = (
                    document.text[
                        document.tokens[token_path + ("functionCall", "args")][0] :
                        document.tokens[token_path + ("functionCall", "args")][1]
                    ]
                    if document is not None
                    and token_path + ("functionCall", "args") in document.tokens
                    else json.dumps(args, ensure_ascii=False, separators=(",", ":"))
                )
            else:
                input_text = "{}"
            call_id = call.get("id")
            if call_id:
                call_id = _string(call_id, f"{path}.functionCall.id")
            else:
                index = token_path[-1]
                call_id = f"{DEFAULT_TOOL_ID_PREFIX}0_{index}"
                suffix = 1
                while call_id in self._used_call_ids:
                    call_id = f"{DEFAULT_TOOL_ID_PREFIX}{suffix}_{index}"
                    suffix += 1
            if call_id in self._used_call_ids:
                raise GeminiStreamError("gemini: duplicate function call id")
            self._used_call_ids.add(call_id)
            self._feed_added_used_call_ids.append(call_id)
            signature = part.get("thoughtSignature")
            self._buffered.append(
                (
                    call_id,
                    name,
                    input_text,
                    signature if isinstance(signature, str) else "",
                )
            )
            return
        if "inlineData" in part or "fileData" in part:
            self._add(
                Loss(
                    path=path,
                    field="type",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail="Gemini part has no supported IR representation",
                )
            )
            return
        if (
            "toolCall" in part
            or "toolResponse" in part
            or "executableCode" in part
            or "codeExecutionResult" in part
        ):
            self._add(
                Loss(
                    path=path,
                    field="type",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail="Gemini server tool history has no IR equivalent",
                )
            )
            return
        if "text" not in part:
            raise GeminiStreamError(f"gemini: {path} carries no content")
        text = _string(part["text"], f"{path}.text")
        thought = part.get("thought") is True
        signature = part.get("thoughtSignature")
        if signature is not None and not isinstance(signature, str):
            raise GeminiStreamError("gemini: invalid thoughtSignature")
        signature = signature or ""
        if text == "" and not signature:
            return
        kind = "thinking" if thought else "text"
        if text == "" and signature and self._open_kind != kind:
            self._add(
                Loss(
                    path=path,
                    field="thoughtSignature",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail="stream part signature has no open block",
                )
            )
            return
        if thought and self._open_kind != "thinking":
            events.extend(self._close_open())
            events.append(
                ContentBlockStart(index=self._next_index, block=ThinkingBlock(thinking=""))
            )
            self._open_kind = "thinking"
            self._open_index = self._next_index
            self._next_index += 1
        if not thought and self._open_kind == "thinking":
            events.extend(self._close_open())
        if not thought and self._open_kind != "text" and (text != "" or signature != ""):
            events.append(
                ContentBlockStart(index=self._next_index, block=TextBlock(text=""))
            )
            self._open_kind = "text"
            self._open_index = self._next_index
            self._next_index += 1
            self._text_block_seen = True
        if text != "":
            delta: Any = (
                ThinkingDelta(text=text) if thought else TextDelta(text=text)
            )
            events.append(ContentBlockDelta(index=self._open_index, delta=delta))
            if not thought and self._citations:
                self._stream_text.append(text)
        if signature != "":
            if self._open_kind == "":
                self._add(
                    Loss(
                        path=path,
                        field="thoughtSignature",
                        reason=LOSS_UNSUPPORTED_SEMANTIC,
                        detail="stream part signature has no open block",
                    )
                )
                return
            events.append(
                ContentBlockDelta(
                    index=self._open_index, delta=SignatureDelta(signature=signature)
                )
            )
            events.extend(self._close_open())

    def _text_part(self, text: str, events: list[Event]) -> None:
        if text == "":
            return
        if self._open_kind == "thinking":
            events.append(ContentBlockStop(index=self._open_index))
            self._open_kind = ""
        if self._open_kind != "text":
            events.append(
                ContentBlockStart(index=self._next_index, block=TextBlock(text=""))
            )
            self._open_kind = "text"
            self._open_index = self._next_index
            self._next_index += 1
            self._text_block_seen = True
        events.append(
            ContentBlockDelta(index=self._open_index, delta=TextDelta(text=text))
        )
        if self._citations:
            self._stream_text.append(text)

    def _close_open(self) -> list[Event]:
        if self._open_kind == "":
            return []
        self._open_kind = ""
        return [ContentBlockStop(index=self._open_index)]

    def _replay_calls(self) -> list[Event]:
        events: list[Event] = []
        for call_id, name, input_text, signature in self._buffered:
            block = ToolUseBlock(
                id=call_id,
                name=name,
                input=input_text,
                signature=signature or None,
            )
            events.append(ContentBlockStart(index=self._next_index, block=block))
            if input_text and input_text != "{}":
                events.append(
                    ContentBlockDelta(
                        index=self._next_index, delta=InputJsonDelta(partial_json=input_text)
                    )
                )
            events.append(ContentBlockStop(index=self._next_index))
            self._next_index += 1
        self._buffered = []
        return events

    def flush(self) -> list[Event]:
        if self._flushed:
            raise GeminiStreamError("gemini: flush called twice")
        self._flushed = True
        if not self._done:
            raise GeminiStreamError("gemini: stream ended without a terminal finishReason")
        return []


def _is_terminal_chunk(chunk: dict[str, Any]) -> bool:
    candidates = chunk.get("candidates")
    if not isinstance(candidates, list) or not candidates:
        feedback = chunk.get("promptFeedback")
        return isinstance(feedback, dict) and bool(feedback.get("blockReason"))
    candidate = candidates[0]
    return isinstance(candidate, dict) and bool(candidate.get("finishReason"))


def _dedupe_path(path: str) -> str:
    segments = []
    for segment in path.replace("]", "[").split("["):
        if segment.isdigit():
            segments.append("[]")
        else:
            segments.append(segment)
    return "".join(segments)


def _object(value: Any, path: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise GeminiStreamError(f"gemini: {path} must be an object")
    return value


def _string(value: Any, path: str) -> str:
    if not isinstance(value, str):
        raise GeminiStreamError(f"gemini: {path} must be a string")
    return value
