"""Gemini request/response decode into the IR (spec/18 §3, §5)."""

from __future__ import annotations

import json
import math
from typing import Any

from oxa._wire import RawDocument, bind_raw_object, compact_json, parse_path
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    DocumentBlock,
    AudioBlock,
    AudioSource,
    ImageBlock,
    InputTokensDetails,
    Loss,
    Message,
    NativeAnnotation,
    NativeProjection,
    OutputTokensDetails,
    Params,
    Request,
    Response,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    SignatureBinding,
    SystemBlock,
    TextBlock,
    ThinkingBlock,
    Tool,
    ToolChoice,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
    WebCitation,
    response_signature_bindings,
)
from oxa.google.gemini.citations import (
    ABSENT,
    CitationPart,
    PendingCitationMetadata,
    extract_web_citations,
)
from oxa.ir.native import CodecError
from oxa.ir.standard_fields import validate_usage
from oxa.modelmap import Table

DEFAULT_TOOL_ID_PREFIX = "gemini_call_"

FILTER_FINISH_REASONS = frozenset(
    {
        "SAFETY",
        "RECITATION",
        "LANGUAGE",
        "BLOCKLIST",
        "PROHIBITED_CONTENT",
        "SPII",
        "ESCALATION",
        "PUP_LIMITED_DISABLED",
    }
)


class _GeminiError(ValueError):
    """Structural input error, mirroring OxaError("type-violation")."""


