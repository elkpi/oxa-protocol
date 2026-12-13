"""Terminal companion helpers and IR usage validation (spec/01, spec/11, spec/20, spec/22)."""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass

from oxa.ir.constants import LOSS_UNSUPPORTED_SEMANTIC
from oxa.ir.loss import Loss
from oxa.ir.types import (
    ApplyPatchToolUseBlock,
    Block,
    CustomToolUseBlock,
    Terminal,
    ToolUseBlock,
    Usage,
)

_INT64_MAX = 2**63 - 1

# The set of IR stop reasons each terminal category may accompany.
_ALLOWED_STOPS: dict[str, frozenset[str]] = {
    "completed": frozenset({"end_turn", "stop_sequence"}),
    "requires_action": frozenset({"tool_use"}),
    "incomplete": frozenset({"max_tokens", "other"}),
    "failed": frozenset({"other"}),
    "cancelled": frozenset({"other"}),
    "budget_exceeded": frozenset({"other"}),
    "refusal": frozenset({"refusal"}),
}


@dataclass(frozen=True, slots=True)
class ToolCallPresence:
    """Which kinds of retained call blocks a response carries (spec/21)."""

    any: bool
    function_like: bool
    function: bool


def classify_tool_calls(blocks: Sequence[Block]) -> ToolCallPresence:
    """Classify retained call blocks for the ``requires_action`` retention check.

    ``function`` is true only for an ordinary function ``tool_use`` (the only
    call kind Gemini and Interactions retain). ``function_like`` adds custom
    tool calls. ``any`` adds apply-patch calls as well.
    """
    any_call = False
    function_like = False
    function = False
    for block in blocks:
        if isinstance(block, ToolUseBlock):
            any_call = True
            function_like = True
            function = True
        elif isinstance(block, CustomToolUseBlock):
            any_call = True
            function_like = True
        elif isinstance(block, ApplyPatchToolUseBlock):
            any_call = True
    return ToolCallPresence(any=any_call, function_like=function_like, function=function)


def validate_terminal(terminal: Terminal, stop: str) -> None:
    """Assert the companion category is consistent with the IR stop reason (spec/11)."""
    allowed = _ALLOWED_STOPS.get(terminal.category)
    if allowed is None:
        raise ValueError(f"ir: unknown terminal category {terminal.category!r}")
    if stop not in allowed:
        raise ValueError(
            f'ir: terminal category "{terminal.category}" does not match stop reason "{stop}"'
        )
    if terminal.category == "incomplete":
        native = terminal.native
        if native == "max_output_tokens" and stop != "max_tokens":
            raise ValueError(
                'ir: terminal category "incomplete" native "max_output_tokens" requires stop reason "max_tokens"'
            )
        if native == "content_filter" and stop != "other":
            raise ValueError(
                'ir: terminal category "incomplete" native "content_filter" requires stop reason "other"'
            )


def terminal_not_encodable_loss(terminal: Terminal) -> Loss:
    """The single loss for a companion the target face cannot represent (spec/21)."""
    return Loss(
        path="response.status",
        field="status",
        reason=LOSS_UNSUPPORTED_SEMANTIC,
        detail=f'terminal state "{terminal.category}" has no equivalent on the target face',
    )


def _check_count(value: object, path: str) -> None:
    if type(value) is not int or value < 0 or value > _INT64_MAX:
        raise ValueError(f"{path} must be a non-negative integer")


def validate_usage(usage: Usage) -> None:
    """Validate every present usage counter as a non-negative int64 (spec/01 §4.2)."""
    _check_count(usage.input_tokens, "usage.input_tokens")
    _check_count(usage.output_tokens, "usage.output_tokens")
    if usage.cache_read_input_tokens is not None:
        _check_count(usage.cache_read_input_tokens, "usage.cache_read_input_tokens")
    if usage.cache_creation_input_tokens is not None:
        _check_count(usage.cache_creation_input_tokens, "usage.cache_creation_input_tokens")
    if usage.input_tokens_details is not None:
        _check_count(
            usage.input_tokens_details.cached_tokens,
            "usage.input_tokens_details.cached_tokens",
        )
    if usage.output_tokens_details is not None:
        _check_count(
            usage.output_tokens_details.reasoning_tokens,
            "usage.output_tokens_details.reasoning_tokens",
        )

def derived_usage_total(input_tokens: int, output_tokens: int) -> int:
    """Sum usage totals, rejecting a total beyond signed int64 (spec/01 §4.2)."""
    _check_count(input_tokens, "usage.input_tokens")
    _check_count(output_tokens, "usage.output_tokens")
    total = input_tokens + output_tokens
    if total > _INT64_MAX:
        raise ValueError("usage.total_tokens exceeds int64")
    return total


__all__ = [
    "ToolCallPresence",
    "classify_tool_calls",
    "validate_terminal",
    "terminal_not_encodable_loss",
    "validate_usage",
    "derived_usage_total",
]
