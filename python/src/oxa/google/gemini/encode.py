"""IR → Gemini encode (spec/18 §4, §6)."""

from __future__ import annotations

import json
from collections.abc import Sequence
from typing import Any

from oxa._wire import RawJSONObject
from oxa.google.gemini.decode import DEFAULT_TOOL_ID_PREFIX, _function_response_text
from oxa.ir import (
    COMPACTION_ITEM_LOSS_DETAIL,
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
    Block,
    DocumentBlock,
    AudioBlock,
    ImageBlock,
    Loss,
    Message,
    RefusalBlock,
    Request,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    Response,
    ResponseFormatJsonSchema,
    SignatureBinding,
    SignatureGate,
    SignatureOrigin,
    SignatureRef,
    TextBlock,
    ThinkingBlock,
    Tool,
    ToolResultBlock,
    ToolUseBlock,
    Terminal,
    classify_tool_calls,
    terminal_not_encodable_loss,
    validate_terminal,
    validate_audio_source_value,
    request_signature_ref,
)
from oxa.ir.native import (
    CodecError,
    NATIVE_KIND_RESUMPTION,
    RESUMPTION_LOSS_DETAIL,
    audio_native_omission_losses,
    validate_native_request,
)
from oxa.ir import checked_request_gate, resolve_signature
from oxa.ir.standard_fields import (
    cache_write_usage_omissions,
    phase_omissions,
    thinking_kind_omissions,
    validate_block_standard_fields,
    validate_usage,
)
from oxa.modelmap import Table


class GeminiEncodeError(ValueError):
    """Structural encode error."""

    def __init__(self, message: str) -> None:
        super().__init__(f"gemini: {message}")


def _fail(message: str) -> Any:
    raise GeminiEncodeError(message)


def _foreign_native_losses(native: Any, loc: str) -> list[Any]:
    """Reports non-Google annotations omitted on a retained block host."""
    return [
        _unmapped(f"{loc}.native.{ann.kind}", ann.kind)
        for ann in (native or ())
        if ann.source != "google"
    ]


def _loss(path: str, field: str, reason: str, detail: str) -> Any:
    from oxa.ir import Loss

    return Loss(path=path, field=field, reason=reason, detail=detail)


def _unmapped(path: str, field: str) -> Any:
    return _loss(path, field, LOSS_UNMAPPED_FIELD, f"Gemini {field} has no IR equivalent")


class _RawObject(RawJSONObject):
    """An ordinary object that carries its original JSON token for the JSON encoder."""

    def __init__(self, value: dict[str, Any], raw: str) -> None:
        from oxa._wire import RawJSONObject

        try:
            RawJSONObject.__init__(self, raw)
        except ValueError as exc:
            _fail(str(exc))
        self.clear()
        self.update(value)


def _dump_wire(value: Any, *, verbatim: bool = False) -> str:
    """Serialize the wire document via the shared raw-preserving serializer."""
    from oxa._wire import dump_json

    try:
        return dump_json(value, verbatim=verbatim)
    except ValueError as exc:
        _fail(str(exc))


def _parse_object(text: str, what: str) -> dict[str, Any]:
    from oxa._wire import _reject_constant

    try:
        value = json.loads(text, parse_constant=_reject_constant)
    except (json.JSONDecodeError, ValueError) as exc:
        raise GeminiEncodeError(f"{what}: {exc}") from exc
    if not isinstance(value, dict):
        raise GeminiEncodeError(f"{what} must be a JSON object")
    return value


def _validate_audio_source(source: Any, loc: str) -> None:
    error = validate_audio_source_value(source)
    if error is not None:
        _fail(f"{loc}: {error}")


def _gate_signature(
    gate: SignatureGate | None,
    refs: Sequence[SignatureRef] | None,
    index: int,
    block: TextBlock | ThinkingBlock | ToolUseBlock,
    loc: str,
    losses: list[Any],
) -> str | None:
    """Resolves a signature host through the request gate.

    Without a gate the original signature wins; under a gate the returned
    value is authoritative — an omitted signature stays omitted.
    """
    if gate is None:
        return block.signature
    if refs is None or index >= len(refs):
        raise GeminiEncodeError("gemini: missing original signature position")
    try:
        resolved, _rejected = resolve_signature(gate, refs[index], block, loc, losses)
    except ValueError as error:
        raise GeminiEncodeError(str(error)) from error
    return resolved if resolved else None


