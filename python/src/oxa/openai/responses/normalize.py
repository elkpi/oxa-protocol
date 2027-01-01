"""Normalization rules N-R-1 through N-R-12 (spec/11 §5)."""

from __future__ import annotations

import re
import urllib.parse
from typing import Any

import json
from dataclasses import replace
from oxa.ir.native import (
    NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
    PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
    NATIVE_SOURCE_OPENAI,
    NativeAnnotation,
    NativeOmission,
)
from oxa.ir import (
    EncryptedContentBlock,
    ENCRYPTED_CONTENT_LOSS_DETAIL,
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    TOOL_CHOICE_ANY,
    TOOL_CHOICE_AUTO,
    TOOL_CHOICE_NONE,
    TOOL_CHOICE_TOOL,
    ApplyPatchCreateFileOperation,
    ApplyPatchDeleteFileOperation,
    ApplyPatchOperation,
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    ApplyPatchUpdateFileOperation,
    Block,
    CustomToolResultBlock,
    CustomToolUseBlock,
    DocumentBlock,
    AudioBlock,
    AudioSource,
    ImageBlock,
    Loss,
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
    ServerToolUseBlock,
    WebSearchToolResultBlock,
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
from oxa.ir.standard_fields import phase_omissions
from oxa.openai.responses.standard_fields import apply_message_phase, decode_message_phase, decode_reasoning_content
from oxa.openai.responses.constants import (
    ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_FUNCTION_CALL_OUTPUT,
    ITEM_TYPE_CUSTOM_TOOL_CALL,
    ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT,
    ITEM_TYPE_MESSAGE,
    ITEM_TYPE_REASONING,
    ITEM_TYPE_WEB_SEARCH_CALL,
    PART_TYPE_INPUT_IMAGE,
    PART_TYPE_INPUT_TEXT,
    PART_TYPE_OUTPUT_TEXT,
    ROLE_ASSISTANT,
    ROLE_USER,
    TOOL_TYPE_FUNCTION,
    TOOL_TYPE_CUSTOM,
)
from oxa.openai.responses.constants import (
    TOOL_CHOICE_AUTO as RESP_TOOL_CHOICE_AUTO,
)
from oxa.openai.responses.constants import (
    TOOL_CHOICE_NONE as RESP_TOOL_CHOICE_NONE,
)
from oxa.openai.responses.constants import (
    TOOL_CHOICE_REQUIRED as RESP_TOOL_CHOICE_REQUIRED,
)


def loss(path: str, field_name: str, reason: str, detail: str) -> Loss:
    return Loss(path=path, field=field_name, reason=reason, detail=detail)


def is_empty_additional_tools(item: dict[str, Any]) -> bool:
    """Returns true for an explicit empty Responses tool inventory."""
    return (
        item.get("type") == "additional_tools"
        and isinstance(item.get("tools"), list)
        and len(item["tools"]) == 0
    )


def is_additional_tools(item: Any) -> bool:
    """Returns true for an explicit Responses tool inventory."""
    return isinstance(item, dict) and item.get("type") == "additional_tools"


def empty_additional_tools_loss(index: int) -> Loss:
    return loss(
        f"input[{index}].tools",
        "tools",
        LOSS_UNMAPPED_FIELD,
        "empty additional_tools inventory ignored",
    )


def is_valid_https_url(raw: str) -> bool:
    if not raw.startswith("https://"):
        return False
    if any(c.isspace() or ord(c) < 32 for c in raw):
        return False
    parsed = urllib.parse.urlsplit(raw)
    return bool(parsed.scheme == "https" and parsed.netloc)


def decode_content(
    content: Any, path: str, is_user: bool = True
) -> tuple[list[Block], list[Loss]]:
    """Decodes content (string or content-part list) into IR blocks."""
    if content is None:
        return [TextBlock(text="")], []
    if isinstance(content, str):
        return [TextBlock(text=content)], []
    if isinstance(content, list):
        blocks: list[Block] = []
        losses: list[Loss] = []
        for index, part in enumerate(content):
            if isinstance(part, dict):
                part_blocks, part_losses = decode_content_part(
                    part, path, index, is_user=is_user
                )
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
    part: dict[str, Any], path: str, index: int, is_user: bool = True
) -> tuple[list[Block], list[Loss]]:
    pcb_ann: NativeAnnotation | None = None
    if "prompt_cache_breakpoint" in part:
        pcb = part["prompt_cache_breakpoint"]
        if not isinstance(pcb, dict):
            raise TypeError(f"responses: {path}[{index}].prompt_cache_breakpoint must be an object")
        _validate_prompt_cache_breakpoint_fields(
            pcb, f"responses: {path}[{index}].prompt_cache_breakpoint"
        )
        pcb_ann = NativeAnnotation(
            source=NATIVE_SOURCE_OPENAI,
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
    part: dict[str, Any], path: str, index: int, is_user: bool = True
) -> tuple[list[Block], list[Loss]]:
    kind = part.get("type", "")
    if kind == PART_TYPE_INPUT_TEXT:
        return [TextBlock(text=part.get("text", ""))], []
    if kind == PART_TYPE_INPUT_IMAGE:
        img_url = part.get("image_url", "")
        if isinstance(img_url, dict):
            raw_url = img_url.get("url", "")
        else:
            raw_url = str(img_url) if img_url else ""
        block, img_loss = decode_image_url(raw_url, f"{path}[{index}].image_url")
        if img_loss is not None:
            return [], [img_loss]
        return [block], []
    if kind == PART_TYPE_OUTPUT_TEXT:
        return [TextBlock(text=part.get("text", ""))], []
    if kind == "refusal":
        ref = part.get("refusal")
        if ref is None or not isinstance(ref, str):
            raise TypeError(f"responses: {path}[{index}].refusal must be a string")
        if is_user:
            return [], [
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses content part type 'refusal' has no IR equivalent in user messages",
                )
            ]
        return [RefusalBlock(refusal=ref)], []
    if kind == "input_audio":
        if not is_user:
            return [], [
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "audio input has no representation on the target face",
                )
            ]
        return _decode_audio_part(part, f"{path}[{index}]")
    if kind == "input_file":
        if not is_user:
            return [], [
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses content part type 'input_file' has no IR equivalent",
                )
            ]
        count = sum(1 for k in ("file_id", "file_url", "file_data") if part.get(k) is not None)
        if count != 1:
            raise ValueError(f"responses: {path}[{index}]: input_file must specify exactly one of file_id, file_url, or file_data")
        losses = []
        if "filename" in part and part["filename"] is not None:
            if not isinstance(part["filename"], str):
                raise TypeError(f"{path}[{index}].filename must be a string")
            losses.append(loss(f"{path}[{index}].filename", "filename", LOSS_UNMAPPED_FIELD, "Responses input_file filename has no IR equivalent"))
        if "detail" in part and part["detail"] is not None:
            if not isinstance(part["detail"], str):
                raise TypeError(f"{path}[{index}].detail must be a string")
            losses.append(loss(f"{path}[{index}].detail", "detail", LOSS_UNMAPPED_FIELD, "Responses input_file detail has no IR equivalent"))
        if part.get("file_id") is not None:
            fid = part["file_id"]
            if not isinstance(fid, str) or not fid:
                raise TypeError(f"{path}[{index}].file_id must be a non-empty string")
            return [DocumentBlock(file_id=fid)], losses
        if part.get("file_url") is not None:
            furl = part["file_url"]
            if not isinstance(furl, str) or not furl:
                raise TypeError(f"{path}[{index}].file_url must be a non-empty string")
            return [DocumentBlock(url=furl)], losses
        fdata = part["file_data"]
        if not isinstance(fdata, str) or not fdata:
            raise TypeError(f"{path}[{index}].file_data must be a non-empty string")
        if fdata.startswith("data:"):
            idx = fdata.find(";base64,")
            if idx == -1:
                raise ValueError(f"responses: {path}[{index}].file_data: malformed data file URL")
            mt = fdata[5:idx] or "application/pdf"
            payload = fdata[idx + len(";base64,"):]
            return [DocumentBlock(data=payload, media_type=mt)], losses
        return [DocumentBlock(data=fdata, media_type="application/pdf")], losses
    return [], [
        loss(
            f"{path}[{index}]",
            "type",
            LOSS_UNSUPPORTED_SEMANTIC,
            f"Responses content part type {kind!r} has no IR equivalent",
        )
    ]


