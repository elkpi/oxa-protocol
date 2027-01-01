"""OpenAI Responses IR → face conversions (spec/11 §4)."""

from __future__ import annotations

import json
from collections.abc import Sequence
from dataclasses import replace
from typing import Any

from oxa.ir import (
    Tool,
    EncryptedContentBlock,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    CustomToolResultBlock,
    CustomToolUseBlock,
    CustomToolFormatGrammar,
    CustomToolFormatText,
    ImageBlock,
    Loss,
    Request,
    Response,
    ResponseFormat,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    ResponseFormatText,
    TextBlock,
    ThinkingBlock,
    RedactedThinkingBlock,
    ToolUseBlock,
    CompactionItemBlock,
    ServerToolUseBlock,
    WebSearchToolResultBlock,
    WebSearchCallBlock,
    RefusalBlock,
    ToolReferenceBlock,
    WebCitation,
    Terminal,
    TERMINAL_COMPLETED,
    TERMINAL_REQUIRES_ACTION,
    TERMINAL_INCOMPLETE,
    TERMINAL_FAILED,
    TERMINAL_REFUSAL,
    classify_tool_calls,
    terminal_not_encodable_loss,
    validate_terminal,
    validate_web_citation,
    validate_web_citations,
)
from oxa.ir.native import omitted_native_request_losses, RESUMPTION_LOSS_DETAIL
from oxa.ir.codec import validate_citation
from oxa.ir import (
    ROLE_ASSISTANT as IR_ROLE_ASSISTANT,
)
from oxa.ir import (
    ROLE_USER as IR_ROLE_USER,
)
from oxa.modelmap import Table
from oxa.openai.responses.constants import (
    ERROR_CODE_REFUSAL,
    INCOMPLETE_REASON_MAX_OUTPUT_TOKENS,
    ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT,
    ITEM_TYPE_MESSAGE,
    ITEM_TYPE_REASONING,
    OBJECT_RESPONSE,
    PART_TYPE_OUTPUT_TEXT,
    ROLE_ASSISTANT,
    ROLE_USER,
    STATUS_COMPLETED,
    STATUS_FAILED,
    STATUS_INCOMPLETE,
    TOOL_TYPE_FUNCTION,
    TOOL_TYPE_CUSTOM,
)
from oxa.ir.standard_fields import (
    phase_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.openai.responses.standard_fields import encode_usage
from oxa.openai.responses.normalize import (
    encode_apply_patch_operation,
    encode_assistant_message,
    encode_image_block,
    encode_tool_choice,
    encode_user_message,
    loss,
)


import json
from oxa.ir.native import (
    NATIVE_SOURCE_OPENAI,
    NATIVE_KIND_CONTAINER,
    NATIVE_KIND_DEFER_LOADING,
)


def parse_container_path(
    tool: Tool, cache: dict[str, list[dict[str, Any]]] | None = None
) -> list[dict[str, Any]] | None:
    for ann in tool.native or ():
        if ann.source == NATIVE_SOURCE_OPENAI and ann.kind == NATIVE_KIND_CONTAINER:
            if cache is not None:
                cached = cache.get(ann.value)
                if cached is not None:
                    return cached
            try:
                parsed = json.loads(ann.value)
                if isinstance(parsed, dict) and isinstance(parsed.get("path"), list) and parsed["path"]:
                    path = parsed["path"]
                    if cache is not None:
                        cache[ann.value] = path
                    return path
            except Exception:
                pass
            single = ann.value.strip('"')
            if single:
                raw_name = tool.name or ""
                dot_idx = raw_name.find(".")
                name = raw_name[:dot_idx] if dot_idx > 0 else raw_name
                return [{"type": single, "name": name}]
    return None


def _container_prefix(path_stack: list[dict[str, Any]], depth: int) -> str:
    return ".".join(entry["name"] for entry in path_stack[: depth + 1]) + "."


def _container_child(sub_tool: Tool, prefix: str) -> dict[str, Any]:
    raw_name = sub_tool.name or ""
    if raw_name.startswith(prefix):
        stripped_name = raw_name[len(prefix):]
    else:
        last_dot = raw_name.rfind(".")
        stripped_name = raw_name[last_dot + 1:] if last_dot >= 0 else raw_name
    has_defer = False
    for ann in sub_tool.native or ():
        if ann.kind == NATIVE_KIND_DEFER_LOADING and ann.value == "true":
            has_defer = True
            break
    if sub_tool.type == "custom":
        child: dict[str, Any] = {"type": TOOL_TYPE_CUSTOM, "name": stripped_name}
        if sub_tool.description is not None:
            child["description"] = sub_tool.description
        if sub_tool.format is not None:
            child["format"] = encode_custom_tool_format(sub_tool.format)
        if has_defer:
            child["defer_loading"] = True
        return child
    child = {"type": TOOL_TYPE_FUNCTION, "name": stripped_name, "parameters": sub_tool.input_schema}
    if sub_tool.strict is not None:
        child["strict"] = sub_tool.strict
    if sub_tool.description is not None:
        child["description"] = sub_tool.description
    if has_defer:
        child["defer_loading"] = True
    return child


def _container_result(curr: dict[str, Any], child_tools: list[dict[str, Any]]) -> dict[str, Any]:
    res: dict[str, Any] = {"type": curr["type"], "name": curr["name"], "tools": child_tools}
    if "description" in curr and curr["description"] is not None:
        res["description"] = curr["description"]
    return res


def _same_container_name_prefix(
    a: list[dict[str, Any]], b: list[dict[str, Any]], depth: int
) -> bool:
    for index in range(depth + 1):
        if a[index]["name"] != b[index]["name"]:
            return False
    return True


def _build_nested_container(
    path_stack: list[dict[str, Any]],
    prefix: str,
    tools: Sequence[Tool],
    paths: Sequence[list[dict[str, Any]] | None],
    start: int,
    end: int,
    depth: int,
) -> dict[str, Any]:
    # Grouping compares whole path entries, never the name alone: a tool whose
    # path ends at this level renders as a direct child of it, and tools
    # sharing the next entry recurse into a nested container built from their
    # full path. Every tool renders exactly once, in encounter order (N-R-15).
    curr = path_stack[depth]
    child_tools: list[dict[str, Any]] = []
    k = start
    while k < end:
        sub_path = paths[k]
        if not sub_path or len(sub_path) <= depth + 1:
            child_tools.append(_container_child(tools[k], prefix))
            k += 1
            continue
        next_entry = sub_path[depth + 1]
        m = k + 1
        while m < end:
            p = paths[m]
            if not p or len(p) <= depth + 1 or p[depth + 1] != next_entry:
                break
            m += 1
        if _same_container_name_prefix(path_stack, sub_path, depth):
            next_prefix = prefix + next_entry["name"] + "."
        else:
            next_prefix = _container_prefix(sub_path, depth + 1)
        child_tools.append(
            _build_nested_container(
                sub_path, next_prefix, tools, paths, k, m, depth + 1
            )
        )
        k = m
    return _container_result(curr, child_tools)


def build_nested_container(
    path_stack: list[dict[str, Any]], tools: Sequence[Tool], depth: int = 0
) -> dict[str, Any]:
    paths = [parse_container_path(tool) for tool in tools]
    return _build_nested_container(
        path_stack,
        _container_prefix(path_stack, depth),
        tools,
        paths,
        0,
        len(paths),
        depth,
    )


def encode_responses_grouped_tools(tools: Sequence[Tool], losses: list[Loss]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    path_cache: dict[str, list[dict[str, Any]]] = {}
    paths: list[list[dict[str, Any]] | None] = [
        None
        if tool.type in ("native", "apply_patch")
        else parse_container_path(tool, path_cache)
        for tool in tools
    ]
    i = 0
    while i < len(tools):
        tool = tools[i]
        if tool.type == "native":
            if tool.source == "openai":
                out.append(json.loads(tool.definition))
            else:
                losses.append(
                    loss(
                        f"tools[{i}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f'native tool "{tool.name}" from "{tool.source}" cannot be represented by the target protocol',
                    )
                )
            i += 1
            continue

        if tool.type == "apply_patch":
            out.append({"type": "apply_patch"})
            i += 1
            continue

        container_path = paths[i]
        dot_idx = tool.name.find(".") if tool.name else -1
        if container_path:
            root = container_path[0]
            j = i
            while j < len(tools):
                next_tool = tools[j]
                if next_tool.type in ("native", "apply_patch"):
                    break
                next_path = paths[j]
                if not next_path or next_path[0] != root:
                    break
                j += 1
            out.append(
                _build_nested_container(
                    container_path,
                    _container_prefix(container_path, 0),
                    tools,
                    paths,
                    i,
                    j,
                    0,
                )
            )
            i = j
            continue
        elif dot_idx > 0 and tool.name:
            prefix = tool.name[:dot_idx]
            j = i
            while j < len(tools):
                next_tool = tools[j]
                if next_tool.type in ("native", "apply_patch"):
                    break
                if not next_tool.name or not next_tool.name.startswith(prefix + "."):
                    break
                j += 1
            out.append(
                _build_nested_container(
                    [{"type": "namespace", "name": prefix}],
                    prefix + ".",
                    tools,
                    paths,
                    i,
                    j,
                    0,
                )
            )
            i = j
            continue

        has_defer = False
        for ann in tool.native or ():
            if ann.kind == NATIVE_KIND_DEFER_LOADING and ann.value == "true":
                has_defer = True
                break
        if tool.type == "custom":
            t_dict = {"type": TOOL_TYPE_CUSTOM, "name": tool.name}
            if tool.description is not None:
                t_dict["description"] = tool.description
            if tool.format is not None:
                t_dict["format"] = encode_custom_tool_format(tool.format)
            if has_defer:
                t_dict["defer_loading"] = True
            out.append(t_dict)
        else:
            if tool.input_schema is None:
                raise ValueError(f"responses: tools[{len(out)}].input_schema is required")
            t_dict = {"type": TOOL_TYPE_FUNCTION, "name": tool.name, "parameters": tool.input_schema}
            if tool.strict is not None:
                t_dict["strict"] = tool.strict
            if tool.description:
                t_dict["description"] = tool.description
            if has_defer:
                t_dict["defer_loading"] = True
            out.append(t_dict)
        i += 1
    return out


def _encode_request_strict_schema_with_plan(
    req: Request,
    table: Table | None,
    schema_fallback_name: str,
    host_schema_validation: bool,
    official_audio_output: bool,
):
    from oxa.ir.schema_dialect import (
        SCHEMA_HOST_OPENAI_STRICT,
        SCHEMA_TARGET_JSON_SCHEMA,
        StrictOptions,
        plan_strict_request,
    )

    encode_request(req, table, official_audio_output=official_audio_output)
    plan = plan_strict_request(req, SCHEMA_TARGET_JSON_SCHEMA, StrictOptions(
        response_format_name_required=True,
        schema_fallback_name=schema_fallback_name,
        anonymous_name_loss_detail="Responses requires a non-empty schema name",
        host_schema=SCHEMA_HOST_OPENAI_STRICT if host_schema_validation else "",
    ))
    if plan.request is None:
        return None, list(plan.losses), plan
    wire, losses = encode_request(plan.request, table, official_audio_output=official_audio_output)
    return wire, losses, plan


def encode_request_strict_schema(
    req: Request,
    table: Table | None = None,
    schema_fallback_name: str = "",
    host_schema_validation: bool = False,
    *,
    official_audio_output: bool = False,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """encode_request with strict schema handling (spec/24 N-SC-2)."""
    wire, losses, _ = _encode_request_strict_schema_with_plan(
        req, table, schema_fallback_name, host_schema_validation, official_audio_output
    )
    return wire, losses


def encode_request_json_strict_schema(
    req: Request,
    table: Table | None = None,
    schema_fallback_name: str = "",
    host_schema_validation: bool = False,
    *,
    official_audio_output: bool = False,
) -> tuple[str | None, list[Loss]]:
    """[`encode_request_strict_schema`] rendered to JSON text. Every verified
    schema source keeps its bytes on the document (N-SC-13), so a
    non-canonical number token such as `-0` survives the strict encode."""
    from oxa._raw_schema import serialize_json_with_schema
    from oxa._wire import dump_json

    wire, losses, plan = _encode_request_strict_schema_with_plan(
        req, table, schema_fallback_name, host_schema_validation, official_audio_output
    )
    if wire is None:
        return None, losses
    # The plan rewrites schemas and carries the rewritten text as schema_raw;
    # read the format off the planned request so the splice never writes back
    # a source the plan replaced.
    fmt = plan.request.params.response_format if plan.request and plan.request.params else None
    if isinstance(fmt, ResponseFormatJsonSchema) and fmt.schema_raw is not None:
        return (
            serialize_json_with_schema(
                wire, ("text", "format", "schema"), fmt.schema, fmt.schema_raw, verbatim=True
            ),
            losses,
        )
    return dump_json(wire, verbatim=True), losses


def encode_request(
    req: Request,
    table: Table | None = None,
    official_audio_output: bool = False,
    *,
    strict_schema: bool = False,
    schema_fallback_name: str = "",
    host_schema_validation: bool = False,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """Converts an IR request to a Responses wire request (IR → face).

    ``official_audio_output`` opts plain wav/mp3 inline audio into the nested
    ``input_audio`` object (spec/19 N-AUD-2); by default inline audio is a
    data URL. It stays the third positional parameter, as released in v4.0.0.
    ``strict_schema`` and ``schema_fallback_name`` are keyword-only, so a
    positional call cannot select the strict encoder. Call
    ``encode_request_strict_schema`` when that is what you want.
    """
    if strict_schema:
        return encode_request_strict_schema(
            req,
            table,
            schema_fallback_name,
            host_schema_validation,
            official_audio_output=official_audio_output,
        )
    from oxa.ir.tool_result_status import has_running_tool_results

    if has_running_tool_results(req):
        raise ValueError(
            'responses: async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)'
        )
    from oxa.ir.codec import validate_tool_availability
    validate_tool_availability(req)
    for message_index, message in enumerate(req.messages):
        for block_index, block in enumerate(message.content):
            validate_block_standard_fields(block, f"messages[{message_index}].content[{block_index}]")
    losses: list[Loss] = []

    model = req.model
    if table is not None:
        model = table.map(model)

    out: dict[str, Any] = {
        "model": model,
    }
    if req.metadata:
        out["metadata"] = dict(req.metadata)

    if req.system:
        instructions, leading = _encode_system_instructions(req.system)
        if instructions is not None:
            out["instructions"] = instructions
    else:
        leading = []

    tools_wire: list[dict[str, Any]] = []
    if req.tools:
        tools_wire = encode_responses_grouped_tools(req.tools, losses)
        if tools_wire:
            out["tools"] = tools_wire

    native_named_choice_dropped = (
        req.tool_choice is not None
        and req.tool_choice.mode == "tool"
        and (
            req.tool_choice.tool_type == "native"
            or any(t.type == "native" and t.name == req.tool_choice.name for t in (req.tools or ()))
        )
        and not any(t.type == "native" and t.name == req.tool_choice.name and t.source == "openai" for t in (req.tools or ()))
    )
    choice_wire, choice_loss = encode_tool_choice(req.tool_choice)
    if req.tools and not tools_wire and req.tool_choice is not None and req.tool_choice.mode == "any":
        choice_wire = None
        choice_loss = loss("tool_choice", "tool_choice", LOSS_UNSUPPORTED_SEMANTIC, "all tool declarations were dropped")
    elif native_named_choice_dropped:
        choice_wire = None
        choice_loss = loss(
            "tool_choice",
            "tool_choice",
            LOSS_UNSUPPORTED_SEMANTIC,
            f'native tool choice "{req.tool_choice.name}" cannot be represented by the target protocol',
        )
    if choice_wire is not None:
        out["tool_choice"] = choice_wire
    if choice_loss is not None:
        losses.append(choice_loss)
    if req.tool_choice is not None and req.tool_choice.disable_parallel is not None:
        out["parallel_tool_calls"] = not req.tool_choice.disable_parallel
    elif req.native:
        for n in req.native:
            if n.source == "anthropic" and n.kind == "disable_parallel_tool_use":
                try:
                    val = json.loads(n.value)
                    if isinstance(val, bool):
                        out["parallel_tool_calls"] = not val
                        break
                except Exception:
                    pass

    items: list[dict[str, Any]] = list(leading)

    def append_compaction(after: int) -> None:
        for item in req.compaction_items:
            if item.after_message != after:
                continue
            if item.after_message < -1 or item.after_message >= len(req.messages):
                raise ValueError("responses: compaction_items after_message is out of range")
            if not item.encrypted_content:
                raise ValueError("responses: compaction item encrypted_content is required")
            wire_item: dict[str, Any] = {"type": "compaction", "encrypted_content": item.encrypted_content}
            if item.id:
                wire_item["id"] = item.id
            if item.created_by:
                wire_item["created_by"] = item.created_by
            items.append(wire_item)

    append_compaction(-1)
    for group in req.tool_change_groups:
        if (group.message_index < 0 or group.message_index > len(req.messages)
                or group.content_index < -1
                or (group.content_index >= 0 and (
                    group.message_index == len(req.messages)
                    or group.content_index > len(req.messages[group.message_index].content)))):
            raise ValueError("responses: invalid tool change group position")

    def emit_groups(message_index: int, content_index: int) -> None:
        for group_index, group in enumerate(req.tool_change_groups):
            if group.message_index == message_index and group.content_index == content_index:
                group_item, group_losses = encode_tool_change_group(group, group_index)
                if group_item is not None:
                    items.append(group_item)
                losses.extend(group_losses)

    def emit_segment(message: Any, index: int, start: int, end: int) -> None:
        if message.role == IR_ROLE_USER:
            msg_items, msg_losses = encode_user_message(replace(message, content=message.content[start:end]), f"messages[{index}]", offset=start, official_audio_output=official_audio_output)
        elif message.role == IR_ROLE_ASSISTANT:
            msg_items, msg_losses = encode_assistant_message(message.content[start:end], f"messages[{index}].content")
        else:
            raise ValueError(f"responses: messages[{index}] has invalid role")
        items.extend(msg_items)
        # Segment-local content indices must still identify the original IR block.
        for item in msg_losses:
            prefix = f"messages[{index}].content["
            if message.role == IR_ROLE_ASSISTANT and start and item.field == "signature" and item.path.startswith(prefix):
                block_index, sep, suffix = item.path[len(prefix):].partition("]")
                if sep and block_index.isdigit():
                    item = replace(item, path=f"{prefix}{int(block_index) + start}]{suffix}")
            losses.append(item)

    for index, message in enumerate(req.messages):
        emit_groups(index, -1)
        boundaries = sorted({g.content_index for g in req.tool_change_groups if g.message_index == index and g.content_index >= 0})
        start = 0
        for boundary in boundaries:
            if boundary > start:
                emit_segment(message, index, start, boundary)
            emit_groups(index, boundary)
            start = boundary
        if start < len(message.content) or not message.content:
            emit_segment(message, index, start, len(message.content))
        append_compaction(index)
    emit_groups(len(req.messages), -1)
    if (
        len(req.system) == 0
        and len(items) == 1
        and items[0].get("role") == ROLE_USER
        and not items[0].get("phase")
        and isinstance(items[0].get("content"), str)
    ):
        out["input"] = items[0]["content"]
    else:
        out["input"] = items

    if req.params:
        send_top = req.params.top_logprobs
        if req.params.logprobs is not None:
            if req.params.logprobs:
                if req.params.top_logprobs is None:
                    losses.append(
                        loss(
                            "params.logprobs",
                            "logprobs",
                            LOSS_UNMAPPED_FIELD,
                            "Responses has no logprobs boolean; top_logprobs is the sampling switch",
                        )
                    )
            else:
                send_top = None
                losses.append(
                    loss(
                        "params.logprobs",
                        "logprobs",
                        LOSS_UNMAPPED_FIELD,
                        "Responses has no logprobs boolean; explicit false is dropped",
                    )
                )
        if send_top is not None:
            out["top_logprobs"] = send_top
        if req.params.temperature is not None:
            out["temperature"] = req.params.temperature
        if req.params.top_p is not None:
            out["top_p"] = req.params.top_p
        if req.params.max_tokens is not None:
            out["max_output_tokens"] = req.params.max_tokens
        if req.params.reasoning_effort is not None:
            out["reasoning"] = {"effort": req.params.reasoning_effort}
        if req.params.response_format is not None:
            rf = req.params.response_format
            if isinstance(rf, ResponseFormatJsonSchema) and not rf.name:
                losses.append(loss("params.response_format", "name", LOSS_UNSUPPORTED_SEMANTIC, "Responses requires a non-empty schema name"))
            else:
                out["text"] = {"format": encode_text_format(rf)}
        if req.params.verbosity is not None:
            out.setdefault("text", {})["verbosity"] = req.params.verbosity
        if req.params.stop_sequences:
            losses.append(
                loss(
                    "params.stop_sequences",
                    "stop_sequences",
                    LOSS_UNMAPPED_FIELD,
                    "Responses requests have no stop-sequences parameter; the IR stop sequences are dropped.",
                )
            )

    if req.native:
        for n in req.native:
            if n.source == "openai" and n.kind == "store":
                try:
                    val = json.loads(n.value)
                    if isinstance(val, bool) or val is None:
                        out["store"] = val
                except Exception:
                    pass
            elif n.source == "openai" and n.kind == "prompt_cache_key":
                try:
                    val = json.loads(n.value)
                    if isinstance(val, str):
                        out["prompt_cache_key"] = val
                except Exception:
                    pass
            elif n.source == "openai" and n.kind == "prompt_cache_options":
                try:
                    val = json.loads(n.value)
                    out["prompt_cache_options"] = val
                except Exception:
                    pass
            elif n.source == "openai" and n.kind == "context_management":
                try:
                    val = json.loads(n.value)
                    if isinstance(val, list):
                        out["context_management"] = val
                except Exception:
                    pass

    omission_losses = omitted_native_request_losses(req, "responses")
    for l in omission_losses:
        if l.field == "disable_parallel_tool_use" and "parallel_tool_calls" in out:
            continue
        losses.append(l)

    return out, losses


def encode_tool_change_group(group: Any, group_index: int) -> tuple[dict[str, Any] | None, list[Loss]]:
    from oxa.ir import ToolChangeGroup

    assert isinstance(group, ToolChangeGroup)
    losses: list[Loss] = []
    tools: list[Tool] = []
    for part_index, part in enumerate(group.parts):
        change = part.change
        if part.type == "tool_change" and change is not None and change.op == "add" and change.tool is not None and (
            change.tool.type != "native" or change.tool.source == "openai"
        ):
            base = f"tool_change_groups[{group_index}].parts[{part_index}].change"
            for annotation_index, annotation in enumerate(change.native):
                if annotation.source not in ("anthropic", "openai"):
                    losses.append(loss(f"{base}.native[{annotation_index}]", "source", LOSS_UNSUPPORTED_SEMANTIC, ""))
                if annotation.source == "anthropic" and annotation.kind == "cache_control":
                    losses.append(loss(f"{base}.native[{annotation_index}]", "cache_control", LOSS_UNMAPPED_FIELD,
                                       "anthropic-native cache breakpoint; the target face has no cache_control representation"))
            for annotation_index, annotation in enumerate(change.tool.native):
                if annotation.source not in ("anthropic", "openai"):
                    losses.append(loss(f"{base}.tool.native[{annotation_index}]", "source", LOSS_UNSUPPORTED_SEMANTIC, ""))
                if annotation.source == "anthropic" and annotation.kind == "cache_control":
                    losses.append(loss(f"{base}.tool.native[{annotation_index}]", "cache_control", LOSS_UNMAPPED_FIELD,
                                       "anthropic-native cache breakpoint; the target face has no cache_control representation"))
            for name in ("extra", "tool_extra", "definition_extra"):
                if getattr(change, name):
                    losses.append(loss(f"{base}.{name}", name, LOSS_UNMAPPED_FIELD,
                                       "source-native tool change extension cannot be represented on the target face"))
            tools.append(change.tool)
            continue
        losses.append(loss(
            f"tool_change_groups[{group_index}].parts[{part_index}]",
            "type" if part.type == "text" else "op",
            LOSS_UNSUPPORTED_SEMANTIC,
            "positional system text has no equivalent on the target face" if part.type == "text" else "positional tool availability change cannot be represented on the target face",
        ))
    if group.parts and not tools:
        return None, losses
    item: dict[str, Any] = {
        **(group.extra or {}),
        "type": "additional_tools",
        "role": "developer",
    }
    if group.id is not None:
        item["id"] = group.id
    item["tools"] = encode_responses_grouped_tools(tools, losses)
    return item, losses


def encode_custom_tool_format(fmt: Any) -> dict[str, Any]:
    if isinstance(fmt, CustomToolFormatText):
        return {"type": "text"}
    if isinstance(fmt, CustomToolFormatGrammar):
        if fmt.syntax not in ("lark", "regex"):
            raise ValueError("responses: custom grammar syntax must be lark or regex")
        return {"type": "grammar", "syntax": fmt.syntax, "definition": fmt.definition}
    raise ValueError(f"responses: unknown custom tool format {type(fmt)}")


def encode_text_format(rf: ResponseFormat) -> dict[str, Any]:
    if isinstance(rf, ResponseFormatText):
        return {"type": "text"}
    if isinstance(rf, ResponseFormatJsonObject):
        return {"type": "json_object"}
    if isinstance(rf, ResponseFormatJsonSchema):
        res: dict[str, Any] = {
            "type": "json_schema",
            "name": rf.name,
            "schema": rf.schema,
        }
        if rf.description is not None:
            res["description"] = rf.description
        if rf.strict is not None:
            res["strict"] = rf.strict
        return res
    raise ValueError(f"responses: unknown response format type: {type(rf)}")


def _utf16_offset(text: str, code_point_offset: int) -> int:
    index = 0
    units = 0
    for character in text:
        if index == code_point_offset:
            return units
        units += 2 if ord(character) > 0xFFFF else 1
        index += 1
    return units


def _web_citation_annotation(
    text: str, citation: WebCitation
) -> dict[str, Any]:
    validate_web_citation(citation)
    if citation.end_index > len(text):
        raise ValueError(
            f"responses: web citation range is out of bounds for block {citation.block_index}"
        )
    return {
        "type": "url_citation",
        "url": citation.url,
        "title": citation.title,
        "start_index": _utf16_offset(text, citation.start_index),
        "end_index": _utf16_offset(text, citation.end_index),
    }


def encode_response(
    resp: Response,
    table: Table | None = None,
) -> tuple[dict[str, Any], list[Loss]]:
    """Converts an IR response to a Responses wire response (IR → face)."""
    return _encode_response(resp, (), table)


def encode_response_with_citations(
    resp: Response,
    citations: Sequence[WebCitation],
    table: Table | None = None,
) -> tuple[dict[str, Any], list[Loss]]:
    """``encode_response`` plus the non-document WebCitation companion (spec/11 N-R-25)."""
    validate_web_citations(resp.content, citations)
    return _encode_response(resp, citations, table)


def _encode_response(
    resp: Response,
    citations: Sequence[WebCitation],
    table: Table | None,
) -> tuple[dict[str, Any], list[Loss]]:
    validate_usage(resp.usage)
    losses: list[Loss] = []
    citations_by_block: dict[int, list[WebCitation]] = {}
    for citation in citations:
        citations_by_block.setdefault(citation.block_index, []).append(citation)
    reasoning_items: list[dict[str, Any]] = []
    cur_reasoning: dict[str, Any] | None = None
    message_runs: list[tuple[str | None, list[dict[str, Any]]]] = []
    calls: list[dict[str, Any]] = []
    apc_index = 0
    apco_index = 0
    refusal_msg: str | None = None
    compaction_output: list[dict[str, Any]] = []

    def append_part(phase: str | None, part: dict[str, Any]) -> None:
        phase = phase or None
        if not message_runs or message_runs[-1][0] != phase:
            message_runs.append((phase, []))
        message_runs[-1][1].append(part)

    for index, block in enumerate(resp.content):
        validate_block_standard_fields(block, f"content[{index}]")
        if isinstance(block, RefusalBlock):
            if block.category:
                losses.append(
                    loss(
                        f"content[{index}].category",
                        "category",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Anthropic refusal category has no Responses equivalent",
                    )
                )
            append_part(block.phase, {"type": "refusal", "refusal": block.refusal})
            if not refusal_msg:
                refusal_msg = block.refusal
        elif isinstance(block, TextBlock):
            if block.signature:
                losses.append(
                    loss(
                        f"content[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses carries no signature on message content parts "
                        "or function_call items",
                    )
                )
            part_annotations: list[Any] = []
            if block.citations:
                has_anthropic = False
                for c in block.citations:
                    validate_citation(c.source, c.value)
                    if c.source == "openai":
                        part_annotations.append(json.loads(c.value))
                    elif c.source == "anthropic":
                        has_anthropic = True
                if has_anthropic:
                    losses.append(
                        loss(
                            f"content[{index}].citations",
                            "citations",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        )
                    )
            for citation in citations_by_block.get(index, ()):
                part_annotations.append(
                    _web_citation_annotation(block.text, citation)
                )
            text_part = {
                "type": PART_TYPE_OUTPUT_TEXT,
                "text": block.text,
                "annotations": part_annotations,
            }
            if block.logprobs:
                text_part["logprobs"] = json.loads(block.logprobs)
            append_part(block.phase, text_part)
        elif isinstance(block, RedactedThinkingBlock):
            losses.append(
                loss(
                    f"content[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                )
            )
        elif isinstance(block, ToolReferenceBlock):
            losses.append(
                loss(
                    f"content[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Responses item",
                )
            )
        elif isinstance(block, EncryptedContentBlock):
            if not block.data:
                raise ValueError(f"responses: content[{index}].data: encrypted_content data is required")
            if cur_reasoning is not None and "encrypted_content" in cur_reasoning:
                cur_reasoning = None
            if cur_reasoning is None:
                cur_reasoning = {"summary": []}
                reasoning_items.append(cur_reasoning)
            cur_reasoning["encrypted_content"] = block.data
            cur_reasoning = None
        elif isinstance(block, ThinkingBlock):
            if cur_reasoning is not None and "encrypted_content" in cur_reasoning:
                cur_reasoning = None
            if cur_reasoning is None:
                cur_reasoning = {"summary": []}
                reasoning_items.append(cur_reasoning)
            if block.kind == "reasoning_text":
                cur_reasoning.setdefault("content", []).append(
                    {"type": "reasoning_text", "text": block.thinking}
                )
            else:
                cur_reasoning["summary"].append(
                    {"type": PART_TYPE_OUTPUT_TEXT, "text": block.thinking, "annotations": []}
                )
            if block.signature:
                losses.append(
                    loss(
                        f"content[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses reasoning items carry no provider signature",
                    )
                )
        elif isinstance(block, ApplyPatchToolUseBlock):
            calls.append({
                "type": "apply_patch_call",
                "id": f"apc_{apc_index}",
                "status": block.status,
                "call_id": block.id,
                "operation": encode_apply_patch_operation(block.operation),
            })
            apc_index += 1
        elif isinstance(block, ApplyPatchToolResultBlock):
            item = {
                "type": "apply_patch_call_output",
                "id": f"apco_{apco_index}",
                "status": block.status,
                "call_id": block.tool_use_id,
            }
            if block.output is not None:
                item["output"] = block.output
            calls.append(item)
            apco_index += 1
        elif isinstance(block, (ServerToolUseBlock, WebSearchToolResultBlock)):
            from oxa.ir import WEB_SEARCH_HISTORY_LOSS_DETAIL
            losses.append(loss(f"content[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, WEB_SEARCH_HISTORY_LOSS_DETAIL))
        elif isinstance(block, CompactionItemBlock):
            if not block.encrypted_content:
                raise ValueError("responses: content encrypted_content is required")
            wire_item = {"type": "compaction", "encrypted_content": block.encrypted_content}
            if block.id:
                wire_item["id"] = block.id
            if block.created_by:
                wire_item["created_by"] = block.created_by
            compaction_output.append(wire_item)
        elif isinstance(block, WebSearchCallBlock):
            from oxa.ir.web_search import inspect_web_search, validate_web_search_extra
            inspect_web_search(block.id, block.status, block.action)
            validate_web_search_extra(block.extra)
            calls.append({
                **block.extra,
                "type": "web_search_call",
                "id": block.id,
                "status": block.status,
                "action": block.action,
            })
        elif isinstance(block, ToolUseBlock):
            if block.signature:
                losses.append(
                    loss(
                        f"content[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses carries no signature on message content parts "
                        "or function_call items",
                    )
                )
            dot_idx = block.name.find(".")
            call_dict = {"type": ITEM_TYPE_FUNCTION_CALL, "id": "fc_abc123", "status": STATUS_COMPLETED, "call_id": block.id, "arguments": block.input}
            if dot_idx > 0:
                call_dict["namespace"] = block.name[:dot_idx]
                call_dict["name"] = block.name[dot_idx + 1:]
            else:
                call_dict["name"] = block.name
            calls.append(call_dict)
        elif isinstance(block, CustomToolUseBlock):
            dot_idx = block.name.find(".")
            call_dict = {"type": ITEM_TYPE_CUSTOM_TOOL_CALL, "id": "ctc_abc123", "call_id": block.id, "input": block.input}
            if dot_idx > 0:
                call_dict["namespace"] = block.name[:dot_idx]
                call_dict["name"] = block.name[dot_idx + 1:]
            else:
                call_dict["name"] = block.name
            calls.append(call_dict)
        elif isinstance(block, CustomToolResultBlock):
            if isinstance(block.output, str):
                output = block.output
            else:
                output = []
                for c_idx, inner in enumerate(block.output):
                    if isinstance(inner, TextBlock):
                        output.append({"type": "input_text", "text": inner.text})
                        losses.extend(
                            phase_omissions(
                                f"content[{index}].output[{c_idx}].phase",
                                inner.phase,
                            )
                        )
                    elif isinstance(inner, ImageBlock):
                        part, img_loss = encode_image_block(inner.media_type, inner.data, inner.url, f"content[{index}].output[{c_idx}]")
                        if img_loss is not None: losses.append(img_loss)
                        elif part is not None: output.append(part)
                    else:
                        losses.append(loss(f"content[{index}].output[{c_idx}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "custom tool output content is not supported"))
            calls.append({"type": ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT, "call_id": block.tool_use_id, "output": output})
        else:
            losses.append(
                loss(
                    f"content[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Responses output item",
                )
            )

    output = list(calls)
    if not message_runs and not resp.content and not reasoning_items:
        message_runs.append((None, [{"type": PART_TYPE_OUTPUT_TEXT, "text": "", "annotations": []}]))
    message_items = []
    for index, (phase, parts) in enumerate(message_runs):
        item = {
            "type": ITEM_TYPE_MESSAGE,
            "id": f"msg_abc{123 + 333 * index:03d}",
            "status": STATUS_COMPLETED,
            "role": ROLE_ASSISTANT,
            "content": parts,
        }
        if phase:
            item["phase"] = phase
        message_items.append(item)
    output = message_items + output
    for n in range(len(reasoning_items) - 1, -1, -1):
        item = reasoning_items[n]
        item_dict = {
            "type": ITEM_TYPE_REASONING,
            "id": f"rs_abc{123 + n}",
        }
        if item["summary"]:
            item_dict["summary"] = item["summary"]
        if "content" in item:
            item_dict["content"] = item["content"]
        if "encrypted_content" in item:
            item_dict["encrypted_content"] = item["encrypted_content"]
        output.insert(0, item_dict)
    for item in reversed(compaction_output):
        output.insert(0, item)

    status = STATUS_COMPLETED
    incomplete_details = None
    error = None

    if resp.stop_reason in (STOP_END_TURN, STOP_TOOL_USE):
        status = STATUS_COMPLETED
    elif resp.stop_reason == STOP_MAX_TOKENS:
        status = STATUS_INCOMPLETE
        incomplete_details = {"reason": INCOMPLETE_REASON_MAX_OUTPUT_TOKENS}
    elif resp.stop_reason == STOP_STOP_SEQUENCE:
        losses.append(
            loss(
                "",
                "stop_sequence",
                LOSS_UNMAPPED_VALUE,
                "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
            )
        )
        status = STATUS_COMPLETED
    elif resp.stop_reason == STOP_REFUSAL:
        status = STATUS_FAILED
        error = {"code": ERROR_CODE_REFUSAL, "message": refusal_msg or ""}
    else:
        raise ValueError(f"responses: stop reason {resp.stop_reason!r} has no Responses equivalent")

    model = resp.model
    if table is not None:
        model = table.map(model)

    usage = encode_usage(resp.usage)

    out: dict[str, Any] = {
        "id": resp.id,
        "object": OBJECT_RESPONSE,
        "status": status,
        "model": model,
        "output": output,
        "usage": usage,
    }
    if incomplete_details is not None:
        out["incomplete_details"] = incomplete_details
    if error is not None:
        out["error"] = error
    if resp.resumption is not None:
        losses.append(
            loss(
                "stop_details.resumption",
                "resumption",
                LOSS_UNSUPPORTED_SEMANTIC,
                RESUMPTION_LOSS_DETAIL,
            )
        )

    return out, losses


def _system_block_breakpoint(block):
    from oxa.ir.native import openai_breakpoint
    return openai_breakpoint(getattr(block, "native", ()))


def _encode_system_instructions(blocks):
    has_developer = any(getattr(block, "role", "") == "developer" for block in blocks)
    has_breakpoint = any(
        _system_block_breakpoint(block) is not None for block in blocks
    )
    if has_breakpoint:
        # Breakpoints cannot survive the instructions string; render every
        # block as its own input item (spec/15 §3.7 shorthand protection).
        items = []
        for block in blocks:
            role = "developer" if getattr(block, "role", "") == "developer" else "system"
            pcb = _system_block_breakpoint(block)
            content = (
                [
                    {
                        "type": "input_text",
                        "text": block.text,
                        "prompt_cache_breakpoint": pcb,
                    }
                ]
                if pcb is not None
                else block.text
            )
            items.append({"role": role, "content": content})
        return None, items
    if not has_developer:
        return "".join(block.text for block in blocks), []
    index = 0
    instructions = None
    if getattr(blocks[0], "role", "") != "developer":
        text = []
        while index < len(blocks) and getattr(blocks[index], "role", "") != "developer":
            text.append(blocks[index].text)
            index += 1
        instructions = "".join(text)
    items = []
    while index < len(blocks):
        block = blocks[index]
        role = "developer" if getattr(block, "role", "") == "developer" else "system"
        items.append({"role": role, "content": block.text})
        index += 1
    return instructions, items


def encode_response_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """``encode_response`` with a native terminal companion (spec/11, spec/22).

    A category the face cannot represent returns ``(None, [loss])``. The
    default ``encode_response`` never consults a companion.
    """
    validate_terminal(terminal, resp.stop_reason)
    validate_usage(resp.usage)
    category = terminal.category
    if category in (TERMINAL_COMPLETED, TERMINAL_REFUSAL):
        return encode_response(resp, table)
    if category == TERMINAL_REQUIRES_ACTION:
        if not classify_tool_calls(resp.content).any:
            raise ValueError("responses: requires_action terminal has no tool call block")
        return encode_response(resp, table)
    if category == TERMINAL_INCOMPLETE:
        if terminal.native in (INCOMPLETE_REASON_MAX_OUTPUT_TOKENS, "content_filter"):
            out, losses = encode_response(replace(resp, stop_reason=STOP_END_TURN), table)
            out["status"] = STATUS_INCOMPLETE
            out["incomplete_details"] = {"reason": terminal.native}
            return out, losses
        return None, [terminal_not_encodable_loss(terminal)]
    if category == TERMINAL_FAILED:
        out, losses = encode_response(replace(resp, stop_reason=STOP_END_TURN), table)
        out["status"] = STATUS_FAILED
        if any(isinstance(b, RefusalBlock) for b in resp.content):
            out["error"] = {"code": "server_error", "message": ""}
        return out, losses
    return None, [terminal_not_encodable_loss(terminal)]
