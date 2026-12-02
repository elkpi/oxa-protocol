"""Interactions request and response decoding."""

from __future__ import annotations

import json
from typing import Any

from oxa._wire import RawDocument
from oxa.ir.loss import Loss
from oxa.ir.native import NativeAnnotation, NativeOmission
from oxa.ir.types import (
    DocumentBlock,
    ImageBlock,
    Message,
    Params,
    Request,
    Response,
    ResponseFormatJsonObject,
    ResponseFormatJsonSchema,
    ResponseFormatText,
    TextBlock,
    ThinkingBlock,
    Tool,
    ToolChoice,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
)
from oxa.modelmap import Table

_SERVER = {
    "google_search_call", "google_search_result", "code_execution_call", "code_execution_result",
    "file_search_call", "file_search_result", "url_context_call", "url_context_result",
    "google_maps_call", "google_maps_result", "mcp_server_tool_call", "mcp_server_tool_result",
    "retrieval_call", "retrieval_result", "processing_call", "processing_result",
}
_STEPS = _SERVER | {"user_input", "model_output", "thought", "function_call", "function_result"}


class InteractionsError(ValueError):
    """A structural Interactions conversion error."""


def decode_request(wire: dict[str, Any], raw_text: str = "", table: Table | None = None) -> tuple[Request, list[Loss]]:
    document = _source_document(wire, raw_text)
    losses: list[Loss] = []
    model = wire.get("model")
    if not isinstance(model, str) or not model:
        raise InteractionsError("interactions: request model is required")
    if table is not None:
        model = table.map(model)
    system = []
    if "system_instruction" in wire:
        if not isinstance(wire["system_instruction"], str):
            raise InteractionsError("interactions: system_instruction must be a string")
        system.append(TextBlock(text=wire["system_instruction"]))
    if "input" not in wire:
        raise InteractionsError("interactions: input is required")
    messages = _input(wire["input"], losses, document)
    _pairs(messages)
    params, choice = _generation(wire.get("generation_config"), losses)
    if "response_format" in wire:
        fmt = _format(wire["response_format"], losses)
        if fmt is not None:
            base = params or Params()
            params = Params(temperature=base.temperature, top_p=base.top_p, max_tokens=base.max_tokens, stop_sequences=base.stop_sequences, response_format=fmt)
    native = []
    if "previous_interaction_id" in wire:
        previous = wire["previous_interaction_id"]
        if not isinstance(previous, str) or not previous:
            raise InteractionsError("interactions: previous_interaction_id must be a non-empty string")
        native.append(NativeAnnotation(source="google", kind="previous_interaction_id", value=json.dumps(previous), omission=NativeOmission(field="previous_interaction_id", reason="unsupported-semantic", detail="Interactions previous_interaction_id has no target equivalent")))
        losses.append(Loss("previous_interaction_id", "previous_interaction_id", "unsupported-semantic", "Interactions previous_interaction_id does not include conversation history"))
    if "store" in wire:
        losses.append(Loss("store", "store", "unmapped-field", "Interactions store has no IR equivalent"))
    if "response_mime_type" in wire:
        losses.append(Loss("response_mime_type", "response_mime_type", "unmapped-field", "Interactions response_mime_type is deprecated and has no IR equivalent"))
    if "response_modalities" in wire:
        losses.append(Loss("response_modalities", "response_modalities", "unmapped-field", "Interactions response_modalities is deprecated and has no IR equivalent"))
    for key in wire:
        if key not in {"model", "system_instruction", "input", "tools", "generation_config", "response_format", "previous_interaction_id", "store", "response_mime_type", "response_modalities"}:
            losses.append(Loss(key, key, "unmapped-field", f"Interactions {key} has no IR equivalent"))
    tools = _tools(wire["tools"], losses) if "tools" in wire else None
    return Request(model=model, messages=messages, system=system, tools=tools, tool_choice=choice, params=params, native=tuple(native)), losses


