"""Canonical JSON codec for Intermediate Representation (IR) documents (spec/01)."""

from __future__ import annotations

import json
from typing import Any
from oxa.ir.types import (
    CompactionBlock,
    ToolChange,
    ToolChangeGroup,
    ToolChangePart,
    ToolChangeRef,
    validate_audio_source_value,
)

from oxa.ir.constants import (
    BLOCK_TYPE_CUSTOM_TOOL_RESULT,
    BLOCK_TYPE_CUSTOM_TOOL_USE,
    BLOCK_TYPE_APPLY_PATCH_TOOL_USE,
    BLOCK_TYPE_APPLY_PATCH_TOOL_RESULT,
    BLOCK_TYPE_COMPACTION_ITEM,
    BLOCK_TYPE_SERVER_TOOL_USE,
    BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT,
    BLOCK_TYPE_WEB_SEARCH_CALL,
    BLOCK_TYPE_REFUSAL,
    BLOCK_TYPE_DOCUMENT,
    BLOCK_TYPE_AUDIO,
    BLOCK_TYPE_IMAGE,
    BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING,
    BLOCK_TYPE_REDACTED_THINKING,
    BLOCK_TYPE_ENCRYPTED_CONTENT,
    BLOCK_TYPE_TOOL_REFERENCE,
    BLOCK_TYPE_TOOL_RESULT,
    BLOCK_TYPE_TOOL_USE,
    DELTA_TYPE_CUSTOM_TOOL_INPUT_DELTA,
    DELTA_TYPE_INPUT_JSON_DELTA,
    DELTA_TYPE_SIGNATURE_DELTA,
    DELTA_TYPE_TEXT_DELTA,
    DELTA_TYPE_THINKING_DELTA,
    DELTA_TYPE_CITATION,
    EVENT_TYPE_CONTENT_BLOCK_DELTA,
    EVENT_TYPE_CONTENT_BLOCK_START,
    EVENT_TYPE_CONTENT_BLOCK_STOP,
    EVENT_TYPE_MESSAGE_DELTA,
    EVENT_TYPE_MESSAGE_DONE,
    EVENT_TYPE_MESSAGE_START,
    SPEC_VERSION,
    STOP_STOP_SEQUENCE,
    SUPPORTED_SPEC_VERSIONS,
    TOOL_CHOICE_TOOL,
)
from oxa.ir.loss import Loss
from oxa.ir.standard_fields import optional_enum, validate_block_standard_fields, validate_count, validate_usage
from oxa.ir.native import (
    CodecError,
    NativeAnnotation,
    NativeOmission,
    NativeProjection,
)
from oxa.ir.types import (
    ApplyPatchCreateFileOperation,
    ApplyPatchDeleteFileOperation,
    ApplyPatchOperation,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    CompactionItem,
    CompactionItemBlock,
    ServerToolUseBlock,
    WebSearchToolResultBlock,
    WebSearchCallBlock,
    ApplyPatchUpdateFileOperation,
    Block,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolFormat,
    CustomToolFormatGrammar,
    CustomToolFormatText,
    CustomToolInputDelta,
    CustomToolResultBlock,
    CustomToolUseBlock,
    Delta,
    Event,
    EventStream,
    DocumentBlock,
    AudioBlock,
    AudioSource,
    RefusalBlock,
    ImageBlock,
    InputJsonDelta,
    InputTokensDetails,
    CacheWriteTokensDetails,
    Message,
    MessageDelta,
    MessageDone,
    MessageStart,
    OutputTokensDetails,
    Params,
    Request,
    Response,
    Resumption,
    ResponseFormat,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    ResponseFormatText,
    SignatureDelta,
    TextBlock,
    TextCitation,
    TextDelta,
    ThinkingBlock,
    ThinkingDelta,
    RedactedThinkingBlock,
    EncryptedContentBlock,
    ToolReferenceBlock,
    CitationDelta,
    Tool,
    ToolChoice,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
)


def dump_native_annotation(ann: NativeAnnotation) -> dict[str, Any]:
    out: dict[str, Any] = {
        "source": ann.source,
        "kind": ann.kind,
        "value": ann.value,
    }
    if ann.omission is not None:
        om_dict: dict[str, Any] = {
            "field": ann.omission.field,
            "reason": ann.omission.reason,
        }
        if ann.omission.detail is not None:
            om_dict["detail"] = ann.omission.detail
        out["omission"] = om_dict
    if ann.projection is not None:
        out["projection"] = {
            "origin": ann.projection.origin,
            "effort": ann.projection.effort,
        }
    return out


def load_native_annotation(data: dict[str, Any]) -> NativeAnnotation:
    if not isinstance(data, dict):
        raise CodecError("native annotation must be an object")
    source = data.get("source")
    kind = data.get("kind")
    value = data.get("value")
    if not isinstance(source, str) or not isinstance(kind, str) or not isinstance(value, str):
        raise CodecError("native annotation requires string source, kind, and value")

    omission: NativeOmission | None = None
    if "omission" in data:
        om_data = data["omission"]
        if not isinstance(om_data, dict):
            raise CodecError("native omission must be an object")
        field = om_data.get("field")
        reason = om_data.get("reason")
        if not isinstance(field, str) or not isinstance(reason, str):
            raise CodecError("native omission requires string field and reason")
        detail = om_data.get("detail")
        if detail is not None and not isinstance(detail, str):
            raise CodecError("native omission detail must be a string")
        omission = NativeOmission(field=field, reason=reason, detail=detail)

    projection: NativeProjection | None = None
    if "projection" in data:
        proj_data = data["projection"]
        if not isinstance(proj_data, dict):
            raise CodecError("native projection must be an object")
        origin = proj_data.get("origin")
        effort = proj_data.get("effort")
        if origin not in ("budget", "explicit"):
            raise CodecError("native projection origin must be 'budget' or 'explicit'")
        if effort not in ("minimal", "low", "medium", "high", "xhigh", "max"):
            raise CodecError("native projection effort is invalid")
        projection = NativeProjection(origin=origin, effort=effort)

    return NativeAnnotation(
        source=source,
        kind=kind,
        value=value,
        omission=omission,
        projection=projection,
    )


def _dump_usage(usage: Usage) -> dict[str, Any]:
    validate_usage(usage)
    out: dict[str, Any] = {
        "input_tokens": usage.input_tokens,
        "output_tokens": usage.output_tokens,
    }
    if usage.cache_read_input_tokens is not None:
        out["cache_read_input_tokens"] = usage.cache_read_input_tokens
    if usage.cache_creation_input_tokens is not None:
        out["cache_creation_input_tokens"] = usage.cache_creation_input_tokens
    details = usage.input_tokens_details
    if details is not None:
        wire: dict[str, Any] = {"cached_tokens": details.cached_tokens}
        if details.cache_write_tokens is not None:
            wire["cache_write_tokens"] = details.cache_write_tokens
        if details.cache_write_tokens_details is not None:
            breakdown = details.cache_write_tokens_details
            wire["cache_write_tokens_details"] = {
                name: getattr(breakdown, name)
                for name in ("ttl_30m_tokens", "ttl_12h_tokens")
                if getattr(breakdown, name) is not None
            }
        out["input_tokens_details"] = wire
    if usage.output_tokens_details is not None:
        out["output_tokens_details"] = {
            "reasoning_tokens": usage.output_tokens_details.reasoning_tokens
        }
    return out


def _load_usage(data: dict[str, Any]) -> Usage:
    if not isinstance(data, dict):
        raise CodecError("ir: usage must be an object")
    input_details = data.get("input_tokens_details")
    output_details = data.get("output_tokens_details")
    parsed_input = None
    if input_details is not None:
        if not isinstance(input_details, dict) or "cached_tokens" not in input_details:
            raise CodecError("ir: input_tokens_details.cached_tokens is required")
        breakdown = input_details.get("cache_write_tokens_details")
        if breakdown is not None and not isinstance(breakdown, dict):
            raise CodecError("ir: cache_write_tokens_details must be an object")
        parsed_input = InputTokensDetails(
            cached_tokens=validate_count(input_details["cached_tokens"], "usage.input_tokens_details.cached_tokens"),
            cache_write_tokens=input_details.get("cache_write_tokens"),
            cache_write_tokens_details=(
                CacheWriteTokensDetails(
                    ttl_30m_tokens=breakdown.get("ttl_30m_tokens"),
                    ttl_12h_tokens=breakdown.get("ttl_12h_tokens"),
                ) if breakdown is not None else None
            ),
        )
    parsed_output = None
    if output_details is not None:
        if not isinstance(output_details, dict) or "reasoning_tokens" not in output_details:
            raise CodecError("ir: output_tokens_details.reasoning_tokens is required")
        parsed_output = OutputTokensDetails(reasoning_tokens=output_details["reasoning_tokens"])
    usage = Usage(
        input_tokens=data.get("input_tokens", 0),
        output_tokens=data.get("output_tokens", 0),
        cache_read_input_tokens=data.get("cache_read_input_tokens"),
        cache_creation_input_tokens=data.get("cache_creation_input_tokens"),
        input_tokens_details=parsed_input,
        output_tokens_details=parsed_output,
    )
    validate_usage(usage)
    return usage


# ---- Blocks ----------------------------------------------------------------


