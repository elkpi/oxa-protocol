"""Vector execution harness applying normative comparison rules."""

from __future__ import annotations

import json
from collections.abc import Callable, Sequence
from typing import Any

from oxa.ir import (
    Event,
    EventStream,
    Loss,
    MessageDelta,
    Request,
    Response,
    dump_event_stream,
    dump_request,
    dump_response,
    load_event_stream,
    load_request,
    load_response,
    validate_event_stream,
)
from oxa.modelmap import Table
from oxa.vectest.compare import compare_json, compare_losses
from oxa.vectest.load import Vector


def _strict_kwargs(vector: Vector) -> dict[str, Any]:
    """The strict-schema options a vector's tags carry (spec/24 N-SC-16,
    N-SC-18)."""
    kwargs: dict[str, Any] = {}
    for tag in vector.tags:
        if tag.startswith("schema-fallback-name:"):
            kwargs["schema_fallback_name"] = tag[len("schema-fallback-name:"):]
        if tag == "host-schema-validation":
            kwargs["host_schema_validation"] = True
    return kwargs


# Encode options implied by a vector's tags, keyed to the target protocol each
# option belongs to. A face ignores tags it does not define. Request-only
# options are never passed to a response encoder.
TAGGED_ENCODE_OPTIONS: dict[str, tuple[str, bool, dict[str, Any]]] = {
    # N-CC-18
    "gemini-compat-encode": (
        "chatcompletions",
        False,
        {"gemini_compat_output": True},
    ),
    # spec/19 N-AUD-2
    "official-audio-encode": (
        "responses",
        True,
        {"official_audio_output": True},
    ),
    # spec/19 N-AUD-5
    "input-audio": (
        "interactions",
        True,
        {"input_audio": True},
    ),
}

# Decode options implied by a vector's tags, keyed to the source protocol.
TAGGED_DECODE_OPTIONS: dict[str, tuple[str, bool, dict[str, Any]]] = {
    # spec/19 N-AUD-5
    "input-audio": (
        "interactions",
        True,
        {"input_audio": True},
    ),
    # spec/18 N-GM-66
    "grounding-citations": (
        "gemini",
        False,
        {"citations": True},
    ),
}


def _tagged_encode_options(
    tags: Sequence[str], target_protocol: str | None, is_request: bool
) -> dict[str, Any]:
    options: dict[str, Any] = {}
    for tag, (protocol, request_only, option) in TAGGED_ENCODE_OPTIONS.items():
        if (
            tag in tags
            and target_protocol == protocol
            and (not request_only or is_request)
        ):
            options.update(option)
    return options


def _tagged_decode_options(
    tags: Sequence[str], source_protocol: str | None, is_request: bool
) -> dict[str, Any]:
    options: dict[str, Any] = {}
    for tag, (protocol, request_only, option) in TAGGED_DECODE_OPTIONS.items():
        if (
            tag in tags
            and source_protocol == protocol
            and (not request_only or is_request)
        ):
            options.update(option)
    return options


def run_nonstream_vector(
    vector: Vector,
    decode_request: Callable[[Any, str, Table | None], tuple[Request, list[Loss]]],
    decode_response: Callable[[Any, str, Table | None], tuple[Response, list[Loss]]],
    encode_request: Callable[[Request, Table | None], tuple[Any, list[Loss]]],
    encode_response: Callable[[Response, Table | None], tuple[Any, list[Loss]]],
    table: Table | None = None,
) -> None:
    """Executes a nonstream vector through the appropriate converter direction."""
    if vector.conversion == "to-ir":
        if vector.is_request():
            decode_options = _tagged_decode_options(
                vector.tags,
                vector.source.protocol if vector.source else None,
                True,
            )
            req, losses = decode_request(
                vector.input, vector.input_raw, table, **decode_options
            )
            actual_ir = dump_request(req)
        else:
            resp, losses = decode_response(vector.input, vector.input_raw, table)
            actual_ir = dump_response(resp)

        assert vector.expected_ir is not None, f"vector {vector.name}: expected_ir is missing"
        compare_json(vector.expected_ir, actual_ir)
        compare_losses(vector.expected_losses, losses)

    elif vector.conversion == "from-ir":
        # A vector's tags carry its encode options. Each keyword is passed only
        # when its tag is present, so a face without that option keeps working
        # with its plain signature.
        options = _tagged_encode_options(
            vector.tags,
            vector.target.protocol if vector.target else None,
            vector.is_request(),
        )
        if vector.is_request():
            ir_req = load_request(vector.input)
            if "strict-schema" in vector.tags:
                # spec/24: the face's strict-schema entry point. A refusal
                # returns no document, which only expected_omitted allows.
                actual_wire, losses = encode_request(
                    ir_req, table, strict_schema=True, **_strict_kwargs(vector), **options
                )
                if getattr(vector, "expected_omitted", False):
                    assert actual_wire is None, f"vector {vector.name}: expected no output"
                    compare_losses(vector.expected_losses, losses)
                    return
            else:
                actual_wire, losses = encode_request(ir_req, table, **options)
        else:
            ir_resp = load_response(vector.input)
            actual_wire, losses = encode_response(ir_resp, table, **options)

        assert vector.expected_output is not None, (
            f"vector {vector.name}: expected_output is missing"
        )
        compare_json(vector.expected_output, actual_wire)
        compare_losses(vector.expected_losses, losses)

    else:
        raise ValueError(f"unknown nonstream conversion: {vector.conversion}")


