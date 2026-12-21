"""Responses mappings for standard phase, reasoning, and usage fields."""

from __future__ import annotations

from dataclasses import replace
from typing import Any

from oxa.ir import (
    CacheWriteTokensDetails,
    InputTokensDetails,
    Loss,
    OutputTokensDetails,
    RefusalBlock,
    TextBlock,
    ThinkingBlock,
    Usage,
)
from oxa.ir.native import CodecError
from oxa.ir.standard_fields import validate_count, validate_usage


def decode_message_phase(value: Any, path: str) -> tuple[str | None, list[Loss]]:
    if value is None:
        return None, []
    if not isinstance(value, str):
        raise TypeError(f"responses: {path}.phase must be a string or null")
    if value in ("commentary", "final_answer"):
        return value, []
    return None, [Loss(f"{path}.phase", "phase", "unmapped-value", f"unknown Responses message phase {value!r}")]


def apply_message_phase(blocks: list[Any], phase: str | None, path: str) -> list[Loss]:
    if phase is None:
        return []
    applied = False
    for index, block in enumerate(blocks):
        if isinstance(block, (TextBlock, RefusalBlock)):
            blocks[index] = replace(block, phase=phase)
            applied = True
    if not applied:
        return [Loss(f"{path}.phase", "phase", "unmapped-field", "Responses message phase has no text or refusal block carrier")]
    return []


def decode_reasoning_content(parts: Any, path: str) -> tuple[list[ThinkingBlock], list[Loss]]:
    if parts is None:
        return [], []
    if not isinstance(parts, list):
        raise TypeError(f"responses: {path} must be an array")
    blocks: list[ThinkingBlock] = []
    losses: list[Loss] = []
    for index, part in enumerate(parts):
        if not isinstance(part, dict):
            raise TypeError(f"responses: {path}[{index}] must be an object")
        kind = part.get("type", "")
        if kind != "reasoning_text":
            losses.append(Loss(f"{path}[{index}]", "type", "unsupported-semantic", f"Responses reasoning content type {kind!r} has no IR equivalent"))
            continue
        text = part.get("text", "")
        if not isinstance(text, str):
            raise TypeError(f"responses: {path}[{index}].text must be a string")
        blocks.append(ThinkingBlock(thinking=text, kind="reasoning_text"))
    return blocks, losses


def decode_usage(raw: Any) -> Usage:
    if raw is None:
        raw = {}
    if not isinstance(raw, dict):
        raise TypeError("responses: usage must be an object")

    def detail(primary: str, legacy: str) -> dict[str, Any] | None:
        first, second = raw.get(primary), raw.get(legacy)
        if first is not None and second is not None:
            raise ValueError(f"responses: usage has both {primary} and {legacy}")
        value = first if first is not None else second
        if value is not None and not isinstance(value, dict):
            raise TypeError(f"responses: usage.{primary} must be an object")
        return value

    input_detail = detail("input_tokens_details", "input_token_details")
    output_detail = detail("output_tokens_details", "output_token_details")
    parsed_input = None
    if input_detail is not None:
        if "cached_tokens" not in input_detail:
            raise TypeError("responses: usage.input_tokens_details.cached_tokens is required")
        try:
            cached = validate_count(input_detail["cached_tokens"], "usage.input_tokens_details.cached_tokens")
        except CodecError as exc:
            raise TypeError(str(exc)) from exc
        write = input_detail.get("cache_write_tokens")
        breakdown = input_detail.get("cache_write_tokens_details")
        if breakdown is not None and not isinstance(breakdown, dict):
            raise TypeError("responses: usage.input_tokens_details.cache_write_tokens_details must be an object")
        parsed_input = InputTokensDetails(
            cached_tokens=cached,
            cache_write_tokens=write,
            cache_write_tokens_details=(CacheWriteTokensDetails(
                ttl_30m_tokens=breakdown.get("ttl_30m_tokens"),
                ttl_12h_tokens=breakdown.get("ttl_12h_tokens"),
            ) if breakdown is not None else None),
        )
    parsed_output = None
    if output_detail is not None:
        if "reasoning_tokens" not in output_detail:
            raise TypeError("responses: usage.output_tokens_details.reasoning_tokens is required")
        parsed_output = OutputTokensDetails(reasoning_tokens=output_detail["reasoning_tokens"])
    usage = Usage(
        input_tokens=raw.get("input_tokens", 0),
        output_tokens=raw.get("output_tokens", 0),
        input_tokens_details=parsed_input,
        output_tokens_details=parsed_output,
    )
    try:
        validate_usage(usage)
    except CodecError as exc:
        raise TypeError(str(exc)) from exc
    return usage


def encode_usage(usage: Usage) -> dict[str, Any]:
    from oxa.ir.codec import _dump_usage

    wire = _dump_usage(usage)
    total = usage.input_tokens + usage.output_tokens
    if total > (1 << 63) - 1:
        raise TypeError("responses: derived total_tokens exceeds int64")
    wire["total_tokens"] = total
    return wire
