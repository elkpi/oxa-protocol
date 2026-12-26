"""OpenAI Responses face → IR conversions (spec/11 §4)."""

from __future__ import annotations

from dataclasses import replace
from typing import Any, cast
from oxa.ir.types import ToolChange, ToolChangeGroup, ToolChangePart

from oxa._metadata import string_metadata
from oxa._verbosity import decode_verbosity
from oxa._wire import RawDocument, audit_decode, bind_raw_object, compact_json, raw_field
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_STOP_SEQUENCE,
    STOP_TOOL_USE,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    Block,
    CustomToolResultBlock,
    CustomToolUseBlock,
    CustomToolFormatGrammar,
    CustomToolFormatText,
    ImageBlock,
    Loss,
    Params,
    ReasoningEffort,
    CompactionItem,
    CompactionItemBlock,
    RefusalBlock,
    Request,
    Response,
    ResponseFormat,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    ResponseFormatText,
    TextBlock,
    TextCitation,
    ThinkingBlock,
    EncryptedContentBlock,
    Tool,
    ToolChoice,
    TOOL_CHOICE_AUTO,
    ToolUseBlock,
    Terminal,
    TERMINAL_COMPLETED,
    TERMINAL_REQUIRES_ACTION,
    TERMINAL_INCOMPLETE,
    TERMINAL_FAILED,
    TERMINAL_REFUSAL,
)
from oxa.ir import (
    ROLE_USER as IR_ROLE_USER,
)
from oxa.ir import (
    Message as IrMessage,
)
from oxa.ir.native import (
    NativeAnnotation,
    NativeOmission,
    NATIVE_SOURCE_OPENAI,
    NATIVE_KIND_CONTAINER,
    NATIVE_KIND_DEFER_LOADING,
    DEFER_LOADING_LOSS_DETAIL,
    NATIVE_KIND_PROMPT_CACHE_KEY,
    RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL,
    PROMPT_CACHE_KEY_LOSS_DETAIL,
    NATIVE_KIND_PROMPT_CACHE_OPTIONS,
    NATIVE_KIND_CONTEXT_MANAGEMENT,
    PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
)
import json
from oxa.modelmap import Table
from oxa.openai.responses.constants import (
    INCOMPLETE_REASON_MAX_OUTPUT_TOKENS,
    ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_FUNCTION_CALL_OUTPUT,
    ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT,
    ITEM_TYPE_MESSAGE,
    ITEM_TYPE_REASONING,
    PART_TYPE_OUTPUT_TEXT,
    ROLE_ASSISTANT,
    ROLE_DEVELOPER,
    ROLE_SYSTEM,
    ROLE_USER,
    STATUS_COMPLETED,
    STATUS_FAILED,
    STATUS_INCOMPLETE,
    TOOL_TYPE_FUNCTION,
    TOOL_TYPE_CUSTOM,
)
from oxa.openai.responses.standard_fields import (
    apply_message_phase,
    decode_message_phase,
    decode_reasoning_content,
    decode_usage,
)
from oxa.openai.responses.normalize import (
    _validate_prompt_cache_options_fields,
    content_system,
    decode_apply_patch_call_status,
    decode_apply_patch_operation,
    decode_apply_patch_result_status,
    decode_assistant_run,
    decode_content,
    decode_image_url,
    decode_output_run,
    decode_tool_choice,
    empty_additional_tools_loss,
    is_additional_tools,
    is_empty_additional_tools,
    loss,
    precheck_apply_patch_pairs,
)


