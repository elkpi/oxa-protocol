"""Interactions request and response decoding."""

from __future__ import annotations

import json
from typing import Any

from oxa._wire import CarrierMode, RawDocument, RawJSONObject, parse_path
from oxa.ir.loss import Loss
from oxa.ir import (
    SIGNATURE_ORIGIN_INTERACTIONS,
    SignatureBinding,
    response_signature_bindings,
)
from oxa.ir.native import CodecError
from oxa.ir.standard_fields import validate_usage
from oxa.ir.native import NativeAnnotation, NativeOmission
from oxa.ir.types import (
    AudioBlock,
    AudioSource,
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
    ToolChange,
    ToolChangeGroup,
    ToolChangePart,
    ToolChangeRef,
    ToolChoice,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
    Terminal,
)
from oxa.modelmap import Table

_SERVER = {
    "google_search_call", "google_search_result", "code_execution_call", "code_execution_result",
    "file_search_call", "file_search_result", "url_context_call", "url_context_result",
    "google_maps_call", "google_maps_result", "mcp_server_tool_call", "mcp_server_tool_result",
    "retrieval_call", "retrieval_result", "processing_call", "processing_result",
}
_STEPS = _SERVER | {"user_input", "model_output", "thought", "function_call", "function_result", "system_input"}
_CONTENT = {"text", "image", "document", "audio", "video"}
AUDIO_UNSUPPORTED_DETAIL = "audio input has no representation on the target face"


def _step_like(value: Any) -> bool:
    """Whether an object's ``type`` should project as a step, not content.

    Known steps and any non-empty string type that is not a content kind
    project as steps, so an unknown step reports one loss instead of making
    the whole input look like an unknown content type.
    """
    if not isinstance(value, dict):
        return False
    kind = value.get("type")
    return isinstance(kind, str) and bool(kind) and (kind in _STEPS or kind not in _CONTENT)


class _RawObject(RawJSONObject):
    def __init__(
        self, raw: str, label: str = "tool arguments", *, default_mode: CarrierMode = "verbatim"
    ) -> None:
        try:
            super().__init__(raw, "interactions: " + label, default_mode=default_mode)
        except ValueError as exc:
            raise InteractionsError(str(exc)) from exc


class InteractionsError(ValueError):
    """A structural Interactions conversion error."""


def decode_request(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None, *, input_audio: bool = False
) -> tuple[Request, list[Loss]]:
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
    messages, groups = _input(wire["input"], losses, document, input_audio)
    # INV-2: the projection must start with a user message. Interactions has no
    # web-search history exception, so an assistant-first projection is invalid.
    if not messages or messages[0].role != "user":
        raise InteractionsError("interactions: input must begin with a user message (INV-2)")
    _pairs(messages)
    if "generation_config" in wire:
        params, choice = _generation(wire["generation_config"], losses)
    else:
        params, choice = None, None
    if "response_format" in wire:
        fmt = _format(wire["response_format"], losses, document)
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
    tools = _tools(wire["tools"], losses, document) if "tools" in wire else None
    if document is not None:
        _order_json_losses(document, losses)
    return Request(model=model, messages=messages, system=system, tools=tools, tool_choice=choice, params=params, native=tuple(native), tool_change_groups=groups), losses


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
    steps_value = wire.get("steps")
    steps = [] if steps_value is None else _array(steps_value, "steps")
    for index, step in enumerate(steps):
        blocks, count = _response_step(step, f"steps[{index}]", losses, document)
        content.extend(blocks)
        calls += count
    for key in wire:
        if key not in {"id", "model", "status", "steps", "usage", "output_text", "output_image", "output_audio", "output_video"}:
            losses.append(Loss(key, key, "unmapped-field", f"Interactions {key} has no IR equivalent"))
    usage = _usage(wire["usage"], losses) if "usage" in wire else Usage()
    stop_reason = _status(status, calls, losses)
    if document is not None:
        _order_json_losses(document, losses)
    return Response(id=response_id, model=model, content=content, stop_reason=stop_reason, usage=usage), losses


