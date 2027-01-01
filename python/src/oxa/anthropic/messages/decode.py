"""Anthropic Messages face → IR conversions (spec/12 §4)."""

from __future__ import annotations

from typing import Any
import json

from oxa._metadata import anthropic_metadata
from dataclasses import replace

from oxa._wire import RawDocument, RawJSONObject, audit_decode, raw_field
from oxa.anthropic.messages.constants import (
    ROLE_ASSISTANT as AN_ROLE_ASSISTANT,
    ROLE_SYSTEM as AN_ROLE_SYSTEM,
    ROLE_USER as AN_ROLE_USER,
)
from oxa.anthropic.messages.constants import (
    STOP_REASON_END_TURN,
    STOP_REASON_MAX_TOKENS,
    STOP_REASON_REFUSAL,
    STOP_REASON_STOP_SEQUENCE,
    STOP_REASON_TOOL_USE,
)
from oxa.anthropic.messages.native import CACHE_CONTROL_LOSS_DETAIL, decode_request_native, parse_cache_control
from oxa.anthropic.messages.normalize import (
    decode_block,
    decode_content,
    decode_system,
    decode_tool_choice,
    loss,
    require_json_object,
)
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    ROLE_ASSISTANT,
    ROLE_USER,
    SIGNATURE_ORIGIN_ANTHROPIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    Block,
    Loss,
    Params,
    ReasoningEffort,
    RefusalBlock,
    Resumption,
    ResponseFormatJsonSchema,
    Request,
    Response,
    SignatureBinding,
    TextBlock,
    Tool,
    Usage,
    response_signature_bindings,
)
from oxa.ir.standard_fields import validate_usage
from oxa.ir.native import (
    INCOMPLETE_CONTENT_LOSS_DETAIL,
    RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL,
)
from oxa.ir.native import (
    NATIVE_KIND_CACHE_CONTROL,
    NATIVE_KIND_DEFER_LOADING,
    NATIVE_KIND_EAGER_INPUT_STREAMING,
    NATIVE_SOURCE_ANTHROPIC,
    DEFER_LOADING_LOSS_DETAIL,
    EAGER_INPUT_STREAMING_LOSS_DETAIL,
    NativeAnnotation,
    NativeOmission,
)
from oxa.ir.constants import LOSS_DEGRADED
from oxa.ir import (
    Message as IrMessage,
)
from oxa.modelmap import Table


def is_custom_tool_input_schema(schema: Any) -> bool:
    if not isinstance(schema, dict) or schema.get("type") != "object":
        return False
    props = schema.get("properties")
    if not isinstance(props, dict) or list(props.keys()) != ["input"]:
        return False
    input_prop = props.get("input")
    return isinstance(input_prop, dict) and input_prop.get("type") == "string"


def _content_block_types(content: Any) -> list[str] | None:
    if not isinstance(content, list):
        return None
    types: list[str] = []
    for item in content:
        if isinstance(item, dict) and isinstance(item.get("type"), str):
            types.append(item["type"])
        else:
            types.append("")
    return types


def _is_server_tool_result_type(block_type: str) -> bool:
    return block_type.endswith("_tool_result") and block_type != "tool_result"


def _assistant_ends_with_server_tool_result(message: dict[str, Any]) -> bool:
    types = _content_block_types(message.get("content"))
    return bool(types) and _is_server_tool_result_type(types[-1])


def _system_run_is_text_only(messages: list[dict[str, Any]]) -> bool:
    for message in messages:
        content = message.get("content")
        if isinstance(content, str):
            continue
        types = _content_block_types(content)
        if types is None or any(block_type != "text" for block_type in types):
            return False
    return True