@audit_decode("responses", "request")
def decode_request(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Request, list[Loss]]:
    """Converts a Responses wire request to the IR (face → IR)."""
    document = raw_text if isinstance(raw_text, RawDocument) else (RawDocument(raw_text) if raw_text else None)
    losses: list[Loss] = []

    text_config = wire.get("text")

    model = str(wire.get("model", ""))
    if table is not None:
        model = table.map(model)

    req = Request(
        model=model,
        messages=[],
        system=[],
    )

    if wire.get("instructions") is not None:
        req.system.append(TextBlock(text=wire["instructions"]))

    seen_names: set[str] = set()
    tools: list[Tool] = []
    for index, tool in enumerate(wire.get("tools", [])):
        tools.extend(
            decode_responses_tool_item(
                tool,
                [],
                f"tools[{index}]",
                seen_names,
                losses,
                document,
                source_path=("tools", index),
            )
        )

    tool_choice, tc_losses = decode_tool_choice(wire.get("tool_choice"))
    losses.extend(tc_losses)
    if "parallel_tool_calls" in wire:
        ptc = wire["parallel_tool_calls"]
        if not isinstance(ptc, bool):
            raise TypeError("responses: parallel_tool_calls must be a boolean")
        dp = not ptc
        if tool_choice is None:
            tool_choice = ToolChoice(mode=TOOL_CHOICE_AUTO, disable_parallel=dp)
        else:
            tool_choice = replace(tool_choice, disable_parallel=dp)

    native: list[NativeAnnotation] = []
    if "prompt_cache_key" in wire:
        pck = wire["prompt_cache_key"]
        if not isinstance(pck, str):
            raise TypeError("responses: prompt_cache_key must be a string")
        native.append(
            NativeAnnotation(
                source=NATIVE_SOURCE_OPENAI,
                kind=NATIVE_KIND_PROMPT_CACHE_KEY,
                value=json.dumps(pck),
                omission=NativeOmission(
                    field="prompt_cache_key",
                    reason=LOSS_UNMAPPED_FIELD,
                    detail=PROMPT_CACHE_KEY_LOSS_DETAIL,
                ),
            )
        )
    if "prompt_cache_options" in wire:
        pco = wire["prompt_cache_options"]
        if pco is not None and not isinstance(pco, dict):
            raise TypeError("responses: prompt_cache_options must be an object or null")
        if pco is not None:
            _validate_prompt_cache_options_fields(pco, "responses: prompt_cache_options")
        native.append(
            NativeAnnotation(
                source=NATIVE_SOURCE_OPENAI,
                kind=NATIVE_KIND_PROMPT_CACHE_OPTIONS,
                value=json.dumps(pco, separators=(",", ":")),
                omission=NativeOmission(
                    field="prompt_cache_options",
                    reason=LOSS_UNMAPPED_FIELD,
                    detail=PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
                ),
            )
        )

    if "context_management" in wire:
        cm = wire["context_management"]
        if not isinstance(cm, list):
            raise TypeError("responses: context_management must be an array")
        kept: list[dict[str, Any]] = []
        for index, entry in enumerate(cm):
            path = f"context_management[{index}]"
            if not isinstance(entry, dict):
                raise TypeError(f"responses: {path} must be an object")
            kind = entry.get("type")
            if not isinstance(kind, str) or not kind:
                raise TypeError(f"responses: {path}.type is required")
            if kind != "compaction":
                losses.append(loss(f"{path}.type", "type", LOSS_UNMAPPED_VALUE, f"unknown context_management type {kind!r}"))
                continue
            canonical: dict[str, Any] = {"type": "compaction"}
            if "compact_threshold" in entry:
                threshold = entry["compact_threshold"]
                if not isinstance(threshold, int) or isinstance(threshold, bool):
                    raise TypeError(f"responses: {path}.compact_threshold must be an integer")
                if threshold < 1000:
                    raise TypeError(f"responses: {path}.compact_threshold must be at least 1000")
                canonical["compact_threshold"] = threshold
            kept.append(canonical)
        if kept:
            native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_OPENAI,
                    kind=NATIVE_KIND_CONTEXT_MANAGEMENT,
                    value=json.dumps(kept, separators=(",", ":"), sort_keys=True),
                    omission=NativeOmission(
                        field="context_management",
                        reason=LOSS_UNMAPPED_FIELD,
                        detail=RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL,
                    ),
                )
            )

    raw_input = wire.get("input")
    markers: list[dict[str, Any]] = []

    def convert_markers() -> None:
        pending = [marker for marker in markers if marker["message_index"] is None]
        if not pending:
            return
        for marker in pending:
            marker["message_index"] = marker["expected_message_index"]
            parts: list[ToolChangePart] = []
            item = marker["item"]
            item_tools = item.get("tools")
            if not isinstance(item_tools, list):
                raise ValueError(f"responses: input[{marker['index']}]: additional_tools requires tools array")
            if item.get("role") != "developer":
                raise ValueError(f"responses: input[{marker['index']}].role must be developer")
            group_names: set[str] = set()
            for t_idx, t_entry in enumerate(item_tools):
                decoded = decode_responses_tool_item(
                    t_entry,
                    [],
                    f"input[{marker['index']}].tools[{t_idx}]",
                    group_names,
                    losses,
                    document,
                    source_path=("input", marker["index"], "tools", t_idx),
                )
                parts.extend(ToolChangePart(type="tool_change", change=ToolChange(op="add", tool=t)) for t in decoded)
            req.tool_change_groups.append(ToolChangeGroup(message_index=marker["message_index"], content_index=marker["content_index"], parts=parts, id=item.get("id"), extra={k: v for k, v in item.items() if k not in {"type", "role", "tools", "id"}} or None))

    if isinstance(raw_input, str):
        req.messages.append(IrMessage(role=IR_ROLE_USER, content=[TextBlock(text=raw_input)]))
    elif isinstance(raw_input, list):
        decoded_calls, decoded_results, dropped, pair_losses = precheck_apply_patch_pairs(raw_input)
        losses.extend(pair_losses)

        index = 0
        while index < len(raw_input):
            item = raw_input[index]
            kind = item.get("type", "")
            if kind in ("", ITEM_TYPE_MESSAGE):
                role = item.get("role", "")
                if role in (ROLE_SYSTEM, ROLE_DEVELOPER):
                    item_path = f"input[{index}]"
                    phase, phase_losses = decode_message_phase(item.get("phase"), item_path)
                    losses.extend(phase_losses)
                    if phase:
                        losses.append(Loss(f"{item_path}.phase", "phase", "unmapped-field", "Responses message phase has no system block carrier"))
                    path = f"input[{index}].content"
                    content, c_losses = decode_content(item.get("content"), path, is_user=False)
                    sys_blocks, s_losses = content_system(content, path)
                    if role == ROLE_DEVELOPER:
                        sys_blocks = [replace(block, role="developer") for block in sys_blocks]
                    req.system.extend(sys_blocks)
                    losses.extend(c_losses)
                    losses.extend(s_losses)
                    index += 1
                elif role == ROLE_USER:
                    path = f"input[{index}].content"
                    content, c_losses = decode_content(item.get("content"), path, is_user=True)
                    losses.extend(c_losses)
                    if not content:
                        content = [TextBlock(text="")]
                    phase, phase_losses = decode_message_phase(item.get("phase"), f"input[{index}]")
                    losses.extend(phase_losses)
                    losses.extend(apply_message_phase(content, phase, f"input[{index}]"))
                    req.messages.append(IrMessage(role=IR_ROLE_USER, content=content))
                    index += 1
                elif role == ROLE_ASSISTANT:
                    msg, next_idx, run_losses = decode_assistant_run(raw_input, index, decoded_calls, dropped, markers)
                    if msg is not None:
                        req.messages.append(msg)
                    for marker in markers:
                        if marker["message_index"] is None and marker["content_index"] >= 0 and marker["index"] >= index and marker["index"] < next_idx:
                            marker["expected_message_index"] = len(req.messages) - 1
                    losses.extend(run_losses)
                    index = next_idx
                else:
                    raise ValueError(f"responses: input[{index}]: unknown role {role!r}")
            elif kind == "compaction":
                cipher, ident, created = _compaction_fields(item, f"input[{index}]")
                req.compaction_items.append(CompactionItem(encrypted_content=cipher, after_message=len(req.messages) - 1, id=ident, created_by=created))
                index += 1
            elif kind in (ITEM_TYPE_FUNCTION_CALL, ITEM_TYPE_CUSTOM_TOOL_CALL, "apply_patch_call", ITEM_TYPE_REASONING, "web_search_call"):
                msg, next_idx, run_losses = decode_assistant_run(raw_input, index, decoded_calls, dropped, markers)
                if msg is not None:
                    req.messages.append(msg)
                for marker in markers:
                    if marker["message_index"] is None and marker["content_index"] >= 0 and marker["index"] >= index and marker["index"] < next_idx:
                        marker["expected_message_index"] = len(req.messages) - 1
                losses.extend(run_losses)
                index = next_idx
            elif kind in (ITEM_TYPE_FUNCTION_CALL_OUTPUT, ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT, "apply_patch_call_output"):
                msg, next_idx, run_losses = decode_output_run(raw_input, index, decoded_results, dropped, markers)
                if msg is not None:
                    req.messages.append(msg)
                for marker in markers:
                    if marker["message_index"] is None and marker["content_index"] >= 0 and marker["index"] >= index and marker["index"] < next_idx:
                        marker["expected_message_index"] = len(req.messages) - 1
                losses.extend(run_losses)
                index = next_idx
            elif is_additional_tools(item):
                markers.append({"item": item, "index": index, "message_index": None, "content_index": -1, "expected_message_index": len(req.messages)})
                index += 1
            else:
                losses.append(
                    loss(
                        f"input[{index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"Responses input item type {kind!r} has no IR equivalent",
                    )
                )
                index += 1

    convert_markers()
    if not req.messages:
        if not req.system:
            raise ValueError("responses: request carries no conversation input")
        req.messages.append(IrMessage(role=IR_ROLE_USER, content=[TextBlock(text="")]))
        losses.append(
            loss(
                "input",
                "input",
                LOSS_DEGRADED,
                "An empty user message was added because the IR requires "
                "at least one conversation message.",
            )
        )

    reasoning_effort: ReasoningEffort | None = None
    reasoning = wire.get("reasoning")
    raw_effort: str | None = None
    if isinstance(reasoning, str):
        raw_effort = reasoning
    elif isinstance(reasoning, dict):
        if "summary" in reasoning:
            losses.append(
                loss(
                    "reasoning.summary",
                    "summary",
                    LOSS_UNMAPPED_FIELD,
                    "Responses reasoning summary preference has no IR equivalent",
                )
            )
        for key in reasoning.keys() - {"effort", "summary"}:
            losses.append(
                loss(
                    f"reasoning.{key}",
                    key,
                    LOSS_UNMAPPED_FIELD,
                    f"Responses reasoning property {key!r} has no IR equivalent",
                )
            )
        effort_value = reasoning.get("effort")
        if effort_value is not None and not isinstance(effort_value, str):
            raise ValueError("responses: reasoning.effort must be a string")
        raw_effort = effort_value
    elif reasoning is not None:
        raise ValueError("responses: reasoning must be an object or string")

    if raw_effort is not None:
        if raw_effort in ("minimal", "low", "medium", "high", "xhigh", "max"):
            reasoning_effort = cast(ReasoningEffort, raw_effort)
        else:
            losses.append(
                loss(
                    "reasoning.effort",
                    "effort",
                    LOSS_UNMAPPED_VALUE,
                    f"unknown reasoning effort value {raw_effort!r}",
                )
            )

    verbosity = decode_verbosity(text_config.get("verbosity") if isinstance(text_config, dict) else None, "text.verbosity", losses)
    max_tokens = wire.get("max_output_tokens")
    top_logprobs = wire.get("top_logprobs")
    if top_logprobs is not None:
        if isinstance(top_logprobs, bool) or not isinstance(top_logprobs, int):
            raise ValueError("responses: top_logprobs must be an integer")
        if top_logprobs < 0:
            raise ValueError("responses: top_logprobs must be a non-negative integer")
    format_raw = text_config.get("format") if isinstance(text_config, dict) else None
    response_format = decode_text_format(format_raw, losses)
    if isinstance(response_format, ResponseFormatJsonSchema):
        response_format = replace(response_format, schema_raw=raw_field(raw_text, "text.format.schema"))
    params: Params | None = None
    if (
        wire.get("temperature") is not None
        or wire.get("top_p") is not None
        or max_tokens is not None
        or top_logprobs is not None
        or reasoning_effort is not None
        or verbosity is not None
        or response_format is not None
    ):
        params = Params(
            temperature=wire.get("temperature"),
            top_p=wire.get("top_p"),
            max_tokens=max_tokens,
            top_logprobs=top_logprobs,
            reasoning_effort=reasoning_effort,
            verbosity=verbosity,
            response_format=response_format,
        )

    return (
        Request(
            model=model,
            messages=req.messages,
            system=req.system,
            tools=tools if tools else None,
            tool_choice=tool_choice,
            params=params,
            metadata=string_metadata(wire.get("metadata"), "responses"),
            native=tuple(native) if native else (),
            tool_change_groups=req.tool_change_groups,
            compaction_items=req.compaction_items,
        ),
        losses,
    )