def validate_citation_value(val: str) -> None:
    if not val:
        raise CodecError("ir: citation value cannot be empty")
    try:
        obj = json.loads(val)
    except Exception as e:
        raise CodecError(f"ir: citation value must be a JSON object: {e}") from e
    if not isinstance(obj, dict):
        raise CodecError("ir: citation value must be a JSON object")
    cite_type = obj.get("type")
    if not isinstance(cite_type, str):
        raise CodecError("ir: citation value requires type field")
    if cite_type == "char_location":
        for k in obj:
            if k not in ("type", "cited_text", "document_index", "document_title", "start_char_index", "end_char_index", "file_id"):
                raise CodecError(f'ir: unknown property "{k}" on char_location citation')
        if not isinstance(obj.get("cited_text"), str):
            raise CodecError("ir: char_location citation requires cited_text")
        if not (isinstance(obj.get("document_index"), int) and not isinstance(obj.get("document_index"), bool) and obj["document_index"] >= 0):
            raise CodecError("ir: char_location citation requires document_index")
        if obj.get("document_title") is not None and not isinstance(obj.get("document_title"), str):
            raise CodecError("ir: char_location citation requires document_title")
        if not (isinstance(obj.get("start_char_index"), int) and not isinstance(obj.get("start_char_index"), bool) and obj["start_char_index"] >= 0):
            raise CodecError("ir: char_location citation requires start_char_index")
        if not (isinstance(obj.get("end_char_index"), int) and not isinstance(obj.get("end_char_index"), bool) and obj["end_char_index"] > obj["start_char_index"]):
            raise CodecError("ir: char_location citation requires end_char_index")
    elif cite_type == "page_location":
        for k in obj:
            if k not in ("type", "cited_text", "document_index", "document_title", "start_page_number", "end_page_number", "file_id"):
                raise CodecError(f'ir: unknown property "{k}" on page_location citation')
        if not isinstance(obj.get("cited_text"), str):
            raise CodecError("ir: page_location citation requires cited_text")
        if not (isinstance(obj.get("document_index"), int) and not isinstance(obj.get("document_index"), bool) and obj["document_index"] >= 0):
            raise CodecError("ir: page_location citation requires document_index")
        if obj.get("document_title") is not None and not isinstance(obj.get("document_title"), str):
            raise CodecError("ir: page_location citation requires document_title")
        if not (isinstance(obj.get("start_page_number"), int) and not isinstance(obj.get("start_page_number"), bool) and obj["start_page_number"] >= 1):
            raise CodecError("ir: page_location citation requires start_page_number")
        if not (isinstance(obj.get("end_page_number"), int) and not isinstance(obj.get("end_page_number"), bool) and obj["end_page_number"] >= obj["start_page_number"]):
            raise CodecError("ir: page_location citation requires end_page_number")
    elif cite_type == "content_block_location":
        for k in obj:
            if k not in ("type", "cited_text", "document_index", "document_title", "start_block_index", "end_block_index", "file_id"):
                raise CodecError(f'ir: unknown property "{k}" on content_block_location citation')
        if not isinstance(obj.get("cited_text"), str):
            raise CodecError("ir: content_block_location citation requires cited_text")
        if not (isinstance(obj.get("document_index"), int) and not isinstance(obj.get("document_index"), bool) and obj["document_index"] >= 0):
            raise CodecError("ir: content_block_location citation requires document_index")
        if obj.get("document_title") is not None and not isinstance(obj.get("document_title"), str):
            raise CodecError("ir: content_block_location citation requires document_title")
        if not (isinstance(obj.get("start_block_index"), int) and not isinstance(obj.get("start_block_index"), bool) and obj["start_block_index"] >= 0):
            raise CodecError("ir: content_block_location citation requires start_block_index")
        if not (isinstance(obj.get("end_block_index"), int) and not isinstance(obj.get("end_block_index"), bool) and obj["end_block_index"] > obj["start_block_index"]):
            raise CodecError("ir: content_block_location citation requires end_block_index")
    elif cite_type == "web_search_result_location":
        for k in obj:
            if k not in ("type", "cited_text", "encrypted_index", "title", "url"):
                raise CodecError(f'ir: unknown property "{k}" on web_search_result_location citation')
        if not isinstance(obj.get("cited_text"), str):
            raise CodecError("ir: web_search_result_location citation requires cited_text")
        if not isinstance(obj.get("encrypted_index"), str):
            raise CodecError("ir: web_search_result_location citation requires encrypted_index")
        if obj.get("title") is not None and not isinstance(obj.get("title"), str):
            raise CodecError("ir: web_search_result_location citation requires title")
        if not isinstance(obj.get("url"), str):
            raise CodecError("ir: web_search_result_location citation requires url")
    elif cite_type == "search_result_location":
        for k in obj:
            if k not in ("type", "cited_text", "search_result_index", "source", "title", "start_block_index", "end_block_index"):
                raise CodecError(f'ir: unknown property "{k}" on search_result_location citation')
        if not isinstance(obj.get("cited_text"), str):
            raise CodecError("ir: search_result_location citation requires cited_text")
        if not (isinstance(obj.get("search_result_index"), int) and not isinstance(obj.get("search_result_index"), bool) and obj["search_result_index"] >= 0):
            raise CodecError("ir: search_result_location citation requires search_result_index")
        if not isinstance(obj.get("source"), str):
            raise CodecError("ir: search_result_location citation requires source")
        if obj.get("title") is not None and not isinstance(obj.get("title"), str):
            raise CodecError("ir: search_result_location citation requires title")
        if not (isinstance(obj.get("start_block_index"), int) and not isinstance(obj.get("start_block_index"), bool) and obj["start_block_index"] >= 0):
            raise CodecError("ir: search_result_location citation requires start_block_index")
        if not (isinstance(obj.get("end_block_index"), int) and not isinstance(obj.get("end_block_index"), bool) and obj["end_block_index"] > obj["start_block_index"]):
            raise CodecError("ir: search_result_location citation requires end_block_index")
    else:
        raise CodecError(f"ir: unknown citation type {cite_type!r}")


def validate_citation(source: str, val: str) -> None:
    if source == "anthropic":
        validate_citation_value(val)
        return
    if source == "openai":
        if not val:
            raise CodecError("ir: citation value cannot be empty")
        try:
            obj = json.loads(val)
        except Exception as e:
            raise CodecError(f"ir: citation value must be a JSON object: {e}") from e
        if not isinstance(obj, dict):
            raise CodecError("ir: citation value must be a JSON object")
        cite_type = obj.get("type")
        if not isinstance(cite_type, str) or not cite_type:
            raise CodecError("ir: citation type must be a non-empty string")
        return
    raise CodecError(f"unknown citation source: {source}")


def _validate_web_search(identifier: str, status: str, action: object) -> None:
    from oxa.ir.web_search import inspect_web_search

    try:
        inspect_web_search(identifier, status, action)
    except ValueError as exc:
        raise CodecError(str(exc)) from exc


def load_web_search_block(data: dict[str, Any]) -> WebSearchCallBlock:
    identifier = data.get("id")
    status = data.get("status")
    action = data.get("action")
    if not isinstance(identifier, str) or not isinstance(status, str):
        raise CodecError("web_search_call requires non-empty id and status")
    _validate_web_search(identifier, status, action)
    from oxa.ir.web_search import validate_web_search_extra
    extra = data.get("extra", {})
    try:
        validate_web_search_extra(extra)
    except ValueError as exc:
        raise CodecError(str(exc)) from exc
    return WebSearchCallBlock(id=identifier, status=status, action=dict(action), extra=dict(extra))


def _check_tool_result_status(status: str, is_error: bool) -> None:
    from oxa.ir.tool_result_status import validate_tool_result_status

    try:
        validate_tool_result_status(status, is_error)
    except ValueError as exc:
        raise CodecError(str(exc)) from exc


def _check_custom_tool_result_status(status: str) -> None:
    from oxa.ir.tool_result_status import validate_custom_tool_result_status

    try:
        validate_custom_tool_result_status(status)
    except ValueError as exc:
        raise CodecError(str(exc)) from exc


def _load_tool_result_status(data: dict[str, Any]) -> str:
    value = data.get("status")
    if value is None:
        return ""
    if not isinstance(value, str):
        raise CodecError("ir: tool result status must be a string")
    return value


def dump_block(block: Block) -> dict[str, Any]:
    validate_block_standard_fields(block, "block")
    if getattr(block, "native", ()):
        raise CodecError("native is only permitted on request blocks")
    if isinstance(block, TextBlock):
        out: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": block.text}
        if block.citations:
            for c in block.citations:
                if c.source not in ("anthropic", "openai"):
                    raise CodecError(f"ir: unknown citation source {c.source!r}")
                validate_citation(c.source, c.value)
            out["citations"] = [{"source": c.source, "value": c.value} for c in block.citations]
        if block.logprobs is not None:
            out["logprobs"] = block.logprobs
        if block.signature is not None:
            out["signature"] = block.signature
        if block.phase:
            out["phase"] = block.phase
        return out
    if isinstance(block, RedactedThinkingBlock):
        return {"type": BLOCK_TYPE_REDACTED_THINKING, "data": block.data}
    if isinstance(block, EncryptedContentBlock):
        if not block.data:
            raise CodecError("encrypted_content data is required")
        return {"type": BLOCK_TYPE_ENCRYPTED_CONTENT, "data": block.data}
    if isinstance(block, ToolReferenceBlock):
        if not block.tool_name:
            raise CodecError("tool_reference requires non-empty tool_name")
        return {"type": BLOCK_TYPE_TOOL_REFERENCE, "tool_name": block.tool_name}
    if isinstance(block, ThinkingBlock):
        out: dict[str, Any] = {
            "type": BLOCK_TYPE_THINKING,
            "thinking": block.thinking,
        }
        if block.signature is not None:
            out["signature"] = block.signature
        if block.kind:
            out["kind"] = block.kind
        return out
    if isinstance(block, ImageBlock):
        has_data = bool(block.data)
        has_url = bool(block.url)
        if has_data == has_url:
            raise CodecError("image block must carry exactly one of data or url")
        if has_data:
            if not block.media_type:
                raise CodecError("image block with data requires media_type")
            return {
                "type": BLOCK_TYPE_IMAGE,
                "media_type": block.media_type,
                "data": block.data,
            }
        return {
            "type": BLOCK_TYPE_IMAGE,
            "url": block.url,
            **({"media_type": block.media_type} if block.media_type else {}),
        }
    if isinstance(block, ToolUseBlock):
        if not block.id:
            raise CodecError("tool_use block requires non-empty id")
        if not block.name:
            raise CodecError("tool_use block requires non-empty name")
        if block.input is None:
            raise CodecError("tool_use block requires input")
        return {
            "type": BLOCK_TYPE_TOOL_USE,
            "id": block.id,
            "name": block.name,
            "input": block.input,
            **({"signature": block.signature} if block.signature is not None else {}),
        }
    if isinstance(block, ToolResultBlock):
        if not block.tool_use_id:
            raise CodecError("tool_result block requires non-empty tool_use_id")
        _check_tool_result_status(block.status, block.is_error)
        res: dict[str, Any] = {
            "type": BLOCK_TYPE_TOOL_RESULT,
            "tool_use_id": block.tool_use_id,
            "content": [dump_block(b) for b in block.content],
        }
        if block.is_error:
            res["is_error"] = True
        if block.status:
            res["status"] = block.status
        return res
    if isinstance(block, CustomToolUseBlock):
        if not block.id or not block.name or not isinstance(block.input, str):
            raise CodecError("custom_tool_use requires non-empty id/name and string input")
        return {"type": BLOCK_TYPE_CUSTOM_TOOL_USE, "id": block.id, "name": block.name, "input": block.input}
    if isinstance(block, CustomToolResultBlock):
        if not block.tool_use_id:
            raise CodecError("custom_tool_result block requires non-empty tool_use_id")
        output = block.output
        if isinstance(output, list):
            if any(not isinstance(b, (TextBlock, ImageBlock)) for b in output):
                raise CodecError("custom_tool_result output array accepts only text and image blocks")
            output = [dump_block(b) for b in output]
        elif not isinstance(output, str):
            raise CodecError("custom_tool_result output must be a string or array")
        _check_custom_tool_result_status(block.status)
        res_custom: dict[str, Any] = {
            "type": BLOCK_TYPE_CUSTOM_TOOL_RESULT,
            "tool_use_id": block.tool_use_id,
            "output": output,
        }
        if block.status:
            res_custom["status"] = block.status
        return res_custom
    if isinstance(block, ApplyPatchToolUseBlock):
        if not block.id:
            raise CodecError("apply_patch_tool_use requires non-empty id")
        return {
            "type": BLOCK_TYPE_APPLY_PATCH_TOOL_USE,
            "id": block.id,
            "status": block.status,
            "operation": dump_apply_patch_operation(block.operation),
        }
    if isinstance(block, ApplyPatchToolResultBlock):
        if not block.tool_use_id:
            raise CodecError("apply_patch_tool_result requires non-empty tool_use_id")
        res = {
            "type": BLOCK_TYPE_APPLY_PATCH_TOOL_RESULT,
            "tool_use_id": block.tool_use_id,
            "status": block.status,
        }
        if block.output is not None:
            res["output"] = block.output
        return res
    if isinstance(block, CompactionItemBlock):
        return _dump_compaction_item(block)
    if isinstance(block, ServerToolUseBlock):
        return _dump_server_tool_use(block)
    if isinstance(block, WebSearchToolResultBlock):
        return _dump_web_search_tool_result(block)
    if isinstance(block, WebSearchCallBlock):
        _validate_web_search(block.id, block.status, block.action)
        from oxa.ir.web_search import validate_web_search_extra
        validate_web_search_extra(block.extra)
        return {
            "type": BLOCK_TYPE_WEB_SEARCH_CALL,
            "id": block.id,
            "status": block.status,
            "action": block.action,
            **({"extra": block.extra} if block.extra else {}),
        }
    if isinstance(block, RefusalBlock):
        res_ref: dict[str, Any] = {"type": BLOCK_TYPE_REFUSAL, "refusal": block.refusal}
        if block.category is not None:
            res_ref["category"] = block.category
        if block.phase:
            res_ref["phase"] = block.phase
        return res_ref
    raise CodecError(f"unknown block type: {type(block)}")


