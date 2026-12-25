#!/usr/bin/env python3
"""Generate the deterministic shared workloads for oxa performance baselines.

The corpus is deliberately plain data: every language runner reads the same
files and the manifest records their digests and expected operations.
"""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
from typing import Any, Iterable

SCHEMA_VERSION = 1
ALL_LANGUAGES = ("go", "ts", "python", "rust", "cpp")

CHAT_TEXT_MESSAGES = 512
CHAT_TOOLS = 128
RESPONSES_CONTAINER_DEPTH = 8
RESPONSES_LEAF_TOOLS = 64
ANTHROPIC_TOOL_PAIRS = 4
ANTHROPIC_CHILD_BLOCKS = 128
SCHEMA_DEPTH = 8
SCHEMA_PROPERTIES = 64

CHAT_STREAM_TEXT_CHUNKS = 2048
CHAT_STREAM_TEXT_FRAGMENT = "0123456789abcdef0123456789abcdef"
CHAT_STREAM_TOOLS = 32
CHAT_STREAM_TOOL_FRAGMENTS = 12
RESPONSES_STREAM_CHUNKS = 1024
GEMINI_STREAM_CHUNKS = 1024
STREAM_FRAGMENT = "0123456789abcdef0123456789abcdef"

SSE_EVENTS = 256
SSE_CHUNK_BYTES = 13


