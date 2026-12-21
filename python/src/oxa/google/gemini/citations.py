"""Gemini grounding/citation metadata parsing for the explicit WebCitation companion.

Implements spec/18 N-GM-63 through N-GM-65.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

from oxa.ir import (
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    Loss,
    WebCitation,
)

# Distinguishes an absent metadata member from an explicit JSON null.
ABSENT = object()

_GROUNDING_SUPPORT_RANGE_DETAIL = (
    "Gemini grounding support segment has no verifiable text range"
)
_GROUNDING_CHUNK_INDEX_DETAIL = "Gemini grounding chunk index is out of range"
_GROUNDING_CHUNK_DETAIL = "Gemini grounding chunk is not a verifiable web citation"
_CITATION_SOURCE_URI_DETAIL = "Gemini citation source has no verifiable web URI"
_CITATION_SOURCE_RANGE_DETAIL = "Gemini citation source has no verifiable text range"


@dataclass(frozen=True, slots=True)
class PendingCitationMetadata:
    """One chunk's retained-candidate metadata; ABSENT is a missing member."""

    grounding: Any = ABSENT
    citation: Any = ABSENT


@dataclass(slots=True)
class CitationPart:
    block_index: int
    text: str
    is_text: bool


@dataclass(slots=True)
class _PendingWebCitation:
    part_index: int
    block_index: int
    url: str
    title: str
    start_byte: int
    end_byte: int


@dataclass(slots=True)
class _CitationChunk:
    usable: bool = False
    url: str = ""
    title: str = ""


@dataclass(slots=True)
class _CitationSupport:
    path: str
    has_segment: bool = False
    part_index: int = 0
    has_start: bool = False
    has_end: bool = False
    start: int = 0
    end: int = 0
    has_text: bool = False
    text: str = ""
    indices: list[int] = field(default_factory=list)


@dataclass(slots=True)
class _CitationSource:
    path: str
    uri: str = ""
    has_uri: bool = False
    title: str = ""
    has_title: bool = False
    has_start: bool = False
    has_end: bool = False
    start: int = 0
    end: int = 0


def _structural(message: str) -> None:
    raise ValueError(f"gemini: {message}")