def decode_response(wire: dict[str, Any], raw_text: str = "", table: Table | None = None) -> tuple[Response, list[Loss]]:
    document = _source_document(wire, raw_text)
    losses: list[Loss] = []
    response_id, model, status = wire.get("id"), wire.get("model"), wire.get("status")
    if not isinstance(response_id, str) or not response_id:
        raise InteractionsError("interactions: response id is required")
    if not isinstance(model, str) or not model:
        raise InteractionsError("interactions: response model is required")
    if not isinstance(status, str) or not status:
        raise InteractionsError("interactions: response status is required")
    if table is not None:
        model = table.map(model)
    content: list[Any] = []
    calls = 0
    for index, step in enumerate(wire.get("steps", [])):
        blocks, count = _response_step(step, f"steps[{index}]", losses, document)
        content.extend(blocks)
        calls += count
    for key in wire:
        if key not in {"id", "model", "status", "steps", "usage", "output_text", "output_image", "output_audio", "output_video"}:
            losses.append(Loss(key, key, "unmapped-field", f"Interactions {key} has no IR equivalent"))
    return Response(id=response_id, model=model, content=content, stop_reason=_status(status, calls, losses), usage=_usage(wire.get("usage"), losses)), losses


def _source_document(wire: dict[str, Any], raw_text: str) -> RawDocument | None:
    if not raw_text:
        return None
    document = RawDocument(raw_text)
    if document.data != wire:
        raise InteractionsError("interactions: raw text does not match the input object")
    return document


def _input(value: Any, losses: list[Loss], document: RawDocument | None) -> list[Message]:
    if isinstance(value, str):
        return [Message("user", [TextBlock(text=value)])]
    if isinstance(value, dict):
        if value.get("type") in _STEPS:
            messages: list[Message] = []
            _request_step(value, "input", messages, losses, document)
            return messages or (_raise("interactions: input has no representable content"))
        block = _content(value, "input", losses)
        if block is None:
            raise InteractionsError("interactions: input has no representable content")
        return [Message("user", [block])]
    if isinstance(value, list) and value:
        if value[0].get("type") in _STEPS:
            messages = []
            for index, step in enumerate(value):
                _request_step(step, f"input[{index}]", messages, losses, document)
            if not messages:
                raise InteractionsError("interactions: input has no representable content")
            return messages
        blocks = [block for index, item in enumerate(value) if (block := _content(item, f"input[{index}]", losses)) is not None]
        if not blocks:
            raise InteractionsError("interactions: input has no representable content")
        return [Message("user", blocks)]
    raise InteractionsError("interactions: input has an unsupported JSON type")


def _raise(message: str) -> list[Message]:
    raise InteractionsError(message)


def _request_step(
    step: dict[str, Any], path: str, messages: list[Message], losses: list[Loss],
    document: RawDocument | None,
) -> None:
    kind = step.get("type")
    if kind in ("user_input", "model_output"):
        blocks = _content_list(step.get("content"), f"{path}.content", losses)
        if blocks:
            messages.append(Message("user" if kind == "user_input" else "assistant", blocks))
    elif kind == "thought":
        block = _thought(step, path, losses)
        if block:
            messages.append(Message("assistant", [block]))
    elif kind == "function_call":
        block = _call(step, path, document, losses)
        if messages and messages[-1].role == "assistant":
            messages[-1].content.append(block)
        else:
            messages.append(Message("assistant", [block]))
    elif kind == "function_result":
        block = _result(step, path, losses)
        if block is None:
            return
        if messages and messages[-1].role == "user":
            messages[-1].content.append(block)
        else:
            messages.append(Message("user", [block]))
    else:
        losses.append(Loss(path, "type", "unsupported-semantic", "Interactions server tool step has no IR equivalent" if kind in _SERVER else "Interactions step has no supported IR representation"))


def _response_step(
    step: dict[str, Any], path: str, losses: list[Loss], document: RawDocument | None,
) -> tuple[list[Any], int]:
    kind = step.get("type")
    if kind in ("user_input", "function_result"):
        raise InteractionsError(f"interactions: {path} {kind} is not response content")
    if kind == "model_output":
        return _content_list(step.get("content"), f"{path}.content", losses), 0
    if kind == "thought":
        block = _thought(step, path, losses)
        return ([] if block is None else [block]), 0
    if kind == "function_call":
        return [_call(step, path, document, losses)], 1
    losses.append(Loss(path, "type", "unsupported-semantic", "Interactions server tool step has no IR equivalent" if kind in _SERVER else "Interactions step has no supported IR representation"))
    return [], 0


