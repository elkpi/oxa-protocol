"""Native request options preservation and omission loss calculation (spec/15)."""

from __future__ import annotations

import enum
import json
from dataclasses import dataclass
from functools import lru_cache
from typing import Any, Sequence

from oxa.ir.constants import (
    BLOCK_TYPE_AUDIO,
    BLOCK_TYPE_CUSTOM_TOOL_RESULT,
    BLOCK_TYPE_DOCUMENT,
    BLOCK_TYPE_REDACTED_THINKING,
    BLOCK_TYPE_TOOL_REFERENCE,
    BLOCK_TYPE_TOOL_RESULT,
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    ROLE_USER,
    ReasoningEffort,
)
from oxa.ir.loss import Loss

NATIVE_SOURCE_ANTHROPIC = "anthropic"
NATIVE_SOURCE_OPENAI = "openai"
NATIVE_KIND_THINKING_MODE = "thinking_mode"
NATIVE_KIND_THINKING_BUDGET = "thinking_budget"
NATIVE_KIND_THINKING_DISPLAY = "thinking_display"
NATIVE_KIND_OUTPUT_EFFORT = "output_effort"
NATIVE_KIND_CACHE_CONTROL = "cache_control"
NATIVE_KIND_CONTEXT_MANAGEMENT = "context_management"
NATIVE_KIND_DEFER_LOADING = "defer_loading"
NATIVE_KIND_DOCUMENT_TITLE = "document_title"
NATIVE_KIND_DOCUMENT_CONTEXT = "document_context"
NATIVE_KIND_DOCUMENT_CITATIONS = "document_citations"
NATIVE_KIND_CONTAINER = "container"
NATIVE_KIND_EAGER_INPUT_STREAMING = "eager_input_streaming"
NATIVE_KIND_STORE = "store"
NATIVE_KIND_STREAM = "stream"
NATIVE_KIND_STREAM_OPTIONS = "stream_options"
NATIVE_KIND_MAX_COMPLETION_TOKENS = "max_completion_tokens"
NATIVE_KIND_TOP_K = "top_k"
NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE = "disable_parallel_tool_use"
NATIVE_KIND_PROMPT_CACHE_KEY = "prompt_cache_key"
NATIVE_KIND_PROMPT_CACHE_OPTIONS = "prompt_cache_options"
NATIVE_KIND_PROMPT_CACHE_BREAKPOINT = "prompt_cache_breakpoint"
NATIVE_KIND_RESUMPTION = "resumption"
RESUMPTION_LOSS_DETAIL = (
    "Anthropic resumption token has no equivalent on the target face"
)
RESUMPTION_DECODE_LOSS_DETAIL = "Anthropic resumption has no IR equivalent"
RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL = (
    "unknown Anthropic resumption type preserved as written"
)
INCOMPLETE_CONTENT_LOSS_DETAIL = (
    "Anthropic incomplete_content is view-only and has no IR equivalent"
)

DEFER_LOADING_LOSS_DETAIL = (
    "deferred tool loading is a provider-side context-assembly instruction; the tool definition is unchanged and loads up front when the target has no tool search"
)
EAGER_INPUT_STREAMING_LOSS_DETAIL = "target does not preserve eager tool input streaming semantics"
STREAM_OPTIONS_LOSS_DETAIL = "target does not emit the requested final usage chunk"
WEB_SEARCH_HISTORY_LOSS_DETAIL = (
    "Anthropic web_search history cannot be represented on the target face"
)

RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL = (
    "Responses context_management has no equivalent on the target face"
)

PROMPT_CACHE_KEY_LOSS_DETAIL = (
    "Anthropic Messages has no prompt_cache_key parameter; prompt cache key is dropped"
)
PROMPT_CACHE_OPTIONS_LOSS_DETAIL = (
    "Anthropic Messages has no prompt_cache_options parameter; prompt cache options are dropped"
)
PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL = (
    "Anthropic Messages has no prompt_cache_breakpoint parameter; prompt cache breakpoint is dropped"
)

CACHE_CONTROL_LOSS_DETAIL = "anthropic-native cache breakpoint; the target face has no cache_control representation"
DOCUMENT_TITLE_LOSS_DETAIL = (
    "anthropic-native document title; the target face has no document representation"
)
DOCUMENT_CONTEXT_LOSS_DETAIL = (
    "anthropic-native document context; the target face has no document representation"
)
DOCUMENT_CITATIONS_LOSS_DETAIL = (
    "anthropic-native document citations; citations alter response semantics and the target face has no document representation"
)


@dataclass(frozen=True)
class LossFingerprint:
    path: str
    field: str
    reason: str


def fingerprint_losses(losses: Sequence[Loss], limit: int = 0) -> list[LossFingerprint]:
    n = limit if 0 < limit < len(losses) else len(losses)
    return [
        LossFingerprint(path=l.path, field=l.field, reason=l.reason)
        for l in losses[:n]
    ]