def decode_custom_tool_format(value: Any, path: str, losses: list[Loss]) -> CustomToolFormat | None:
    if not isinstance(value, dict):
        raise ValueError(f"responses: {path} must be an object")
    kind = value.get("type")
    if kind == "text":
        return CustomToolFormatText()
    if kind == "grammar":
        syntax, definition = value.get("syntax"), value.get("definition")
        if not isinstance(definition, str):
            raise ValueError(f"responses: {path}.definition must be a string")
        if syntax not in ("lark", "regex"):
            losses.append(loss(f"{path}.syntax", "syntax", LOSS_UNSUPPORTED_SEMANTIC, f"unsupported custom grammar syntax {syntax!r}"))
            return None
        return CustomToolFormatGrammar(syntax=syntax, definition=definition)
    losses.append(loss(f"{path}.type", "type", LOSS_UNSUPPORTED_SEMANTIC, f"unsupported custom tool format {kind!r}"))
    return None


def decode_text_format(value: Any, losses: list[Loss]) -> ResponseFormat | None:
    if value is None:
        return None
    if not isinstance(value, dict):
        raise ValueError("responses: text.format must be an object")
    kind = value.get("type")
    if kind == "text":
        return ResponseFormatText()
    if kind == "json_object":
        return ResponseFormatJsonObject()
    if kind == "json_schema":
        name = value.get("name")
        if not name or not isinstance(name, str):
            raise ValueError("responses: text.format of type json_schema requires string name")
        schema = value.get("schema")
        if not isinstance(schema, dict):
            raise ValueError("responses: text.format of type json_schema requires schema object")
        desc = value.get("description")
        if desc is not None and not isinstance(desc, str):
            raise ValueError("responses: text.format.description must be a string")
        strict = value.get("strict")
        if strict is not None and not isinstance(strict, bool):
            raise ValueError("responses: text.format.strict must be a boolean")
        return ResponseFormatJsonSchema(
            name=name,
            schema=schema,
            description=desc,
            strict=strict,
        )
    losses.append(
        loss(
            "text.format.type",
            "type",
            LOSS_UNMAPPED_VALUE,
            f"unknown text.format type {kind!r}",
        )
    )
    return None