def decode_image_url(raw: str, path: str) -> tuple[ImageBlock, Loss | None]:
    if raw.startswith("https:"):
        if is_valid_https_url(raw):
            return ImageBlock(url=raw), None
        return ImageBlock(url=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "malformed https image URL has no IR equivalent",
        )
    if not raw.startswith("data:"):
        return ImageBlock(url=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "only https and base64 data image URLs are supported",
        )
    without_prefix = raw[5:]
    if "," not in without_prefix:
        return ImageBlock(url=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "malformed data image URL has no IR equivalent",
        )
    metadata, data = without_prefix.split(",", 1)
    if not metadata.endswith(";base64"):
        return ImageBlock(url=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "malformed data image URL has no IR equivalent",
        )
    media_type = metadata[:-7]
    if not media_type.lower().startswith("image/") or media_type == "image/":
        return ImageBlock(url=""), loss(
            path,
            "image_url",
            LOSS_UNSUPPORTED_SEMANTIC,
            "non-image data URL has no IR equivalent",
        )
    return ImageBlock(media_type=media_type, data=data), None


def decode_apply_patch_operation(wire: Any, path: str) -> tuple[ApplyPatchOperation | None, Loss | None]:
    if not isinstance(wire, dict):
        raise ValueError(f"responses: {path}.operation is required")
    kind = wire.get("type")
    if not isinstance(kind, str) or not kind:
        raise ValueError(f"responses: {path}.operation.type is required")
    if kind not in ("create_file", "update_file", "delete_file"):
        return None, loss(path, "operation", LOSS_UNSUPPORTED_SEMANTIC, f"unsupported operation type {kind!r}")
    file_path = wire.get("path")
    if not isinstance(file_path, str):
        raise ValueError(f"responses: {path}.operation.path must be a string")
    if kind in ("create_file", "update_file"):
        diff = wire.get("diff")
        if not isinstance(diff, str):
            raise ValueError(f"responses: {path}.operation.diff is required for {kind}")
        op_cls = ApplyPatchCreateFileOperation if kind == "create_file" else ApplyPatchUpdateFileOperation
        return op_cls(path=file_path, diff=diff), None
    if kind == "delete_file":
        return ApplyPatchDeleteFileOperation(path=file_path), None
    return None, loss(path, "operation", LOSS_UNSUPPORTED_SEMANTIC, f"unsupported operation type {kind!r}")


def decode_apply_patch_call_status(status: Any, path: str) -> tuple[str | None, Loss | None]:
    if not isinstance(status, str) or not status:
        raise ValueError(f"responses: {path}.status is required")
    if status in ("in_progress", "completed"):
        return status, None
    return None, loss(f"{path}.status", "status", LOSS_UNMAPPED_VALUE, f"unknown apply_patch_call status {status!r}")


def decode_apply_patch_result_status(status: Any, path: str) -> tuple[str | None, Loss | None]:
    if not isinstance(status, str) or not status:
        raise ValueError(f"responses: {path}.status is required")
    if status in ("completed", "failed"):
        return status, None
    return None, loss(f"{path}.status", "status", LOSS_UNMAPPED_VALUE, f"unknown apply_patch_call_output status {status!r}")


def encode_apply_patch_operation(op: ApplyPatchOperation) -> dict[str, Any]:
    if isinstance(op, (ApplyPatchCreateFileOperation, ApplyPatchUpdateFileOperation)):
        return {"type": op.type, "path": op.path, "diff": op.diff}
    if isinstance(op, ApplyPatchDeleteFileOperation):
        return {"type": op.type, "path": op.path}
    raise ValueError(f"responses: unknown apply patch operation {type(op)}")


