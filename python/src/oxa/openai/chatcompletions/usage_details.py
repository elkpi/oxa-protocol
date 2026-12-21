"""Chat Completions prompt token detail codec shared by response and stream paths."""

from __future__ import annotations

from typing import Any

from oxa.ir import InputTokensDetails, Loss, Usage
from oxa.ir.standard_fields import cache_write_details_omissions


def decode_prompt_tokens_details(details: Any) -> InputTokensDetails | None:
    if not isinstance(details, dict):
        return None
    cached = details.get("cached_tokens")
    cache_write = details.get("cache_write_tokens")
    return InputTokensDetails(
        cached_tokens=0 if cached is None else cached,
        cache_write_tokens=cache_write if cache_write is not None else None,
    )


def encode_prompt_tokens_details(
    usage: Usage,
) -> tuple[dict[str, Any] | None, list[Loss]]:
    details = usage.input_tokens_details
    if details is None:
        return None, []
    wire: dict[str, Any] = {"cached_tokens": details.cached_tokens}
    if details.cache_write_tokens is not None:
        wire["cache_write_tokens"] = details.cache_write_tokens
    return wire, cache_write_details_omissions(usage)