def _object(value: Any, what: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        _structural(f"{what} must be an object")
    return value


def _array(value: Any, what: str) -> list[Any]:
    if not isinstance(value, list):
        _structural(f"{what} must be an array")
    return value


def _string(value: Any, what: str) -> str:
    if not isinstance(value, str):
        _structural(f"{what} must be a string")
    return value


def _integer(value: Any, what: str) -> int:
    if type(value) is not int or value < -(2**63) or value > 2**63 - 1:
        _structural(f"{what} must be an integer")
    return value


def _unmapped_field(path: str, field: str) -> Loss:
    return Loss(
        path=path,
        field=field,
        reason=LOSS_UNMAPPED_FIELD,
        detail=f"Gemini candidate field {field} has no IR equivalent",
    )


def _parse_chunk(fields: dict[str, Any], path: str) -> tuple[_CitationChunk, list[Loss]]:
    chunk = _CitationChunk()
    losses: list[Loss] = []
    for key in sorted(fields):
        if key != "web":
            losses.append(_unmapped_field(f"{path}.{key}", key))
            continue
        web = _object(fields[key], f"{path}.web")
        has_uri = False
        uri = ""
        title = ""
        for web_key in sorted(web):
            if web_key == "uri":
                uri = _string(web[web_key], f"{path}.web.uri")
                has_uri = True
            elif web_key == "title":
                title = _string(web[web_key], f"{path}.web.title")
            else:
                losses.append(_unmapped_field(f"{path}.web.{web_key}", web_key))
        if has_uri and uri != "":
            chunk.usable = True
            chunk.url = uri
            chunk.title = title
    return chunk, losses


def _parse_support(
    fields: dict[str, Any], path: str
) -> tuple[_CitationSupport, list[Loss]]:
    support = _CitationSupport(path=path)
    losses: list[Loss] = []
    for key in sorted(fields):
        if key == "segment":
            segment = _object(fields[key], f"{path}.segment")
            support.has_segment = True
            for segment_key in sorted(segment):
                if segment_key == "partIndex":
                    support.part_index = _integer(
                        segment[segment_key], f"{path}.segment.partIndex"
                    )
                elif segment_key == "startIndex":
                    support.start = _integer(
                        segment[segment_key], f"{path}.segment.startIndex"
                    )
                    support.has_start = True
                elif segment_key == "endIndex":
                    support.end = _integer(
                        segment[segment_key], f"{path}.segment.endIndex"
                    )
                    support.has_end = True
                elif segment_key == "text":
                    support.text = _string(
                        segment[segment_key], f"{path}.segment.text"
                    )
                    support.has_text = True
                else:
                    losses.append(
                        _unmapped_field(f"{path}.segment.{segment_key}", segment_key)
                    )
        elif key == "groundingChunkIndices":
            array = _array(fields[key], f"{path}.groundingChunkIndices")
            for item in array:
                support.indices.append(
                    _integer(item, f"{path}.groundingChunkIndices")
                )
        else:
            losses.append(_unmapped_field(f"{path}.{key}", key))
    return support, losses


def _parse_source(
    fields: dict[str, Any], path: str
) -> tuple[_CitationSource, list[Loss]]:
    source = _CitationSource(path=path)
    losses: list[Loss] = []
    for key in sorted(fields):
        if key == "uri":
            source.uri = _string(fields[key], f"{path}.uri")
            source.has_uri = True
        elif key == "title":
            source.title = _string(fields[key], f"{path}.title")
            source.has_title = True
        elif key == "startIndex":
            source.start = _integer(fields[key], f"{path}.startIndex")
            source.has_start = True
        elif key == "endIndex":
            source.end = _integer(fields[key], f"{path}.endIndex")
            source.has_end = True
        else:
            losses.append(_unmapped_field(f"{path}.{key}", key))
    return source, losses


def _valid_utf8_range(data: bytes, start: int, end: int) -> bool:
    if start < 0 or end <= start or end > len(data):
        return False
    if start > 0 and (data[start] & 0xC0) == 0x80:
        return False
    if end < len(data) and (data[end] & 0xC0) == 0x80:
        return False
    return True


def extract_web_citations(
    docs: list[PendingCitationMetadata], parts: list[CitationPart]
) -> tuple[list[WebCitation], list[Loss]]:
    """Applies N-GM-63–N-GM-65 to the accumulated metadata documents.

    An absent metadata member is ``ABSENT``; a present member may be any JSON
    value.
    """
    chunks: list[_CitationChunk] = []
    supports: list[_CitationSupport] = []
    sources: list[_CitationSource] = []
    losses: list[Loss] = []

    for doc in docs:
        grounding = doc.grounding
        citation = doc.citation
        if grounding is not ABSENT:
            fields = _object(grounding, "candidates[0].groundingMetadata")
            for key in sorted(fields):
                if key == "groundingChunks":
                    array = _array(
                        fields[key],
                        "candidates[0].groundingMetadata.groundingChunks",
                    )
                    for item in array:
                        path = (
                            "candidates[0].groundingMetadata."
                            f"groundingChunks[{len(chunks)}]"
                        )
                        item_fields = _object(item, path)
                        chunk, chunk_losses = _parse_chunk(item_fields, path)
                        losses.extend(chunk_losses)
                        chunks.append(chunk)
                elif key == "groundingSupports":
                    array = _array(
                        fields[key],
                        "candidates[0].groundingMetadata.groundingSupports",
                    )
                    for item in array:
                        path = (
                            "candidates[0].groundingMetadata."
                            f"groundingSupports[{len(supports)}]"
                        )
                        item_fields = _object(item, path)
                        support, support_losses = _parse_support(item_fields, path)
                        losses.extend(support_losses)
                        supports.append(support)
                else:
                    losses.append(
                        _unmapped_field(
                            f"candidates[0].groundingMetadata.{key}", key
                        )
                    )
        if citation is not ABSENT:
            fields = _object(citation, "candidates[0].citationMetadata")
            for key in sorted(fields):
                if key != "citationSources":
                    losses.append(
                        _unmapped_field(f"candidates[0].citationMetadata.{key}", key)
                    )
                    continue
                array = _array(
                    fields[key],
                    "candidates[0].citationMetadata.citationSources",
                )
                for item in array:
                    path = (
                        "candidates[0].citationMetadata."
                        f"citationSources[{len(sources)}]"
                    )
                    item_fields = _object(item, path)
                    source, source_losses = _parse_source(item_fields, path)
                    losses.extend(source_losses)
                    sources.append(source)

    text_part_indexes: list[int] = []
    seen_text_blocks: set[int] = set()
    for index, part in enumerate(parts):
        if part.is_text and part.block_index not in seen_text_blocks:
            seen_text_blocks.add(part.block_index)
            text_part_indexes.append(index)
    encoded_parts: dict[int, bytes] = {}

    def part_bytes(index: int) -> bytes:
        data = encoded_parts.get(index)
        if data is None:
            data = parts[index].text.encode("utf-8")
            encoded_parts[index] = data
        return data

    pending_citations: list[_PendingWebCitation] = []
    for support in supports:
        if not support.indices:
            continue
        valid = (
            support.has_segment
            and support.has_start
            and support.has_end
            and 0 <= support.part_index < len(parts)
            and parts[support.part_index].is_text
        )
        if valid:
            data = part_bytes(support.part_index)
            valid = _valid_utf8_range(data, support.start, support.end)
            if valid and support.has_text:
                valid = (
                    data[support.start : support.end].decode("utf-8") == support.text
                )
            if valid:
                block_index = parts[support.part_index].block_index
                for k, chunk_index in enumerate(support.indices):
                    path = f"{support.path}.groundingChunkIndices[{k}]"
                    if chunk_index < 0 or chunk_index >= len(chunks):
                        losses.append(
                            Loss(
                                path=path,
                                field="groundingChunkIndices",
                                reason=LOSS_UNSUPPORTED_SEMANTIC,
                                detail=_GROUNDING_CHUNK_INDEX_DETAIL,
                            )
                        )
                        continue
                    chunk = chunks[chunk_index]
                    if not chunk.usable:
                        losses.append(
                            Loss(
                                path=path,
                                field="groundingChunkIndices",
                                reason=LOSS_UNSUPPORTED_SEMANTIC,
                                detail=_GROUNDING_CHUNK_DETAIL,
                            )
                        )
                        continue
                    pending_citations.append(
                        _PendingWebCitation(
                            part_index=support.part_index,
                            block_index=block_index,
                            url=chunk.url,
                            title=chunk.title,
                            start_byte=support.start,
                            end_byte=support.end,
                        )
                    )
                continue
        losses.append(
            Loss(
                path=support.path,
                field="segment",
                reason=LOSS_UNSUPPORTED_SEMANTIC,
                detail=_GROUNDING_SUPPORT_RANGE_DETAIL,
            )
        )

    for source in sources:
        if not source.has_uri or source.uri == "":
            losses.append(
                Loss(
                    path=source.path,
                    field="uri",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=_CITATION_SOURCE_URI_DETAIL,
                )
            )
            continue
        if len(text_part_indexes) != 1:
            losses.append(
                Loss(
                    path=source.path,
                    field="startIndex",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=_CITATION_SOURCE_RANGE_DETAIL,
                )
            )
            continue
        part_index = text_part_indexes[0]
        part = parts[part_index]
        data = part_bytes(part_index)
        if (
            not source.has_start
            or not source.has_end
            or not _valid_utf8_range(data, source.start, source.end)
        ):
            losses.append(
                Loss(
                    path=source.path,
                    field="startIndex",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=_CITATION_SOURCE_RANGE_DETAIL,
                )
            )
            continue
        pending_citations.append(
            _PendingWebCitation(
                part_index=part_index,
                block_index=part.block_index,
                url=source.uri,
                title=source.title if source.has_title else "",
                start_byte=source.start,
                end_byte=source.end,
            )
        )

    offsets_by_part: dict[int, set[int]] = {}
    for pending in pending_citations:
        offsets_by_part.setdefault(pending.part_index, set()).update(
            (pending.start_byte, pending.end_byte)
        )
    scalars_by_part: dict[int, dict[int, int]] = {}
    for part_index, offsets in offsets_by_part.items():
        data = part_bytes(part_index)
        scalars: dict[int, int] = {}
        scalar = 0
        pos = 0
        for offset in sorted(offsets):
            for byte in data[pos:offset]:
                if byte & 0xC0 != 0x80:
                    scalar += 1
            scalars[offset] = scalar
            pos = offset
        scalars_by_part[part_index] = scalars

    citations: list[WebCitation] = []
    for pending in pending_citations:
        scalars = scalars_by_part[pending.part_index]
        citations.append(
            WebCitation(
                block_index=pending.block_index,
                url=pending.url,
                title=pending.title,
                start_index=scalars[pending.start_byte],
                end_index=scalars[pending.end_byte],
            )
        )
    losses.sort(key=lambda loss: (loss.path, loss.field, loss.reason))
    return citations, losses