def _compact(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _chat_text() -> dict[str, Any]:
    messages = []
    for index in range(CHAT_TEXT_MESSAGES):
        role = "user" if index % 2 == 0 else "assistant"
        messages.append(
            {
                "role": role,
                "content": f"message {index} " + ("x" * 64),
            }
        )
    return {"model": "gpt-4o-mini", "messages": messages}


def _chat_tools() -> dict[str, Any]:
    tools = []
    for index in range(CHAT_TOOLS):
        tools.append(
            {
                "type": "function",
                "function": {
                    "name": f"tool_{index}",
                    "description": f"benchmark tool {index}",
                    "parameters": {
                        "type": "object",
                        "properties": {
                            "q": {"type": "string"},
                            "i": {"type": "integer"},
                        },
                        "required": ["q"],
                    },
                },
            }
        )
    return {
        "model": "gpt-4o-mini",
        "messages": [{"role": "user", "content": "benchmark tools"}],
        "tools": tools,
    }


def _responses_containers() -> dict[str, Any]:
    nested: list[dict[str, Any]] = [
        {
            "type": "function",
            "name": f"tool_{index}",
            "parameters": {
                "type": "object",
                "properties": {"q": {"type": "string"}},
            },
        }
        for index in range(RESPONSES_LEAF_TOOLS)
    ]
    for depth in reversed(range(RESPONSES_CONTAINER_DEPTH)):
        nested = [
            {
                "type": "namespace" if depth % 2 == 0 else "toolbox",
                "name": f"group_{depth}",
                "tools": nested,
            }
        ]
    return {
        "model": "gpt-5.5",
        "input": "benchmark containers",
        "max_output_tokens": 1024,
        "tools": nested,
    }


def _anthropic_nested_tool_result() -> dict[str, Any]:
    tools = [
        {"name": f"tool_{index}", "input_schema": {"type": "object"}}
        for index in range(ANTHROPIC_TOOL_PAIRS)
    ]
    messages: list[dict[str, Any]] = []
    for index in range(ANTHROPIC_TOOL_PAIRS):
        messages.append(
            {
                "role": "user",
                "content": [{"type": "text", "text": "benchmark step"}],
            }
        )
        messages.append(
            {
                "role": "assistant",
                "content": [
                    {
                        "type": "tool_use",
                        "id": f"call_{index}",
                        "name": f"tool_{index}",
                        "input": {"index": index},
                    }
                ],
            }
        )
        children = [
            {"type": "text", "text": f"result {index} {child} " + ("x" * 32)}
            for child in range(ANTHROPIC_CHILD_BLOCKS)
        ]
        messages.append(
            {
                "role": "user",
                "content": [
                    {
                        "type": "tool_result",
                        "tool_use_id": f"call_{index}",
                        "content": children,
                    }
                ],
            }
        )
    return {"model": "claude-bench", "max_tokens": 128, "tools": tools, "messages": messages}


def _anthropic_schema_no_ref() -> dict[str, Any]:
    schema: dict[str, Any] = {
        "type": "object",
        "properties": {f"prop_{index}": {"type": "string"} for index in range(SCHEMA_PROPERTIES)},
        "required": [f"prop_{index}" for index in range(SCHEMA_PROPERTIES)],
        "additionalProperties": False,
    }
    for _ in range(SCHEMA_DEPTH):
        schema = {"type": "array", "items": schema}
    return {
        "model": "claude-bench",
        "max_tokens": 128,
        "tools": [{"name": "benchmark_schema", "strict": True, "input_schema": schema}],
        "messages": [{"role": "user", "content": "benchmark schema"}],
    }


def _chat_chunk(
    chunk_id: str,
    model: str,
    delta: dict[str, Any],
    finish_reason: str | None = None,
    *,
    usage: dict[str, int] | None = None,
) -> dict[str, Any]:
    if usage is not None:
        return {
            "id": chunk_id,
            "object": "chat.completion.chunk",
            "created": 0,
            "model": model,
            "choices": [],
            "usage": usage,
        }
    return {
        "id": chunk_id,
        "object": "chat.completion.chunk",
        "created": 0,
        "model": model,
        "choices": [
            {"index": 0, "delta": delta, "finish_reason": finish_reason},
        ],
    }


def _chat_stream_text() -> list[dict[str, Any]]:
    chunk_id, model = "chatcmpl-bench", "gpt-4o-mini"
    chunks = [_chat_chunk(chunk_id, model, {"role": "assistant"})]
    for _ in range(CHAT_STREAM_TEXT_CHUNKS):
        chunks.append(_chat_chunk(chunk_id, model, {"content": CHAT_STREAM_TEXT_FRAGMENT}))
    chunks.append(_chat_chunk(chunk_id, model, {}, "stop"))
    chunks.append(
        _chat_chunk(
            chunk_id,
            model,
            {},
            usage={
                "prompt_tokens": 10,
                "completion_tokens": CHAT_STREAM_TEXT_CHUNKS,
                "total_tokens": 10 + CHAT_STREAM_TEXT_CHUNKS,
            },
        )
    )
    return chunks


def _chat_stream_tools() -> list[dict[str, Any]]:
    chunk_id, model = "chatcmpl-tools", "gpt-4o-mini"
    chunks = [_chat_chunk(chunk_id, model, {"role": "assistant"})]
    for tool_index in range(CHAT_STREAM_TOOLS):
        chunks.append(
            _chat_chunk(
                chunk_id,
                model,
                {
                    "tool_calls": [
                        {
                            "index": tool_index,
                            "id": f"call_{tool_index}",
                            "type": "function",
                            "function": {
                                "name": f"tool_{tool_index}",
                                "arguments": "",
                            },
                        }
                    ]
                },
            )
        )
        payload = _compact({"i": tool_index, "text": "abcdefgh" * 8})
        for fragment_index in range(CHAT_STREAM_TOOL_FRAGMENTS):
            start = len(payload) * fragment_index // CHAT_STREAM_TOOL_FRAGMENTS
            end = len(payload) * (fragment_index + 1) // CHAT_STREAM_TOOL_FRAGMENTS
            chunks.append(
                _chat_chunk(
                    chunk_id,
                    model,
                    {
                        "tool_calls": [
                            {
                                "index": tool_index,
                                "function": {"arguments": payload[start:end]},
                            }
                        ]
                    },
                )
            )
    chunks.append(_chat_chunk(chunk_id, model, {}, "tool_calls"))
    chunks.append(
        _chat_chunk(
            chunk_id,
            model,
            {},
            usage={"prompt_tokens": 10, "completion_tokens": 100, "total_tokens": 110},
        )
    )
    return chunks


def _responses_stream_text() -> list[dict[str, Any]]:
    full_text = STREAM_FRAGMENT * RESPONSES_STREAM_CHUNKS
    events: list[dict[str, Any]] = [
        {
            "type": "response.created",
            "response": {
                "id": "resp_bench",
                "object": "response",
                "status": "in_progress",
                "model": "gpt-5.5",
                "output": [],
            },
        },
        {
            "type": "response.output_item.added",
            "output_index": 0,
            "item": {
                "type": "message",
                "id": "msg_bench",
                "status": "in_progress",
                "role": "assistant",
            },
        },
        {
            "type": "response.content_part.added",
            "item_id": "msg_bench",
            "output_index": 0,
            "content_index": 0,
            "part": {"type": "output_text", "text": "", "annotations": []},
        },
    ]
    for _ in range(RESPONSES_STREAM_CHUNKS):
        events.append(
            {
                "type": "response.output_text.delta",
                "item_id": "msg_bench",
                "output_index": 0,
                "content_index": 0,
                "delta": STREAM_FRAGMENT,
            }
        )
    events.extend(
        [
            {
                "type": "response.output_text.done",
                "item_id": "msg_bench",
                "output_index": 0,
                "content_index": 0,
                "text": full_text,
            },
            {
                "type": "response.content_part.done",
                "item_id": "msg_bench",
                "output_index": 0,
                "content_index": 0,
                "part": {"type": "output_text", "text": full_text, "annotations": []},
            },
            {
                "type": "response.output_item.done",
                "output_index": 0,
                "item": {
                    "type": "message",
                    "id": "msg_bench",
                    "status": "completed",
                    "role": "assistant",
                    "content": [
                        {"type": "output_text", "text": full_text, "annotations": []}
                    ],
                },
            },
            {
                "type": "response.completed",
                "response": {
                    "id": "resp_bench",
                    "object": "response",
                    "status": "completed",
                    "model": "gpt-5.5",
                    "output": [
                        {
                            "type": "message",
                            "id": "msg_bench",
                            "status": "completed",
                            "role": "assistant",
                            "content": [
                                {"type": "output_text", "text": full_text, "annotations": []}
                            ],
                        }
                    ],
                    "usage": {
                        "input_tokens": 10,
                        "output_tokens": RESPONSES_STREAM_CHUNKS,
                        "total_tokens": 10 + RESPONSES_STREAM_CHUNKS,
                    },
                },
            },
        ]
    )
    return events


def _gemini_stream_text() -> list[dict[str, Any]]:
    chunks: list[dict[str, Any]] = []
    for _ in range(GEMINI_STREAM_CHUNKS):
        chunks.append(
            {
                "responseId": "resp_gemini_bench",
                "modelVersion": "gemini-3-pro",
                "candidates": [
                    {
                        "index": 0,
                        "content": {"role": "model", "parts": [{"text": STREAM_FRAGMENT}]},
                    }
                ],
            }
        )
    chunks.append(
        {
            "responseId": "resp_gemini_bench",
            "modelVersion": "gemini-3-pro",
            "candidates": [
                {
                    "index": 0,
                    "content": {"role": "model", "parts": [{"text": STREAM_FRAGMENT}]},
                    "finishReason": "STOP",
                }
            ],
            "usageMetadata": {
                "promptTokenCount": 10,
                "candidatesTokenCount": GEMINI_STREAM_CHUNKS + 1,
                "totalTokenCount": 10 + GEMINI_STREAM_CHUNKS + 1,
            },
        }
    )
    return chunks


def _sse_chunked() -> dict[str, Any]:
    events = []
    for index in range(SSE_EVENTS):
        text = (f"event-{index:04d}-" + ("abcdefghijklmnopqrstuvwxyz0123456789" * 6))[:192]
        events.append(f"event: message\ndata: {_compact({'n': index, 'text': text})}\n\n")
    stream = "".join(events)
    chunks = [stream[start : start + SSE_CHUNK_BYTES] for start in range(0, len(stream), SSE_CHUNK_BYTES)]
    return {"events": SSE_EVENTS, "chunks": chunks}


def _write_jsonl(path: Path, items: Iterable[dict[str, Any]]) -> None:
    path.write_text("".join(_compact(item) + "\n" for item in items), encoding="utf-8")


def generate_workloads(out_dir: Path) -> dict[str, Any]:
    """Write the complete corpus and manifest into ``out_dir``."""
    out_dir = Path(out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)

    json_workloads: dict[str, Any] = {
        "chat_text": _chat_text(),
        "chat_tools": _chat_tools(),
        "responses_containers": _responses_containers(),
        "anthropic_nested_tool_result": _anthropic_nested_tool_result(),
        "anthropic_schema_no_ref": _anthropic_schema_no_ref(),
    }
    jsonl_workloads: dict[str, list[dict[str, Any]]] = {
        "chat_stream_text": _chat_stream_text(),
        "chat_stream_tools": _chat_stream_tools(),
        "responses_stream_text": _responses_stream_text(),
        "gemini_stream_text": _gemini_stream_text(),
    }

    catalog: list[tuple[str, str, str, tuple[str, ...], list[str], dict[str, Any]]] = [
        (
            "chat_text",
            "chat_text.json",
            "request",
            ALL_LANGUAGES,
            ["decode_request_json", "encode_request"],
            {"messages": CHAT_TEXT_MESSAGES},
        ),
        (
            "chat_tools",
            "chat_tools.json",
            "request",
            ALL_LANGUAGES,
            ["decode_request_json", "encode_request"],
            {"tools": CHAT_TOOLS},
        ),
        (
            "responses_containers",
            "responses_containers.json",
            "request",
            ALL_LANGUAGES,
            ["decode_request_json", "encode_request"],
            {
                "container_depth": RESPONSES_CONTAINER_DEPTH,
                "leaf_tools": RESPONSES_LEAF_TOOLS,
            },
        ),
        (
            "anthropic_nested_tool_result",
            "anthropic_nested_tool_result.json",
            "request",
            ALL_LANGUAGES,
            ["decode_request_json", "encode_request"],
            {
                "tool_pairs": ANTHROPIC_TOOL_PAIRS,
                "child_blocks": ANTHROPIC_CHILD_BLOCKS,
            },
        ),
        (
            "anthropic_schema_no_ref",
            "anthropic_schema_no_ref.json",
            "request",
            ALL_LANGUAGES,
            ["encode_request_strict_schema"],
            {
                "schema_depth": SCHEMA_DEPTH,
                "schema_properties": SCHEMA_PROPERTIES,
            },
        ),
        (
            "chat_stream_text",
            "chat_stream_text.jsonl",
            "stream",
            ALL_LANGUAGES,
            ["stream_decode", "stream_encode"],
            {"chunks": CHAT_STREAM_TEXT_CHUNKS + 3},
        ),
        (
            "chat_stream_tools",
            "chat_stream_tools.jsonl",
            "stream",
            ALL_LANGUAGES,
            ["stream_decode", "stream_encode"],
            {
                "tools": CHAT_STREAM_TOOLS,
                "fragments_per_tool": CHAT_STREAM_TOOL_FRAGMENTS,
                "chunks": 2 + CHAT_STREAM_TOOLS * (1 + CHAT_STREAM_TOOL_FRAGMENTS),
            },
        ),
        (
            "responses_stream_text",
            "responses_stream_text.jsonl",
            "stream",
            ALL_LANGUAGES,
            ["stream_decode", "stream_encode"],
            {"fragments": RESPONSES_STREAM_CHUNKS},
        ),
        (
            "gemini_stream_text",
            "gemini_stream_text.jsonl",
            "stream",
            ALL_LANGUAGES,
            ["stream_decode", "stream_encode"],
            {"fragments": GEMINI_STREAM_CHUNKS + 1},
        ),
        (
            "sse_chunked",
            "sse_chunked.json",
            "sse",
            ("ts",),
            ["sse_decode"],
            {"events": SSE_EVENTS, "chunk_bytes": SSE_CHUNK_BYTES},
        ),
    ]

    entries = []
    for name, filename, kind, languages, operations, parameters in sorted(catalog):
        path = out_dir / filename
        if name in json_workloads:
            path.write_text(_compact(json_workloads[name]) + "\n", encoding="utf-8")
        elif name in jsonl_workloads:
            _write_jsonl(path, jsonl_workloads[name])
        else:
            path.write_text(_compact(_sse_chunked()) + "\n", encoding="utf-8")
        data = path.read_bytes()
        entries.append(
            {
                "name": name,
                "file": filename,
                "kind": kind,
                "sha256": hashlib.sha256(data).hexdigest(),
                "bytes": len(data),
                "languages": list(languages),
                "operations": operations,
                "parameters": parameters,
            }
        )

    manifest = {
        "schema_version": SCHEMA_VERSION,
        "generator": "benchmarks/generate.py",
        "workloads": entries,
    }
    (out_dir / "manifest.json").write_text(
        json.dumps(manifest, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
        encoding="utf-8",
    )
    return manifest


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", required=True, type=Path, help="output directory")
    args = parser.parse_args()
    manifest = generate_workloads(args.out)
    print(json.dumps({"workloads": len(manifest["workloads"]), "out": str(args.out)}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
