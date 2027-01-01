"""Normalization rules N-AN-1 through N-AN-6 (spec/12 §5)."""

from __future__ import annotations

import dataclasses
import json
from typing import Any

from oxa._wire import raw_field
from oxa.anthropic.messages.constants import (
    BLOCK_TYPE_DOCUMENT,
    BLOCK_TYPE_IMAGE,
    BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING,
    BLOCK_TYPE_REDACTED_THINKING,
    BLOCK_TYPE_TOOL_RESULT,
    BLOCK_TYPE_TOOL_REFERENCE,
    BLOCK_TYPE_TOOL_USE,
    SOURCE_TYPE_BASE64,
    SOURCE_TYPE_CONTENT,
    SOURCE_TYPE_FILE,
    SOURCE_TYPE_TEXT,
    SOURCE_TYPE_URL,
    TOOL_CHOICE_TYPE_ANY,
    TOOL_CHOICE_TYPE_AUTO,
    TOOL_CHOICE_TYPE_NONE,
    TOOL_CHOICE_TYPE_TOOL,
)
from oxa.anthropic.messages.native import (
    CACHE_CONTROL_LOSS_DETAIL,
    get_block_cache_control,
    parse_cache_control,
)
from oxa.ir import (
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    TOOL_CHOICE_ANY,
    TOOL_CHOICE_AUTO,
    TOOL_CHOICE_NONE,
    TOOL_CHOICE_TOOL,
    Block,
    CustomToolResultBlock,
    CustomToolUseBlock,
    DocumentBlock,
    ImageBlock,
    Loss,
    SystemBlock,
    TextBlock,
    TextCitation,
    ThinkingBlock,
    RedactedThinkingBlock,
    ToolChoice,
    ToolReferenceBlock,
    ToolResultBlock,
    ToolUseBlock,
    ServerToolUseBlock,
    WebSearchToolResultBlock,
)
from oxa.ir.native import (
    DOCUMENT_CITATIONS_LOSS_DETAIL,
    DOCUMENT_CONTEXT_LOSS_DETAIL,
    DOCUMENT_TITLE_LOSS_DETAIL,
    NATIVE_KIND_CACHE_CONTROL,
    NATIVE_KIND_DOCUMENT_CONTEXT,
    NATIVE_KIND_DOCUMENT_CITATIONS,
    NATIVE_KIND_DOCUMENT_TITLE,
    NATIVE_SOURCE_ANTHROPIC,
    NativeAnnotation,
    NativeOmission,
)


def loss(path: str, field_name: str, reason: str, detail: str) -> Loss:
    return Loss(path=path, field=field_name, reason=reason, detail=detail)


def require_json_object(raw: Any, path: str) -> None:
    if isinstance(raw, dict):
        return
    if isinstance(raw, str):
        trimmed = raw.strip()
        if not trimmed:
            raise ValueError(f"anthropic: {path} is required")
        if not (trimmed.startswith("{") and trimmed.endswith("}")):
            raise ValueError(f"anthropic: {path} must be a JSON object")
        try:
            parsed = json.loads(trimmed)
            if not isinstance(parsed, dict):
                raise ValueError(f"anthropic: {path} must be a JSON object")
        except json.JSONDecodeError as exc:
            raise ValueError(f"anthropic: {path} is not valid JSON") from exc
        return
    raise ValueError(f"anthropic: {path} must be a JSON object")


def decode_system(system: Any) -> tuple[list[SystemBlock], list[Loss]]:
    """Decodes wire system content (string or block array)."""
    if system is None:
        return [], []
    if isinstance(system, str):
        return [TextBlock(text=system)], []
    if isinstance(system, list):
        out: list[SystemBlock] = []
        losses: list[Loss] = []
        for index, block in enumerate(system):
            if not isinstance(block, dict) or block.get("type") != BLOCK_TYPE_TEXT:
                kind = block.get("type") if isinstance(block, dict) else type(block).__name__
                raise ValueError(f"anthropic: system[{index}]: unsupported block type {kind!r}")
            native = ()
            if "cache_control" in block:
                canon, l = parse_cache_control(block["cache_control"], f"system[{index}].cache_control")
                if l is not None:
                    losses.append(l)
                if canon is not None:
                    native = (
                        NativeAnnotation(
                            source=NATIVE_SOURCE_ANTHROPIC,
                            kind=NATIVE_KIND_CACHE_CONTROL,
                            value=canon,
                            omission=NativeOmission(field="cache_control", reason=LOSS_UNMAPPED_FIELD, detail=CACHE_CONTROL_LOSS_DETAIL),
                        ),
                    )
            out.append(TextBlock(text=block.get("text", ""), native=native))
        return out, losses
    raise ValueError("anthropic: system must be a string or array of blocks")


