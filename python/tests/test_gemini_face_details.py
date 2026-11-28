"""Focused Gemini face behaviors not pinned by the golden vectors."""

import json
import unittest

from oxa.google.gemini import StreamDecoder, StreamEncoder, decode_request, encode_request
from oxa.ir import (
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    InputJsonDelta,
    MessageStart,
    SignatureDelta,
    ThinkingBlock,
    ToolUseBlock,
    load_request,
)
from oxa.openai.chatcompletions import StreamEncoder as ChatStreamEncoder


class GeminiFaceDetailsTest(unittest.TestCase):
    def test_function_response_parts_decode_to_additional_blocks(self) -> None:
        raw = json.dumps(
            {
                "contents": [
                    {
                        "role": "model",
                        "parts": [
                            {
                                "functionCall": {"id": "c1", "name": "weather", "args": {}},
                                "thoughtSignature": "SIG",
                            }
                        ],
                    },
                    {
                        "role": "user",
                        "parts": [
                            {
                                "functionResponse": {
                                    "id": "c1",
                                    "name": "weather",
                                    "response": {"output": ""},
                                    "parts": [
                                        {"text": "detail"},
                                        {
                                            "inlineData": {
                                                "mimeType": "image/png",
                                                "data": "QQ==",
                                            }
                                        },
                                    ],
                                }
                            }
                        ],
                    },
                ]
            }
        )
        request, losses = decode_request(json.loads(raw), raw)
        self.assertEqual(losses, [])
        result = next(
            block
            for message in request.messages
            for block in message.content
            if getattr(block, "type", "") == "tool_result"
        )
        self.assertEqual(len(result.content), 2)
        self.assertEqual(result.content[0].text, "detail")
        self.assertEqual(result.content[1].data, "QQ==")

    def test_encode_multiblock_tool_result_writes_parts(self) -> None:
        request = load_request(
            {
                "specVersion": "0.3.0",
                "model": "m",
                "messages": [
                    {"role": "user", "content": [{"type": "text", "text": "go"}]},
                    {
                        "role": "assistant",
                        "content": [
                            {
                                "type": "tool_use",
                                "id": "c1",
                                "name": "weather",
                                "input": '{"city":"Paris"}',
                                "signature": "SIG",
                            }
                        ],
                    },
                    {
                        "role": "user",
                        "content": [
                            {
                                "type": "tool_result",
                                "tool_use_id": "c1",
                                "content": [
                                    {"type": "text", "text": "detail"},
                                    {
                                        "type": "image",
                                        "media_type": "image/png",
                                        "data": "QQ==",
                                    },
                                ],
                            }
                        ],
                    },
                ],
            }
        )
        wire, losses = encode_request(request)
        self.assertEqual(losses, [])
        response = wire["contents"][2]["parts"][0]["functionResponse"]
        self.assertEqual(response["response"], {"output": ""})
        self.assertEqual(response["parts"][1]["inlineData"]["data"], "QQ==")

    def test_stream_json_feed_keeps_raw_function_arguments(self) -> None:
        decoder = StreamDecoder()
        events = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"role":"model","parts":[{"functionCall":'
            '{"name":"f","args":{ "x" : 1e+02 }}}]},"finishReason":"STOP"}]}'
        )
        start = next(e for e in events if isinstance(e, ContentBlockStart))
        self.assertEqual(start.block.input, '{ "x" : 1e+02 }')

    def test_stream_encoder_omits_synthetic_ids_and_preserves_args(self) -> None:
        encoder = StreamEncoder()
        events = [
            MessageStart(id="r", model="m"),
            ContentBlockStart(
                index=0,
                block=ToolUseBlock(
                    id="gemini_call_0_0",
                    name="f",
                    input='{"x":1e+02}',
                    signature="SIG",
                ),
            ),
            ContentBlockDelta(index=0, delta=InputJsonDelta(partial_json='{"x":')),
            ContentBlockDelta(index=0, delta=InputJsonDelta(partial_json="1e+02}")),
            ContentBlockStop(index=0),
        ]
        chunks = []
        for ev in events:
            produced, _ = encoder.apply(ev)
            chunks.extend(produced)
        part = chunks[-1]["candidates"][0]["content"]["parts"][0]
        self.assertNotIn("id", part["functionCall"])
        self.assertEqual(part["thoughtSignature"], "SIG")

    def test_thinking_start_signature_reports_at_block_path(self) -> None:
        encoder = ChatStreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        _, losses = encoder.apply(
            ContentBlockStart(index=0, block=ThinkingBlock(thinking="", signature="SIG"))
        )
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "events[1].block")
        produced, losses = encoder.apply(
            ContentBlockDelta(index=0, delta=SignatureDelta(signature="SIG2"))
        )
        self.assertEqual(produced, [])
        self.assertEqual(losses, [])


if __name__ == "__main__":
    unittest.main()
