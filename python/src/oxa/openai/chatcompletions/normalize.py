"""Normalization rules N-CC-1 through N-CC-10 (spec/10 §5)."""

from __future__ import annotations

import urllib.parse
from typing import Any

import json
from dataclasses import replace
from oxa.ir.standard_fields import phase_omissions, thinking_kind_omissions, validate_block_standard_fields
from oxa.ir.native import (
    NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
    PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
    NativeAnnotation,
    NativeOmission,
    openai_breakpoint,
)
from oxa.ir import (
    CompactionBlock,
    EncryptedContentBlock,
    ENCRYPTED_CONTENT_LOSS_DETAIL,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    ROLE_USER,
    TOOL_CHOICE_ANY,
    TOOL_CHOICE_AUTO,
    TOOL_CHOICE_NONE,
    TOOL_CHOICE_TOOL,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    Block,
    CustomToolResultBlock,
    CustomToolUseBlock,
    DocumentBlock,
    AudioBlock,
    AudioSource,
    ImageBlock,
    Loss,
    SignatureGate,
    SystemBlock,
    TextBlock,
    ThinkingBlock,
    RedactedThinkingBlock,
    RefusalBlock,
    ToolReferenceBlock,
    ToolChoice,
    ToolResultBlock,
    ToolUseBlock,
    WebSearchCallBlock,
    CompactionItemBlock,
    ServerToolUseBlock,
    WebSearchToolResultBlock,
    request_signature_ref,
)
from oxa.ir import (
    Message as IrMessage,
)
from oxa.ir import resolve_signature
from oxa.openai.chatcompletions.constants import (
    CONTENT_PART_TYPE_IMAGE_URL,
    CONTENT_PART_TYPE_TEXT,
    ROLE_ASSISTANT,
    ROLE_TOOL,
    TOOL_TYPE_FUNCTION,
)
from oxa.openai.chatcompletions.constants import (
    TOOL_CHOICE_AUTO as CC_TOOL_CHOICE_AUTO,
)
from oxa.openai.chatcompletions.constants import (
    TOOL_CHOICE_NONE as CC_TOOL_CHOICE_NONE,
)
from oxa.openai.chatcompletions.constants import (
    TOOL_CHOICE_REQUIRED as CC_TOOL_CHOICE_REQUIRED,
)


def loss(path: str, field_name: str, reason: str, detail: str) -> Loss:
    return Loss(path=path, field=field_name, reason=reason, detail=detail)


def decode_content(
    content: Any,
    path: str,
    is_user: bool = True,
) -> tuple[list[Block], list[Loss]]:
    """N-CC-1 normalizes Chat Completions string and parts-array content into IR blocks."""
    if content is None:
        return [TextBlock(text="")], []
    if isinstance(content, str):
        return [TextBlock(text=content)], []
    if isinstance(content, list):
        blocks: list[Block] = []
        losses: list[Loss] = []
        for index, part in enumerate(content):
            if isinstance(part, dict):
                part_blocks, part_losses = decode_content_part(part, path, index, is_user=is_user)
                blocks.extend(part_blocks)
                losses.extend(part_losses)
        return blocks, losses
    return [], []


def _validate_prompt_cache_options_fields(obj: dict, name: str) -> None:
    """Validates known prompt_cache_options attributes (spec/15 §3.7)."""
    if "mode" in obj:
        if not isinstance(obj["mode"], str):
            raise TypeError(f"{name}.mode must be a string")
        if obj["mode"] not in ("implicit", "explicit"):
            raise ValueError(f"{name}.mode must be 'implicit' or 'explicit'")
    if "ttl" in obj:
        if not isinstance(obj["ttl"], str):
            raise TypeError(f"{name}.ttl must be a string")
        if obj["ttl"] != "30m":
            raise ValueError(f"{name}.ttl must be '30m'")


