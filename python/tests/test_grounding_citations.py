"""Shared grounding web-citation fixture (P2a)."""

from __future__ import annotations

import json
import unittest
from pathlib import Path
from typing import Any

from oxa.google.gemini import (
    GeminiStreamError,
    StreamDecoder as GeminiStreamDecoder,
    decode_response_json,
    decode_response_json_with_citations,
    decode_response_with_citations,
)
from oxa.ir import (
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    EventStream,
    Loss,
    MessageDelta,
    MessageDone,
    MessageStart,
    TextBlock,
    TextDelta,
    Usage,
    WebCitation,
    dump_event_stream,
    dump_response,
)
from oxa.openai.responses import (
    StreamEncoder as ResponsesStreamEncoder,
    encode_response,
    encode_response_with_citations,
)
from oxa.vectest import compare_json, find_repo_root


def _repo_root() -> Path:
    root = find_repo_root()
    assert root is not None
    return root


def _citation_json(citations: list[WebCitation]) -> list[dict[str, Any]]:
    return [
        {
            "block_index": citation.block_index,
            "url": citation.url,
            "title": citation.title,
            "start_index": citation.start_index,
            "end_index": citation.end_index,
        }
        for citation in citations
    ]


def _loss_keys(losses: list[Loss] | list[dict[str, Any]]) -> list[tuple[str, str, str, str]]:
    out: list[tuple[str, str, str, str]] = []
    for loss in losses:
        if isinstance(loss, Loss):
            out.append((loss.path, loss.field, loss.reason, loss.detail))
        else:
            out.append(
                (
                    str(loss.get("path", "")),
                    str(loss.get("field", "")),
                    str(loss.get("reason", "")),
                    str(loss.get("detail", "")),
                )
            )
    return sorted(out)


class GroundingCitationsFixtureTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fixture = json.loads(
            (
                _repo_root()
                / "testdata"
                / "grounding-citations"
                / "cases.json"
            ).read_text(encoding="utf-8")
        )

    def test_nonstream_cases(self) -> None:
        for case in self.fixture["nonstream_cases"]:
            with self.subTest(case=case["name"]):
                raw = json.dumps(case["gemini_response"])
                response, citations, losses = decode_response_json_with_citations(raw)
                compare_json(case["expected_ir"], dump_response(response))
                compare_json(case["expected_citations"], _citation_json(citations))
                self.assertEqual(
                    _loss_keys(losses), _loss_keys(case["expected_losses"])
                )

                typed_response, typed_citations, typed_losses = (
                    decode_response_with_citations(case["gemini_response"])
                )
                compare_json(case["expected_ir"], dump_response(typed_response))
                compare_json(
                    case["expected_citations"], _citation_json(typed_citations)
                )
                self.assertEqual(
                    _loss_keys(typed_losses), _loss_keys(case["expected_losses"])
                )

                default_response, default_losses = decode_response_json(raw)
                compare_json(case["expected_ir"], dump_response(default_response))
                self.assertEqual(
                    _loss_keys(default_losses), _loss_keys(case["default_losses"])
                )

                encode_losses = case.get("responses_encode_losses", [])
                output, output_losses = encode_response_with_citations(
                    response, citations
                )
                self.assertEqual(
                    _loss_keys(output_losses), _loss_keys(encode_losses)
                )
                compare_json(case["responses_output"], output)

                plain, plain_losses = encode_response(response)
                self.assertEqual(
                    _loss_keys(plain_losses), _loss_keys(encode_losses)
                )
                self.assertNotIn("url_citation", json.dumps(plain))

    def test_stream_cases(self) -> None:
        for case in self.fixture["stream_cases"]:
            with self.subTest(case=case["name"]):
                def decode(**options: bool) -> tuple[list[Any], list[WebCitation], list[Loss]]:
                    decoder = GeminiStreamDecoder(**options)
                    events: list[Any] = []
                    for chunk in case["chunks"]:
                        events.extend(decoder.feed(chunk))
                    citations: list[WebCitation] = []
                    for event in events:
                        if isinstance(event, MessageDelta) and event.citations:
                            citations = list(event.citations)
                    return events, citations, decoder.losses()

                events, citations, losses = decode(citations=True)
                compare_json(
                    case["expected_events"],
                    dump_event_stream(EventStream(events))["events"],
                )
                compare_json(case["expected_citations"], _citation_json(citations))
                self.assertEqual(_loss_keys(losses), _loss_keys(case["expected_losses"]))

                default_events, _, default_losses = decode()
                compare_json(
                    case["expected_events"],
                    dump_event_stream(EventStream(default_events))["events"],
                )
                self.assertEqual(
                    _loss_keys(default_losses), _loss_keys(case["default_losses"])
                )

                encoder = ResponsesStreamEncoder(citations=True)
                encoded_losses: list[Loss] = []
                for event in events:
                    _, emitted = encoder.apply(event)
                    encoded_losses.extend(emitted)
                self.assertEqual(
                    _loss_keys(encoded_losses),
                    _loss_keys(case["responses_stream_losses"]),
                )
                if not case["responses_stream_losses"]:
                    continue
                # A streaming encoder rejects a malformed companion
                # structurally and stays retryable at the same ordinal.
                retry_encoder = ResponsesStreamEncoder(citations=True)
                for event in events[:-2]:
                    retry_encoder.apply(event)
                try:
                    retry_encoder.apply(
                        MessageDelta(
                            stop_reason="end_turn",
                            usage=Usage(),
                            citations=(WebCitation(0, "", "", 0, 1),),
                        )
                    )
                    self.fail("malformed streaming companion accepted")
                except ValueError:
                    pass
                terminal = events[-2]
                assert isinstance(terminal, MessageDelta)
                retry_events, retry_losses = retry_encoder.apply(
                    MessageDelta(
                        stop_reason=terminal.stop_reason,
                        usage=terminal.usage,
                        citations=tuple(terminal.citations or ()),
                    )
                )
                self.assertTrue(retry_events)
                self.assertEqual(
                    _loss_keys(retry_losses),
                    _loss_keys(case["responses_stream_losses"]),
                )

    def test_malformed_companion_is_structural_error(self) -> None:
        wire = {
            "candidates": [
                {
                    "content": {"parts": [{"text": "Hello"}]},
                    "finishReason": "STOP",
                }
            ]
        }
        response, citations, _ = decode_response_with_citations(wire)
        self.assertEqual(citations, [])
        with self.assertRaises(ValueError):
            encode_response_with_citations(
                response,
                [
                    WebCitation(
                        block_index=0,
                        url="https://example.test/x",
                        title="",
                        start_index=0,
                        end_index=6,
                    )
                ],
            )
        with self.assertRaises(ValueError):
            encode_response_with_citations(
                response,
                [
                    WebCitation(
                        block_index=0,
                        url="",
                        title="",
                        start_index=0,
                        end_index=1,
                    )
                ],
            )
        with self.assertRaises(ValueError):
            decode_response_with_citations(
                {
                    "candidates": [
                        {
                            "content": {"parts": [{"text": "Hello"}]},
                            "finishReason": "STOP",
                            "groundingMetadata": "invalid",
                        }
                    ]
                }
            )
        with self.assertRaises(ValueError):
            decode_response_json_with_citations(
                '{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"u"}}],"groundingSupports":[{"segment":{"startIndex":0,"endIndex":99999999999999999999},"groundingChunkIndices":[0]}]}}]}'
            )
        with self.assertRaises(ValueError):
            decode_response_json_with_citations(
                '{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":5}]}'
            )
        from oxa.ir import ToolUseBlock, Response

        tool_response = Response(
            id="r",
            model="m",
            content=[ToolUseBlock(id="t", name="f", input="{}")],
            stop_reason="tool_use",
            usage=Usage(),
        )
        with self.assertRaises(ValueError):
            encode_response_with_citations(
                tool_response,
                [WebCitation(0, "https://example.test/x", "", 0, 1)],
            )

    def test_candidate_field_types_and_int64_ranges_are_structural(self) -> None:
        from oxa.google.gemini.streamin import GeminiStreamError

        cases = (
            ('"index":"0"', "candidates[0].index must be an integer"),
            ('"index":9223372036854775808', "candidates[0].index must be an integer"),
            ('"finishMessage":5', "candidates[0].finishMessage must be a string"),
            ('"continuationToken":[]', "candidates[0].continuationToken must be a string"),
            ('"avgLogprobs":"x"', "candidates[0].avgLogprobs must be a number"),
            ('"avgLogprobs":1e400', "candidates[0].avgLogprobs must be a number"),
            ('"tokenCount":1.5', "candidates[0].tokenCount must be an integer"),
            ('"tokenCount":9223372036854775808', "candidates[0].tokenCount must be an integer"),
        )
        for member, message in cases:
            raw = (
                '{"candidates":[{"content":{"parts":[{"text":"ok"}]},'
                f'"finishReason":"STOP",{member}}}]}}'
            )
            with self.assertRaises(ValueError) as caught:
                decode_response_json_with_citations(raw)
            self.assertIn(message, str(caught.exception))
            decoder = GeminiStreamDecoder()
            chunk = (
                '{"responseId":"r","modelVersion":"m","candidates":['
                f'{{"content":{{"parts":[{{"text":"ok"}}]}},{member}}}]}}'
            )
            with self.assertRaises(ValueError) as caught:
                decoder.feed_json(chunk)
            self.assertIs(type(caught.exception), GeminiStreamError)
            self.assertIn(message, str(caught.exception))
            events = decoder.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":['
                '{"index":0,"content":{"parts":[{"text":"ok"}]},'
                '"finishReason":"STOP","finishMessage":null}]}'
            )
            self.assertEqual(events[-1].type, "message_done")
            self.assertEqual(decoder.losses(), [])
        nulls = (
            '{"candidates":[{"index":null,"content":{"parts":[{"text":"ok"}]},'
            '"finishReason":"STOP","finishMessage":null,"continuationToken":null,'
            '"avgLogprobs":null,"tokenCount":null}]}'
        )
        _, _, losses = decode_response_json_with_citations(nulls)
        self.assertEqual(losses, [])

    def test_stream_metadata_is_isolated_from_caller_chunks(self) -> None:
        # The decoder retains metadata across chunks, so it must deep-copy the
        # caller's objects: mutating a fed chunk afterwards must not change
        # the companion collected at the terminal delta.
        self.assertIs(GeminiStreamError, __import__("oxa.google.gemini.streamin", fromlist=["GeminiStreamError"]).GeminiStreamError)
        chunk = {
            "responseId": "r",
            "modelVersion": "m",
            "candidates": [
                {
                    "content": {"parts": [{"text": "Hi"}]},
                    "finishReason": "STOP",
                    "groundingMetadata": {
                        "groundingChunks": [
                            {"web": {"uri": "https://example.test/x", "title": "X"}}
                        ],
                        "groundingSupports": [
                            {
                                "segment": {"startIndex": 0, "endIndex": 2},
                                "groundingChunkIndices": [0],
                            }
                        ],
                    },
                }
            ],
        }
        decoder = GeminiStreamDecoder(citations=True)
        events = decoder.feed(chunk)
        delta = [e for e in events if isinstance(e, MessageDelta)][0]
        chunk["candidates"][0]["groundingMetadata"]["groundingChunks"][0]["web"][
            "uri"
        ] = "mutated"
        chunk["candidates"][0]["groundingMetadata"]["groundingSupports"][0][
            "groundingChunkIndices"
        ].append(99)
        self.assertEqual(len(delta.citations), 1)
        self.assertEqual(delta.citations[0].url, "https://example.test/x")

    def test_default_stream_encoder_ignores_citation_companion(self) -> None:
        decoder = GeminiStreamDecoder(citations=True)
        events: list[Any] = []
        for chunk in (
            {
                "responseId": "r",
                "modelVersion": "m",
                "candidates": [{"content": {"parts": [{"text": "Hello"}]}}],
            },
            {
                "responseId": "r",
                "modelVersion": "m",
                "candidates": [
                    {
                        "content": {"parts": [{"text": " world"}]},
                        "finishReason": "STOP",
                        "groundingMetadata": {
                            "groundingChunks": [
                                {"web": {"uri": "https://example.test/x", "title": "X"}}
                            ],
                            "groundingSupports": [
                                {
                                    "segment": {"startIndex": 0, "endIndex": 5},
                                    "groundingChunkIndices": [0],
                                }
                            ],
                        },
                    }
                ],
            },
        ):
            events.extend(decoder.feed(chunk))
        encoder = ResponsesStreamEncoder()
        losses: list[Loss] = []
        for event in events:
            _, emitted = encoder.apply(event)
            losses.extend(emitted)
        self.assertEqual(losses, [])


if __name__ == "__main__":
    unittest.main()