def dump_system_block(block: TextBlock) -> dict[str, Any]:
    if not isinstance(block, TextBlock):
        raise CodecError("system block must be text")
    out: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": block.text}
    if block.role:
        if block.role != "developer":
            raise CodecError(f"ir: system role {block.role!r} is not supported")
        out["role"] = block.role
    if block.native:
        out["native"] = [dump_native_annotation(a) for a in block.native]
    return out


def _dump_document_source(block: DocumentBlock) -> dict[str, Any]:
    has_data = bool(block.data)
    has_url = bool(block.url)
    has_file = bool(block.file_id)
    has_text = bool(block.text)
    has_content_text = bool(block.content_text)
    has_content = bool(block.content)
    if has_data + has_url + has_file + has_text + has_content_text + has_content != 1:
        raise CodecError(
            "document block must carry exactly one of data, url, file_id, text, content_text, or content"
        )
    if has_data:
        if not block.media_type:
            raise CodecError("document block with data requires media_type")
        return {
            "type": BLOCK_TYPE_DOCUMENT,
            "media_type": block.media_type,
            "data": block.data,
        }
    if has_url:
        return {
            "type": BLOCK_TYPE_DOCUMENT,
            "url": block.url,
            **({"media_type": block.media_type} if block.media_type else {}),
        }
    if has_file:
        if block.media_type:
            raise CodecError("document block with file_id must not carry media_type")
        return {"type": BLOCK_TYPE_DOCUMENT, "file_id": block.file_id}
    if has_text:
        if block.media_type != "text/plain":
            raise CodecError("document block with text requires media_type text/plain")
        return {
            "type": BLOCK_TYPE_DOCUMENT,
            "media_type": block.media_type,
            "text": block.text,
        }
    if has_content_text:
        if block.media_type:
            raise CodecError("document block with content_text must not carry media_type")
        return {"type": BLOCK_TYPE_DOCUMENT, "content_text": block.content_text}
    if block.media_type:
        raise CodecError("document block with content must not carry media_type")
    return {
        "type": BLOCK_TYPE_DOCUMENT,
        "content": [dump_request_block(item) for item in block.content],
    }


def dump_request_block(block: Block) -> dict[str, Any]:
    validate_block_standard_fields(block, "block")
    if isinstance(block, CompactionBlock):
        if block.content == "": raise CodecError("compaction content must be nonempty or null")
        out: dict[str, Any] = {"type": "compaction"}
        if block.content_present or block.content is not None: out["content"] = block.content
        if block.encrypted_content is not None: out["encrypted_content"] = block.encrypted_content
        if block.signature is not None: out["signature"] = block.signature
        if block.tool_changes is not None: out["tool_changes"] = [_dump_tool_change(c) for c in block.tool_changes]
        if block.extra is not None: out["extra"] = block.extra
    elif isinstance(block, TextBlock):
        out: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": block.text}
        if block.citations:
            for c in block.citations:
                if c.source not in ("anthropic", "openai"):
                    raise CodecError(f"ir: unknown citation source {c.source!r}")
                validate_citation(c.source, c.value)
            out["citations"] = [{"source": c.source, "value": c.value} for c in block.citations]
        if block.logprobs is not None:
            out["logprobs"] = block.logprobs
        if block.signature is not None:
            out["signature"] = block.signature
        if block.phase:
            out["phase"] = block.phase
        if block.role:
            raise CodecError("role is only permitted on system blocks")
    elif isinstance(block, RedactedThinkingBlock):
        out = {"type": BLOCK_TYPE_REDACTED_THINKING, "data": block.data}
    elif isinstance(block, EncryptedContentBlock):
        if not block.data:
            raise CodecError("encrypted_content data is required")
        out = {"type": BLOCK_TYPE_ENCRYPTED_CONTENT, "data": block.data}
    elif isinstance(block, ToolReferenceBlock):
        if not block.tool_name:
            raise CodecError("tool_reference requires non-empty tool_name")
        out = {"type": BLOCK_TYPE_TOOL_REFERENCE, "tool_name": block.tool_name}
    elif isinstance(block, ThinkingBlock):
        out = {"type": BLOCK_TYPE_THINKING, "thinking": block.thinking}
        if block.signature is not None:
            out["signature"] = block.signature
        if block.kind:
            out["kind"] = block.kind
    elif isinstance(block, ImageBlock):
        has_data = bool(block.data)
        has_url = bool(block.url)
        if has_data == has_url:
            raise CodecError("image block must carry exactly one of data or url")
        if has_data:
            if not block.media_type:
                raise CodecError("image block with data requires media_type")
            out = {
                "type": BLOCK_TYPE_IMAGE,
                "media_type": block.media_type,
                "data": block.data,
            }
        else:
            out = {
                "type": BLOCK_TYPE_IMAGE,
                "url": block.url,
                **({"media_type": block.media_type} if block.media_type else {}),
            }
    elif isinstance(block, DocumentBlock):
        out = _dump_document_source(block)
    elif isinstance(block, AudioBlock):
        error = validate_audio_source_value(block.source)
        if error is not None:
            raise CodecError(error)
        if block.source.type == "inline":
            out = {
                "type": BLOCK_TYPE_AUDIO,
                "source": {
                    "type": "inline",
                    "media_type": block.source.media_type,
                    "data": block.source.data,
                },
            }
        else:
            out = {
                "type": BLOCK_TYPE_AUDIO,
                "source": {
                    "type": "reference",
                    "provider": block.source.provider,
                    "reference_type": block.source.reference_type,
                    "value": block.source.value,
                    **(
                        {"media_type": block.source.media_type}
                        if block.source.media_type is not None
                        else {}
                    ),
                },
            }
    elif isinstance(block, ToolUseBlock):
        if not block.id:
            raise CodecError("tool_use block requires non-empty id")
        if not block.name:
            raise CodecError("tool_use block requires non-empty name")
        if block.input is None:
            raise CodecError("tool_use block requires input")
        out = {
            "type": BLOCK_TYPE_TOOL_USE,
            "id": block.id,
            "name": block.name,
            "input": block.input,
            **({"signature": block.signature} if block.signature is not None else {}),
        }
    elif isinstance(block, ToolResultBlock):
        if not block.tool_use_id:
            raise CodecError("tool_result block requires non-empty tool_use_id")
        _check_tool_result_status(block.status, block.is_error)
        out = {
            "type": BLOCK_TYPE_TOOL_RESULT,
            "tool_use_id": block.tool_use_id,
            "content": [dump_request_block(b) for b in block.content],
        }
        if block.is_error:
            out["is_error"] = True
        if block.status:
            out["status"] = block.status
    elif isinstance(block, CustomToolUseBlock):
        if not block.id or not block.name or not isinstance(block.input, str):
            raise CodecError("custom_tool_use requires non-empty id/name and string input")
        out = {"type": BLOCK_TYPE_CUSTOM_TOOL_USE, "id": block.id, "name": block.name, "input": block.input}
    elif isinstance(block, CustomToolResultBlock):
        if not block.tool_use_id:
            raise CodecError("custom_tool_result block requires non-empty tool_use_id")
        output = block.output
        if isinstance(output, list):
            if any(not isinstance(b, (TextBlock, ImageBlock, AudioBlock)) for b in output):
                raise CodecError("custom_tool_result output array accepts only text, image, and audio blocks")
            output_dumped = [dump_request_block(b) for b in output]
        elif not isinstance(output, str):
            raise CodecError("custom_tool_result output must be a string or array")
        else:
            output_dumped = output
        _check_custom_tool_result_status(block.status)
        out = {"type": BLOCK_TYPE_CUSTOM_TOOL_RESULT, "tool_use_id": block.tool_use_id, "output": output_dumped}
        if block.status:
            out["status"] = block.status
    elif isinstance(block, ApplyPatchToolUseBlock):
        if not block.id:
            raise CodecError("apply_patch_tool_use requires non-empty id")
        out = {
            "type": BLOCK_TYPE_APPLY_PATCH_TOOL_USE,
            "id": block.id,
            "status": block.status,
            "operation": dump_apply_patch_operation(block.operation),
        }
    elif isinstance(block, ApplyPatchToolResultBlock):
        if not block.tool_use_id:
            raise CodecError("apply_patch_tool_result requires non-empty tool_use_id")
        out = {
            "type": BLOCK_TYPE_APPLY_PATCH_TOOL_RESULT,
            "tool_use_id": block.tool_use_id,
            "status": block.status,
        }
        if block.output is not None:
            out["output"] = block.output
    elif isinstance(block, CompactionItemBlock):
        out = _dump_compaction_item(block)
    elif isinstance(block, ServerToolUseBlock):
        out = _dump_server_tool_use(block)
    elif isinstance(block, WebSearchToolResultBlock):
        out = _dump_web_search_tool_result(block)
    elif isinstance(block, WebSearchCallBlock):
        _validate_web_search(block.id, block.status, block.action)
        from oxa.ir.web_search import validate_web_search_extra
        validate_web_search_extra(block.extra)
        out = {
            "type": BLOCK_TYPE_WEB_SEARCH_CALL,
            "id": block.id,
            "status": block.status,
            "action": block.action,
            **({"extra": block.extra} if block.extra else {}),
        }
    elif isinstance(block, RefusalBlock):
        out = {"type": BLOCK_TYPE_REFUSAL, "refusal": block.refusal}
        if block.category is not None:
            out["category"] = block.category
        if block.phase:
            out["phase"] = block.phase
    else:
        raise CodecError(f"unknown block type: {type(block)}")

    if getattr(block, "native", ()):
        out["native"] = [dump_native_annotation(a) for a in block.native]
    return out


