"""Chat Completions face → IR conversions (spec/10 §4)."""

from __future__ import annotations

import json
from dataclasses import replace
from typing import Any, cast

from oxa._metadata import string_metadata
from oxa._verbosity import decode_verbosity
from oxa._wire import RawDocument, audit_decode, bind_raw_object, raw_field
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STREAM_OPTIONS_LOSS_DETAIL,
    PROMPT_CACHE_KEY_LOSS_DETAIL,
    PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
    NATIVE_KIND_PROMPT_CACHE_OPTIONS,
    NativeAnnotation,
    NativeOmission,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    CustomToolFormatGrammar,
    CustomToolFormatText,
    Loss,
    OutputTokensDetails,
    Params,
    ReasoningEffort,
    Request,
    Response,
    ResponseFormat,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    ResponseFormatText,
    SignatureBinding,
    SignatureOrigin,
    SystemBlock,
    TextBlock,
    ThinkingBlock,
    RefusalBlock,
    Tool,
    ToolChoice,
    TOOL_CHOICE_AUTO,
    Usage,
    is_signature_origin,
    response_signature_bindings,
)
from oxa.ir import (
    ROLE_ASSISTANT as IR_ROLE_ASSISTANT,
)
from oxa.ir import (
    ROLE_USER as IR_ROLE_USER,
)
from oxa.ir import (
    Message as IrMessage,
)
from oxa.modelmap import Table
from oxa.ir.standard_fields import validate_usage
from oxa.openai.chatcompletions.usage_details import decode_prompt_tokens_details
from oxa.openai.chatcompletions.constants import (
    FINISH_REASON_CONTENT_FILTER,
    FINISH_REASON_LENGTH,
    FINISH_REASON_STOP,
    FINISH_REASON_TOOL_CALLS,
    ROLE_ASSISTANT,
    ROLE_DEVELOPER,
    ROLE_SYSTEM,
    ROLE_TOOL,
    ROLE_USER,
    TOOL_TYPE_FUNCTION,
)
from oxa.openai.chatcompletions.normalize import (
    _validate_prompt_cache_breakpoint_fields,
    _validate_prompt_cache_options_fields,
    content_system,
    decode_content,
    decode_tool_calls,
    decode_tool_choice,
    decode_tool_result_run,
    loss,
)