def _compaction_fields(item: dict[str, Any], path: str) -> tuple[str, str, str]:
    cipher = item.get("encrypted_content")
    if not isinstance(cipher, str) or not cipher:
        raise ValueError(f"responses: {path}.encrypted_content is required")
    ident = item.get("id", "")
    created = item.get("created_by", "")
    if not isinstance(ident, str) or not isinstance(created, str):
        raise ValueError(f"responses: {path} id and created_by must be strings")
    return cipher, ident, created


@audit_decode("responses", "response")
def decode_response(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Response, list[Loss]]:
    """Converts a Responses wire response to the IR (face → IR)."""
    losses: list[Loss] = []
    thinkings: list[Block] = []
    text: list[Block] = []
    calls: list[Block] = []
    compactions: list[Block] = []
    has_tool_use = False

    for item_index, item in enumerate(wire.get("output", [])):
        kind = item.get("type", "")
        if kind == ITEM_TYPE_MESSAGE:
            phase, phase_losses = decode_message_phase(item.get("phase"), f"output[{item_index}]")
            losses.extend(phase_losses)
            first_text = len(text)
            for content_index, part in enumerate(item.get("content", [])):
                p_kind = part.get("type", "")
                if p_kind == "refusal":
                    ref = part.get("refusal")
                    if ref is None or not isinstance(ref, str):
                        raise TypeError(f"output[{item_index}].content[{content_index}].refusal must be a string")
                    text.append(RefusalBlock(refusal=ref))
                    continue
                if p_kind != PART_TYPE_OUTPUT_TEXT:
                    losses.append(
                        loss(
                            f"output[{item_index}].content[{content_index}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            f"Responses output content type {p_kind!r} has no IR equivalent",
                        )
                    )
                    continue
                citations = None
                if "annotations" in part and part["annotations"] is not None:
                    raw_anns = part["annotations"]
                    if not isinstance(raw_anns, list):
                        raise TypeError(f"output[{item_index}].content[{content_index}].annotations must be an array")
                    cite_list = []
                    for k, ann in enumerate(raw_anns):
                        if not isinstance(ann, dict):
                            raise TypeError(f"output[{item_index}].content[{content_index}].annotations[{k}] must be an object")
                        ann_type = ann.get("type")
                        if not isinstance(ann_type, str) or not ann_type:
                            raise TypeError(f"output[{item_index}].content[{content_index}].annotations[{k}].type must be a non-empty string")
                        compact = json.dumps(ann, sort_keys=True, separators=(',', ':'))
                        cite_list.append(TextCitation(source="openai", value=compact))
                    if cite_list:
                        citations = tuple(cite_list)
                logprobs = part.get("logprobs")
                text.append(
                    TextBlock(
                        text=part.get("text", ""),
                        citations=citations,
                        logprobs=(
                            None
                            if logprobs is None
                            else json.dumps(
                                logprobs,
                                separators=(",", ":"),
                                ensure_ascii=False,
                                sort_keys=True,
                            )
                        ),
                    )
                )
            message_blocks = text[first_text:]
            losses.extend(apply_message_phase(message_blocks, phase, f"output[{item_index}]"))
            text[first_text:] = message_blocks
        elif kind == ITEM_TYPE_REASONING:
            summary = item.get("summary", [])
            enc = item.get("encrypted_content")
            if enc is not None and not isinstance(enc, str):
                raise ValueError(f"responses: output[{item_index}].encrypted_content must be a string")
            reasoning_content = item.get("content")
            content_blocks, content_losses = decode_reasoning_content(reasoning_content, f"output[{item_index}].content")
            if not summary and not content_blocks and not content_losses and not enc:
                losses.append(
                    loss(
                        f"output[{item_index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses reasoning output item with empty summary carries no convertible content",
                    )
                )
            else:
                for part_index, part in enumerate(summary):
                    if part.get("type") in (PART_TYPE_OUTPUT_TEXT, "summary_text"):
                        if part.get("annotations"):
                            losses.append(
                                loss(
                                    f"output[{item_index}].summary[{part_index}].annotations",
                                    "annotations",
                                    LOSS_UNMAPPED_FIELD,
                                    "Responses reasoning summary annotations have no IR equivalent",
                                )
                            )
                        thinkings.append(ThinkingBlock(thinking=part.get("text", "")))
                    else:
                        part_type = part.get("type", "")
                        losses.append(
                            loss(
                                f"output[{item_index}].summary[{part_index}]",
                                "type",
                                LOSS_UNSUPPORTED_SEMANTIC,
                                f"Responses reasoning summary type {part_type!r} has no IR equivalent",
                            )
                        )
            thinkings.extend(content_blocks)
            losses.extend(content_losses)
            if isinstance(enc, str) and enc:
                thinkings.append(EncryptedContentBlock(data=enc))
        elif kind == "apply_patch_call":
            item_id = item.get("id")
            if not isinstance(item_id, str) or not item_id:
                raise ValueError(f"responses: output[{item_index}].id is required")
            call_id = item.get("call_id")
            if not isinstance(call_id, str) or not call_id:
                raise ValueError(f"responses: output[{item_index}].call_id is required")
            c_status, cs_loss = decode_apply_patch_call_status(item.get("status"), f"output[{item_index}]")
            if cs_loss is not None:
                losses.append(cs_loss)
                continue
            op, op_loss = decode_apply_patch_operation(item.get("operation"), f"output[{item_index}]")
            if op_loss is not None:
                losses.append(op_loss)
                continue
            calls.append(ApplyPatchToolUseBlock(id=call_id, status=c_status, operation=op))
            has_tool_use = True
        elif kind == "apply_patch_call_output":
            item_id = item.get("id")
            if not isinstance(item_id, str) or not item_id:
                raise ValueError(f"responses: output[{item_index}].id is required")
            call_id = item.get("call_id")
            if not isinstance(call_id, str) or not call_id:
                raise ValueError(f"responses: output[{item_index}].call_id is required")
            r_status, rs_loss = decode_apply_patch_result_status(item.get("status"), f"output[{item_index}]")
            if rs_loss is not None:
                losses.append(rs_loss)
                continue
            out = item.get("output")
            if out is not None and not isinstance(out, str):
                raise ValueError(f"responses: output[{item_index}].output must be a string")
            calls.append(ApplyPatchToolResultBlock(tool_use_id=call_id, status=r_status, output=out))
        elif kind == ITEM_TYPE_FUNCTION_CALL:
            raw_name = item.get("name", "")
            ns = item.get("namespace", "")
            final_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
            calls.append(ToolUseBlock(id=item.get("call_id", ""), name=final_name, input=item.get("arguments", "")))
            has_tool_use = True
        elif kind == ITEM_TYPE_CUSTOM_TOOL_CALL:
            if "input" not in item:
                raise ValueError(f"responses: output[{item_index}].input is missing")
            raw_name = item.get("name", "")
            ns = item.get("namespace", "")
            final_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
            calls.append(CustomToolUseBlock(id=item.get("call_id", ""), name=final_name, input=item["input"]))
            has_tool_use = True
        elif kind == ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT:
            output = item.get("output")
            if isinstance(output, str):
                calls.append(CustomToolResultBlock(tool_use_id=item.get("call_id", ""), output=output))
            elif isinstance(output, list):
                mapped: list[TextBlock | ImageBlock] = []
                for part_index, part in enumerate(output):
                    path = f"output[{item_index}].output[{part_index}]"
                    if not isinstance(part, dict):
                        raise ValueError(f"responses: {path} must be an object")
                    if part.get("type") == "input_text":
                        mapped.append(TextBlock(text=part.get("text", "")))
                    elif part.get("type") == "input_image":
                        image, img_loss = decode_image_url(part.get("image_url", ""), f"{path}.image_url")
                        if img_loss is None and isinstance(image, ImageBlock):
                            mapped.append(image)
                        elif img_loss is not None:
                            losses.append(img_loss)
                    else:
                        losses.append(loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "custom tool output content is not supported"))
                calls.append(CustomToolResultBlock(tool_use_id=item.get("call_id", ""), output=mapped))
            else:
                raise ValueError(f"responses: output[{item_index}].output must be a string or array")
        elif kind == "compaction":
            cipher, ident, created = _compaction_fields(item, f"output[{item_index}]")
            compactions.append(CompactionItemBlock(encrypted_content=cipher, id=ident, created_by=created))
        elif kind == "web_search_call":
            from oxa.openai.responses.web_search import decode_web_search_item

            block, call_losses = decode_web_search_item(item, f"output[{item_index}]")
            losses.extend(call_losses)
            calls.append(block)
        else:
            losses.append(
                loss(
                    f"output[{item_index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    f"Responses output item type {kind!r} has no IR equivalent",
                )
            )

    stop_reason, status_losses = decode_status(wire, has_tool_use)
    losses.extend(status_losses)
    content = compactions + thinkings + text + calls
    has_refusal = any(isinstance(b, RefusalBlock) for b in content)
    if has_refusal and stop_reason == STOP_END_TURN:
        stop_reason = STOP_REFUSAL
    if not has_refusal and stop_reason == STOP_REFUSAL:
        err = wire.get("error")
        if isinstance(err, dict) and err.get("code") == "refusal":
            msg = err.get("message")
            if isinstance(msg, str) and msg:
                content.append(RefusalBlock(refusal=msg))

    model = str(wire.get("model", ""))
    if table is not None:
        model = table.map(model)

    usage = decode_usage(wire.get("usage"))

    return (
        Response(
            id=str(wire.get("id", "")),
            model=model,
            content=content,
            stop_reason=stop_reason,
            usage=usage,
        ),
        losses,
    )