@audit_decode("anthropic", "request")
def decode_request(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Request, list[Loss]]:
    """Converts an Anthropic Messages wire request to the IR (face → IR)."""
    losses: list[Loss] = []

    max_tokens = wire.get("max_tokens")
    if max_tokens is None or max_tokens <= 0:
        raise ValueError("anthropic: max_tokens is required and must be positive")

    metadata, meta_losses = anthropic_metadata(wire.get("metadata"))
    losses.extend(meta_losses)

    model = str(wire.get("model", ""))
    if table is not None:
        model = table.map(model)

    tools: list[Tool] | None = None
    custom_tools: set[str] = set()
    native_tools: set[str] = set()
    declared_tools: set[str] = set()
    if "tools" in wire and wire["tools"] is not None:
        tools = []
        for index, tool in enumerate(wire["tools"]):
            if not isinstance(tool, dict):
                raise ValueError(f"anthropic: tools[{index}] must be an object")
            name = tool.get("name")
            if name is None:
                raise ValueError(f"anthropic: tools[{index}].name is required")
            if not isinstance(name, str):
                raise ValueError(f"anthropic: tools[{index}].name must be a string")
            if not name:
                raise ValueError(f"anthropic: tools[{index}].name cannot be empty")
            declared_tools.add(name)

            tool_type = None
            if "type" in tool:
                tool_type = tool["type"]
                if not isinstance(tool_type, str):
                    raise ValueError(f"anthropic: tools[{index}].type must be a string")
                if tool_type and tool_type not in ("function", "custom"):
                    native_tools.add(name)
                    definition = raw_field(raw_text, f"tools[{index}]")
                    if not definition:
                        definition = json.dumps(tool, ensure_ascii=False)
                    tools.append(
                        Tool(
                            type="native",
                            name=name,
                            source="anthropic",
                            definition=definition,
                        )
                    )
                    continue

            if "strict" in tool and not isinstance(tool["strict"], bool):
                raise ValueError(f"anthropic: tools[{index}].strict must be a boolean")
            schema = tool.get("input_schema")
            require_json_object(schema, f"tools[{index}].input_schema")
            desc = tool.get("description")
            if "defer_loading" in tool:
                dl = tool["defer_loading"]
                if not isinstance(dl, bool):
                    raise ValueError(f"anthropic: tools[{index}].defer_loading must be a boolean")
                if dl is True and "cache_control" in tool:
                    raise ValueError(f"anthropic: tools[{index}]: cannot specify both defer_loading and cache_control")
            native_list: list[NativeAnnotation] = []
            if tool.get("defer_loading") is True:
                native_list.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_ANTHROPIC,
                        kind=NATIVE_KIND_DEFER_LOADING,
                        value="true",
                        omission=NativeOmission(field="defer_loading", reason=LOSS_DEGRADED, detail=DEFER_LOADING_LOSS_DETAIL),
                    )
                )
            elif "cache_control" in tool:
                canon, l = parse_cache_control(tool["cache_control"], f"tools[{index}].cache_control")
                if l is not None:
                    losses.append(l)
                if canon is not None:
                    native_list.append(
                        NativeAnnotation(
                            source=NATIVE_SOURCE_ANTHROPIC,
                            kind=NATIVE_KIND_CACHE_CONTROL,
                            value=canon,
                            omission=NativeOmission(field="cache_control", reason=LOSS_UNMAPPED_FIELD, detail=CACHE_CONTROL_LOSS_DETAIL),
                        )
                    )
            if "eager_input_streaming" in tool:
                es = tool["eager_input_streaming"]
                if not isinstance(es, bool):
                    raise ValueError(f"anthropic: tools[{index}].eager_input_streaming must be a boolean")
                native_list.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_ANTHROPIC,
                        kind=NATIVE_KIND_EAGER_INPUT_STREAMING,
                        value="true" if es else "false",
                        omission=NativeOmission(
                            field="eager_input_streaming",
                            reason=LOSS_DEGRADED,
                            detail=EAGER_INPUT_STREAMING_LOSS_DETAIL,
                        ) if es else None,
                    )
                )
            native = tuple(native_list)
            if "strict" not in tool and is_custom_tool_input_schema(schema):
                custom_tools.add(name)
                tools.append(
                    Tool(
                        name=name,
                        description=desc if desc else None,
                        type="custom",
                        native=native,
                    )
                )
            else:
                tools.append(
                    Tool(
                        name=name,
                        description=desc if desc else None,
                        input_schema=schema,
                        strict=tool.get("strict"),
                        native=native,
                    )
                )

    tool_choice, tc_losses = decode_tool_choice(wire.get("tool_choice"), custom_tools=custom_tools, native_tools=native_tools)
    losses.extend(tc_losses)

    system, sys_losses = decode_system(wire.get("system"))
    losses.extend(sys_losses)

    raw_messages = wire.get("messages", [])
    if not raw_messages:
        raise ValueError("anthropic: request carries no messages")

    for i, msg in enumerate(raw_messages):
        role_str = msg.get("role", "")
        if role_str == AN_ROLE_SYSTEM:
            if i == 0:
                raise ValueError("anthropic: messages[0]: system message cannot appear at messages[0]")
            last_in_run = i
            while last_in_run + 1 < len(raw_messages) and raw_messages[last_in_run + 1].get("role", "") == AN_ROLE_SYSTEM:
                last_in_run += 1
            prev = raw_messages[i - 1]
            prev_role = prev.get("role", "")
            if prev_role not in (AN_ROLE_USER, AN_ROLE_SYSTEM):
                if (
                    prev_role != AN_ROLE_ASSISTANT
                    or not _assistant_ends_with_server_tool_result(prev)
                    or not _system_run_is_text_only(raw_messages[i : last_in_run + 1])
                ):
                    raise ValueError(f"anthropic: messages[{i}]: system message must follow a user turn")
            if last_in_run + 1 < len(raw_messages):
                next_role = raw_messages[last_in_run + 1].get("role", "")
                if next_role != AN_ROLE_ASSISTANT:
                    raise ValueError(f"anthropic: messages[{i}]: system message must be followed by an assistant turn or be the last message")
        elif role_str not in (AN_ROLE_USER, AN_ROLE_ASSISTANT):
            raise ValueError(f"anthropic: messages[{i}]: unknown role {role_str!r}")

    custom_call_ids: set[str] = set()
    messages: list[IrMessage] = []
    from oxa.ir.types import ToolChangeGroup, ToolChangePart
    from oxa.anthropic.messages.tool_change import decode_change
    tool_change_groups: list[ToolChangeGroup] = []
    for index, msg in enumerate(raw_messages):
        role_str = msg.get("role", "")
        if role_str == AN_ROLE_SYSTEM:
            if "clear_at" in msg:
                losses.append(loss(f"messages[{index}].clear_at", "clear_at", LOSS_UNMAPPED_FIELD, "Anthropic system message clear_at has no IR equivalent"))
            if "output_config" in msg:
                losses.append(loss(f"messages[{index}].output_config", "output_config", LOSS_UNMAPPED_FIELD, "Anthropic per-message output_config has no IR equivalent"))
            content = msg.get("content")
            if content is None:
                raise ValueError(f"anthropic: messages[{index}]: content is missing")
            if isinstance(content, list) and any(isinstance(b, dict) and b.get("type") in ("tool_addition", "tool_removal") for b in content):
                parts: list[ToolChangePart] = []
                for j, block in enumerate(content):
                    path = f"messages[{index}].content[{j}]"
                    if not isinstance(block, dict): raise ValueError(f"anthropic: {path} must be an object")
                    if block.get("type") == "text":
                        if not isinstance(block.get("text"), str): raise ValueError(f"anthropic: {path}.text must be a string")
                        native = ()
                        if "cache_control" in block:
                            canon, l = parse_cache_control(block["cache_control"], path + ".cache_control")
                            if l is not None: losses.append(l)
                            if canon is not None: native = (NativeAnnotation(source=NATIVE_SOURCE_ANTHROPIC, kind=NATIVE_KIND_CACHE_CONTROL, value=canon, omission=NativeOmission(field="cache_control", reason=LOSS_UNMAPPED_FIELD, detail=CACHE_CONTROL_LOSS_DETAIL)),)
                        parts.append(ToolChangePart(type="text", text=block["text"], native=native))
                    else:
                        change = decode_change(block, path, losses)
                        parts.append(ToolChangePart(type="tool_change", change=change))
                        if change.tool is not None:
                            declared_tools.add(change.tool.name)
                            if change.tool.type == "custom":
                                custom_tools.add(change.tool.name)
                            else:
                                custom_tools.discard(change.tool.name)
                tool_change_groups.append(ToolChangeGroup(message_index=len(messages), content_index=-1, parts=parts))
                continue
            if isinstance(content, str):
                system.append(TextBlock(text=content))
            elif isinstance(content, list):
                for j, block in enumerate(content):
                    if not isinstance(block, dict) or block.get("type") != "text":
                        raise ValueError(f"anthropic: messages[{index}]: system content must be text")
                    native = ()
                    if "cache_control" in block:
                        canon, l = parse_cache_control(block["cache_control"], f"messages[{index}].content[{j}].cache_control")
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
                    system.append(TextBlock(text=block.get("text", ""), native=native))
            else:
                raise ValueError(f"anthropic: messages[{index}]: system content must be text")

            losses.append(
                loss(
                    f"messages[{index}].role",
                    "role",
                    LOSS_DEGRADED,
                    "Anthropic mid-conversation system message is carried as request-level system content; mid-conversation position is not preserved.",
                )
            )
            continue

        if role_str == AN_ROLE_USER:
            role = ROLE_USER
        elif role_str == AN_ROLE_ASSISTANT:
            role = ROLE_ASSISTANT
        else:
            raise ValueError(f"anthropic: messages[{index}]: unknown role {role_str!r}")

        content_path = f"messages[{index}].content"
        blocks, b_losses = decode_content(
            msg.get("content"), content_path, raw_text, custom_tools, custom_call_ids, declared_tools, is_request=True
        )
        if role == ROLE_USER:
            for b_idx, blk in enumerate(blocks):
                if getattr(blk, "type", "") == "redacted_thinking":
                    raise ValueError(f"anthropic: messages[{index}].content[{b_idx}]: redacted_thinking is not permitted in user messages")
                if getattr(blk, "type", "") == "text" and getattr(blk, "citations", None):
                    raise ValueError(f"anthropic: messages[{index}].content[{b_idx}].citations: citations are not permitted on user text blocks")
        losses.extend(b_losses)
        messages.append(IrMessage(role=role, content=blocks))

    stop = wire.get("stop_sequences")
    stop_sequences = [s for s in stop if s] if isinstance(stop, list) and stop else None

    response_format = None
    output_config = wire.get("output_config")
    if output_config is not None and not isinstance(output_config, dict):
        raise ValueError("anthropic: output_config must be an object or null")
    if isinstance(output_config, dict) and "format" in output_config:
        fmt = output_config["format"]
        if not isinstance(fmt, dict) or not isinstance(fmt.get("type"), str) or not fmt["type"]:
            raise ValueError("anthropic: output_config.format requires an object with a non-empty type")
        if fmt["type"] != "json_schema":
            losses.append(loss("output_config.format.type", "type", LOSS_UNMAPPED_VALUE, ""))
        elif not isinstance(fmt.get("schema"), dict):
            raise ValueError("anthropic: output_config.format.schema must be an object")
        else:
            response_format = ResponseFormatJsonSchema(
                name="", schema=fmt["schema"],
                schema_raw=raw_field(raw_text, "output_config.format.schema"),
            )

    params = Params(
        response_format=response_format,
        temperature=wire.get("temperature"),
        top_p=wire.get("top_p"),
        max_tokens=max_tokens,
        stop_sequences=stop_sequences,
    )

    req = Request(
        model=model,
        messages=messages,
        system=system,
        tools=tools if tools else None,
        tool_choice=tool_choice,
        params=params,
        metadata=metadata,
        tool_change_groups=tool_change_groups,
    )

    req, native_losses = decode_request_native(wire, req)
    losses.extend(native_losses)

    # Bind each function tool's input_schema to its source text so the raw
    # serializer re-emits the original spelling and whitespace (spec/12 §3,
    # INV-1, spec/24 N-SC-13).
    document = raw_text if isinstance(raw_text, RawDocument) else None
    if document is not None and req.tools:
        tools = []
        for index, tool in enumerate(req.tools):
            if tool.type == "function" and isinstance(tool.input_schema, dict):
                source = document.field(("tools", index, "input_schema"))
                if source is not None:
                    tool = replace(
                        tool,
                        input_schema=RawJSONObject(source, "input_schema", default_mode="compact"),
                    )
            tools.append(tool)
        req = replace(req, tools=tools)

    from oxa.ir.tool_result_status import validate_async_tool_pairing

    try:
        validate_async_tool_pairing(req)
    except ValueError as exc:
        raise ValueError(f"anthropic: {exc}") from exc
    return req, losses