def _validate_prompt_cache_breakpoint_fields(obj: dict, name: str) -> None:
    """Validates known prompt_cache_breakpoint attributes (spec/15 §3.7)."""
    if "mode" in obj:
        if not isinstance(obj["mode"], str):
            raise TypeError(f"{name}.mode must be a string")
        if obj["mode"] != "explicit":
            raise ValueError(f"{name}.mode must be 'explicit'")
    if "ttl" in obj:
        if not isinstance(obj["ttl"], str):
            raise TypeError(f"{name}.ttl must be a string")
        if obj["ttl"] not in ("30m", "12h"):
            raise ValueError(f"{name}.ttl must be '30m' or '12h'")


def decode_content_part(
    part: dict[str, Any], path: str, index: usize_or_int, is_user: bool = True
) -> tuple[list[Block], list[Loss]]:
    pcb_ann: NativeAnnotation | None = None
    if "prompt_cache_breakpoint" in part:
        pcb = part["prompt_cache_breakpoint"]
        if not isinstance(pcb, dict):
            raise ValueError(f"chatcompletions: {path}[{index}].prompt_cache_breakpoint must be an object")
        _validate_prompt_cache_breakpoint_fields(
            pcb, f"chatcompletions: {path}[{index}].prompt_cache_breakpoint"
        )
        pcb_ann = NativeAnnotation(
            source="openai",
            kind=NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
            value=json.dumps(pcb, separators=(",", ":")),
            omission=NativeOmission(
                field="prompt_cache_breakpoint",
                reason=LOSS_UNMAPPED_FIELD,
                detail=PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
            ),
        )
    blocks, losses = _decode_content_part_inner(part, path, index, is_user)
    if pcb_ann is not None:
        blocks = [replace(b, native=tuple(list(getattr(b, "native", ())) + [pcb_ann])) for b in blocks]
    return blocks, losses

def _decode_content_part_inner(
    part: dict[str, Any], path: str, index: usize_or_int, is_user: bool = True
) -> tuple[list[Block], list[Loss]]:
    kind = part.get("type", "")
    if kind == CONTENT_PART_TYPE_TEXT:
        return [TextBlock(text=part.get("text", ""))], []
    if kind == CONTENT_PART_TYPE_IMAGE_URL:
        img_url = part.get("image_url", {})
        raw_url = img_url.get("url", "") if isinstance(img_url, dict) else ""
        block, img_loss = decode_image_url(raw_url, f"{path}[{index}].image_url")
        if img_loss is not None:
            return [], [img_loss]
        return [block], []
    if kind == "input_audio" and is_user:
        audio = part.get("input_audio")
        if not isinstance(audio, dict):
            raise TypeError(f"chatcompletions: {path}[{index}].input_audio must be an object")
        data = audio.get("data")
        fmt = audio.get("format")
        if not isinstance(data, str) or not data or not isinstance(fmt, str) or not fmt:
            raise TypeError(f"chatcompletions: {path}[{index}].input_audio requires data and format")
        media = {"wav": "audio/wav", "mp3": "audio/mpeg"}.get(fmt)
        if media is None:
            return [], [
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "audio input has no representation on the target face",
                )
            ]
        return [AudioBlock(source=AudioSource(type="inline", media_type=media, data=data))], []
    if kind == "file":
        if not is_user:
            return [], [
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Chat Completions content part type 'file' has no IR equivalent",
                )
            ]
        f_obj = part.get("file")
        if not isinstance(f_obj, dict):
            raise TypeError(f"chatcompletions: {path}[{index}].file must be an object")
        count = sum(1 for k in ("file_id", "file_data") if f_obj.get(k) is not None)
        if count != 1:
            raise ValueError(f"chatcompletions: {path}[{index}].file must specify exactly one of file_id or file_data")
        losses = []
        if "filename" in f_obj and f_obj["filename"] is not None:
            if not isinstance(f_obj["filename"], str):
                raise TypeError(f"{path}[{index}].file.filename must be a string")
            losses.append(loss(f"{path}[{index}].file.filename", "filename", LOSS_UNMAPPED_FIELD, "Chat Completions file filename has no IR equivalent"))
        if f_obj.get("file_id") is not None:
            fid = f_obj["file_id"]
            if not isinstance(fid, str) or not fid:
                raise TypeError(f"{path}[{index}].file.file_id must be a non-empty string")
            return [DocumentBlock(file_id=fid)], losses
        fdata = f_obj["file_data"]
        if not isinstance(fdata, str) or not fdata:
            raise TypeError(f"{path}[{index}].file.file_data must be a non-empty string")
        if fdata.startswith("data:"):
            idx = fdata.find(";base64,")
            if idx == -1:
                raise ValueError(f"chatcompletions: {path}[{index}].file.file_data: malformed data file URL")
            mt = fdata[5:idx] or "application/pdf"
            payload = fdata[idx + len(";base64,"):]
            return [DocumentBlock(data=payload, media_type=mt)], losses
        return [DocumentBlock(data=fdata, media_type="application/pdf")], losses
    return [], [
        loss(
            f"{path}[{index}]",
            "type",
            LOSS_UNSUPPORTED_SEMANTIC,
            f"Chat Completions content part type {kind!r} has no IR equivalent",
        )
    ]


