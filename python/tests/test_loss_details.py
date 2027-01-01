"""Canonical loss detail strings that shared vectors do not compare."""

import dataclasses
import json
import unittest

from oxa.google.gemini.encode import encode_request as encode_gemini
from oxa.google.interactions.encode import encode_request as encode_interactions
from oxa.ir import (
    COMPACTION_ITEM_LOSS_DETAIL,
    CompactionItem,
    Loss,
    Request,
    TextBlock,
    load_request,
)
from oxa.ir.native import NativeAnnotation
from oxa.jev.decode import decode_request as decode_jev_request
from oxa.jev.encode import encode_request as encode_jev

ANNOTATION = {
    "source": "anthropic",
    "kind": "cache_control",
    "value": '{"type":"ephemeral"}',
}


class LossDetailsTest(unittest.TestCase):
    def assert_detail(self, losses: list[Loss], path: str, expected: str) -> None:
        matches = [loss for loss in losses if loss.path == path]
        self.assertEqual(len(matches), 1, f"{path}: {losses}")
        self.assertEqual(matches[0].detail, expected, path)

    def test_interactions_request_uses_fixed_details(self) -> None:
        request = load_request(
            json.loads(
                json.dumps(
                    {
                        "specVersion": "0.3.0",
                        "model": "m",
                        "system": [
                            {
                                "type": "text",
                                "text": "sys",
                                "native": [ANNOTATION],
                            }
                        ],
                        "messages": [
                            {
                                "role": "user",
                                "content": [
                                    {"type": "compaction", "content": None},
                                    {"type": "text", "text": "hi"},
                                ],
                            }
                        ],
                        "metadata": {"user_id": "opaque"},
                        "compaction_items": [
                            {"encrypted_content": "cipher", "after_message": -1}
                        ],
                        "tool_change_groups": [
                            {
                                "message_index": 1,
                                "content_index": -1,
                                "parts": [
                                    {
                                        "type": "tool_change",
                                        "change": {
                                            "op": "add",
                                            "tool": {
                                                "name": "f",
                                                "input_schema": {"type": "object"},
                                                "native": [ANNOTATION],
                                            },
                                            "extra": {"future": True},
                                        },
                                    }
                                ],
                            }
                        ],
                    }
                )
            )
        )
        _, losses = encode_interactions(request)
        self.assert_detail(
            losses,
            "system[0].native[0]",
            "Interactions has no native annotation representation",
        )
        self.assert_detail(
            losses,
            "messages[0].content[0]",
            "Anthropic compaction block cannot be represented on the target face",
        )
        self.assert_detail(
            losses, "metadata", "Interactions has no metadata field"
        )
        self.assert_detail(
            losses, "compaction_items[0]", COMPACTION_ITEM_LOSS_DETAIL
        )
        self.assert_detail(
            losses,
            "tool_change_groups[0].parts[0].change.tool.native[0]",
            "Interactions has no native annotation representation",
        )
        self.assert_detail(
            losses,
            "tool_change_groups[0].parts[0].change.extra",
            "source-native tool change extension cannot be represented on the target face",
        )

    def test_gemini_request_uses_fixed_details(self) -> None:
        request = load_request(
            json.loads(
                json.dumps(
                    {
                        "specVersion": "0.3.0",
                        "model": "m",
                        "system": [
                            {
                                "type": "text",
                                "text": "sys",
                                "native": [ANNOTATION],
                            }
                        ],
                        "messages": [
                            {
                                "role": "user",
                                "content": [
                                    {"type": "compaction", "content": None},
                                    {"type": "text", "text": "hi"},
                                ],
                            }
                        ],
                        "compaction_items": [
                            {"encrypted_content": "cipher", "after_message": -1}
                        ],
                    }
                )
            )
        )
        _, losses = encode_gemini(request)
        self.assert_detail(
            losses,
            "system[0].native.cache_control",
            "Gemini cache_control has no IR equivalent",
        )
        self.assert_detail(
            losses,
            "messages[0].content[0]",
            "Anthropic compaction block cannot be represented on the target face",
        )
        self.assert_detail(
            losses, "compaction_items[0]", COMPACTION_ITEM_LOSS_DETAIL
        )

    def test_jev_request_uses_fixed_details(self) -> None:
        base, _ = decode_jev_request(
            json.loads(
                '{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}'
            )
        )
        request: Request = dataclasses.replace(
            base,
            system=[
                TextBlock(
                    text="sys",
                    native=(
                        NativeAnnotation(
                            source="anthropic",
                            kind="cache_control",
                            value='{"type":"ephemeral"}',
                        ),
                    ),
                )
            ],
            compaction_items=[
                CompactionItem(encrypted_content="cipher", after_message=0)
            ],
        )
        _, losses = encode_jev(request)
        self.assert_detail(
            losses,
            "system[0].native[0]",
            "Jev has no native annotation representation",
        )
        self.assert_detail(
            losses, "compaction_items[0]", COMPACTION_ITEM_LOSS_DETAIL
        )


if __name__ == "__main__":
    unittest.main()