def dump_apply_patch_operation(op: ApplyPatchOperation) -> dict[str, Any]:
    if isinstance(op, (ApplyPatchCreateFileOperation, ApplyPatchUpdateFileOperation)):
        return {"type": op.type, "path": op.path, "diff": op.diff}
    if isinstance(op, ApplyPatchDeleteFileOperation):
        return {"type": op.type, "path": op.path}
    raise CodecError(f"unknown apply patch operation: {type(op)}")


def load_apply_patch_operation(data: dict[str, Any]) -> ApplyPatchOperation:
    if not isinstance(data, dict):
        raise CodecError("operation must be a dict")
    kind = data.get("type")
    path = data.get("path")
    if not isinstance(path, str):
        raise CodecError("operation path must be a string")
    if kind == "create_file":
        diff = data.get("diff")
        if not isinstance(diff, str):
            raise CodecError("create_file operation requires diff string")
        return ApplyPatchCreateFileOperation(path=path, diff=diff)
    if kind == "update_file":
        diff = data.get("diff")
        if not isinstance(diff, str):
            raise CodecError("update_file operation requires diff string")
        return ApplyPatchUpdateFileOperation(path=path, diff=diff)
    if kind == "delete_file":
        if "diff" in data:
            raise CodecError("delete_file operation must not carry diff")
        return ApplyPatchDeleteFileOperation(path=path)
    raise CodecError(f"unknown apply patch operation type: {kind}")


def load_apply_patch_call_status(status: Any) -> str:
    if status not in ("in_progress", "completed"):
        raise CodecError(f"invalid apply_patch_call status: {status}")
    return status


def load_apply_patch_result_status(status: Any) -> str:
    if status not in ("completed", "failed"):
        raise CodecError(f"invalid apply_patch_call_output status: {status}")
    return status


def load_block(data: dict[str, Any]) -> Block:
    if "native" in data:
        raise CodecError("native is only permitted on request blocks")
    kind = data.get("type")
    if kind == BLOCK_TYPE_DOCUMENT:
        raise CodecError('unknown block type "document"')
    if kind == BLOCK_TYPE_TEXT:
        cites = None
        if "citations" in data:
            c_raw = data["citations"]
            if not isinstance(c_raw, list):
                raise CodecError("citations must be an array")
            cites = []
            for item in c_raw:
                if not isinstance(item, dict) or item.get("source") not in ("anthropic", "openai"):
                    raise CodecError("unknown citation source")
                val = item.get("value")
                if not isinstance(val, str):
                    raise CodecError("citation value must be a string")
                validate_citation(item["source"], val)
                cites.append(TextCitation(source=item["source"], value=val))
        logprobs = data.get("logprobs")
        if logprobs is not None and not isinstance(logprobs, str):
            raise CodecError("logprobs must be a string")
        return TextBlock(
            text=data["text"],
            citations=tuple(cites) if cites else None,
            logprobs=logprobs,
            signature=data.get("signature"),
            phase=optional_enum(data.get("phase"), ("commentary", "final_answer"), "block.phase"),
        )
    if kind == BLOCK_TYPE_REDACTED_THINKING:
        d = data.get("data")
        if not isinstance(d, str):
            raise CodecError("redacted_thinking requires string data")
        return RedactedThinkingBlock(data=d)
    if kind == BLOCK_TYPE_ENCRYPTED_CONTENT:
        d = data.get("data")
        if not isinstance(d, str) or not d:
            raise CodecError("encrypted_content requires non-empty string data")
        return EncryptedContentBlock(data=d)
    if kind == BLOCK_TYPE_TOOL_REFERENCE:
        tname = data.get("tool_name")
        if not isinstance(tname, str) or not tname:
            raise CodecError("tool_reference requires non-empty string tool_name")
        return ToolReferenceBlock(tool_name=tname)
    if kind == BLOCK_TYPE_THINKING:
        return ThinkingBlock(
            thinking=data["thinking"], signature=data.get("signature"),
            kind=optional_enum(data.get("kind"), ("summary", "reasoning_text"), "block.kind"),
        )
    if kind == BLOCK_TYPE_IMAGE:
        return ImageBlock(
            media_type=data.get("media_type"),
            data=data.get("data"),
            url=data.get("url"),
        )
    if kind == BLOCK_TYPE_TOOL_USE:
        return ToolUseBlock(
            id=data["id"],
            name=data["name"],
            input=data["input"],
            signature=data.get("signature"),
        )
    if kind == BLOCK_TYPE_TOOL_RESULT:
        content_raw = data.get("content", [])
        is_error = bool(data.get("is_error", False))
        status = _load_tool_result_status(data)
        _check_tool_result_status(status, is_error)
        return ToolResultBlock(
            tool_use_id=data["tool_use_id"],
            content=[load_block(b) for b in content_raw],
            is_error=is_error,
            status=status,
        )
    if kind == BLOCK_TYPE_CUSTOM_TOOL_USE:
        call_id, name, input_text = data.get("id"), data.get("name"), data.get("input")
        if not isinstance(call_id, str) or not call_id or not isinstance(name, str) or not name or not isinstance(input_text, str):
            raise CodecError("custom_tool_use requires non-empty id/name and string input")
        return CustomToolUseBlock(id=call_id, name=name, input=input_text)
    if kind == BLOCK_TYPE_CUSTOM_TOOL_RESULT:
        call_id, output = data.get("tool_use_id"), data.get("output")
        if not isinstance(call_id, str) or not call_id:
            raise CodecError("custom_tool_result requires non-empty tool_use_id")
        if isinstance(output, list):
            blocks = [load_block(b) for b in output]
            if any(not isinstance(b, (TextBlock, ImageBlock)) for b in blocks):
                raise CodecError("custom_tool_result output array accepts only text and image blocks")
            output = blocks
        elif not isinstance(output, str):
            raise CodecError("custom_tool_result output must be a string or array")
        status = _load_tool_result_status(data)
        _check_custom_tool_result_status(status)
        return CustomToolResultBlock(tool_use_id=call_id, output=output, status=status)
    if kind == BLOCK_TYPE_APPLY_PATCH_TOOL_USE:
        call_id = data.get("id")
        if not isinstance(call_id, str) or not call_id:
            raise CodecError("apply_patch_tool_use requires non-empty id")
        return ApplyPatchToolUseBlock(
            id=call_id,
            status=load_apply_patch_call_status(data.get("status")),
            operation=load_apply_patch_operation(data.get("operation")),
        )
    if kind == BLOCK_TYPE_APPLY_PATCH_TOOL_RESULT:
        call_id = data.get("tool_use_id")
        if not isinstance(call_id, str) or not call_id:
            raise CodecError("apply_patch_tool_result requires non-empty tool_use_id")
        output = data.get("output")
        if output is not None and not isinstance(output, str):
            raise CodecError("apply_patch_tool_result output must be a string")
        return ApplyPatchToolResultBlock(
            tool_use_id=call_id,
            status=load_apply_patch_result_status(data.get("status")),
            output=output,
        )
    if kind == BLOCK_TYPE_COMPACTION_ITEM:
        return _load_compaction_item(data)
    if kind == BLOCK_TYPE_SERVER_TOOL_USE:
        return _load_server_tool_use(data, ())
    if kind == BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT:
        return _load_web_search_tool_result(data, ())
    if kind == BLOCK_TYPE_WEB_SEARCH_CALL:
        return load_web_search_block(data)
    if kind == BLOCK_TYPE_REFUSAL:
        refusal_val = data.get("refusal")
        if not isinstance(refusal_val, str):
            raise CodecError("refusal block requires refusal string")
        cat_val = data.get("category")
        if cat_val is not None and not isinstance(cat_val, str):
            raise CodecError("refusal block category must be a string")
        return RefusalBlock(
            refusal=refusal_val, category=cat_val,
            phase=optional_enum(data.get("phase"), ("commentary", "final_answer"), "block.phase"),
        )
    raise CodecError(f"unknown block discriminant: {kind}")


