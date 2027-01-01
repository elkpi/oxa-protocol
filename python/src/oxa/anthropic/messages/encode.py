"""Anthropic Messages IR → face conversions (spec/12 §4)."""

from __future__ import annotations

import json
from collections.abc import Sequence
from decimal import Decimal
from typing import Any

from oxa._metadata import encode_anthropic_metadata
from oxa.ir import checked_request_gate, resolve_signature
from oxa.anthropic.messages.constants import (
    BLOCK_TYPE_DOCUMENT,
    BLOCK_TYPE_IMAGE,
    BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING,
    BLOCK_TYPE_REDACTED_THINKING,
    BLOCK_TYPE_TOOL_RESULT,
    BLOCK_TYPE_TOOL_USE,
    BLOCK_TYPE_TOOL_REFERENCE,
    ROLE_ASSISTANT,
    ROLE_USER,
    SOURCE_TYPE_BASE64,
    SOURCE_TYPE_CONTENT,
    SOURCE_TYPE_FILE,
    SOURCE_TYPE_TEXT,
    SOURCE_TYPE_URL,
    STOP_REASON_END_TURN,
    STOP_REASON_MAX_TOKENS,
    STOP_REASON_REFUSAL,
    STOP_REASON_STOP_SEQUENCE,
    STOP_REASON_TOOL_USE,
    TYPE_MESSAGE,
)
from oxa.anthropic.messages.native import (
    encode_request_native,
    get_block_cache_control,
    get_tool_defer_loading,
    get_tool_eager_input_streaming,
)
from oxa.anthropic.messages.normalize import (
    encode_system,
    encode_tool_choice,
    loss,
    require_json_object,
)
from oxa.ir.codec import validate_citation_value
from oxa.ir.native import (
    NATIVE_KIND_DOCUMENT_CITATIONS,
    NATIVE_KIND_DOCUMENT_CONTEXT,
    NATIVE_KIND_DOCUMENT_TITLE,
    NATIVE_SOURCE_ANTHROPIC,
    validate_native_request,
)
from oxa.ir.native import PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL
from oxa.ir.standard_fields import (
    cache_write_usage_omissions,
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    SIGNATURE_ORIGIN_ANTHROPIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    Block,
    CustomToolResultBlock,
    CustomToolUseBlock,
    DocumentBlock,
    AudioBlock,
    RefusalBlock,
    ImageBlock,
    Loss,
    Request,
    Response,
    ResponseFormatJsonSchema,
    SignatureBinding,
    SignatureGate,
    SignatureOrigin,
    TextBlock,
    ThinkingBlock,
    RedactedThinkingBlock,
    EncryptedContentBlock,
    ENCRYPTED_CONTENT_LOSS_DETAIL,
    ToolResultBlock,
    ToolReferenceBlock,
    ToolUseBlock,
    WebSearchCallBlock,
    CompactionItemBlock,
    ServerToolUseBlock,
    WebSearchToolResultBlock,
    Terminal,
    classify_tool_calls,
    terminal_not_encodable_loss,
    validate_terminal,
    request_signature_ref,
)
from oxa.ir import (
    ROLE_ASSISTANT as IR_ROLE_ASSISTANT,
    ROLE_USER as IR_ROLE_USER,
)
from oxa.modelmap import Table

DEFAULT_MAX_TOKENS = 4096


def _parse_definition_number(text: str) -> int | float:
    """Parses a native-declaration number without silent corruption (spec/16).

    Integral literals that a double would round (e.g. 9007199254740993.0)
    come back as exact ints; every other literal keeps the standard float
    value, matching the face's canonical in-memory convention.
    """
    value = Decimal(text)
    if value == value.to_integral_value():
        exact = int(value)
        return exact if float(text) != exact else float(text)
    return float(text)


def _build_signature_gate(
    req: Request,
    signature_bindings: Sequence[SignatureBinding] | None,
    expected_signature_origin: SignatureOrigin | None,
) -> SignatureGate | None:
    return checked_request_gate(
        req,
        SIGNATURE_ORIGIN_ANTHROPIC,
        "anthropic",
        signature_bindings,
        expected_signature_origin,
    )


def _encode_request_strict_schema_with_plan(
    req: Request,
    table: Table | None,
    host_schema_validation: bool,
    signature_bindings: Sequence[SignatureBinding] | None,
    expected_signature_origin: SignatureOrigin | None,
):
    from oxa.ir.schema_dialect import (
        SCHEMA_HOST_ANTHROPIC,
        SCHEMA_TARGET_JSON_SCHEMA,
        StrictOptions,
        plan_strict_request,
    )

    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    _encode_request(req, table, gate)
    plan = plan_strict_request(req, SCHEMA_TARGET_JSON_SCHEMA, StrictOptions(
        response_format_name_required=False,
        host_schema=SCHEMA_HOST_ANTHROPIC if host_schema_validation else "",
    ))
    if plan.request is None:
        return None, list(plan.losses), plan
    wire, losses = _encode_request(plan.request, table, gate)
    return wire, losses, plan