def _source_document(wire: dict[str, Any], raw_text: str) -> RawDocument | None:
    if not raw_text:
        return None
    from oxa._raw_schema import _same_value

    document = RawDocument(raw_text)
    if not _same_value(document.data, wire):
        raise InteractionsError("interactions: raw text does not match the input object")
    return document


def _audit_unknown(obj: dict[str, Any], known: set[str], path: str, losses: list[Loss]) -> None:
    for key in obj:
        if key not in known:
            target = f"{path}.{key}" if path else key
            losses.append(Loss(target, key, "unmapped-field", f"Interactions {key} has no IR equivalent"))


def _order_json_losses(document: RawDocument, losses: list[Loss]) -> None:
    def position(loss: Loss) -> int:
        if loss.path == loss.field:
            literal = (loss.path,)
            return document.key_positions.get(literal, document.tokens.get(literal, (len(document.text),))[0])
        path = parse_path(loss.path)
        if loss.reason != "unsupported-semantic" and loss.field:
            suffix = "." + loss.field
            parent = parse_path(loss.path[: -len(suffix)]) if loss.path.endswith(suffix) else path
            field_path = parent + (loss.field,)
            if field_path in document.key_positions:
                return document.key_positions[field_path]
        return document.key_positions.get(path, document.tokens.get(path, (len(document.text),))[0])
    losses.sort(key=position)