usize_or_int = int


def is_valid_https_url(raw: str) -> bool:
    if not raw.startswith("https://"):
        return False
    if any(c.isspace() or ord(c) < 32 for c in raw):
        return False
    parsed = urllib.parse.urlsplit(raw)
    return bool(parsed.scheme == "https" and parsed.netloc)


def decode_image_url(raw: str, path: str) -> tuple[Block, Loss | None]:
    """N-CC-2 normalizes supported https and data image URLs into image blocks."""
    if raw.startswith("https:"):
        if is_valid_https_url(raw):
            return ImageBlock(url=raw), None
        return TextBlock(text=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "malformed https image URL has no IR equivalent",
        )
    if not raw.startswith("data:"):
        return TextBlock(text=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "only https and base64 data image URLs are supported",
        )
    data_part = raw[len("data:") :]
    if "," not in data_part:
        return TextBlock(text=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "malformed data image URL has no IR equivalent",
        )
    metadata, data = data_part.split(",", 1)
    if not metadata.endswith(";base64"):
        return TextBlock(text=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "malformed data image URL has no IR equivalent",
        )
    media_type = metadata[: -len(";base64")]
    if not media_type.lower().startswith("image/") or media_type == "image/":
        return TextBlock(text=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "non-image data URL has no IR equivalent",
        )
    return ImageBlock(media_type=media_type, data=data), None


def _classify_extra_content(call: dict[str, Any]) -> tuple[str | None, bool]:
    """Returns (signature, invalid) for the opaque ``extra_content`` value.

    ``invalid`` marks shapes that must be reported as an ``unmapped-field``
    loss: a non-object wrapper, non-object ``google``, or non-string
    ``thought_signature``. Unknown sibling keys are left to the raw JSON audit
    (spec/10 N-CC-18). An empty signature is treated as absent.
    """
    if "extra_content" not in call:
        return None, False
    extra = call["extra_content"]
    if not isinstance(extra, dict):
        return None, True
    if "google" not in extra:
        return None, False
    google = extra["google"]
    if not isinstance(google, dict):
        return None, True
    if "thought_signature" not in google:
        return None, False
    sig = google["thought_signature"]
    if not isinstance(sig, str):
        return None, True
    return (sig or None), False


def decode_tool_calls(calls: list[dict[str, Any]], path: str) -> tuple[list[Block], list[Loss]]:
    """N-CC-3 appends function tool calls after the assistant's normal content."""
    blocks: list[Block] = []
    losses: list[Loss] = []
    for index, call in enumerate(calls):
        call_type = call.get("type", "")
        if call_type == "custom":
            if "extra_content" in call:
                losses.append(
                    loss(
                        f"{path}[{index}]",
                        "extra_content",
                        LOSS_UNMAPPED_FIELD,
                        "extra_content is not supported on custom tool calls",
                    )
                )
            custom = call.get("custom", {})
            blocks.append(
                CustomToolUseBlock(
                    id=call.get("id", ""),
                    name=custom.get("name", ""),
                    input=custom.get("input", ""),
                )
            )
            continue
        if call_type != TOOL_TYPE_FUNCTION:
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    f"Chat Completions tool call type {call_type!r} has no IR equivalent",
                )
            )
            continue
        signature, invalid = _classify_extra_content(call)
        if invalid:
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "extra_content",
                    LOSS_UNMAPPED_FIELD,
                    "unrecognized extra_content shape; only google.thought_signature is modeled",
                )
            )
        func = call.get("function", {})
        blocks.append(
            ToolUseBlock(
                id=call.get("id", ""),
                name=func.get("name", ""),
                input=func.get("arguments", ""),
                signature=signature,
            )
        )
    return blocks, losses