def _usage_count(details: dict[str, Any], name: str, path: str) -> int | None:
    """A token count inside a usage detail object.

    Missing is absent; any present value, null included, must be an integer
    (spec/11 §4).
    """
    if name not in details:
        raise TypeError(f"responses: {path} must be a non-negative integer")
    value = details[name]
    if type(value) is not int or value < 0 or value > 2**63 - 1:
        raise TypeError(f"responses: {path} must be a non-negative integer")
    return value


def _usage_total(usage_raw: dict[str, Any], name: str) -> int:
    """A required usage total: absent is zero, present must be a non-negative
    integer within int64 (spec/01 §4.2)."""
    value = usage_raw.get(name, 0)
    if type(value) is not int or value < 0 or value > 2**63 - 1:
        raise TypeError(f"responses: usage.{name} must be a non-negative integer")
    return value


def _derived_total(input_tokens: int, output_tokens: int) -> int:
    """Recomputes usage.total_tokens; a value outside int64 is structural
    (spec/11 §5)."""
    if (
        type(input_tokens) is not int
        or type(output_tokens) is not int
        or input_tokens < 0
        or output_tokens < 0
    ):
        raise TypeError("responses: usage tokens must be non-negative integers")
    total = input_tokens + output_tokens
    if total > 2**63 - 1:
        raise TypeError("responses: derived total_tokens exceeds int64")
    return total