def encode_system(system: list[SystemBlock]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for b in system:
        item: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": b.text}
        cc = get_block_cache_control(b.native)
        if cc is not None:
            item["cache_control"] = cc
        out.append(item)
    return out


def decode_content(
    content: Any,
    path: str,
    raw_text: str = "",
    custom_tools: set[str] | None = None,
    custom_call_ids: set[str] | None = None,
    declared_tools: set[str] | None = None,
    is_request: bool = False,
) -> tuple[list[Block], list[Loss]]:
    """Decodes wire message content: string or block array."""
    if content is None:
        raise ValueError(f"anthropic: {path} is missing")
    if isinstance(content, str):
        return [TextBlock(text=content)], []
    if isinstance(content, list):
        out: list[Block] = []
        losses: list[Loss] = []
        for index, block in enumerate(content):
            if not isinstance(block, dict):
                raise ValueError(f"anthropic: {path}[{index}] must be a block object")
            if (
                block.get("type") == BLOCK_TYPE_TEXT
                and "citations" not in block
                and not (is_request and "cache_control" in block)
            ):
                text_val = block.get("text")
                if not isinstance(text_val, str):
                    raise ValueError(f"anthropic: {path}[{index}].text must be a string")
                out.append(TextBlock(text=text_val))
                continue
            decoded, b_losses, mapped = decode_block(
                block, f"{path}[{index}]", raw_text, custom_tools, custom_call_ids, declared_tools, is_request=is_request
            )
            if mapped:
                out.extend(decoded)
            losses.extend(b_losses)
        return out, losses
    raise ValueError(f"anthropic: {path} must be a string or list of blocks")


def decode_anthropic_text_citations(
    raw: Any, path: str, losses: list[Loss], is_request: bool
) -> tuple[TextCitation, ...] | None:
    if raw is None:
        return None
    if not isinstance(raw, list):
        raise ValueError(f"anthropic: {path} must be an array")
    if not raw:
        return None
    cites: list[TextCitation] = []
    for i, item in enumerate(raw):
        item_path = f"{path}[{i}]"
        if not isinstance(item, dict):
            raise ValueError(f"anthropic: {item_path} must be an object")
        cite_type = item.get("type")
        if cite_type is None:
            raise ValueError(f"anthropic: {item_path}.type is required")
        if not isinstance(cite_type, str):
            raise ValueError(f"anthropic: {item_path}.type must be a string")

        clean_obj: dict[str, Any] = {"type": cite_type}
        if cite_type == "char_location":
            text = item.get("cited_text")
            if not isinstance(text, str):
                raise ValueError(f"anthropic: {item_path}.cited_text is required")
            doc_idx = item.get("document_index")
            if not isinstance(doc_idx, int) or isinstance(doc_idx, bool) or doc_idx < 0:
                raise ValueError(f"anthropic: {item_path}.document_index must be non-negative")
            title = item.get("document_title")
            if title is not None and not isinstance(title, str):
                raise ValueError(f"anthropic: {item_path}.document_title must be string or null")
            start = item.get("start_char_index")
            if not isinstance(start, int) or isinstance(start, bool) or start < 0:
                raise ValueError(f"anthropic: {item_path}.start_char_index must be non-negative")
            end = item.get("end_char_index")
            if not isinstance(end, int) or isinstance(end, bool) or end <= start:
                raise ValueError(f"anthropic: {item_path}.end_char_index must be greater than start_char_index")
            clean_obj["cited_text"] = text
            clean_obj["document_index"] = doc_idx
            clean_obj["document_title"] = title
            clean_obj["start_char_index"] = start
            clean_obj["end_char_index"] = end
            if "file_id" in item:
                fid = item["file_id"]
                if fid is not None and not isinstance(fid, str):
                    raise ValueError(f"anthropic: {item_path}.file_id must be string or null")
                clean_obj["file_id"] = fid
        elif cite_type == "page_location":
            text = item.get("cited_text")
            if not isinstance(text, str):
                raise ValueError(f"anthropic: {item_path}.cited_text is required")
            doc_idx = item.get("document_index")
            if not isinstance(doc_idx, int) or isinstance(doc_idx, bool) or doc_idx < 0:
                raise ValueError(f"anthropic: {item_path}.document_index must be non-negative")
            title = item.get("document_title")
            if title is not None and not isinstance(title, str):
                raise ValueError(f"anthropic: {item_path}.document_title must be string or null")
            start = item.get("start_page_number")
            if not isinstance(start, int) or isinstance(start, bool) or start < 1:
                raise ValueError(f"anthropic: {item_path}.start_page_number must be at least 1")
            end = item.get("end_page_number")
            if not isinstance(end, int) or isinstance(end, bool) or end < start:
                raise ValueError(f"anthropic: {item_path}.end_page_number must be >= start_page_number")
            clean_obj["cited_text"] = text
            clean_obj["document_index"] = doc_idx
            clean_obj["document_title"] = title
            clean_obj["start_page_number"] = start
            clean_obj["end_page_number"] = end
            if "file_id" in item:
                fid = item["file_id"]
                if fid is not None and not isinstance(fid, str):
                    raise ValueError(f"anthropic: {item_path}.file_id must be string or null")
                clean_obj["file_id"] = fid
        elif cite_type == "content_block_location":
            text = item.get("cited_text")
            if not isinstance(text, str):
                raise ValueError(f"anthropic: {item_path}.cited_text is required")
            doc_idx = item.get("document_index")
            if not isinstance(doc_idx, int) or isinstance(doc_idx, bool) or doc_idx < 0:
                raise ValueError(f"anthropic: {item_path}.document_index must be non-negative")
            title = item.get("document_title")
            if title is not None and not isinstance(title, str):
                raise ValueError(f"anthropic: {item_path}.document_title must be string or null")
            start = item.get("start_block_index")
            if not isinstance(start, int) or isinstance(start, bool) or start < 0:
                raise ValueError(f"anthropic: {item_path}.start_block_index must be non-negative")
            end = item.get("end_block_index")
            if not isinstance(end, int) or isinstance(end, bool) or end <= start:
                raise ValueError(f"anthropic: {item_path}.end_block_index must be greater than start_block_index")
            clean_obj["cited_text"] = text
            clean_obj["document_index"] = doc_idx
            clean_obj["document_title"] = title
            clean_obj["start_block_index"] = start
            clean_obj["end_block_index"] = end
            if "file_id" in item:
                fid = item["file_id"]
                if fid is not None and not isinstance(fid, str):
                    raise ValueError(f"anthropic: {item_path}.file_id must be string or null")
                clean_obj["file_id"] = fid
        elif cite_type == "web_search_result_location":
            text = item.get("cited_text")
            if not isinstance(text, str):
                raise ValueError(f"anthropic: {item_path}.cited_text is required")
            enc_idx = item.get("encrypted_index")
            if not isinstance(enc_idx, str):
                raise ValueError(f"anthropic: {item_path}.encrypted_index is required")
            title = item.get("title")
            if title is not None and not isinstance(title, str):
                raise ValueError(f"anthropic: {item_path}.title must be string or null")
            url = item.get("url")
            if not isinstance(url, str):
                raise ValueError(f"anthropic: {item_path}.url is required")
            clean_obj["cited_text"] = text
            clean_obj["encrypted_index"] = enc_idx
            clean_obj["title"] = title
            clean_obj["url"] = url
        elif cite_type == "search_result_location":
            text = item.get("cited_text")
            if not isinstance(text, str):
                raise ValueError(f"anthropic: {item_path}.cited_text is required")
            s_idx = item.get("search_result_index")
            if not isinstance(s_idx, int) or isinstance(s_idx, bool) or s_idx < 0:
                raise ValueError(f"anthropic: {item_path}.search_result_index must be non-negative")
            source = item.get("source")
            if not isinstance(source, str):
                raise ValueError(f"anthropic: {item_path}.source is required")
            title = item.get("title")
            if title is not None and not isinstance(title, str):
                raise ValueError(f"anthropic: {item_path}.title must be string or null")
            start = item.get("start_block_index")
            if not isinstance(start, int) or isinstance(start, bool) or start < 0:
                raise ValueError(f"anthropic: {item_path}.start_block_index must be non-negative")
            end = item.get("end_block_index")
            if not isinstance(end, int) or isinstance(end, bool) or end <= start:
                raise ValueError(f"anthropic: {item_path}.end_block_index must be greater than start_block_index")
            clean_obj["cited_text"] = text
            clean_obj["search_result_index"] = s_idx
            clean_obj["source"] = source
            clean_obj["title"] = title
            clean_obj["start_block_index"] = start
            clean_obj["end_block_index"] = end
        else:
            losses.append(
                loss(
                    item_path,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    f"unsupported citation type {cite_type!r}",
                )
            )
            continue

        extra_keys = sorted(k for k in item if k not in clean_obj)
        for k in extra_keys:
            losses.append(Loss(path=f"{item_path}.{k}", field=k, reason="unmapped-field"))

        sorted_clean = {k: clean_obj[k] for k in sorted(clean_obj.keys())}
        cites.append(
            TextCitation(
                source="anthropic",
                value=json.dumps(sorted_clean, separators=(",", ":"), ensure_ascii=False),
            )
        )
    return tuple(cites) if cites else None


def extract_tool_input_raw(raw_text, path: str) -> str | None:
    return raw_field(raw_text, path)


def _document_content_item_loss(path: str) -> Loss:
    return loss(
        path,
        "type",
        LOSS_UNSUPPORTED_SEMANTIC,
        "Anthropic document content source item has no IR equivalent",
    )


def _decode_document_content(
    source: dict[str, Any],
    path: str,
    raw_text: str,
    is_request: bool,
) -> tuple[DocumentBlock | None, Loss | None, list[Loss]]:
    if "content" not in source:
        raise ValueError(f"anthropic: {path}.source.content is required")
    content = source["content"]
    if content is None or not isinstance(content, (str, list)):
        raise ValueError(f"anthropic: {path}.source.content must be a string or array")
    if content == "" or content == []:
        raise ValueError(f"anthropic: {path}.source.content is required")
    if isinstance(content, str):
        return DocumentBlock(content_text=content), None, []
    blocks: list[Block] = []
    extra: list[Loss] = []
    for index, item in enumerate(content):
        item_path = f"{path}.source.content[{index}]"
        if not isinstance(item, dict) or item.get("type") not in (BLOCK_TYPE_TEXT, BLOCK_TYPE_IMAGE):
            return None, _document_content_item_loss(path), []
        decoded, item_losses, ok = decode_block(
            item, item_path, raw_text, is_request=is_request
        )
        if not ok or not decoded:
            return None, _document_content_item_loss(path), []
        extra.extend(item_losses)
        blocks.append(decoded[0])
    return DocumentBlock(content=tuple(blocks)), None, extra


def decode_block(
    wire: dict[str, Any],
    path: str,
    raw_text: str = "",
    custom_tools: set[str] | None = None,
    custom_call_ids: set[str] | None = None,
    declared_tools: set[str] | None = None,
    is_request: bool = False,
) -> tuple[list[Block], list[Loss], bool]:
    """Decodes one wire block (N-AN-5)."""
    kind = wire.get("type", "")
    losses: list[Loss] = []
    block: Block | None = None

    if kind == "compaction" and is_request:
        if path != "messages[0].content[0]": raise ValueError(f"anthropic: {path}: compaction must be the first conversation block")
        from oxa.anthropic.messages.tool_change import decode_compaction
        return [decode_compaction(wire, path, losses)], losses, True

    if kind == BLOCK_TYPE_TEXT:
        text_val = wire.get("text")
        if not isinstance(text_val, str):
            raise ValueError(f"anthropic: {path}.text must be a string")
        cites = None
        if "citations" in wire:
            cites = decode_anthropic_text_citations(wire["citations"], f"{path}.citations", losses, is_request)
        block = TextBlock(text=text_val, citations=cites)

    elif kind == BLOCK_TYPE_REDACTED_THINKING:
        data_val = wire.get("data")
        if data_val is None or not isinstance(data_val, str):
            raise ValueError(f"anthropic: {path}.data is required")
        block = RedactedThinkingBlock(data=data_val)

    elif kind == BLOCK_TYPE_THINKING:
        signature_val = wire.get("signature")
        if signature_val is not None and not isinstance(signature_val, str):
            raise ValueError(f"anthropic: {path}.signature must be a string")
        block = ThinkingBlock(
            thinking=wire.get("thinking", ""),
            signature=signature_val,
        )

    elif kind == BLOCK_TYPE_IMAGE:
        source = wire.get("source")
        if not isinstance(source, dict):
            raise ValueError(f"anthropic: {path}.source is required")
        src_kind = source.get("type", "")
        if "type" in source and not isinstance(src_kind, str):
            raise ValueError(f"anthropic: {path}.source.type must be a string")
        if src_kind == SOURCE_TYPE_BASE64:
            media_type = source.get("media_type", "")
            data = source.get("data", "")
            if not media_type:
                raise ValueError(f"anthropic: {path}.source.media_type is required")
            if not data:
                raise ValueError(f"anthropic: {path}.source.data is required")
            block = ImageBlock(media_type=media_type, data=data)
        elif src_kind == SOURCE_TYPE_URL:
            url = source.get("url", "")
            if not url:
                raise ValueError(f"anthropic: {path}.source.url is required")
            block = ImageBlock(url=url)
        else:
            losses.append(
                loss(
                    f"{path}.source",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    f"Anthropic image source type {src_kind!r} has no IR equivalent",
                )
            )
            return [], losses, False

    elif kind == BLOCK_TYPE_DOCUMENT:
        if not is_request:
            losses.append(
                loss(
                    path,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    'Anthropic block type "document" has no IR equivalent',
                )
            )
            return [], losses, False
        source = wire.get("source")
        if not isinstance(source, dict):
            raise ValueError(f"anthropic: {path}.source is required")
        src_kind = source.get("type", "")
        if "type" in source and not isinstance(src_kind, str):
            raise ValueError(f"anthropic: {path}.source.type must be a string")
        if not src_kind:
            raise ValueError(f"anthropic: {path}.source.type is required")
        if src_kind == SOURCE_TYPE_BASE64:
            media_type = source.get("media_type", "")
            data = source.get("data", "")
            if not isinstance(media_type, str) or not media_type:
                raise ValueError(f"anthropic: {path}.source.media_type is required")
            if not isinstance(data, str) or not data:
                raise ValueError(f"anthropic: {path}.source.data is required")
            if "url" in source or "file_id" in source or "content" in source:
                raise ValueError(f"anthropic: {path}.source has conflicting source fields")
            block = DocumentBlock(media_type=media_type, data=data)
        elif src_kind == SOURCE_TYPE_URL:
            url = source.get("url", "")
            if not isinstance(url, str) or not url:
                raise ValueError(f"anthropic: {path}.source.url is required")
            if "media_type" in source or "data" in source or "file_id" in source or "content" in source:
                raise ValueError(f"anthropic: {path}.source has conflicting source fields")
            block = DocumentBlock(url=url)
        elif src_kind == SOURCE_TYPE_FILE:
            file_id = source.get("file_id", "")
            if not isinstance(file_id, str) or not file_id:
                raise ValueError(f"anthropic: {path}.source.file_id is required")
            if "media_type" in source or "data" in source or "url" in source or "content" in source:
                raise ValueError(f"anthropic: {path}.source has conflicting source fields")
            block = DocumentBlock(file_id=file_id)
        elif src_kind == SOURCE_TYPE_TEXT:
            media_type = source.get("media_type", "")
            data = source.get("data", "")
            if not isinstance(media_type, str) or not media_type:
                raise ValueError(f"anthropic: {path}.source.media_type is required")
            if media_type != "text/plain":
                raise ValueError(f"anthropic: {path}.source.media_type must be text/plain")
            if not isinstance(data, str) or not data:
                raise ValueError(f"anthropic: {path}.source.data is required")
            if "url" in source or "file_id" in source or "content" in source:
                raise ValueError(f"anthropic: {path}.source has conflicting source fields")
            block = DocumentBlock(media_type=media_type, text=data)
        elif src_kind == SOURCE_TYPE_CONTENT:
            if "media_type" in source or "data" in source or "url" in source or "file_id" in source:
                raise ValueError(f"anthropic: {path}.source has conflicting source fields")
            content_block, content_loss, content_extra = _decode_document_content(
                source, path, raw_text, is_request
            )
            if content_loss is not None:
                return [], [content_loss], False
            losses.extend(content_extra)
            block = content_block
        else:
            losses.append(
                loss(
                    path,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    f"Anthropic document source type {src_kind!r} has no IR equivalent",
                )
            )
            return [], losses, False
        doc_native = []
        if "title" in wire:
            title = wire["title"]
            if not isinstance(title, str):
                raise ValueError(f"anthropic: {path}.title must be a string")
            doc_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_DOCUMENT_TITLE,
                    value=json.dumps(title),
                    omission=NativeOmission(
                        field="title",
                        reason=LOSS_UNMAPPED_FIELD,
                        detail=DOCUMENT_TITLE_LOSS_DETAIL,
                    ),
                )
            )
        if "context" in wire:
            context = wire["context"]
            if not isinstance(context, str):
                raise ValueError(f"anthropic: {path}.context must be a string")
            doc_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_DOCUMENT_CONTEXT,
                    value=json.dumps(context),
                    omission=NativeOmission(
                        field="context",
                        reason=LOSS_UNMAPPED_FIELD,
                        detail=DOCUMENT_CONTEXT_LOSS_DETAIL,
                    ),
                )
            )
        if "citations" in wire:
            citations = wire["citations"]
            if not isinstance(citations, dict):
                raise ValueError(f"anthropic: {path}.citations must be a JSON object")
            if "enabled" in citations and not isinstance(citations["enabled"], bool):
                raise ValueError(f"anthropic: {path}.citations.enabled must be a boolean")
            doc_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_DOCUMENT_CITATIONS,
                    value=json.dumps(citations, separators=(",", ":")),
                    omission=NativeOmission(
                        field="citations",
                        reason=LOSS_UNSUPPORTED_SEMANTIC,
                        detail=DOCUMENT_CITATIONS_LOSS_DETAIL,
                    ),
                )
            )
        block = dataclasses.replace(block, native=block.native + tuple(doc_native))

    elif kind == BLOCK_TYPE_TOOL_USE:
        tool_id = wire.get("id", "")
        name = wire.get("name", "")
        if not tool_id:
            raise ValueError(f"anthropic: {path}.id is required")
        if not name:
            raise ValueError(f"anthropic: {path}.name is required")
        raw_input = wire.get("input")
        if raw_input is None:
            raise ValueError(f"anthropic: {path}.input is required")
        if not isinstance(raw_input, dict):
            raise ValueError(f"anthropic: {path}.input must be a JSON object")

        is_custom = False
        custom_input = None
        if custom_tools and name in custom_tools:
            is_custom = True
            custom_input = str(raw_input.get("input", ""))
        elif declared_tools and name in declared_tools:
            is_custom = False
        elif (
            isinstance(raw_input, dict)
            and list(raw_input.keys()) == ["input"]
            and isinstance(raw_input["input"], str)
        ):
            is_custom = True
            custom_input = raw_input["input"]

        if is_custom:
            if custom_call_ids is not None:
                custom_call_ids.add(tool_id)
            block = CustomToolUseBlock(
                id=tool_id,
                name=name,
                input=custom_input if custom_input is not None else "",
            )
        else:
            raw_slice = extract_tool_input_raw(raw_text, f"{path}.input")
            if raw_slice is not None:
                input_text = raw_slice
            else:
                input_text = json.dumps(raw_input, separators=(",", ":"), ensure_ascii=False)
            block = ToolUseBlock(id=tool_id, name=name, input=input_text)

    elif kind == BLOCK_TYPE_TOOL_RESULT:
        tool_use_id = wire.get("tool_use_id", "")
        if not tool_use_id:
            raise ValueError(f"anthropic: {path}.tool_use_id is required")
        raw_status = wire.get("status")
        if raw_status is None or raw_status == "":
            status = ""
        elif not isinstance(raw_status, str):
            raise ValueError(f"anthropic: {path}.status must be a string")
        elif "is_error" in wire:
            raise ValueError(f"anthropic: {path}.status cannot be combined with is_error")
        elif raw_status in ("running", "completed", "failed"):
            status = raw_status
        else:
            losses.append(
                loss(
                    f"{path}.status",
                    "status",
                    LOSS_UNMAPPED_VALUE,
                    "unknown async status treated as a final result (N-AN-24)",
                )
            )
            status = ""
        inner_content = wire.get("content", [])
        if custom_call_ids and tool_use_id in custom_call_ids:
            if isinstance(inner_content, str):
                block = CustomToolResultBlock(
                    tool_use_id=tool_use_id, output=inner_content, status=status
                )
            else:
                content_blocks, c_losses = decode_content(
                    inner_content, f"{path}.content", raw_text, custom_tools, custom_call_ids, declared_tools, is_request=is_request
                )
                for cb_idx, cb in enumerate(content_blocks):
                    if getattr(cb, "type", "") == "redacted_thinking":
                        raise ValueError(f"anthropic: {path}.content[{cb_idx}]: redacted_thinking is not permitted in tool_result")
                    if getattr(cb, "type", "") == "text" and getattr(cb, "citations", None):
                        raise ValueError(f"anthropic: {path}.content[{cb_idx}].citations: citations are not permitted in tool_result")
                losses.extend(c_losses)
                block = CustomToolResultBlock(
                    tool_use_id=tool_use_id, output=content_blocks, status=status
                )
        else:
            content_blocks: list[Block]
            if isinstance(inner_content, str):
                content_blocks = [TextBlock(text=inner_content)]
            else:
                content_blocks, c_losses = decode_content(
                    inner_content, f"{path}.content", raw_text, custom_tools, custom_call_ids, declared_tools, is_request=is_request
                )
                for cb_idx, cb in enumerate(content_blocks):
                    if getattr(cb, "type", "") == "redacted_thinking":
                        raise ValueError(f"anthropic: {path}.content[{cb_idx}]: redacted_thinking is not permitted in tool_result")
                    if getattr(cb, "type", "") == "text" and getattr(cb, "citations", None):
                        raise ValueError(f"anthropic: {path}.content[{cb_idx}].citations: citations are not permitted in tool_result")
                losses.extend(c_losses)
            is_error = bool(wire.get("is_error", False))
            if status == "failed":
                is_error = True
            elif status:
                is_error = False
            block = ToolResultBlock(
                tool_use_id=tool_use_id,
                content=content_blocks,
                is_error=is_error,
                status=status,
            )

    elif kind == BLOCK_TYPE_TOOL_REFERENCE:
        # N-AN-21: a present tool_name key must carry a non-empty string
        # (null/empty is a structural error even when name is present);
        # name is an alias only when tool_name is absent.
        if "tool_name" in wire:
            tool_name = wire["tool_name"]
            if not isinstance(tool_name, str) or not tool_name:
                raise ValueError(f"anthropic: {path}.tool_name is required")
        else:
            tool_name = wire.get("name")
            if not isinstance(tool_name, str) or not tool_name:
                raise ValueError(f"anthropic: {path}.tool_name is required")
        block = ToolReferenceBlock(tool_name=tool_name)

    elif kind == "server_tool_use":
        ident = wire.get("id")
        if not isinstance(ident, str) or not ident:
            raise ValueError(f"anthropic: {path}.id is required")
        name = wire.get("name")
        if not isinstance(name, str) or not name:
            raise ValueError(f"anthropic: {path}.name is required")
        if name != "web_search":
            losses.append(loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, f'Anthropic server tool "{name}" has no IR equivalent'))
            return [], losses, False
        raw_input = wire.get("input")
        if not isinstance(raw_input, dict):
            raise ValueError(f"anthropic: {path}.input must be a JSON object")
        caller = wire.get("caller")
        if caller is not None and not isinstance(caller, dict):
            raise ValueError(f"anthropic: {path}.caller must be a JSON object")
        block = ServerToolUseBlock(
            id=ident,
            input=json.dumps(raw_input, separators=(",", ":"), sort_keys=True),
            caller=None if caller is None else json.dumps(caller, separators=(",", ":"), sort_keys=True),
        )
    elif kind == "web_search_tool_result":
        tool_use_id = wire.get("tool_use_id")
        if not isinstance(tool_use_id, str) or not tool_use_id:
            raise ValueError(f"anthropic: {path}.tool_use_id is required")
        content = wire.get("content")
        if not isinstance(content, (list, dict)):
            raise ValueError(f"anthropic: {path}.content must be a JSON array or object")
        caller = wire.get("caller")
        if caller is not None and not isinstance(caller, dict):
            raise ValueError(f"anthropic: {path}.caller must be a JSON object")
        block = WebSearchToolResultBlock(
            tool_use_id=tool_use_id,
            content=json.dumps(content, separators=(",", ":"), sort_keys=True),
            caller=None if caller is None else json.dumps(caller, separators=(",", ":"), sort_keys=True),
        )

    else:
        losses.append(
            loss(
                path,
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Anthropic block type {kind!r} has no IR equivalent",
            )
        )
        return [], losses, False

    if is_request and "cache_control" in wire and block is not None:
        canon, l = parse_cache_control(wire["cache_control"], f"{path}.cache_control")
        if l is not None:
            losses.append(l)
        if canon is not None:
            ann = NativeAnnotation(
                source=NATIVE_SOURCE_ANTHROPIC,
                kind=NATIVE_KIND_CACHE_CONTROL,
                value=canon,
                omission=NativeOmission(field="cache_control", reason=LOSS_UNMAPPED_FIELD, detail=CACHE_CONTROL_LOSS_DETAIL),
            )
            block = dataclasses.replace(block, native=block.native + (ann,))

    return [block] if block is not None else [], losses, True


