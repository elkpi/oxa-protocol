from __future__ import annotations

import json
import re
from collections.abc import Iterator, Mapping
from functools import wraps
from json.decoder import scanstring
from typing import Any, Literal

from oxa.ir import Loss
from oxa.ir.constants import LOSS_UNMAPPED_STANDARD_FIELD
from oxa._wire_fields import PROFILES


def _reject_constant(value: str) -> None:
    raise ValueError(f"invalid JSON constant: {value}")


def _reject_duplicate_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"duplicate object key: {key}")
        result[key] = value
    return result


def reject_duplicate_keys(raw_text: str) -> None:
    json.loads(raw_text, object_pairs_hook=_reject_duplicate_keys)


_STRICT_DECODER = json.JSONDecoder(
    object_pairs_hook=_reject_duplicate_keys,
    parse_constant=_reject_constant,
)


_PATH_PART_RE = re.compile(r'([^\.\[\]]+)|\[(\d+)\]')


def parse_path(path: str) -> tuple[str | int, ...]:
    if not path:
        return ()
    parts: list[str | int] = []
    for match in _PATH_PART_RE.finditer(path):
        key, idx = match.groups()
        if key is not None:
            parts.append(key)
        else:
            parts.append(int(idx))
    return tuple(parts)


def format_path(path: tuple[str | int, ...]) -> str:
    res: list[str] = []
    for part in path:
        if isinstance(part, int):
            res.append(f"[{part}]")
        else:
            if res:
                res.append(f".{part}")
            else:
                res.append(part)
    return "".join(res)


class RawDocument:
    _decoder = json.JSONDecoder(parse_constant=_reject_constant)

    def __init__(self, text: str):
        self.text = text
        self.decoder = self._decoder
        try:
            self.data = _STRICT_DECODER.decode(text)
        except ValueError as exc:
            # A duplicate key must keep winning over a later or earlier
            # non-standard constant, as it did when duplicate rejection ran
            # as a separate pass before parsing.
            if str(exc).startswith("invalid JSON constant:"):
                reject_duplicate_keys(text)
            raise
        self._tokens: dict[tuple[str | int, ...], tuple[int, int]] | None = None
        self._key_positions: dict[tuple[str | int, ...], int] | None = None

    @property
    def tokens(self) -> dict[tuple[str | int, ...], tuple[int, int]]:
        if self._tokens is None or self._key_positions is None:
            self._locate()
        assert self._tokens is not None
        return self._tokens

    @property
    def key_positions(self) -> dict[tuple[str | int, ...], int]:
        if self._tokens is None or self._key_positions is None:
            self._locate()
        assert self._key_positions is not None
        return self._key_positions

    def _space(self, position: int) -> int:
        while position < len(self.text) and self.text[position] in " \t\r\n":
            position += 1
        return position

    def _locate(self) -> None:
        text = self.text
        tokens: dict[tuple[str | int, ...], tuple[int, int]] = {}
        key_positions: dict[tuple[str | int, ...], int] = {}
        n = len(text)
        scan = scanstring
        pos = 0
        while pos < n and text[pos] <= " ":
            pos += 1
        # Each frame is [container path, start offset, is_object, next index].
        stack: list[list[Any]] = []
        path: tuple[str | int, ...] = ()
        while True:
            start = pos
            token = text[pos]
            if token == "{" or token == "[":
                is_object = token == "{"
                stack.append([path, start, is_object, 1])
                pos += 1
                while pos < n and text[pos] <= " ":
                    pos += 1
                if is_object:
                    if text[pos] == "}":
                        end = pos + 1
                        frame = stack.pop()
                        tokens[frame[0]] = (frame[1], end)
                        path = frame[0]
                        pos = end
                    else:
                        key_start = pos
                        key, pos = scan(text, pos + 1)
                        child = path + (key,)
                        key_positions[child] = key_start
                        while pos < n and text[pos] <= " ":
                            pos += 1
                        pos += 1  # colon
                        while pos < n and text[pos] <= " ":
                            pos += 1
                        path = child
                        continue
                else:
                    if text[pos] == "]":
                        end = pos + 1
                        frame = stack.pop()
                        tokens[frame[0]] = (frame[1], end)
                        path = frame[0]
                        pos = end
                    else:
                        path = path + (0,)
                        continue
            elif token == '"':
                _, end = scan(text, pos + 1)
                tokens[path] = (start, end)
                pos = end
            else:
                end = pos
                while end < n:
                    ch = text[end]
                    if ch <= " " or ch == "," or ch == "}" or ch == "]":
                        break
                    end += 1
                tokens[path] = (start, end)
                pos = end
            while stack:
                frame = stack[-1]
                while pos < n and text[pos] <= " ":
                    pos += 1
                if text[pos] == ",":
                    pos += 1
                    while pos < n and text[pos] <= " ":
                        pos += 1
                    if frame[2]:
                        key_start = pos
                        key, pos = scan(text, pos + 1)
                        child = frame[0] + (key,)
                        key_positions[child] = key_start
                        while pos < n and text[pos] <= " ":
                            pos += 1
                        pos += 1  # colon
                        while pos < n and text[pos] <= " ":
                            pos += 1
                        path = child
                    else:
                        index = frame[3]
                        frame[3] = index + 1
                        path = frame[0] + (index,)
                    break
                top = stack.pop()
                end = pos + 1
                tokens[top[0]] = (top[1], end)
                path = top[0]
                pos = end
            if not stack:
                self._tokens = tokens
                self._key_positions = key_positions
                return

    def field(self, path: str | tuple[str | int, ...]) -> str | None:
        p = path if isinstance(path, tuple) else parse_path(path)
        token = self.tokens.get(p)
        return None if token is None else self.text[token[0]:token[1]]