def run_cross_vector(
    vector: Vector,
    source_decode_request: Callable[[Any, str, Table | None], tuple[Request, list[Loss]]],
    source_decode_response: Callable[[Any, str, Table | None], tuple[Response, list[Loss]]],
    target_encode_request: Callable[..., tuple[Any, list[Loss]]],
    target_encode_response: Callable[..., tuple[Any, list[Loss]]],
    table: Table | None = None,
    *,
    source_decode_response_with_citations: Callable[..., tuple[Response, list[Any], list[Loss]]] | None = None,
    target_encode_response_with_citations: Callable[..., tuple[Any, list[Loss]]] | None = None,
) -> None:
    """Executes a cross-protocol vector: source decode -> IR -> target encode.

    Vectors tagged ``grounding-citations`` use the explicit Gemini/Responses/Chat
    Completions citation companion callbacks (spec/18 N-GM-63–65, spec/11
    N-R-25, spec/10 N-CC-19).
    """
    # A vector's tags carry the target encoder's encode options.
    target_kwargs = _tagged_encode_options(
        vector.tags,
        vector.target.protocol if vector.target else None,
        vector.is_request(),
    )
    if vector.is_request():
        decode_options = _tagged_decode_options(
            vector.tags,
            vector.source.protocol if vector.source else None,
            True,
        )
        ir_req, dec_losses = source_decode_request(
            vector.input, vector.input_raw, table, **decode_options
        )
        if "strict-schema" in vector.tags:
            # spec/24: the target's strict-schema entry point.
            actual_wire, enc_losses = target_encode_request(
                ir_req, table, strict_schema=True, **_strict_kwargs(vector), **target_kwargs
            )
            if getattr(vector, "expected_omitted", False):
                assert actual_wire is None, f"vector {vector.name}: expected no output"
                compare_losses(vector.expected_losses, dec_losses + enc_losses)
                return
        else:
            actual_wire, enc_losses = target_encode_request(ir_req, table, **target_kwargs)
    elif (
        "grounding-citations" in vector.tags
        and source_decode_response_with_citations is not None
        and target_encode_response_with_citations is not None
    ):
        ir_resp, citations, dec_losses = source_decode_response_with_citations(
            vector.input, vector.input_raw, table
        )
        actual_wire, enc_losses = target_encode_response_with_citations(
            ir_resp, citations, table
        )
    else:
        ir_resp, dec_losses = source_decode_response(vector.input, vector.input_raw, table)
        actual_wire, enc_losses = target_encode_response(ir_resp, table, **target_kwargs)

    all_losses = dec_losses + enc_losses
    assert vector.expected_output is not None, f"vector {vector.name}: expected_output is missing"
    compare_json(vector.expected_output, actual_wire)
    compare_losses(vector.expected_losses, all_losses)


def _extract_events_raw(input_raw: str) -> list[str]:
    events_marker = '"events"'
    pos = input_raw.find(events_marker)
    if pos == -1:
        return []
    bracket = input_raw.find("[", pos + len(events_marker))
    if bracket == -1:
        return []
    curr = bracket + 1
    decoder = json.JSONDecoder()
    raw_events: list[str] = []
    while curr < len(input_raw):
        while curr < len(input_raw) and input_raw[curr].isspace():
            curr += 1
        if curr >= len(input_raw) or input_raw[curr] == "]":
            break
        if input_raw[curr] == ",":
            curr += 1
            continue
        try:
            _, end = decoder.raw_decode(input_raw, curr)
            raw_events.append(input_raw[curr:end])
            curr = end
        except Exception:
            break
    return raw_events