def decode_tool_choice(
    choice: Any,
    custom_tools: set[str] | None = None,
    native_tools: set[str] | None = None,
) -> tuple[ToolChoice | None, list[Loss]]:
    """Decodes the wire tool_choice object (N-AN-6)."""
    if choice is None:
        return None, []
    if not isinstance(choice, dict):
        return None, []
    kind = choice.get("type", "")
    losses: list[Loss] = []
    decoded: ToolChoice | None = None

    if kind == TOOL_CHOICE_TYPE_AUTO:
        decoded = ToolChoice(mode=TOOL_CHOICE_AUTO)
    elif kind == TOOL_CHOICE_TYPE_ANY:
        decoded = ToolChoice(mode=TOOL_CHOICE_ANY)
    elif kind == TOOL_CHOICE_TYPE_NONE:
        decoded = ToolChoice(mode=TOOL_CHOICE_NONE)
    elif kind == TOOL_CHOICE_TYPE_TOOL:
        name = choice.get("name", "")
        if not name:
            raise ValueError("anthropic: tool_choice.name is required for type tool")
        if native_tools and name in native_tools:
            tool_type = "native"
        elif custom_tools and name in custom_tools:
            tool_type = "custom"
        else:
            tool_type = "function"
        decoded = ToolChoice(mode=TOOL_CHOICE_TOOL, name=name, tool_type=tool_type)
    else:
        losses.append(
            loss(
                "tool_choice",
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Anthropic tool_choice type {kind!r} has no IR equivalent",
            )
        )

    if "disable_parallel_tool_use" in choice:
        if not isinstance(choice["disable_parallel_tool_use"], bool):
            raise ValueError("tool_choice.disable_parallel_tool_use must be a boolean")
        if kind == TOOL_CHOICE_TYPE_NONE:
            raise ValueError("anthropic: cannot specify disable_parallel_tool_use with tool_choice type none")
        if decoded is not None:
            from dataclasses import replace

            decoded = replace(decoded, disable_parallel=choice["disable_parallel_tool_use"])

    return decoded, losses