def load_request_block(data: dict[str, Any]) -> Block:
    if "role" in data:
        raise CodecError("role is only permitted on system blocks")
    native = tuple(load_native_annotation(a) for a in data.get("native", []))
    kind = data.get("type")
    if kind == "compaction":
        if "content" in data and data["content"] is not None and (not isinstance(data["content"], str) or not data["content"]):
            raise CodecError("compaction content must be nonempty or null")
        for key in ("encrypted_content", "signature"):
            if key in data and not isinstance(data[key], str): raise CodecError(f"compaction {key} must be a string")
        changes = data.get("tool_changes")
        if "tool_changes" in data and not isinstance(changes, list): raise CodecError("compaction tool_changes must be an array")
        return CompactionBlock(content=data.get("content"), content_present="content" in data, encrypted_content=data.get("encrypted_content"), signature=data.get("signature"), tool_changes=[_load_tool_change(c) for c in changes] if changes is not None else None, native=native, extra=data.get("extra"))
    if kind == BLOCK_TYPE_TEXT:
        cites = None
        if "citations" in data:
            c_raw = data["citations"]
            if not isinstance(c_raw, list):
                raise CodecError("citations must be an array")
            cites = []
            for item in c_raw:
                if not isinstance(item, dict) or item.get("source") not in ("anthropic", "openai"):
                    raise CodecError("unknown citation source")
                val = item.get("value")
                if not isinstance(val, str):
                    raise CodecError("citation value must be a string")
                validate_citation(item["source"], val)
                cites.append(TextCitation(source=item["source"], value=val))
        logprobs = data.get("logprobs")
        if logprobs is not None and not isinstance(logprobs, str):
            raise CodecError("logprobs must be a string")
        return TextBlock(
            text=data["text"],
            citations=tuple(cites) if cites else None,
            native=native,
            logprobs=logprobs,
            signature=data.get("signature"),
            phase=optional_enum(data.get("phase"), ("commentary", "final_answer"), "block.phase"),
        )
    if kind == BLOCK_TYPE_REDACTED_THINKING:
        d = data.get("data")
        if not isinstance(d, str):
            raise CodecError("redacted_thinking requires string data")
        return RedactedThinkingBlock(data=d, native=native)
    if kind == BLOCK_TYPE_ENCRYPTED_CONTENT:
        d = data.get("data")
        if not isinstance(d, str) or not d:
            raise CodecError("encrypted_content requires non-empty string data")
        return EncryptedContentBlock(data=d, native=native)
    if kind == BLOCK_TYPE_TOOL_REFERENCE:
        tname = data.get("tool_name")
        if not isinstance(tname, str) or not tname:
            raise CodecError("tool_reference requires non-empty string tool_name")
        return ToolReferenceBlock(tool_name=tname, native=native)
    if kind == BLOCK_TYPE_THINKING:
        return ThinkingBlock(
            thinking=data["thinking"], signature=data.get("signature"), native=native,
            kind=optional_enum(data.get("kind"), ("summary", "reasoning_text"), "block.kind"),
        )
    if kind == BLOCK_TYPE_IMAGE:
        return ImageBlock(
            media_type=data.get("media_type"),
            data=data.get("data"),
            url=data.get("url"),
            native=native,
        )
    if kind == BLOCK_TYPE_DOCUMENT:
        raw_content = data.get("content")
        content: tuple[Block, ...] = ()
        if "content" in data:
            if not isinstance(raw_content, list):
                raise CodecError("document content must be an array")
            loaded: list[Block] = []
            for index, item in enumerate(raw_content):
                if not isinstance(item, dict):
                    raise CodecError(f"document content[{index}] must be an object")
                loaded.append(load_request_block(item))
            content = tuple(loaded)
        return DocumentBlock(
            media_type=data.get("media_type"),
            data=data.get("data"),
            url=data.get("url"),
            file_id=data.get("file_id"),
            text=data.get("text"),
            content_text=data.get("content_text"),
            content=content,
            native=native,
        )
    if kind == BLOCK_TYPE_AUDIO:
        source = data.get("source")
        if not isinstance(source, dict):
            raise CodecError("audio block requires a source object")
        source_type = source.get("type")
        allowed = ({"type", "media_type", "data"} if source_type == "inline" else
                   {"type", "provider", "reference_type", "value", "media_type"})
        if source.keys() - allowed:
            raise CodecError("audio source has unexpected fields")
        if source_type == "inline":
            media = source.get("media_type")
            payload = source.get("data")
            if (
                not isinstance(media, str)
                or not media.lower().startswith("audio/")
                or media.lower() == "audio/"
                or not isinstance(payload, str)
                or not payload
            ):
                raise CodecError("audio block has an invalid inline source")
            return AudioBlock(
                source=AudioSource(type="inline", media_type=media, data=payload),
                native=native,
            )
        if source_type == "reference":
            provider = source.get("provider")
            reference_type = source.get("reference_type")
            value = source.get("value")
            media = source.get("media_type")
            valid = (provider == "openai" and reference_type == "file_id") or (
                provider == "google"
                and reference_type == "file_uri"
                and isinstance(media, str)
                and len(media) > len("audio/")
                and media.lower().startswith("audio/")
            )
            if (
                not valid
                or not isinstance(value, str)
                or not value
                or (
                    media is not None
                    and (
                        not isinstance(media, str)
                        or len(media) <= len("audio/")
                        or not media.lower().startswith("audio/")
                    )
                )
            ):
                raise CodecError("audio block has an invalid reference source")
            return AudioBlock(
                source=AudioSource(
                    type="reference",
                    provider=provider,
                    reference_type=reference_type,
                    value=value,
                    media_type=media,
                ),
                native=native,
            )
        raise CodecError("audio block has an invalid source type")
    if kind == BLOCK_TYPE_TOOL_USE:
        return ToolUseBlock(
            id=data["id"],
            name=data["name"],
            input=data["input"],
            native=native,
            signature=data.get("signature"),
        )
    if kind == BLOCK_TYPE_TOOL_RESULT:
        content_raw = data.get("content", [])
        is_error = bool(data.get("is_error", False))
        status = _load_tool_result_status(data)
        _check_tool_result_status(status, is_error)
        return ToolResultBlock(
            tool_use_id=data["tool_use_id"],
            content=[load_request_block(b) for b in content_raw],
            is_error=is_error,
            status=status,
            native=native,
        )
    if kind == BLOCK_TYPE_CUSTOM_TOOL_USE:
        call_id, name, input_text = data.get("id"), data.get("name"), data.get("input")
        if not isinstance(call_id, str) or not call_id or not isinstance(name, str) or not name or not isinstance(input_text, str):
            raise CodecError("custom_tool_use requires non-empty id/name and string input")
        return CustomToolUseBlock(id=call_id, name=name, input=input_text, native=native)
    if kind == BLOCK_TYPE_CUSTOM_TOOL_RESULT:
        call_id, output = data.get("tool_use_id"), data.get("output")
        if not isinstance(call_id, str) or not call_id:
            raise CodecError("custom_tool_result requires non-empty tool_use_id")
        if isinstance(output, list):
            blocks = [load_request_block(b) for b in output]
            if any(not isinstance(b, (TextBlock, ImageBlock, AudioBlock)) for b in blocks):
                raise CodecError("custom_tool_result output array accepts only text, image, and audio blocks")
            output = blocks
        elif not isinstance(output, str):
            raise CodecError("custom_tool_result output must be a string or array")
        status = _load_tool_result_status(data)
        _check_custom_tool_result_status(status)
        return CustomToolResultBlock(tool_use_id=call_id, output=output, status=status, native=native)
    if kind == BLOCK_TYPE_APPLY_PATCH_TOOL_USE:
        call_id = data.get("id")
        if not isinstance(call_id, str) or not call_id:
            raise CodecError("apply_patch_tool_use requires non-empty id")
        return ApplyPatchToolUseBlock(
            id=call_id,
            status=load_apply_patch_call_status(data.get("status")),
            operation=load_apply_patch_operation(data.get("operation")),
            native=native,
        )
    if kind == BLOCK_TYPE_APPLY_PATCH_TOOL_RESULT:
        call_id = data.get("tool_use_id")
        if not isinstance(call_id, str) or not call_id:
            raise CodecError("apply_patch_tool_result requires non-empty tool_use_id")
        output = data.get("output")
        if output is not None and not isinstance(output, str):
            raise CodecError("apply_patch_tool_result output must be a string")
        return ApplyPatchToolResultBlock(
            tool_use_id=call_id,
            status=load_apply_patch_result_status(data.get("status")),
            output=output,
            native=native,
        )
    if kind == BLOCK_TYPE_COMPACTION_ITEM:
        if native:
            raise CodecError("compaction_item does not support native annotations")
        return _load_compaction_item(data)
    if kind == BLOCK_TYPE_SERVER_TOOL_USE:
        return _load_server_tool_use(data, native)
    if kind == BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT:
        return _load_web_search_tool_result(data, native)
    if kind == BLOCK_TYPE_WEB_SEARCH_CALL:
        return load_web_search_block(data)
    if kind == BLOCK_TYPE_REFUSAL:
        refusal_val = data.get("refusal")
        if not isinstance(refusal_val, str):
            raise CodecError("refusal block requires refusal string")
        cat_val = data.get("category")
        if cat_val is not None and not isinstance(cat_val, str):
            raise CodecError("refusal block category must be a string")
        return RefusalBlock(
            refusal=refusal_val, category=cat_val, native=native,
            phase=optional_enum(data.get("phase"), ("commentary", "final_answer"), "block.phase"),
        )
    raise CodecError(f"unknown block discriminant: {kind}")


def _dump_compaction_item(block: CompactionItemBlock) -> dict[str, Any]:
    if not block.encrypted_content:
        raise CodecError("ir: compaction_item encrypted_content is required")
    out: dict[str, Any] = {
        "type": BLOCK_TYPE_COMPACTION_ITEM,
        "encrypted_content": block.encrypted_content,
    }
    if block.id:
        out["id"] = block.id
    if block.created_by:
        out["created_by"] = block.created_by
    return out


def _load_compaction_item(data: dict[str, Any]) -> CompactionItemBlock:
    cipher = data.get("encrypted_content")
    if not isinstance(cipher, str) or not cipher:
        raise CodecError("ir: compaction_item encrypted_content is required")
    ident = data.get("id", "")
    created = data.get("created_by", "")
    if not isinstance(ident, str) or not isinstance(created, str):
        raise CodecError("ir: compaction_item id and created_by must be strings")
    return CompactionItemBlock(encrypted_content=cipher, id=ident, created_by=created)


def _dump_server_tool_use(block: ServerToolUseBlock) -> dict[str, Any]:
    if not block.id:
        raise CodecError("ir: server_tool_use requires id")
    if block.name != "web_search":
        raise CodecError('ir: server_tool_use name must be "web_search"')
    if not isinstance(block.input, str) or not block.input:
        raise CodecError("ir: server_tool_use requires input")
    out: dict[str, Any] = {
        "type": BLOCK_TYPE_SERVER_TOOL_USE,
        "id": block.id,
        "name": "web_search",
        "input": block.input,
    }
    if block.caller is not None:
        out["caller"] = block.caller
    return out


def _dump_web_search_tool_result(block: WebSearchToolResultBlock) -> dict[str, Any]:
    if not block.tool_use_id:
        raise CodecError("ir: web_search_tool_result requires tool_use_id")
    if not isinstance(block.content, str) or not block.content:
        raise CodecError("ir: web_search_tool_result requires content")
    out: dict[str, Any] = {
        "type": BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT,
        "tool_use_id": block.tool_use_id,
        "content": block.content,
    }
    if block.caller is not None:
        out["caller"] = block.caller
    return out


def _load_server_tool_use(data: dict[str, Any], native: tuple[NativeAnnotation, ...]) -> ServerToolUseBlock:
    ident = data.get("id")
    if not isinstance(ident, str) or not ident:
        raise CodecError("ir: server_tool_use requires id")
    if data.get("name") != "web_search":
        raise CodecError('ir: server_tool_use name must be "web_search"')
    value = data.get("input")
    if not isinstance(value, str) or not value:
        raise CodecError("ir: server_tool_use requires input")
    caller = data.get("caller")
    if caller is not None and not isinstance(caller, str):
        raise CodecError("ir: server_tool_use caller must be a string")
    return ServerToolUseBlock(id=ident, input=value, caller=caller, native=native)


def _load_web_search_tool_result(data: dict[str, Any], native: tuple[NativeAnnotation, ...]) -> WebSearchToolResultBlock:
    tool_use_id = data.get("tool_use_id")
    if not isinstance(tool_use_id, str) or not tool_use_id:
        raise CodecError("ir: web_search_tool_result requires tool_use_id")
    content = data.get("content")
    if not isinstance(content, str) or not content:
        raise CodecError("ir: web_search_tool_result requires content")
    caller = data.get("caller")
    if caller is not None and not isinstance(caller, str):
        raise CodecError("ir: web_search_tool_result caller must be a string")
    return WebSearchToolResultBlock(tool_use_id=tool_use_id, content=content, caller=caller, native=native)


def _dump_compaction_checkpoint(item: CompactionItem) -> dict[str, Any]:
    out: dict[str, Any] = {
        "encrypted_content": item.encrypted_content,
        "after_message": item.after_message,
    }
    if item.id:
        out["id"] = item.id
    if item.created_by:
        out["created_by"] = item.created_by
    return out


def _load_compaction_checkpoints(raw: Any, message_count: int) -> list[CompactionItem]:
    if raw is None:
        return []
    if not isinstance(raw, list):
        raise CodecError("compaction_items must be an array")
    items: list[CompactionItem] = []
    for index, entry in enumerate(raw):
        if not isinstance(entry, dict):
            raise CodecError(f"compaction_items[{index}] must be an object")
        cipher = entry.get("encrypted_content")
        if not isinstance(cipher, str) or not cipher:
            raise CodecError(f"ir: compaction_items[{index}].encrypted_content is required")
        after = entry.get("after_message")
        if not isinstance(after, int) or isinstance(after, bool) or after < -1 or after >= message_count:
            raise CodecError(f"ir: compaction_items[{index}].after_message is out of range")
        ident = entry.get("id", "")
        created = entry.get("created_by", "")
        if not isinstance(ident, str) or not isinstance(created, str):
            raise CodecError(f"ir: compaction_items[{index}] id and created_by must be strings")
        items.append(CompactionItem(encrypted_content=cipher, after_message=after, id=ident, created_by=created))
    return items