def precheck_apply_patch_pairs(
    items: list[dict[str, Any]],
) -> tuple[dict[int, Block], dict[int, Block], set[int], list[Loss]]:
    decoded_calls: dict[int, Block] = {}
    decoded_results: dict[int, Block] = {}
    dropped: set[int] = set()
    losses: list[Loss] = []

    i = 0
    while i < len(items):
        item = items[i]
        if not isinstance(item, dict):
            i += 1
            continue
        if item.get("type") == "apply_patch_call_output":
            raise ValueError(f"responses: input[{i}]: apply_patch tool result without preceding tool calls (INV-3)")
        kind = item.get("type", "")
        role = item.get("role", "")
        is_assistant = (
            (kind in ("", ITEM_TYPE_MESSAGE) and role == ROLE_ASSISTANT)
            or kind
            in (
                ITEM_TYPE_FUNCTION_CALL,
                ITEM_TYPE_CUSTOM_TOOL_CALL,
                "apply_patch_call",
                ITEM_TYPE_REASONING,
                ITEM_TYPE_WEB_SEARCH_CALL,
            )
        )
        if not is_assistant:
            i += 1
            continue

        calls: list[dict[str, Any]] = []
        seen_call_ids: set[str] = set()
        a_start = i
        while a_start < len(items):
            it = items[a_start]
            if isinstance(it, dict) and is_additional_tools(it):
                a_start += 1
                continue
            if not isinstance(it, dict):
                break
            k = it.get("type", "")
            r = it.get("role", "")
            cur_kind = ""
            if k == ITEM_TYPE_FUNCTION_CALL:
                cur_kind = "function"
            elif k == ITEM_TYPE_CUSTOM_TOOL_CALL:
                cur_kind = "custom"
            elif k == "apply_patch_call":
                cur_kind = "apply_patch"
            elif k in (ITEM_TYPE_REASONING, ITEM_TYPE_WEB_SEARCH_CALL) or (k in ("", ITEM_TYPE_MESSAGE) and r == ROLE_ASSISTANT):
                pass
            else:
                break
            if cur_kind:
                cid = it.get("call_id", "")
                if cur_kind == "apply_patch" and not cid:
                    raise ValueError(f"responses: input[{a_start}]: apply_patch tool call requires nonempty call_id (INV-3)")
                if cid in seen_call_ids:
                    raise ValueError(f"responses: input[{a_start}]: duplicate call_id {cid!r} in turn (INV-3)")
                seen_call_ids.add(cid)
                calls.append({"call_id": cid, "kind": cur_kind, "index": a_start})
            a_start += 1

        results: list[dict[str, Any]] = []
        o_start = a_start
        while o_start < len(items):
            it = items[o_start]
            if isinstance(it, dict) and is_additional_tools(it):
                o_start += 1
                continue
            if not isinstance(it, dict):
                break
            k = it.get("type", "")
            matched_kind = ""
            if k == ITEM_TYPE_FUNCTION_CALL_OUTPUT:
                matched_kind = "function"
            elif k == ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT:
                matched_kind = "custom"
            elif k == "apply_patch_call_output":
                matched_kind = "apply_patch"
            else:
                break
            cid = it.get("call_id", "")
            if matched_kind == "apply_patch" and not cid:
                raise ValueError(f"responses: input[{o_start}]: apply_patch tool result requires nonempty call_id (INV-3)")
            results.append({"call_id": cid, "kind": matched_kind, "index": o_start})
            o_start += 1

        has_apply_patch = any(c["kind"] == "apply_patch" for c in calls) or any(r["kind"] == "apply_patch" for r in results)

        if has_apply_patch:
            if len(calls) != len(results):
                raise ValueError(f"responses: tool calls count ({len(calls)}) and results count ({len(results)}) mismatch (INV-3)")
            for k in range(len(calls)):
                if calls[k]["call_id"] != results[k]["call_id"] or calls[k]["kind"] != results[k]["kind"]:
                    raise ValueError("responses: tool result identity/type/order mismatch (INV-3)")

            for k in range(len(calls)):
                if calls[k]["kind"] != "apply_patch":
                    continue
                c_idx = calls[k]["index"]
                o_idx = results[k]["index"]
                c_item = items[c_idx]
                o_item = items[o_idx]

                op, op_loss = decode_apply_patch_operation(c_item.get("operation"), f"input[{c_idx}]")
                c_status, cs_loss = decode_apply_patch_call_status(c_item.get("status"), f"input[{c_idx}]")
                r_status, rs_loss = decode_apply_patch_result_status(o_item.get("status"), f"input[{o_idx}]")
                out = o_item.get("output")
                if out is not None and not isinstance(out, str):
                    raise ValueError(f"responses: input[{o_idx}].output must be a string")

                has_call_loss = op_loss is not None or cs_loss is not None
                has_res_loss = rs_loss is not None

                if has_call_loss or has_res_loss:
                    dropped.add(c_idx)
                    dropped.add(o_idx)
                    if has_call_loss:
                        if op_loss is not None:
                            losses.append(op_loss)
                        if cs_loss is not None:
                            losses.append(cs_loss)
                    else:
                        losses.append(loss(f"input[{c_idx}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "paired apply_patch result has unsupported semantic"))
                    if has_res_loss:
                        if rs_loss is not None:
                            losses.append(rs_loss)
                    else:
                        losses.append(loss(f"input[{o_idx}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "paired apply_patch call has unsupported semantic"))
                else:
                    decoded_calls[c_idx] = ApplyPatchToolUseBlock(
                        id=c_item.get("call_id", ""),
                        status=c_status,
                        operation=op,
                    )
                    decoded_results[o_idx] = ApplyPatchToolResultBlock(
                        tool_use_id=o_item.get("call_id", ""),
                        status=r_status,
                        output=out,
                    )

        i = o_start

    return decoded_calls, decoded_results, dropped, losses


def capture_additional_tools(item: dict[str, Any], index: int, content_index: int, groups: list[Any]) -> None:
    groups.append({"item": item, "index": index, "message_index": None, "content_index": content_index})


def decode_assistant_run(
    items: list[dict[str, Any]],
    start: int,
    decoded_calls: dict[int, Block] | None = None,
    dropped: set[int] | None = None,
    groups: list[Any] | None = None,
) -> tuple[IrMessage | None, int, list[Loss]]:
    """N-R-5 merges assistant items and function-call items into one assistant message."""
    thinkings: list[Block] = []
    text: list[Block] = []
    calls: list[Block] = []
    losses: list[Loss] = []
    index = start

    while index < len(items):
        item = items[index]
        kind = item.get("type", "")
        if is_additional_tools(item):
            if groups is not None: capture_additional_tools(item, index, len(thinkings) + len(text) + len(calls), groups)
            index += 1
            continue
        if kind == ITEM_TYPE_WEB_SEARCH_CALL:
            from oxa.openai.responses.web_search import decode_web_search_item

            block, call_losses = decode_web_search_item(item, f"input[{index}]")
            losses.extend(call_losses)
            calls.append(block)
            index += 1
            continue
        if kind == ITEM_TYPE_REASONING:
            for part_index, part in enumerate(item.get("summary", [])):
                part_type = part.get("type", "")
                if part_type in (PART_TYPE_OUTPUT_TEXT, "summary_text"):
                    if part.get("annotations"):
                        losses.append(
                            loss(
                                f"input[{index}].summary[{part_index}].annotations",
                                "annotations",
                                LOSS_UNMAPPED_FIELD,
                                "Responses reasoning summary annotations have no IR equivalent",
                            )
                        )
                    thinkings.append(ThinkingBlock(thinking=part.get("text", "")))
                else:
                    losses.append(
                        loss(
                            f"input[{index}].summary[{part_index}]",
                            "type",
                            LOSS_UNSUPPORTED_SEMANTIC,
                            f"Responses reasoning summary type {part_type!r} has no IR equivalent",
                        )
                    )
            content_blocks, content_losses = decode_reasoning_content(item.get("content"), f"input[{index}].content")
            thinkings.extend(content_blocks)
            losses.extend(content_losses)
            enc = item.get("encrypted_content")
            if enc is not None and not isinstance(enc, str):
                raise ValueError(f"responses: input[{index}].encrypted_content must be a string")
            if enc:
                thinkings.append(EncryptedContentBlock(data=enc))
            index += 1
            continue
        if kind == "apply_patch_call":
            if dropped is not None and index in dropped:
                index += 1
                continue
            if decoded_calls is not None and index in decoded_calls:
                calls.append(decoded_calls[index])
                index += 1
                continue
            raise ValueError(f"responses: input[{index}]: unpaired apply_patch_call (INV-3)")
        if kind == ITEM_TYPE_FUNCTION_CALL:
            raw_name = item.get("name", "")
            ns = item.get("namespace", "")
            final_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
            calls.append(ToolUseBlock(id=item.get("call_id", ""), name=final_name, input=item.get("arguments", "")))
            index += 1
            continue
        if kind == ITEM_TYPE_CUSTOM_TOOL_CALL:
            if "input" not in item:
                raise ValueError(f"responses: input[{index}].input is missing")
            raw_name = item.get("name", "")
            ns = item.get("namespace", "")
            final_name = f"{ns}.{raw_name}" if ns and not raw_name.startswith(ns + ".") else raw_name
            calls.append(CustomToolUseBlock(id=item.get("call_id", ""), name=final_name, input=item["input"]))
            index += 1
            continue

        if kind not in ("", ITEM_TYPE_MESSAGE) or item.get("role") != ROLE_ASSISTANT:
            break

        blocks, b_losses = decode_content(item.get("content"), f"input[{index}].content", is_user=False)
        phase, phase_losses = decode_message_phase(item.get("phase"), f"input[{index}]")
        losses.extend(b_losses)
        losses.extend(phase_losses)
        losses.extend(apply_message_phase(blocks, phase, f"input[{index}]"))
        text.extend(blocks)
        index += 1

    content = thinkings + text + calls
    if not content:
        return None, index, losses
    return IrMessage(role=IR_ROLE_ASSISTANT, content=content), index, losses


def decode_output_run(
    items: list[dict[str, Any]],
    start: int,
    decoded_results: dict[int, Block] | None = None,
    dropped: set[int] | None = None,
    groups: list[Any] | None = None,
) -> tuple[IrMessage | None, int, list[Loss]]:
    """Merge maximal function/custom result runs into a single user turn."""
    content: list[Block] = []
    losses: list[Loss] = []
    index = start
    while index < len(items):
        item = items[index]
        if is_additional_tools(item):
            if groups is not None: capture_additional_tools(item, index, len(content), groups)
            index += 1
            continue
        if item.get("type") not in (
            ITEM_TYPE_FUNCTION_CALL_OUTPUT,
            ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT,
            "apply_patch_call_output",
        ):
            break
        if item.get("type") == "apply_patch_call_output":
            if dropped is not None and index in dropped:
                index += 1
                continue
            if decoded_results is not None and index in decoded_results:
                content.append(decoded_results[index])
                index += 1
                continue
            raise ValueError(f"responses: input[{index}]: unpaired apply_patch_call_output (INV-3)")
        if item.get("type") == ITEM_TYPE_FUNCTION_CALL_OUTPUT:
            raw_output = item.get("output")
            if isinstance(raw_output, str):
                blocks: list[Block] = [TextBlock(text=raw_output)]
            elif isinstance(raw_output, list):
                blocks = []
                for part_index, part in enumerate(raw_output):
                    path = f"input[{index}].output[{part_index}]"
                    if not isinstance(part, dict):
                        raise ValueError(f"responses: {path} must be an object")
                    ptype = part.get("type", "")
                    if ptype == PART_TYPE_INPUT_TEXT:
                        blocks.append(TextBlock(text=part.get("text", "")))
                    elif ptype == "input_audio":
                        audio_blocks, audio_losses = _decode_audio_part(part, path)
                        blocks.extend(audio_blocks)
                        losses.extend(audio_losses)
                    else:
                        losses.append(loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC))
            else:
                raise ValueError(f"responses: input[{index}].output must be a string or array")
            content.append(ToolResultBlock(tool_use_id=item.get("call_id", ""), content=blocks))
        else:
            if "output" not in item:
                raise ValueError(f"responses: input[{index}].output is missing")
            output = item["output"]
            if isinstance(output, str):
                content.append(CustomToolResultBlock(tool_use_id=item.get("call_id", ""), output=output))
            elif isinstance(output, list):
                mapped: list[TextBlock | ImageBlock | AudioBlock] = []
                for part_index, part in enumerate(output):
                    path = f"input[{index}].output[{part_index}]"
                    if not isinstance(part, dict):
                        raise ValueError(f"responses: {path} must be an object")
                    ptype = part.get("type", "")
                    if ptype == PART_TYPE_INPUT_TEXT:
                        mapped.append(TextBlock(text=part.get("text", "")))
                    elif ptype == PART_TYPE_INPUT_IMAGE:
                        image, img_loss = decode_image_url(part.get("image_url", ""), f"{path}.image_url")
                        if img_loss is None and isinstance(image, ImageBlock):
                            mapped.append(image)
                        else:
                            losses.append(img_loss)
                    elif ptype == "input_audio":
                        audio_blocks, audio_losses = _decode_audio_part(part, path)
                        mapped.extend(audio_blocks)
                        losses.extend(audio_losses)
                    else:
                        losses.append(loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "custom tool output content is not supported"))
                content.append(CustomToolResultBlock(tool_use_id=item.get("call_id", ""), output=mapped))
            else:
                raise ValueError(f"responses: input[{index}].output must be a string or array")
        index += 1
    if not content:
        return None, index, losses
    return IrMessage(role=IR_ROLE_USER, content=content), index, losses


def decode_tool_choice(value: Any) -> tuple[ToolChoice | None, list[Loss]]:
    """N-R-9 maps Responses tool choice forms to the IR modes."""
    if value is None:
        return None, []
    if isinstance(value, str):
        if value == RESP_TOOL_CHOICE_AUTO:
            return ToolChoice(mode=TOOL_CHOICE_AUTO), []
        if value == RESP_TOOL_CHOICE_NONE:
            return ToolChoice(mode=TOOL_CHOICE_NONE), []
        if value == RESP_TOOL_CHOICE_REQUIRED:
            return ToolChoice(mode=TOOL_CHOICE_ANY), []
        return None, [
            loss(
                "tool_choice",
                "tool_choice",
                LOSS_UNSUPPORTED_SEMANTIC,
                f"Responses tool_choice {value!r} has no IR equivalent",
            )
        ]
    if isinstance(value, dict):
        kind = value.get("type", "")
        name = value.get("name", "")
        ns = value.get("namespace", "")
        if ns and not name.startswith(ns + "."):
            name = f"{ns}.{name}"
        if kind == "apply_patch":
            return ToolChoice(mode=TOOL_CHOICE_TOOL, tool_type="apply_patch"), []
        if kind in (TOOL_TYPE_FUNCTION, TOOL_TYPE_CUSTOM) and name:
            return ToolChoice(mode=TOOL_CHOICE_TOOL, name=name, tool_type=kind), []
        return None, [loss("tool_choice", "tool_choice", LOSS_UNSUPPORTED_SEMANTIC, "only named function or custom Responses tool_choice values are supported")]
    return None, [
        loss(
            "tool_choice",
            "tool_choice",
            LOSS_UNSUPPORTED_SEMANTIC,
            "Responses tool_choice has no IR equivalent",
        )
    ]


def encode_tool_choice(choice: ToolChoice | None) -> tuple[Any | None, Loss | None]:
    if choice is None:
        return None, None
    if choice.mode == TOOL_CHOICE_AUTO:
        return RESP_TOOL_CHOICE_AUTO, None
    if choice.mode == TOOL_CHOICE_NONE:
        return RESP_TOOL_CHOICE_NONE, None
    if choice.mode == TOOL_CHOICE_ANY:
        return RESP_TOOL_CHOICE_REQUIRED, None
    if choice.mode == TOOL_CHOICE_TOOL:
        if choice.tool_type == "apply_patch":
            return {"type": "apply_patch"}, None
        if choice.name:
            kind = TOOL_TYPE_CUSTOM if choice.tool_type == "custom" else TOOL_TYPE_FUNCTION
            dot_idx = choice.name.find(".")
            if dot_idx > 0:
                return {
                    "type": kind,
                    "namespace": choice.name[:dot_idx],
                    "name": choice.name[dot_idx + 1:],
                }, None
            return {"type": kind, "name": choice.name}, None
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
        f"IR tool_choice mode {choice.mode!r} has no Responses equivalent",
    )


def encode_image_block(
    media_type: str | None,
    data: str | None,
    url: str | None,
    path: str,
) -> tuple[dict[str, Any] | None, Loss | None]:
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
                "IR image media type has no Responses input_image equivalent",
            )
        return {
            "type": PART_TYPE_INPUT_IMAGE,
            "image_url": f"data:{mtype};base64,{data}",
        }, None
    if has_url:
        u = url or ""
        if is_valid_https_url(u):
            return {
                "type": PART_TYPE_INPUT_IMAGE,
                "image_url": u,
            }, None
    return None, loss(
        path,
        "image",
        LOSS_UNSUPPORTED_SEMANTIC,
        "IR image has no supported Responses input_image equivalent",
    )