def encode_tool_choice(choice: ToolChoice | None) -> tuple[dict[str, Any] | None, list[Loss]]:
    if choice is None:
        return None, []
    wire: dict[str, Any] | None = None
    losses: list[Loss] = []
    if choice.mode == TOOL_CHOICE_AUTO:
        wire = {"type": TOOL_CHOICE_TYPE_AUTO}
    elif choice.mode == TOOL_CHOICE_ANY:
        wire = {"type": TOOL_CHOICE_TYPE_ANY}
    elif choice.mode == TOOL_CHOICE_NONE:
        wire = {"type": TOOL_CHOICE_TYPE_NONE}
    elif choice.mode == TOOL_CHOICE_TOOL:
        if choice.tool_type == "apply_patch":
            return None, [loss("tool_choice", "tool_choice", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch has no Anthropic tool choice mapping")]
        if not choice.name:
            raise ValueError("anthropic: tool_choice.name is required for mode tool")
        wire = {
            "type": TOOL_CHOICE_TYPE_TOOL,
            "name": choice.name,
        }
    else:
        return None, [
            loss(
                "tool_choice",
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"IR tool_choice mode {choice.mode!r} has no Anthropic equivalent",
            )
        ]
    if wire is not None and choice.disable_parallel is not None:
        if choice.mode == TOOL_CHOICE_NONE:
            losses.append(
                loss(
                    "tool_choice",
                    "disable_parallel_tool_use",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic does not support disable_parallel_tool_use with tool_choice type none",
                )
            )
        else:
            wire["disable_parallel_tool_use"] = choice.disable_parallel
    return wire, losses