# ---- Deltas & Events -------------------------------------------------------


def dump_delta(delta: Delta) -> dict[str, Any]:
    if isinstance(delta, TextDelta):
        return {"type": DELTA_TYPE_TEXT_DELTA, "text": delta.text}
    if isinstance(delta, InputJsonDelta):
        return {"type": DELTA_TYPE_INPUT_JSON_DELTA, "partial_json": delta.partial_json}
    if isinstance(delta, ThinkingDelta):
        return {"type": DELTA_TYPE_THINKING_DELTA, "text": delta.text}
    if isinstance(delta, SignatureDelta):
        return {"type": DELTA_TYPE_SIGNATURE_DELTA, "signature": delta.signature}
    if isinstance(delta, CustomToolInputDelta):
        return {"type": DELTA_TYPE_CUSTOM_TOOL_INPUT_DELTA, "text": delta.text}
    if isinstance(delta, CitationDelta):
        if delta.citation.source not in ("anthropic", "openai"):
            raise CodecError(f"unknown citation source: {delta.citation.source}")
        validate_citation(delta.citation.source, delta.citation.value)
        return {
            "type": DELTA_TYPE_CITATION,
            "citation": {"source": delta.citation.source, "value": delta.citation.value},
        }
    raise CodecError(f"unknown delta type: {type(delta)}")


def load_delta(data: dict[str, Any]) -> Delta:
    kind = data.get("type")
    if kind == DELTA_TYPE_TEXT_DELTA:
        return TextDelta(text=data["text"])
    if kind == DELTA_TYPE_INPUT_JSON_DELTA:
        return InputJsonDelta(partial_json=data["partial_json"])
    if kind == DELTA_TYPE_THINKING_DELTA:
        return ThinkingDelta(text=data["text"])
    if kind == DELTA_TYPE_SIGNATURE_DELTA:
        return SignatureDelta(signature=data["signature"])
    if kind == DELTA_TYPE_CUSTOM_TOOL_INPUT_DELTA:
        return CustomToolInputDelta(text=data["text"])
    if kind == DELTA_TYPE_CITATION:
        c = data.get("citation")
        if not isinstance(c, dict) or c.get("source") not in ("anthropic", "openai"):
            raise CodecError("unknown citation source")
        val = c.get("value")
        if not isinstance(val, str):
            raise CodecError("citation value must be a string")
        validate_citation(c["source"], val)
        return CitationDelta(citation=TextCitation(source=c["source"], value=val))
    raise CodecError(f"unknown delta discriminant: {kind}")


def dump_resumption(resumption: Resumption) -> dict[str, Any]:
    if not isinstance(resumption.type, str) or not resumption.type:
        raise CodecError("ir: resumption type cannot be empty")
    if resumption.token is not None and not isinstance(resumption.token, str):
        raise CodecError("ir: resumption token must be a string")
    out: dict[str, Any] = {"type": resumption.type}
    if resumption.token is not None:
        out["token"] = resumption.token
    return out


def load_resumption(data: Any) -> Resumption:
    if not isinstance(data, dict):
        raise CodecError("ir: resumption must be an object")
    for key in data:
        if key not in ("type", "token"):
            raise CodecError(f"ir: unknown resumption member {key!r}")
    kind = data.get("type")
    if not isinstance(kind, str) or not kind:
        raise CodecError("ir: resumption type must be a non-empty string")
    token = data.get("token")
    if "token" in data and not isinstance(token, str):
        raise CodecError("ir: resumption token must be a string")
    return Resumption(type=kind, token=token)


def dump_event(event: Event) -> dict[str, Any]:
    if isinstance(event, MessageStart):
        return {
            "type": EVENT_TYPE_MESSAGE_START,
            "id": event.id,
            "model": event.model,
        }
    if isinstance(event, ContentBlockStart):
        return {
            "type": EVENT_TYPE_CONTENT_BLOCK_START,
            "index": event.index,
            "block": dump_block(event.block),
        }
    if isinstance(event, ContentBlockDelta):
        return {
            "type": EVENT_TYPE_CONTENT_BLOCK_DELTA,
            "index": event.index,
            "delta": dump_delta(event.delta),
        }
    if isinstance(event, ContentBlockStop):
        return {
            "type": EVENT_TYPE_CONTENT_BLOCK_STOP,
            "index": event.index,
        }
    if isinstance(event, MessageDelta):
        out: dict[str, Any] = {
            "type": EVENT_TYPE_MESSAGE_DELTA,
            "stop_reason": event.stop_reason,
            "usage": _dump_usage(event.usage),
        }
        if event.stop_reason == STOP_STOP_SEQUENCE:
            if event.stop_sequence:
                out["stop_sequence"] = event.stop_sequence
        elif event.stop_sequence is not None:
            raise CodecError("stop_sequence is only permitted when stop_reason is stop_sequence")
        if event.resumption is not None:
            out["resumption"] = dump_resumption(event.resumption)
        return out
    if isinstance(event, MessageDone):
        return {"type": EVENT_TYPE_MESSAGE_DONE}
    raise CodecError(f"unknown event type: {type(event)}")


def load_event(data: dict[str, Any]) -> Event:
    kind = data.get("type")
    if kind == EVENT_TYPE_MESSAGE_START:
        return MessageStart(id=data["id"], model=data["model"])
    if kind == EVENT_TYPE_CONTENT_BLOCK_START:
        return ContentBlockStart(index=int(data["index"]), block=load_block(data["block"]))
    if kind == EVENT_TYPE_CONTENT_BLOCK_DELTA:
        return ContentBlockDelta(index=int(data["index"]), delta=load_delta(data["delta"]))
    if kind == EVENT_TYPE_CONTENT_BLOCK_STOP:
        return ContentBlockStop(index=int(data["index"]))
    if kind == EVENT_TYPE_MESSAGE_DELTA:
        usage_data = data.get("usage", {})
        usage = _load_usage(usage_data)
        return MessageDelta(
            stop_reason=data["stop_reason"],
            usage=usage,
            stop_sequence=data.get("stop_sequence"),
            resumption=load_resumption(data["resumption"]) if "resumption" in data else None,
        )
    if kind == EVENT_TYPE_MESSAGE_DONE:
        return MessageDone()
    raise CodecError(f"unknown event discriminant: {kind}")


# ---- Request ---------------------------------------------------------------


def _validate_tool_change(change: ToolChange) -> None:
    if change.op not in ("add", "remove") or (change.tool is None) == (change.ref is None) or (change.op == "remove" and change.tool is not None):
        raise CodecError("invalid tool change")
    if change.ref is not None:
        ref = change.ref
        valid = ((ref.type == "tool_reference" and isinstance(ref.name, str) and bool(ref.name) and ref.server_name is None)
                 or (ref.type == "mcp_tool_reference" and isinstance(ref.name, str) and bool(ref.name) and isinstance(ref.server_name, str) and bool(ref.server_name))
                 or (ref.type == "mcp_toolset_reference" and ref.name is None and isinstance(ref.server_name, str) and bool(ref.server_name)))
        if not valid: raise CodecError("invalid tool change reference")
        if ref.extra is not None and not isinstance(ref.extra, dict): raise CodecError("tool reference extra must be an object")
    for key in ("extra", "tool_extra", "definition_extra"):
        value = getattr(change, key)
        if value is not None and not isinstance(value, dict): raise CodecError(f"tool change {key} must be an object")


def validate_tool_availability(req: Request) -> None:
    """Validates compaction item fields and placement, positional tool-change bounds, and change shapes."""
    for i, message in enumerate(req.messages):
        for j, block in enumerate(message.content):
            if isinstance(block, CompactionBlock):
                if i != 0 or j != 0: raise CodecError("compaction must be the first block of the first message")
                if block.content is not None and (not isinstance(block.content, str) or not block.content): raise CodecError("invalid compaction content")
                for change in block.tool_changes or (): _validate_tool_change(change)
    for i, item in enumerate(req.compaction_items):
        if not isinstance(item.encrypted_content, str) or not item.encrypted_content:
            raise CodecError(f"ir: compaction_items[{i}].encrypted_content is required")
        if not isinstance(item.id, str):
            raise CodecError(f"ir: compaction_items[{i}].id must be a string")
        if not isinstance(item.created_by, str):
            raise CodecError(f"ir: compaction_items[{i}].created_by must be a string")
        after = item.after_message
        if type(after) is not int or after < -1 or after >= len(req.messages):
            raise CodecError(f"ir: compaction_items[{i}].after_message is out of range")
    for i, group in enumerate(req.tool_change_groups):
        if (type(group.message_index) is not int or type(group.content_index) is not int or group.message_index < 0
                or group.message_index > len(req.messages) or group.content_index < -1
                or (group.content_index >= 0 and (group.message_index >= len(req.messages)
                    or group.content_index > len(req.messages[group.message_index].content)))):
            raise CodecError(f"invalid tool_change_groups[{i}] position")
        if not isinstance(group.parts, list): raise CodecError("tool change parts must be an array")
        if group.id is not None and not isinstance(group.id, str): raise CodecError("tool change group id must be a string")
        if group.extra is not None and not isinstance(group.extra, dict): raise CodecError("tool change group extra must be an object")
        for part in group.parts:
            if part.type == "tool_change" and part.change is not None and part.text is None: _validate_tool_change(part.change)
            elif part.type != "text" or not isinstance(part.text, str) or part.change is not None: raise CodecError("invalid tool change part")


def _dump_tool_change(change: ToolChange) -> dict[str, Any]:
    _validate_tool_change(change)
    if change.op not in ("add", "remove") or (change.tool is None) == (change.ref is None) or (change.op == "remove" and change.tool is not None):
        raise CodecError("invalid tool change")
    result: dict[str, Any] = {"op": change.op}
    if change.tool is not None:
        result["tool"] = dump_request(Request(model="m", messages=[Message(role="user", content=[TextBlock(text="")])], tools=[change.tool]))["tools"][0]
    if change.ref is not None:
        ref = change.ref
        result["ref"] = {"type": ref.type, **({"name": ref.name} if ref.name is not None else {}), **({"server_name": ref.server_name} if ref.server_name is not None else {}), **({"extra": ref.extra} if ref.extra is not None else {})}
    if change.native:
        result["native"] = [dump_native_annotation(a) for a in change.native]
    for key in ("extra", "tool_extra", "definition_extra"):
        value = getattr(change, key)
        if value is not None: result[key] = value
    return result


def _load_tool_change(data: dict[str, Any]) -> ToolChange:
    op = data.get("op")
    if op not in ("add", "remove") or ("tool" in data) == ("ref" in data) or (op == "remove" and "tool" in data):
        raise CodecError("invalid tool change")
    tool = None
    if "tool" in data:
        tool = load_request({"specVersion": SPEC_VERSION, "model": "m", "messages": [{"role": "user", "content": [{"type": "text", "text": ""}]}], "tools": [data["tool"]]}).tools[0]
    try:
        ref = ToolChangeRef(**data["ref"]) if "ref" in data else None
        change = ToolChange(op=op, tool=tool, ref=ref, native=tuple(load_native_annotation(a) for a in data.get("native", [])), extra=data.get("extra"), tool_extra=data.get("tool_extra"), definition_extra=data.get("definition_extra"))
    except (TypeError, KeyError) as exc:
        raise CodecError("invalid tool change") from exc
    _validate_tool_change(change)
    return change