def run_stream_vector(
    vector: Vector,
    decoder_factory: Callable[..., Any],
    encoder_factory: Callable[..., Any],
    table: Table | None = None,
) -> None:
    """Executes a streaming vector in either direction."""
    if vector.conversion == "to-ir":
        decode_options = _tagged_decode_options(
            vector.tags,
            vector.source.protocol if vector.source else None,
            False,
        )
        decoder = (
            decoder_factory(table, **decode_options)
            if decode_options
            else decoder_factory(table)
        )
        input_events = vector.input.get("events", []) if isinstance(vector.input, dict) else []
        raw_events = _extract_events_raw(vector.input_raw)
        ir_events: list[Event] = []
        for i, ev in enumerate(input_events):
            raw_str = raw_events[i] if i < len(raw_events) else ""
            produced = decoder.feed(ev, raw_str)
            ir_events.extend(produced)
        flushed = decoder.flush()
        ir_events.extend(flushed)

        losses = decoder.losses()
        stream = EventStream(events=ir_events)
        validate_event_stream(stream)

        actual_ir = dump_event_stream(stream)
        assert vector.expected_ir is not None, f"vector {vector.name}: expected_ir is missing"
        compare_json(vector.expected_ir, actual_ir)
        compare_losses(vector.expected_losses, losses)
        if vector.expected_citations is not None:
            actual_citations: list[dict[str, Any]] = []
            for event in ir_events:
                if isinstance(event, MessageDelta) and event.citations:
                    for citation in event.citations:
                        actual_citations.append(
                            {
                                "block_index": citation.block_index,
                                "url": citation.url,
                                "title": citation.title,
                                "start_index": citation.start_index,
                                "end_index": citation.end_index,
                            }
                        )
            compare_json(vector.expected_citations, actual_citations)

    elif vector.conversion == "from-ir":
        # N-CC-18: tagged vectors opt into Gemini-compatible signature output.
        # Only pass the keyword when enabled so faces without the option (only
        # chatcompletions has it) keep working with their two-arg factories.
        compat = "gemini-compat-encode" in vector.tags
        encoder = (
            encoder_factory(table, gemini_compat_output=True)
            if compat
            else encoder_factory(table)
        )
        ir_stream = load_event_stream(vector.input)
        wire_events: list[dict[str, Any]] = []
        all_losses: list[Loss] = []

        for ev in ir_stream.events:
            produced, losses = encoder.apply(ev)
            wire_events.extend(produced)
            all_losses.extend(losses)

        actual_wire = {"events": wire_events}
        assert vector.expected_output is not None, (
            f"vector {vector.name}: expected_output is missing"
        )
        compare_json(vector.expected_output, actual_wire)
        compare_losses(vector.expected_losses, all_losses)

    else:
        raise ValueError(f"unknown stream conversion: {vector.conversion}")


def run_cross_stream_vector(
    vector: Vector,
    source_decoder_factory: Callable[[Table | None], Any],
    target_encoder_factory: Callable[[Table | None], Any],
    table: Table | None = None,
) -> None:
    """Executes a cross-stream vector: source native events -> IR event
    stream -> target native events (spec/21 §9, vectors/README
    "Cross stream vectors")."""
    if vector.conversion != "protocol-to-protocol":
        raise ValueError(f"unknown cross-stream conversion: {vector.conversion}")

    source = source_decoder_factory(table)
    input_events = vector.input.get("events", []) if isinstance(vector.input, dict) else []
    raw_events = _extract_events_raw(vector.input_raw)
    ir_events: list[Event] = []
    for i, ev in enumerate(input_events):
        raw_str = raw_events[i] if i < len(raw_events) else ""
        ir_events.extend(source.feed(ev, raw_str))
    ir_events.extend(source.flush())

    # Decoder output must satisfy the strict INV-5/INV-6 grammar on its own:
    # the target encoder may legally synthesize fragments, so passing the
    # encoder must never mask an illegal decoder stream (vectors/README
    # stream self-consistency assertions).
    validate_event_stream(EventStream(events=ir_events))

    target_kwargs: dict[str, Any] = {}
    if (
        vector.target.protocol == "chatcompletions"
        and "gemini-compat-encode" in vector.tags
    ):
        target_kwargs["gemini_compat_output"] = True
    target = (
        target_encoder_factory(table, gemini_compat_output=True)
        if target_kwargs
        else target_encoder_factory(table)
    )
    wire_events: list[dict[str, Any]] = []
    all_losses: list[Loss] = list(source.losses())
    for ev in ir_events:
        produced, losses = target.apply(ev)
        wire_events.extend(produced)
        all_losses.extend(losses)

    actual_wire = {"events": wire_events}
    assert vector.expected_output is not None, (
        f"vector {vector.name}: expected_output is missing"
    )
    compare_json(vector.expected_output, actual_wire)
    compare_losses(vector.expected_losses, all_losses)