def decode_tool_result_run(
    messages: list[dict[str, Any]],
    start: int,
    custom_call_ids: set[str] | None = None,
) -> tuple[IrMessage, int, list[Loss]]:
    """N-CC-4 merges consecutive role:tool messages into one user message."""
    content: list[Block] = []
    losses: list[Loss] = []
    index = start
    while index < len(messages) and messages[index].get("role") == ROLE_TOOL:
        msg = messages[index]
        blocks, block_losses = decode_content(msg.get("content"), f"messages[{index}].content")
        losses.extend(block_losses)
        call_id = msg.get("tool_call_id", "")
        if custom_call_ids and call_id in custom_call_ids:
            raw_c = msg.get("content")
            if isinstance(raw_c, str):
                content.append(CustomToolResultBlock(tool_use_id=call_id, output=raw_c))
            else:
                content.append(CustomToolResultBlock(tool_use_id=call_id, output=blocks))
        else:
            content.append(
                ToolResultBlock(
                    tool_use_id=call_id,
                    content=blocks,
                    is_error=False,
                )
            )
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
    return IrMessage(role=ROLE_USER, content=content), index, losses


def decode_tool_choice(value: Any) -> tuple[ToolChoice | None, list[Loss]]:
    """N-CC-5 maps the Chat Completions tool_choice forms to the IR modes."""
    if value is None:
        return None, []
    if isinstance(value, str):
        if value == CC_TOOL_CHOICE_AUTO:
            return ToolChoice(mode=TOOL_CHOICE_AUTO), []
        if value == CC_TOOL_CHOICE_NONE:
            return ToolChoice(mode=TOOL_CHOICE_NONE), []
        if value == CC_TOOL_CHOICE_REQUIRED:
            return ToolChoice(mode=TOOL_CHOICE_ANY), []
        return None, [
            loss(
                "tool_choice",
                "tool_choice",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Chat Completions tool_choice {value!r} has no IR equivalent",
            )
        ]
    if isinstance(value, dict):
        kind = value.get("type", "")
        if kind == "custom":
            custom = value.get("custom", {})
            name = custom.get("name", "") if isinstance(custom, dict) else ""
            if name:
                return ToolChoice(mode=TOOL_CHOICE_TOOL, name=name, tool_type="custom"), []
        func = value.get("function", {})
        name = func.get("name", "") if isinstance(func, dict) else ""
        if kind == TOOL_TYPE_FUNCTION and name:
            return ToolChoice(mode=TOOL_CHOICE_TOOL, name=name), []
        return None, [
            loss(
                "tool_choice",
                "tool_choice",
                LOSS_UNSUPPORTED_SEMANTIC,
                "only named function or custom Chat Completions tool_choice values are supported",
            )
        ]
    return None, [
        loss(
            "tool_choice",
            "tool_choice",
            LOSS_UNSUPPORTED_SEMANTIC,
            "Chat Completions tool_choice has no IR equivalent",
        )
    ]