class _DocumentPositions(Mapping[tuple[str | int, ...], int]):
    """Source-ordering view over a RawDocument without materializing a map."""

    __slots__ = ("_document",)

    def __init__(self, document: RawDocument) -> None:
        self._document = document

    def __contains__(self, key: object) -> bool:
        if not isinstance(key, tuple):
            return False
        return key in self._document.key_positions or key in self._document.tokens

    def __getitem__(self, key: tuple[str | int, ...]) -> int:
        key_positions = self._document.key_positions
        if key in key_positions:
            return key_positions[key]
        token = self._document.tokens.get(key)
        if token is None:
            raise KeyError(key)
        return token[0]

    def get(self, key: tuple[str | int, ...], default: Any = None) -> Any:
        key_positions = self._document.key_positions
        if key in key_positions:
            return key_positions[key]
        token = self._document.tokens.get(key)
        if token is None:
            return default
        return token[0]

    def __iter__(self) -> Iterator[tuple[str | int, ...]]:
        return iter(self._document.key_positions)

    def __len__(self) -> int:
        return len(self._document.key_positions)


CarrierMode = Literal["verbatim", "compact", "value"]
_CARRIER_MODES = ("verbatim", "compact", "value")


def _check_carrier_mode(mode: str) -> None:
    if mode not in _CARRIER_MODES:
        raise ValueError(f"unknown carrier mode {mode!r}")


class RawJSONObject(dict):
    """A parsed JSON object that remembers its source text so opaque members
    (notably JSON-Schema numbers) survive re-encoding without float rounding.

    `default_mode` is the serialization a default JSON entry writes for this
    carrier, matching what the face released: "verbatim" (its source text),
    "compact" (the whitespace-free form with the source tokens), or "value"
    (the parsed value). A strict entry overrides it and writes "verbatim"
    (spec/24 N-SC-13).
    """

    def __init__(
        self, raw: str, label: str = "JSON object", *, default_mode: CarrierMode = "verbatim"
    ) -> None:
        _check_carrier_mode(default_mode)
        try:
            value = json.loads(raw, parse_constant=_reject_constant)
        except (ValueError, TypeError) as exc:
            raise ValueError(f"{label} must be a JSON object") from exc
        if not isinstance(value, dict):
            raise ValueError(f"{label} must be a JSON object")
        super().__init__(value)
        self.raw = raw.strip()
        self.default_mode = default_mode

    @classmethod
    def _from_parsed(
        cls,
        raw: str,
        value: dict[str, Any],
        default_mode: CarrierMode = "verbatim",
    ) -> "RawJSONObject":
        _check_carrier_mode(default_mode)
        obj = cls.__new__(cls)
        dict.__init__(obj, value)
        obj.raw = raw.strip()
        obj.default_mode = default_mode
        return obj


