"""Interactions request and response encoding."""

from __future__ import annotations

import json
from collections.abc import Sequence
from typing import Any

from oxa.ir import COMPACTION_ITEM_LOSS_DETAIL
from oxa.ir.loss import Loss
from oxa.ir import (
    LOSS_UNSUPPORTED_SEMANTIC,
    checked_request_gate,
    resolve_signature,
    SIGNATURE_ORIGIN_INTERACTIONS,
    SignatureBinding,
    SignatureGate,
    SignatureOrigin,
    request_signature_ref,
)
from oxa.ir.native import CodecError
from oxa.ir.standard_fields import (
    cache_write_usage_omissions,
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.ir.types import (
    AudioBlock,
    CompactionBlock,
    CompactionItemBlock,
    DocumentBlock,
    ImageBlock,
    Request,
    Response,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    ResponseFormatText,
    TextBlock,
    ThinkingBlock,
    ToolChangeGroup,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
    Terminal,
)
from oxa.ir.terminal import (
    classify_tool_calls,
    terminal_not_encodable_loss,
    validate_terminal,
)
from oxa.modelmap import Table

from oxa.ir.native import RESUMPTION_LOSS_DETAIL, audio_native_omission_losses
from oxa._raw_schema import _same_value
from oxa._wire import _reject_constant, dump_json
from oxa.google.interactions.decode import (
    AUDIO_UNSUPPORTED_DETAIL,
    InteractionsError,
    _RawObject,
    _is_audio_mime,
)


def _dump_wire(value: Any, *, verbatim: bool = False) -> str:
    try:
        return dump_json(value, verbatim=verbatim)
    except ValueError as exc:
        raise InteractionsError(str(exc)) from exc


def encode_request_json(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
    input_audio: bool = False,
) -> tuple[str, list[Loss]]:
    """A tool schema keeps the serialization released in v4.0.0 — compact
    text with its tokens; the strict entry writes arrived bytes (spec/24
    §13, N-SC-13)."""
    wire, losses = encode_request(
        req,
        table,
        signature_bindings=signature_bindings,
        expected_signature_origin=expected_signature_origin,
        input_audio=input_audio,
    )
    return _dump_wire(wire), losses


def encode_response_json(resp: Response, table: Table | None = None) -> tuple[str, list[Loss]]:
    wire, losses = encode_response(resp, table)
    return _dump_wire(wire), losses


def _build_signature_gate(
    req: Request,
    signature_bindings: Sequence[SignatureBinding] | None,
    expected_signature_origin: SignatureOrigin | None,
) -> SignatureGate | None:
    try:
        return checked_request_gate(
            req,
            SIGNATURE_ORIGIN_INTERACTIONS,
            "interactions",
            signature_bindings,
            expected_signature_origin,
        )
    except ValueError as error:
        raise InteractionsError(str(error)) from error


def encode_request_strict_schema(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
    input_audio: bool = False,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """encode_request with strict schema handling (spec/24 N-SC-2).

    Interactions needs no response format name.
    """
    from oxa.ir.schema_dialect import StrictOptions, plan_strict_request, SCHEMA_TARGET_JSON_SCHEMA

    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    _encode_request(req, table, gate, input_audio=input_audio)
    plan = plan_strict_request(req, SCHEMA_TARGET_JSON_SCHEMA, StrictOptions(
        response_format_name_required=False,
    ))
    if plan.request is None:
        return None, list(plan.losses)
    return _encode_request(plan.request, table, gate, input_audio=input_audio)


def encode_request_json_strict_schema(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
    input_audio: bool = False,
) -> tuple[str | None, list[Loss]]:
    """[`encode_request_strict_schema`] rendered to JSON text. Every verified
    schema source keeps its bytes on the document (N-SC-13)."""
    wire, losses = encode_request_strict_schema(
        req,
        table,
        signature_bindings=signature_bindings,
        expected_signature_origin=expected_signature_origin,
        input_audio=input_audio,
    )
    if wire is None:
        return None, losses
    return _dump_wire(wire, verbatim=True), losses


def encode_request(
    req: Request,
    table: Table | None = None,
    strict_schema: bool = False,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
    input_audio: bool = False,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """strict_schema selects the spec/24 entry point, which may refuse the
    request and return no document."""
    if strict_schema:
        return encode_request_strict_schema(
            req,
            table,
            signature_bindings=signature_bindings,
            expected_signature_origin=expected_signature_origin,
            input_audio=input_audio,
        )
    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    return _encode_request(req, table, gate, input_audio=input_audio)


def _encode_request(
    req: Request,
    table: Table | None,
    signature_gate: SignatureGate | None = None,
    input_audio: bool = False,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    from oxa.ir.tool_result_status import has_running_tool_results

    if has_running_tool_results(req):
        raise InteractionsError(
            'interactions: async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)'
        )
    from oxa.ir.codec import validate_tool_availability

    validate_tool_availability(req)
    losses: list[Loss] = []
    if req.metadata:
        losses.append(Loss("metadata", "metadata", "unmapped-field", "Interactions has no metadata field"))
    for index, _item in enumerate(req.compaction_items):
        losses.append(Loss(f"compaction_items[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL))
    out: dict[str, Any] = {"model": table.map(req.model) if table is not None else req.model}
    if req.system:
        parts = []
        for index, block in enumerate(req.system):
            if block.role == "developer":
                losses.append(Loss(f"system[{index}]", "role", "degraded", "Interactions has no developer system tier"))
            parts.append(block.text)
            _native_annotation_losses(block.native, f"system[{index}].native", losses)
        out["system_instruction"] = "\n\n".join(parts)
    steps = _request_steps(req.messages, losses, signature_gate=signature_gate, input_audio=input_audio, groups=req.tool_change_groups)
    if not steps:
        raise InteractionsError("interactions: request has no encodable input")
    if steps[0]["type"] != "user_input":
        raise InteractionsError("interactions: request must begin with a user message (INV-2)")
    out["input"] = steps
    if req.tools:
        tools = []
        for index, tool in enumerate(req.tools):
            if tool.type not in ("", "function"):
                losses.append(Loss(f"tools[{index}]", "type", "unsupported-semantic", "Interactions has no representation for this tool"))
                continue
            if not tool.name or not isinstance(tool.input_schema, dict):
                raise InteractionsError(f"interactions: tools[{index}] requires a name and an object input_schema")
            item = {"type": "function", "name": tool.name}
            if tool.description:
                item["description"] = tool.description
            if tool.strict is not None:
                losses.append(Loss(f"tools[{index}].strict", "strict", "unmapped-field", "Interactions has no strict field"))
            for k, annotation in enumerate(tool.native):
                if annotation.source != "google":
                    losses.append(Loss(f"tools[{index}].native[{k}]", annotation.kind, "unmapped-field", "Interactions has no native annotation representation"))
            item["parameters"] = tool.input_schema
            tools.append(item)
        if tools:
            out["tools"] = tools
    generation: dict[str, Any] = {}
    if req.params is not None:
        if req.params.temperature is not None:
            generation["temperature"] = req.params.temperature
        if req.params.top_p is not None:
            generation["top_p"] = req.params.top_p
        if req.params.max_tokens is not None:
            generation["max_output_tokens"] = req.params.max_tokens
        if req.params.stop_sequences:
            generation["stop_sequences"] = req.params.stop_sequences
        if req.params.response_format is not None:
            fmt = req.params.response_format
            if getattr(fmt, "name", ""):
                losses.append(Loss("params.response_format.name", "name", "unmapped-field", "Interactions response format has no name field"))
            if getattr(fmt, "description", None):
                losses.append(Loss("params.response_format.description", "description", "unmapped-field", "Interactions response format has no description field"))
            if getattr(fmt, "strict", None) is not None:
                losses.append(Loss("params.response_format.strict", "strict", "unmapped-field", "Interactions has no strict field"))
            out["response_format"] = _format(fmt)
    if req.tool_choice is not None:
        if req.tool_choice.mode in ("auto", "any", "none"):
            generation["tool_choice"] = req.tool_choice.mode
        else:
            losses.append(Loss("tool_choice", "tool_choice", "unmapped-field", "Interactions has no equivalent tool choice"))
        if req.tool_choice.disable_parallel is not None:
            losses.append(Loss("tool_choice", "disable_parallel", "unmapped-field", "Interactions has no parallel tool control"))
    if req.params is not None:
        for present, path, field, detail in (
            (bool(req.params.reasoning_effort), "params.reasoning_effort", "reasoning_effort", "Interactions has no reasoning_effort field"),
            (bool(req.params.verbosity), "params.verbosity", "verbosity", "Interactions has no verbosity field"),
            (req.params.logprobs is not None, "params.logprobs", "logprobs", "Interactions has no logprobs field"),
            (req.params.top_logprobs is not None, "params.top_logprobs", "top_logprobs", "Interactions has no top_logprobs field"),
        ):
            if present:
                losses.append(Loss(path, field, "unmapped-field", detail))
    if generation:
        out["generation_config"] = generation
    for index, annotation in enumerate(req.native):
        if annotation.source == "google" and annotation.kind == "previous_interaction_id":
            previous = json.loads(annotation.value)
            if not isinstance(previous, str) or not previous:
                raise InteractionsError("interactions: previous_interaction_id annotation is invalid")
            out["previous_interaction_id"] = previous
        elif (
            req.tool_choice is not None
            and req.tool_choice.disable_parallel is not None
            and annotation.source == "anthropic"
            and annotation.kind == "disable_parallel_tool_use"
        ):
            continue
        elif annotation.omission is not None:
            losses.append(Loss(f"native[{index}]", annotation.omission.field, annotation.omission.reason, annotation.omission.detail or ""))
        else:
            losses.append(Loss(f"native[{index}]", annotation.kind, "unsupported-semantic", f"Interactions has no destination for native annotation {annotation.kind}"))
    return out, losses


def _citation_loss(path: str) -> Loss:
    return Loss(path, "citations", "unsupported-semantic", "Interactions has no text citation representation")


def _usage_losses(usage: Usage) -> list[Loss]:
    """Usage details the Interactions wire envelope cannot carry."""
    losses: list[Loss] = []
    for present, path, field, detail in (
        (usage.output_tokens_details is not None and usage.output_tokens_details.reasoning_tokens is not None, "usage.reasoning_tokens", "reasoning_tokens", "Interactions reasoning token detail has no confirmed wire field"),
        (usage.cache_read_input_tokens is not None, "usage.cache_read_input_tokens", "cache_read_input_tokens", "Interactions has no cache read token field"),
        (usage.cache_creation_input_tokens is not None, "usage.cache_creation_input_tokens", "cache_creation_input_tokens", "Interactions has no cache creation token field"),
        (usage.input_tokens_details is not None and usage.input_tokens_details.cached_tokens is not None, "usage.cached_tokens", "cached_tokens", "Interactions has no cached token detail field"),
    ):
        if present:
            losses.append(Loss(path, field, "unmapped-field", detail))
    losses.extend(cache_write_usage_omissions(usage))
    return losses


def _encode_response_with_status(
    resp: Response, status_override: str | None, table: Table | None
) -> tuple[dict[str, Any], list[Loss]]:
    try:
        validate_usage(resp.usage)
    except CodecError as exc:
        raise InteractionsError(f"interactions: {exc}") from exc
    losses: list[Loss] = _usage_losses(resp.usage)
    steps = _response_steps(resp.content, losses)
    calls = sum(1 for step in steps if step.get("type") == "function_call")
    if resp.stop_reason == "tool_use" and calls == 0:
        raise InteractionsError("interactions: tool_use response has no retained function call")
    if resp.stop_reason == "end_turn" and calls > 0:
        raise InteractionsError("interactions: end_turn response contains a function call")
    if resp.resumption is not None:
        losses.append(
            Loss(
                "stop_details.resumption",
                "resumption",
                LOSS_UNSUPPORTED_SEMANTIC,
                RESUMPTION_LOSS_DETAIL,
            )
        )
    status = status_override if status_override is not None else _status(resp.stop_reason)
    return {"id": resp.id, "model": table.map(resp.model) if table else resp.model, "status": status, "steps": steps, "usage": {"total_input_tokens": resp.usage.input_tokens, "total_output_tokens": resp.usage.output_tokens}}, losses


def encode_response(resp: Response, table: Table | None = None) -> tuple[dict[str, Any], list[Loss]]:
    return _encode_response_with_status(resp, None, table)


def _request_thought(
    block: ThinkingBlock,
    path: str,
    losses: list[Loss],
    *,
    signature_gate: SignatureGate,
    message_index: int,
    block_index: int,
) -> dict[str, Any] | None:
    signature = block.signature if block.signature else None
    rejected = False
    if signature is not None:
        resolved, rejected = resolve_signature(
            signature_gate,
            request_signature_ref(message_index, block_index),
            block,
            path,
            losses,
        )
        signature = resolved if resolved else None
    if not block.thinking and signature is None:
        if rejected:
            return None
        raise InteractionsError("interactions: thought is empty")
    step: dict[str, Any] = {"type": "thought"}
    if block.thinking:
        step["summary"] = [{"type": "text", "text": block.thinking}]
    if signature:
        step["signature"] = signature
    return step


def _request_steps(
    messages: list[Any],
    losses: list[Loss],
    *,
    signature_gate: SignatureGate | None = None,
    input_audio: bool = False,
    groups: list[ToolChangeGroup] | None = None,
) -> list[dict[str, Any]]:
    steps: list[dict[str, Any]] = []
    group_steps = _tool_change_steps(messages, groups or [], losses)
    for i, message in enumerate(messages):
        if message.role == "user":
            pending = group_steps.get(i)
            if pending:
                steps.extend(pending)
            content: list[dict[str, Any]] = []
            for j, block in enumerate(message.content):
                validate_block_standard_fields(
                    block, f"messages[{i}].content[{j}]"
                )
                if isinstance(block, ToolResultBlock):
                    if content:
                        steps.append({"type": "user_input", "content": content})
                        content = []
                    if not block.content:
                        raise InteractionsError(f"interactions: messages[{i}].content[{j}] function result content must be text")
                    result_text = ""
                    kept = 0
                    for k, ann in enumerate(block.native):
                        if ann.source == "google" and ann.kind == "function_response":
                            continue
                        losses.append(Loss(f"messages[{i}].content[{j}].native[{k}]", ann.kind, "unmapped-field", "Interactions has no native annotation representation"))
                    for k, part in enumerate(block.content):
                        if isinstance(part, TextBlock):
                            _native_annotation_losses(part.native, f"messages[{i}].content[{j}].content[{k}].native", losses)
                            if part.citations:
                                losses.append(_citation_loss(f"messages[{i}].content[{j}].content[{k}]"))
                            losses.extend(
                                phase_omissions(
                                    f"messages[{i}].content[{j}].content[{k}].phase",
                                    part.phase,
                                )
                            )
                            result_text += part.text
                            kept += 1
                        elif isinstance(part, AudioBlock) and input_audio:
                            losses.append(Loss(f"messages[{i}].content[{j}].content[{k}]", "type", "unsupported-semantic", AUDIO_UNSUPPORTED_DETAIL))
                        else:
                            raise InteractionsError(f"interactions: messages[{i}].content[{j}] function result content must be text")
                    if not kept:
                        raise InteractionsError(f"interactions: messages[{i}].content[{j}] function result content must be text")
                    item = {"type": "function_result", "call_id": block.tool_use_id, "result": result_text}
                    if block.is_error:
                        item["is_error"] = True
                    steps.append(item)
                else:
                    encoded = _content(block, f"messages[{i}].content[{j}]", losses, input_audio=input_audio)
                    if encoded:
                        content.append(encoded)
            if content:
                steps.append({"type": "user_input", "content": content})
        else:
            for j, block in enumerate(message.content):
                validate_block_standard_fields(
                    block, f"messages[{i}].content[{j}]"
                )
                if isinstance(block, TextBlock):
                    _native_annotation_losses(block.native, f"messages[{i}].content[{j}].native", losses)
                    if block.signature:
                        losses.append(Loss(f"messages[{i}].content[{j}]", "signature", "unmapped-field", "Interactions model_output steps have no signature field"))
                    losses.extend(
                        phase_omissions(
                            f"messages[{i}].content[{j}].phase", block.phase
                        )
                    )
                    if block.citations:
                        losses.append(_citation_loss(f"messages[{i}].content[{j}]"))
                    steps.append({"type": "model_output", "content": [{"type": "text", "text": block.text}]})
                elif isinstance(block, ThinkingBlock):
                    losses.extend(
                        thinking_kind_omissions(
                            f"messages[{i}].content[{j}].kind", block.kind
                        )
                    )
                    if signature_gate is None:
                        _native_annotation_losses(block.native, f"messages[{i}].content[{j}].native", losses)
                        steps.append(_thought(block))
                    else:
                        step = _request_thought(
                            block,
                            f"messages[{i}].content[{j}]",
                            losses,
                            signature_gate=signature_gate,
                            message_index=i,
                            block_index=j,
                        )
                        if step is not None:
                            _native_annotation_losses(block.native, f"messages[{i}].content[{j}].native", losses)
                            steps.append(step)
                elif isinstance(block, ToolUseBlock):
                    if not block.id or not block.name:
                        raise InteractionsError(f"interactions: messages[{i}].content[{j}] tool_use requires id and name")
                    _native_annotation_losses(block.native, f"messages[{i}].content[{j}].native", losses)
                    if block.signature:
                        losses.append(Loss(f"messages[{i}].content[{j}]", "signature", "unmapped-field", "Interactions function_call steps have no signature field"))
                    steps.append({"type": "function_call", "id": block.id, "name": block.name, "arguments": _RawObject(block.input)})
                elif isinstance(block, AudioBlock):
                    losses.append(Loss(
                        f"messages[{i}].content[{j}]",
                        "type",
                        "unsupported-semantic",
                        AUDIO_UNSUPPORTED_DETAIL if input_audio else "Interactions has no representation for this block",
                    ))
                elif isinstance(block, CompactionBlock):
                    losses.append(Loss(f"messages[{i}].content[{j}]", "type", "unsupported-semantic", "Anthropic compaction block cannot be represented on the target face"))
                else:
                    losses.append(Loss(f"messages[{i}].content[{j}]", "type", "unsupported-semantic", "Interactions has no representation for this block"))
    pending = group_steps.get(len(messages))
    if pending:
        steps.extend(pending)
    return steps


def _tool_change_steps(
    messages: list[Any], groups: list[ToolChangeGroup], losses: list[Loss]
) -> dict[int, list[dict[str, Any]]]:
    by_index: dict[int, list[dict[str, Any]]] = {}
    for i, group in enumerate(groups):
        valid = (
            group.content_index == -1
            and group.message_index > 0
            and group.message_index <= len(messages)
            and (
                group.message_index == len(messages)
                or messages[group.message_index].role == "user"
            )
        )
        if not group.parts:
            losses.append(Loss(f"tool_change_groups[{i}]", "tools", LOSS_UNSUPPORTED_SEMANTIC, "empty positional tool group cannot be represented on the target face"))
            continue
        if not valid:
            for j, part in enumerate(group.parts):
                is_text = part.type == "text"
                losses.append(Loss(
                    f"tool_change_groups[{i}].parts[{j}]",
                    "type" if is_text else "op",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "positional system text has no equivalent on the target face" if is_text else "positional tool availability change cannot be represented on the target face",
                ))
            continue
        content: list[dict[str, Any]] = []
        removed_tools: list[dict[str, Any]] = []
        added_tools: list[dict[str, Any]] = []
        for j, part in enumerate(group.parts):
            part_path = f"tool_change_groups[{i}].parts[{j}]"
            if part.type == "text":
                _native_annotation_losses(part.native, f"{part_path}.native", losses)
                content.append({"type": "text", "text": part.text or ""})
                continue
            if part.type != "tool_change" or part.change is None:
                raise InteractionsError(f"interactions: {part_path} is invalid")
            change = part.change
            if change.op == "add":
                tool = change.tool
                if tool is not None and tool.type in ("", "function"):
                    if not tool.name or not isinstance(tool.input_schema, dict):
                        raise InteractionsError(f"interactions: {part_path}.change.tool requires a name and an object input_schema")
                    if tool.strict is not None:
                        losses.append(Loss(f"{part_path}.change.tool.strict", "strict", "unmapped-field", "Interactions has no strict field"))
                    _change_member_losses(change, part_path, losses)
                    item: dict[str, Any] = {"type": "function", "name": tool.name}
                    if tool.description:
                        item["description"] = tool.description
                    item["parameters"] = tool.input_schema
                    added_tools.append(item)
                else:
                    losses.append(Loss(part_path, "op", LOSS_UNSUPPORTED_SEMANTIC, "positional tool availability change cannot be represented on the target face"))
            elif change.op == "remove":
                ref = change.ref
                if ref is not None and ref.type == "tool_reference":
                    if not ref.name:
                        raise InteractionsError(f"interactions: {part_path}.change.ref requires a name")
                    _change_member_losses(change, part_path, losses)
                    removed_tools.append({"type": "function", "name": ref.name})
                else:
                    losses.append(Loss(part_path, "op", LOSS_UNSUPPORTED_SEMANTIC, "positional tool availability change cannot be represented on the target face"))
            else:
                raise InteractionsError(f"interactions: {part_path}.change op is invalid")
        if not content and not removed_tools and not added_tools:
            continue
        step: dict[str, Any] = dict(group.extra or {})
        step["type"] = "system_input"
        if content:
            step["content"] = content
        if removed_tools:
            step["removed_tools"] = removed_tools
        if added_tools:
            step["added_tools"] = added_tools
        if group.id:
            step["id"] = group.id
        by_index.setdefault(group.message_index, []).append(step)
    return by_index


def _native_annotation_losses(
    native: Any, base_path: str, losses: list[Loss]
) -> None:
    """Reports each annotation the Interactions face cannot carry (N-IX-23)."""
    for k, annotation in enumerate(native or ()):
        losses.append(Loss(f"{base_path}[{k}]", annotation.kind, "unmapped-field", "Interactions has no native annotation representation"))


def _change_member_losses(
    change: Any, part_path: str, losses: list[Loss]
) -> None:
    """Reports the native annotations and non-empty extension members a
    representable tool change carries (N-IX-23). An unrepresentable part is
    one unsupported-semantic unit and never reaches this helper."""
    if change.tool is not None:
        _native_annotation_losses(change.tool.native, f"{part_path}.change.tool.native", losses)
    if change.ref is not None and change.ref.extra:
        losses.append(Loss(f"{part_path}.change.ref.extra", "extra", "unmapped-field", "source-native tool change extension cannot be represented on the target face"))
    _native_annotation_losses(change.native, f"{part_path}.change.native", losses)
    for field, extra in (("extra", change.extra), ("tool_extra", change.tool_extra), ("definition_extra", change.definition_extra)):
        if extra:
            losses.append(Loss(f"{part_path}.change.{field}", field, "unmapped-field", "source-native tool change extension cannot be represented on the target face"))


def _response_steps(blocks: list[Any], losses: list[Loss]) -> list[dict[str, Any]]:
    steps: list[dict[str, Any]] = []
    content: list[dict[str, Any]] = []
    def flush() -> None:
        nonlocal content
        if content:
            steps.append({"type": "model_output", "content": content})
            content = []
    for index, block in enumerate(blocks):
        validate_block_standard_fields(block, f"content[{index}]")
        if isinstance(block, TextBlock):
            if block.signature:
                losses.append(Loss(f"content[{index}]", "signature", "unmapped-field", "Interactions model_output steps have no signature field"))
            losses.extend(
                phase_omissions(f"content[{index}].phase", block.phase)
            )
            if block.citations:
                losses.append(_citation_loss(f"content[{index}]"))
            if block.logprobs:
                losses.append(Loss(f"content[{index}]", "logprobs", "unmapped-field", "Interactions has no logprobs field"))
            content.append({"type": "text", "text": block.text})
        elif isinstance(block, ThinkingBlock):
            losses.extend(
                thinking_kind_omissions(f"content[{index}].kind", block.kind)
            )
            flush()
            steps.append(_thought(block))
        elif isinstance(block, ToolUseBlock):
            flush()
            if not block.id or not block.name:
                raise InteractionsError(f"interactions: content[{index}] tool_use requires id and name")
            if block.signature:
                losses.append(Loss(f"content[{index}]", "signature", "unmapped-field", "Interactions function_call steps have no signature field"))
            steps.append({"type": "function_call", "id": block.id, "name": block.name, "arguments": _RawObject(block.input)})
        elif isinstance(block, CompactionItemBlock):
            losses.append(Loss(f"content[{index}]", "type", "unsupported-semantic", COMPACTION_ITEM_LOSS_DETAIL))
        else:
            losses.append(Loss(f"content[{index}]", "type", "unsupported-semantic", "Interactions has no representation for this block"))
    flush()
    return steps


def _content(block: Any, path: str, losses: list[Loss], input_audio: bool = False) -> dict[str, Any] | None:
    if isinstance(block, TextBlock):
        _native_annotation_losses(block.native, f"{path}.native", losses)
        if block.signature:
            losses.append(Loss(path, "signature", "unmapped-field", "Interactions text content has no signature field"))
        losses.extend(phase_omissions(f"{path}.phase", block.phase))
        if block.citations:
            losses.append(_citation_loss(path))
        return {"type": "text", "text": block.text}
    if isinstance(block, ImageBlock):
        if block.url or not block.data or not block.media_type:
            losses.append(Loss(path, "type", "unsupported-semantic", "Interactions image has no supported representation"))
            return None
        _native_annotation_losses(block.native, f"{path}.native", losses)
        return {"type": "image", "mime_type": block.media_type, "data": block.data}
    if isinstance(block, DocumentBlock):
        if block.url or block.file_id or block.media_type != "application/pdf" or not block.data:
            losses.append(Loss(path, "type", "unsupported-semantic", "Interactions document has no supported representation"))
            return None
        _native_annotation_losses(block.native, f"{path}.native", losses)
        return {"type": "document", "mime_type": block.media_type, "data": block.data}
    if isinstance(block, AudioBlock):
        source = block.source
        if (
            input_audio
            and source.type == "inline"
            and isinstance(source.data, str)
            and source.data
            and _is_audio_mime(source.media_type)
        ):
            losses.extend(audio_native_omission_losses(block, path, "interactions"))
            return {"type": "audio", "mime_type": source.media_type, "data": source.data}
        losses.append(Loss(
            path,
            "type",
            "unsupported-semantic",
            AUDIO_UNSUPPORTED_DETAIL if input_audio else "Interactions has no representation for this block",
        ))
        return None
    if isinstance(block, CompactionBlock):
        losses.append(Loss(path, "type", "unsupported-semantic", "Anthropic compaction block cannot be represented on the target face"))
        return None
    losses.append(Loss(path, "type", "unsupported-semantic", "Interactions has no representation for this block"))
    return None


def _thought(block: ThinkingBlock) -> dict[str, Any]:
    if not block.thinking and not block.signature:
        raise InteractionsError("interactions: thought is empty")
    step: dict[str, Any] = {"type": "thought"}
    if block.thinking:
        step["summary"] = [{"type": "text", "text": block.thinking}]
    if block.signature:
        step["signature"] = block.signature
    return step


def _format(fmt: Any) -> dict[str, Any]:
    if isinstance(fmt, ResponseFormatJsonSchema):
        raw = fmt.schema_raw
        if raw is not None:
            # The source must be strict JSON (reject NaN/Infinity) and match the
            # schema value with type-sensitive equality (spec/01 §3.7.1, INV-7).
            try:
                parsed = json.loads(raw, parse_constant=_reject_constant)
            except (ValueError, TypeError) as exc:
                raise InteractionsError("interactions: response format schema source is not valid JSON") from exc
            if not _same_value(parsed, fmt.schema):
                raise InteractionsError("interactions: response format schema source no longer matches its value")
            return {"type": "text", "mime_type": "application/json", "schema": _RawObject(raw)}
        return {"type": "text", "mime_type": "application/json", "schema": fmt.schema}
    if isinstance(fmt, ResponseFormatJsonObject):
        return {"type": "text", "mime_type": "application/json"}
    if isinstance(fmt, ResponseFormatText):
        return {"type": "text", "mime_type": "text/plain"}
    raise InteractionsError("interactions: response format is not supported")


def _status(stop: str) -> str:
    if stop == "end_turn":
        return "completed"
    if stop == "tool_use":
        return "requires_action"
    raise InteractionsError(f"interactions: stop reason {stop} cannot be encoded")


def encode_response_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[dict[str, Any] | None, list[Loss]]:
    """``encode_response`` with a native terminal companion (spec/22).

    A category the face cannot represent returns ``(None, [loss])``.
    """
    validate_terminal(terminal, resp.stop_reason)
    try:
        validate_usage(resp.usage)
    except ValueError as exc:
        raise InteractionsError(str(exc)) from exc
    category = terminal.category
    if category == "completed":
        return encode_response(resp, table)
    if category == "requires_action":
        presence = classify_tool_calls(resp.content)
        if not presence.any:
            raise InteractionsError(
                "interactions: requires_action terminal has no function call"
            )
        if not presence.function:
            return None, [terminal_not_encodable_loss(terminal)]
        return encode_response(resp, table)
    if category in ("failed", "cancelled", "incomplete"):
        return _encode_response_with_status(resp, category, table)
    if category == "budget_exceeded":
        return _encode_response_with_status(resp, "incomplete", table)
    return None, [terminal_not_encodable_loss(terminal)]


def encode_response_json_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[str | None, list[Loss]]:
    """``encode_response_json`` with a native terminal companion (spec/22)."""
    wire, losses = encode_response_with_terminal(resp, terminal, table)
    if wire is None:
        return None, losses
    return _dump_wire(wire), losses