def _usage_details(
    usage_raw: dict[str, Any], primary_name: str, legacy_name: str
) -> dict[str, Any] | None:
    """One usage detail under the protocol's spelling or the earlier one.

    A null member is absent; two non-null spellings are ambiguous; a non-object
    value is a structural error (spec/11 §4).
    """
    primary = usage_raw.get(primary_name)
    legacy = usage_raw.get(legacy_name)
    if primary is not None and legacy is not None:
        raise ValueError(f"responses: usage has both {primary_name} and {legacy_name}")
    value = primary if primary is not None else legacy
    if value is not None and not isinstance(value, dict):
        raise TypeError(f"responses: usage.{primary_name} must be an object")
    return value


def decode_status(
    wire: dict[str, Any], has_tool_use: bool, prefix: str = ""
) -> tuple[str, list[Loss]]:
    error = wire.get("error")
    if error is not None and not isinstance(error, dict):
        raise ValueError("responses: error must be an object")
    if error is not None:
        code = error.get("code")
        message = error.get("message", "")
        if code is not None and not isinstance(code, str):
            raise ValueError("responses: error.code must be a string")
        if message is not None and not isinstance(message, str):
            raise ValueError("responses: error.message must be a string")
        if code == "refusal":
            return STOP_REFUSAL, []
        return (
            STOP_OTHER,
            [
                loss(
                    f"{prefix}error",
                    "error",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    f"failed Responses response carries error {code!r}: {message}",
                )
            ],
        )

    status_value = wire.get("status")
    if status_value is not None and not isinstance(status_value, str):
        raise ValueError("responses: status must be a string")
    status = status_value or ""
    if status == STATUS_COMPLETED:
        return (STOP_TOOL_USE if has_tool_use else STOP_END_TURN), []
    if status == STATUS_INCOMPLETE:
        details = wire.get("incomplete_details")
        if details is not None and not isinstance(details, dict):
            raise ValueError("responses: incomplete_details must be an object")
        reason_value = details.get("reason") if isinstance(details, dict) else None
        if reason_value is not None and not isinstance(reason_value, str):
            raise ValueError(
                "responses: incomplete_details.reason must be a string"
            )
        reason = reason_value or ""
        if reason == INCOMPLETE_REASON_MAX_OUTPUT_TOKENS:
            return STOP_MAX_TOKENS, []
        return STOP_OTHER, [
            loss(
                f"{prefix}incomplete_details.reason",
                "reason",
                LOSS_UNMAPPED_VALUE,
                f"Responses incomplete_details reason {reason!r} has no IR equivalent",
            )
        ]
    if status == STATUS_FAILED:
        return STOP_OTHER, [
            loss(
                f"{prefix}error",
                "error",
                LOSS_UNSUPPORTED_SEMANTIC,
                "failed Responses response carries no error object",
            )
        ]
    return STOP_OTHER, [
        loss(
            f"{prefix}status",
            "status",
            LOSS_UNMAPPED_VALUE,
            f"Responses status {status!r} has no IR equivalent",
        )
    ]


