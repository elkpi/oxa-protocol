"""Validation and loss helpers for Responses-standard IR fields."""

from __future__ import annotations

from typing import Any

from oxa.ir.loss import Loss
from oxa.ir.native import CodecError
from oxa.ir.types import (
    CacheWriteTokensDetails,
    CustomToolResultBlock,
    InputTokensDetails,
    OutputTokensDetails,
    RefusalBlock,
    TextBlock,
    ThinkingBlock,
    ToolResultBlock,
    Usage,
)

_MAX_COUNT = (1 << 63) - 1


def optional_enum(value: Any, allowed: tuple[str, ...], path: str) -> str | None:
    """Validate an optional enum, treating an empty string as absent."""
    if value is None or value == "":
        return None
    if not isinstance(value, str) or value not in allowed:
        raise CodecError(f"ir: {path} has unsupported value {value!r}")
    return value


def validate_block_standard_fields(block: Any, path: str) -> None:
    """Validate standard fields, including blocks nested in tool results."""
    if isinstance(block, (TextBlock, RefusalBlock)):
        phase = block.phase
        if phase is not None and phase != "":
            if not isinstance(phase, str) or phase not in ("commentary", "final_answer"):
                raise CodecError(f"ir: {path}.phase has unsupported value {phase!r}")
    elif isinstance(block, ThinkingBlock):
        kind = block.kind
        if kind is not None and kind != "":
            if not isinstance(kind, str) or kind not in ("summary", "reasoning_text"):
                raise CodecError(f"ir: {path}.kind has unsupported value {kind!r}")
    elif isinstance(block, ToolResultBlock):
        for index, child in enumerate(block.content):
            validate_block_standard_fields(child, f"{path}.content[{index}]")
    elif isinstance(block, CustomToolResultBlock) and isinstance(block.output, list):
        for index, child in enumerate(block.output):
            validate_block_standard_fields(child, f"{path}.output[{index}]")


def validate_count(value: Any, path: str) -> int:
    if type(value) is not int or not 0 <= value <= _MAX_COUNT:
        raise CodecError(f"ir: {path} must be a non-negative signed int64 integer")
    return value


def validate_usage(usage: Usage) -> None:
    if not isinstance(usage, Usage):
        raise CodecError("ir: usage must be an object")
    for name in ("input_tokens", "output_tokens"):
        validate_count(getattr(usage, name), f"usage.{name}")
    for name in ("cache_read_input_tokens", "cache_creation_input_tokens"):
        value = getattr(usage, name)
        if value is not None:
            validate_count(value, f"usage.{name}")
    details = usage.input_tokens_details
    if details is not None:
        if not isinstance(details, InputTokensDetails):
            raise CodecError("ir: usage.input_tokens_details must be an object")
        validate_count(details.cached_tokens, "usage.input_tokens_details.cached_tokens")
        if details.cache_write_tokens is not None:
            validate_count(details.cache_write_tokens, "usage.input_tokens_details.cache_write_tokens")
        breakdown = details.cache_write_tokens_details
        if breakdown is not None:
            if not isinstance(breakdown, CacheWriteTokensDetails):
                raise CodecError("ir: usage.input_tokens_details.cache_write_tokens_details must be an object")
            for name in ("ttl_30m_tokens", "ttl_12h_tokens"):
                value = getattr(breakdown, name)
                if value is not None:
                    validate_count(value, f"usage.input_tokens_details.cache_write_tokens_details.{name}")
    if usage.output_tokens_details is not None:
        if not isinstance(usage.output_tokens_details, OutputTokensDetails):
            raise CodecError("ir: usage.output_tokens_details must be an object")
        validate_count(
            usage.output_tokens_details.reasoning_tokens,
            "usage.output_tokens_details.reasoning_tokens",
        )


def phase_omissions(path: str, phase: str | None) -> list[Loss]:
    if not phase:
        return []
    return [Loss(path, "phase", "unmapped-field", "Responses message phase has no representation on the target face")]


def thinking_kind_omissions(path: str, kind: str | None) -> list[Loss]:
    if not kind:
        return []
    return [Loss(path, "kind", "unmapped-field", "Responses reasoning part kind has no representation on the target face")]


def cache_write_details_omissions(usage: Usage) -> list[Loss]:
    details = usage.input_tokens_details
    if details is None or details.cache_write_tokens_details is None:
        return []
    return [Loss("usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", "unmapped-field", "cache-write token detail breakdown has no representation on the target face")]


def cache_write_usage_omissions(usage: Usage) -> list[Loss]:
    details = usage.input_tokens_details
    if details is None:
        return []
    losses = []
    if details.cache_write_tokens is not None:
        losses.append(Loss("usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", "unmapped-field", "cache-write token usage has no representation on the target face"))
    losses.extend(cache_write_details_omissions(usage))
    return losses