def encode_user_content(
    blocks: list[Block], positions: list[int], path: str, official_audio_output: bool = False
) -> tuple[Any, list[Loss]]:
    parts: list[dict[str, Any]] = []
    text_chunks: list[str] = []
    has_image = False
    other_blocks = 0
    losses: list[Loss] = []

    for index, block in zip(positions, blocks, strict=True):
        if isinstance(block, TextBlock):
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses carries no signature on message content parts "
                        "or function_call items",
                    )
                )
            p_dict: dict[str, Any] = {"type": PART_TYPE_INPUT_TEXT, "text": block.text}
            for ann in getattr(block, "native", ()):
                if ann.source == "openai" and ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT:
                    from oxa.ir.native import openai_breakpoint
                    parsed = openai_breakpoint(getattr(block, "native", ()))
                    if parsed is not None:
                        p_dict["prompt_cache_breakpoint"] = parsed
                    other_blocks += 1
                    break
            parts.append(p_dict)
            text_chunks.append(block.text)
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
            other_blocks += 1
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    ENCRYPTED_CONTENT_LOSS_DETAIL,
                )
            )
        elif isinstance(block, ToolReferenceBlock):
            other_blocks += 1
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Responses item",
                )
            )
        elif isinstance(block, RedactedThinkingBlock):
            other_blocks += 1
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                )
            )
        elif isinstance(block, ImageBlock):
            part, img_loss = encode_image_block(
                block.media_type, block.data, block.url, f"{path}[{index}]"
            )
            if img_loss is not None:
                losses.append(img_loss)
                continue
            if part is not None:
                has_image = True
                other_blocks += 1
                for ann in getattr(block, "native", ()):
                    if ann.source == "openai" and ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT:
                        from oxa.ir.native import openai_breakpoint
                        parsed = openai_breakpoint(getattr(block, "native", ()))
                        if parsed is not None:
                            part["prompt_cache_breakpoint"] = parsed
                        break
                parts.append(part)
        elif isinstance(block, AudioBlock):
            encoded_audio = _encode_audio_part(
                block, f"{path}[{index}]", losses, official_audio_output
            )
            if encoded_audio is not None:
                other_blocks += 1
                parts.append(encoded_audio)
        elif isinstance(block, DocumentBlock):
            other_blocks += 1
            s_count = sum(1 for x in (block.file_id, block.url, block.data) if x)
            if block.text or block.content_text or block.content:
                losses.append(
                    loss(
                        f"{path}[{index}]",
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
                        f"{path}[{index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "IR DocumentBlock carries no supported file source",
                    )
                )
                continue
            if s_count > 1:
                losses.append(
                    loss(
                        f"{path}[{index}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "IR DocumentBlock carries conflicting file sources",
                    )
                )
                continue
            from oxa.ir.native import openai_breakpoint
            pcb = openai_breakpoint(getattr(block, "native", ()))
            f_dict: dict[str, Any]
            if block.file_id:
                f_dict = {"type": "input_file", "file_id": block.file_id}
            elif block.url:
                f_dict = {"type": "input_file", "file_url": block.url}
            else:
                f_dict = {"type": "input_file", "file_data": block.data}
            if pcb is not None:
                f_dict["prompt_cache_breakpoint"] = pcb
            parts.append(f_dict)
        elif isinstance(block, (ServerToolUseBlock, WebSearchToolResultBlock)):
            other_blocks += 1
            from oxa.ir import WEB_SEARCH_HISTORY_LOSS_DETAIL
            losses.append(loss(f"{path}[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, WEB_SEARCH_HISTORY_LOSS_DETAIL))
        else:
            other_blocks += 1
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Responses user message item",
                )
            )

    if len(text_chunks) <= 1 and not has_image and other_blocks == 0:
        return "".join(text_chunks), losses
    return parts, losses