def is_known_openai_native_type(kind: str) -> bool:
    if kind in (
        "web_search",
        "file_search",
        "code_interpreter",
        "computer",
        "computer_use_preview",
        "mcp",
        "tool_search",
        "image_generation",
        "local_shell",
        "shell",
        "programmatic_tool_calling",
    ):
        return True
    if kind.startswith("web_search_") or kind.startswith("file_search_") or kind.startswith("computer_"):
        return True
    return False


def decode_responses_tool_item(
    tool: dict[str, Any],
    path_stack: list[dict[str, Any]],
    path: str,
    seen_names: set[str],
    losses: list[Loss],
    document: RawDocument | None = None,
    *,
    prefix: str | None = None,
    container_value: str | None = None,
    source_path: tuple[str | int, ...] | None = None,
) -> list[Tool]:
    kind = tool.get("type", "")

    if kind in ("namespace", "toolbox"):
        name = tool.get("name")
        if not isinstance(name, str) or not name or name.startswith(".") or name.endswith(".") or ".." in name:
            raise ValueError(f"responses: {path}: invalid {kind} name {name!r}")
        child_tools = tool.get("tools")
        if not isinstance(child_tools, list) or not child_tools:
            raise ValueError(f"responses: {path}: {kind} requires non-empty tools array")
        desc = tool.get("description")
        entry: dict[str, Any] = {"type": kind, "name": name}
        if desc is not None:
            entry["description"] = desc
        if prefix is None:
            prefix = ".".join(e["name"] for e in path_stack)
        path_stack.append(entry)
        try:
            child_prefix = f"{prefix}.{name}" if prefix else name
            child_container_value = json.dumps({"path": path_stack}, separators=(",", ":"))
            res: list[Tool] = []
            for idx, child in enumerate(child_tools):
                child_source_path = (
                    source_path + ("tools", idx) if source_path is not None else None
                )
                res.extend(
                    decode_responses_tool_item(
                        child,
                        path_stack,
                        f"{path}.tools[{idx}]",
                        seen_names,
                        losses,
                        document,
                        prefix=child_prefix,
                        container_value=child_container_value,
                        source_path=child_source_path,
                    )
                )
            return res
        finally:
            path_stack.pop()

    if prefix is None:
        prefix = ".".join(e["name"] for e in path_stack)

    if kind == "apply_patch":
        return [Tool(type="apply_patch")]

    if kind == TOOL_TYPE_CUSTOM:
        raw_name = tool.get("name", "")
        if not raw_name:
            raise ValueError(f"responses: {path}: custom tool name is required")
        final_name = f"{prefix}.{raw_name}" if prefix and not raw_name.startswith(prefix + ".") else raw_name
        if final_name in seen_names:
            raise ValueError(f"responses: duplicate tool name {final_name!r}")
        seen_names.add(final_name)

        fmt = decode_custom_tool_format(tool.get("format"), f"{path}.format", losses) if "format" in tool else None
        if "format" in tool and fmt is None:
            return []

        native_ann: list[NativeAnnotation] = []
        if path_stack:
            if container_value is None:
                container_value = json.dumps({"path": path_stack}, separators=(",", ":"))
            native_ann.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_OPENAI,
                    kind=NATIVE_KIND_CONTAINER,
                    value=container_value,
                    omission=NativeOmission(
                        field="type",
                        reason="degraded",
                        detail="tool container grouping was flattened into dotted tool names",
                    ),
                )
            )
        if "defer_loading" in tool:
            if not isinstance(tool["defer_loading"], bool):
                raise ValueError(f"responses: {path}.defer_loading must be a boolean")
            if tool["defer_loading"] is True:
                native_ann.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_OPENAI,
                        kind=NATIVE_KIND_DEFER_LOADING,
                        value="true",
                        omission=NativeOmission(
                            field="defer_loading",
                            reason="degraded",
                            detail=DEFER_LOADING_LOSS_DETAIL,
                        ),
                    )
                )

        return [
            Tool(
                name=final_name,
                description=tool.get("description"),
                type="custom",
                format=fmt,
                native=tuple(native_ann) if native_ann else (),
            )
        ]

    if kind in (TOOL_TYPE_FUNCTION, ""):
        raw_name = tool.get("name", "")
        if not raw_name:
            raise ValueError(f"responses: {path}: function tool name is required")
        final_name = f"{prefix}.{raw_name}" if prefix and not raw_name.startswith(prefix + ".") else raw_name
        if final_name in seen_names:
            raise ValueError(f"responses: duplicate tool name {final_name!r}")
        seen_names.add(final_name)

        native_ann = []
        if path_stack:
            if container_value is None:
                container_value = json.dumps({"path": path_stack}, separators=(",", ":"))
            native_ann.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_OPENAI,
                    kind=NATIVE_KIND_CONTAINER,
                    value=container_value,
                    omission=NativeOmission(
                        field="type",
                        reason="degraded",
                        detail="tool container grouping was flattened into dotted tool names",
                    ),
                )
            )
        if "defer_loading" in tool:
            if not isinstance(tool["defer_loading"], bool):
                raise ValueError(f"responses: {path}.defer_loading must be a boolean")
            if tool["defer_loading"] is True:
                native_ann.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_OPENAI,
                        kind=NATIVE_KIND_DEFER_LOADING,
                        value="true",
                        omission=NativeOmission(
                            field="defer_loading",
                            reason="degraded",
                            detail=DEFER_LOADING_LOSS_DETAIL,
                        ),
                    )
                )

        desc = tool.get("description")
        # Bind the parameters to their source text so the strict encoder
        # re-emits the original number tokens (spec/24 N-SC-13).
        input_schema = bind_raw_object(
            document,
            source_path + ("parameters",) if source_path is not None else f"{path}.parameters",
            tool.get("parameters", {}),
            "tool parameters",
            default_mode="value",
        )
        return [
            Tool(
                name=final_name,
                description=desc if desc else None,
                input_schema=input_schema,
                strict=tool.get("strict"),
                native=tuple(native_ann) if native_ann else (),
            )
        ]

    # Native tool declaration
    has_name = bool(tool.get("name"))
    has_server_label = bool(tool.get("server_label"))
    is_native = has_name or has_server_label or is_known_openai_native_type(kind)
    if not is_native:
        losses.append(
            loss(
                path,
                "type",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Responses tool type {kind!r} has no IR equivalent",
            )
        )
        return []

    tool_name = tool.get("name") or tool.get("server_label") or kind
    if tool_name in seen_names:
        raise ValueError(f"responses: duplicate tool name {tool_name!r}")
    seen_names.add(tool_name)

    raw_slice = (
        raw_field(document, source_path if source_path is not None else path)
        if document
        else None
    )
    if raw_slice:
        definition = compact_json(raw_slice)
    else:
        definition = json.dumps(tool, separators=(",", ":"))

    return [
        Tool(
            type="native",
            name=tool_name,
            source="openai",
            definition=definition,
        )
    ]