def _reject_request_audio(blocks: list[Block], path: str) -> None:
    for index, block in enumerate(blocks):
        if isinstance(block, AudioBlock):
            raise CodecError(
                f"ir: {path}[{index}]: audio is permitted only in user request content"
            )
        if isinstance(block, ToolResultBlock):
            _reject_request_audio(block.content, f"{path}[{index}].content")
        elif isinstance(block, CustomToolResultBlock) and isinstance(block.output, list):
            _reject_request_audio(block.output, f"{path}[{index}].output")


def _validate_custom_conversation_codec(req: Request) -> None:
    # Mirrors Go's ValidateCustomConversation: status-bearing or custom /
    # apply-patch histories enforce INV-2 (first message) and INV-3a pairing.
    from oxa.ir.tool_result_status import validate_custom_conversation

    try:
        validate_custom_conversation(req)
    except ValueError as exc:
        raise CodecError(str(exc)) from exc


def dump_request(req: Request) -> dict[str, Any]:
    validate_tool_availability(req)
    _validate_custom_conversation_codec(req)
    messages: list[dict[str, Any]] = []
    for index, message in enumerate(req.messages):
        if message.role != "user":
            _reject_request_audio(message.content, f"messages[{index}].content")
        messages.append(
            {
                "role": message.role,
                "content": [dump_request_block(b) for b in message.content],
            }
        )
    out: dict[str, Any] = {
        "specVersion": SPEC_VERSION,
        "model": req.model,
        "messages": messages,
    }
    if req.native:
        out["native"] = [dump_native_annotation(a) for a in req.native]
    if req.compaction_items:
        out["compaction_items"] = [_dump_compaction_checkpoint(item) for item in req.compaction_items]
    if req.tool_change_groups:
        out["tool_change_groups"] = []
        for group in req.tool_change_groups:
            parts = []
            for part in group.parts:
                if part.type == "text" and part.text is not None and part.change is None:
                    item: dict[str, Any] = {"type": "text", "text": part.text}
                    if part.native: item["native"] = [dump_native_annotation(a) for a in part.native]
                elif part.type == "tool_change" and part.change is not None:
                    item = {"type": "tool_change", "change": _dump_tool_change(part.change)}
                else: raise CodecError("invalid tool change part")
                parts.append(item)
            value: dict[str, Any] = {"message_index": group.message_index, "content_index": group.content_index, "parts": parts}
            if group.id is not None: value["id"] = group.id
            if group.extra is not None: value["extra"] = group.extra
            out["tool_change_groups"].append(value)
    if req.system:
        out["system"] = [dump_system_block(b) for b in req.system]
    if req.tools:
        tools_out: list[dict[str, Any]] = []
        for t in req.tools:
            if t.type == "apply_patch":
                t_dict: dict[str, Any] = {"type": "apply_patch"}
            elif t.type == "native":
                if not t.name or not t.source or not t.definition:
                    raise CodecError("native tool requires name, source, and definition")
                t_dict = {"type": "native", "name": t.name, "source": t.source, "definition": t.definition}
            elif t.type == "custom":
                if t.input_schema is not None:
                    raise CodecError("custom tool must not carry input_schema")
                t_dict: dict[str, Any] = {"type": "custom", "name": t.name}
                if t.description is not None:
                    t_dict["description"] = t.description
                if t.format is not None:
                    t_dict["format"] = dump_custom_tool_format(t.format)
            elif t.type == "function":
                if t.format is not None or t.input_schema is None:
                    raise CodecError("function tool requires input_schema and must not carry format")
                t_dict = {"name": t.name, "input_schema": t.input_schema}
                if t.strict is not None:
                    t_dict["strict"] = t.strict
                if t.description:
                    t_dict["description"] = t.description
            else:
                raise CodecError(f"unknown tool type: {t.type!r}")
            if t.native:
                t_dict["native"] = [dump_native_annotation(a) for a in t.native]
            tools_out.append(t_dict)
        out["tools"] = tools_out
    if req.tool_choice:
        tc_dict: dict[str, Any] = {"mode": req.tool_choice.mode}
        if req.tool_choice.disable_parallel is not None:
            tc_dict["disable_parallel"] = req.tool_choice.disable_parallel
        if req.tool_choice.mode == TOOL_CHOICE_TOOL:
            if req.tool_choice.tool_type == "apply_patch":
                tc_dict["tool_type"] = "apply_patch"
            else:
                if not req.tool_choice.name or req.tool_choice.tool_type not in ("function", "custom", "native"):
                    raise CodecError("tool choice in mode 'tool' requires name and function/custom/native tool_type")
                tc_dict["name"] = req.tool_choice.name
                if req.tool_choice.tool_type != "function":
                    tc_dict["tool_type"] = req.tool_choice.tool_type
        elif req.tool_choice.tool_type != "function":
            raise CodecError("tool_choice.tool_type is only valid when mode is tool")
        out["tool_choice"] = tc_dict
    if req.params:
        p_dict: dict[str, Any] = {}
        if req.params.temperature is not None:
            p_dict["temperature"] = req.params.temperature
        if req.params.top_p is not None:
            p_dict["top_p"] = req.params.top_p
        if req.params.max_tokens is not None:
            p_dict["max_tokens"] = req.params.max_tokens
        if req.params.stop_sequences is not None:
            p_dict["stop_sequences"] = req.params.stop_sequences
        if req.params.reasoning_effort is not None:
            p_dict["reasoning_effort"] = req.params.reasoning_effort
        if req.params.verbosity is not None:
            if req.params.verbosity not in ("low", "medium", "high"):
                raise CodecError("invalid params.verbosity")
            p_dict["verbosity"] = req.params.verbosity
        if req.params.logprobs is not None:
            p_dict["logprobs"] = req.params.logprobs
        if req.params.top_logprobs is not None:
            p_dict["top_logprobs"] = req.params.top_logprobs
        if req.params.response_format is not None:
            p_dict["response_format"] = dump_response_format(req.params.response_format)
        if p_dict:
            out["params"] = p_dict
    if req.metadata:
        for k in req.metadata:
            if not k:
                raise CodecError("metadata key cannot be empty")
        out["metadata"] = req.metadata
    return out


def dump_request_json(req: Request) -> str:
    """编码 canonical 请求并保留响应格式 schema 的原始文本。"""
    from oxa._raw_schema import serialize_json_with_schema

    from oxa._wire import dump_json

    wire = dump_request(req)
    fmt = req.params.response_format if req.params else None
    if isinstance(fmt, ResponseFormatJsonSchema):
        return serialize_json_with_schema(wire, ("params", "response_format", "schema"), fmt.schema, fmt.schema_raw)
    return dump_json(wire)


def dump_response_format(rf: ResponseFormat) -> dict[str, Any]:
    if isinstance(rf, ResponseFormatText):
        return {"type": "text"}
    if isinstance(rf, ResponseFormatJsonObject):
        return {"type": "json_object"}
    if isinstance(rf, ResponseFormatJsonSchema):
        res: dict[str, Any] = {
            "type": "json_schema",
            "schema": rf.schema,
        }
        if rf.name:
            res["name"] = rf.name
        if rf.description is not None:
            res["description"] = rf.description
        if rf.strict is not None:
            res["strict"] = rf.strict
        return res
    raise CodecError(f"unknown response format type: {type(rf)}")


def dump_custom_tool_format(fmt: CustomToolFormat) -> dict[str, Any]:
    if isinstance(fmt, CustomToolFormatText):
        return {"type": "text"}
    if isinstance(fmt, CustomToolFormatGrammar):
        if fmt.syntax not in ("lark", "regex") or not isinstance(fmt.definition, str):
            raise CodecError("custom grammar format requires syntax lark/regex and string definition")
        return {"type": "grammar", "syntax": fmt.syntax, "definition": fmt.definition}
    raise CodecError(f"unknown custom tool format: {type(fmt)}")


def load_custom_tool_format(data: dict[str, Any]) -> CustomToolFormat:
    if not isinstance(data, dict):
        raise CodecError("custom tool format must be an object")
    kind = data.get("type")
    if kind == "text":
        return CustomToolFormatText()
    if kind == "grammar":
        syntax, definition = data.get("syntax"), data.get("definition")
        if syntax not in ("lark", "regex") or not isinstance(definition, str):
            raise CodecError("custom grammar format requires syntax lark/regex and string definition")
        return CustomToolFormatGrammar(syntax=syntax, definition=definition)
    raise CodecError(f"unknown custom tool format type: {kind!r}")


def load_response_format(data: dict[str, Any]) -> ResponseFormat:
    kind = data.get("type")
    if kind == "text":
        return ResponseFormatText()
    if kind == "json_object":
        return ResponseFormatJsonObject()
    if kind == "json_schema":
        name = data.get("name", "")
        if "name" in data and (not isinstance(name, str) or not name):
            raise CodecError("response_format.json_schema name must be non-empty when present")
        schema = data.get("schema")
        if not isinstance(schema, dict):
            raise CodecError("response_format.json_schema requires schema object")
        desc = data.get("description")
        if desc is not None and not isinstance(desc, str):
            raise CodecError("response_format.json_schema description must be a string")
        strict = data.get("strict")
        if strict is not None and not isinstance(strict, bool):
            raise CodecError("response_format.json_schema strict must be a boolean")
        return ResponseFormatJsonSchema(
            name=name,
            schema=schema,
            description=desc,
            strict=strict,
        )
    raise CodecError(f"unknown response_format discriminant: {kind}")


def load_system_block(data: dict[str, Any]) -> TextBlock:
    if data.get("type") != BLOCK_TYPE_TEXT:
        raise CodecError("system block must be text")
    if not isinstance(data.get("text"), str):
        raise CodecError("system block text must be a string")
    role = data.get("role", "")
    if role not in ("", "developer"):
        raise CodecError(f"ir: system role {role!r} is not supported")
    native = tuple(load_native_annotation(a) for a in data.get("native", []))
    return TextBlock(text=data["text"], native=native, role=role)