def encode_user_message(
    message: IrMessage,
    path: str,
    offset: int = 0,
    official_audio_output: bool = False,
) -> tuple[list[dict[str, Any]], list[Loss]]:
    normal: list[Block] = []
    normal_positions: list[int] = []
    results: list[ToolResultBlock | CustomToolResultBlock | ApplyPatchToolResultBlock] = []
    result_positions: list[int] = []
    first_normal: int | None = None
    last_result: int | None = None
    losses: list[Loss] = []

    for pos, block in enumerate(message.content, offset):
        if isinstance(block, (ToolResultBlock, CustomToolResultBlock, ApplyPatchToolResultBlock)):
            results.append(block)
            result_positions.append(pos)
            last_result = pos
        else:
            if first_normal is None:
                first_normal = pos
            normal.append(block)
            normal_positions.append(pos)

    if first_normal is not None and last_result is not None and first_normal < last_result:
        losses.append(
            loss(
                path,
                "ordering",
                LOSS_DEGRADED,
                "Responses function_call_output items are hoisted ahead of user content; the source turn's relative ordering is lost",
            )
        )

    items: list[dict[str, Any]] = []
    for index, res in zip(result_positions, results, strict=True):
        if isinstance(res, ApplyPatchToolResultBlock):
            item_out: dict[str, Any] = {
                "type": "apply_patch_call_output",
                "call_id": res.tool_use_id,
                "status": res.status,
            }
            if res.output is not None:
                item_out["output"] = res.output
            items.append(item_out)
            continue
        if isinstance(res, CustomToolResultBlock):
            if isinstance(res.output, str):
                output = res.output
            else:
                output = []
                for c_idx, inner in enumerate(res.output):
                    if isinstance(inner, TextBlock):
                        output.append({"type": PART_TYPE_INPUT_TEXT, "text": inner.text})
                        losses.extend(
                            phase_omissions(
                                f"{path}.content[{index}].output[{c_idx}].phase",
                                inner.phase,
                            )
                        )
                    elif isinstance(inner, ImageBlock):
                        part, img_loss = encode_image_block(inner.media_type, inner.data, inner.url, f"{path}.content[{index}].output[{c_idx}]")
                        if img_loss is not None: losses.append(img_loss)
                        elif part is not None: output.append(part)
                    elif isinstance(inner, AudioBlock):
                        encoded_audio = _encode_audio_part(
                            inner,
                            f"{path}.content[{index}].output[{c_idx}]",
                            losses,
                            official_audio_output,
                        )
                        if encoded_audio is not None:
                            output.append(encoded_audio)
                    else:
                        losses.append(loss(f"{path}.content[{index}].output[{c_idx}]", "type", LOSS_UNSUPPORTED_SEMANTIC, "custom tool output content is not supported"))
            if res.status == "failed":
                losses.append(
                    loss(
                        f"{path}.content[{index}].status",
                        "status",
                        LOSS_UNMAPPED_FIELD,
                        "Responses custom_tool_call_output items have no status field",
                    )
                )
            items.append({"type": ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT, "call_id": res.tool_use_id, "output": output})
            continue
        out_chunks: list[str] = []
        output_parts: list[dict[str, Any]] = []
        has_non_text = False
        for c_idx, inner in enumerate(res.content):
            if isinstance(inner, TextBlock):
                out_chunks.append(inner.text)
                output_parts.append({"type": PART_TYPE_INPUT_TEXT, "text": inner.text})
                if inner.signature:
                    losses.append(
                        loss(
                            f"{path}.content[{index}].content[{c_idx}].signature",
                            "signature",
                            LOSS_UNMAPPED_FIELD,
                            "Responses carries no signature on message content parts "
                        "or function_call items",
                        )
                    )
                losses.extend(
                    phase_omissions(
                        f"{path}.content[{index}].content[{c_idx}].phase",
                        inner.phase,
                    )
                )
            elif isinstance(inner, AudioBlock):
                encoded_audio = _encode_audio_part(
                    inner,
                    f"{path}.content[{index}].content[{c_idx}]",
                    losses,
                    official_audio_output,
                )
                if encoded_audio is not None:
                    has_non_text = True
                    output_parts.append(encoded_audio)
            else:
                losses.append(
                    loss(
                        f"{path}.content[{index}].content[{c_idx}]",
                        "content",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "this IR block cannot be rendered in a Responses function_call_output item",
                    )
                )
        if res.is_error:
            losses.append(
                loss(
                    f"{path}.content[{index}].is_error",
                    "is_error",
                    LOSS_UNMAPPED_FIELD,
                    "Responses function_call_output items have no is_error field",
                )
            )
        items.append(
            {
                "type": ITEM_TYPE_FUNCTION_CALL_OUTPUT,
                "call_id": res.tool_use_id,
                "output": output_parts if has_non_text else "".join(out_chunks),
            }
        )

    if normal or not results:
        groups: list[tuple[str | None, list[Block], list[int]]] = []
        for block, position in zip(normal, normal_positions, strict=True):
            phase = (block.phase or None) if isinstance(block, (TextBlock, RefusalBlock)) else None
            if not groups or groups[-1][0] != phase:
                groups.append((phase, [], []))
            groups[-1][1].append(block)
            groups[-1][2].append(position)
        if not groups:
            groups.append((None, [], []))
        for phase, blocks, positions in groups:
            content, c_losses = encode_user_content(
                blocks, positions, f"{path}.content", official_audio_output
            )
            item: dict[str, Any] = {"role": ROLE_USER, "content": content}
            if phase:
                item["phase"] = phase
            items.append(item)
            losses.extend(c_losses)

    return items, losses