def dump_json(value: Any, *, verbatim: bool = False) -> str:
    """Serialize JSON, emitting raw-JSON carrier objects per their mode.

    A raw carrier (RawJSONObject, and any subclass of it such as Gemini's
    _RawObject) is re-validated against its value, so an IR edit invalidates
    the retained text instead of emitting a stale value. Each carrier is
    written in its own `default_mode`, the serialization its face released
    (spec/24 §13); `verbatim` forces its source text instead, which the
    strict entries use (spec/24 N-SC-13). A plain dict or an unrelated dict
    subclass is serialized as an ordinary value.
    """
    replacements: list[tuple[tuple, str]] = []

    def prepare(item: Any, path: tuple) -> Any:
        if isinstance(item, RawJSONObject):
            from oxa._raw_schema import _same_value

            if not _same_value(json.loads(item.raw, parse_constant=_reject_constant), dict(item)):
                raise ValueError("raw JSON no longer matches its value")
            mode = "verbatim" if verbatim else item.default_mode
            if mode == "value":
                return {key: prepare(child, path + (key,)) for key, child in item.items()}
            replacements.append((path, item.raw if mode == "verbatim" else compact_json(item.raw)))
            return {}
        if isinstance(item, dict):
            return {key: prepare(child, path + (key,)) for key, child in item.items()}
        if isinstance(item, list):
            return [prepare(child, path + (index,)) for index, child in enumerate(item)]
        return item

    clone = prepare(value, ())
    text = json.dumps(clone, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
    if not replacements:
        return text
    document = RawDocument(text)
    spans: list[tuple[int, int, str]] = []
    for path, raw in replacements:
        token = document.tokens.get(path)
        if token is None:
            raise ValueError("raw JSON path not found in serialized document")
        spans.append((token[0], token[1], raw))
    spans.sort(key=lambda span: span[0], reverse=True)
    chunks: list[str] = []
    cursor = len(text)
    for start, end, raw in spans:
        chunks.append(text[end:cursor])
        chunks.append(raw)
        cursor = start
    chunks.append(text[:cursor])
    chunks.reverse()
    return "".join(chunks)


def compact_json(raw: str) -> str:
    """Remove JSON whitespace outside strings while preserving the source tokens."""
    out: list[str] = []
    in_string = False
    escape = False
    for ch in raw:
        if in_string:
            out.append(ch)
            if escape:
                escape = False
            elif ch == "\\":
                escape = True
            elif ch == '"':
                in_string = False
        else:
            if ch == '"':
                in_string = True
                out.append(ch)
            elif ch not in (" ", "\t", "\n", "\r"):
                out.append(ch)
    return "".join(out)


def raw_field(raw: str | RawDocument, path: str | tuple[str | int, ...]) -> str | None:
    if not raw:
        return None
    document = raw if isinstance(raw, RawDocument) else RawDocument(raw)
    return document.field(path)


_MISSING = object()


def _value_at(data: Any, path: tuple[str | int, ...]) -> Any:
    node = data
    for part in path:
        try:
            node = node[part]
        except (KeyError, IndexError, TypeError):
            return _MISSING
    return node


def bind_raw_object(
    document: RawDocument | None,
    path: str | tuple[str | int, ...],
    value: Any,
    label: str = "JSON object",
    *,
    default_mode: CarrierMode = "verbatim",
) -> Any:
    """Wraps `value` in a RawJSONObject built from its source text at `path`,
    so a re-encode emits the source tokens (spec/01 §3.7.1, spec/24 N-SC-13).

    The caller's `value` is authoritative for the schema language: when the
    source text no longer describes it, the disagreement is a structural error
    (spec/01 §3.7.1), never a silent fall back to the stale text. The source is
    kept verbatim, whitespace included, so an unrewritten schema is written
    exactly as it arrived (spec/24 N-SC-13); `default_mode` records the
    serialization a default JSON entry writes for it (spec/24 §13). A schema
    with no sliced source, or
    a non-object value, is returned as it is: a value built in memory has no
    token spelling to keep.
    """
    if document is None or not isinstance(value, dict):
        return value
    parts = path if isinstance(path, tuple) else parse_path(path)
    source = document.field(parts)
    if source is None:
        return value
    if _value_at(document.data, parts) is value:
        return RawJSONObject._from_parsed(source, value, default_mode=default_mode)
    from oxa._raw_schema import _same_value

    parsed = json.loads(source, parse_constant=_reject_constant)
    if not isinstance(parsed, dict) or not _same_value(parsed, value):
        raise ValueError(f"{label} source no longer matches its value")
    return RawJSONObject._from_parsed(source, parsed, default_mode=default_mode)


def part_source_path(path: str) -> str | None:
    """Map an output item's content or summary member path to its part source path."""
    if not path.startswith("output["):
        return None
    close = path.find("]")
    if close < 0:
        return None
    tail = path[close + 1 :]
    if not (tail.startswith(".content[") or tail.startswith(".summary[")):
        return None
    part_close = tail.find("]")
    if part_close < 0:
        return None
    return "part" + tail[part_close + 1 :]


_EMPTY_DROPPED: frozenset[str] = frozenset()
_EMPTY_LOSSES: list[Loss] = []


def _audit(
    wire: dict[str, Any],
    face: str,
    kind: str,
    document: RawDocument | None,
    existing: list[Loss] | tuple[Loss, ...] = (),
    absorbed_paths: tuple[str, ...] = (),
    shape_overrides: dict[tuple[str | int, ...], str] | None = None,
):
    profile = PROFILES[face]
    losses: list[Loss] = []
    # Without converter losses and with a source document, audited losses can
    # be ordered directly from the document's lazy index; clean events then
    # never materialize position maps or index the raw text at all.
    track_positions = document is None or bool(existing)
    positions: dict[tuple[str | int, ...], int] = {}
    if track_positions and document:
        positions.update(document.key_positions)
    dropped: set[str] | frozenset[str] = _EMPTY_DROPPED
    if existing:
        dropped = {loss.path for loss in existing if loss.reason == "unsupported-semantic"}
        # A parent-level extra_content loss covers the whole extension unit; do
        # not additionally audit its child keys (spec/10 N-CC-18).
        dropped.update(
            f"{loss.path}.extra_content"
            for loss in existing
            if loss.field == "extra_content"
        )
        # A skipped part is carried as the event's `part` member; absorb its
        # children so an unmodeled field inside the dropped unit does not produce
        # a second loss (spec/02 §4, spec/20 N-S-3).
        for path in list(dropped):
            part_source = part_source_path(path)
            if part_source is not None:
                dropped.add(part_source)
    # Chunk array positions of native units already reported unsupported are
    # absorbed too, so their later deltas add no audit losses (spec/20 N-S-10).
    if absorbed_paths:
        if not isinstance(dropped, set):
            dropped = set()
        for path in absorbed_paths:
            dropped.add(path)
            dropped.add(f"{path}.extra_content")
    fallback = 1 << 60

    def visit(value: Any, shape: str, path: tuple[str | int, ...]):
        nonlocal fallback
        if track_positions and path not in positions:
            token = document.tokens.get(path) if document is not None else None
            if token is not None:
                positions[path] = token[0]
            else:
                positions[path] = fallback
                fallback += 1
        if dropped and path and format_path(path) in dropped:
            return
        if not shape:
            return
        if shape == "custom_output":
            if isinstance(value, list):
                for index, child in enumerate(value):
                    visit(child, "custom_output_part", path + (index,))
            return
        if shape.endswith("[]"):
            if isinstance(value, list):
                for index, child in enumerate(value):
                    visit(child, shape[:-2], path + (index,))
            return
        if not isinstance(value, dict):
            return
        if shape == "tool" and face == "anthropic":
            tool_type = value.get("type")
            if isinstance(tool_type, str) and tool_type and tool_type not in ("function", "custom"):
                return
        if shape == "tool" and face == "responses":
            tool_type = value.get("type")
            if isinstance(tool_type, str) and tool_type and tool_type not in ("function", "custom", "apply_patch", "namespace", "toolbox"):
                return
        if shape_overrides is not None:
            shape = shape_overrides.get(path, shape)
        fields = profile.get(shape)
        if not fields:
            return
        if "$tag" in fields:
            tag = value.get(fields["$tag"])
            target = fields["$cases"].get(tag, "") if isinstance(tag, str) else fields.get("$default", "")
            if not target:
                return
            return visit(value, target, path)
        for key, child in value.items():
            if key == "$standard":
                child_path = path + (key,)
                if track_positions and child_path not in positions:
                    positions[child_path] = len(positions)
                # Positional tool-change extras are retained, not dropped.
                if shape == "additional_tools_item":
                    continue
                losses.append(
                    Loss(path=format_path(child_path), field=key, reason="unmapped-field")
                )
                continue
            child_shape = fields.get(key)
            if child_shape is not None:
                if track_positions:
                    child_path = path + (key,)
                    if child_path not in positions:
                        positions[child_path] = len(positions)
                    visit(child, child_shape, child_path)
                elif child_shape and isinstance(child, (dict, list)):
                    visit(child, child_shape, path + (key,))
                continue
            if track_positions:
                child_path = path + (key,)
                if child_path not in positions:
                    positions[child_path] = len(positions)
            if shape != "additional_tools_item":
                reason = (
                    LOSS_UNMAPPED_STANDARD_FIELD
                    if key in fields.get("$standard", ())
                    else "unmapped-field"
                )
                losses.append(
                    Loss(path=format_path(path + (key,)), field=key, reason=reason)
                )

    visit(wire, kind, ())
    if not track_positions and losses:
        assert document is not None
        return losses, _DocumentPositions(document)
    return losses, positions


def _source_path_tuple(
    p_tuple: tuple[str | int, ...],
    positions: Mapping[tuple[str | int, ...], int],
) -> tuple[str | int, ...]:
    if p_tuple in positions:
        return p_tuple
    resp = ("response", *p_tuple)
    if resp in positions:
        return resp
    delta = ("delta", *p_tuple)
    if delta in positions:
        return delta
    if len(p_tuple) >= 2 and p_tuple[0] == "output" and isinstance(p_tuple[1], int):
        tail = p_tuple[2:]
        item = ("item", *tail)
        if item in positions:
            return item
        if len(tail) >= 2 and tail[0] in ("content", "summary") and isinstance(tail[1], int):
            part = ("part", *tail[2:])
            if part in positions:
                return part
    if "content_block" in p_tuple:
        idx = p_tuple.index("content_block")
        block = p_tuple[idx:]
        if block in positions:
            return block
    return p_tuple


def _merge(
    existing: list[Loss],
    audit: list[Loss],
    positions: Mapping[tuple[str | int, ...], int],
) -> list[Loss]:
    seen = {(loss.path, loss.field, loss.reason) for loss in existing}
    combined = list(existing) + [
        loss for loss in audit if (loss.path, loss.field, loss.reason) not in seen
    ]

    def order(loss: Loss) -> int:
        # A root key can itself contain dots and brackets. Match that literal
        # key before parsing the path, so it cannot steal a nested position.
        if loss.path == loss.field:
            literal = (loss.path,)
            if literal in positions:
                return positions[literal]
        p_tuple = parse_path(loss.path)
        if loss.reason != "unsupported-semantic" and loss.field:
            # Peel the full field name before parsing the parent path.
            suffix = "." + loss.field
            if loss.path.endswith(suffix):
                f_tuple = parse_path(loss.path[: -len(suffix)]) + (loss.field,)
            else:
                f_tuple = (
                    p_tuple
                    if (p_tuple and p_tuple[-1] == loss.field)
                    else p_tuple + (loss.field,)
                )
            if f_tuple in positions:
                return positions[f_tuple]
        if p_tuple in positions:
            return positions[p_tuple]
        sp_tuple = _source_path_tuple(p_tuple, positions)
        return positions.get(sp_tuple, 10**9)

    return sorted(combined, key=order)


def audit_decode(face: str, kind: str):
    def decorate(function):
        @wraps(function)
        def convert(wire, raw_text="", table=None):
            if not isinstance(wire, dict):
                raise ValueError(f"{face}: {kind} must be an object")
            document = raw_text if isinstance(raw_text, RawDocument) else RawDocument(raw_text) if raw_text else None
            if document is not None and wire is not document.data:
                # Type-sensitive compare: JSON `true` must not validate against
                # a wire `1` (Python treats True == 1). Imported lazily to keep
                # _wire free of a module-level cycle with _raw_schema.
                from oxa._raw_schema import _same_value

                if not _same_value(document.data, wire):
                    raise ValueError(f"{face}: raw text does not match the input object")
            value, losses = function(wire, document or "", table)
            audited, positions = _audit(wire, face, kind, document, losses)
            if losses or audited:
                return value, _merge(losses, audited, positions)
            return value, []
        return convert
    return decorate


def audit_feed(face: str):
    hooks_by_type: dict[type, tuple[Any, ...]] = {}

    def decorate(function):
        @wraps(function)
        def feed(self, wire, raw_text=""):
            if not isinstance(wire, dict):
                raise ValueError(f"{face}: stream event must be an object")
            document = raw_text if isinstance(raw_text, RawDocument) else RawDocument(raw_text) if raw_text else None
            if document is not None and wire is not document.data:
                from oxa._raw_schema import _same_value

                if not _same_value(document.data, wire):
                    raise ValueError(f"{face}: raw text does not match the input object")
            idx = wire.get("index")
            is_skipped = idx in getattr(self, "_skipped", ()) if idx is not None else False
            before = len(self._losses)
            feed_type = type(self)
            hooks = hooks_by_type.get(feed_type)
            if hooks is None:
                hooks = (
                    getattr(feed_type, "_begin_feed", None),
                    getattr(feed_type, "_restore_feed", None),
                    getattr(feed_type, "_absorbed_event_paths", None),
                    getattr(feed_type, "_finish_tool_extensions", None),
                    getattr(feed_type, "_observe_feed", None),
                )
                hooks_by_type[feed_type] = hooks
            (
                begin_feed,
                restore_feed,
                absorbed_event_paths,
                finish_extensions,
                observe_feed,
            ) = hooks
            snapshot = begin_feed(self) if begin_feed is not None else None
            try:
                events = function(self, wire, document or "")
                skipped_positions = getattr(self, "_skipped_tool_positions", ())
                absorbed = tuple(skipped_positions) if skipped_positions else ()
                if absorbed_event_paths is not None:
                    extra = absorbed_event_paths(self, wire)
                    if extra:
                        absorbed += extra
                overrides = getattr(self, "_tool_call_shapes", None)
                if not overrides:
                    overrides = None
                existing = self._losses[before:] if before != len(self._losses) else _EMPTY_LOSSES
                audited, positions = _audit(
                    wire,
                    face,
                    "event",
                    document,
                    existing,
                    absorbed_paths=absorbed,
                    shape_overrides=overrides,
                )
                if is_skipped:
                    audited = [l for l in audited if l.path in ("type", "index", "item_id", "output_index", "content_index")]
                if existing or audited:
                    self._losses[before:] = _merge(existing, audited, positions)
            except Exception:
                if restore_feed is not None:
                    restore_feed(self, snapshot)
                raise
            # Post-commit steps run after the rollback scope, matching Go's
            # Feed: the snapshot only has to cover the feed body itself.
            if finish_extensions is not None:
                finish_extensions(self, before)
            if observe_feed is not None:
                observe_feed(self, events)
            return events
        return feed
    return decorate
