"""Chat Completions IR → face conversions (spec/10 §4)."""

from __future__ import annotations

import json
from collections.abc import Sequence
from typing import Any

from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    ApplyPatchToolResultBlock,
    Block,
    CustomToolFormatGrammar,
    CustomToolResultBlock,
    Loss,
    Request,
    Response,
    ResponseFormat,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    ResponseFormatText,
    SignatureBinding,
    SignatureGate,
    SignatureOrigin,
    TextBlock,
    ToolResultBlock,
    Terminal,
    WebCitation,
    classify_tool_calls,
    terminal_not_encodable_loss,
    validate_terminal,
    validate_web_citations,
    derived_usage_total,
)
from oxa.ir.native import omitted_native_request_losses, openai_breakpoint, RESUMPTION_LOSS_DETAIL
from oxa.ir.standard_fields import validate_block_standard_fields, validate_usage
from oxa.ir import (
    ROLE_ASSISTANT as IR_ROLE_ASSISTANT,
)
from oxa.ir import (
    ROLE_USER as IR_ROLE_USER,
)
from oxa.modelmap import Table
from oxa.ir import checked_request_gate
from oxa.openai.chatcompletions.constants import (
    FINISH_REASON_CONTENT_FILTER,
    FINISH_REASON_LENGTH,
    FINISH_REASON_STOP,
    FINISH_REASON_TOOL_CALLS,
    OBJECT_CHAT_COMPLETION,
    ROLE_ASSISTANT,
    ROLE_DEVELOPER,
    ROLE_SYSTEM,
    ROLE_USER,
    TOOL_TYPE_FUNCTION,
)
from oxa.openai.chatcompletions.usage_details import encode_prompt_tokens_details
from oxa.openai.chatcompletions.normalize import (
    encode_assistant_message,
    encode_custom_tool_result,
    encode_tool_choice,
    encode_tool_result,
    encode_user_content,
    loss,
)


def _build_signature_gate(
    req: Request,
    signature_bindings: Sequence[SignatureBinding] | None,
    expected_signature_origin: SignatureOrigin | None,
) -> SignatureGate | None:
    return checked_request_gate(
        req,
        SIGNATURE_ORIGIN_GENERATE_CONTENT,
        "chatcompletions",
        signature_bindings,
        expected_signature_origin,
    )


def _encode_request_strict_schema_with_plan(
    req: Request,
    table: Table | None,
    gemini_compat_output: bool,
    schema_fallback_name: str,
    host_schema_validation: bool,
    signature_bindings: Sequence[SignatureBinding] | None,
    expected_signature_origin: SignatureOrigin | None,
):
    from oxa.ir.schema_dialect import (
        SCHEMA_HOST_OPENAI_STRICT,
        SCHEMA_TARGET_JSON_SCHEMA,
        StrictOptions,
        plan_strict_request,
    )

    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    _encode_request(req, table, gemini_compat_output, gate)
    plan = plan_strict_request(req, SCHEMA_TARGET_JSON_SCHEMA, StrictOptions(
        response_format_name_required=True,
        schema_fallback_name=schema_fallback_name,
        anonymous_name_loss_detail="Chat Completions requires a non-empty schema name",
        host_schema=SCHEMA_HOST_OPENAI_STRICT if host_schema_validation else "",
    ))
    if plan.request is None:
        return None, list(plan.losses), plan
    wire, losses = _encode_request(plan.request, table, gemini_compat_output, gate)
    return wire, losses, plan