def encode_assistant_message(
    blocks: list[Block],
    path: str,
) -> tuple[list[dict[str, Any]], list[Loss]]:
    reasoning_items: list[dict[str, Any]] = []
    cur_reasoning: dict[str, Any] | None = None
    message_runs: list[tuple[str | None, list[dict[str, Any]]]] = []
    calls: list[dict[str, Any]] = []
    losses: list[Loss] = []

    def append_part(phase: str | None, part: dict[str, Any]) -> None:
        phase = phase or None
        if not message_runs or message_runs[-1][0] != phase:
            message_runs.append((phase, []))
        message_runs[-1][1].append(part)

    for index, block in enumerate(blocks):
        if isinstance(block, RefusalBlock):
            if block.category:
                losses.append(
                    loss(
                        f"{path}[{index}].category",
                        "category",
                        LOSS_UNSUPPORTED_SEMANTIC,
                        "Anthropic refusal category has no Responses equivalent",
                    )
                )
            append_part(block.phase, {"type": "refusal", "refusal": block.refusal})
        elif isinstance(block, TextBlock):
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses carries no signature on message content parts "
                        "or function_call items",
                    )
                )
            append_part(block.phase, {"type": PART_TYPE_OUTPUT_TEXT, "text": block.text})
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
        elif isinstance(block, RedactedThinkingBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                )
            )
        elif isinstance(block, ToolReferenceBlock):
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "type",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Responses item",
                )
            )
        elif isinstance(block, EncryptedContentBlock):
            if not block.data:
                raise ValueError(f"responses: {path}[{index}].data: encrypted_content data is required")
            if cur_reasoning is not None and "encrypted_content" in cur_reasoning:
                cur_reasoning = None
            if cur_reasoning is None:
                cur_reasoning = {"summary": []}
                reasoning_items.append(cur_reasoning)
            cur_reasoning["encrypted_content"] = block.data
            cur_reasoning = None
        elif isinstance(block, ThinkingBlock):
            if cur_reasoning is not None and "encrypted_content" in cur_reasoning:
                cur_reasoning = None
            if cur_reasoning is None:
                cur_reasoning = {"summary": []}
                reasoning_items.append(cur_reasoning)
            if block.kind == "reasoning_text":
                cur_reasoning.setdefault("content", []).append(
                    {"type": "reasoning_text", "text": block.thinking}
                )
            else:
                cur_reasoning["summary"].append(
                    {"type": PART_TYPE_OUTPUT_TEXT, "text": block.thinking, "annotations": []}
                )
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses request reasoning items carry no provider signature",
                    )
                )
        elif isinstance(block, ApplyPatchToolUseBlock):
            calls.append({
                "type": "apply_patch_call",
                "call_id": block.id,
                "status": block.status,
                "operation": encode_apply_patch_operation(block.operation),
            })
        elif isinstance(block, WebSearchCallBlock):
            from oxa.ir.web_search import inspect_web_search, validate_web_search_extra
            inspect_web_search(block.id, block.status, block.action)
            validate_web_search_extra(block.extra)
            calls.append({
                **block.extra,
                "type": ITEM_TYPE_WEB_SEARCH_CALL,
                "id": block.id,
                "status": block.status,
                "action": block.action,
            })
        elif isinstance(block, (ServerToolUseBlock, WebSearchToolResultBlock)):
            from oxa.ir import WEB_SEARCH_HISTORY_LOSS_DETAIL
            losses.append(loss(f"{path}[{index}]", "type", LOSS_UNSUPPORTED_SEMANTIC, WEB_SEARCH_HISTORY_LOSS_DETAIL))
        elif isinstance(block, ToolUseBlock):
            if block.signature:
                losses.append(
                    loss(
                        f"{path}[{index}].signature",
                        "signature",
                        LOSS_UNMAPPED_FIELD,
                        "Responses carries no signature on message content parts "
                        "or function_call items",
                    )
                )
            dot_idx = block.name.find(".")
            call_dict = {"type": ITEM_TYPE_FUNCTION_CALL, "call_id": block.id, "arguments": block.input}
            if dot_idx > 0:
                call_dict["namespace"] = block.name[:dot_idx]
                call_dict["name"] = block.name[dot_idx + 1:]
            else:
                call_dict["name"] = block.name
            calls.append(call_dict)
        elif isinstance(block, CustomToolUseBlock):
            dot_idx = block.name.find(".")
            call_dict = {"type": ITEM_TYPE_CUSTOM_TOOL_CALL, "call_id": block.id, "input": block.input}
            if dot_idx > 0:
                call_dict["namespace"] = block.name[:dot_idx]
                call_dict["name"] = block.name[dot_idx + 1:]
            else:
                call_dict["name"] = block.name
            calls.append(call_dict)
        else:
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "this IR block cannot be rendered in a Responses assistant input item",
                )
            )

    items: list[dict[str, Any]] = []
    for r_item in reasoning_items:
        item_dict = {"type": ITEM_TYPE_REASONING, "summary": r_item["summary"]}
        if "content" in r_item:
            item_dict["content"] = r_item["content"]
        if "encrypted_content" in r_item:
            item_dict["encrypted_content"] = r_item["encrypted_content"]
        items.append(item_dict)
    if not message_runs and not blocks and not reasoning_items:
        message_runs.append((None, []))
    for phase, parts in message_runs:
        content = parts if any(part["type"] == "refusal" for part in parts) else "".join(part["text"] for part in parts)
        item_dict = {"role": ROLE_ASSISTANT, "content": content}
        if phase:
            item_dict["phase"] = phase
        items.append(item_dict)
    items.extend(calls)
    return items, losses