@audit_decode("anthropic", "response")
def decode_response(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Response, list[Loss]]:
    """Converts an Anthropic Messages wire response to the IR (face → IR)."""
    losses: list[Loss] = []

    content_raw = wire.get("content", [])
    if not isinstance(content_raw, list):
        raise ValueError("anthropic: content must be a list of blocks")
    content: list[Block] = []
    for index, block in enumerate(content_raw):
        if not isinstance(block, dict):
            raise ValueError(f"anthropic: content[{index}] must be a block object")
        decoded, b_losses, mapped = decode_block(block, f"content[{index}]", raw_text)
        if mapped:
            content.extend(decoded)
        losses.extend(b_losses)

    stop_reason, stop_loss = decode_stop_reason(wire.get("stop_reason"))
    if stop_loss is not None:
        losses.append(stop_loss)

    resumption: Resumption | None = None
    stop_details = wire.get("stop_details")
    if stop_details is not None:
        if not isinstance(stop_details, dict):
            raise ValueError("anthropic: stop_details must be an object")
        if "resumption" in stop_details:
            raw_resumption = stop_details["resumption"]
            if not isinstance(raw_resumption, dict):
                raise ValueError("anthropic: stop_details.resumption must be an object")
            r_type = raw_resumption.get("type")
            if not isinstance(r_type, str) or not r_type:
                raise ValueError("anthropic: stop_details.resumption.type must be a non-empty string")
            if "token" in raw_resumption and raw_resumption["token"] is not None and not isinstance(raw_resumption["token"], str):
                raise ValueError("anthropic: stop_details.resumption.token must be a string or null")
            if r_type not in ("available", "unavailable", "available_on_other_model"):
                losses.append(
                    loss(
                        "stop_details.resumption.type",
                        "type",
                        LOSS_UNMAPPED_VALUE,
                        RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL,
                    )
                )
            token = raw_resumption.get("token")
            resumption = Resumption(
                type=r_type,
                token=token if isinstance(token, str) else None,
            )
        if stop_reason == STOP_REFUSAL:
            sd_type = stop_details.get("type")
            if not isinstance(sd_type, str):
                raise ValueError("anthropic: stop_details.type must be a string")
            if sd_type == "refusal":
                category = stop_details.get("category")
                if category is not None and not isinstance(category, str):
                    raise ValueError("anthropic: stop_details.category must be a string or null")
                explanation = stop_details.get("explanation")
                if explanation is not None and not isinstance(explanation, str):
                    raise ValueError("anthropic: stop_details.explanation must be a string or null")
                if explanation or category:
                    content.append(RefusalBlock(
                        refusal=explanation if isinstance(explanation, str) else "",
                        category=category if isinstance(category, str) else None,
                    ))

    if "incomplete_content" in wire:
        losses.append(
            Loss(
                path="incomplete_content",
                field="incomplete_content",
                reason=LOSS_UNMAPPED_FIELD,
                detail=INCOMPLETE_CONTENT_LOSS_DETAIL,
            )
        )

    model = str(wire.get("model", ""))
    if table is not None:
        model = table.map(model)

    usage_raw = wire.get("usage", {})
    usage = Usage(
        input_tokens=int(usage_raw.get("input_tokens", 0)),
        output_tokens=int(usage_raw.get("output_tokens", 0)),
        cache_read_input_tokens=(
            int(usage_raw["cache_read_input_tokens"])
            if usage_raw.get("cache_read_input_tokens") is not None
            else None
        ),
        cache_creation_input_tokens=(
            int(usage_raw["cache_creation_input_tokens"])
            if usage_raw.get("cache_creation_input_tokens") is not None
            else None
        ),
    )
    validate_usage(usage)

    stop_seq = wire.get("stop_sequence")

    return (
        Response(
            id=str(wire.get("id", "")),
            model=model,
            content=content,
            stop_reason=stop_reason,
            usage=usage,
            stop_sequence=stop_seq if stop_seq else None,
            resumption=resumption,
        ),
        losses,
    )


