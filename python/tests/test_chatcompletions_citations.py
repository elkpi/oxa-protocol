"""Explicit Chat Completions web citation encoding (spec/10 N-CC-19)."""

from __future__ import annotations

import json
import unittest

from oxa.ir import (
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    Response,
    TextBlock,
    TextCitation,
    ThinkingBlock,
    Usage,
    WebCitation,
)
from oxa.openai.chatcompletions import (
    decode_response_json,
    encode_response,
    encode_response_with_citations,
)


def _response() -> Response:
    return Response(
        id="resp_cite",
        model="m",
        content=[
            TextBlock(text="A🌍"),
            ThinkingBlock(thinking="plan"),
            TextBlock(text="B"),
        ],
        stop_reason="end_turn",
        usage=Usage(input_tokens=1, output_tokens=1),
    )


class ChatCompletionsCitationsTest(unittest.TestCase):
    def test_explicit_encode_writes_nested_annotations_with_shifted_offsets(
        self,
    ) -> None:
        citations = [
            WebCitation(
                block_index=2,
                url="https://example.test/b",
                title="",
                start_index=0,
                end_index=1,
            ),
            WebCitation(
                block_index=0,
                url="https://example.test/a",
                title="A",
                start_index=1,
                end_index=2,
            ),
        ]
        out, losses = encode_response_with_citations(_response(), citations)
        self.assertEqual(losses, [])
        self.assertEqual(
            out["choices"][0]["message"]["annotations"],
            [
                {
                    "type": "url_citation",
                    "url_citation": {
                        "start_index": 3,
                        "end_index": 4,
                        "title": "",
                        "url": "https://example.test/b",
                    },
                },
                {
                    "type": "url_citation",
                    "url_citation": {
                        "start_index": 1,
                        "end_index": 3,
                        "title": "A",
                        "url": "https://example.test/a",
                    },
                },
            ],
        )

    def test_default_encode_writes_no_annotations(self) -> None:
        out, losses = encode_response(_response())
        self.assertEqual(losses, [])
        self.assertNotIn("annotations", out["choices"][0]["message"])
        self.assertNotIn('"annotations"', json.dumps(out))

    def test_explicit_encode_keeps_text_block_citation_loss(self) -> None:
        response = Response(
            id="resp_cite",
            model="m",
            content=[
                TextBlock(
                    text="A🌍",
                    citations=(TextCitation(source="openai", value='{"type":"url_citation"}'),),
                )
            ],
            stop_reason="end_turn",
            usage=Usage(input_tokens=1, output_tokens=1),
        )
        out, losses = encode_response_with_citations(
            response,
            [
                WebCitation(
                    block_index=0,
                    url="https://example.test/a",
                    title="A",
                    start_index=0,
                    end_index=1,
                )
            ],
        )
        self.assertEqual(len(out["choices"][0]["message"]["annotations"]), 1)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [("content[0].citations", "citations", LOSS_UNSUPPORTED_SEMANTIC)],
        )

    def test_empty_companion_omits_annotations(self) -> None:
        out, losses = encode_response_with_citations(_response(), [])
        self.assertEqual(losses, [])
        self.assertNotIn("annotations", out["choices"][0]["message"])

    def test_malformed_companion_is_structural_error(self) -> None:
        response = _response()
        cases = {
            "empty url": [
                WebCitation(0, "", "A", 0, 1),
            ],
            "block out of range": [
                WebCitation(3, "https://example.test/a", "A", 0, 1),
            ],
            "negative block": [
                WebCitation(-1, "https://example.test/a", "A", 0, 1),
            ],
            "negative start": [
                WebCitation(0, "https://example.test/a", "A", -1, 1),
            ],
            "out of bounds": [
                WebCitation(0, "https://example.test/a", "A", 0, 3),
            ],
            "inverted": [
                WebCitation(0, "https://example.test/a", "A", 2, 1),
            ],
            "empty range": [
                WebCitation(0, "https://example.test/a", "A", 1, 1),
            ],
        }
        for name, citations in cases.items():
            with self.subTest(name), self.assertRaises(ValueError):
                encode_response_with_citations(response, citations)
        non_text = Response(
            id="resp_nontext",
            model="m",
            content=[ThinkingBlock(thinking="x")],
            stop_reason="end_turn",
            usage=Usage(input_tokens=1, output_tokens=1),
        )
        with self.assertRaises(ValueError):
            encode_response_with_citations(
                non_text, [WebCitation(0, "https://example.test/a", "A", 0, 1)]
            )

    def test_default_decode_still_reports_message_annotations_loss(self) -> None:
        raw = json.dumps(
            {
                "id": "resp_cite",
                "object": "chat.completion",
                "created": 0,
                "model": "m",
                "choices": [
                    {
                        "index": 0,
                        "message": {
                            "role": "assistant",
                            "content": "A",
                            "annotations": [
                                {
                                    "type": "url_citation",
                                    "url_citation": {
                                        "start_index": 0,
                                        "end_index": 1,
                                        "title": "A",
                                        "url": "https://example.test/a",
                                    },
                                }
                            ],
                        },
                        "finish_reason": "stop",
                    }
                ],
                "usage": {
                    "prompt_tokens": 1,
                    "completion_tokens": 1,
                    "total_tokens": 2,
                },
            }
        )
        _, losses = decode_response_json(raw)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [
                (
                    "choices[0].message.annotations",
                    "annotations",
                    LOSS_UNMAPPED_FIELD,
                )
            ],
        )


if __name__ == "__main__":
    unittest.main()