def encode_tool_choice(choice: ToolChoice | None) -> tuple[Any | None, Loss | None]:
    """N-CC-6 renders the IR's four tool-choice modes in Chat Completions form."""
    if choice is None:
        return None, None
    if choice.mode == TOOL_CHOICE_AUTO:
        return CC_TOOL_CHOICE_AUTO, None
    if choice.mode == TOOL_CHOICE_NONE:
        return CC_TOOL_CHOICE_NONE, None
    if choice.mode == TOOL_CHOICE_ANY:
        return CC_TOOL_CHOICE_REQUIRED, None
    if choice.mode == TOOL_CHOICE_TOOL:
        if choice.tool_type == "custom":
            if choice.name:
                return {"type": "custom", "custom": {"name": choice.name}}, None
            return None, loss("tool_choice", "tool_choice", LOSS_UNSUPPORTED_SEMANTIC, "IR named custom tool choice has no name")
        if choice.tool_type == "apply_patch":
            return None, loss("tool_choice", "tool_choice", LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool_choice has no Chat Completions mapping")
        if choice.name:
            return {"type": TOOL_TYPE_FUNCTION, "function": {"name": choice.name}}, None
        return None, loss(
            "tool_choice",
            "tool_choice",
            LOSS_UNSUPPORTED_SEMANTIC,
            "IR named tool choice has no function name",
        )
    return None, loss(
        "tool_choice",
        "tool_choice",
        LOSS_UNSUPPORTED_SEMANTIC,
        f"IR tool_choice mode {choice.mode!r} has no Chat Completions equivalent",
    )


def encode_image_block(
    media_type: str | None,
    data: str | None,
    url: str | None,
    path: str,
) -> tuple[dict[str, Any] | None, Loss | None]:
    """N-CC-7 renders image blocks as the supported image_url content parts."""
    has_data = bool(data)
    has_url = bool(url)
    if has_data == has_url:
        return None, loss(
            path,
            "image",
            LOSS_UNSUPPORTED_SEMANTIC,
            "IR image must contain exactly one of data or URL",
        )
    if has_data:
        mtype = media_type or ""
        if not mtype.lower().startswith("image/") or mtype == "image/":
            return None, loss(
                path,
                "media_type",
                LOSS_UNSUPPORTED_SEMANTIC,
                "IR image media type has no Chat Completions image_url equivalent",
            )
        return {
            "type": CONTENT_PART_TYPE_IMAGE_URL,
            "image_url": {"url": f"data:{mtype};base64,{data}"},
        }, None
    if has_url:
        u = url or ""
        if is_valid_https_url(u):
            return {
                "type": CONTENT_PART_TYPE_IMAGE_URL,
                "image_url": {"url": u},
            }, None
    return None, loss(
        path,
        "image",
        LOSS_UNSUPPORTED_SEMANTIC,
        "IR image has no supported Chat Completions image_url equivalent",
    )


def encode_user_content(blocks: list[Block], positions: list[int], path: str) -> tuple[Any, list[Loss]]:
    """N-CC-8 renders normal user content as a string when text-only and parts array with images."""
    parts: list[dict[str, Any]] = []
    text_chunks: list[str] = []
    has_image = False
    losses: list[Loss] = []

    for index, block in enumerate(blocks):
        original_index = positions[index] if index < len(positions) else index
        if isinstance(block, TextBlock):
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{original_index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Chat Completions carries no signature field on "
                        "content parts or tool_calls",
                    )
                )
            losses.extend(phase_omissions(f"{path}[{original_index}].phase", block.phase))
            p_dict: dict[str, Any] = {"type": CONTENT_PART_TYPE_TEXT, "text": block.text}
            pcb = openai_breakpoint(getattr(block, "native", ()))
            if pcb is not None:
                p_dict["prompt_cache_breakpoint"] = pcb
                has_image = True
            parts.append(p_dict)
            text_chunks.append(block.text)
            if block.citations:
                has_anthropic = any(c.source != "openai" for c in block.citations)
                has_openai = any(c.source == "openai" for c in block.citations)
                if has_anthropic:
                    losses.append(
                        loss(
                            f"{path}[{original_index}].citations",
                            "citations",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        )
                    )
                if has_openai:
                    losses.append(
                        loss(
                            f"{path}[{original_index}].citations",
                            "citations",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata",
                        )
                    )
        elif isinstance(block, CompactionBlock):
            losses.append(
                loss(
                    f"{path}[{original_index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic compaction block cannot be represented on the target face",
                )
            )
        elif isinstance(block, (ServerToolUseBlock, WebSearchToolResultBlock)):
            from oxa.ir import WEB_SEARCH_HISTORY_LOSS_DETAIL
            losses.append(loss(f"{path}[{original_index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, WEB_SEARCH_HISTORY_LOSS_DETAIL))
        elif isinstance(block, EncryptedContentBlock):
            losses.append(
                loss(
                    f"{path}[{original_index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    ENCRYPTED_CONTENT_LOSS_DETAIL,
                )
            )
        elif isinstance(block, ToolReferenceBlock):
            losses.append(
                loss(
                    f"{path}[{original_index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in Chat Completions",
                )
            )
        elif isinstance(block, RedactedThinkingBlock):
            losses.append(
                loss(
                    f"{path}[{original_index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                )
            )
        elif isinstance(block, ImageBlock):
            part, img_loss = encode_image_block(
                block.media_type, block.data, block.url, f"{path}[{original_index}]"
            )
            if img_loss is not None:
                losses.append(img_loss)
            elif part is not None:
                has_image = True
                pcb = openai_breakpoint(getattr(block, "native", ()))
                if pcb is not None:
                    part["prompt_cache_breakpoint"] = pcb
                parts.append(part)
        elif isinstance(block, AudioBlock):
            fmt = None
            if block.source.type == "inline":
                media = (block.source.media_type or "").lower()
                if media in ("audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave"):
                    fmt = "wav"
                elif media in ("audio/mpeg", "audio/mp3"):
                    fmt = "mp3"
            if fmt is None:
                losses.append(
                    loss(
                        f"{path}[{original_index}]",
                        "type",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "audio input has no representation on the target face",
                    )
                )
            else:
                has_image = True
                parts.append(
                    {
                        "type": "input_audio",
                        "input_audio": {
                            "data": block.source.data,
                            "format": fmt,
                        },
                    }
                )
        elif isinstance(block, DocumentBlock):
            s_count = sum(1 for x in (block.file_id, block.url, block.data) if x)
            if block.text or block.content_text or block.content:
                losses.append(
                    loss(
                        f"{path}[{original_index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "IR DocumentBlock carries conflicting file sources"
                        if s_count
                        else "IR DocumentBlock carries no supported file source",
                    )
                )
                continue
            if s_count == 0:
                losses.append(
                    loss(
                        f"{path}[{original_index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "IR DocumentBlock carries no supported file source",
                    )
                )
                continue
            if s_count > 1:
                losses.append(
                    loss(
                        f"{path}[{original_index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "IR DocumentBlock carries conflicting file sources",
                    )
                )
                continue
            if block.url:
                losses.append(
                    loss(
                        f"{path}[{original_index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Chat Completions file content parts do not support url sources; file dropped",
                    )
                )
                continue
            if block.data and block.media_type and block.media_type != "application/pdf":
                losses.append(
                    loss(
                        f"{path}[{original_index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Chat Completions file content parts do not support non-PDF media types; file dropped",
                    )
                )
                continue
            has_image = True
            pcb = openai_breakpoint(getattr(block, "native", ()))
            f_dict = {"type": "file", "file": {"file_id": block.file_id}} if block.file_id else {"type": "file", "file": {"file_data": block.data}}
            if pcb is not None:
                f_dict["prompt_cache_breakpoint"] = pcb
            parts.append(f_dict)
        else:
            losses.append(
                loss(
                    f"{path}[{original_index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Chat Completions user message",
                )
            )

    if has_image:
        return parts, losses
    return "".join(text_chunks), losses


def encode_assistant_message(
    blocks: list[Block],
    path: str,
    gemini_compat_output: bool = False,
    *,
    signature_gate: SignatureGate | None = None,
    message_index: int = -1,
) -> tuple[dict[str, Any], list[Loss]]:
    """N-CC-9 renders assistant text and tool_use blocks."""
    out: dict[str, Any] = {"role": ROLE_ASSISTANT}
    text_chunks: list[str] = []
    reasoning_chunks: list[str] = []
    has_reasoning = False
    refusal_val: str | None = None
    tool_calls: list[dict[str, Any]] = []
    losses: list[Loss] = []

    for index, block in enumerate(blocks):
        validate_block_standard_fields(block, f"{path}[{index}]")
        if isinstance(block, TextBlock):
            text_chunks.append(block.text)
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Chat Completions carries no signature field on "
                        "content parts or tool_calls",
                    )
                )
            losses.extend(phase_omissions(f"{path}[{index}].phase", block.phase))
            if block.citations:
                has_anthropic = any(c.source != "openai" for c in block.citations)
                has_openai = any(c.source == "openai" for c in block.citations)
                if has_anthropic:
                    losses.append(
                        loss(
                            f"{path}[{index}].citations",
                            "citations",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        )
                    )
                if has_openai:
                    losses.append(
                        loss(
                            f"{path}[{index}].citations",
                            "citations",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata",
                        )
                    )
        elif isinstance(block, EncryptedContentBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    ENCRYPTED_CONTENT_LOSS_DETAIL,
                )
            )
        elif isinstance(block, ToolReferenceBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in Chat Completions",
                )
            )
        elif isinstance(block, RedactedThinkingBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                )
            )
        elif isinstance(block, ThinkingBlock):
            has_reasoning = True
            reasoning_chunks.append(block.thinking)
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Chat Completions reasoning_content has no signature field; the opaque signature is dropped",
                    )
                )
            losses.extend(thinking_kind_omissions(f"{path}[{index}].kind", block.kind))
        elif isinstance(block, ToolUseBlock):
            call: dict[str, Any] = {"id": block.id, "type": TOOL_TYPE_FUNCTION, "function": {"name": block.name, "arguments": block.input}}
            if block.signature:
                if gemini_compat_output:
                    if signature_gate is not None:
                        resolved, _rejected = resolve_signature(
                            signature_gate,
                            request_signature_ref(message_index, index),
                            block,
                            f"{path}[{index}]",
                            losses,
                        )
                        if resolved:
                            call["extra_content"] = {
                                "google": {"thought_signature": resolved}
                            }
                    else:
                        call["extra_content"] = {
                            "google": {"thought_signature": block.signature}
                        }
                else:
                    losses.append(
                        loss(
                            f"{path}[{index}].signature",
                            "signature",
                            LOSS_UNMAPPED_FIELD,
                            "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)",
                        )
                    )
            tool_calls.append(call)
        elif isinstance(block, CustomToolUseBlock):
            tool_calls.append({
                "id": block.id,
                "type": "custom",
                "custom": {
                    "name": block.name,
                    "input": block.input,
                },
            })
        elif isinstance(block, WebSearchCallBlock):
            losses.append(loss(f"{path}[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Chat Completions equivalent"))
        elif isinstance(block, CompactionItemBlock):
            from oxa.ir import COMPACTION_ITEM_LOSS_DETAIL
            losses.append(loss(f"{path}[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, COMPACTION_ITEM_LOSS_DETAIL))
        elif isinstance(block, (ServerToolUseBlock, WebSearchToolResultBlock)):
            from oxa.ir import WEB_SEARCH_HISTORY_LOSS_DETAIL
            losses.append(loss(f"{path}[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, WEB_SEARCH_HISTORY_LOSS_DETAIL))
        elif isinstance(block, (CustomToolResultBlock, ApplyPatchToolUseBlock, ApplyPatchToolResultBlock)):
            losses.append(loss(f"{path}[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "unsupported block in assistant message"))
        elif isinstance(block, ImageBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "IR image block cannot be rendered in a Chat Completions assistant message",
                )
            )
        elif isinstance(block, ToolResultBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "IR tool_result block cannot be rendered in a Chat Completions assistant message",
                )
            )
        elif isinstance(block, RefusalBlock):
            losses.extend(phase_omissions(f"{path}[{index}].phase", block.phase))
            if refusal_val is None:
                refusal_val = block.refusal
                if block.category:
                    losses.append(
                        loss(
                            f"{path}[{index}].category",
                            "category",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            "Anthropic refusal category has no Chat Completions equivalent",
                        )
                    )
            else:
                losses.append(
                    loss(
                        f"{path}[{index}]",
                        "refusal",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Chat Completions supports only a single refusal; subsequent refusal block dropped",
                    )
                )
        elif isinstance(block, DocumentBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "IR DocumentBlock cannot be rendered in a Chat Completions assistant message",
                )
            )

    if refusal_val is not None:
        out["refusal"] = refusal_val
        if not text_chunks:
            out["content"] = None
        else:
            out["content"] = "".join(text_chunks)
    else:
        out["content"] = "".join(text_chunks)
    if has_reasoning:
        out["reasoning_content"] = "".join(reasoning_chunks)
    if tool_calls:
        out["tool_calls"] = tool_calls
    return out, losses


def encode_tool_result(block: Block, path: str) -> tuple[dict[str, Any], list[Loss]]:
    """N-CC-10 renders tool_result blocks as role:tool messages."""
    if not isinstance(block, ToolResultBlock):
        return {"role": ROLE_TOOL}, [
            loss(
                path,
                "content",
                LOSS_UNSUPPORTED_SEMANTIC,
                "IR block is not a tool_result block",
            )
        ]
    text_chunks: list[str] = []
    losses: list[Loss] = []
    for index, inner in enumerate(block.content):
        if isinstance(inner, TextBlock):
            text_chunks.append(inner.text)
            if inner.signature:
                losses.append(
                    loss(
                        f"{path}.content[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Chat Completions carries no signature field on "
                        "content parts or tool_calls",
                    )
                )
            losses.extend(phase_omissions(f"{path}.content[{index}].phase", inner.phase))
        elif isinstance(inner, AudioBlock):
            losses.append(
                loss(
                    f"{path}.content[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "audio input has no representation on the target face",
                )
            )
        else:
            losses.append(
                loss(
                    f"{path}.content[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Chat Completions tool result",
                )
            )
    if block.is_error:
        losses.append(
            loss(
                f"{path}.is_error",
                "is_error",
                LOSS_UNMAPPED_FIELD,
                "Chat Completions tool messages have no is_error field",
            )
        )
    return {
        "role": ROLE_TOOL,
        "content": "".join(text_chunks),
        "tool_call_id": block.tool_use_id,
    }, losses


def encode_custom_tool_result(block: CustomToolResultBlock, path: str) -> tuple[dict[str, Any], list[Loss]]:
    # Output losses come first; the status loss follows in encounter order
    # (IR lists output before status), matching the other faces.
    if isinstance(block.output, str):
        return {
            "role": ROLE_TOOL,
            "content": block.output,
            "tool_call_id": block.tool_use_id,
        }, _custom_status_losses(block, path)
    content_parts: list[dict[str, Any]] = []
    losses: list[Loss] = []
    for index, inner in enumerate(block.output or []):
        if isinstance(inner, TextBlock):
            content_parts.append({"type": CONTENT_PART_TYPE_TEXT, "text": inner.text})
            losses.extend(phase_omissions(f"{path}.output[{index}].phase", inner.phase))
        elif isinstance(inner, ImageBlock):
            part, img_loss = encode_image_block(inner.media_type, inner.data, inner.url, f"{path}.output[{index}]")
            if img_loss is not None:
                losses.append(img_loss)
            elif part is not None:
                content_parts.append(part)
        elif isinstance(inner, AudioBlock):
            losses.append(
                loss(
                    f"{path}.output[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "audio input has no representation on the target face",
                )
            )
        else:
            losses.append(
                loss(
                    f"{path}.output[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Chat Completions tool result",
                )
            )
    losses.extend(_custom_status_losses(block, path))
    return {
        "role": ROLE_TOOL,
        "content": content_parts,
        "tool_call_id": block.tool_use_id,
    }, losses


def _custom_status_losses(block: CustomToolResultBlock, path: str) -> list[Loss]:
    if block.status != "failed":
        return []
    return [
        loss(
            f"{path}.status",
            "status",
            LOSS_UNMAPPED_FIELD,
            "Chat Completions tool messages have no status field",
        )
    ]


def content_system(blocks: list[Block], path: str) -> tuple[list[SystemBlock], list[Loss]]:
    system: list[SystemBlock] = []
    losses: list[Loss] = []
    for index, block in enumerate(blocks):
        if isinstance(block, TextBlock):
            system.append(block)
        else:
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "only text blocks are supported in Chat Completions system messages",
                )
            )
    return system, losses