def content_system(blocks: list[Block], path: str) -> tuple[list[SystemBlock], list[Loss]]:
    out: list[SystemBlock] = []
    losses: list[Loss] = []
    for index, block in enumerate(blocks):
        if isinstance(block, TextBlock):
            out.append(block)
        else:
            losses.append(
                loss(
                    f"{path}[{index}]",
                    "content",
                    LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses input system messages carry only text content",
                )
            )
    return out, losses


def _decode_audio_part(
    part: dict[str, Any], path: str
) -> tuple[list[Block], list[Loss]]:
    has_nested = "input_audio" in part
    has_url = "audio_url" in part
    has_file = "file_id" in part
    if (1 if has_nested else 0) + (1 if has_url else 0) + (1 if has_file else 0) != 1:
        raise ValueError(f"responses: {path}: input_audio requires exactly one source")
    if has_nested:
        nested = part["input_audio"]
        if not isinstance(nested, dict):
            raise TypeError(f"{path}.input_audio must be an object")
        data = nested.get("data")
        fmt = nested.get("format")
        if not isinstance(data, str) or not isinstance(fmt, str) or not data or not fmt:
            raise TypeError(f"{path}.input_audio requires data and format")
        media = {"wav": "audio/wav", "mp3": "audio/mpeg"}.get(fmt)
        if media is None:
            return [], [
                loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "audio input has no representation on the target face")
            ]
        return [AudioBlock(source=AudioSource(type="inline", media_type=media, data=data))], []
    if has_file:
        fid = part["file_id"]
        if not isinstance(fid, str) or not fid:
            raise TypeError(f"{path}.file_id must be a non-empty string")
        return [
            AudioBlock(
                source=AudioSource(
                    type="reference",
                    provider="openai",
                    reference_type="file_id",
                    value=fid,
                )
            )
        ], []
    raw = part["audio_url"]
    if not isinstance(raw, str):
        raise TypeError(f"{path}.audio_url must be a string")
    comma = raw.find(",")
    marker = ";base64"
    if (
        raw[:5].lower() != "data:"
        or comma < 0
        or comma - 5 <= len(marker)
        or raw[5:comma][-len(marker):].lower() != marker
    ):
        return [], [
            loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "audio input has no representation on the target face")
        ]
    encoded_media = raw[5 : comma - len(marker)]
    try:
        media = urllib.parse.unquote_to_bytes(encoded_media).decode("utf-8")
    except UnicodeError:
        media = ""
    data = raw[comma + 1 :]
    if (
        re.search(r"%(?![0-9A-Fa-f]{2})", encoded_media)
        or not media.lower().startswith("audio/")
        or len(media) <= 6
        or not data
    ):
        return [], [
            loss(path, "type", LOSS_UNSUPPORTED_SEMANTIC, "audio input has no representation on the target face")
        ]
    return [AudioBlock(source=AudioSource(type="inline", media_type=media, data=data))], []