def decode_stop_reason(stop: Any) -> tuple[str, Loss | None]:
    if stop == STOP_REASON_END_TURN:
        return STOP_END_TURN, None
    if stop == STOP_REASON_MAX_TOKENS:
        return STOP_MAX_TOKENS, None
    if stop == STOP_REASON_STOP_SEQUENCE:
        return STOP_STOP_SEQUENCE, None
    if stop == STOP_REASON_TOOL_USE:
        return STOP_TOOL_USE, None
    if stop == STOP_REASON_REFUSAL:
        return STOP_REFUSAL, None
    if not stop:
        raise ValueError("anthropic: stop_reason is missing")
    return (
        STOP_OTHER,
        loss(
            "stop_reason",
            "stop_reason",
            LOSS_UNMAPPED_VALUE,
            f"Anthropic stop_reason {stop!r} has no IR equivalent",
        ),
    )


def decode_request_json(raw_text: str, table: Table | None = None) -> tuple[Request, list[Loss]]:
    document = RawDocument(raw_text)
    return decode_request(document.data, document, table)


def decode_response_json(raw_text: str, table: Table | None = None) -> tuple[Response, list[Loss]]:
    document = RawDocument(raw_text)
    return decode_response(document.data, document, table)


def decode_response_with_signature_bindings(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response`` plus native Anthropic thinking signature bindings."""
    response, losses = decode_response(wire, raw_text, table)
    bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_ANTHROPIC)
    return response, bindings, losses


def decode_response_json_with_signature_bindings(
    raw_text: str, table: Table | None = None
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response_json`` plus native Anthropic thinking signature bindings."""
    response, losses = decode_response_json(raw_text, table)
    bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_ANTHROPIC)
    return response, bindings, losses