def _object(value: Any, path: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise InteractionsError(f"interactions: {path} must be an object")
    return value


def _array(value: Any, path: str) -> list[Any]:
    if not isinstance(value, list):
        raise InteractionsError(f"interactions: {path} must be an array")
    return value


def _string(value: Any, path: str) -> str:
    if not isinstance(value, str):
        raise InteractionsError(f"interactions: {path} must be a string")
    return value


def _number(value: Any, path: str) -> float:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise InteractionsError(f"interactions: {path} must be a number")
    return float(value)


def _integer(value: Any, path: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        raise InteractionsError(f"interactions: {path} must be an integer")
    return value


def _input(value: Any, losses: list[Loss], document: RawDocument | None, input_audio: bool = False) -> tuple[list[Message], list[ToolChangeGroup]]:
    if isinstance(value, str):
        return [Message("user", [TextBlock(text=value)])], []
    if isinstance(value, dict):
        if _step_like(value):
            if value.get("type") == "system_input":
                raise InteractionsError("interactions: input cannot begin with a system_input step")
            messages: list[Message] = []
            groups: list[ToolChangeGroup] = []
            _request_step(value, "input", messages, groups, losses, document, "", input_audio)
            return (messages or (_raise("interactions: input has no representable content"))), groups
        block = _content(value, "input", losses, False, input_audio, True)
        if block is None:
            raise InteractionsError("interactions: input has no representable content")
        return [Message("user", [block])], []
    if isinstance(value, list) and value:
        first = value[0]
        if _step_like(first):
            messages = []
            groups = []
            prev_kind = ""
            for index, step in enumerate(value):
                if index == 0 and isinstance(step, dict) and step.get("type") == "system_input":
                    raise InteractionsError("interactions: input[0] cannot be a system_input step")
                projected = _request_step(step, f"input[{index}]", messages, groups, losses, document, prev_kind, input_audio)
                # Only a step that projected IR content advances the joining
                # history. Dropped (unknown/server) steps and steps whose content
                # was entirely dropped stay transparent to the same-side run.
                if projected:
                    prev_kind = step.get("type")
            if not messages:
                raise InteractionsError("interactions: input has no representable content")
            return messages, groups
        blocks = [block for index, item in enumerate(value) if (block := _content(item, f"input[{index}]", losses, False, input_audio, True)) is not None]
        if not blocks:
            raise InteractionsError("interactions: input has no representable content")
        return [Message("user", blocks)], []
    raise InteractionsError("interactions: input has an unsupported JSON type")

def _raise(message: str) -> list[Message]:
    raise InteractionsError(message)


def _request_step(
    step: Any, path: str, messages: list[Message], groups: list[ToolChangeGroup], losses: list[Loss],
    document: RawDocument | None, prev_kind: str, input_audio: bool = False,
) -> bool:
    """Project one step; return True when it contributed IR content."""
    step = _object(step, path)
    kind = step.get("type")
    if not isinstance(kind, str) or not kind:
        raise InteractionsError(f"interactions: {path} step type is required")
    if kind == "model_output":
        blocks = _content_list(step.get("content"), f"{path}.content", losses, False, input_audio, False)
        if blocks:
            _audit_unknown(step, {"type", "content"}, path, losses)
            if messages and messages[-1].role == "assistant":
                messages[-1].content.extend(blocks)
            else:
                messages.append(Message("assistant", blocks))
            return True
        return False
    elif kind == "user_input":
        blocks = _content_list(step.get("content"), f"{path}.content", losses, False, input_audio, True)
        if blocks:
            _audit_unknown(step, {"type", "content"}, path, losses)
            # A user_input step joins the open user message only inside a tool
            # turn (previous step was function_result); two plain user messages
            # stay separate so the message boundary survives.
            if prev_kind == "function_result" and messages and messages[-1].role == "user":
                messages[-1].content.extend(blocks)
            else:
                messages.append(Message("user", blocks))
            return True
        return False
    elif kind == "thought":
        block = _thought(step, path, losses)
        if block:
            if messages and messages[-1].role == "assistant":
                messages[-1].content.append(block)
            else:
                messages.append(Message("assistant", [block]))
            return True
        return False
    elif kind == "function_call":
        block = _call(step, path, document, losses)
        if messages and messages[-1].role == "assistant":
            messages[-1].content.append(block)
        else:
            messages.append(Message("assistant", [block]))
        return True
    elif kind == "function_result":
        block = _result(step, path, losses)
        if block is None:
            return False
        if messages and messages[-1].role == "user":
            messages[-1].content.append(block)
        else:
            messages.append(Message("user", [block]))
        return True
    elif kind == "system_input":
        groups.append(_system_input(step, path, len(messages), losses, document, input_audio))
        return False
    else:
        losses.append(Loss(path, "type", "unsupported-semantic", "Interactions server tool step has no IR equivalent" if kind in _SERVER else "Interactions step has no supported IR representation"))
        return False


def _system_input(
    step: dict[str, Any], path: str, message_index: int, losses: list[Loss],
    document: RawDocument | None, input_audio: bool,
) -> ToolChangeGroup:
    parts: list[ToolChangePart] = []
    if "content" in step:
        for index, item in enumerate(_array(step["content"], f"{path}.content")):
            item_path = f"{path}.content[{index}]"
            # A system_input is not user content, so an audio item always takes
            # the N-IX-4 drop detail regardless of the input-audio option.
            if isinstance(item, dict) and item.get("type") == "audio":
                losses.append(Loss(item_path, "type", "unsupported-semantic", "Interactions media has no supported IR representation"))
                continue
            block = _content(item, item_path, losses, False, input_audio, False)
            if block is None:
                continue
            if isinstance(block, TextBlock):
                parts.append(ToolChangePart(type="text", text=block.text))
            else:
                losses.append(Loss(item_path, "type", "unsupported-semantic", "Interactions system_input content has no supported IR representation"))
    if "removed_tools" in step:
        for index, item in enumerate(_array(step["removed_tools"], f"{path}.removed_tools")):
            item_path = f"{path}.removed_tools[{index}]"
            entry = _object(item, item_path)
            if entry.get("type") != "function":
                raise InteractionsError(f"interactions: {item_path} requires type function")
            name = entry.get("name")
            if not isinstance(name, str) or not name:
                raise InteractionsError(f"interactions: {item_path} requires a non-empty name")
            _audit_unknown(entry, {"type", "name"}, item_path, losses)
            parts.append(ToolChangePart(type="tool_change", change=ToolChange(op="remove", ref=ToolChangeRef(type="tool_reference", name=name))))
    if "added_tools" in step:
        for index, item in enumerate(_array(step["added_tools"], f"{path}.added_tools")):
            item_path = f"{path}.added_tools[{index}]"
            entry = _object(item, item_path)
            if entry.get("type") != "function":
                losses.append(Loss(item_path, "type", "unsupported-semantic", "Interactions tool has no supported IR representation"))
                continue
            name = entry.get("name")
            if not isinstance(name, str) or not name or not isinstance(entry.get("parameters"), dict):
                raise InteractionsError(f"interactions: {item_path} function requires a name and parameters")
            _audit_unknown(entry, {"type", "name", "description", "parameters"}, item_path, losses)
            parameters = entry["parameters"]
            raw_parameters = document.field(f"{item_path}.parameters") if document is not None else None
            if raw_parameters is not None:
                parameters = _RawObject(raw_parameters, label="tool parameters", default_mode="compact")
            parts.append(ToolChangePart(type="tool_change", change=ToolChange(op="add", tool=Tool(name=name, description=entry.get("description"), input_schema=parameters))))
    _audit_unknown(step, {"type", "content", "added_tools", "removed_tools"}, path, losses)
    return ToolChangeGroup(message_index=message_index, content_index=-1, parts=parts)


def _response_step(
    step: Any, path: str, losses: list[Loss], document: RawDocument | None,
) -> tuple[list[Any], int]:
    step = _object(step, path)
    kind = step.get("type")
    if not isinstance(kind, str) or not kind:
        raise InteractionsError(f"interactions: {path} step type is required")
    if kind in ("user_input", "function_result"):
        raise InteractionsError(f"interactions: {path} {kind} is not response content")
    if kind == "model_output":
        blocks = _content_list(step.get("content"), f"{path}.content", losses, response=True)
        _audit_unknown(step, {"type", "content"}, path, losses)
        return blocks, 0
    if kind == "thought":
        block = _thought(step, path, losses)
        return ([] if block is None else [block]), 0
    if kind == "function_call":
        return [_call(step, path, document, losses)], 1
    losses.append(Loss(path, "type", "unsupported-semantic", "Interactions server tool step has no IR equivalent" if kind in _SERVER else "Interactions step has no supported IR representation"))
    return [], 0


def _content_list(
    value: Any, path: str, losses: list[Loss], response: bool = False,
    input_audio: bool = False, user: bool = True,
) -> list[Any]:
    if value is None:
        return []
    if not isinstance(value, list):
        raise InteractionsError(f"interactions: {path} must be an array")
    return [block for index, item in enumerate(value) if (block := _content(item, f"{path}[{index}]", losses, response, input_audio, user)) is not None]


def _is_audio_mime(value: Any) -> bool:
    return isinstance(value, str) and len(value) > len("audio/") and value.lower().startswith("audio/")


def _audio_content(value: dict[str, Any], path: str, losses: list[Loss]) -> AudioBlock | None:
    has_data = "data" in value
    has_uri = "uri" in value
    if has_data and has_uri:
        raise InteractionsError(f"interactions: {path} audio requires exactly one of data or uri")
    if not has_data and not has_uri:
        raise InteractionsError(f"interactions: {path} audio requires data or uri")
    if has_data:
        data = value["data"]
        if not isinstance(data, str) or not data:
            raise InteractionsError(f"interactions: {path} audio data must be a non-empty string")
        mime = value.get("mime_type")
        if not _is_audio_mime(mime):
            raise InteractionsError(f"interactions: {path} audio mime_type must be a non-empty audio/* string")
        _audit_unknown(value, {"type", "data", "mime_type", "uri"}, path, losses)
        return AudioBlock(source=AudioSource(type="inline", media_type=mime, data=data))
    uri = value["uri"]
    if not isinstance(uri, str) or not uri:
        raise InteractionsError(f"interactions: {path} audio uri must be a non-empty string")
    if "mime_type" in value and not _is_audio_mime(value["mime_type"]):
        raise InteractionsError(f"interactions: {path} audio mime_type must be a non-empty audio/* string")
    losses.append(Loss(path, "type", "unsupported-semantic", AUDIO_UNSUPPORTED_DETAIL))
    return None


def _content(
    value: Any, path: str, losses: list[Loss], response: bool = False,
    input_audio: bool = False, user: bool = True,
) -> Any | None:
    if not isinstance(value, dict) or not isinstance(value.get("type"), str):
        raise InteractionsError(f"interactions: {path} content type is required")
    kind = value["type"]
    if response and kind in ("image", "document", "audio", "video"):
        # Interactions media is request-side only in this face.
        losses.append(Loss(path, "type", "unsupported-semantic", "Interactions media is request-side only and has no response representation"))
        return None
    if kind == "audio" and input_audio:
        if not user:
            losses.append(Loss(path, "type", "unsupported-semantic", AUDIO_UNSUPPORTED_DETAIL))
            return None
        return _audio_content(value, path, losses)
    if kind == "text":
        if "annotations" in value:
            losses.append(Loss(f"{path}.annotations", "annotations", "unmapped-field", "Interactions text annotations have no IR equivalent"))
        text_block = TextBlock(text=_string(value.get("text"), f"{path}.text"))
        _audit_unknown(value, {"type", "text", "annotations"}, path, losses)
        return text_block
    if kind == "image":
        # A uri member counts as present including an explicit null (the same
        # rule as text annotations, spec/22 N-IX-4).
        if "uri" in value:
            losses.append(Loss(path, "type", "unsupported-semantic", "Interactions image URI has no supported IR representation"))
            return None
        mime = _string(value.get("mime_type"), f"{path}.mime_type")
        data = _string(value.get("data"), f"{path}.data")
        if not mime or not data:
            raise InteractionsError(f"interactions: {path} image requires data and mime_type")
        _audit_unknown(value, {"type", "data", "mime_type", "uri"}, path, losses)
        return ImageBlock(media_type=mime, data=data)
    if kind == "document":
        mime, data = value.get("mime_type"), value.get("data")
        if "uri" in value or mime != "application/pdf" or not isinstance(data, str) or not data:
            losses.append(Loss(path, "type", "unsupported-semantic", "Interactions document has no supported IR representation"))
            return None
        _audit_unknown(value, {"type", "data", "mime_type", "uri"}, path, losses)
        return DocumentBlock(media_type="application/pdf", data=data)
    losses.append(Loss(path, "type", "unsupported-semantic", "Interactions media has no supported IR representation" if kind in ("audio", "video") else "Interactions content has no supported IR representation"))
    return None


def _thought(step: dict[str, Any], path: str, losses: list[Loss]) -> ThinkingBlock | None:
    summary_value = step.get("summary")
    summary = [] if summary_value is None else _array(summary_value, f"{path}.summary")
    text = ""
    for index, item in enumerate(summary):
        entry = _object(item, f"{path}.summary[{index}]")
        if entry.get("type") != "text":
            losses.append(Loss(f"{path}.summary[{index}]", "type", "unsupported-semantic", "Interactions thought summary has no supported IR representation"))
            continue
        _audit_unknown(entry, {"type", "text"}, f"{path}.summary[{index}]", losses)
        text += _string(entry.get("text"), f"{path}.summary[{index}].text")
    signature = step.get("signature")
    if signature is not None and not isinstance(signature, str):
        raise InteractionsError(f"interactions: {path} signature must be a string")
    if not text and not signature:
        raise InteractionsError(f"interactions: {path} thought requires summary text or a signature")
    _audit_unknown(step, {"type", "summary", "signature"}, path, losses)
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
    _audit_unknown(step, {"type", "id", "name", "arguments"}, path, losses)
    return ToolUseBlock(id=step["id"], name=step["name"], input=arguments)


def _result(step: dict[str, Any], path: str, losses: list[Loss]) -> ToolResultBlock | None:
    if not isinstance(step.get("call_id"), str) or not step["call_id"]:
        raise InteractionsError(f"interactions: {path} function_result requires call_id")
    is_error = step.get("is_error", False)
    if not isinstance(is_error, bool):
        raise InteractionsError(f"interactions: {path} is_error must be a boolean")
    if not isinstance(step.get("result"), str):
        losses.append(Loss(f"{path}.result", "result", "unsupported-semantic", "Interactions function result value has no supported IR representation"))
        return None
    _audit_unknown(step, {"type", "call_id", "result", "is_error"}, path, losses)
    return ToolResultBlock(tool_use_id=step["call_id"], content=[TextBlock(text=step["result"])], is_error=is_error)


def _tools(value: Any, losses: list[Loss], document: RawDocument | None = None) -> list[Tool]:
    tools = []
    for index, item in enumerate(_array(value, "tools")):
        item = _object(item, f"tools[{index}]")
        if item.get("type") != "function":
            losses.append(Loss(f"tools[{index}]", "type", "unsupported-semantic", "Interactions tool has no supported IR representation"))
            continue
        name = item.get("name")
        if not isinstance(name, str) or not name or not isinstance(item.get("parameters"), dict):
            raise InteractionsError(f"interactions: tools[{index}] function requires a name and parameters")
        _audit_unknown(item, {"type", "name", "description", "parameters"}, f"tools[{index}]", losses)
        parameters = item["parameters"]
        raw_parameters = document.field(("tools", index, "parameters")) if document is not None else None
        if raw_parameters is not None:
            parameters = _RawObject(
                raw_parameters, label="tool parameters", default_mode="compact"
            )
        tools.append(Tool(name=name, description=item.get("description"), input_schema=parameters))
    return tools


def _generation(value: Any, losses: list[Loss]) -> tuple[Params | None, ToolChoice | None]:
    value = _object(value, "generation_config")
    temperature = _number(value["temperature"], "temperature") if "temperature" in value else None
    top_p = _number(value["top_p"], "top_p") if "top_p" in value else None
    max_tokens = _integer(value["max_output_tokens"], "max_output_tokens") if "max_output_tokens" in value else None
    stops = None
    if "stop_sequences" in value:
        stops = _array(value["stop_sequences"], "stop_sequences")
        if not all(isinstance(stop, str) for stop in stops):
            raise InteractionsError("interactions: stop_sequences must be an array of strings")
    choice = None
    if "tool_choice" in value:
        raw = value["tool_choice"]
        if isinstance(raw, str) and raw in ("auto", "any", "none"):
            choice = ToolChoice(mode=raw)
        elif raw == "validated":
            losses.append(Loss("generation_config.tool_choice", "tool_choice", "degraded", "validated tool choice degrades to auto"))
            choice = ToolChoice(mode="auto")
        elif isinstance(raw, dict):
            if "allowed_tools" not in raw:
                raise InteractionsError("interactions: tool_choice object requires allowed_tools")
            for key in raw:
                if key != "allowed_tools":
                    losses.append(Loss(f"generation_config.tool_choice.{key}", key, "unmapped-field", f"Interactions {key} has no IR equivalent"))
            losses.append(Loss("generation_config.tool_choice", "tool_choice", "degraded", "allowed tools degrade to auto"))
            choice = ToolChoice(mode="auto")
        else:
            raise InteractionsError("interactions: tool_choice must be a string or an object")
    for key in value:
        if key not in {"temperature", "top_p", "max_output_tokens", "stop_sequences", "tool_choice"}:
            losses.append(Loss(f"generation_config.{key}", key, "unmapped-field", f"Interactions {key} has no IR equivalent"))
    params = Params(temperature=temperature, top_p=top_p, max_tokens=max_tokens, stop_sequences=stops) if any(item is not None for item in (temperature, top_p, max_tokens, stops)) else None
    return params, choice


def _format(value: Any, losses: list[Loss], document: RawDocument | None) -> Any | None:
    if isinstance(value, list):
        losses.append(Loss("response_format", "type", "unsupported-semantic", "Interactions response format has no supported IR representation"))
        return None
    value = _object(value, "response_format")
    if value.get("type") != "text":
        losses.append(Loss("response_format", "type", "unsupported-semantic", "Interactions response format has no supported IR representation"))
        return None
    if value.get("mime_type") == "application/json":
        _audit_unknown(value, {"type", "mime_type", "schema"}, "response_format", losses)
        if "schema" not in value:
            return ResponseFormatJsonObject()
        return ResponseFormatJsonSchema(
            schema=_object(value["schema"], "response_format.schema"),
            schema_raw=document.field("response_format.schema") if document is not None else None,
        )
    if value.get("mime_type") in (None, "text/plain"):
        _audit_unknown(value, {"type", "mime_type", "schema"}, "response_format", losses)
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
    if not isinstance(value, dict):
        raise InteractionsError("interactions: usage must be an object")
    input_tokens = _integer(value["total_input_tokens"], "usage.total_input_tokens") if "total_input_tokens" in value else 0
    output_tokens = _integer(value["total_output_tokens"], "usage.total_output_tokens") if "total_output_tokens" in value else 0
    for key in sorted(value):
        if key == "total_thought_tokens":
            losses.append(Loss("usage.total_thought_tokens", "total_thought_tokens", "unmapped-field", "Interactions total_thought_tokens has no confirmed IR equivalent"))
        elif key not in ("total_input_tokens", "total_output_tokens"):
            losses.append(Loss(f"usage.{key}", key, "unmapped-field", f"Interactions usage field {key} has no IR equivalent"))
    usage = Usage(input_tokens=input_tokens, output_tokens=output_tokens)
    try:
        validate_usage(usage)
    except CodecError as exc:
        raise InteractionsError(f"interactions: {exc}") from exc
    return usage


def _pairs(messages: list[Message]) -> None:
    index = 0
    while index < len(messages):
        message = messages[index]
        calls = [block.id for block in message.content if isinstance(block, ToolUseBlock)]
        if not calls:
            if any(isinstance(block, ToolResultBlock) for block in message.content):
                raise InteractionsError("interactions: tool result does not answer the immediately preceding assistant message")
            index += 1
            continue
        if len(set(calls)) != len(calls) or any(call == "" for call in calls):
            raise InteractionsError("interactions: duplicate or empty function call id")
        nxt = messages[index + 1] if index + 1 < len(messages) else None
        results = [block.tool_use_id for block in nxt.content if isinstance(block, ToolResultBlock)] if nxt and nxt.role == "user" else None
        if results != calls:
            raise InteractionsError("interactions: function results do not match the preceding calls")
        index += 2


_TERMINAL_STATUS = {
    "completed": "completed",
    "requires_action": "requires_action",
    "failed": "failed",
    "cancelled": "cancelled",
    "incomplete": "incomplete",
    "budget_exceeded": "budget_exceeded",
}


def decode_response_with_terminal(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Response, Terminal | None, list[Loss]]:
    """``decode_response`` plus the native terminal companion (spec/22).

    The companion category mirrors the exact-name ``status``; an unknown status
    yields ``None`` (the IR keeps ``other`` + the existing ``unmapped-value``
    loss). Usage is validated before the companion is returned.
    """
    resp, losses = decode_response(wire, raw_text, table)
    try:
        validate_usage(resp.usage)
    except ValueError as exc:
        raise InteractionsError(str(exc)) from exc
    status = wire.get("status")
    category = _TERMINAL_STATUS.get(status) if isinstance(status, str) else None
    terminal = Terminal(category, status) if category is not None else None
    return resp, terminal, losses


def decode_response_with_signature_bindings(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response`` plus native Interactions thought bindings."""
    response, losses = decode_response(wire, raw_text, table)
    bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_INTERACTIONS)
    return response, bindings, losses
