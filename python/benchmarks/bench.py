#!/usr/bin/env python3
"""Python performance baseline runner for the shared oxa workloads."""

from __future__ import annotations

import argparse
import gc
import json
import time
import tracemalloc
from pathlib import Path
from typing import Any, Callable

from oxa.anthropic.messages import (
    decode_request_json as anthropic_decode,
    encode_request as anthropic_encode,
    encode_request_strict_schema as anthropic_strict_encode,
)
from oxa.google.gemini import (
    StreamDecoder as GeminiStreamDecoder,
    StreamEncoder as GeminiStreamEncoder,
)
from oxa.openai.chatcompletions import (
    StreamDecoder as ChatStreamDecoder,
    StreamEncoder as ChatStreamEncoder,
    decode_request_json as chat_decode,
    encode_request as chat_encode,
)
from oxa.openai.responses import (
    StreamDecoder as ResponsesStreamDecoder,
    StreamEncoder as ResponsesStreamEncoder,
    decode_request_json as responses_decode,
    encode_request as responses_encode,
)

CALIBRATION_NS = 20_000_000
MAX_ITERATIONS = 1_000_000


def _expect(condition: bool, message: str) -> None:
    if not condition:
        raise RuntimeError(message)


def _measure(fn: Callable[[], Any], sample_ms: int, samples: int) -> list[float]:
    fn()
    batch = 1
    while True:
        start = time.perf_counter_ns()
        for _ in range(batch):
            fn()
        elapsed = time.perf_counter_ns() - start
        if elapsed >= CALIBRATION_NS or batch >= MAX_ITERATIONS:
            break
        batch *= 2
    ns_per_op = elapsed / batch
    iterations = max(1, min(MAX_ITERATIONS, round(sample_ms * 1_000_000 / max(ns_per_op, 1.0))))
    measured: list[float] = []
    for _ in range(samples):
        gc.collect()
        start = time.perf_counter_ns()
        for _ in range(iterations):
            fn()
        measured.append((time.perf_counter_ns() - start) / iterations)
    return measured


def _peak_bytes(fn: Callable[[], Any]) -> int:
    gc.collect()
    tracemalloc.start()
    try:
        fn()
        _, peak = tracemalloc.get_traced_memory()
    finally:
        tracemalloc.stop()
    return int(peak)


def _decode_chat_stream(lines: list[str]) -> list[Any]:
    decoder = ChatStreamDecoder()
    events: list[Any] = []
    for line in lines:
        events.extend(decoder.feed_json(line))
    events.extend(decoder.flush())
    _expect(not decoder.losses(), "chat stream decode produced losses")
    return events


def _encode_chat_stream(events: list[Any]) -> None:
    encoder = ChatStreamEncoder()
    for event in events:
        _, losses = encoder.apply(event)
        _expect(not losses, "chat stream encode produced losses")


def _decode_responses_stream(lines: list[str]) -> list[Any]:
    decoder = ResponsesStreamDecoder()
    events: list[Any] = []
    for line in lines:
        events.extend(decoder.feed_json(line))
    events.extend(decoder.flush())
    _expect(not decoder.losses(), "responses stream decode produced losses")
    return events


def _encode_responses_stream(events: list[Any]) -> None:
    encoder = ResponsesStreamEncoder()
    for event in events:
        _, losses = encoder.apply(event)
        _expect(not losses, "responses stream encode produced losses")


def _decode_gemini_stream(lines: list[str]) -> list[Any]:
    decoder = GeminiStreamDecoder()
    events: list[Any] = []
    for line in lines:
        events.extend(decoder.feed_json(line))
    events.extend(decoder.flush())
    _expect(not decoder.losses(), "gemini stream decode produced losses")
    return events