class CodecError(ValueError):
    """Raised when an IR document violates structural schema requirements."""


@dataclass(frozen=True, slots=True)
class NativeOmission:
    field: str
    reason: str
    detail: str | None = None


@dataclass(frozen=True, slots=True)
class NativeProjection:
    origin: str  # "budget" | "explicit"
    effort: ReasoningEffort


@dataclass(frozen=True, slots=True)
class NativeAnnotation:
    source: str
    kind: str
    value: str  # opaque JSON text
    omission: NativeOmission | None = None
    projection: NativeProjection | None = None


class HostType(enum.Enum):
    REQUEST = "request"
    SYSTEM = "system"
    CONTENT = "content"
    TOOL = "tool"


def validate_native_request(req: Any) -> None:
    """Validates native options constraints across the entire request hierarchy."""
    _validate_native_request_collect(req)


def _validate_native_request_collect(
    req: Any,
) -> tuple[
    list[tuple[int, Any]],
    list[tuple[int, int, Any]],
    list[tuple[int, Any]],
]:
    validate_annotations(getattr(req, "native", ()), HostType.REQUEST, "request")

    budget_proj = 0
    explicit_proj = 0
    for n in getattr(req, "native", ()):
        if n.projection is not None:
            orig = n.projection.origin
            if orig not in ("budget", "explicit"):
                raise CodecError(f'ir: native projection origin "{orig}" invalid')
            eff = n.projection.effort
            if eff not in ("minimal", "low", "medium", "high", "xhigh", "max"):
                raise CodecError(f'ir: native projection effort "{eff}" invalid')
            if orig == "budget":
                if n.kind != NATIVE_KIND_THINKING_BUDGET:
                    raise CodecError("ir: budget projection is only allowed on thinking_budget")
                budget_proj += 1
                if budget_proj > 1:
                    raise CodecError("ir: duplicate budget projection on request")
            elif orig == "explicit":
                if n.kind != NATIVE_KIND_OUTPUT_EFFORT:
                    raise CodecError("ir: explicit projection is only allowed on output_effort")
                explicit_proj += 1
                if explicit_proj > 1:
                    raise CodecError("ir: duplicate explicit projection on request")

    if budget_proj > 0 and explicit_proj > 0:
        raise CodecError("ir: conflicting effort projections on request")

    has_between_tools = False
    has_budget_or_display = False
    has_disable_parallel = False
    for n in getattr(req, "native", ()) or ():
        if n.source == NATIVE_SOURCE_ANTHROPIC:
            if n.kind == NATIVE_KIND_THINKING_MODE and n.value == '"between_tools"':
                has_between_tools = True
            elif n.kind in (NATIVE_KIND_THINKING_BUDGET, NATIVE_KIND_THINKING_DISPLAY):
                has_budget_or_display = True
            elif n.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE:
                has_disable_parallel = True

    if has_between_tools and has_budget_or_display:
        raise CodecError("anthropic: cannot specify budget_tokens or display with thinking.type between_tools")
    if has_disable_parallel:
        tc = getattr(req, "tool_choice", None)
        if tc is None or tc.mode == "none":
            raise CodecError("anthropic: cannot specify disable_parallel_tool_use when tool_choice is none or not specified")

    systems: list[tuple[int, Any]] = []
    for i, sb in enumerate(getattr(req, "system", ()) or ()):
        native = getattr(sb, "native", ())
        if native:
            validate_annotations(native, HostType.SYSTEM, f"system[{i}]")
            systems.append((i, sb))

    message_blocks: list[tuple[int, int, Any]] = []
    compaction_blocks: list[tuple[str, Any]] = []
    for m_idx, msg in enumerate(getattr(req, "messages", ()) or ()):
        for c_idx, blk in enumerate(getattr(msg, "content", ()) or ()):
            native = getattr(blk, "native", ())
            blk_type = getattr(blk, "type", None)
            needs_validation = bool(native)
            if not needs_validation:
                if blk_type == BLOCK_TYPE_TOOL_RESULT:
                    needs_validation = bool(getattr(blk, "content", ()))
                elif blk_type == BLOCK_TYPE_CUSTOM_TOOL_RESULT:
                    output = getattr(blk, "output", None)
                    needs_validation = isinstance(output, list) and bool(output)
            if needs_validation:
                validate_block_native(
                    blk, HostType.CONTENT, f"messages[{m_idx}].content[{c_idx}]"
                )
                message_blocks.append((m_idx, c_idx, blk))
            if blk_type == "compaction":
                compaction_blocks.append((f"messages[{m_idx}].content[{c_idx}]", blk))

    tools: list[tuple[int, Any]] = []
    for t_idx, tool in enumerate(getattr(req, "tools", ()) or ()):
        if getattr(tool, "native", ()):
            validate_tool_native(tool, f"tools[{t_idx}]")
            tools.append((t_idx, tool))

    for g_idx, group in enumerate(getattr(req, "tool_change_groups", ()) or ()):
        for p_idx, part in enumerate(group.parts):
            part_path = f"tool_change_groups[{g_idx}].parts[{p_idx}]"
            # Part-level native round-trips only on text parts; tool_change
            # parts carry annotations on the change and its tool instead.
            if part.type == "text":
                if part.native:
                    validate_positional_annotations(part.native, HostType.CONTENT, part_path)
                continue
            change = part.change
            if change is None:
                continue
            if change.native:
                validate_tool_annotations(change.native, f"{part_path}.change", positional=True)
            if change.tool is not None and getattr(change.tool, "native", ()):
                validate_tool_native(change.tool, f"{part_path}.change.tool", positional=True)

    for base, blk in compaction_blocks:
        for k, change in enumerate(blk.tool_changes or ()):
            change_path = f"{base}.tool_changes[{k}]"
            validate_tool_annotations(change.native, change_path, positional=True)
            if change.tool is not None:
                validate_tool_native(change.tool, f"{change_path}.tool", positional=True)
    return systems, message_blocks, tools