def _escape_mime_token(value: str, extra: str) -> str:
    return urllib.parse.quote(value, safe="-_.!~*'()" + extra)


def _split_mime_parameters(mime: str) -> list[str]:
    segments: list[str] = []
    start = 0
    in_quotes = False
    escaped = False
    for index, char in enumerate(mime):
        if in_quotes:
            if escaped:
                escaped = False
            elif char == "\\":
                escaped = True
            elif char == '"':
                in_quotes = False
            continue
        if char == '"':
            in_quotes = True
        elif char == ";":
            segments.append(mime[start:index])
            start = index + 1
    segments.append(mime[start:])
    return segments


def _trim_mime_space(value: str) -> str:
    """Remove ASCII padding around MIME separators (spec/19)."""
    return value.strip(" \t\r\n")


def _escape_audio_mime(mime: str) -> str:
    segments = _split_mime_parameters(mime)
    encoded = [_escape_mime_token(_trim_mime_space(segments[0]), "/")]
    for segment in segments[1:]:
        name, separator, value = _trim_mime_space(segment).partition("=")
        if separator:
            encoded.append(
                f"{_escape_mime_token(_trim_mime_space(name), '')}="
                f"{_escape_mime_token(_trim_mime_space(value), '/=')}"
            )
        else:
            encoded.append(_escape_mime_token(_trim_mime_space(segment), ""))
    return ";".join(encoded)


def _inline_audio_nested_format(media_type: str) -> str | None:
    key = media_type.lower()
    if key in ("audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave"):
        return "wav"
    if key in ("audio/mpeg", "audio/mp3"):
        return "mp3"
    return None


def _encode_audio_part(
    block: AudioBlock, path: str, losses: list[Loss], official_audio_output: bool = False
) -> dict[str, Any] | None:
    if block.source.type == "inline":
        fmt = (
            _inline_audio_nested_format(block.source.media_type)
            if official_audio_output
            else None
        )
        if fmt is not None:
            return {
                "type": "input_audio",
                "input_audio": {"data": block.source.data, "format": fmt},
            }
        media = _escape_audio_mime(block.source.media_type)
        return {
            "type": "input_audio",
            "audio_url": f"data:{media};base64,{block.source.data}",
        }
    if block.source.provider == "openai" and block.source.reference_type == "file_id":
        if block.source.media_type is not None:
            losses.append(loss(path, "media_type", LOSS_UNMAPPED_FIELD, "OpenAI audio file references carry no media_type"))
        return {"type": "input_audio", "file_id": block.source.value}
    losses.append(
        loss(
            path,
            "type",
            LOSS_UNSUPPORTED_SEMANTIC,
            "audio input has no representation on the target face",
        )
    )
    return None