def encode_request_strict_schema(
    req: Request,
    table: Table | None = None,
    host_schema_validation: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """encode_request with strict schema handling (spec/24 N-SC-2).

    Anthropic Messages needs no response format name.
    """
    wire, losses, _ = _encode_request_strict_schema_with_plan(
        req,
        table,
        host_schema_validation,
        signature_bindings,
        expected_signature_origin,
    )
    return wire, losses


def encode_request_json_strict_schema(
    req: Request,
    table: Table | None = None,
    host_schema_validation: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[str | None, list[Loss]]:
    """[`encode_request_strict_schema`] rendered to JSON text. Every verified
    schema source keeps its bytes on the document (N-SC-13)."""
    from oxa._raw_schema import serialize_json_with_schema
    from oxa._wire import dump_json

    wire, losses, plan = _encode_request_strict_schema_with_plan(
        req,
        table,
        host_schema_validation,
        signature_bindings,
        expected_signature_origin,
    )
    if wire is None:
        return None, losses
    # The plan rewrites schemas and carries the rewritten text as schema_raw;
    # read the format off the planned request so the splice never writes back
    # a source the plan replaced.
    fmt = plan.request.params.response_format if plan.request and plan.request.params else None
    if isinstance(fmt, ResponseFormatJsonSchema) and fmt.schema_raw is not None:
        return serialize_json_with_schema(
            wire, ("output_config", "format", "schema"), fmt.schema, fmt.schema_raw, verbatim=True
        ), losses
    return dump_json(wire, verbatim=True), losses


def encode_request(
    req: Request,
    table: Table | None = None,
    strict_schema: bool = False,
    host_schema_validation: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """Converts an IR request to an Anthropic Messages wire request (IR → face).

    strict_schema selects the spec/24 entry point, which may refuse the
    request and return no document.
    """
    if strict_schema:
        return encode_request_strict_schema(
            req,
            table,
            host_schema_validation,
            signature_bindings=signature_bindings,
            expected_signature_origin=expected_signature_origin,
        )
    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    return _encode_request(req, table, gate)


def _encode_request(
    req: Request,
    table: Table | None,
    signature_gate: SignatureGate | None = None,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    from oxa.ir.codec import validate_tool_availability
    validate_tool_availability(req)
    validate_native_request(req)
    losses: list[Loss] = []
    from oxa.ir import COMPACTION_ITEM_LOSS_DETAIL

    for index in range(len(req.compaction_items)):
        losses.append(loss(f"compaction_items[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL))

    metadata, meta_losses = encode_anthropic_metadata(req.metadata)
    losses.extend(meta_losses)

    model = req.model
    if table is not None:
        model = table.map(model)

    out: dict[str, Any] = {
        "model": model,
        "messages": [],
    }
    if metadata:
        out["metadata"] = metadata

    if req.system:
        for index, block in enumerate(req.system):
            if getattr(block, "role", "") == "developer":
                losses.append(
                    Loss(
                        path=f"system[{index}].role",
                        field="role",
                        reason="degraded",
                        detail="developer instruction is carried as Anthropic system content; Anthropic has no developer role",
                    )
                )
            for s_ann_idx, ann in enumerate(getattr(block, "native", ())):
                if ann.source == "openai" and ann.kind == "prompt_cache_breakpoint":
                    from oxa.ir.native import _breakpoint_translation_losses
                    losses.extend(_breakpoint_translation_losses(ann.value, f"system[{index}].native[{s_ann_idx}]"))
        out["system"] = encode_system(req.system)

    tools_wire: list[dict[str, Any]] = []
    if req.tools:
        for index, tool in enumerate(req.tools):
            for t_ann_idx, ann in enumerate(tool.native or ()):
                if ann.source != "anthropic" and ann.kind != "defer_loading":
                    if ann.omission:
                        losses.append(
                            Loss(
                                path=f"tools[{index}].native[{t_ann_idx}]",
                                field=ann.omission.field,
                                reason=ann.omission.reason,
                                detail=ann.omission.detail or "",
                            )
                        )
                    else:
                        losses.append(
                            Loss(
                                path=f"tools[{index}].native[{t_ann_idx}]",
                                field="source",
                                reason=LOSS_UNSUPPORTED_SEMANTIC,
                                detail=f'unsupported native option source "{ann.source}"',
                            )
                        )
            if tool.type == "native":
                if tool.source != "anthropic":
                    losses.append(
                        loss(
                            f"tools[{index}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            f'native tool "{tool.name}" from "{tool.source}" cannot be represented by the target protocol',
                        )
                    )
                    continue
                try:
                    parsed = json.loads(tool.definition or "", parse_float=_parse_definition_number)
                except ValueError as e:
                    raise ValueError(f"anthropic: invalid native tool definition: {e}") from e
                if not isinstance(parsed, dict):
                    raise ValueError("anthropic: native tool definition must be a JSON object")
                declaration_type = parsed.get("type")
                if (
                    not isinstance(declaration_type, str)
                    or not declaration_type
                    or declaration_type in ("function", "custom")
                ):
                    raise ValueError("anthropic: native tool definition requires a native type")
                if parsed.get("name") != tool.name:
                    raise ValueError("anthropic: native tool definition name must match tool name")
                tools_wire.append(parsed)
                continue
            if tool.type == "custom":
                if tool.format is not None and getattr(tool.format, "type", "") == "grammar":
                    losses.append(
                        loss(
                            f"tools[{index}].format",
                            "format",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "Anthropic Messages structured tool wrapper cannot represent custom tool format constraints",
                        )
                    )
                t_dict = {
                    "name": tool.name,
                    "input_schema": {
                        "type": "object",
                        "properties": {"input": {"type": "string"}},
                        "required": ["input"],
                    },
                }
                if tool.description:
                    t_dict["description"] = tool.description
                cc = get_block_cache_control(tool.native)
                if cc is not None:
                    t_dict["cache_control"] = cc
                if get_tool_defer_loading(tool.native):
                    t_dict["defer_loading"] = True
                es = get_tool_eager_input_streaming(tool.native)
                if es is not None:
                    t_dict["eager_input_streaming"] = es
                if "cache_control" in t_dict and "defer_loading" in t_dict:
                    raise ValueError(f"anthropic: tools[{index}]: cannot specify both defer_loading and cache_control")
                tools_wire.append(t_dict)
                continue
            if tool.type == "apply_patch":
                losses.append(loss(f"tools[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool declarations have no Anthropic mapping"))
                continue
            require_json_object(tool.input_schema, f"tools[{index}].input_schema")
            t_dict = {
                "name": tool.name,
                "input_schema": tool.input_schema,
            }
            if tool.strict is not None:
                t_dict["strict"] = tool.strict
            if tool.description:
                t_dict["description"] = tool.description
            cc = get_block_cache_control(tool.native)
            if cc is not None:
                t_dict["cache_control"] = cc
            if get_tool_defer_loading(tool.native):
                t_dict["defer_loading"] = True
            es = get_tool_eager_input_streaming(tool.native)
            if es is not None:
                t_dict["eager_input_streaming"] = es
            if "cache_control" in t_dict and "defer_loading" in t_dict:
                raise ValueError(f"anthropic: tools[{index}]: cannot specify both defer_loading and cache_control")
            tools_wire.append(t_dict)
        if tools_wire:
            out["tools"] = tools_wire

    native_named_choice_dropped = (
        req.tool_choice is not None
        and req.tool_choice.mode == "tool"
        and (
            req.tool_choice.tool_type == "native"
            or any(t.type == "native" and t.name == req.tool_choice.name for t in (req.tools or ()))
        )
        and not any(t.get("name") == req.tool_choice.name for t in tools_wire)
    )
    choice_wire, tc_losses = encode_tool_choice(req.tool_choice)
    if req.tools and not tools_wire and req.tool_choice is not None and req.tool_choice.mode == "any":
        choice_wire = None
        tc_losses.append(loss("tool_choice", "tool_choice", LOSS_UNSUPPORTED_SEMANTIC, "all tool declarations were dropped"))
    elif native_named_choice_dropped:
        choice_wire = None
        tc_losses.append(
            loss(
                "tool_choice",
                "tool_choice",
                LOSS_UNSUPPORTED_SEMANTIC,
                f'native tool choice "{req.tool_choice.name}" cannot be represented by the target protocol',
            )
        )
    if not tools_wire:
        if req.tool_choice is not None and req.tool_choice.disable_parallel is not None:
            tc_losses.append(
                loss(
                    "tool_choice",
                    "disable_parallel_tool_use",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic does not support disable_parallel_tool_use without tools",
                )
            )
        choice_wire = None
    if choice_wire is not None:
        out["tool_choice"] = choice_wire
    losses.extend(tc_losses)

    shorthand = (
        len(req.system) == 0
        and len(req.messages) == 1
        and len(req.messages[0].content) == 1
        and isinstance(req.messages[0].content[0], TextBlock)
        and not req.messages[0].content[0].native
        and not req.messages[0].content[0].citations
    )

    def emit_groups(position: int) -> None:
        from oxa.anthropic.messages.tool_change import encode_change
        from oxa.anthropic.messages.native import get_block_cache_control
        for i, group in enumerate(req.tool_change_groups):
            if group.message_index != position: continue
            valid = group.content_index == -1 and position > 0 and req.messages[position - 1].role == IR_ROLE_USER and (position == len(req.messages) or req.messages[position].role == IR_ROLE_ASSISTANT)
            if not valid or not group.parts:
                if not group.parts: losses.append(loss(f"tool_change_groups[{i}]", "tools", LOSS_UNSUPPORTED_SEMANTIC, "empty positional tool group cannot be represented on the target face"))
                for j, part in enumerate(group.parts):
                    text = part.type == "text"
                    losses.append(loss(f"tool_change_groups[{i}].parts[{j}]", "type" if text else "op", LOSS_UNSUPPORTED_SEMANTIC, "positional system text has no equivalent on the target face" if text else "positional tool availability change cannot be represented on the target face"))
                continue
            content = []
            for j, part in enumerate(group.parts):
                if (part.type == "tool_change" and part.change is not None and part.change.tool is not None
                        and part.change.tool.type == "native" and part.change.tool.source != "anthropic"):
                    losses.append(loss(f"tool_change_groups[{i}].parts[{j}]", "op", LOSS_UNSUPPORTED_SEMANTIC,
                                       "positional tool availability change cannot be represented on the target face"))
                    continue
                if part.type == "text":
                    item: dict[str, Any] = {"type": "text", "text": part.text}
                    cc = get_block_cache_control(part.native)
                    if cc is not None: item["cache_control"] = cc
                    content.append(item)
                elif part.type == "tool_change" and part.change is not None: content.append(encode_change(part.change, f"tool_change_groups[{i}].parts[{j}].change", losses))
                else: raise ValueError("invalid tool change part")
            if content:
                if group.extra:
                    losses.append(loss(f"tool_change_groups[{i}].extra", "extra", LOSS_UNMAPPED_FIELD, "additional_tools item extensions have no equivalent on the target face"))
                if group.id is not None:
                    losses.append(loss(f"tool_change_groups[{i}].id", "id", LOSS_UNMAPPED_FIELD, "additional_tools item id has no equivalent on the target face"))
                out["messages"].append({"role": "system", "content": content})

    for index, message in enumerate(req.messages):
        emit_groups(index)
        if message.role == IR_ROLE_USER:
            for b_idx, blk in enumerate(message.content):
                if isinstance(blk, RedactedThinkingBlock):
                    raise ValueError(f"anthropic: messages[{index}].content[{b_idx}]: redacted_thinking is not permitted in user messages")
                if isinstance(blk, TextBlock) and blk.citations:
                    raise ValueError(f"anthropic: messages[{index}].content[{b_idx}].citations: citations are not permitted on user text blocks")
        role = ROLE_USER if message.role == IR_ROLE_USER else ROLE_ASSISTANT
        blocks_wire, b_losses = encode_request_blocks(
            message.content,
            f"messages[{index}].content",
            signature_gate=signature_gate,
            message_index=index,
        )
        losses.extend(b_losses)

        if shorthand:
            first_block = req.messages[0].content[0]
            assert isinstance(first_block, TextBlock)
            content_val: Any = first_block.text
        elif not blocks_wire and message.content:
            content_val = [{"type": "text", "text": ""}]
        else:
            content_val = blocks_wire

        out["messages"].append(
            {
                "role": role,
                "content": content_val,
            }
        )

    emit_groups(len(req.messages))

    max_tokens = req.params.max_tokens if req.params and req.params.max_tokens is not None else None
    if max_tokens is None:
        losses.append(
            loss(
                "params",
                "max_tokens",
                LOSS_DEGRADED,
                f"Anthropic Messages requires max_tokens; defaulting to {DEFAULT_MAX_TOKENS}",
            )
        )
        max_tokens = DEFAULT_MAX_TOKENS

    out["max_tokens"] = max_tokens

    if req.params:
        if req.params.temperature is not None:
            out["temperature"] = req.params.temperature
        if req.params.top_p is not None:
            out["top_p"] = req.params.top_p
        if req.params.stop_sequences:
            out["stop_sequences"] = req.params.stop_sequences
    if req.params and req.params.verbosity is not None:
        losses.append(loss("params.verbosity", "verbosity", LOSS_UNMAPPED_FIELD, ""))
    if req.params and req.params.logprobs is not None:
        losses.append(
            loss(
                "params.logprobs",
                "logprobs",
                LOSS_UNMAPPED_FIELD,
                "Anthropic Messages has no log-probability sampling parameter",
            )
        )
    if req.params and req.params.top_logprobs is not None:
        losses.append(
            loss(
                "params.top_logprobs",
                "top_logprobs",
                LOSS_UNMAPPED_FIELD,
                "Anthropic Messages has no log-probability sampling parameter",
            )
        )
    native_losses = encode_request_native(req, out)
    losses.extend(native_losses)

    rf = req.params.response_format if req.params else None
    if isinstance(rf, ResponseFormatJsonSchema):
        if not isinstance(rf.schema, dict):
            raise ValueError("anthropic: response format schema must be an object")
        out.setdefault("output_config", {})["format"] = {"type": "json_schema", "schema": rf.schema}
        for field in ("name", "description", "strict"):
            value = getattr(rf, field)
            if value is not None and (field == "strict" or bool(value)):
                losses.append(loss("params.response_format." + field, field, LOSS_UNMAPPED_FIELD, ""))
    elif rf is not None:
        losses.append(loss("params.response_format", "response_format", LOSS_UNMAPPED_FIELD, ""))

    return out, losses


def encode_request_json(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[str, list[Loss]]:
    """编码 Anthropic JSON 并保留响应格式 schema 的原始文本。

    A tool schema keeps the serialization released in v4.0.0 — compact text
    with its tokens — and the strict entry is the one that writes arrived
    bytes (spec/24 §13, N-SC-13).
    """
    from oxa._raw_schema import serialize_json_with_schema

    from oxa._wire import dump_json

    wire, losses = encode_request(
        req,
        table,
        signature_bindings=signature_bindings,
        expected_signature_origin=expected_signature_origin,
    )
    fmt = req.params.response_format if req.params else None
    if isinstance(fmt, ResponseFormatJsonSchema):
        return serialize_json_with_schema(wire, ("output_config", "format", "schema"), fmt.schema, fmt.schema_raw), losses
    return dump_json(wire), losses


def encode_request_blocks(
    blocks: list[Block],
    path: str,
    *,
    signature_gate: SignatureGate | None = None,
    message_index: int = -1,
) -> tuple[list[dict[str, Any]], list[Loss]]:
    if signature_gate is not None and message_index < 0:
        raise ValueError(
            "anthropic: signature_gate requires the original message index"
        )
    out: list[dict[str, Any]] = []
    losses: list[Loss] = []
    for index, block in enumerate(blocks):
        block_path = f"{path}[{index}]"
        validate_block_standard_fields(block, block_path)
        encoded, b_losses, mapped = encode_request_block(
            block,
            block_path,
            signature_gate=signature_gate,
            message_index=message_index,
            block_index=index,
        )
        if mapped and encoded is not None:
            out.append(encoded)
        losses.extend(b_losses)
        native = getattr(block, "native", ())
        if native:
            for b_ann_idx, ann in enumerate(native):
                if ann.source == "openai" and ann.kind == "prompt_cache_breakpoint":
                    from oxa.ir.native import _breakpoint_translation_losses
                    losses.extend(_breakpoint_translation_losses(ann.value, f"{path}[{index}].native[{b_ann_idx}]"))
    return out, losses


def encode_request_block(
    block: Block,
    path: str,
    *,
    signature_gate: SignatureGate | None = None,
    message_index: int = -1,
    block_index: int = -1,
) -> tuple[dict[str, Any] | None, list[Loss], bool]:
    if signature_gate is not None and (message_index < 0 or block_index < 0):
        raise ValueError(
            "anthropic: signature_gate requires the original block position"
        )
    encoded: dict[str, Any] | None = None
    losses: list[Loss] = []

    from oxa.ir.types import CompactionBlock
    if isinstance(block, CompactionBlock):
        if path != "messages[0].content[0]": raise ValueError(f"anthropic: {path}: compaction must be the first conversation block")
        from oxa.anthropic.messages.tool_change import encode_compaction
        return encode_compaction(block, path, losses), losses, True

    if isinstance(block, TextBlock):
        if block.signature:
            losses.append(
                loss(
                    f"{path}.signature",
                    "signature",
                    LOSS_UNMAPPED_FIELD,
                    "Anthropic carries no signature field on text or tool_use blocks",
                )
            )
        losses.extend(phase_omissions(f"{path}.phase", block.phase))
        encoded = {"type": BLOCK_TYPE_TEXT, "text": block.text}
        if block.citations:
            has_openai = any(c.source == "openai" for c in block.citations)
            if has_openai:
                losses.append(
                    loss(
                        f"{path}.citations",
                        "citations",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "openai text annotations; the target face cannot preserve source locations and replay metadata",
                    )
                )
            raw_cites = []
            for c_idx, c in enumerate(block.citations):
                if c.source == "openai":
                    continue
                if c.source != "anthropic":
                    raise ValueError(f"anthropic: unknown citation source {c.source!r}")
                validate_citation_value(c.value)
                c_obj = json.loads(c.value)
                if c_obj.get("file_id") is not None:
                    losses.append(
                        loss(
                            f"{path}.citations[{c_idx}].file_id",
                            "file_id",
                            LOSS_UNMAPPED_FIELD,
                            "response citation file_id has no request-side representation",
                        )
                    )
                c_obj.pop("file_id", None)
                raw_cites.append(c_obj)
            if raw_cites:
                encoded["citations"] = raw_cites

    elif isinstance(block, EncryptedContentBlock):
        losses.append(
            loss(
                path,
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                ENCRYPTED_CONTENT_LOSS_DETAIL,
            )
        )
    elif isinstance(block, RedactedThinkingBlock):
        encoded = {"type": BLOCK_TYPE_REDACTED_THINKING, "data": block.data}

    elif isinstance(block, ThinkingBlock):
        signature = block.signature if block.signature else None
        rejected = False
        if signature is not None and signature_gate is not None:
            resolved, rejected = resolve_signature(
                signature_gate,
                request_signature_ref(message_index, block_index),
                block,
                path,
                losses,
            )
            signature = resolved if resolved else None
        if signature is None and not rejected:
            losses.append(
                loss(
                    path,
                    "signature",
                    LOSS_DEGRADED,
                    "unsigned thinking block; Anthropic may reject on replay",
                )
            )
        losses.extend(thinking_kind_omissions(f"{path}.kind", block.kind))
        encoded = {"type": BLOCK_TYPE_THINKING, "thinking": block.thinking}
        if signature is not None:
            encoded["signature"] = signature

    elif isinstance(block, ImageBlock):
        encoded, img_losses, mapped = encode_image_block(
            block.media_type, block.data, block.url, path, block.native
        )
        losses.extend(img_losses)
        if not mapped:
            return None, losses, False
    elif isinstance(block, AudioBlock):
        return None, [
            loss(
                path,
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                "audio input has no representation on the target face",
            )
        ], False
    elif isinstance(block, DocumentBlock):
        encoded, doc_losses, mapped = encode_document_block(block, path)
        losses.extend(doc_losses)
        if not mapped:
            return None, losses, False

    elif isinstance(block, ServerToolUseBlock):
        if not block.id:
            raise ValueError(f"anthropic: {path}.id is required")
        if block.name != "web_search":
            raise ValueError(f'anthropic: {path}.name must be "web_search"')
        if not block.input:
            raise ValueError(f"anthropic: {path}.input is required")
        encoded = {
            "type": "server_tool_use",
            "id": block.id,
            "name": "web_search",
            "input": json.loads(block.input),
        }
        if block.caller is not None:
            encoded["caller"] = json.loads(block.caller)
    elif isinstance(block, WebSearchToolResultBlock):
        if not block.tool_use_id:
            raise ValueError(f"anthropic: {path}.tool_use_id is required")
        if not block.content:
            raise ValueError(f"anthropic: {path}.content is required")
        encoded = {
            "type": "web_search_tool_result",
            "tool_use_id": block.tool_use_id,
            "content": json.loads(block.content),
        }
        if block.caller is not None:
            encoded["caller"] = json.loads(block.caller)
    elif isinstance(block, WebSearchCallBlock):
        return None, [loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Anthropic equivalent")], False
    elif isinstance(block, CompactionItemBlock):
        from oxa.ir import COMPACTION_ITEM_LOSS_DETAIL
        return None, [loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL)], False
    elif isinstance(block, (ApplyPatchToolUseBlock, ApplyPatchToolResultBlock)):
        return None, [loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools have no Anthropic mapping")], False

    elif isinstance(block, CustomToolUseBlock):
        if not block.id:
            raise ValueError(f"anthropic: {path}.id is required")
        if not block.name:
            raise ValueError(f"anthropic: {path}.name is required")
        encoded = {
            "type": BLOCK_TYPE_TOOL_USE,
            "id": block.id,
            "name": block.name,
            "input": {"input": block.input},
        }

    elif isinstance(block, CustomToolResultBlock):
        if not block.tool_use_id:
            raise ValueError(f"anthropic: {path}.tool_use_id is required")
        if isinstance(block.output, str):
            encoded = {
                "type": BLOCK_TYPE_TOOL_RESULT,
                "tool_use_id": block.tool_use_id,
                "content": block.output,
            }
            if block.status:
                encoded["status"] = block.status
        else:
            wire_content: list[dict[str, Any]] = []
            for i, inner in enumerate(block.output or []):
                if isinstance(inner, TextBlock):
                    losses.extend(
                        phase_omissions(f"{path}.output[{i}].phase", inner.phase)
                    )
                    item: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": inner.text}
                    cc = get_block_cache_control(inner.native)
                    if cc is not None:
                        item["cache_control"] = cc
                    wire_content.append(item)
                elif isinstance(inner, ImageBlock):
                    img_wire, img_losses, mapped = encode_image_block(
                        inner.media_type, inner.data, inner.url, f"{path}.output[{i}]", inner.native
                    )
                    if mapped and img_wire:
                        wire_content.append(img_wire)
                    losses.extend(img_losses)
                elif isinstance(inner, AudioBlock):
                    losses.append(
                        loss(
                            f"{path}.output[{i}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "audio input has no representation on the target face",
                        )
                    )
            encoded = {
                "type": BLOCK_TYPE_TOOL_RESULT,
                "tool_use_id": block.tool_use_id,
                "content": wire_content,
            }
            if block.status:
                encoded["status"] = block.status

    elif isinstance(block, ToolUseBlock):
        if not block.id:
            raise ValueError(f"anthropic: {path}.id is required")
        if not block.name:
            raise ValueError(f"anthropic: {path}.name is required")
        if block.signature:
            losses.append(
                loss(
                    f"{path}.signature",
                    "signature",
                    LOSS_UNMAPPED_FIELD,
                    "Anthropic carries no signature field on text or tool_use blocks",
                )
            )
        raw = input_from_ir_string(block.input, path)
        encoded = {
            "type": BLOCK_TYPE_TOOL_USE,
            "id": block.id,
            "name": block.name,
            "input": raw,
        }

    elif isinstance(block, ToolResultBlock):
        return encode_tool_result_block(block, path)

    elif isinstance(block, ToolReferenceBlock):
        if not block.tool_name:
            raise ValueError(f"anthropic: {path}.tool_name is required")
        encoded = {
            "type": BLOCK_TYPE_TOOL_REFERENCE,
            "tool_name": block.tool_name,
        }

    elif isinstance(block, RefusalBlock):
        return None, [loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "Anthropic does not support refusal content blocks in request history")], False

    else:
        return None, [], False

    if encoded is not None:
        cc = get_block_cache_control(block.native)
        if cc is not None:
            encoded["cache_control"] = cc

    return encoded, losses, True


def input_from_ir_string(input_str: str, path: str) -> dict[str, Any]:
    if not input_str:
        raise ValueError("anthropic: tool_use input is required")
    trimmed = input_str.strip()
    if not (trimmed.startswith("{") and trimmed.endswith("}")):
        raise ValueError(f"anthropic: {path}.input must be a JSON object")
    from oxa._wire import RawJSONObject

    try:
        return RawJSONObject(trimmed, f"{path}.input")
    except ValueError as exc:
        raise ValueError(f"anthropic: {path}.input is not valid JSON") from exc


def _invalid_document(path: str, detail: str) -> tuple[None, list[Loss], bool]:
    return None, [loss(path, "document", LOSS_UNSUPPORTED_SEMANTIC, detail)], False


def _encode_document_content_item(
    block: Block, path: str
) -> tuple[dict[str, Any] | None, list[Loss], bool]:
    if isinstance(block, TextBlock):
        losses: list[Loss] = []
        if block.signature:
            losses.append(
                loss(
                    f"{path}.signature",
                    "signature",
                    LOSS_UNMAPPED_FIELD,
                    "Anthropic carries no signature field on text or tool_use blocks",
                )
            )
        losses.extend(phase_omissions(f"{path}.phase", block.phase))
        encoded: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": block.text}
        if block.citations:
            has_openai = any(c.source == "openai" for c in block.citations)
            if has_openai:
                losses.append(
                    loss(
                        f"{path}.citations",
                        "citations",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "openai text annotations; the target face cannot preserve source locations and replay metadata",
                    )
                )
            raw_cites = []
            for c_idx, c in enumerate(block.citations):
                if c.source == "openai":
                    continue
                if c.source != "anthropic":
                    raise ValueError(f"anthropic: unknown citation source {c.source!r}")
                validate_citation_value(c.value)
                c_obj = json.loads(c.value)
                if c_obj.get("file_id") is not None:
                    losses.append(
                        loss(
                            f"{path}.citations[{c_idx}].file_id",
                            "file_id",
                            LOSS_UNMAPPED_FIELD,
                            "response citation file_id has no request-side representation",
                        )
                    )
                c_obj.pop("file_id", None)
                raw_cites.append(c_obj)
            if raw_cites:
                encoded["citations"] = raw_cites
        cc = get_block_cache_control(block.native)
        if cc is not None:
            encoded["cache_control"] = cc
        return encoded, losses, True
    if isinstance(block, ImageBlock):
        return encode_image_block(block.media_type, block.data, block.url, path, block.native)
    return None, [], False


def encode_document_block(
    block: DocumentBlock,
    path: str,
) -> tuple[dict[str, Any] | None, list[Loss], bool]:
    has_data = bool(block.data)
    has_url = bool(block.url)
    has_file = bool(block.file_id)
    has_text = bool(block.text)
    has_content_text = bool(block.content_text)
    has_content = bool(block.content)
    if (has_data + has_url + has_file + has_text + has_content_text + has_content) != 1:
        return _invalid_document(
            path,
            "document must contain exactly one of data, url, file_id, text, content_text, or content",
        )
    losses: list[Loss] = []
    if has_data:
        if not block.media_type:
            return _invalid_document(path, "base64 document data requires media_type")
        encoded: dict[str, Any] = {
            "type": BLOCK_TYPE_DOCUMENT,
            "source": {
                "type": SOURCE_TYPE_BASE64,
                "media_type": block.media_type,
                "data": block.data,
            },
        }
    elif has_url:
        if block.media_type:
            return _invalid_document(path, "url document must not carry media_type")
        encoded = {
            "type": BLOCK_TYPE_DOCUMENT,
            "source": {"type": SOURCE_TYPE_URL, "url": block.url},
        }
    elif has_file:
        if block.media_type:
            return _invalid_document(path, "file document must not carry media_type")
        encoded = {
            "type": BLOCK_TYPE_DOCUMENT,
            "source": {"type": SOURCE_TYPE_FILE, "file_id": block.file_id},
        }
    elif has_text:
        if block.media_type != "text/plain":
            return _invalid_document(path, "plain-text document requires media_type text/plain")
        encoded = {
            "type": BLOCK_TYPE_DOCUMENT,
            "source": {
                "type": SOURCE_TYPE_TEXT,
                "media_type": block.media_type,
                "data": block.text,
            },
        }
    elif has_content_text:
        if block.media_type:
            return _invalid_document(path, "content document must not carry media_type")
        encoded = {
            "type": BLOCK_TYPE_DOCUMENT,
            "source": {"type": SOURCE_TYPE_CONTENT, "content": block.content_text},
        }
    else:
        if block.media_type:
            return _invalid_document(path, "content document must not carry media_type")
        items: list[dict[str, Any]] = []
        for index, item in enumerate(block.content):
            item_wire, item_losses, ok = _encode_document_content_item(
                item, f"{path}.content[{index}]"
            )
            if not ok or item_wire is None:
                return _invalid_document(path, "document content item must be a text or image block")
            items.append(item_wire)
            losses.extend(item_losses)
        encoded = {
            "type": BLOCK_TYPE_DOCUMENT,
            "source": {"type": SOURCE_TYPE_CONTENT, "content": items},
        }
    native = block.native

    for n in native:
        if n.source != NATIVE_SOURCE_ANTHROPIC:
            continue
        try:
            val = json.loads(n.value)
            if n.kind == NATIVE_KIND_DOCUMENT_TITLE and isinstance(val, str):
                encoded["title"] = val
            elif n.kind == NATIVE_KIND_DOCUMENT_CONTEXT and isinstance(val, str):
                encoded["context"] = val
            elif n.kind == NATIVE_KIND_DOCUMENT_CITATIONS and isinstance(val, dict):
                encoded["citations"] = val
        except Exception:
            pass

    cc = get_block_cache_control(native)
    if cc is not None:
        encoded["cache_control"] = cc

    return encoded, losses, True


def encode_image_block(
    media_type: str | None,
    data: str | None,
    url: str | None,
    path: str,
    native: tuple[Any, ...] = (),
) -> tuple[dict[str, Any] | None, list[Loss], bool]:
    has_data = bool(data)
    has_url = bool(url)
    if has_data == has_url:
        return (
            None,
            [
                loss(
                    path,
                    "image",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "image must contain exactly one of data or url",
                )
            ],
            False,
        )
    if has_data:
        if not media_type:
            return (
                None,
                [
                    loss(
                        path,
                        "image",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "base64 image data requires media_type",
                    )
                ],
                False,
            )
        encoded: dict[str, Any] = {
            "type": BLOCK_TYPE_IMAGE,
            "source": {
                "type": SOURCE_TYPE_BASE64,
                "media_type": media_type,
                "data": data,
            },
        }
        cc = get_block_cache_control(native)
        if cc is not None:
            encoded["cache_control"] = cc
        return (
            encoded,
            [],
            True,
        )
    if media_type:
        return (
            None,
            [loss(path, "image", LOSS_UNSUPPORTED_SEMANTIC, "URL image must not carry media_type")],
            False,
        )
    encoded = {
        "type": BLOCK_TYPE_IMAGE,
        "source": {
            "type": SOURCE_TYPE_URL,
            "url": url,
        },
    }
    cc = get_block_cache_control(native)
    if cc is not None:
        encoded["cache_control"] = cc
    return (
        encoded,
        [],
        True,
    )


def encode_tool_result_block(
    block: ToolResultBlock,
    path: str,
) -> tuple[dict[str, Any] | None, list[Loss], bool]:
    if not block.tool_use_id:
        raise ValueError(f"anthropic: {path}.tool_use_id is required")

    wire_content: list[dict[str, Any]] = []
    losses: list[Loss] = []

    for index, inner in enumerate(block.content):
        if isinstance(inner, TextBlock):
            if inner.citations:
                raise ValueError(
                    f"anthropic: {path}.content[{index}].citations: citations are not permitted in tool_result"
                )
            item: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": inner.text}
            if inner.signature:
                losses.append(
                    loss(
                        f"{path}.content[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Anthropic carries no signature field on text or tool_use blocks",
                    )
                )
            if inner.phase:
                losses.extend(
                    phase_omissions(f"{path}.content[{index}].phase", inner.phase)
                )
            if inner.native:
                cc = get_block_cache_control(inner.native)
                if cc is not None:
                    item["cache_control"] = cc
            wire_content.append(item)
            continue
        content_path = f"{path}.content[{index}]"
        if isinstance(inner, RedactedThinkingBlock):
            raise ValueError(f"anthropic: {content_path}: redacted_thinking is not permitted in tool_result")
        if isinstance(inner, ImageBlock):
            img_wire, img_losses, mapped = encode_image_block(
                inner.media_type, inner.data, inner.url, content_path, inner.native
            )
            if mapped and img_wire is not None:
                wire_content.append(img_wire)
            losses.extend(img_losses)
        elif isinstance(inner, AudioBlock):
            losses.append(
                loss(
                    content_path,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "audio input has no representation on the target face",
                )
            )
        elif isinstance(inner, DocumentBlock):
            doc_wire, doc_losses, mapped = encode_document_block(inner, content_path)
            if mapped and doc_wire is not None:
                wire_content.append(doc_wire)
            losses.extend(doc_losses)
        elif isinstance(inner, ToolReferenceBlock):
            if not inner.tool_name:
                raise ValueError(f"anthropic: {content_path}.tool_name is required")
            ref_wire: dict[str, Any] = {
                "type": BLOCK_TYPE_TOOL_REFERENCE,
                "tool_name": inner.tool_name,
            }
            cc = get_block_cache_control(inner.native)
            if cc is not None:
                ref_wire["cache_control"] = cc
            wire_content.append(ref_wire)
        else:
            losses.append(
                loss(
                    content_path,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block type has no Anthropic equivalent in this position",
                )
            )

    out: dict[str, Any] = {
        "type": BLOCK_TYPE_TOOL_RESULT,
        "tool_use_id": block.tool_use_id,
        "content": wire_content,
    }
    if block.status:
        out["status"] = block.status
    elif block.is_error:
        out["is_error"] = True

    cc = get_block_cache_control(block.native)
    if cc is not None:
        out["cache_control"] = cc

    return out, losses, True


def encode_response(
    resp: Response,
    table: Table | None = None,
) -> tuple[dict[str, Any], list[Loss]]:
    """Converts an IR response to an Anthropic Messages wire response (IR → face)."""
    model = resp.model
    if table is not None:
        model = table.map(model)

    validate_usage(resp.usage)
    usage: dict[str, Any] = {
        "input_tokens": resp.usage.input_tokens,
        "output_tokens": resp.usage.output_tokens,
    }
    if resp.usage.cache_read_input_tokens is not None:
        usage["cache_read_input_tokens"] = resp.usage.cache_read_input_tokens
    if resp.usage.cache_creation_input_tokens is not None:
        usage["cache_creation_input_tokens"] = resp.usage.cache_creation_input_tokens

    out: dict[str, Any] = {
        "id": resp.id,
        "type": TYPE_MESSAGE,
        "role": ROLE_ASSISTANT,
        "model": model,
        "content": [],
        "usage": usage,
    }

    losses: list[Loss] = cache_write_usage_omissions(resp.usage)
    for index, block in enumerate(resp.content):
        block_path = f"content[{index}]"
        validate_block_standard_fields(block, block_path)
        if isinstance(block, RefusalBlock):
            losses.extend(phase_omissions(f"{block_path}.phase", block.phase))
        encoded, b_losses, mapped = encode_response_block(block, block_path)
        if mapped and encoded is not None:
            out["content"].append(encoded)
        losses.extend(b_losses)

    refusal_block: RefusalBlock | None = None
    for index, b in enumerate(resp.content):
        if isinstance(b, RefusalBlock):
            if refusal_block is None:
                refusal_block = b
            else:
                losses.append(
                    loss(
                        f"content[{index}]",
                        "refusal",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Anthropic stop_details supports only a single refusal; subsequent refusal block dropped",
                    )
                )

    effective_stop = resp.stop_reason
    if refusal_block is not None:
        effective_stop = STOP_REFUSAL
    elif effective_stop == STOP_TOOL_USE and not any(isinstance(b, (ToolUseBlock, CustomToolUseBlock)) for b in resp.content):
        effective_stop = STOP_END_TURN
        losses.append(loss("stop_reason", "stop_reason", LOSS_DEGRADED, "tool_use was degraded because the target cannot retain tool calls"))
    if resp.content and not out["content"] and effective_stop != STOP_REFUSAL:
        out["content"].append({"type": BLOCK_TYPE_TEXT, "text": ""})
    reason, seq = encode_stop_reason(effective_stop, resp.stop_sequence)
    out["stop_reason"] = reason
    if seq is not None:
        out["stop_sequence"] = seq
    if effective_stop == STOP_REFUSAL:
        out["stop_details"] = {
            "type": "refusal",
            "category": (refusal_block.category if (refusal_block and refusal_block.category) else None),
            "explanation": (refusal_block.refusal if (refusal_block and refusal_block.refusal) else None),
        }
    if resp.resumption is not None:
        if not isinstance(resp.resumption.type, str) or not resp.resumption.type:
            raise ValueError("anthropic: resumption type cannot be empty")
        if resp.resumption.token is not None and not isinstance(resp.resumption.token, str):
            raise ValueError("anthropic: resumption token must be a string")
        wire_resumption: dict[str, Any] = {"type": resp.resumption.type}
        if resp.resumption.token is not None:
            wire_resumption["token"] = resp.resumption.token
        if "stop_details" not in out:
            out["stop_details"] = {
                "type": reason,
                "category": None,
                "explanation": None,
            }
        out["stop_details"]["resumption"] = wire_resumption

    return out, losses


def encode_response_block(
    block: Block,
    path: str,
) -> tuple[dict[str, Any] | None, list[Loss], bool]:
    if isinstance(block, RefusalBlock):
        return None, [], False
    if isinstance(block, TextBlock):
        encoded: dict[str, Any] = {"type": BLOCK_TYPE_TEXT, "text": block.text}
        losses = []
        if block.signature:
            losses.append(
                loss(
                    f"{path}.signature",
                    "signature",
                    LOSS_UNMAPPED_FIELD,
                    "Anthropic carries no signature field on text or tool_use blocks",
                )
            )
        losses.extend(phase_omissions(f"{path}.phase", block.phase))
        if block.citations:
            has_openai = any(c.source == "openai" for c in block.citations)
            if has_openai:
                losses.append(
                    loss(
                        f"{path}.citations",
                        "citations",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "openai text annotations; the target face cannot preserve source locations and replay metadata",
                    )
                )
            raw_cites = []
            for c in block.citations:
                if c.source == "openai":
                    continue
                if c.source != "anthropic":
                    raise ValueError(f"anthropic: unknown citation source {c.source!r}")
                validate_citation_value(c.value)
                raw_cites.append(json.loads(c.value))
            if raw_cites:
                encoded["citations"] = raw_cites
        return encoded, losses, True
    if isinstance(block, EncryptedContentBlock):
        return None, [
            loss(
                path,
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                ENCRYPTED_CONTENT_LOSS_DETAIL,
            )
        ], False
    if isinstance(block, RedactedThinkingBlock):
        return {"type": BLOCK_TYPE_REDACTED_THINKING, "data": block.data}, [], True
    if isinstance(block, ThinkingBlock):
        signature = block.signature if block.signature else None
        losses = []
        if signature is None:
            losses.append(
                loss(
                    path,
                    "signature",
                    LOSS_DEGRADED,
                    "unsigned thinking block; Anthropic may reject on replay",
                )
            )
        losses.extend(thinking_kind_omissions(f"{path}.kind", block.kind))
        encoded = {"type": BLOCK_TYPE_THINKING, "thinking": block.thinking}
        if signature is not None:
            encoded["signature"] = signature
        return encoded, losses, True
    if isinstance(block, ImageBlock):
        return encode_image_block(block.media_type, block.data, block.url, path)
    if isinstance(block, ToolUseBlock):
        if not block.id:
            raise ValueError(f"anthropic: {path}.id is required")
        if not block.name:
            raise ValueError(f"anthropic: {path}.name is required")
        losses = []
        if block.signature:
            losses.append(
                loss(
                    f"{path}.signature",
                    "signature",
                    LOSS_UNMAPPED_FIELD,
                    "Anthropic carries no signature field on text or tool_use blocks",
                )
            )
        raw = input_from_ir_string(block.input, path)
        return (
            {
                "type": BLOCK_TYPE_TOOL_USE,
                "id": block.id,
                "name": block.name,
                "input": raw,
            },
            losses,
            True,
        )
    if isinstance(block, CustomToolUseBlock):
        if not block.id:
            raise ValueError(f"anthropic: {path}.id is required")
        if not block.name:
            raise ValueError(f"anthropic: {path}.name is required")
        return (
            {
                "type": BLOCK_TYPE_TOOL_USE,
                "id": block.id,
                "name": block.name,
                "input": {"input": block.input},
            },
            [],
            True,
        )
    if isinstance(block, ServerToolUseBlock):
        if not block.id:
            raise ValueError(f"anthropic: {path}.id is required")
        if block.name != "web_search":
            raise ValueError(f'anthropic: {path}.name must be "web_search"')
        if not block.input:
            raise ValueError(f"anthropic: {path}.input is required")
        encoded = {
            "type": "server_tool_use",
            "id": block.id,
            "name": "web_search",
            "input": json.loads(block.input),
        }
        if block.caller is not None:
            encoded["caller"] = json.loads(block.caller)
        return encoded, [], True
    if isinstance(block, WebSearchToolResultBlock):
        if not block.tool_use_id:
            raise ValueError(f"anthropic: {path}.tool_use_id is required")
        if not block.content:
            raise ValueError(f"anthropic: {path}.content is required")
        encoded = {
            "type": "web_search_tool_result",
            "tool_use_id": block.tool_use_id,
            "content": json.loads(block.content),
        }
        if block.caller is not None:
            encoded["caller"] = json.loads(block.caller)
        return encoded, [], True
    if isinstance(block, (CustomToolResultBlock, ApplyPatchToolUseBlock, ApplyPatchToolResultBlock)):
        return None, [loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "custom tools have no Anthropic mapping")], False
    return (
        None,
        [
            loss(
                path,
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                "this IR block type has no Anthropic equivalent in this position",
            )
        ],
        False,
    )


def encode_stop_reason(stop: str, seq: str | None) -> tuple[str, str | None]:
    if stop == STOP_END_TURN:
        return STOP_REASON_END_TURN, None
    if stop == STOP_MAX_TOKENS:
        return STOP_REASON_MAX_TOKENS, None
    if stop == STOP_STOP_SEQUENCE:
        return STOP_REASON_STOP_SEQUENCE, seq if seq else None
    if stop == STOP_TOOL_USE:
        return STOP_REASON_TOOL_USE, None
    if stop == STOP_REFUSAL:
        return STOP_REASON_REFUSAL, None
    raise ValueError(f"anthropic: stop reason {stop!r} has no Anthropic equivalent")


def encode_response_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """``encode_response`` with a native terminal companion (spec/12, spec/22).

    Anthropic Messages represents only ``completed``, ``requires_action``, and
    ``refusal`` here; other categories are refused with one loss.
    """
    validate_terminal(terminal, resp.stop_reason)
    validate_usage(resp.usage)
    category = terminal.category
    if category in ("completed", "refusal"):
        return encode_response(resp, table)
    if category == "requires_action":
        presence = classify_tool_calls(resp.content)
        if not presence.any:
            raise ValueError(
                "anthropic: requires_action terminal has no tool call block"
            )
        if not presence.function_like:
            return None, [terminal_not_encodable_loss(terminal)]
        return encode_response(resp, table)
    return None, [terminal_not_encodable_loss(terminal)]