def validate_tool_native(tool: Any, path: str, *, positional: bool = False) -> None:
    validate_tool_annotations(getattr(tool, "native", ()) or (), path, positional=positional)


def validate_tool_annotations(native: Sequence[NativeAnnotation], path: str, *, positional: bool = False) -> None:
    if not native:
        return
    if positional:
        validate_positional_annotations(native, HostType.TOOL, path)
    else:
        validate_annotations(native, HostType.TOOL, path)
    has_cache_control = False
    has_defer_loading = False
    for n in native:
        if n.source == NATIVE_SOURCE_ANTHROPIC:
            if n.kind == NATIVE_KIND_CACHE_CONTROL:
                has_cache_control = True
            elif n.kind == NATIVE_KIND_DEFER_LOADING:
                has_defer_loading = True
    if has_cache_control and has_defer_loading:
        raise CodecError(f"ir: {path}: cannot specify both defer_loading and cache_control")


def validate_positional_annotations(
    annotations: Sequence[NativeAnnotation], host: HostType, path: str,
) -> None:
    try:
        validate_annotations(annotations, host, path)
    except CodecError:
        for index in range(len(annotations)):
            try:
                validate_annotations(annotations[:index + 1], host, path)
            except CodecError:
                raise CodecError(f"ir: {path}.native[{index}]: invalid native annotation") from None
        raise CodecError(f"ir: {path}.native: invalid native annotation") from None


@lru_cache(maxsize=512)
def _parse_annotation_json(value: str) -> Any:
    return json.loads(value)