def _encode_gemini_stream(events: list[Any]) -> None:
    encoder = GeminiStreamEncoder()
    for event in events:
        _, losses = encoder.apply(event)
        _expect(not losses, "gemini stream encode produced losses")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--workloads", required=True, type=Path)
    parser.add_argument("--sample-ms", type=int, default=100)
    parser.add_argument("--samples", type=int, default=5)
    args = parser.parse_args()
    root = args.workloads

    def read_text(name: str) -> str:
        return (root / name).read_text(encoding="utf-8")

    def read_lines(name: str) -> list[str]:
        return read_text(name).splitlines()

    def emit(workload: str, operation: str, fn: Callable[[], Any]) -> None:
        samples = _measure(fn, args.sample_ms, args.samples)
        peak = _peak_bytes(fn)
        print(
            json.dumps(
                {
                    "language": "python",
                    "workload": workload,
                    "operation": operation,
                    "samples_ns_per_op": samples,
                    "peak_bytes_per_op": peak,
                },
                separators=(",", ":"),
            ),
            flush=True,
        )

    chat_text_raw = read_text("chat_text.json")
    chat_text = chat_decode(chat_text_raw)[0]
    _expect(len(chat_text.messages) == 512, "chat_text message count")
    chat_text_wire, losses = chat_encode(chat_text)
    _expect(not losses and len(chat_text_wire["messages"]) == 512, "chat_text encode")
    emit("chat_text", "decode_request_json", lambda: chat_decode(chat_text_raw))
    emit("chat_text", "encode_request", lambda: chat_encode(chat_text))

    chat_tools_raw = read_text("chat_tools.json")
    chat_tools = chat_decode(chat_tools_raw)[0]
    _expect(len(chat_tools.tools) == 128, "chat_tools tool count")
    chat_tools_wire, losses = chat_encode(chat_tools)
    _expect(not losses and len(chat_tools_wire["tools"]) == 128, "chat_tools encode")
    emit("chat_tools", "decode_request_json", lambda: chat_decode(chat_tools_raw))
    emit("chat_tools", "encode_request", lambda: chat_encode(chat_tools))

    responses_raw = read_text("responses_containers.json")
    responses_req = responses_decode(responses_raw)[0]
    _expect(len(responses_req.tools) == 64, "responses_containers tool count")
    responses_wire, losses = responses_encode(responses_req)
    _expect(not losses and len(responses_wire["tools"]) == 1, "responses_containers encode")
    emit("responses_containers", "decode_request_json", lambda: responses_decode(responses_raw))
    emit("responses_containers", "encode_request", lambda: responses_encode(responses_req))

    anthropic_raw = read_text("anthropic_nested_tool_result.json")
    anthropic_req = anthropic_decode(anthropic_raw)[0]
    _expect(len(anthropic_req.messages) == 12, "anthropic_nested message count")
    anthropic_wire, losses = anthropic_encode(anthropic_req)
    _expect(not losses and len(anthropic_wire["messages"]) == 12, "anthropic_nested encode")
    emit(
        "anthropic_nested_tool_result",
        "decode_request_json",
        lambda: anthropic_decode(anthropic_raw),
    )
    emit(
        "anthropic_nested_tool_result",
        "encode_request",
        lambda: anthropic_encode(anthropic_req),
    )

    schema_raw = read_text("anthropic_schema_no_ref.json")
    schema_req = anthropic_decode(schema_raw)[0]
    _expect(len(schema_req.tools) == 1, "anthropic_schema tool count")
    strict_wire, losses = anthropic_strict_encode(schema_req, host_schema_validation=True)
    _expect(strict_wire is not None and not losses, "anthropic_schema strict encode")
    emit(
        "anthropic_schema_no_ref",
        "encode_request_strict_schema",
        lambda: anthropic_strict_encode(schema_req, host_schema_validation=True),
    )

    chat_stream_text_lines = read_lines("chat_stream_text.jsonl")
    chat_stream_text_events = _decode_chat_stream(chat_stream_text_lines)
    _expect(len(chat_stream_text_events) == 2053, "chat_stream_text event count")
    _encode_chat_stream(chat_stream_text_events)
    emit(
        "chat_stream_text",
        "stream_decode",
        lambda: _decode_chat_stream(chat_stream_text_lines),
    )
    emit(
        "chat_stream_text",
        "stream_encode",
        lambda: _encode_chat_stream(chat_stream_text_events),
    )

    chat_stream_tools_lines = read_lines("chat_stream_tools.jsonl")
    chat_stream_tools_events = _decode_chat_stream(chat_stream_tools_lines)
    _expect(len(chat_stream_tools_events) == 483, "chat_stream_tools event count")
    _encode_chat_stream(chat_stream_tools_events)
    emit(
        "chat_stream_tools",
        "stream_decode",
        lambda: _decode_chat_stream(chat_stream_tools_lines),
    )
    emit(
        "chat_stream_tools",
        "stream_encode",
        lambda: _encode_chat_stream(chat_stream_tools_events),
    )

    responses_stream_lines = read_lines("responses_stream_text.jsonl")
    responses_stream_events = _decode_responses_stream(responses_stream_lines)
    _expect(len(responses_stream_events) == 1029, "responses_stream_text event count")
    _encode_responses_stream(responses_stream_events)
    emit(
        "responses_stream_text",
        "stream_decode",
        lambda: _decode_responses_stream(responses_stream_lines),
    )
    emit(
        "responses_stream_text",
        "stream_encode",
        lambda: _encode_responses_stream(responses_stream_events),
    )

    gemini_stream_lines = read_lines("gemini_stream_text.jsonl")
    gemini_stream_events = _decode_gemini_stream(gemini_stream_lines)
    _expect(len(gemini_stream_events) == 1030, "gemini_stream_text event count")
    _encode_gemini_stream(gemini_stream_events)
    emit(
        "gemini_stream_text",
        "stream_decode",
        lambda: _decode_gemini_stream(gemini_stream_lines),
    )
    emit(
        "gemini_stream_text",
        "stream_encode",
        lambda: _encode_gemini_stream(gemini_stream_events),
    )

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