def _object(value: Any, path: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise _GeminiError(f"gemini: {path} must be an object")
    return value


def _array(value: Any, path: str) -> list[Any]:
    if not isinstance(value, list):
        raise _GeminiError(f"gemini: {path} must be an array")
    return value


def _string(value: Any, path: str) -> str:
    if not isinstance(value, str):
        raise _GeminiError(f"gemini: {path} must be a string")
    return value


_INT64_MIN = -(2**63)
_INT64_MAX = 2**63 - 1
_CANDIDATE_TEXT_KEYS = frozenset(("index", "content"))


def _validate_candidate_fields(
    candidate: dict[str, Any],
    error_type: type[ValueError] = _GeminiError,
) -> None:
    """N-GM-17 type rules for the retained candidate, shared by response and
    streaming chunk decode."""

    def fail(message: str) -> None:
        raise error_type(f"gemini: {message}")

    def validate_int(value: Any, path: str) -> None:
        if type(value) is not int or value < _INT64_MIN or value > _INT64_MAX:
            fail(f"{path} must be an integer")

    index = candidate.get("index")
    if index is not None:
        validate_int(index, "candidates[0].index")
    if len(candidate) <= 2 and candidate.keys() <= _CANDIDATE_TEXT_KEYS:
        return
    for field in ("finishMessage", "continuationToken"):
        value = candidate.get(field)
        if value is not None and not isinstance(value, str):
            fail(f"candidates[0].{field} must be a string")
    avg_logprobs = candidate.get("avgLogprobs")
    if avg_logprobs is not None:
        if isinstance(avg_logprobs, bool) or not isinstance(avg_logprobs, (int, float)):
            fail("candidates[0].avgLogprobs must be a number")
        try:
            finite = math.isfinite(float(avg_logprobs))
        except OverflowError:
            finite = False
        if not finite:
            fail("candidates[0].avgLogprobs must be a number")
    token_count = candidate.get("tokenCount")
    if token_count is not None:
        validate_int(token_count, "candidates[0].tokenCount")


def _raw(document: RawDocument | None, path: tuple[str | int, ...], value: Any) -> str:
    if document is not None:
        token = document.tokens.get(path)
        if token is not None:
            return document.text[token[0] : token[1]]
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _compact(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _unmapped(path: str, field: str) -> Loss:
    return Loss(
        path=path,
        field=field,
        reason=LOSS_UNMAPPED_FIELD,
        detail=f"Gemini {field} has no IR equivalent",
    )


class _CallRegistry:
    def __init__(self) -> None:
        self.calls: list[list[Any]] = []  # [id, name, native_id, matched]

    def add(self, call_id: str, name: str, native_id: str | None) -> None:
        self.calls.append([call_id, name, native_id or None, False])

    def resolve(self, call_id: str | None, name: str) -> str:
        if call_id:
            for call in self.calls:
                if call[2] != call_id or call[3]:
                    continue
                if call[1] != name:
                    raise _GeminiError(
                        f"gemini: functionResponse name {name!r} conflicts with call {call_id!r}"
                    )
                call[3] = True
                return call[0]
            for call in self.calls:
                if call[2] is None and call[1] == name and not call[3]:
                    call[3] = True
                    return call[0]
            raise _GeminiError(
                f"gemini: functionResponse id {call_id!r} has no matching call"
            )
        for call in self.calls:
            if call[1] == name and not call[3]:
                call[3] = True
                return call[0]
        raise _GeminiError(f"gemini: functionResponse name {name!r} has no matching call")


AUDIO_LOSS_DETAIL = "audio input has no representation on the target face"


def _audio_loss(loc: str) -> Loss:
    return Loss(
        path=loc,
        field="type",
        reason=LOSS_UNSUPPORTED_SEMANTIC,
        detail=AUDIO_LOSS_DETAIL,
    )


def _validate_omitted_audio(part: dict[str, Any], media: dict[str, Any], loc: str) -> None:
    key = "inlineData" if "inlineData" in part else "fileData"
    source_key = "data" if key == "inlineData" else "fileUri"
    value = media.get(source_key)
    if not isinstance(value, str):
        raise _GeminiError(f"gemini: {loc}.{key}.{source_key} must be a string")
    if not value or len(media["mimeType"]) <= len("audio/"):
        raise _GeminiError(
            f"gemini: {loc}.{key} audio source and MIME subtype must not be empty"
        )


def _unsupported_part(loc: str) -> Loss:
    return Loss(
        path=loc,
        field="type",
        reason=LOSS_UNSUPPORTED_SEMANTIC,
        detail="Gemini part has no supported IR representation",
    )


def _decode_media_part(
    part: dict[str, Any], loc: str, role: str, losses: list[Loss]
) -> Any | None:
    key = "inlineData" if "inlineData" in part else "fileData"
    media = _object(part[key], f"{loc}.{key}")
    mime = _string(media.get("mimeType"), f"{loc}.mimeType")
    if not mime:
        raise _GeminiError(f"gemini: {loc}.{key}.mimeType must not be empty")
    lower_mime = mime.lower()
    if lower_mime.startswith("audio/") and len(mime) <= len("audio/"):
        raise _GeminiError(f"gemini: {loc} audio MIME subtype must not be empty")
    source_key = "data" if key == "inlineData" else "fileUri"
    media_path = f"{loc}.{key}"
    for field in media:
        if field not in ("mimeType", source_key):
            losses.append(_unmapped(f"{media_path}.{field}", field))
    if role in ("user", "tool") and lower_mime.startswith("audio/"):
        value = _string(media.get(source_key), f"{media_path}.{source_key}")
        if not value:
            raise _GeminiError(
                f"gemini: {media_path}.{source_key} must not be empty"
            )
        if key == "inlineData":
            return AudioBlock(
                source=AudioSource(type="inline", media_type=mime, data=value)
            )
        return AudioBlock(
            source=AudioSource(
                type="reference",
                provider="google",
                reference_type="file_uri",
                value=value,
                media_type=mime,
            )
        )
    if mime.startswith("image/"):
        if key == "inlineData":
            return ImageBlock(
                media_type=mime, data=_string(media.get("data"), f"{loc}.data")
            )
        return ImageBlock(
            media_type=mime, url=_string(media.get("fileUri"), f"{loc}.fileUri")
        )
    if mime == "application/pdf":
        if key == "fileData":
            return DocumentBlock(
                url=_string(media.get("fileUri"), f"{loc}.fileUri")
            )
        return DocumentBlock(
            media_type=mime, data=_string(media.get("data"), f"{loc}.data")
        )
    return None


def _decode_part(
    part: dict[str, Any],
    content_index: int,
    part_index: int,
    calls: _CallRegistry,
    losses: list[Loss],
    document: RawDocument | None,
    path: tuple[str | int, ...],
    role: str = "model",
    path_prefix: str | None = None,
    in_response: bool = False,
) -> Any | None:
    loc = path_prefix or f"contents[{content_index}].parts[{part_index}]"
    loss_start = len(losses)
    if "inlineData" in part and "fileData" in part:
        raise _GeminiError(f"gemini: {loc} carries multiple media sources")
    media = part.get("inlineData", part.get("fileData"))
    if role != "user" and isinstance(media, dict) and isinstance(media.get("mimeType"), str) and media["mimeType"].lower().startswith("audio/"):
        _validate_omitted_audio(part, media, loc)
        losses.append(_audio_loss(loc) if in_response else _unsupported_part(loc))
        return None
    known = {
        "text",
        "thought",
        "thoughtSignature",
        "inlineData",
        "fileData",
        "functionCall",
        "functionResponse",
        "executableCode",
        "codeExecutionResult",
        "toolCall",
        "toolResponse",
    }
    for key in part:
        if key not in known:
            losses.append(_unmapped(f"{loc}.{key}", key))
    if any(
        k in part
        for k in ("toolCall", "toolResponse", "executableCode", "codeExecutionResult")
    ):
        losses[loss_start:] = [
            Loss(
                path=loc,
                field="type",
                reason=LOSS_UNSUPPORTED_SEMANTIC,
                detail="Gemini server tool history has no IR equivalent",
            )
        ]
        return None
    signature = part.get("thoughtSignature")
    if signature is not None:
        signature = _string(signature, f"{loc}.thoughtSignature")
    if "functionCall" in part:
        call = _object(part["functionCall"], f"{loc}.functionCall")
        name = _string(call.get("name"), f"{loc}.functionCall.name")
        if not name:
            raise _GeminiError(f"gemini: {loc} functionCall requires a name")
        if "args" in call:
            args = _object(call["args"], f"{loc}.functionCall.args")
            input_text = _raw(
                document, path + ("functionCall", "args"), args
            )
        else:
            input_text = "{}"
        native_id = call.get("id")
        if native_id is not None:
            native_id = _string(native_id, f"{loc}.functionCall.id")
        call_id = native_id or f"{DEFAULT_TOOL_ID_PREFIX}{content_index}_{part_index}"
        calls.add(call_id, name, native_id)
        for key in call:
            if key not in {"id", "name", "args"}:
                losses.append(_unmapped(f"{loc}.functionCall.{key}", key))
        return ToolUseBlock(
            id=call_id, name=name, input=input_text, signature=signature
        )
    if "functionResponse" in part:
        response = _object(part["functionResponse"], f"{loc}.functionResponse")
        name = _string(response.get("name"), f"{loc}.functionResponse.name")
        if not name:
            raise _GeminiError(f"gemini: {loc} functionResponse requires a name")
        if "response" not in response:
            raise _GeminiError(f"gemini: {loc} functionResponse requires response")
        body = _object(response["response"], f"{loc}.functionResponse.response")
        body_text = _raw(document, path + ("functionResponse", "response"), body)
        text, is_error = _function_response_text(body, body_text)
        content: list[Any] = []
        nested = _array(response.get("parts", []), f"{loc}.functionResponse.parts")
        if text != "" or not nested:
            content.append(TextBlock(text=text))
        for k, item in enumerate(nested):
            nested_path = f"{loc}.functionResponse.parts[{k}]"
            nested_part = _object(item, nested_path)
            block = _tp_nested_part(
                nested_part, nested_path, losses, role == "user", in_response
            )
            if block is not None:
                content.append(block)
        for key in response:
            if key not in {"id", "name", "response", "parts"}:
                losses.append(_unmapped(f"{loc}.functionResponse.{key}", key))
        return ToolResultBlock(
            tool_use_id=calls.resolve(
                _string(response["id"], f"{loc}.functionResponse.id")
                if "id" in response
                else None,
                name,
            ),
            content=content,
            is_error=is_error,
            native=(
                NativeAnnotation(
                    source="google", kind="function_response", value=body_text
                ),
            )
            if role == "user"
            else (),
        )
    if "inlineData" in part or "fileData" in part:
        if signature is not None:
            raise _GeminiError(f"gemini: {loc} media part must not carry a signature")
        block = _decode_media_part(part, loc, role, losses)
        if block is None:
            losses[loss_start:] = [_unsupported_part(loc)]
        return block
    if "text" in part:
        text = _string(part["text"], f"{loc}.text")
        thought = part.get("thought") is True
        if thought:
            return ThinkingBlock(thinking=text, signature=signature)
        return TextBlock(text=text, signature=signature)
    raise _GeminiError(f"gemini: {loc} carries no content")


def _tp_nested_part(
    part: dict[str, Any],
    loc: str,
    losses: list[Loss],
    allow_audio: bool,
    in_response: bool,
) -> Any | None:
    loss_start = len(losses)
    if "inlineData" in part and "fileData" in part:
        raise _GeminiError(f"gemini: {loc} carries multiple media sources")
    media = part.get("inlineData", part.get("fileData"))
    if not allow_audio and isinstance(media, dict) and isinstance(media.get("mimeType"), str) and media["mimeType"].lower().startswith("audio/"):
        _validate_omitted_audio(part, media, loc)
        losses.append(_audio_loss(loc) if in_response else _unsupported_part(loc))
        return None
    for key in part:
        if key not in {"text", "inlineData", "fileData"}:
            losses.append(_unmapped(f"{loc}.{key}", key))
    if "text" in part:
        return TextBlock(text=_string(part["text"], f"{loc}.text"))
    if "inlineData" in part or "fileData" in part:
        block = _decode_media_part(part, loc, "tool", losses)
        if block is None:
            losses[loss_start:] = [_unsupported_part(loc)]
        return block
    losses[loss_start:] = [
        Loss(
            path=loc,
            field="type",
            reason=LOSS_UNSUPPORTED_SEMANTIC,
            detail="Gemini part has no supported IR representation",
        )
    ]
    return None


def _function_response_text(body: dict[str, Any], body_text: str) -> tuple[str, bool]:
    document = RawDocument(body_text) if body_text else None
    for key, is_error in (("output", False), ("error", True)):
        if key in body:
            inner = body[key]
            if isinstance(inner, str):
                return inner, is_error
            raw = document.field((key,)) if document else None
            return compact_json(raw) if raw is not None else _compact(inner), is_error
    return compact_json(body_text) if body_text else _compact(body), False


def _merge_tool_result_contents(messages: list[Message]) -> list[Message]:
    out: list[Message] = []
    start = 0
    while start < len(messages):
        if messages[start].role != "user":
            out.append(messages[start])
            start += 1
            continue
        end = start
        first = last = -1
        while end < len(messages) and messages[end].role == "user":
            if any(isinstance(block, ToolResultBlock) for block in messages[end].content):
                if first < 0:
                    first = end
                last = end
            end += 1
        if first < 0:
            out.extend(messages[start:end])
        else:
            merge_start = max(start, first - 1)
            out.extend(messages[start:merge_start])
            content = [
                block for message in messages[merge_start : last + 1] for block in message.content
            ]
            out.append(Message(role="user", content=content))
            out.extend(messages[last + 1 : end])
        start = end
    return out


def _order_tool_results(messages: list[Message]) -> None:
    """Restore call order inside an answering user message (INV-3)."""
    mismatch = "gemini: function responses do not match the preceding assistant calls"
    order: list[str] = []
    for i, message in enumerate(messages):
        if message.role == "assistant":
            if order or any(isinstance(block, ToolResultBlock) for block in message.content):
                raise _GeminiError(mismatch)
            order = [block.id for block in message.content if isinstance(block, ToolUseBlock)]
            continue
        by_id = {
            block.tool_use_id: block
            for block in message.content
            if isinstance(block, ToolResultBlock)
        }
        slots = [
            index
            for index, block in enumerate(message.content)
            if isinstance(block, ToolResultBlock)
        ]
        if not slots and not order:
            continue
        if (
            len(slots) != len(order)
            or len(by_id) != len(order)
            or len(set(order)) != len(order)
            or any(result_id not in by_id for result_id in order)
        ):
            raise _GeminiError(mismatch)
        ordered = [by_id[result_id] for result_id in order]
        content = list(message.content)
        for slot, block in zip(slots, ordered, strict=True):
            content[slot] = block
        messages[i] = Message(role="user", content=content)
        order.clear()
    if order:
        raise _GeminiError(mismatch)


def _decode_tools(
    tools: list[Any], document: RawDocument | None, losses: list[Loss]
) -> list[Tool]:
    out: list[Tool] = []
    for i, item in enumerate(tools):
        tool = _object(item, f"tools[{i}]")
        keys = list(tool.keys())
        if not keys:
            raise _GeminiError(f"gemini: tools[{i}] carries no member")
        if "functionDeclarations" in tool:
            for j, raw in enumerate(
                _array(tool["functionDeclarations"], f"tools[{i}].functionDeclarations")
            ):
                path = f"tools[{i}].functionDeclarations[{j}]"
                decl = _object(raw, path)
                name = _string(decl.get("name"), f"{path}.name")
                if not name:
                    raise _GeminiError(f"gemini: {path} requires a name")
                if "parameters" in decl and "parametersJsonSchema" in decl:
                    raise _GeminiError(
                        f"gemini: {path} carries both parameters and parametersJsonSchema"
                    )
                if "response" in decl and "responseJsonSchema" in decl:
                    raise _GeminiError(
                        f"gemini: {path} carries both response and responseJsonSchema"
                    )
                native: list[NativeAnnotation] = []
                schema: dict[str, Any] | None = None
                schema_key = (
                    "parameters"
                    if "parameters" in decl
                    else "parametersJsonSchema"
                    if "parametersJsonSchema" in decl
                    else None
                )
                if schema_key is not None:
                    schema = _object(decl[schema_key], f"{path}.{schema_key}")
                    # Bind the schema to its source text so the strict encoder
                    # re-emits the original number tokens (spec/24 N-SC-13).
                    schema = bind_raw_object(
                        document,
                        ("tools", i, "functionDeclarations", j, schema_key),
                        schema,
                        "tool parameters",
                        default_mode="value",
                    )
                    native.append(
                        NativeAnnotation(
                            source="google",
                            kind="function_parameters",
                            value=json.dumps(schema_key),
                        )
                    )
                for key, kind in (
                    ("response", "response_schema"),
                    ("responseJsonSchema", "response_json_schema"),
                ):
                    if key in decl:
                        native.append(
                            NativeAnnotation(
                                source="google",
                                kind=kind,
                                value=_raw(
                                    document,
                                    ("tools", i, "functionDeclarations", j, key),
                                    decl[key],
                                ),
                            )
                        )
                for key in decl:
                    if key not in {
                        "name",
                        "description",
                        "parameters",
                        "parametersJsonSchema",
                        "response",
                        "responseJsonSchema",
                    }:
                        losses.append(_unmapped(f"{path}.{key}", key))
                out.append(
                    Tool(
                        name=name,
                        description=decl.get("description"),
                        input_schema=schema,
                        type="function",
                        native=tuple(native),
                    )
                )
        for key in keys:
            if key == "functionDeclarations":
                continue
            if not key or key in {"function", "custom", "namespace", "toolbox", "type"}:
                raise _GeminiError(f"gemini: invalid native tool key {key!r}")
            definition = "{" + json.dumps(key) + ":" + _compact(tool[key]) + "}"
            out.append(
                Tool(
                    name=key,
                    type="native",
                    source="google",
                    definition=definition,
                )
            )
    return out


def _decode_tool_choice(config: dict[str, Any], losses: list[Loss]) -> ToolChoice | None:
    for key in config:
        if key != "functionCallingConfig":
            losses.append(_unmapped(f"toolConfig.{key}", key))
    fc = config.get("functionCallingConfig")
    if fc is None:
        return None
    fc = _object(fc, "toolConfig.functionCallingConfig")
    for key in fc:
        if key not in {"mode", "allowedFunctionNames"}:
            losses.append(_unmapped(f"toolConfig.functionCallingConfig.{key}", key))
    mode = fc.get("mode", "AUTO")
    names = list(_array(fc.get("allowedFunctionNames", []), "allowedFunctionNames"))
    if mode in ("AUTO", "MODE_UNSPECIFIED", ""):
        return ToolChoice(mode="auto")
    if mode == "NONE":
        return ToolChoice(mode="none")
    if mode == "ANY":
        if len(names) == 1:
            return ToolChoice(mode="tool", name=_string(names[0], "allowedFunctionNames[0]"))
        if len(names) > 1:
            losses.append(
                Loss(
                    path="toolConfig.functionCallingConfig.allowedFunctionNames",
                    field="allowedFunctionNames",
                    reason=LOSS_DEGRADED,
                    detail="multiple allowed function names degrade to any",
                )
            )
        return ToolChoice(mode="any")
    if mode == "VALIDATED":
        losses.append(
            Loss(
                path="toolConfig.functionCallingConfig.mode",
                field="mode",
                reason=LOSS_DEGRADED,
                detail="VALIDATED tool mode degrades to auto",
            )
        )
        return ToolChoice(mode="auto")
    raise _GeminiError(f"gemini: unknown toolConfig mode {mode!r}")


def _decode_params(
    config: dict[str, Any] | None,
    document: RawDocument | None,
    losses: list[Loss],
) -> tuple[Params, list[NativeAnnotation]]:
    if config is None:
        return Params(), []
    native: list[NativeAnnotation] = []
    params = Params(
        temperature=config.get("temperature"),
        top_p=config.get("topP"),
        max_tokens=config.get("maxOutputTokens"),
        stop_sequences=config.get("stopSequences"),
        logprobs=config.get("responseLogprobs"),
        top_logprobs=config.get("logprobs"),
    )
    if "topK" in config:
        native.append(
            NativeAnnotation(source="google", kind="top_k", value=_compact(config["topK"]))
        )
    thinking = config.get("thinkingConfig")
    if thinking is not None:
        thinking = _object(thinking, "generationConfig.thinkingConfig")
        if thinking.get("thinkingLevel"):
            level = _string(thinking["thinkingLevel"], "thinkingLevel").lower()
            if level not in {"minimal", "low", "medium", "high", "xhigh"}:
                raise _GeminiError(f"gemini: unknown thinkingLevel {level!r}")
            params = Params(
                temperature=params.temperature,
                top_p=params.top_p,
                max_tokens=params.max_tokens,
                stop_sequences=params.stop_sequences,
                reasoning_effort=level,  # type: ignore[arg-type]
                logprobs=params.logprobs,
                top_logprobs=params.top_logprobs,
            )
            native.append(
                NativeAnnotation(
                    source="google",
                    kind="thinking_level",
                    value=json.dumps(thinking["thinkingLevel"]),
                )
            )
        if "thinkingBudget" in thinking:
            budget = thinking["thinkingBudget"]
            if not isinstance(budget, int) or isinstance(budget, bool) or budget < 0:
                raise _GeminiError("gemini: thinkingBudget must be a non-negative integer")
            annotation = NativeAnnotation(
                source="google",
                kind="thinking_budget",
                value=_compact(budget),
            )
            if not thinking.get("thinkingLevel"):
                # N-NAT-3 §3.1: a budget without an explicit level approximates
                # the IR effort and records the projection for exact restore.
                mapped = (
                    "minimal"
                    if budget <= 1024
                    else "low"
                    if budget <= 2048
                    else "medium"
                    if budget <= 8192
                    else "high"
                )
                params = Params(
                    temperature=params.temperature,
                    top_p=params.top_p,
                    max_tokens=params.max_tokens,
                    stop_sequences=params.stop_sequences,
                    reasoning_effort=mapped,  # type: ignore[arg-type]
                    logprobs=params.logprobs,
                    top_logprobs=params.top_logprobs,
                )
                annotation = NativeAnnotation(
                    source="google",
                    kind="thinking_budget",
                    value=_compact(budget),
                    projection=NativeProjection(origin="budget", effort=mapped),
                )
            native.append(annotation)
        if "includeThoughts" in thinking:
            if not isinstance(thinking["includeThoughts"], bool):
                raise _GeminiError("gemini: includeThoughts must be boolean")
            native.append(
                NativeAnnotation(
                    source="google",
                    kind="thinking_include_thoughts",
                    value=_compact(thinking["includeThoughts"]),
                )
            )
        for key in thinking:
            if key not in {"thinkingLevel", "thinkingBudget", "includeThoughts"}:
                losses.append(_unmapped(f"generationConfig.thinkingConfig.{key}", key))
    if "responseSchema" in config and "responseJsonSchema" in config:
        raise _GeminiError(
            "gemini: generationConfig carries both responseSchema and responseJsonSchema"
        )
    schema_key = (
        "responseSchema"
        if "responseSchema" in config
        else "responseJsonSchema"
        if "responseJsonSchema" in config
        else None
    )
    if schema_key is not None:
        schema = _object(config[schema_key], f"generationConfig.{schema_key}")
        raw_schema = _raw(
            document, ("generationConfig", schema_key), config[schema_key]
        )
        from oxa.ir import ResponseFormatJsonSchema

        params = Params(
            temperature=params.temperature,
            top_p=params.top_p,
            max_tokens=params.max_tokens,
            stop_sequences=params.stop_sequences,
            reasoning_effort=params.reasoning_effort,
            response_format=ResponseFormatJsonSchema(
                schema=schema, schema_raw=raw_schema
            ),
            logprobs=params.logprobs,
            top_logprobs=params.top_logprobs,
        )
        native.append(
            NativeAnnotation(
                source="google",
                kind=(
                    "response_schema"
                    if schema_key == "responseSchema"
                    else "response_json_schema"
                ),
                value=raw_schema,
            )
        )
    mime = config.get("responseMimeType", "")
    if mime == "application/json":
        if params.response_format is None:
            from oxa.ir import ResponseFormatJsonObject

            params = Params(
                temperature=params.temperature,
                top_p=params.top_p,
                max_tokens=params.max_tokens,
                stop_sequences=params.stop_sequences,
                reasoning_effort=params.reasoning_effort,
                response_format=ResponseFormatJsonObject(),
                logprobs=params.logprobs,
                top_logprobs=params.top_logprobs,
            )
    elif mime == "text/plain":
        from oxa.ir import ResponseFormatText

        params = Params(
            temperature=params.temperature,
            top_p=params.top_p,
            max_tokens=params.max_tokens,
            stop_sequences=params.stop_sequences,
            reasoning_effort=params.reasoning_effort,
            response_format=ResponseFormatText(),
            logprobs=params.logprobs,
            top_logprobs=params.top_logprobs,
        )
    elif mime == "text/x.enum":
        native.append(
            NativeAnnotation(
                source="google", kind="text_enum_mime", value=json.dumps("text/x.enum")
            )
        )
    elif mime:
        losses.append(_unmapped("generationConfig.responseMimeType", "responseMimeType"))
    for field in ("candidateCount", "seed", "presencePenalty", "frequencyPenalty"):
        if field in config:
            losses.append(_unmapped(f"generationConfig.{field}", field))
    for key in config:
        if key not in {
            "temperature",
            "topP",
            "maxTokens",
            "maxOutputTokens",
            "stopSequences",
            "topK",
            "thinkingConfig",
            "responseSchema",
            "responseJsonSchema",
            "responseMimeType",
            "responseLogprobs",
            "logprobs",
            "candidateCount",
            "seed",
            "presencePenalty",
            "frequencyPenalty",
        }:
            losses.append(_unmapped(f"generationConfig.{key}", key))
    return params, native


def _decode_usage(meta: dict[str, Any] | None, losses: list[Loss]) -> Usage:
    if meta is None:
        return Usage()
    if not isinstance(meta, dict):
        raise _GeminiError("gemini: usageMetadata must be an object")

    def count(name: str) -> int | None:
        value = meta.get(name)
        if value is None:
            return None
        if type(value) is not int:
            raise _GeminiError(f"gemini: usageMetadata.{name} must be an integer")
        if value < 0:
            raise _GeminiError(f"gemini: usageMetadata.{name} must be non-negative")
        return value

    prompt_count = count("promptTokenCount")
    candidates_count = count("candidatesTokenCount")
    thoughts_count = count("thoughtsTokenCount")
    cached_count = count("cachedContentTokenCount")
    count("totalTokenCount")
    candidates = candidates_count or 0
    thoughts = thoughts_count or 0
    if candidates > 2**63 - 1 - thoughts:
        raise _GeminiError(
            "gemini: usageMetadata candidatesTokenCount + thoughtsTokenCount exceeds int64"
        )
    usage = Usage(
        input_tokens=prompt_count or 0,
        output_tokens=candidates + thoughts,
        input_tokens_details=(
            InputTokensDetails(cached_tokens=cached_count)
            if cached_count is not None
            else None
        ),
        output_tokens_details=(
            OutputTokensDetails(reasoning_tokens=thoughts)
            if thoughts != 0
            else None
        ),
    )
    try:
        validate_usage(usage)
    except CodecError as exc:
        raise _GeminiError(f"gemini: {exc}") from exc
    for key in meta:
        if key not in {
            "promptTokenCount",
            "candidatesTokenCount",
            "thoughtsTokenCount",
            "cachedContentTokenCount",
            "totalTokenCount",
        }:
            losses.append(_unmapped(f"usageMetadata.{key}", key))
    return usage


def decode_request(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Request, list[Loss]]:
    """Converts a Gemini generateContent request to the IR (face → IR)."""
    document = RawDocument(raw_text) if raw_text else None
    losses: list[Loss] = []
    model_value = wire.get("model", "")
    if not isinstance(model_value, str):
        raise _GeminiError("gemini: model must be a string")
    model = table.map(model_value) if table is not None else model_value

    system: list[SystemBlock] = []
    instruction = wire.get("systemInstruction")
    if instruction is not None:
        instruction = _object(instruction, "systemInstruction")
        role = instruction.get("role", "user")
        if role != "user":
            raise _GeminiError("gemini: systemInstruction role must be user")
        for i, item in enumerate(_array(instruction["parts"], "systemInstruction.parts")):
            part = _object(item, f"systemInstruction.parts[{i}]")
            if "text" not in part:
                raise _GeminiError("gemini: systemInstruction requires text parts")
            system.append(TextBlock(text=_string(part["text"], "text")))
            for key in part:
                if key != "text":
                    losses.append(_unmapped(f"systemInstruction.parts[{i}].{key}", key))
        for key in instruction:
            if key not in {"parts", "role"}:
                losses.append(_unmapped(f"systemInstruction.{key}", key))

    calls = _CallRegistry()
    messages: list[Message] = []
    contents = _array(wire.get("contents", []), "contents")

    for i, item in enumerate(contents):
        content = _object(item, f"contents[{i}]")
        role = content.get("role", "user" if i == 0 else None)
        if role not in ("user", "model"):
            raise _GeminiError(f"gemini: contents[{i}] has an invalid role")
        blocks: list[Any] = []
        parts = _array(content.get("parts", []), f"contents[{i}].parts")
        for j, part_item in enumerate(parts):
            block = _decode_part(
                _object(part_item, f"contents[{i}].parts[{j}]"),
                i,
                j,
                calls,
                losses,
                document,
                ("contents", i, "parts", j),
                role,
            )
            if block is not None:
                blocks.append(block)
        for key in content:
            if key not in {"role", "parts"}:
                losses.append(_unmapped(f"contents[{i}].{key}", key))
        role_name = "assistant" if role == "model" else "user"
        messages.append(Message(role=role_name, content=blocks))
    messages = _merge_tool_result_contents(messages)
    for message in messages:
        if not message.content:
            message.content.append(TextBlock(text=""))
    _order_tool_results(messages)

    tools = _decode_tools(wire.get("tools", []), document, losses)
    tool_choice = _decode_tool_choice(wire["toolConfig"], losses) if "toolConfig" in wire else None

    config = wire.get("generationConfig")
    params, native = _decode_params(config, document, losses)
    if "safetySettings" in wire:
        native.append(
            NativeAnnotation(
                source="google",
                kind="safety_settings",
                value=_raw(document, ("safetySettings",), wire["safetySettings"]),
            )
        )
    for key in wire:
        if key not in {
            "model",
            "contents",
            "systemInstruction",
            "tools",
            "toolConfig",
            "generationConfig",
            "safetySettings",
        }:
            losses.append(_unmapped(key, key))

    has_params = (
        params.temperature is not None
        or params.top_p is not None
        or params.max_tokens is not None
        or params.stop_sequences is not None
        or params.reasoning_effort is not None
        or params.response_format is not None
        or params.logprobs is not None
        or params.top_logprobs is not None
    )
    return (
        Request(
            model=model,
            system=system,
            messages=messages,
            tools=tools or None,
            tool_choice=tool_choice,
            params=params if has_params else None,
            native=tuple(native),
        ),
        losses,
    )


def _order_json_losses(document: RawDocument, losses: list[Loss]) -> None:
    def position(loss: Loss) -> int:
        # A root key can itself contain dots and brackets. Match that literal
        # key before parsing the path, so it cannot steal a nested field's span.
        if loss.path == loss.field:
            literal = (loss.path,)
            return document.key_positions.get(literal, document.tokens.get(literal, (len(document.text),))[0])
        path = parse_path(loss.path)
        if loss.reason != "unsupported-semantic" and loss.field:
            # Peel the full field name before parsing, so a member that itself
            # contains dots or brackets stays one segment.
            suffix = "." + loss.field
            parent = (
                parse_path(loss.path[: -len(suffix)])
                if loss.path.endswith(suffix)
                else path
            )
            field_path = parent + (loss.field,)
            if field_path in document.key_positions:
                return document.key_positions[field_path]
        return document.key_positions.get(path, document.tokens.get(path, (len(document.text),))[0])
    losses.sort(key=position)


def decode_request_json(
    raw_text: str, table: Table | None = None
) -> tuple[Request, list[Loss]]:
    document = RawDocument(raw_text)
    request, losses = decode_request(document.data, document.text, table)
    _order_json_losses(document, losses)
    return request, losses


def decode_response(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Response, list[Loss]]:
    """Converts a Gemini GenerateContentResponse to the IR (face → IR)."""
    response, _, losses = _decode_response(wire, raw_text, table, False)
    return response, losses


def decode_response_with_citations(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Response, list[WebCitation], list[Loss]]:
    """``decode_response`` plus the non-document WebCitation companion (spec/18 N-GM-63–65)."""
    return _decode_response(wire, raw_text, table, True)


def _decode_response(
    wire: dict[str, Any],
    raw_text: str,
    table: Table | None,
    with_citations: bool,
) -> tuple[Response, list[WebCitation], list[Loss]]:
    """Converts a Gemini GenerateContentResponse to the IR (face → IR)."""
    document = RawDocument(raw_text) if raw_text else None
    losses: list[Loss] = []
    response_id = _string(wire.get("responseId", ""), "responseId")
    model_version = _string(wire.get("modelVersion", ""), "modelVersion")
    usage = _decode_usage(wire.get("usageMetadata"), losses)
    candidates = _array(wire.get("candidates", []), "candidates")
    if not candidates:
        feedback = wire.get("promptFeedback")
        if feedback is not None:
            feedback = _object(feedback, "promptFeedback")
            if feedback.get("blockReason"):
                losses.append(
                    Loss(
                        path="promptFeedback.blockReason",
                        field="blockReason",
                        reason=LOSS_DEGRADED,
                        detail="promptFeedback block reason degrades to refusal",
                    )
                )
                for i, rating in enumerate(
                    _array(feedback.get("safetyRatings", []), "safetyRatings")
                ):
                    for key in _object(rating, f"safetyRatings[{i}]"):
                        losses.append(
                            Loss(
                                path=f"promptFeedback.safetyRatings[{i}].{key}",
                                field=key,
                                reason=LOSS_UNMAPPED_FIELD,
                                detail=f"Gemini safety rating field {key} has no IR equivalent",
                            )
                        )
                for key in feedback:
                    if key not in {"blockReason", "safetyRatings"}:
                        losses.append(_unmapped(f"promptFeedback.{key}", key))
                for key in wire:
                    if key not in {
                        "responseId",
                        "modelVersion",
                        "candidates",
                        "promptFeedback",
                        "usageMetadata",
                    }:
                        losses.append(_unmapped(key, key))
                return (
                    Response(
                        id=response_id,
                        model=table.map(model_version) if table is not None else model_version,
                        content=[],
                        stop_reason=STOP_REFUSAL,
                        usage=usage,
                    ),
                    [],
                    losses,
                )
        raise _GeminiError("gemini: response carries no candidates")

    for i in range(1, len(candidates)):
        losses.append(
            Loss(
                path=f"candidates[{i}]",
                field="type",
                reason=LOSS_UNSUPPORTED_SEMANTIC,
                detail="additional candidates are not represented",
            )
        )
    candidate = _object(candidates[0], "candidates[0]")
    _validate_candidate_fields(candidate)
    blocks: list[Any] = []
    part_blocks: list[Any] = []
    part_block_indexes: list[int] = []
    if "content" in candidate:
        content = _object(candidate["content"], "candidates[0].content")
        calls = _CallRegistry()
        for j, item in enumerate(_array(content.get("parts", []), "content.parts")):
            block = _decode_part(
                _object(item, f"candidates[0].content.parts[{j}]"),
                0,
                j,
                calls,
                losses,
                document,
                ("candidates", 0, "content", "parts", j),
                path_prefix=f"candidates[0].content.parts[{j}]",
                in_response=True,
            )
            part_blocks.append(block)
        for block in part_blocks:
            if block is None:
                part_block_indexes.append(-1)
                continue
            last = blocks[-1] if blocks else None
            if (
                isinstance(block, TextBlock)
                and block.text == ""
                and block.signature is not None
                and isinstance(last, TextBlock)
                and last.signature is None
            ):
                blocks[-1] = TextBlock(
                    text=last.text,
                    signature=block.signature,
                    citations=last.citations,
                    logprobs=last.logprobs,
                    native=last.native,
                )
                part_block_indexes.append(len(blocks) - 1)
            else:
                part_block_indexes.append(len(blocks))
                blocks.append(block)
        for key in content:
            if key not in {"role", "parts"}:
                losses.append(_unmapped(f"candidates[0].content.{key}", key))
    finish = candidate.get("finishReason")
    if not isinstance(finish, str) or not finish:
        raise _GeminiError("gemini: response candidate has no finishReason")
    has_call = any(isinstance(b, ToolUseBlock) for b in blocks)
    if finish == "STOP":
        stop = STOP_TOOL_USE if has_call else STOP_END_TURN
    elif finish == "MAX_TOKENS":
        stop = STOP_MAX_TOKENS
    elif finish in FILTER_FINISH_REASONS or finish.startswith("IMAGE_"):
        stop = STOP_REFUSAL
        losses.append(
            Loss(
                path="candidates[0].finishReason",
                field="finishReason",
                reason=LOSS_DEGRADED,
                detail=f"filtered finish reason {finish} has no IR equivalent",
            )
        )
    else:
        stop = STOP_OTHER
        losses.append(
            Loss(
                path="candidates[0].finishReason",
                field="finishReason",
                reason=LOSS_UNMAPPED_VALUE,
                detail=f"unmapped finish reason {finish}",
            )
        )
    for key in candidate:
        if key in {"index", "content", "finishReason"}:
            continue
        if with_citations and key in {"citationMetadata", "groundingMetadata"}:
            continue
        value = candidate[key]
        if key in {"finishMessage", "continuationToken"} and (value is None or value == ""):
            continue
        if key in {"avgLogprobs", "tokenCount"} and value is None:
            continue
        losses.append(
            Loss(
                path=f"candidates[0].{key}",
                field=key,
                reason=LOSS_UNMAPPED_FIELD,
                detail=f"Gemini candidate field {key} has no IR equivalent",
            )
        )
    citations: list[WebCitation] = []
    if with_citations and (
        "groundingMetadata" in candidate or "citationMetadata" in candidate
    ):
        parts: list[CitationPart] = []
        # N-GM-64 verifies against the part's own text: an empty signed part
        # merged by N-GM-26 keeps its empty text, so a range inside it reports
        # L31; BlockIndex still names the final IR TextBlock.
        for j, block in enumerate(part_blocks):
            block_index = part_block_indexes[j]
            if block_index >= 0 and isinstance(block, TextBlock):
                parts.append(
                    CitationPart(
                        block_index=block_index,
                        text=block.text,
                        is_text=True,
                    )
                )
            else:
                parts.append(
                    CitationPart(block_index=-1, text="", is_text=False)
                )
        doc = PendingCitationMetadata(
            grounding=(
                candidate["groundingMetadata"]
                if "groundingMetadata" in candidate
                else ABSENT
            ),
            citation=(
                candidate["citationMetadata"]
                if "citationMetadata" in candidate
                else ABSENT
            ),
        )
        citations, metadata_losses = extract_web_citations([doc], parts)
        losses.extend(metadata_losses)
    for key in wire:
        if key not in {
            "responseId",
            "modelVersion",
            "candidates",
            "promptFeedback",
            "usageMetadata",
        }:
            losses.append(_unmapped(key, key))
    return (
        Response(
            id=response_id,
            model=table.map(model_version) if table is not None else model_version,
            content=blocks,
            stop_reason=stop,
            usage=usage,
        ),
        citations,
        losses,
    )


def decode_response_json(
    raw_text: str, table: Table | None = None
) -> tuple[Response, list[Loss]]:
    document = RawDocument(raw_text)
    response, losses = decode_response(document.data, document.text, table)
    _order_json_losses(document, losses)
    return response, losses


def decode_response_json_with_citations(
    raw_text: str, table: Table | None = None
) -> tuple[Response, list[WebCitation], list[Loss]]:
    document = RawDocument(raw_text)
    response, citations, losses = _decode_response(
        document.data, document.text, table, True
    )
    _order_json_losses(document, losses)
    return response, citations, losses


def decode_response_with_signature_bindings(
    wire: dict[str, Any], raw_text: str = "", table: Table | None = None
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response`` plus the native GenerateContent signature bindings."""
    response, losses = decode_response(wire, raw_text, table)
    bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_GENERATE_CONTENT)
    return response, bindings, losses


def decode_response_json_with_signature_bindings(
    raw_text: str, table: Table | None = None
) -> tuple[Response, list[SignatureBinding], list[Loss]]:
    """``decode_response_json`` plus the native GenerateContent signature bindings."""
    response, losses = decode_response_json(raw_text, table)
    bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_GENERATE_CONTENT)
    return response, bindings, losses