def validate_annotations(
    annotations: Sequence[NativeAnnotation],
    host: HostType,
    path: str,
) -> None:
    if not annotations:
        return
    seen: set[str] = set()
    for i, ann in enumerate(annotations):
        if not ann.source:
            raise CodecError(f"{path}.native[{i}]: source cannot be empty")
        if not ann.kind:
            raise CodecError(f"{path}.native[{i}]: kind cannot be empty")
        try:
            parsed_json = _parse_annotation_json(ann.value)
        except Exception:
            raise CodecError(f"{path}.native[{i}]: value is not valid JSON text")
        if ann.omission is not None:
            if not ann.omission.field:
                raise CodecError(f"{path}.native[{i}]: omission field cannot be empty")
            if ann.omission.reason not in (
                "unmapped-field",
                "unmapped-value",
                "unsupported-semantic",
                "degraded",
            ):
                raise CodecError(f"{path}.native[{i}]: invalid omission reason")

        key = f"{ann.source}:{ann.kind}"
        if key in seen:
            raise CodecError(f"{path}: duplicate native annotation for {ann.source}:{ann.kind}")
        seen.add(key)

        if ann.source == NATIVE_SOURCE_ANTHROPIC:
            if ann.kind == NATIVE_KIND_THINKING_MODE:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if parsed_json not in ("adaptive", "enabled", "disabled", "between_tools"):
                    raise CodecError(f"invalid thinking_mode {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_TOP_K:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if not (isinstance(parsed_json, int) and not isinstance(parsed_json, bool) and 0 <= parsed_json <= 9007199254740991):
                    raise CodecError(f"invalid top_k {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if not isinstance(parsed_json, bool):
                    raise CodecError(f"invalid disable_parallel_tool_use {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_THINKING_BUDGET:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if not (isinstance(parsed_json, int) and parsed_json > 0):
                    raise CodecError("anthropic thinking_budget must be a positive integer")
            elif ann.kind == NATIVE_KIND_THINKING_DISPLAY:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if parsed_json not in ("summarized", "omitted", "updates"):
                    raise CodecError(f"invalid thinking_display {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_OUTPUT_EFFORT:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if parsed_json not in ("low", "medium", "high", "xhigh", "max"):
                    raise CodecError(f"invalid output_effort {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_CONTEXT_MANAGEMENT:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if not isinstance(parsed_json, dict) or not isinstance(parsed_json.get("edits"), list):
                    raise CodecError("context_management requires edits array")
            elif ann.kind == NATIVE_KIND_CACHE_CONTROL:
                if not isinstance(parsed_json, dict) or parsed_json.get("type") != "ephemeral":
                    raise CodecError("invalid cache_control object")
                if "ttl" in parsed_json and parsed_json["ttl"] not in ("5m", "1h"):
                    raise CodecError(f'invalid cache_control ttl {parsed_json["ttl"]!r}')
            elif ann.kind == NATIVE_KIND_DEFER_LOADING:
                if host != HostType.TOOL:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Tool")
                if parsed_json is not True:
                    raise CodecError(f"invalid defer_loading {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_EAGER_INPUT_STREAMING:
                if host != HostType.TOOL:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Tool")
                if not isinstance(parsed_json, bool):
                    raise CodecError(f"invalid eager_input_streaming {parsed_json!r}")
            elif ann.kind in (NATIVE_KIND_DOCUMENT_TITLE, NATIVE_KIND_DOCUMENT_CONTEXT):
                if host != HostType.CONTENT:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on content blocks")
                if not isinstance(parsed_json, str):
                    raise CodecError(f"anthropic {ann.kind} value must be a JSON string")
            elif ann.kind == NATIVE_KIND_DOCUMENT_CITATIONS:
                if host != HostType.CONTENT:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on content blocks")
                if not isinstance(parsed_json, dict):
                    raise CodecError(f"anthropic {ann.kind} value must be a JSON object")
                if "enabled" in parsed_json and not isinstance(parsed_json["enabled"], bool):
                    raise CodecError(f"anthropic {ann.kind} enabled must be a boolean")
            elif ann.kind == NATIVE_KIND_RESUMPTION:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: anthropic {ann.kind} is only allowed on Request")
                if not isinstance(parsed_json, dict):
                    raise CodecError(f"invalid resumption {parsed_json!r}")
                for key in parsed_json:
                    if key not in ("type", "token"):
                        raise CodecError(f"invalid resumption member {key!r}")
                kind = parsed_json.get("type")
                if kind not in ("enabled", "disabled"):
                    raise CodecError(f"invalid resumption type {kind!r}")
                if "token" in parsed_json:
                    if kind == "disabled":
                        raise CodecError("resumption token is not allowed with disabled")
                    if not isinstance(parsed_json["token"], str):
                        raise CodecError(f"invalid resumption token {parsed_json['token']!r}")
        elif ann.source == NATIVE_SOURCE_OPENAI:
            if ann.kind == NATIVE_KIND_MAX_COMPLETION_TOKENS:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on Request")
                if parsed_json is not True:
                    raise CodecError(f"invalid max_completion_tokens {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_STORE:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on Request")
                if not isinstance(parsed_json, bool) and parsed_json is not None:
                    raise CodecError(f"invalid store {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_STREAM:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on Request")
                if not isinstance(parsed_json, bool) and parsed_json is not None:
                    raise CodecError(f"invalid stream {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_STREAM_OPTIONS:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on Request")
                if parsed_json is not None:
                    if not isinstance(parsed_json, dict):
                        raise CodecError(f"invalid stream_options {parsed_json!r}")
                    for k, v in parsed_json.items():
                        if k in ("include_usage", "include_obfuscation") and not isinstance(v, bool):
                            raise CodecError(f"invalid stream_options {parsed_json!r}: {k} must be a boolean")
            elif ann.kind == NATIVE_KIND_CONTAINER:
                if host != HostType.TOOL:
                    raise CodecError(f"{path}: openai container is only allowed on Tool")
                if not isinstance(parsed_json, (dict, str)):
                    raise CodecError(f"{path}: openai container must be an object with path array or string")
            elif ann.kind == NATIVE_KIND_DEFER_LOADING:
                if host != HostType.TOOL:
                    raise CodecError(f"{path}: openai defer_loading is only allowed on Tool")
                if parsed_json is not True:
                    raise CodecError(f"invalid defer_loading {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_PROMPT_CACHE_KEY:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on Request")
                if not isinstance(parsed_json, str):
                    raise CodecError(f"invalid prompt_cache_key {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_PROMPT_CACHE_OPTIONS:
                if host != HostType.REQUEST:
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on Request")
                if parsed_json is not None and not isinstance(parsed_json, dict):
                    raise CodecError(f"invalid prompt_cache_options {parsed_json!r}")
            elif ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT:
                if host not in (HostType.CONTENT, HostType.SYSTEM):
                    raise CodecError(f"{path}: openai {ann.kind} is only allowed on content or system blocks")
                if not isinstance(parsed_json, dict):
                    raise CodecError(f"invalid prompt_cache_breakpoint {parsed_json!r}")


_BREAKPOINT_ALLOWED_BLOCK_TYPES = ("text", "image", "document")


def _block_has_native_or_children(blk: Any) -> bool:
    if getattr(blk, "native", ()):
        return True
    blk_type = getattr(blk, "type", None)
    if blk_type == BLOCK_TYPE_TOOL_RESULT:
        return bool(getattr(blk, "content", ()))
    if blk_type == BLOCK_TYPE_CUSTOM_TOOL_RESULT:
        output = getattr(blk, "output", None)
        return isinstance(output, list) and bool(output)
    return False


def validate_block_native(blk: Any, host: HostType, path: str) -> None:
    native = getattr(blk, "native", ())
    if native:
        validate_annotations(native, host, path)
        blk_type = getattr(blk, "type", None)
        if blk_type is not None and blk_type not in _BREAKPOINT_ALLOWED_BLOCK_TYPES:
            for i, ann in enumerate(native):
                if (
                    ann.source == NATIVE_SOURCE_OPENAI
                    and ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT
                ):
                    raise CodecError(
                        f"ir: {path}.native[{i}]: openai prompt_cache_breakpoint is only allowed on text, image, or document blocks"
                    )

    # Check child blocks for ToolResultBlock and CustomToolResultBlock
    blk_type = getattr(blk, "type", None)
    if blk_type == BLOCK_TYPE_TOOL_RESULT:
        for k, child in enumerate(blk.content):
            if _block_has_native_or_children(child):
                validate_block_native(child, host, f"{path}.content[{k}]")
    elif blk_type == BLOCK_TYPE_CUSTOM_TOOL_RESULT:
        output = blk.output
        if isinstance(output, list):
            for k, child in enumerate(output):
                if _block_has_native_or_children(child):
                    validate_block_native(child, host, f"{path}.output.content[{k}]")


def omitted_native_request_losses(req: Any, target: str) -> list[Loss]:
    """Computes losses for native request annotations that the target face cannot represent."""
    systems, message_blocks, tools = _validate_native_request_collect(req)

    losses: list[Loss] = []
    current_effort = req.params.reasoning_effort if req.params else None

    has_active_budget_proj = any(
        n.source == NATIVE_SOURCE_ANTHROPIC
        and n.kind == NATIVE_KIND_THINKING_BUDGET
        and n.projection is not None
        and n.projection.origin == "budget"
        and n.projection.effort == current_effort
        for n in getattr(req, "native", ())
    )

    for i, ann in enumerate(getattr(req, "native", ())):
        _append_omission_loss(
            losses,
            ann,
            f"native[{i}]",
            has_active_budget_proj,
            current_effort,
            target,
        )

    for s_idx, sb in systems:
        for i, ann in enumerate(getattr(sb, "native", ())):
            _append_omission_loss(
                losses,
                ann,
                f"system[{s_idx}].native[{i}]",
                False,
                None,
                target,
                True,
            )

    messages = getattr(req, "messages", ()) or ()
    for m_idx, c_idx, blk in message_blocks:
        role = getattr(messages[m_idx], "role", "")
        if getattr(blk, "type", "") == BLOCK_TYPE_DOCUMENT and role != ROLE_USER:
            continue
        _collect_block_omissions(
            losses,
            blk,
            f"messages[{m_idx}].content[{c_idx}]",
            target,
            role == ROLE_USER,
        )

    for t_idx, tool in tools:
        for i, ann in enumerate(getattr(tool, "native", ())):
            _append_omission_loss(
                losses,
                ann,
                f"tools[{t_idx}].native[{i}]",
                False,
                None,
                target,
            )

    return losses


_CHAT_AUDIO_MEDIA_TYPES = {
    "audio/wav",
    "audio/x-wav",
    "audio/wave",
    "audio/vnd.wave",
    "audio/mpeg",
    "audio/mp3",
}


def _audio_retained_on_target(blk: Any, target: str) -> bool:
    """Whether the source survives the target encoder (spec/15 §4.1)."""
    source = getattr(blk, "source", None)
    if source is None:
        return False
    source_type = getattr(source, "type", "")
    provider = getattr(source, "provider", None)
    reference_type = getattr(source, "reference_type", None)
    if target == "responses":
        return source_type == "inline" or (
            provider == "openai" and reference_type == "file_id"
        )
    if target == "gemini":
        return source_type == "inline" or (
            provider == "google" and reference_type == "file_uri"
        )
    if target == "interactions":
        return source_type == "inline"
    if target == "chatcompletions":
        if source_type != "inline":
            return False
        media = getattr(source, "media_type", "")
        return isinstance(media, str) and media.lower() in _CHAT_AUDIO_MEDIA_TYPES
    return False


def _collect_block_omissions(
    losses: list[Loss],
    blk: Any,
    path: str,
    target: str,
    breakpoint_host: bool,
) -> None:
    blk_type = getattr(blk, "type", "")
    native = getattr(blk, "native", ())
    if (
        not native
        and blk_type
        not in (
            BLOCK_TYPE_AUDIO,
            BLOCK_TYPE_DOCUMENT,
            BLOCK_TYPE_TOOL_REFERENCE,
            BLOCK_TYPE_TOOL_RESULT,
            BLOCK_TYPE_CUSTOM_TOOL_RESULT,
        )
    ):
        return
    if (blk_type == BLOCK_TYPE_AUDIO and not _audio_retained_on_target(blk, target)) or (
        blk_type == BLOCK_TYPE_REDACTED_THINKING
    ) or (
        blk_type == BLOCK_TYPE_DOCUMENT
        and (
            (
                target == "chatcompletions"
                and (
                    getattr(blk, "text", None)
                    or getattr(blk, "content_text", None)
                    or getattr(blk, "content", None)
                    or getattr(blk, "url", None)
                    or (
                        getattr(blk, "media_type", None)
                        and getattr(blk, "media_type", None) != "application/pdf"
                    )
                )
            )
            or (
                target == "responses"
                and (
                    getattr(blk, "text", None)
                    or getattr(blk, "content_text", None)
                    or getattr(blk, "content", None)
                )
            )
        )
    ):
        # whole-block drop; annotations are part of it and are not reported a second time.
        return
    if blk_type == BLOCK_TYPE_TOOL_REFERENCE and target != "anthropic":
        # N-AN-21: whole-block drop; annotations are part of it and are not
        # reported a second time.
        return
    for i, ann in enumerate(getattr(blk, "native", ())):
        host = breakpoint_host and blk_type in ("text", "image", "document")
        _append_omission_loss(losses, ann, f"{path}.native[{i}]", False, None, target, host)

    content = getattr(blk, "content", None)
    if isinstance(content, list):
        for k, child in enumerate(content):
            if getattr(child, "type", "") == BLOCK_TYPE_DOCUMENT or (
                target in ("chatcompletions", "interactions") and getattr(child, "type", "") == BLOCK_TYPE_AUDIO
            ):
                continue
            _collect_block_omissions(
                losses, child, f"{path}.content[{k}]", target, False
            )

    output = getattr(blk, "output", None)
    if isinstance(output, list):
        for k, child in enumerate(output):
            if getattr(child, "type", "") == BLOCK_TYPE_DOCUMENT or (
                target in ("chatcompletions", "interactions") and getattr(child, "type", "") == BLOCK_TYPE_AUDIO
            ):
                continue
            _collect_block_omissions(
                losses, child, f"{path}.output[{k}]", target, False
            )


def audio_native_omission_losses(block: Any, path: str, target: str) -> list[Loss]:
    losses: list[Loss] = []
    _collect_block_omissions(losses, block, path, target, False)
    return losses


def _append_omission_loss(
    losses: list[Loss],
    ann: NativeAnnotation,
    path: str,
    has_active_budget_proj: bool,
    current_effort: ReasoningEffort | None,
    target: str,
    breakpoint_host: bool = False,
) -> None:
    if ann.source == NATIVE_SOURCE_OPENAI:
        if ann.kind in (NATIVE_KIND_MAX_COMPLETION_TOKENS, NATIVE_KIND_STREAM):
            return
        if ann.kind == NATIVE_KIND_STREAM_OPTIONS:
            if target == "chatcompletions":
                return
            has_usage_true = False
            try:
                so = json.loads(ann.value)
                if isinstance(so, dict) and so.get("include_usage") is True:
                    has_usage_true = True
            except Exception:
                pass
            if has_usage_true:
                field = ann.omission.field if ann.omission and ann.omission.field else "stream_options"
                reason = ann.omission.reason if ann.omission and ann.omission.reason else "degraded"
                detail = ann.omission.detail if ann.omission and ann.omission.detail else STREAM_OPTIONS_LOSS_DETAIL
                losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
            return
        if ann.kind == NATIVE_KIND_STORE:
            if target in ("chatcompletions", "responses"):
                return
            is_true = False
            try:
                is_true = json.loads(ann.value) is True
            except Exception:
                pass
            if is_true:
                field = ann.omission.field if ann.omission and ann.omission.field else "store"
                reason = ann.omission.reason if ann.omission and ann.omission.reason else "unsupported-semantic"
                detail = ann.omission.detail if ann.omission and ann.omission.detail else "target does not support output retention"
                losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
            return
        if ann.kind == NATIVE_KIND_PROMPT_CACHE_KEY:
            if target in ("chatcompletions", "responses"):
                return
            field = ann.omission.field if ann.omission and ann.omission.field else "prompt_cache_key"
            reason = ann.omission.reason if ann.omission and ann.omission.reason else "unmapped-field"
            detail = ann.omission.detail if ann.omission and ann.omission.detail else PROMPT_CACHE_KEY_LOSS_DETAIL
            losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
            return
        if ann.kind == NATIVE_KIND_PROMPT_CACHE_OPTIONS:
            if target in ("chatcompletions", "responses"):
                return
            field = ann.omission.field if ann.omission and ann.omission.field else "prompt_cache_options"
            reason = ann.omission.reason if ann.omission and ann.omission.reason else "unmapped-field"
            detail = ann.omission.detail if ann.omission and ann.omission.detail else PROMPT_CACHE_OPTIONS_LOSS_DETAIL
            losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
            return
        if ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT:
            if target in ("chatcompletions", "responses"):
                return
            if target == "anthropic" and breakpoint_host:
                losses.extend(_breakpoint_translation_losses(ann.value, path))
                return
            field = ann.omission.field if ann.omission and ann.omission.field else "prompt_cache_breakpoint"
            reason = ann.omission.reason if ann.omission and ann.omission.reason else "unmapped-field"
            detail = ann.omission.detail if ann.omission and ann.omission.detail else PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL
            losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
            return
        if target == "responses":
            return
        if target == "anthropic" and ann.kind == NATIVE_KIND_DEFER_LOADING:
            return
        if ann.omission is not None:
            losses.append(
                Loss(
                    path=path,
                    field=ann.omission.field,
                    reason=ann.omission.reason,
                    detail=ann.omission.detail or "",
                )
            )
        return
    if ann.source == "google":
        if ann.kind in {
            "function_response",
            "function_parameters",
            "response_schema",
            "response_json_schema",
            "response_mime_type",
            "text_enum_mime",
            "thinking_level",
        }:
            return
        if ann.kind == "top_k":
            if target != "anthropic":
                losses.append(
                    Loss(
                        path=path,
                        field="top_k",
                        reason="unmapped-field",
                        detail="Gemini topK has no target equivalent",
                    )
                )
            return
        if ann.kind == "safety_settings":
            losses.append(
                Loss(
                    path=path,
                    field="safety_settings",
                    reason="unsupported-semantic",
                    detail="Gemini safety settings have no target equivalent",
                )
            )
        elif ann.kind == "thinking_include_thoughts":
            losses.append(
                Loss(
                    path=path,
                    field="thinking_include_thoughts",
                    reason="unmapped-field",
                    detail="Gemini thinking includeThoughts has no target equivalent",
                )
            )
        elif ann.kind == "thinking_budget":
            projected = ann.projection is not None and ann.projection.origin == "budget"
            losses.append(
                Loss(
                    path=path,
                    field="thinking_budget",
                    reason="degraded" if projected else "unmapped-field",
                    detail=(
                        "thinking budget was projected to a reasoning effort"
                        if projected
                        else "thinking budget has no field when a thinking level is set"
                    ),
                )
            )
        return
    if ann.source != NATIVE_SOURCE_ANTHROPIC:
        losses.append(
            Loss(
                path=path,
                field="source",
                reason="unsupported-semantic",
                detail=f'unsupported native option source "{ann.source}"',
            )
        )
        return

    if ann.kind == NATIVE_KIND_OUTPUT_EFFORT:
        return

    if ann.kind == NATIVE_KIND_THINKING_MODE:
        if has_active_budget_proj:
            return
        if ann.omission is not None:
            losses.append(
                Loss(
                    path=path,
                    field=ann.omission.field,
                    reason=ann.omission.reason,
                    detail=ann.omission.detail or "",
                )
            )
        else:
            losses.append(
                Loss(
                    path=path,
                    field="type",
                    reason="unmapped-field",
                )
            )
        return

    if ann.kind == NATIVE_KIND_THINKING_BUDGET:
        if ann.projection is not None and ann.projection.origin == "budget":
            if ann.projection.effort == current_effort and ann.omission is not None:
                losses.append(
                    Loss(
                        path=path,
                        field=ann.omission.field,
                        reason=ann.omission.reason,
                        detail=ann.omission.detail or "",
                    )
                )
            return
        if ann.omission is not None:
            losses.append(
                Loss(
                    path=path,
                    field=ann.omission.field,
                    reason=ann.omission.reason,
                    detail=ann.omission.detail or "",
                )
            )
        return

    if ann.kind == NATIVE_KIND_CACHE_CONTROL:
        if breakpoint_host and target in ("chatcompletions", "responses"):
            losses.extend(_cache_control_translation_losses(ann.value, path))
            return
        field = "cache_control"
        reason = LOSS_UNMAPPED_FIELD
        detail = CACHE_CONTROL_LOSS_DETAIL
        if ann.omission is not None:
            if ann.omission.field:
                field = ann.omission.field
            if ann.omission.reason:
                reason = ann.omission.reason
            if ann.omission.detail:
                detail = ann.omission.detail
        losses.append(
            Loss(
                path=path,
                field=field,
                reason=reason,
                detail=detail,
            )
        )
        return

    if ann.kind == NATIVE_KIND_DEFER_LOADING:
        if target in ("responses", "anthropic"):
            return
        field = "defer_loading"
        reason = LOSS_DEGRADED
        detail = DEFER_LOADING_LOSS_DETAIL
        if ann.omission is not None:
            if ann.omission.field:
                field = ann.omission.field
            if ann.omission.reason:
                reason = ann.omission.reason
            if ann.omission.detail:
                detail = ann.omission.detail
        losses.append(
            Loss(
                path=path,
                field=field,
                reason=reason,
                detail=detail,
            )
        )
        return

    if ann.kind == NATIVE_KIND_EAGER_INPUT_STREAMING:
        if target == "anthropic":
            return
        is_true = False
        try:
            is_true = json.loads(ann.value) is True
        except Exception:
            pass
        if is_true:
            field = "eager_input_streaming"
            reason = LOSS_DEGRADED
            detail = EAGER_INPUT_STREAMING_LOSS_DETAIL
            if ann.omission is not None:
                if ann.omission.field:
                    field = ann.omission.field
                if ann.omission.reason:
                    reason = ann.omission.reason
                if ann.omission.detail:
                    detail = ann.omission.detail
            losses.append(
                Loss(
                    path=path,
                    field=field,
                    reason=reason,
                    detail=detail,
                )
            )
        return

    if ann.kind == NATIVE_KIND_TOP_K:
        field = "top_k"
        reason = LOSS_UNMAPPED_FIELD
        detail = ""
        if ann.omission is not None:
            if ann.omission.field:
                field = ann.omission.field
            if ann.omission.reason:
                reason = ann.omission.reason
            if ann.omission.detail:
                detail = ann.omission.detail
        losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
        return

    if ann.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE:
        field = "disable_parallel_tool_use"
        reason = LOSS_UNMAPPED_FIELD
        detail = ""
        if ann.omission is not None:
            if ann.omission.field:
                field = ann.omission.field
            if ann.omission.reason:
                reason = ann.omission.reason
            if ann.omission.detail:
                detail = ann.omission.detail
        losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
        return

    if ann.kind == NATIVE_KIND_RESUMPTION:
        if target == "anthropic":
            return
        field = ann.omission.field if ann.omission and ann.omission.field else "resumption"
        reason = ann.omission.reason if ann.omission and ann.omission.reason else LOSS_UNSUPPORTED_SEMANTIC
        detail = ann.omission.detail if ann.omission and ann.omission.detail else RESUMPTION_LOSS_DETAIL
        losses.append(Loss(path=path, field=field, reason=reason, detail=detail))
        return

    if ann.kind in (
        NATIVE_KIND_THINKING_DISPLAY,
        NATIVE_KIND_CONTEXT_MANAGEMENT,
        NATIVE_KIND_DOCUMENT_TITLE,
        NATIVE_KIND_DOCUMENT_CONTEXT,
        NATIVE_KIND_DOCUMENT_CITATIONS,
    ):
        if ann.omission is not None:
            losses.append(
                Loss(
                    path=path,
                    field=ann.omission.field,
                    reason=ann.omission.reason,
                    detail=ann.omission.detail or "",
                )
            )
        return

    losses.append(
        Loss(
            path=path,
            field="kind",
            reason="unsupported-semantic",
            detail=f'unsupported native option kind "{ann.kind}"',
        )
    )


def _cache_control_translation_losses(value: str, path: str) -> list[Loss]:
    import json
    losses = [Loss(path=path, field="type", reason="unmapped-field", detail="cache_control.type is not represented by prompt_cache_breakpoint")]
    try:
        parsed = json.loads(value)
    except Exception:
        parsed = None
    if isinstance(parsed, dict) and "ttl" in parsed:
        losses.append(Loss(path=path, field="ttl", reason="unmapped-field", detail="cache_control.ttl has no equivalent prompt cache ttl"))
    return losses


def _breakpoint_translation_losses(value: str, path: str) -> list[Loss]:
    import json
    losses: list[Loss] = []
    try:
        parsed = json.loads(value)
    except Exception:
        return losses
    if isinstance(parsed, dict) and "mode" in parsed:
        losses.append(Loss(path=path, field="mode", reason="unmapped-field", detail="prompt_cache_breakpoint.mode is not represented by cache_control"))
    if isinstance(parsed, dict) and "ttl" in parsed:
        losses.append(Loss(path=path, field="ttl", reason="unmapped-field", detail="prompt_cache_breakpoint.ttl has no equivalent cache_control ttl"))
    return losses


def openai_breakpoint(native) -> dict | None:
    import json
    items = list(native or ())
    for ann in items:
        if getattr(ann, "source", None) == "openai" and getattr(ann, "kind", None) == "prompt_cache_breakpoint":
            return json.loads(ann.value)
    for ann in items:
        if getattr(ann, "source", None) == "anthropic" and getattr(ann, "kind", None) == "cache_control":
            return {"mode": "explicit"}
    return None
