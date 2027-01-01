"""Async tool-result lifecycle status helpers (spec/01 INV-3a, spec/12 N-AN-24)."""

from __future__ import annotations

from oxa.ir.signature import validate_tool_pairs
from oxa.ir.types import (
    ApplyPatchToolResultBlock,
    ApplyPatchToolUseBlock,
    CustomToolResultBlock,
    CustomToolUseBlock,
    Request,
    ToolResultBlock,
)

TOOL_RESULT_STATUS_RUNNING = "running"
TOOL_RESULT_STATUS_COMPLETED = "completed"
TOOL_RESULT_STATUS_FAILED = "failed"
_VALID_STATUSES = frozenset(
    ("", TOOL_RESULT_STATUS_RUNNING, TOOL_RESULT_STATUS_COMPLETED, TOOL_RESULT_STATUS_FAILED)
)


def validate_tool_result_status(status: str, is_error: bool) -> None:
    if status == "":
        return
    if status == TOOL_RESULT_STATUS_FAILED:
        if not is_error:
            raise ValueError(f'ir: tool_result status "{status}" implies is_error')
    elif status in (TOOL_RESULT_STATUS_RUNNING, TOOL_RESULT_STATUS_COMPLETED):
        if is_error:
            raise ValueError(f'ir: tool_result status "{status}" conflicts with is_error')
    else:
        raise ValueError(f'ir: invalid tool_result status "{status}"')


def validate_custom_tool_result_status(status: str) -> None:
    if status not in _VALID_STATUSES:
        raise ValueError(f'ir: invalid custom_tool_result status "{status}"')


def has_running_tool_results(req: Request | None) -> bool:
    if req is None:
        return False
    for message in req.messages:
        for block in message.content:
            if (
                isinstance(block, (ToolResultBlock, CustomToolResultBlock))
                and block.status == "running"
            ):
                return True
    return False


def validate_async_tool_pairing(req: Request | None) -> None:
    if req is None:
        return
    for message in req.messages:
        for block in message.content:
            if isinstance(block, (ToolResultBlock, CustomToolResultBlock)) and block.status != "":
                validate_tool_pairs(req)
                return


def validate_custom_conversation(req: Request) -> None:
    has_custom = False
    has_status = False
    for message in req.messages:
        for block in message.content:
            if isinstance(
                block,
                (
                    CustomToolUseBlock,
                    CustomToolResultBlock,
                    ApplyPatchToolUseBlock,
                    ApplyPatchToolResultBlock,
                ),
            ):
                has_custom = True
            elif isinstance(block, ToolResultBlock) and block.status != "":
                has_status = True
    if not has_custom and not has_status:
        return
    valid_first = bool(req.messages) and req.messages[0].role == "user"
    if req.messages and req.messages[0].role == "assistant":
        from oxa.ir.types import WebSearchCallBlock

        if any(isinstance(b, WebSearchCallBlock) for b in req.messages[0].content):
            valid_first = True
    if not valid_first:
        raise ValueError("ir: first message must be user or assistant web search history (INV-2)")
    validate_tool_pairs(req)