@audit_decode("chatcompletions", "request")
def decode_request(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Request, list[Loss]]:
    """Converts a Chat Completions wire request to the IR (face → IR)."""
    document = raw_text if isinstance(raw_text, RawDocument) else (RawDocument(raw_text) if raw_text else None)
    losses: list[Loss] = []

    unmapped_fields = [
        ("functions", "legacy Chat Completions functions have no IR equivalent in v1."),
        ("function_call", "legacy Chat Completions function_call has no IR equivalent in v1."),
    ]
    for name, detail in unmapped_fields:
        if wire.get(name) is not None:
            losses.append(loss(name, name, LOSS_UNMAPPED_FIELD, detail))

    model = str(wire.get("model", ""))
    if table is not None:
        model = table.map(model)

    tools: list[Tool] | None = None
    if "tools" in wire and wire["tools"] is not None:
        tools = []
        for index, tool in enumerate(wire["tools"]):
            kind = tool.get("type", "")
            if kind == "custom":
                custom = tool.get("custom", {})
                fmt_dict = custom.get("format")
                format_obj = None
                if fmt_dict is not None and isinstance(fmt_dict, dict):
                    ftype = fmt_dict.get("type")
                    if ftype == "grammar":
                        syntax = fmt_dict.get("syntax")
                        if syntax in ("lark", "regex"):
                            format_obj = CustomToolFormatGrammar(
                                syntax=syntax,
                                definition=fmt_dict.get("definition", ""),
                            )
                        else:
                            losses.append(
                                loss(
                                    f"tools[{index}].custom.format",
                                    "syntax",
                                    LOSS_UNSUPPORTED_SEMANTIC,
                                    f"unknown custom grammar syntax {syntax!r}",
                                )
                            )
                    elif ftype == "text":
                        format_obj = CustomToolFormatText()
                    else:
                        losses.append(
                            loss(
                                f"tools[{index}].custom.format",
                                "type",
                                LOSS_UNSUPPORTED_SEMANTIC,
                                f"unknown custom format {ftype!r}",
                            )
                        )
                tools.append(
                    Tool(
                        name=custom.get("name", ""),
                        description=custom.get("description"),
                        type="custom",
                        format=format_obj,
                    )
                )
                continue
            if kind != TOOL_TYPE_FUNCTION:
                losses.append(
                    loss(
                        f"tools[{index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"Chat Completions tool type {kind!r} has no IR equivalent",
                    )
                )
                continue
            func = tool.get("function", {})
            desc = func.get("description")
            # Bind the parameters to their source text so the strict encoder
            # re-emits the original number tokens (spec/24 N-SC-13).
            input_schema = bind_raw_object(
                document,
                ("tools", index, "function", "parameters"),
                func.get("parameters", {}),
                "tool parameters",
                default_mode="value",
            )
            tools.append(
                Tool(
                    name=func.get("name", ""),
                    description=desc if desc else None,
                    input_schema=input_schema,
                    strict=func.get("strict"),
                )
            )

    tool_choice, tc_losses = decode_tool_choice(wire.get("tool_choice"))
    losses.extend(tc_losses)
    if "parallel_tool_calls" in wire:
        ptc = wire["parallel_tool_calls"]
        if not isinstance(ptc, bool):
            raise TypeError("chatcompletions: parallel_tool_calls must be a boolean")
        dp = not ptc
        if tool_choice is None:
            tool_choice = ToolChoice(mode=TOOL_CHOICE_AUTO, disable_parallel=dp)
        else:
            tool_choice = replace(tool_choice, disable_parallel=dp)

    system: list[SystemBlock] = []
    messages: list[IrMessage] = []
    raw_messages = wire.get("messages", [])

    custom_call_ids: set[str] = set()
    for m in raw_messages:
        if m.get("role") == ROLE_ASSISTANT and isinstance(m.get("tool_calls"), list):
            for tc in m["tool_calls"]:
                if isinstance(tc, dict) and tc.get("type") == "custom":
                    custom_call_ids.add(str(tc.get("id", "")))

    index = 0
    while index < len(raw_messages):
        msg = raw_messages[index]
        role = msg.get("role", "")
        if role == ROLE_TOOL:
            merged, next_idx, result_losses = decode_tool_result_run(
                raw_messages, index, custom_call_ids=custom_call_ids
            )
            messages.append(merged)
            losses.extend(result_losses)
            index = next_idx
            continue

        content_raw = msg.get("content")
        content_path: str | None = None
        if isinstance(content_raw, str):
            content: list[Block] = [TextBlock(text=content_raw)]
            content_losses: list[Loss] = []
        elif content_raw is None:
            content = [TextBlock(text="")]
            content_losses = []
        else:
            content_path = f"messages[{index}].content"
            content, content_losses = decode_content(
                content_raw, content_path, is_user=(role == ROLE_USER)
            )
        losses.extend(content_losses)
        if role == ROLE_ASSISTANT and msg.get("reasoning_content") is not None:
            reasoning_content = msg["reasoning_content"]
            if not isinstance(reasoning_content, str):
                raise ValueError(
                    f"chatcompletions: messages[{index}].reasoning_content must be a string"
                )
            content.insert(0, ThinkingBlock(thinking=reasoning_content))

        if role not in (ROLE_SYSTEM, ROLE_DEVELOPER) and not content:
            content = [TextBlock(text="")]

        if role in (ROLE_SYSTEM, ROLE_DEVELOPER):
            sys_blocks, sys_losses = content_system(
                content,
                content_path if content_path is not None else f"messages[{index}].content",
            )
            if role == ROLE_DEVELOPER:
                sys_blocks = [replace(block, role="developer") for block in sys_blocks]
            system.extend(sys_blocks)
            losses.extend(sys_losses)
        elif role == ROLE_USER:
            messages.append(IrMessage(role=IR_ROLE_USER, content=content))
        elif role == ROLE_ASSISTANT:
            tool_calls = msg.get("tool_calls")
            refusal = msg.get("refusal")
            if refusal is not None:
                if not isinstance(refusal, str):
                    raise ValueError(f"chatcompletions: messages[{index}].refusal must be a string")
                if refusal != "":
                    if msg.get("content") is None:
                        content = [block for block in content if not (isinstance(block, TextBlock) and block.text == "")]
                    content.append(RefusalBlock(refusal=refusal))
            if tool_calls is not None:
                calls_path = f"messages[{index}].tool_calls"
                tool_blocks, tool_losses = decode_tool_calls(tool_calls, calls_path)
                if msg.get("content") is None and tool_blocks:
                    content = [block for block in content if isinstance(block, (ThinkingBlock, RefusalBlock))]
                content.extend(tool_blocks)
                losses.extend(tool_losses)
            messages.append(IrMessage(role=IR_ROLE_ASSISTANT, content=content))
        else:
            raise ValueError(f"chatcompletions: messages[{index}]: unknown role {role!r}")

        if "function_call" in msg and msg["function_call"] is not None:
            losses.append(
                loss(
                    f"messages[{index}].function_call",
                    "function_call",
                    LOSS_UNMAPPED_FIELD,
                    "legacy Chat Completions function_call has no IR equivalent",
                )
            )
        index += 1

    if not messages:
        raise ValueError("chatcompletions: request carries no conversation messages")

    stop = wire.get("stop")
    stop_sequences: list[str] | None = None
    if isinstance(stop, str):
        stop_sequences = [stop] if stop else None
    elif isinstance(stop, list):
        stop_sequences = [s for s in stop if s] if stop else None

    if wire.get("max_tokens") is not None and wire.get("max_completion_tokens") is not None:
        raise ValueError("chatcompletions: cannot specify both max_tokens and max_completion_tokens")

    native: list[NativeAnnotation] = []
    max_tokens = wire.get("max_tokens")
    if "max_completion_tokens" in wire and wire["max_completion_tokens"] is not None:
        mct = wire["max_completion_tokens"]
        if isinstance(mct, bool) or not isinstance(mct, int) or mct <= 0:
            raise ValueError("chatcompletions: max_completion_tokens must be a positive integer")
        max_tokens = mct
        native.append(
            NativeAnnotation(
                source="openai",
                kind="max_completion_tokens",
                value="true",
            )
        )
    if "store" in wire:
        if wire["store"] is not None:
            store_val = wire["store"]
            if not isinstance(store_val, bool):
                raise ValueError("chatcompletions: store must be a boolean or null")
            native.append(
                NativeAnnotation(
                    source="openai",
                    kind="store",
                    value="true" if store_val else "false",
                )
            )
        else:
            native.append(
                NativeAnnotation(
                    source="openai",
                    kind="store",
                    value="null",
                )
            )
    if "stream" in wire:
        if wire["stream"] is not None:
            stream_val = wire["stream"]
            if not isinstance(stream_val, bool):
                raise ValueError("chatcompletions: stream must be a boolean or null")
            native.append(
                NativeAnnotation(
                    source="openai",
                    kind="stream",
                    value="true" if stream_val else "false",
                )
            )
        else:
            native.append(
                NativeAnnotation(
                    source="openai",
                    kind="stream",
                    value="null",
                )
            )
    if "stream_options" in wire:
        if wire["stream_options"] is not None:
            so = wire["stream_options"]
            if not isinstance(so, dict):
                raise ValueError("chatcompletions: stream_options must be an object or null")
            if "include_usage" in so and not isinstance(so["include_usage"], bool):
                raise ValueError("chatcompletions: stream_options.include_usage must be a boolean")
            if "include_obfuscation" in so and not isinstance(so["include_obfuscation"], bool):
                raise ValueError("chatcompletions: stream_options.include_obfuscation must be a boolean")
            clean_so: dict[str, bool] = {}
            if isinstance(so.get("include_obfuscation"), bool):
                clean_so["include_obfuscation"] = so["include_obfuscation"]
            if isinstance(so.get("include_usage"), bool):
                clean_so["include_usage"] = so["include_usage"]
            om = None
            if clean_so.get("include_usage") is True:
                om = NativeOmission(
                    field="stream_options",
                    reason=LOSS_DEGRADED,
                    detail=STREAM_OPTIONS_LOSS_DETAIL,
                )
            native.append(
                NativeAnnotation(
                    source="openai",
                    kind="stream_options",
                    value=json.dumps(clean_so, separators=(",", ":")),
                    omission=om,
                )
            )
        else:
            native.append(
                NativeAnnotation(
                    source="openai",
                    kind="stream_options",
                    value="null",
                )
            )
    if "prompt_cache_key" in wire:
        pck = wire["prompt_cache_key"]
        if not isinstance(pck, str):
            raise ValueError("chatcompletions: prompt_cache_key must be a string")
        native.append(
            NativeAnnotation(
                source="openai",
                kind="prompt_cache_key",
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
            raise ValueError("chatcompletions: prompt_cache_options must be an object or null")
        if pco is not None:
            _validate_prompt_cache_options_fields(pco, "chatcompletions: prompt_cache_options")
        native.append(
            NativeAnnotation(
                source="openai",
                kind=NATIVE_KIND_PROMPT_CACHE_OPTIONS,
                value=json.dumps(pco, separators=(",", ":")),
                omission=NativeOmission(
                    field="prompt_cache_options",
                    reason=LOSS_UNMAPPED_FIELD,
                    detail=PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
                ),
            )
        )

    verbosity = decode_verbosity(wire.get("verbosity"), "verbosity", losses)
    reasoning_effort = decode_reasoning_effort(wire.get("reasoning_effort"), losses)
    response_format = decode_response_format(wire.get("response_format"), losses)
    if isinstance(response_format, ResponseFormatJsonSchema):
        response_format = replace(response_format, schema_raw=raw_field(raw_text, "response_format.json_schema.schema"))

    params: Params | None = None
    if (
        wire.get("temperature") is not None
        or wire.get("top_p") is not None
        or max_tokens is not None
        or stop_sequences is not None
        or reasoning_effort is not None
        or verbosity is not None
        or response_format is not None
        or wire.get("logprobs") is not None
        or wire.get("top_logprobs") is not None
    ):
        params = Params(
            temperature=wire.get("temperature"),
            top_p=wire.get("top_p"),
            max_tokens=max_tokens,
            stop_sequences=stop_sequences,
            reasoning_effort=reasoning_effort,
            verbosity=verbosity,
            response_format=response_format,
            logprobs=wire.get("logprobs"),
            top_logprobs=wire.get("top_logprobs"),
        )

    return (
        Request(
            model=model,
            messages=messages,
            system=system,
            tools=tools if tools else None,
            tool_choice=tool_choice,
            params=params,
            native=tuple(native) if native else None,
            metadata=string_metadata(wire.get("metadata"), "chatcompletions"),
        ),
        losses,
    )


def decode_response_format(value: Any, losses: list[Loss]) -> ResponseFormat | None:
    if value is None:
        return None
    if not isinstance(value, dict):
        raise ValueError("chatcompletions: response_format must be an object")
    kind = value.get("type")
    if kind == "text":
        return ResponseFormatText()
    if kind == "json_object":
        return ResponseFormatJsonObject()
    if kind == "json_schema":
        js = value.get("json_schema")
        if not isinstance(js, dict):
            raise ValueError(
                "chatcompletions: response_format of type json_schema requires json_schema object"
            )
        name = js.get("name")
        if not name or not isinstance(name, str):
            raise ValueError("chatcompletions: response_format.json_schema requires string name")
        schema = js.get("schema")
        if not isinstance(schema, dict):
            raise ValueError("chatcompletions: response_format.json_schema requires schema object")
        desc = js.get("description")
        if desc is not None and not isinstance(desc, str):
            raise ValueError(
                "chatcompletions: response_format.json_schema.description must be a string"
            )
        strict = js.get("strict")
        if strict is not None and not isinstance(strict, bool):
            raise ValueError(
                "chatcompletions: response_format.json_schema.strict must be a boolean"
            )
        return ResponseFormatJsonSchema(
            name=name,
            schema=schema,
            description=desc,
            strict=strict,
        )
    losses.append(
        loss(
            "response_format.type",
            "type",
            LOSS_UNMAPPED_VALUE,
            f"unknown response_format type {kind!r}",
        )
    )
    return None


def decode_reasoning_effort(value: Any, losses: list[Loss]) -> ReasoningEffort | None:
    if value is None:
        return None
    if value in ("minimal", "low", "medium", "high", "xhigh", "max"):
        return cast(ReasoningEffort, value)
    losses.append(
        loss(
            "reasoning_effort",
            "reasoning_effort",
            LOSS_UNMAPPED_VALUE,
            f"Chat Completions reasoning_effort {value!r} has no IR equivalent",
        )
    )
    return None


@audit_decode("chatcompletions", "response")
def decode_response(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
) -> tuple[Response, list[Loss]]:
    """Converts a Chat Completions wire response to the IR (face → IR)."""
    choices = wire.get("choices")
    if not choices or not isinstance(choices, list):
        raise ValueError("chatcompletions: choices array is required and must not be empty")

    choice = choices[0]
    msg = choice.get("message", {})
    content, losses = decode_content(msg.get("content"), "choices[0].message.content", is_user=False)
    if msg.get("reasoning_content") is not None:
        reasoning_content = msg["reasoning_content"]
        if not isinstance(reasoning_content, str):
            raise ValueError("chatcompletions: reasoning_content must be a string")
        content.insert(0, ThinkingBlock(thinking=reasoning_content))

    tool_calls = msg.get("tool_calls")
    refusal = msg.get("refusal")
    if refusal is not None:
        if not isinstance(refusal, str):
            raise ValueError("chatcompletions: choices[0].message.refusal must be a string")
        if refusal != "":
            if msg.get("content") is None:
                content = [block for block in content if not (isinstance(block, TextBlock) and block.text == "")]
            content.append(RefusalBlock(refusal=refusal))
    if tool_calls is not None:
        tool_blocks, tool_losses = decode_tool_calls(tool_calls, "choices[0].message.tool_calls")
        if msg.get("content") is None and tool_blocks:
            content = [block for block in content if isinstance(block, (ThinkingBlock, RefusalBlock))]
        content.extend(tool_blocks)
        losses.extend(tool_losses)

    stop_reason, finish_loss = decode_finish_reason(choice.get("finish_reason"))
    if finish_loss is not None:
        losses.append(finish_loss)

    model = str(wire.get("model", ""))
    if table is not None:
        model = table.map(model)

    usage_raw = wire.get("usage", {})
    prompt_details = usage_raw.get("prompt_tokens_details")
    completion_details = usage_raw.get("completion_tokens_details")
    usage = Usage(
        input_tokens=int(usage_raw.get("prompt_tokens", 0)),
        output_tokens=int(usage_raw.get("completion_tokens", 0)),
        input_tokens_details=decode_prompt_tokens_details(prompt_details),
        output_tokens_details=(
            OutputTokensDetails(reasoning_tokens=int(completion_details["reasoning_tokens"]))
            if isinstance(completion_details, dict)
            and completion_details.get("reasoning_tokens") is not None
            else None
        ),
    )
    validate_usage(usage)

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


def decode_finish_reason(finish: str | None) -> tuple[str, Loss | None]:
    if not finish:
        raise ValueError("chatcompletions: choices[0].finish_reason is missing")
    if finish == FINISH_REASON_STOP:
        return STOP_END_TURN, None
    if finish == FINISH_REASON_LENGTH:
        return STOP_MAX_TOKENS, None
    if finish == FINISH_REASON_CONTENT_FILTER:
        return STOP_REFUSAL, None
    if finish == FINISH_REASON_TOOL_CALLS:
        return STOP_TOOL_USE, None
    return (
        STOP_OTHER,
        loss(
            "choices[0].finish_reason",
            "finish_reason",
            LOSS_UNMAPPED_VALUE,
            f"Chat Completions finish_reason {finish!r} has no IR equivalent",
        ),
    )


def decode_request_json(raw_text: str, table: Table | None = None) -> tuple[Request, list[Loss]]:
    document = RawDocument(raw_text)
    return decode_request(document.data, document, table)


def decode_response_json(raw_text: str, table: Table | None = None) -> tuple[Response, list[Loss]]:
    document = RawDocument(raw_text)
    return decode_response(document.data, document, table)


def _declared_bindings(
    response: Response, expected_signature_origin: SignatureOrigin | None
) -> list[SignatureBinding]:
    if not is_signature_origin(expected_signature_origin):
        return []
    assert expected_signature_origin is not None
    return response_signature_bindings(response, expected_signature_origin)


def decode_response_with_signature_bindings(
    wire: dict[str, Any],
    raw_text: str = "",
    table: Table | None = None,
    *,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response`` plus bindings when the compatibility channel's
    origin is explicitly declared (spec/10 N-CC-18)."""
    response, losses = decode_response(wire, raw_text, table)
    bindings = _declared_bindings(response, expected_signature_origin)
    return response, bindings, losses


def decode_response_json_with_signature_bindings(
    raw_text: str,
    table: Table | None = None,
    *,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response_json`` plus declared compatibility signature bindings."""
    response, losses = decode_response_json(raw_text, table)
    bindings = _declared_bindings(response, expected_signature_origin)
    return response, bindings, losses