def _content_list(value: Any, path: str, losses: list[Loss]) -> list[Any]:
    if value is None:
        return []
    if not isinstance(value, list):
        raise InteractionsError(f"interactions: {path} must be an array")
    return [block for index, item in enumerate(value) if (block := _content(item, f"{path}[{index}]", losses)) is not None]


def _content(value: Any, path: str, losses: list[Loss]) -> Any | None:
    if not isinstance(value, dict) or not isinstance(value.get("type"), str):
        raise InteractionsError(f"interactions: {path} content type is required")
    kind = value["type"]
    if kind == "text":
        if value.get("annotations") is not None:
            losses.append(Loss(f"{path}.annotations", "annotations", "unmapped-field", "Interactions text annotations have no IR equivalent"))
        return TextBlock(text=value["text"])
    if kind == "image":
        if value.get("uri"):
            losses.append(Loss(path, "type", "unsupported-semantic", "Interactions image URI has no supported IR representation"))
            return None
        return ImageBlock(media_type=value["mime_type"], data=value["data"])
    if kind == "document":
        if value.get("uri") or value.get("mime_type") != "application/pdf" or not isinstance(value.get("data"), str):
            losses.append(Loss(path, "type", "unsupported-semantic", "Interactions document has no supported IR representation"))
            return None
        return DocumentBlock(media_type="application/pdf", data=value["data"])
    losses.append(Loss(path, "type", "unsupported-semantic", "Interactions media has no supported IR representation" if kind in ("audio", "video") else "Interactions content has no supported IR representation"))
    return None


def _thought(step: dict[str, Any], path: str, losses: list[Loss]) -> ThinkingBlock | None:
    text = ""
    for index, item in enumerate(step.get("summary", [])):
        if item.get("type") != "text":
            losses.append(Loss(f"{path}.summary[{index}]", "type", "unsupported-semantic", "Interactions thought summary has no supported IR representation"))
            continue
        text += item["text"]
    signature = step.get("signature")
    if not text and not signature:
        raise InteractionsError(f"interactions: {path} thought requires summary text or a signature")
    return ThinkingBlock(thinking=text, signature=signature or None)


def _call(
    step: dict[str, Any], path: str, document: RawDocument | None, losses: list[Loss]
) -> ToolUseBlock:
    if not isinstance(step.get("id"), str) or not step["id"] or not isinstance(step.get("name"), str) or not step["name"] or not isinstance(step.get("arguments"), dict):
        raise InteractionsError(f"interactions: {path} function_call requires id, name, and object arguments")
    arguments = document.field(f"{path}.arguments") if document is not None else None
    if arguments is None:
        arguments = json.dumps(step["arguments"], separators=(",", ":"), ensure_ascii=False)
        losses.append(Loss(path, "arguments", "degraded", "Interactions function_call arguments have no source JSON text"))
    return ToolUseBlock(id=step["id"], name=step["name"], input=arguments)


def _result(step: dict[str, Any], path: str, losses: list[Loss]) -> ToolResultBlock | None:
    if not isinstance(step.get("call_id"), str) or not step["call_id"]:
        raise InteractionsError(f"interactions: {path} function_result requires call_id")
    if not isinstance(step.get("result"), str):
        losses.append(Loss(f"{path}.result", "result", "unsupported-semantic", "Interactions function result value has no supported IR representation"))
        return None
    return ToolResultBlock(tool_use_id=step["call_id"], content=[TextBlock(text=step["result"])], is_error=bool(step.get("is_error", False)))


def _tools(value: Any, losses: list[Loss]) -> list[Tool]:
    tools = []
    for index, item in enumerate(value):
        if item.get("type") != "function":
            losses.append(Loss(f"tools[{index}]", "type", "unsupported-semantic", "Interactions tool has no supported IR representation"))
            continue
        if not item.get("name") or not isinstance(item.get("parameters"), dict):
            raise InteractionsError(f"interactions: tools[{index}] function requires a name and parameters")
        tools.append(Tool(name=item["name"], description=item.get("description"), input_schema=item["parameters"]))
    return tools