def decode_request_json(raw_text: str, table: Table | None = None) -> tuple[Request, list[Loss]]:
    document = RawDocument(raw_text)
    return decode_request(document.data, document, table)


def decode_response_json(raw_text: str, table: Table | None = None) -> tuple[Response, list[Loss]]:
    document = RawDocument(raw_text)
    return decode_response(document.data, document, table)


def derive_terminal(wire: dict[str, Any], stop: str) -> Terminal | None:
    """Derive the native terminal companion from the decoded stop reason (spec/11)."""
    status = wire.get("status", "")
    if stop == STOP_REFUSAL:
        return Terminal(TERMINAL_REFUSAL, "refusal")
    if stop == STOP_TOOL_USE:
        return Terminal(TERMINAL_REQUIRES_ACTION, status)
    if stop == STOP_MAX_TOKENS:
        return Terminal(TERMINAL_INCOMPLETE, "max_output_tokens")
    if stop in (STOP_END_TURN, STOP_STOP_SEQUENCE):
        return Terminal(TERMINAL_COMPLETED, status)
    if stop == STOP_OTHER:
        if wire.get("error") is not None or status == STATUS_FAILED:
            return Terminal(TERMINAL_FAILED, "failed")
        if status == STATUS_INCOMPLETE:
            native: str | None = None
            inc = wire.get("incomplete_details")
            if isinstance(inc, dict):
                reason = inc.get("reason")
                if reason in (INCOMPLETE_REASON_MAX_OUTPUT_TOKENS, "content_filter"):
                    native = reason
            return Terminal(TERMINAL_INCOMPLETE, native)
    return None


def _attach_terminal(
    wire: dict[str, Any], resp: Response
) -> tuple[Response, Terminal | None]:
    """Attach the explicit-entry companion and align the returned stop reason.

    A refusal body without an error object takes priority over a recognized
    envelope status (spec/11); the response stop reason is updated so the
    companion category agrees with it. A default entry is untouched, and an
    unknown status keeps ``other`` plus its loss with no companion.
    """
    status = wire.get("status")
    recognized = status in (STATUS_COMPLETED, STATUS_INCOMPLETE, STATUS_FAILED)
    has_refusal = any(isinstance(b, RefusalBlock) for b in resp.content)
    if wire.get("error") is None and has_refusal and recognized:
        resp = replace(resp, stop_reason=STOP_REFUSAL)
    return resp, derive_terminal(wire, resp.stop_reason)


def decode_response_with_terminal(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Response, Terminal | None, list[Loss]]:
    """``decode_response`` plus the native terminal companion (spec/11, spec/22)."""
    resp, losses = decode_response(wire, raw_text, table)
    resp, terminal = _attach_terminal(wire, resp)
    return resp, terminal, losses


def decode_response_json_with_terminal(
    raw_text: str, table: Table | None = None
) -> tuple[Response, Terminal | None, list[Loss]]:
    """``decode_response_json`` plus the native terminal companion (spec/11)."""
    document = RawDocument(raw_text)
    resp, losses = decode_response(document.data, document, table)
    resp, terminal = _attach_terminal(document.data, resp)
    return resp, terminal, losses