def encode_request_strict_schema(
    req: Request,
    table: Table | None = None,
    gemini_compat_output: bool = False,
    schema_fallback_name: str = "",
    host_schema_validation: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """encode_request with strict schema handling (spec/24 N-SC-2).

    A refusal returns no request and only its refusal losses.
    """
    wire, losses, _ = _encode_request_strict_schema_with_plan(
        req,
        table,
        gemini_compat_output,
        schema_fallback_name,
        host_schema_validation,
        signature_bindings,
        expected_signature_origin,
    )
    return wire, losses


def encode_request_json_strict_schema(
    req: Request,
    table: Table | None = None,
    gemini_compat_output: bool = False,
    schema_fallback_name: str = "",
    host_schema_validation: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[str | None, list[Loss]]:
    """[`encode_request_strict_schema`] rendered to JSON text. Every verified
    schema source keeps its bytes on the document (N-SC-13), so a
    non-canonical number token such as `-0` survives the strict encode."""
    from oxa._raw_schema import serialize_json_with_schema
    from oxa._wire import dump_json

    wire, losses, plan = _encode_request_strict_schema_with_plan(
        req,
        table,
        gemini_compat_output,
        schema_fallback_name,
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
        return (
            serialize_json_with_schema(
                wire,
                ("response_format", "json_schema", "schema"),
                fmt.schema,
                fmt.schema_raw,
                verbatim=True,
            ),
            losses,
        )
    return dump_json(wire, verbatim=True), losses


def encode_request(
    req: Request,
    table: Table | None = None,
    gemini_compat_output: bool = False,
    strict_schema: bool = False,
    schema_fallback_name: str = "",
    host_schema_validation: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """Converts an IR request to a Chat Completions wire request (IR → face).

    strict_schema selects the spec/24 entry point, which may refuse the
    request and return no document.
    """
    if strict_schema:
        return encode_request_strict_schema(
            req,
            table,
            gemini_compat_output,
            schema_fallback_name,
            host_schema_validation,
            signature_bindings=signature_bindings,
            expected_signature_origin=expected_signature_origin,
        )
    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    return _encode_request(req, table, gemini_compat_output, gate)


def _encode_request(
    req: Request,
    table: Table | None,
    gemini_compat_output: bool,
    signature_gate: SignatureGate | None = None,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    from oxa.ir.tool_result_status import has_running_tool_results

    if has_running_tool_results(req):
        raise ValueError(
            'chatcompletions: async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)'
        )
    from oxa.ir.codec import validate_tool_availability
    validate_tool_availability(req)
    losses: list[Loss] = []
    from oxa.ir import COMPACTION_ITEM_LOSS_DETAIL

    for index in range(len(req.compaction_items)):
        losses.append(loss(f"compaction_items[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL))

    model = req.model
    if table is not None:
        model = table.map(model)

    out: dict[str, Any] = {
        "model": model,
        "messages": [],
    }
    if req.metadata:
        out["metadata"] = dict(req.metadata)

    tools_wire: list[dict[str, Any]] = []
    if req.tools:
        for index, tool in enumerate(req.tools):
            if tool.type == "native":
                losses.append(
                    loss(
                        f"tools[{index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f'native tool "{tool.name}" from "{tool.source}" cannot be represented by the target protocol',
                    )
                )
                continue
            if tool.type == "custom":
                c_dict: dict[str, Any] = {"name": tool.name}
                if tool.description is not None:
                    c_dict["description"] = tool.description
                if tool.format is not None:
                    if isinstance(tool.format, CustomToolFormatGrammar):
                        c_dict["format"] = {
                            "type": "grammar",
                            "syntax": tool.format.syntax,
                            "definition": tool.format.definition,
                        }
                    else:
                        c_dict["format"] = {"type": "text"}
                tools_wire.append({"type": "custom", "custom": c_dict})
                continue
            if tool.type == "apply_patch":
                losses.append(loss(f"tools[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools have no Chat Completions mapping"))
                continue
            func: dict[str, Any] = {"name": tool.name}
            if tool.description:
                func["description"] = tool.description
            if tool.input_schema is not None:
                func["parameters"] = tool.input_schema
            if tool.strict is not None:
                func["strict"] = tool.strict
            tools_wire.append({"type": TOOL_TYPE_FUNCTION, "function": func})
        if tools_wire:
            out["tools"] = tools_wire

    native_named_choice_dropped = (
        req.tool_choice is not None
        and req.tool_choice.mode == "tool"
        and (
            req.tool_choice.tool_type == "native"
            or any(t.type == "native" and t.name == req.tool_choice.name for t in (req.tools or ()))
        )
        and not any(
            (t.get("function", {}).get("name") == req.tool_choice.name or t.get("custom", {}).get("name") == req.tool_choice.name)
            for t in tools_wire
        )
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

    for group_index, group in enumerate(req.tool_change_groups):
        if not group.parts:
            losses.append(loss(f"tool_change_groups[{group_index}]", "tools", LOSS_UNSUPPORTED_SEMANTIC, "empty positional tool group cannot be represented on the target face"))
        for part_index, part in enumerate(group.parts):
            is_text = part.type == "text"
            losses.append(loss(
                f"tool_change_groups[{group_index}].parts[{part_index}]",
                "type" if is_text else "op",
                LOSS_UNSUPPORTED_SEMANTIC,
                "positional system text has no equivalent on the target face" if is_text else "positional tool availability change cannot be represented on the target face",
            ))

    if req.system:
        has_dev = any(getattr(block, "role", "") == "developer" for block in req.system)
        has_pcb = any(openai_breakpoint(getattr(block, "native", ())) is not None for block in req.system)
        if has_dev or has_pcb:
            for block in req.system:
                role = ROLE_DEVELOPER if getattr(block, "role", "") == "developer" else ROLE_SYSTEM
                pcb = openai_breakpoint(getattr(block, "native", ()))
                if pcb is not None:
                    out["messages"].append({
                        "role": role,
                        "content": [{
                            "type": "text",
                            "text": block.text,
                            "prompt_cache_breakpoint": pcb,
                        }],
                    })
                else:
                    out["messages"].append({"role": role, "content": block.text})
        else:
            text = "".join(block.text for block in req.system)
            out["messages"].append({"role": ROLE_SYSTEM, "content": text})

    for index, message in enumerate(req.messages):
        if message.role == IR_ROLE_ASSISTANT:
            simple_assistant = False
            if len(message.content) == 1 and isinstance(message.content[0], TextBlock):
                block = message.content[0]
                if not block.signature and not block.phase and not block.citations:
                    validate_block_standard_fields(
                        block, f"messages[{index}].content[0]"
                    )
                    out["messages"].append(
                        {"role": ROLE_ASSISTANT, "content": block.text}
                    )
                    simple_assistant = True
            if simple_assistant:
                continue
            msg, msg_losses = encode_assistant_message(
                message.content,
                f"messages[{index}].content",
                gemini_compat_output=gemini_compat_output,
                signature_gate=signature_gate,
                message_index=index,
            )
            out["messages"].append(msg)
            losses.extend(msg_losses)
        elif message.role == IR_ROLE_USER:
            if (
                len(message.content) == 1
                and isinstance(message.content[0], TextBlock)
                and not message.content[0].signature
                and not message.content[0].phase
                and not message.content[0].citations
                and not message.content[0].native
            ):
                block = message.content[0]
                validate_block_standard_fields(
                    block, f"messages[{index}].content[0]"
                )
                out["messages"].append({"role": ROLE_USER, "content": block.text})
                continue
            normal: list[Block] = []
            normal_positions: list[int] = []
            results: list[tuple[int, Block]] = []
            first_normal: int | None = None
            last_result: int | None = None

            for pos, block in enumerate(message.content):
                validate_block_standard_fields(
                    block, f"messages[{index}].content[{pos}]"
                )
                if isinstance(block, (ToolResultBlock, CustomToolResultBlock, ApplyPatchToolResultBlock)):
                    if isinstance(block, (ToolResultBlock, CustomToolResultBlock)):
                        results.append((pos, block))
                    else:
                        losses.append(loss(f"messages[{index}].content[{pos}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool results have no Chat Completions mapping"))
                    last_result = pos
                else:
                    if first_normal is None:
                        first_normal = pos
                    normal.append(block)
                    normal_positions.append(pos)

            if first_normal is not None and last_result is not None and first_normal < last_result:
                losses.append(
                    loss(
                        f"messages[{index}]",
                        "ordering",
                        LOSS_DEGRADED,
                        "N-CC-9: tool messages are hoisted ahead of the trailing user content; source order is not preserved",
                    )
                )

            for pos, res in results:
                if isinstance(res, CustomToolResultBlock):
                    tool_msg, tool_losses = encode_custom_tool_result(res, f"messages[{index}].content[{pos}]")
                else:
                    tool_msg, tool_losses = encode_tool_result(res, f"messages[{index}].content[{pos}]")
                out["messages"].append(tool_msg)
                losses.extend(tool_losses)

            if normal or not results:
                content, content_losses = encode_user_content(normal, normal_positions, f"messages[{index}].content")
                out["messages"].append({"role": ROLE_USER, "content": content})
                losses.extend(content_losses)
        else:
            raise ValueError(f"chatcompletions: messages[{index}]: unknown role {message.role!r}")

    if req.params:
        if req.params.temperature is not None:
            out["temperature"] = req.params.temperature
        if req.params.top_p is not None:
            out["top_p"] = req.params.top_p
        if req.params.max_tokens is not None:
            out["max_tokens"] = req.params.max_tokens
        if req.params.stop_sequences:
            out["stop"] = req.params.stop_sequences
        if req.params.reasoning_effort is not None:
            out["reasoning_effort"] = req.params.reasoning_effort
        if req.params.verbosity is not None:
            out["verbosity"] = req.params.verbosity
        if req.params.logprobs is not None:
            out["logprobs"] = req.params.logprobs
        elif req.params.top_logprobs is not None:
            out["logprobs"] = True
        if req.params.top_logprobs is not None:
            out["top_logprobs"] = req.params.top_logprobs
        if req.params.response_format is not None:
            rf = req.params.response_format
            if isinstance(rf, ResponseFormatJsonSchema) and not rf.name:
                losses.append(loss("params.response_format", "name", LOSS_UNSUPPORTED_SEMANTIC, "Chat Completions requires a non-empty schema name"))
            else:
                out["response_format"] = encode_response_format(rf)

    if req.native:
        has_max_completion_tokens = any(
            n.source == "openai" and n.kind == "max_completion_tokens"
            for n in req.native
        )
        if has_max_completion_tokens and "max_tokens" in out:
            out["max_completion_tokens"] = out.pop("max_tokens")
        for n in req.native:
            if n.source == "openai":
                if n.kind == "store":
                    try:
                        val = json.loads(n.value)
                        if isinstance(val, bool) or val is None:
                            out["store"] = val
                    except Exception:
                        pass
                elif n.kind == "stream":
                    try:
                        val = json.loads(n.value)
                        if isinstance(val, bool) or val is None:
                            out["stream"] = val
                    except Exception:
                        pass
                elif n.kind == "stream_options":
                    try:
                        val = json.loads(n.value)
                        if isinstance(val, dict) or val is None:
                            out["stream_options"] = val
                    except Exception:
                        pass
                elif n.kind == "prompt_cache_key":
                    try:
                        val = json.loads(n.value)
                        if isinstance(val, str):
                            out["prompt_cache_key"] = val
                    except Exception:
                        pass
                elif n.kind == "prompt_cache_options":
                    try:
                        val = json.loads(n.value)
                        out["prompt_cache_options"] = val
                    except Exception:
                        pass

    omission_losses = omitted_native_request_losses(req, "chatcompletions")
    for l in omission_losses:
        if l.field == "disable_parallel_tool_use" and "parallel_tool_calls" in out:
            continue
        losses.append(l)

    return out, losses


def encode_response_format(rf: ResponseFormat) -> dict[str, Any]:
    if isinstance(rf, ResponseFormatText):
        return {"type": "text"}
    if isinstance(rf, ResponseFormatJsonObject):
        return {"type": "json_object"}
    if isinstance(rf, ResponseFormatJsonSchema):
        js: dict[str, Any] = {
            "name": rf.name,
            "schema": rf.schema,
        }
        if rf.description is not None:
            js["description"] = rf.description
        if rf.strict is not None:
            js["strict"] = rf.strict
        return {
            "type": "json_schema",
            "json_schema": js,
        }
    raise ValueError(f"chatcompletions: unknown response format type: {type(rf)}")


def encode_response(
    resp: Response,
    table: Table | None = None,
    gemini_compat_output: bool = False,
) -> tuple[dict[str, Any], list[Loss]]:
    """Converts an IR response to a Chat Completions wire response (IR → face)."""
    return _encode_response(resp, (), table, gemini_compat_output)


def encode_response_with_citations(
    resp: Response,
    citations: Sequence[WebCitation],
    table: Table | None = None,
    gemini_compat_output: bool = False,
) -> tuple[dict[str, Any], list[Loss]]:
    """``encode_response`` plus the non-document WebCitation companion (spec/10 N-CC-19)."""
    validate_web_citations(resp.content, citations)
    return _encode_response(resp, citations, table, gemini_compat_output)


def _web_citation_annotations(
    blocks: Sequence[Block], citations: Sequence[WebCitation]
) -> list[dict[str, Any]]:
    starts = [0] * len(citations)
    ends = [0] * len(citations)
    groups: dict[int, list[tuple[int, bool, int]]] = {}
    for annotation, citation in enumerate(citations):
        groups.setdefault(citation.block_index, []).extend(
            (
                (annotation, False, citation.start_index),
                (annotation, True, citation.end_index),
            )
        )
    for requests in groups.values():
        requests.sort(key=lambda request: request[2])
    base = 0
    for block_index, block in enumerate(blocks):
        if not isinstance(block, TextBlock):
            continue
        requests = groups.get(block_index, ())
        next_request = 0
        scalar = 0
        local_units = 0

        def resolve() -> None:
            nonlocal next_request
            while (
                next_request < len(requests)
                and requests[next_request][2] == scalar
            ):
                annotation, is_end, _ = requests[next_request]
                if is_end:
                    ends[annotation] = base + local_units
                else:
                    starts[annotation] = base + local_units
                next_request += 1

        for character in block.text:
            resolve()
            local_units += 2 if ord(character) > 0xFFFF else 1
            scalar += 1
        resolve()
        base += local_units
    return [
        {
            "type": "url_citation",
            "url_citation": {
                "start_index": starts[annotation],
                "end_index": ends[annotation],
                "title": citation.title,
                "url": citation.url,
            },
        }
        for annotation, citation in enumerate(citations)
    ]


def _encode_response(
    resp: Response,
    citations: Sequence[WebCitation],
    table: Table | None,
    gemini_compat_output: bool,
) -> tuple[dict[str, Any], list[Loss]]:
    finish_reason, finish_loss = encode_finish_reason(resp.stop_reason)
    losses: list[Loss] = []
    if finish_loss is not None:
        losses.append(finish_loss)

    msg, msg_losses = encode_assistant_message(resp.content, "content", gemini_compat_output=gemini_compat_output)
    losses.extend(msg_losses)
    if citations:
        msg["annotations"] = _web_citation_annotations(resp.content, citations)
    if resp.stop_reason == STOP_TOOL_USE and not msg.get("tool_calls"):
        finish_reason, finish_loss = encode_finish_reason(STOP_END_TURN)
        losses.append(loss("stop_reason", "stop_reason", LOSS_DEGRADED, "tool_use was degraded because the target cannot retain custom tool calls"))
    model = resp.model
    if table is not None:
        model = table.map(model)

    validate_usage(resp.usage)
    usage: dict[str, Any] = {
        "prompt_tokens": resp.usage.input_tokens,
        "completion_tokens": resp.usage.output_tokens,
        "total_tokens": derived_usage_total(resp.usage.input_tokens, resp.usage.output_tokens),
    }
    prompt_details, detail_losses = encode_prompt_tokens_details(resp.usage)
    if prompt_details is not None:
        usage["prompt_tokens_details"] = prompt_details
    losses.extend(detail_losses)
    if resp.usage.output_tokens_details is not None:
        usage["completion_tokens_details"] = {
            "reasoning_tokens": resp.usage.output_tokens_details.reasoning_tokens
        }
    if resp.resumption is not None:
        losses.append(
            loss(
                "stop_details.resumption",
                "resumption",
                LOSS_UNSUPPORTED_SEMANTIC,
                RESUMPTION_LOSS_DETAIL,
            )
        )

    return (
        {
            "id": resp.id,
            "object": OBJECT_CHAT_COMPLETION,
            "created": 0,
            "model": model,
            "choices": [
                {
                    "index": 0,
                    "message": msg,
                    "finish_reason": finish_reason,
                }
            ],
            "usage": usage,
        },
        losses,
    )


def encode_finish_reason(stop: str) -> tuple[str, Loss | None]:
    if stop == STOP_END_TURN:
        return FINISH_REASON_STOP, None
    if stop == STOP_MAX_TOKENS:
        return FINISH_REASON_LENGTH, None
    if stop == STOP_REFUSAL:
        return FINISH_REASON_CONTENT_FILTER, None
    if stop == STOP_TOOL_USE:
        return FINISH_REASON_TOOL_CALLS, None
    if stop == STOP_STOP_SEQUENCE:
        return (
            FINISH_REASON_STOP,
            loss(
                "",
                "stop_sequence",
                LOSS_UNMAPPED_VALUE,
                'Chat Completions finish_reason "stop" does not identify the matched stop sequence',
            ),
        )
    raise ValueError(f"chatcompletions: stop reason {stop!r} has no Chat Completions equivalent")


def encode_response_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """``encode_response`` with a native terminal companion (spec/10, spec/22).

    Chat Completions represents only ``completed``, ``requires_action``, and
    ``refusal``; other categories are refused with one loss.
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
                "chatcompletions: requires_action terminal has no tool call block"
            )
        if not presence.function_like:
            return None, [terminal_not_encodable_loss(terminal)]
        return encode_response(resp, table)
    return None, [terminal_not_encodable_loss(terminal)]
