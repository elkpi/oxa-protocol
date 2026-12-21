"""Web citation companion validation (spec/01 §4.3)."""

from __future__ import annotations

from collections.abc import Sequence

from oxa.ir.types import Block, TextBlock, WebCitation


def _code_point_length(text: str) -> int:
    """Counts Unicode scalar values, not UTF-16 code units."""
    return len(text)


def validate_web_citation(citation: WebCitation) -> None:
    """Checks the fields that do not depend on response content."""
    if type(citation.block_index) is not int or citation.block_index < 0:
        raise ValueError("ir: web citation block index must be non-negative")
    if not isinstance(citation.url, str) or citation.url == "":
        raise ValueError("ir: web citation URL cannot be empty")
    if (
        type(citation.start_index) is not int
        or type(citation.end_index) is not int
        or citation.start_index < 0
        or citation.end_index <= citation.start_index
    ):
        raise ValueError("ir: web citation range must satisfy 0 <= start < end")


def validate_web_citations(
    blocks: Sequence[Block], citations: Sequence[WebCitation]
) -> None:
    """Validates a companion against the response content (spec/01 §4.3)."""
    for citation in citations:
        validate_web_citation(citation)
        if citation.block_index >= len(blocks):
            raise ValueError(
                f"ir: web citation block index {citation.block_index} is out of range"
            )
        block = blocks[citation.block_index]
        if not isinstance(block, TextBlock):
            raise ValueError(
                f"ir: web citation block {citation.block_index} is not a text block"
            )
        if citation.end_index > _code_point_length(block.text):
            raise ValueError("ir: web citation range is out of bounds")
