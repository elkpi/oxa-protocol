"""Review regressions: tool-change validation and canonical compaction losses."""

import dataclasses
import json
import unittest

from oxa.anthropic.messages.encode import encode_request as encode_anthropic
from oxa.google.gemini.encode import encode_request as encode_gemini
from oxa.google.gemini.encode import encode_response as encode_gemini_response
from oxa.google.interactions.encode import (
    encode_request as encode_interactions,
    encode_response as encode_interactions_response,
)
from oxa.ir import (
    COMPACTION_ITEM_LOSS_DETAIL,
    CompactionItem,
    CompactionItemBlock,
    Loss,
    Message,
    Request,
    Response,
    TextBlock,
    Tool,
    ToolChange,
    ToolChangeGroup,
    ToolChangePart,
    ToolChangeRef,
    ToolResultBlock,
    Usage,
)
from oxa.jev.encode import encode_request as encode_jev
from oxa.jev.encode import encode_response as encode_jev_response
from oxa.jev.decode import decode_request as decode_jev_request
from oxa.openai.chatcompletions.encode import encode_request as encode_chatcompletions
from oxa.openai.responses.encode import encode_request as encode_responses


def base_request(groups: list[ToolChangeGroup]) -> Request:
    req, _ = decode_jev_request(
        json.loads('{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}')
    )
    return dataclasses.replace(req, tool_change_groups=groups)


class ToolChangeValidationTest(unittest.TestCase):
    def encoders(self):
        return {
            "anthropic": encode_anthropic,
            "chatcompletions": encode_chatcompletions,
            "responses": encode_responses,
            "gemini": encode_gemini,
            "interactions": encode_interactions,
            "jev": encode_jev,
        }

    def test_invalid_positions_and_shapes_are_rejected(self) -> None:
        tool = Tool(name="f", input_schema={})
        for name, encode in self.encoders().items():
            with self.subTest(face=name):
                bad_position = [
                    ToolChangeGroup(
                        message_index=99,
                        content_index=-1,
                        parts=[ToolChangePart(type="tool_change", change=ToolChange(op="add", tool=tool))],
                    )
                ]
                with self.assertRaises(ValueError):
                    encode(base_request(bad_position))
                bad_shape = [
                    ToolChangeGroup(
                        message_index=1,
                        content_index=-1,
                        parts=[
                            ToolChangePart(
                                type="tool_change",
                                change=ToolChange(
                                    op="add",
                                    tool=tool,
                                    ref=ToolChangeRef(type="tool_reference", name="f"),
                                ),
                            )
                        ],
                    )
                ]
                with self.assertRaises(ValueError):
                    encode(base_request(bad_shape))

    def test_invalid_compaction_items_are_rejected(self) -> None:
        for name, encode in self.encoders().items():
            with self.subTest(face=name):
                base = base_request([])
                encode(
                    dataclasses.replace(
                        base,
                        compaction_items=[
                            CompactionItem(
                                encrypted_content="cipher",
                                after_message=-1,
                                id="cmp_1",
                                created_by="op",
                            )
                        ],
                    )
                )
                for item in (
                    CompactionItem(encrypted_content="cipher", after_message=-2),
                    CompactionItem(
                        encrypted_content="cipher", after_message=len(base.messages)
                    ),
                    CompactionItem(encrypted_content="", after_message=-1),
                    CompactionItem(
                        encrypted_content="cipher", after_message=-1, id=5
                    ),
                    CompactionItem(
                        encrypted_content="cipher", after_message=-1, created_by=5
                    ),
                ):
                    with self.subTest(face=name, item=item):
                        with self.assertRaises(ValueError):
                            encode(
                                dataclasses.replace(
                                    base,
                                    compaction_items=[item],
                                )
                            )


class CompactionResponseDetailTest(unittest.TestCase):
    def test_compaction_item_uses_canonical_detail(self) -> None:
        resp = Response(
            id="r",
            model="m",
            content=[CompactionItemBlock(encrypted_content="cipher"), TextBlock(text='{"q": 1}')],
            stop_reason="end_turn",
            usage=Usage(input_tokens=1, output_tokens=1),
        )
        for name, encode in (
            ("gemini", encode_gemini_response),
            ("interactions", encode_interactions_response),
            ("jev", encode_jev_response),
        ):
            with self.subTest(face=name):
                _, losses = encode(resp)
                compaction = [item for item in losses if item.path == "content[0]"]
                self.assertEqual(len(compaction), 1)
                self.assertEqual(compaction[0].field, "type")
                self.assertEqual(compaction[0].reason, "unsupported-semantic")
                self.assertEqual(compaction[0].detail, COMPACTION_ITEM_LOSS_DETAIL)


if __name__ == "__main__":
    unittest.main()
