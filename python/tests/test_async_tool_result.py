"""Async tool result lifecycle (spec/12 N-AN-24, spec/01 INV-3a)."""

from __future__ import annotations

import json
import unittest

from oxa.anthropic.messages import decode_request, encode_request
from oxa.google.gemini.encode import encode_request as gemini_encode_request
from oxa.google.interactions.encode import encode_request as interactions_encode_request
from oxa.ir import ToolResultBlock, load_request
from oxa.ir.codec import CodecError
from oxa.ir.tool_result_status import has_running_tool_results
from oxa.jev.encode import encode_request as jev_encode_request
from oxa.openai.chatcompletions.encode import encode_request as cc_encode_request
from oxa.openai.responses.encode import encode_request as responses_encode_request

BASE = {
    "model": "m",
    "max_tokens": 10,
    "messages": [
        {"role": "user", "content": "start"},
        {
            "role": "assistant",
            "content": [{"type": "tool_use", "id": "toolu_1", "name": "job", "input": {}}],
        },
    ],
}


def wire_request(*tail: dict) -> dict:
    doc = json.loads(json.dumps(BASE))
    doc["messages"].extend(tail)
    return doc


def running_wire(with_final: bool = False) -> dict:
    tail = [
        {
            "role": "user",
            "content": [
                {
                    "type": "tool_result",
                    "tool_use_id": "toolu_1",
                    "content": "Started job 12.",
                    "status": "running",
                }
            ],
        },
        {"role": "assistant", "content": [{"type": "text", "text": "waiting"}]},
    ]
    if with_final:
        tail.append(
            {
                "role": "user",
                "content": [
                    {"type": "tool_result", "tool_use_id": "toolu_1", "content": "Job 12 done."}
                ],
            }
        )
    return wire_request(*tail)


class AsyncToolResultTest(unittest.TestCase):
    def test_status_conflict_with_is_error_is_structural(self) -> None:
        for is_error in (True, False, None):
            wire = wire_request(
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "toolu_1",
                            "content": "x",
                            "status": "running",
                            "is_error": is_error,
                        }
                    ],
                }
            )
            with self.subTest(is_error=is_error):
                with self.assertRaisesRegex(ValueError, "cannot be combined with is_error"):
                    decode_request(wire)

    def test_non_string_status_is_structural(self) -> None:
        wire = wire_request(
            {
                "role": "user",
                "content": [
                    {
                        "type": "tool_result",
                        "tool_use_id": "toolu_1",
                        "content": "x",
                        "status": 3,
                    }
                ],
            }
        )
        with self.assertRaises(ValueError):
            decode_request(wire)

    def test_running_then_final_decodes_and_closed_twice_fails(self) -> None:
        req, _ = decode_request(running_wire(True))
        self.assertTrue(has_running_tool_results(req))
        running_only, _ = decode_request(running_wire(False))
        self.assertTrue(has_running_tool_results(running_only))

        closed_twice = running_wire(True)
        closed_twice["messages"].extend(
            [
                {"role": "assistant", "content": [{"type": "text", "text": "done"}]},
                {
                    "role": "user",
                    "content": [
                        {"type": "tool_result", "tool_use_id": "toolu_1", "content": "third"}
                    ],
                },
            ]
        )
        with self.assertRaisesRegex(ValueError, "INV-3"):
            decode_request(closed_twice)

    def test_failed_derives_is_error_and_encodes_status_only(self) -> None:
        req, losses = decode_request(
            wire_request(
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "toolu_1",
                            "content": "Job 12 failed.",
                            "status": "failed",
                        }
                    ],
                }
            )
        )
        self.assertEqual(losses, [])
        block = req.messages[2].content[0]
        self.assertIsInstance(block, ToolResultBlock)
        assert isinstance(block, ToolResultBlock)
        self.assertTrue(block.is_error)
        self.assertEqual(block.status, "failed")
        encoded, _ = encode_request(req)
        out_block = encoded["messages"][2]["content"][0]
        self.assertEqual(out_block.get("status"), "failed")
        self.assertNotIn("is_error", out_block)

    def test_running_refused_on_non_anthropic_faces(self) -> None:
        req, _ = decode_request(running_wire(False))
        faces = {
            "chatcompletions": cc_encode_request,
            "responses": responses_encode_request,
            "gemini": gemini_encode_request,
            "interactions": interactions_encode_request,
            "jev": jev_encode_request,
        }
        for name, encode in faces.items():
            with self.subTest(face=name):
                with self.assertRaisesRegex(ValueError, name):
                    encode(req)

    def test_unknown_status_is_unmapped_value_loss(self) -> None:
        req, losses = decode_request(
            wire_request(
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "toolu_1",
                            "content": "x",
                            "status": "queued",
                        }
                    ],
                }
            )
        )
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].reason, "unmapped-value")
        self.assertEqual(losses[0].field, "status")
        block = req.messages[2].content[0]
        assert isinstance(block, ToolResultBlock)
        self.assertEqual(block.status, "")
        self.assertFalse(block.is_error)

    def test_null_status_reads_as_absent_without_loss(self) -> None:
        req, losses = decode_request(
            wire_request(
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "toolu_1",
                            "content": "x",
                            "status": None,
                        }
                    ],
                }
            )
        )
        self.assertEqual(losses, [])
        block = req.messages[2].content[0]
        assert isinstance(block, ToolResultBlock)
        self.assertEqual(block.status, "")

    def test_completed_converts_without_loss(self) -> None:
        req, _ = decode_request(
            wire_request(
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "toolu_1",
                            "content": "done",
                            "status": "completed",
                        }
                    ],
                }
            )
        )
        _wire, losses = cc_encode_request(req)
        self.assertEqual(losses, [])

    def test_ir_codec_status_consistency(self) -> None:
        doc = {
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [
                {"role": "user", "content": [{"type": "text", "text": "hi"}]},
                {
                    "role": "assistant",
                    "content": [{"type": "tool_use", "id": "t1", "name": "job", "input": {}}],
                },
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "t1",
                            "content": [],
                            "status": "failed",
                        }
                    ],
                },
            ],
        }
        with self.assertRaises(CodecError):
            load_request(doc)
        doc["messages"][2]["content"][0]["is_error"] = True
        req = load_request(doc)
        self.assertEqual(req.messages[2].content[0].status, "failed")  # type: ignore[union-attr]


if __name__ == "__main__":
    unittest.main()