def _encode_parts(
    blocks: list[Block],
    path: str,
    calls: dict[str, tuple[str, bool]],
    saw_call: list[bool],
    losses: list[Any],
    allow_audio: bool = False,
    original_paths: list[str] | None = None,
    signature_gate: SignatureGate | None = None,
    signature_refs: Sequence[SignatureRef] | None = None,
) -> list[dict[str, Any]]:
    parts: list[dict[str, Any]] = []
    for i, block in enumerate(blocks):
        loc = original_paths[i] if original_paths is not None else f"{path}[{i}]"
        validate_block_standard_fields(block, loc)
        if isinstance(block, TextBlock):
            signature = _gate_signature(
                signature_gate, signature_refs, i, block, loc, losses
            )
            if (
                len(blocks) > 1
                and block.text == ""
                and not signature
                and not block.citations
                and not block.native
            ):
                continue
            if block.citations:
                losses.append(
                    _loss(
                        f"{loc}.citations",
                        "citations",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Gemini has no text citations field",
                    )
                )
            losses.extend(phase_omissions(f"{loc}.phase", block.phase))
            for ann in block.native:
                losses.append(_unmapped(f"{loc}.native.{ann.kind}", ann.kind))
            part: dict[str, Any] = {"text": block.text}
            if signature is not None:
                part["thoughtSignature"] = signature
            parts.append(part)
        elif isinstance(block, ThinkingBlock):
            losses.extend(_foreign_native_losses(block.native, loc))
            losses.extend(thinking_kind_omissions(f"{loc}.kind", block.kind))
            signature = _gate_signature(
                signature_gate, signature_refs, i, block, loc, losses
            )
            part = {"text": block.thinking, "thought": True}
            if signature is not None:
                part["thoughtSignature"] = signature
            parts.append(part)
        elif isinstance(block, AudioBlock):
            _validate_audio_source(block.source, loc)
            if not allow_audio:
                losses.append(
                    _loss(
                        loc,
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "audio input has no representation on the target face",
                    )
                )
            elif block.source.type == "inline":
                parts.append(
                    {
                        "inlineData": {
                            "mimeType": block.source.media_type,
                            "data": block.source.data,
                        }
                    }
                )
                losses.extend(audio_native_omission_losses(block, loc, "gemini"))
            elif (
                block.source.provider == "google"
                and block.source.reference_type == "file_uri"
            ):
                parts.append(
                    {
                        "fileData": {
                            "mimeType": block.source.media_type,
                            "fileUri": block.source.value,
                        }
                    }
                )
                losses.extend(audio_native_omission_losses(block, loc, "gemini"))
            else:
                losses.append(
                    _loss(
                        loc,
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "audio input has no representation on the target face",
                    )
                )
        elif isinstance(block, ImageBlock):
            mime = block.media_type or ""
            if block.data is not None:
                parts.append({"inlineData": {"mimeType": mime, "data": block.data}})
            elif block.url is not None and mime:
                parts.append({"fileData": {"mimeType": mime, "fileUri": block.url}})
            elif block.url is not None:
                losses.append(
                    _loss(
                        loc,
                        "media_type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Gemini image URLs require a media type",
                    )
                )
            else:
                _fail(f"{loc} image carries neither data nor url")
            if block.data is not None or (block.url is not None and mime):
                losses.extend(_foreign_native_losses(block.native, loc))
        elif isinstance(block, DocumentBlock):
            if block.file_id is not None or (
                block.media_type is not None and block.media_type != "application/pdf"
            ):
                _fail(f"{loc} document must be an inline or URL PDF")
            if block.data is not None:
                parts.append(
                    {
                        "inlineData": {
                            "mimeType": "application/pdf",
                            "data": block.data,
                        }
                    }
                )
            elif block.url is not None:
                parts.append(
                    {"fileData": {"mimeType": "application/pdf", "fileUri": block.url}}
                )
            else:
                _fail(f"{loc} document carries neither data nor url")
            losses.extend(_foreign_native_losses(block.native, loc))
        elif isinstance(block, ToolUseBlock):
            if not block.id or not block.name:
                _fail(f"gemini: {loc} functionCall requires non-empty id and name")
            losses.extend(_foreign_native_losses(block.native, loc))
            if not saw_call[0] and not block.signature:
                losses.append(
                    _loss(
                        loc,
                        "signature",
                        LOSS_DEGRADED,
                        "function call history carries no thought signature",
                    )
                )
            saw_call[0] = True
            signature = _gate_signature(
                signature_gate, signature_refs, i, block, loc, losses
            )
            args = _parse_object(block.input, f"{loc} functionCall args")
            call: dict[str, Any] = {"name": block.name, "args": _RawObject(args, block.input)}
            if not block.id.startswith(DEFAULT_TOOL_ID_PREFIX):
                call["id"] = block.id
            part = {"functionCall": call}
            if signature is not None:
                part["thoughtSignature"] = signature
            parts.append(part)
        elif isinstance(block, ToolResultBlock):
            call = calls.get(block.tool_use_id)
            if call is None:
                _fail(f"{loc} tool result id {block.tool_use_id!r} has no matching call")
            key = "error" if block.is_error else "output"
            response: dict[str, Any]
            children: list[dict[str, Any]] | None = None
            if len(block.content) == 1 and isinstance(block.content[0], TextBlock):
                losses.extend(_foreign_native_losses(block.content[0].native, f"{loc}.content[0]"))
                losses.extend(
                    phase_omissions(
                        f"{loc}.content[0].phase", block.content[0].phase
                    )
                )
                text = block.content[0].text
                restored: dict[str, Any] | None = None
                for ann in block.native:
                    if ann.source == "google" and ann.kind == "function_response":
                        parsed = _parse_object(ann.value, "function_response annotation")
                        projected, is_error = _function_response_text(parsed, ann.value)
                        if projected == text and is_error == bool(block.is_error):
                            restored = _RawObject(parsed, ann.value)
                        break
                response = restored if restored is not None else {key: text}
            else:
                response = {key: ""}
                children = _encode_parts(block.content, f"{loc}.content", calls, [False], losses, True)
            losses.extend(_foreign_native_losses(block.native, loc))
            function_response: dict[str, Any] = {"name": call[0], "response": response}
            if call[1]:
                function_response["id"] = block.tool_use_id
            if children is not None:
                function_response["parts"] = children
            parts.append({"functionResponse": function_response})
        elif isinstance(block, RefusalBlock):
            losses.append(
                _loss(
                    loc,
                    "type",
                    LOSS_DEGRADED,
                    "refusal content is rendered as text",
                )
            )
            losses.extend(phase_omissions(f"{loc}.phase", block.phase))
            parts.append({"text": block.refusal})
        elif getattr(block, "type", "") == "compaction":
            losses.append(
                _loss(
                    loc,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic compaction block cannot be represented on the target face",
                )
            )
        elif getattr(block, "type", "") == "compaction_item":
            losses.append(_loss(loc, "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL))
        else:
            losses.append(
                _loss(
                    loc,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Gemini has no equivalent for this block",
                )
            )
    return parts


def _has_tool_result(blocks: list[Block]) -> bool:
    return any(isinstance(block, ToolResultBlock) for block in blocks)


def _merge_same_role(
    messages: list[Message],
) -> list[tuple[Message, list[str], list[SignatureRef]]]:
    out: list[tuple[Message, list[str], list[SignatureRef]]] = []
    for i, message in enumerate(messages):
        paths = [f"messages[{i}].content[{j}]" for j in range(len(message.content))]
        refs = [request_signature_ref(i, j) for j in range(len(message.content))]
        if (
            out
            and out[-1][0].role == message.role
            and not (out[-1][0].role == "user" and _has_tool_result(out[-1][0].content))
        ):
            previous, previous_paths, previous_refs = out[-1]
            merged = Message(role=previous.role, content=[*previous.content, *message.content])
            out[-1] = (merged, [*previous_paths, *paths], [*previous_refs, *refs])
        else:
            out.append((message, paths, refs))
    return out


def _index_calls(req: Request) -> dict[str, tuple[str, bool]]:
    calls: dict[str, tuple[str, bool]] = {}
    for message in req.messages:
        for block in message.content:
            if not isinstance(block, ToolUseBlock):
                continue
            if block.id in calls:
                _fail(f"duplicate tool-use id {block.id!r}")
            calls[block.id] = (
                block.name,
                not block.id.startswith(DEFAULT_TOOL_ID_PREFIX),
            )
    return calls


def _encode_tools(
    tools: list[Tool], losses: list[Any], hosts: dict[int, str] | None = None
) -> list[dict[str, Any]]:
    """hosts, when set, names the strict-schema host of each function tool
    (spec/24 N-SC-9) and decides between parameters and parametersJsonSchema."""
    out: list[dict[str, Any]] = []
    for i, tool in enumerate(tools):
        path = f"tools[{i}]"
        if tool.type == "native":
            if tool.source != "google":
                losses.append(
                    _loss(
                        path,
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        f"native tool {json.dumps(tool.name)} from {json.dumps(tool.source)}"
                        " cannot be represented by the target protocol",
                    )
                )
                continue
            definition = _parse_object(tool.definition or "", f"{path} google definition")
            if len(definition) != 1 or tool.name not in definition:
                _fail(f"{path} google definition is not a one-member object")
            out.append({tool.name: definition[tool.name]})
        elif tool.type in ("", "function"):
            schema_key = "parameters"
            for ann in tool.native:
                if ann.source == "google" and ann.kind == "function_parameters":
                    parsed = json.loads(ann.value)
                    if parsed not in ("parameters", "parametersJsonSchema"):
                        _fail(f"{path} invalid function parameters annotation")
                    schema_key = parsed
                    break
            # spec/24 N-SC-9: the planned host wins over the source annotation.
            if hosts is not None and i in hosts:
                schema_key = (
                    "parameters" if hosts[i] == "gemini-schema" else "parametersJsonSchema"
                )
            declaration: dict[str, Any] = {"name": tool.name}
            if tool.description is not None:
                declaration["description"] = tool.description
            declaration[schema_key] = tool.input_schema if tool.input_schema is not None else {}
            has_response = False
            has_response_json = False
            for ann in tool.native:
                if ann.source != "google":
                    losses.append(_unmapped(f"{path}.native.{ann.kind}", ann.kind))
                    continue
                if ann.kind == "response_schema":
                    has_response = True
                    declaration["response"] = _RawObject(json.loads(ann.value), ann.value)
                elif ann.kind == "response_json_schema":
                    has_response_json = True
                    declaration["responseJsonSchema"] = _RawObject(
                        json.loads(ann.value), ann.value
                    )
            if has_response and has_response_json:
                _fail(f"{path} has both response_schema and response_json_schema annotations")
            if tool.strict is not None:
                losses.append(
                    _loss(
                        f"{path}.strict",
                        "strict",
                        LOSS_UNMAPPED_FIELD,
                        "Gemini has no strict field",
                    )
                )
            out.append({"functionDeclarations": [declaration]})
        else:
            losses.append(
                _loss(
                    path,
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Gemini has no custom tool representation",
                )
            )
    return out


def _response_schema_dialect(req: Request) -> str | None:
    """N-GM-29: the single request-level response schema dialect annotation."""
    dialect: str | None = None
    for ann in req.native:
        if ann.source != "google" or ann.kind not in (
            "response_schema",
            "response_json_schema",
        ):
            continue
        if dialect is not None:
            _fail("responseSchema and responseJsonSchema are mutually exclusive")
        dialect = ann.kind
    return dialect


def _tool_choice_dropped(req: Request) -> bool:
    """N-GM-24: whether a named tool choice references a tool Gemini drops."""
    choice = req.tool_choice
    assert choice is not None
    kind = choice.tool_type or "function"
    tools = req.tools or []
    if kind == "function":
        return not any(
            tool.name == choice.name and tool.type in ("", "function")
            for tool in tools
        )
    if kind == "native":
        return not any(
            tool.name == choice.name
            and tool.type == "native"
            and tool.source == "google"
            for tool in tools
        )
    return True


def _encode_params(
    req: Request,
    native: dict[str, str],
    losses: list[Any],
    response_format_host: str | None = None,
) -> dict[str, Any] | None:
    params = req.params
    generation: dict[str, Any] = {}
    schema_value: Any = None
    dialect = _response_schema_dialect(req)
    # spec/24 N-SC-9: a strict plan names the response schema host outright.
    response_host = response_format_host if response_format_host is not None else ""
    if params is not None:
        if params.stop_sequences is not None and len(params.stop_sequences) > 5:
            _fail("at most five stop sequences are supported")
        if params.temperature is not None:
            generation["temperature"] = params.temperature
        if params.top_p is not None:
            generation["topP"] = params.top_p
        if params.max_tokens is not None:
            generation["maxOutputTokens"] = params.max_tokens
        if params.stop_sequences is not None:
            generation["stopSequences"] = list(params.stop_sequences)
        if params.logprobs is not None:
            generation["responseLogprobs"] = params.logprobs
        if params.top_logprobs is not None:
            generation["logprobs"] = params.top_logprobs
        if params.verbosity is not None:
            losses.append(
                _loss(
                    "params.verbosity",
                    "verbosity",
                    LOSS_UNMAPPED_FIELD,
                    "Gemini has no verbosity field",
                )
            )
        effort = params.reasoning_effort
        thinking: dict[str, Any] = {}
        # A reasoning effort a thinking budget projected is restored as that
        # budget below, not as a thinkingLevel (N-NAT-3 §3.1).
        effort_from_budget = any(
            ann.source == "google"
            and ann.kind == "thinking_budget"
            and ann.projection is not None
            and ann.projection.origin == "budget"
            and ann.projection.effort == effort
            for ann in req.native
        )
        if effort is not None and not effort_from_budget:
            if effort == "max":
                thinking["thinkingLevel"] = "XHIGH"
                losses.append(
                    _loss(
                        "params.reasoning_effort",
                        "reasoning_effort",
                        LOSS_DEGRADED,
                        "IR max reasoning effort degrades to XHIGH",
                    )
                )
            else:
                thinking["thinkingLevel"] = effort.upper()
        if "thinking_include_thoughts" in native:
            thinking["includeThoughts"] = json.loads(native["thinking_include_thoughts"])
        if "thinking_budget" in native:
            if thinking.get("thinkingLevel"):
                losses.append(
                    _loss(
                        "params.reasoning_effort",
                        "thinking_budget",
                        LOSS_UNMAPPED_FIELD,
                        "thinking budget has no field when a thinking level is set",
                    )
                )
            else:
                thinking["thinkingBudget"] = json.loads(native["thinking_budget"])
        if thinking:
            generation["thinkingConfig"] = thinking
        format = params.response_format
        if format is not None:
            if format.type == "text":
                generation["responseMimeType"] = "text/plain"
            elif format.type == "json_object":
                generation["responseMimeType"] = "application/json"
            elif isinstance(format, ResponseFormatJsonSchema):
                generation["responseMimeType"] = "application/json"
                schema_text = format.schema_raw
                if schema_text is not None and json.loads(schema_text) != format.schema:
                    _fail("response schema source no longer matches its value")
                schema = (
                    _RawObject(json.loads(schema_text), schema_text)
                    if schema_text is not None
                    else format.schema
                )
                schema_value = schema
                openapi_schema = (
                    response_host == "gemini-schema"
                    if response_host
                    else dialect == "response_schema"
                )
                if openapi_schema:
                    generation["responseSchema"] = schema
                else:
                    generation["responseJsonSchema"] = schema
                if getattr(format, "name", ""):
                    losses.append(
                        _loss(
                            "params.response_format.name",
                            "name",
                            LOSS_UNMAPPED_FIELD,
                            "Gemini has no response format name field",
                        )
                    )
                if getattr(format, "description", None) is not None:
                    losses.append(
                        _loss(
                            "params.response_format.description",
                            "description",
                            LOSS_UNMAPPED_FIELD,
                            "Gemini has no response format description field",
                        )
                    )
                if getattr(format, "strict", None) is not None:
                    losses.append(
                        _loss(
                            "params.response_format.strict",
                            "strict",
                            LOSS_UNMAPPED_FIELD,
                            "Gemini has no strict field",
                        )
                    )
    if req.metadata:
        losses.append(
            _loss(
                "metadata",
                "metadata",
                LOSS_UNMAPPED_FIELD,
                "Gemini has no metadata field",
            )
        )
    for index, ann in enumerate(req.native):
        if ann.source == "anthropic" and ann.kind == NATIVE_KIND_RESUMPTION:
            losses.append(
                _loss(
                    f"native[{index}]",
                    ann.omission.field if ann.omission and ann.omission.field else "resumption",
                    ann.omission.reason if ann.omission and ann.omission.reason else LOSS_UNSUPPORTED_SEMANTIC,
                    ann.omission.detail if ann.omission and ann.omission.detail else RESUMPTION_LOSS_DETAIL,
                )
            )
            continue
        if ann.source != "google":
            continue
        if ann.kind == "top_k":
            generation["topK"] = json.loads(ann.value)
        elif ann.kind in {"response_schema", "response_json_schema"}:
            # The dialect selected the member when the schema was written.
            continue
        elif ann.kind == "text_enum_mime":
            # The MIME only restores a json_schema projection.
            if schema_value is None:
                continue
            generation["responseMimeType"] = json.loads(ann.value)
        elif ann.kind in {
            "safety_settings",
            "thinking_level",
            "response_mime_type",
            "thinking_include_thoughts",
            "thinking_budget",
        }:
            continue
        else:
            losses.append(_unmapped(f"native.{ann.kind}", ann.kind))
    return generation or None


def _build_signature_gate(
    req: Request,
    signature_bindings: Sequence[SignatureBinding] | None,
    expected_signature_origin: SignatureOrigin | None,
) -> SignatureGate | None:
    try:
        return checked_request_gate(
            req,
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "gemini",
            signature_bindings,
            expected_signature_origin,
        )
    except ValueError as error:
        raise GeminiEncodeError(str(error)) from error


def encode_request_strict_schema(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[dict[str, Any] | None, list[Any]]:
    """encode_request with strict schema handling (spec/24 N-SC-2).

    Each schema selects the host the plan chose for it (N-SC-9). A refusal
    returns no request and only its refusal losses.
    """
    from oxa.ir.schema_dialect import (
        SCHEMA_TARGET_GEMINI,
        StrictOptions,
        plan_strict_request,
        response_format_host,
        tool_host,
    )

    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    _encode_request(req, table, None, None, gate)
    plan = plan_strict_request(req, SCHEMA_TARGET_GEMINI, StrictOptions(
        response_format_name_required=False,
    ))
    if plan.request is None:
        return None, list(plan.losses)
    hosts = {
        index: tool_host(plan, index)
        for index in range(len(plan.request.tools or []))
        if tool_host(plan, index)
    }
    return _encode_request(
        plan.request, table, hosts, response_format_host(plan), gate
    )


def encode_request_json_strict_schema(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[str | None, list[Any]]:
    """[`encode_request_strict_schema`] rendered to JSON text. Each schema is
    written on the host the plan chose, and every verified schema source keeps
    its bytes on the document (N-SC-13)."""
    wire, losses = encode_request_strict_schema(
        req,
        table,
        signature_bindings=signature_bindings,
        expected_signature_origin=expected_signature_origin,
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
) -> tuple[dict[str, Any] | None, list[Any]]:
    """Converts an IR request to a Gemini generateContent body (IR → face).

    strict_schema selects the spec/24 entry point, which may refuse the
    request and return no document.
    """
    if strict_schema:
        return encode_request_strict_schema(
            req,
            table,
            signature_bindings=signature_bindings,
            expected_signature_origin=expected_signature_origin,
        )
    gate = _build_signature_gate(
        req, signature_bindings, expected_signature_origin
    )
    return _encode_request(req, table, None, None, gate)


def _encode_request(
    req: Request,
    table: Table | None,
    tool_hosts: dict[int, str] | None,
    response_host: str | None,
    signature_gate: SignatureGate | None = None,
) -> tuple[dict[str, Any], list[Any]]:
    """Converts an IR request to a Gemini generateContent body (IR → face)."""
    from oxa.ir.tool_result_status import has_running_tool_results

    if has_running_tool_results(req):
        _fail('async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)')
    try:
        validate_native_request(req)
    except Exception as exc:
        raise GeminiEncodeError(str(exc)) from exc
    from oxa.ir.codec import validate_tool_availability

    validate_tool_availability(req)
    losses: list[Any] = []
    for index, _item in enumerate(req.compaction_items):
        losses.append(_loss(f"compaction_items[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL))
    for index, group in enumerate(req.tool_change_groups):
        if not group.parts:
            losses.append(_loss(f"tool_change_groups[{index}]", "tools", LOSS_UNSUPPORTED_SEMANTIC, "empty positional tool group cannot be represented on the target face"))
        for part_index, part in enumerate(group.parts):
            is_text = part.type == "text"
            losses.append(_loss(
                f"tool_change_groups[{index}].parts[{part_index}]",
                "type" if is_text else "op",
                LOSS_UNSUPPORTED_SEMANTIC,
                "positional system text has no equivalent on the target face" if is_text else "positional tool availability change cannot be represented on the target face",
            ))
    calls = _index_calls(req)
    contents: list[dict[str, Any]] = []
    for message, paths, refs in _merge_same_role(req.messages):
        role = "model" if message.role == "assistant" else "user"
        parts = _encode_parts(
            message.content,
            "",
            calls,
            [False],
            losses,
            message.role != "assistant",
            paths,
            signature_gate,
            refs,
        )
        contents.append({"role": role, "parts": parts})

    out: dict[str, Any] = {"contents": contents}
    if req.system:
        system_parts: list[dict[str, Any]] = []
        for i, block in enumerate(req.system):
            system_parts.append({"text": block.text})
            if block.role and block.role != "user":
                losses.append(
                    _loss(
                        f"system[{i}]",
                        "role",
                        LOSS_DEGRADED,
                        "Gemini has no developer system tier",
                    )
                )
            for ann in block.native:
                if ann.source != "google":
                    losses.append(_unmapped(f"system[{i}].native.{ann.kind}", ann.kind))
        out["systemInstruction"] = {"parts": system_parts}

    tools = _encode_tools(req.tools or [], losses, tool_hosts)
    if tools:
        out["tools"] = tools

    if req.tool_choice is not None:
        choice = req.tool_choice
        if choice.disable_parallel is not None:
            losses.append(
                _loss(
                    "tool_choice.disable_parallel",
                    "disable_parallel",
                    LOSS_UNMAPPED_FIELD,
                    "Gemini has no parallel tool switch",
                )
            )
        if choice.mode == "tool" and not choice.name:
            _fail("tool choice requires a function name")
        if choice.mode == "tool" and _tool_choice_dropped(req):
            # N-GM-24: a choice naming a dropped tool is omitted, not widened.
            losses.append(
                _loss(
                    "tool_choice",
                    "tool_choice",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Gemini tool choice names a dropped tool",
                )
            )
        else:
            mode = {
                "auto": "AUTO",
                "none": "NONE",
                "any": "ANY",
                "tool": "ANY",
            }[choice.mode]
            config: dict[str, Any] = {"mode": mode}
            if choice.mode == "tool":
                config["allowedFunctionNames"] = [choice.name]
            out["toolConfig"] = {"functionCallingConfig": config}

    native = {
        ann.kind: ann.value
        for ann in req.native
        if ann.source == "google"
    }
    generation = _encode_params(req, native, losses, response_host)
    if generation is not None:
        out["generationConfig"] = generation
    if "safety_settings" in native:
        out["safetySettings"] = json.loads(native["safety_settings"])
    return out, losses


def encode_request_json(
    req: Request,
    table: Table | None = None,
    *,
    signature_bindings: Sequence[SignatureBinding] | None = None,
    expected_signature_origin: SignatureOrigin | None = None,
) -> tuple[str, list[Any]]:
    """Render a request as JSON while preserving opaque payload text.

    A tool schema keeps the serialization released in v4.0.0 — the parsed
    value — and the strict entry is the one that writes arrived bytes
    (spec/24 §13, N-SC-13).
    """
    wire, losses = encode_request(
        req,
        table,
        signature_bindings=signature_bindings,
        expected_signature_origin=expected_signature_origin,
    )
    return _dump_wire(wire), losses


def encode_response_json(resp: Response, table: Table | None = None) -> tuple[str, list[Any]]:
    """Render a response as JSON while preserving opaque payload text."""
    wire, losses = encode_response(resp, table)
    return _dump_wire(wire), losses


def _encode_usage(usage: Any) -> tuple[dict[str, Any], list[Loss]]:
    try:
        validate_usage(usage)
    except CodecError as exc:
        raise GeminiEncodeError(str(exc)) from exc
    reasoning = (
        usage.output_tokens_details.reasoning_tokens
        if usage.output_tokens_details is not None
        else 0
    )
    candidates = usage.output_tokens - reasoning
    if candidates < 0:
        _fail("reasoning tokens exceed output tokens")
    if usage.input_tokens > 2**63 - 1 - usage.output_tokens:
        _fail("usage total exceeds int64")
    usage_metadata: dict[str, Any] = {
        "promptTokenCount": usage.input_tokens,
        "candidatesTokenCount": candidates,
        "totalTokenCount": usage.input_tokens + usage.output_tokens,
    }
    if reasoning != 0:
        usage_metadata["thoughtsTokenCount"] = reasoning
    if usage.input_tokens_details is not None:
        usage_metadata["cachedContentTokenCount"] = (
            usage.input_tokens_details.cached_tokens
        )
    return usage_metadata, cache_write_usage_omissions(usage)


def encode_response(resp: Response, table: Table | None = None) -> tuple[dict[str, Any], list[Any]]:
    """Converts an IR response to a Gemini GenerateContentResponse (IR → face)."""
    losses: list[Any] = []
    parts = _encode_parts(resp.content, "content", {}, [False], losses)
    if resp.stop_reason in (STOP_END_TURN, STOP_TOOL_USE):
        finish = "STOP"
    elif resp.stop_reason == STOP_MAX_TOKENS:
        finish = "MAX_TOKENS"
    elif resp.stop_reason == STOP_REFUSAL:
        finish = "SAFETY"
    elif resp.stop_reason == STOP_STOP_SEQUENCE:
        finish = "STOP"
        losses.append(
            _loss(
                "stop_reason",
                "stop_reason",
                LOSS_UNMAPPED_VALUE,
                "Gemini has no stop sequence name",
            )
        )
    elif resp.stop_reason == STOP_OTHER:
        _fail("unsupported stop reason")
    else:
        _fail(f"unsupported stop reason {resp.stop_reason!r}")
    usage_metadata, usage_losses = _encode_usage(resp.usage)
    losses.extend(usage_losses)
    if resp.resumption is not None:
        losses.append(
            _loss(
                "stop_details.resumption",
                "resumption",
                LOSS_UNSUPPORTED_SEMANTIC,
                RESUMPTION_LOSS_DETAIL,
            )
        )
    return (
        {
            "responseId": resp.id,
            "modelVersion": table.map(resp.model) if table is not None else resp.model,
            "candidates": [
                {
                    "index": 0,
                    "content": {"role": "model", "parts": parts},
                    "finishReason": finish,
                }
            ],
            "usageMetadata": usage_metadata,
        },
        losses,
    )


def encode_response_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[dict[str, Any] | None, list[Any]]:
    """``encode_response`` with a native terminal companion (spec/18, spec/22).

    Gemini GenerateContent represents only ``completed``, ``requires_action``
    (ordinary ``tool_use`` only), and ``refusal`` here; other categories are
    refused with one loss.
    """
    validate_terminal(terminal, resp.stop_reason)
    try:
        validate_usage(resp.usage)
    except ValueError as exc:
        raise GeminiEncodeError(str(exc)) from exc
    category = terminal.category
    if category in ("completed", "refusal"):
        return encode_response(resp, table)
    if category == "requires_action":
        presence = classify_tool_calls(resp.content)
        if not presence.any:
            raise GeminiEncodeError(
                "gemini: requires_action terminal has no tool call block"
            )
        if not presence.function:
            return None, [terminal_not_encodable_loss(terminal)]
        return encode_response(resp, table)
    return None, [terminal_not_encodable_loss(terminal)]


def encode_response_json_with_terminal(
    resp: Response, terminal: Terminal, table: Table | None = None
) -> tuple[str | None, list[Any]]:
    """``encode_response_json`` with a native terminal companion (spec/22)."""
    wire, losses = encode_response_with_terminal(resp, terminal, table)
    if wire is None:
        return None, losses
    return _dump_wire(wire), losses