def _generation(value: Any, losses: list[Loss]) -> tuple[Params | None, ToolChoice | None]:
    if value is None:
        return None, None
    if not isinstance(value, dict):
        raise InteractionsError("interactions: generation_config must be an object")
    temperature = float(value["temperature"]) if "temperature" in value else None
    top_p = float(value["top_p"]) if "top_p" in value else None
    max_tokens = int(value["max_output_tokens"]) if "max_output_tokens" in value else None
    stops = value.get("stop_sequences")
    choice = None
    if "tool_choice" in value:
        raw = value["tool_choice"]
        if raw in ("auto", "any", "none"):
            choice = ToolChoice(mode=raw)
        elif raw == "validated":
            losses.append(Loss("generation_config.tool_choice", "tool_choice", "degraded", "validated tool choice degrades to auto"))
            choice = ToolChoice(mode="auto")
        elif isinstance(raw, dict):
            losses.append(Loss("generation_config.tool_choice", "tool_choice", "degraded", "allowed tools degrade to auto"))
            choice = ToolChoice(mode="auto")
        else:
            raise InteractionsError(f"interactions: tool_choice {raw!r} is not supported")
    for key in value:
        if key not in {"temperature", "top_p", "max_output_tokens", "stop_sequences", "tool_choice"}:
            losses.append(Loss(f"generation_config.{key}", key, "unmapped-field", f"Interactions {key} has no IR equivalent"))
    params = Params(temperature=temperature, top_p=top_p, max_tokens=max_tokens, stop_sequences=stops) if any(item is not None for item in (temperature, top_p, max_tokens, stops)) else None
    return params, choice


def _format(value: Any, losses: list[Loss]) -> Any | None:
    if isinstance(value, list) or not isinstance(value, dict) or value.get("type") != "text":
        losses.append(Loss("response_format", "type", "unsupported-semantic", "Interactions response format has no supported IR representation"))
        return None
    if value.get("mime_type") == "application/json":
        return ResponseFormatJsonObject() if "schema" not in value else ResponseFormatJsonSchema(schema=value["schema"])
    if value.get("mime_type") in (None, "text/plain"):
        return ResponseFormatText()
    losses.append(Loss("response_format.mime_type", "mime_type", "unmapped-value", "Interactions response MIME type has no IR equivalent"))
    return None


def _status(status: str, calls: int, losses: list[Loss]) -> str:
    if status == "completed":
        if calls:
            raise InteractionsError("interactions: completed response contains a function call")
        return "end_turn"
    if status == "requires_action":
        if calls == 0:
            raise InteractionsError("interactions: requires_action response has no function call")
        return "tool_use"
    if status in ("in_progress", "queued"):
        raise InteractionsError(f"interactions: status {status} is not a completed response")
    losses.append(Loss("status", "status", "unmapped-value", f"unmapped interaction status {status}"))
    return "other"


def _usage(value: Any, losses: list[Loss]) -> Usage:
    if value is None:
        return Usage()
    if not isinstance(value, dict):
        raise InteractionsError("interactions: usage must be an object")
    for key in value:
        if key == "total_thought_tokens":
            losses.append(Loss("usage.total_thought_tokens", "total_thought_tokens", "unmapped-field", "Interactions total_thought_tokens has no confirmed IR equivalent"))
        elif key not in ("total_input_tokens", "total_output_tokens"):
            losses.append(Loss(f"usage.{key}", key, "unmapped-field", f"Interactions usage field {key} has no IR equivalent"))
    return Usage(input_tokens=int(value.get("total_input_tokens", 0)), output_tokens=int(value.get("total_output_tokens", 0)))


def _pairs(messages: list[Message]) -> None:
    answered: set[str] = set()
    for index, message in enumerate(messages):
        calls = [block.id for block in message.content if isinstance(block, ToolUseBlock)]
        if not calls:
            continue
        nxt = messages[index + 1] if index + 1 < len(messages) else None
        results = [block.tool_use_id for block in nxt.content if isinstance(block, ToolResultBlock)] if nxt and nxt.role == "user" else None
        if results != calls:
            raise InteractionsError("interactions: function results do not match the preceding calls")
        answered.update(calls)
    for message in messages:
        for block in message.content:
            if isinstance(block, ToolResultBlock) and block.tool_use_id not in answered:
                raise InteractionsError("interactions: tool result does not answer the preceding assistant message")