def load_request(data: dict[str, Any] | str) -> Request:
    document = None
    if isinstance(data, str):
        from oxa._wire import RawDocument

        document = RawDocument(data)
        raw: dict[str, Any] = document.data
    else:
        raw = data
    version = raw.get("specVersion")
    if version not in SUPPORTED_SPEC_VERSIONS:
        raise CodecError(
            f"unsupported specVersion {version!r}, supported versions are {SUPPORTED_SPEC_VERSIONS!r}"
        )

    req_native = tuple(load_native_annotation(a) for a in raw.get("native", []))

    system: list[TextBlock] = []
    if "system" in raw:
        for b in raw["system"]:
            system.append(load_system_block(b))

    messages: list[Message] = []
    for index, m in enumerate(raw.get("messages", [])):
        content = [load_request_block(b) for b in m["content"]]
        if m["role"] != "user":
            _reject_request_audio(content, f"messages[{index}].content")
        messages.append(Message(role=m["role"], content=content))

    tools: list[Tool] | None = None
    if "tools" in raw:
        from oxa._wire import RawJSONObject

        tools = []
        for tool_index, t in enumerate(raw["tools"]):
            precise_schema = None
            if document is not None and isinstance(t.get("input_schema"), dict):
                source = document.field(("tools", tool_index, "input_schema"))
                if source is not None:
                    precise_schema = RawJSONObject(source, "input_schema", default_mode="compact")
            tool_native = tuple(load_native_annotation(a) for a in t.get("native", []))
            tool_type = t.get("type", "function")
            if "strict" in t and (tool_type != "function" or not isinstance(t["strict"], bool)):
                raise CodecError("strict is only allowed as a boolean on function tools")
            if tool_type == "apply_patch":
                if any(k in t for k in ("name", "description", "input_schema", "format", "source", "definition")):
                    raise CodecError("apply_patch declaration must only contain type")
                tools.append(Tool(type="apply_patch", native=tool_native))
            elif tool_type == "native":
                if any(k in t for k in ("description", "input_schema", "format", "native")):
                    raise CodecError("native tool must only contain type, name, source, definition")
                source = t.get("source")
                definition = t.get("definition")
                name = t.get("name")
                if not isinstance(source, str) or not source or not isinstance(definition, str) or not definition or not isinstance(name, str) or not name:
                    raise CodecError("native tool requires non-empty name, source, and definition")
                try:
                    def_parsed = json.loads(definition)
                except Exception as e:
                    raise CodecError("native tool definition must be a valid JSON object") from e
                if not isinstance(def_parsed, dict):
                    raise CodecError("native tool definition requires a native type")
                if source == "google":
                    # A google native tool has no `type` discriminator: its
                    # single member key identifies the tool (spec/16 N-NT-1).
                    keys = list(def_parsed)
                    if (
                        len(keys) != 1
                        or not keys[0]
                        or keys[0] in ("function", "custom", "namespace", "toolbox", "type")
                    ):
                        raise CodecError(
                            "google native tool definition requires exactly one member key"
                        )
                    if keys[0] != name:
                        raise CodecError(
                            "google native tool definition key must match the tool name"
                        )
                else:
                    if (
                        not isinstance(def_parsed.get("type"), str)
                        or not def_parsed["type"]
                        or def_parsed["type"] in ("function", "custom")
                    ):
                        raise CodecError("native tool definition requires a native type")
                    expected_name = (
                        def_parsed.get("name")
                        if isinstance(def_parsed.get("name"), str) and def_parsed.get("name")
                        else def_parsed.get("server_label")
                        if isinstance(def_parsed.get("server_label"), str)
                        and def_parsed.get("server_label")
                        else def_parsed.get("type")
                    )
                    if expected_name != name:
                        raise CodecError("native tool definition name must match tool name")
                tools.append(Tool(type="native", name=name, source=source, definition=definition))
            elif tool_type == "custom":
                if "input_schema" in t or "source" in t or "definition" in t:
                    raise CodecError("custom tool must not carry input_schema/source/definition")
                fmt = t.get("format")
                tools.append(Tool(name=t["name"], description=t.get("description"), type="custom", format=load_custom_tool_format(fmt) if fmt is not None else None, native=tool_native))
            elif tool_type == "function":
                if "format" in t or "source" in t or "definition" in t:
                    raise CodecError("function tool must not carry format/source/definition")
                tools.append(
                    Tool(
                        name=t["name"],
                        input_schema=precise_schema if precise_schema is not None else t["input_schema"],
                        description=t.get("description"),
                        native=tool_native,
                        strict=t.get("strict"),
                    )
                )
            else:
                raise CodecError(f"unknown tool type: {tool_type!r}")

    tool_choice: ToolChoice | None = None
    if "tool_choice" in raw:
        tc = raw["tool_choice"]
        mode, tool_type = tc["mode"], tc.get("tool_type", "function")
        disable_parallel = None
        if "disable_parallel" in tc:
            disable_parallel = tc["disable_parallel"]
            if not isinstance(disable_parallel, bool):
                raise CodecError("tool_choice.disable_parallel must be a boolean")
        if mode == TOOL_CHOICE_TOOL:
            if tool_type == "apply_patch":
                if "name" in tc:
                    raise CodecError("apply_patch choice must not contain name")
                tool_choice = ToolChoice(mode=mode, tool_type="apply_patch", disable_parallel=disable_parallel)
            else:
                if tool_type not in ("function", "custom", "native") or not tc.get("name"):
                    raise CodecError("tool choice mode 'tool' requires name and function/custom/native tool_type")
                tool_choice = ToolChoice(mode=mode, name=tc.get("name"), tool_type=tool_type, disable_parallel=disable_parallel)
        elif "tool_type" in tc:
            raise CodecError("tool_choice.tool_type is only valid when mode is tool")
        else:
            tool_choice = ToolChoice(mode=mode, disable_parallel=disable_parallel)

    params: Params | None = None
    if "params" in raw:
        p = raw["params"]
        effort = p.get("reasoning_effort")
        if effort is not None and effort not in ("minimal", "low", "medium", "high", "xhigh", "max"):
            raise CodecError(f"invalid params.reasoning_effort value {effort!r}")
        if "verbosity" in p and p["verbosity"] not in ("low", "medium", "high"):
            raise CodecError("invalid params.verbosity")
        rf_data = p.get("response_format")
        response_format = load_response_format(rf_data) if rf_data is not None else None
        if isinstance(data, str) and isinstance(response_format, ResponseFormatJsonSchema):
            from dataclasses import replace
            from oxa._wire import raw_field

            response_format = replace(response_format, schema_raw=raw_field(data, "params.response_format.schema"))
        params = Params(
            temperature=p.get("temperature"),
            top_p=p.get("top_p"),
            max_tokens=p.get("max_tokens"),
            stop_sequences=p.get("stop_sequences"),
            reasoning_effort=effort,
            verbosity=p.get("verbosity"),
            response_format=response_format,
            logprobs=p.get("logprobs"),
            top_logprobs=p.get("top_logprobs"),
        )

    metadata = raw.get("metadata")
    if metadata is not None:
        if not isinstance(metadata, dict):
            raise CodecError("metadata must be an object")
        for k, v in metadata.items():
            if not k:
                raise CodecError("metadata key cannot be empty")
            if not isinstance(v, str):
                raise CodecError(f"metadata.{k} must be a string")

    groups: list[ToolChangeGroup] = []
    raw_groups = raw.get("tool_change_groups", [])
    if not isinstance(raw_groups, list): raise CodecError("tool_change_groups must be an array")
    for g in raw_groups:
        if not isinstance(g, dict) or not all(key in g for key in ("message_index", "content_index", "parts")) or not isinstance(g["parts"], list):
            raise CodecError("tool change group requires position and parts")
        parts: list[ToolChangePart] = []
        for p in g["parts"]:
            if not isinstance(p, dict): raise CodecError("tool change part must be an object")
            if p.get("type") == "text" and isinstance(p.get("text"), str) and "change" not in p:
                native = p.get("native", [])
                if not isinstance(native, list): raise CodecError("tool change part native must be an array")
                parts.append(ToolChangePart(type="text", text=p["text"], native=tuple(load_native_annotation(a) for a in native)))
            elif p.get("type") == "tool_change" and isinstance(p.get("change"), dict) and "text" not in p:
                parts.append(ToolChangePart(type="tool_change", change=_load_tool_change(p["change"])))
            else: raise CodecError("invalid tool change part")
        groups.append(ToolChangeGroup(message_index=g["message_index"], content_index=g["content_index"], parts=parts, id=g.get("id"), extra=g.get("extra")))
    request = Request(
        model=raw["model"],
        messages=messages,
        system=system,
        tools=tools,
        tool_choice=tool_choice,
        params=params,
        metadata=metadata,
        native=req_native,
        tool_change_groups=groups,
        compaction_items=_load_compaction_checkpoints(raw.get("compaction_items", []), len(messages)),
    )
    validate_tool_availability(request)
    _validate_custom_conversation_codec(request)
    return request


# ---- Response --------------------------------------------------------------


def dump_response(resp: Response) -> dict[str, Any]:
    out: dict[str, Any] = {
        "specVersion": SPEC_VERSION,
        "id": resp.id,
        "model": resp.model,
        "content": [dump_block(b) for b in resp.content],
        "stop_reason": resp.stop_reason,
        "usage": _dump_usage(resp.usage),
    }
    if resp.stop_reason == STOP_STOP_SEQUENCE:
        if resp.stop_sequence:
            out["stop_sequence"] = resp.stop_sequence
    elif resp.stop_sequence is not None:
        raise CodecError("stop_sequence is only permitted when stop_reason is stop_sequence")
    if resp.resumption is not None:
        out["resumption"] = dump_resumption(resp.resumption)
    return out


def load_response(data: dict[str, Any] | str) -> Response:
    if isinstance(data, str):
        from oxa._wire import reject_duplicate_keys

        reject_duplicate_keys(data)
    raw: dict[str, Any] = json.loads(data) if isinstance(data, str) else data
    version = raw.get("specVersion")
    if version not in SUPPORTED_SPEC_VERSIONS:
        raise CodecError(
            f"unsupported specVersion {version!r}, supported versions are {SUPPORTED_SPEC_VERSIONS!r}"
        )

    content = [load_block(b) for b in raw.get("content", [])]
    usage_data = raw.get("usage", {})
    usage = _load_usage(usage_data)
    return Response(
        id=raw["id"],
        model=raw["model"],
        content=content,
        stop_reason=raw["stop_reason"],
        usage=usage,
        stop_sequence=raw.get("stop_sequence"),
        resumption=load_resumption(raw["resumption"]) if "resumption" in raw else None,
    )


# ---- EventStream -----------------------------------------------------------


def dump_event_stream(stream: EventStream) -> dict[str, Any]:
    return {
        "specVersion": SPEC_VERSION,
        "events": [dump_event(e) for e in stream.events],
    }


def load_event_stream(data: dict[str, Any] | list[dict[str, Any]] | str) -> EventStream:
    if isinstance(data, str):
        from oxa._wire import reject_duplicate_keys

        reject_duplicate_keys(data)
    parsed: Any = json.loads(data) if isinstance(data, str) else data
    if isinstance(parsed, list):
        # Bare array of events without document envelope
        return EventStream(events=[load_event(e) for e in parsed])
    raw: dict[str, Any] = parsed
    version = raw.get("specVersion")
    if version not in SUPPORTED_SPEC_VERSIONS:
        raise CodecError(
            f"unsupported specVersion {version!r}, supported versions are {SUPPORTED_SPEC_VERSIONS!r}"
        )
    return EventStream(events=[load_event(e) for e in raw.get("events", [])])


# ---- Loss ------------------------------------------------------------------


def dump_loss(loss: Loss) -> dict[str, Any]:
    return loss.to_dict()


def load_loss(data: dict[str, Any]) -> Loss:
    return Loss.from_dict(data)
