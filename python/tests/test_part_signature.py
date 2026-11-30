import unittest

from oxa.anthropic.messages import StreamEncoder as AnthropicStreamEncoder
from oxa.ir import LOSS_UNMAPPED_FIELD, LOSS_UNSUPPORTED_SEMANTIC
from oxa.ir.checker import validate_event_stream
from oxa.ir.codec import dump_block, load_block
from oxa.ir.types import (
    CitationDelta,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    EventStream,
    InputJsonDelta,
    Message,
    MessageDelta,
    MessageDone,
    MessageStart,
    SignatureDelta,
    TextBlock,
    TextCitation,
    TextDelta,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
)
from oxa.openai.chatcompletions import StreamEncoder as ChatCompletionsStreamEncoder
from oxa.openai.responses import StreamEncoder as ResponsesStreamEncoder


class PartSignatureTests(unittest.TestCase):
    def test_block_json_round_trip_preserves_signature(self) -> None:
        for block in (
            {"type": "text", "text": "hi", "signature": "text-sig"},
            {"type": "tool_use", "id": "c", "name": "f", "input": "{}", "signature": "call-sig"},
        ):
            self.assertEqual(dump_block(load_block(block)), block)

    def test_text_accepts_trailing_signature_delta(self) -> None:
        stream = EventStream(
            events=[
                MessageStart(id="id", model="m"),
                ContentBlockStart(index=0, block=TextBlock(text="")),
                ContentBlockDelta(index=0, delta=SignatureDelta(signature="sig")),
                ContentBlockStop(index=0),
                MessageDelta(stop_reason="end_turn", usage=Usage(input_tokens=0, output_tokens=0)),
                MessageDone(),
            ]
        )
        validate_event_stream(stream)

    def test_responses_signature_paths_follow_original_content_indices(self) -> None:
        from oxa.openai.responses.normalize import encode_user_message

        message = Message(
            role="user",
            content=[
                TextBlock(text="also", signature="text-sig"),
                ToolResultBlock(
                    tool_use_id="c", content=[TextBlock(text="ok", signature="result-sig")]
                ),
            ],
        )
        _, losses = encode_user_message(message, "messages[2]")
        paths = {item.path for item in losses if item.field == "signature"}
        self.assertEqual(
            paths,
            {
                "messages[2].content[0].signature",
                "messages[2].content[1].content[0].signature",
            },
        )
        message = Message(
            role="user",
            content=[
                ToolResultBlock(tool_use_id="c", content=[TextBlock(text="ok")]),
                TextBlock(text="also", signature="text-sig"),
            ],
        )
        _, losses = encode_user_message(message, "messages[2]")
        self.assertEqual(
            [item.path for item in losses if item.field == "signature"],
            ["messages[2].content[1].signature"],
        )

    def test_responses_signature_path_after_tool_change_boundary(self) -> None:
        from oxa.ir.types import Request, ToolChangeGroup
        from oxa.openai.responses import encode_request

        request = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        TextBlock(text="first"),
                        TextBlock(text="second", signature="sig"),
                    ],
                )
            ],
            tool_change_groups=[ToolChangeGroup(message_index=0, content_index=1, parts=[])],
        )
        _, losses = encode_request(request)
        self.assertEqual(
            [item.path for item in losses if item.field == "signature"],
            ["messages[0].content[1].signature"],
        )

    def test_stream_signatures_require_matching_open_block(self) -> None:
        for encoder_type in (
            AnthropicStreamEncoder,
            ChatCompletionsStreamEncoder,
            ResponsesStreamEncoder,
        ):
            with self.subTest(encoder=encoder_type.__module__):
                encoder = encoder_type()
                encoder.apply(MessageStart(id="m", model="model"))
                with self.assertRaises(ValueError):
                    encoder.apply(ContentBlockDelta(index=0, delta=SignatureDelta(signature="sig")))
                encoder = encoder_type()
                encoder.apply(MessageStart(id="m", model="model"))
                encoder.apply(ContentBlockStart(index=0, block=TextBlock(text="")))
                with self.assertRaises(ValueError):
                    encoder.apply(ContentBlockDelta(index=1, delta=SignatureDelta(signature="sig")))

    def test_signed_text_start_and_signature_delta_report_once(self) -> None:
        for encoder_type in (
            AnthropicStreamEncoder,
            ChatCompletionsStreamEncoder,
            ResponsesStreamEncoder,
        ):
            with self.subTest(encoder=encoder_type.__module__):
                encoder = encoder_type()
                encoder.apply(MessageStart(id="m", model="model"))
                _, losses = encoder.apply(
                    ContentBlockStart(index=0, block=TextBlock(text="", signature="start-sig"))
                )
                self.assertEqual(
                    [(item.path, item.field, item.reason) for item in losses],
                    [("events[1].block", "signature", LOSS_UNMAPPED_FIELD)],
                )
                events, losses = encoder.apply(
                    ContentBlockDelta(index=0, delta=SignatureDelta(signature="delta-sig"))
                )
                self.assertEqual((events, losses), ([], []))

    def test_stream_signature_delta_is_terminal_for_text_and_tool(self) -> None:
        for encoder_type in (
            AnthropicStreamEncoder,
            ChatCompletionsStreamEncoder,
            ResponsesStreamEncoder,
        ):
            for block, late in (
                (TextBlock(text=""), TextDelta(text="late")),
                (
                    TextBlock(text=""),
                    CitationDelta(
                        citation=TextCitation(source="openai", value='{"type":"url_citation"}')
                    ),
                ),
                (ToolUseBlock(id="c", name="f", input="{}"), InputJsonDelta(partial_json="{}")),
            ):
                with self.subTest(encoder=encoder_type.__module__, block=block.type):
                    encoder = encoder_type()
                    encoder.apply(MessageStart(id="m", model="model"))
                    encoder.apply(ContentBlockStart(index=0, block=block))
                    encoder.apply(ContentBlockDelta(index=0, delta=SignatureDelta(signature="sig")))
                    with self.assertRaises(ValueError):
                        encoder.apply(
                            ContentBlockDelta(index=0, delta=SignatureDelta(signature="again"))
                        )
                    with self.assertRaises(ValueError):
                        encoder.apply(ContentBlockDelta(index=0, delta=late))

    def test_anthropic_stream_reports_signature_and_citation_on_one_block(self) -> None:
        """A block carrying both must report both; neither overwrites the other."""
        encoder = AnthropicStreamEncoder()
        encoder.apply(MessageStart(id="msg_1", model="claude-3-7-sonnet-20250219"))

        events, losses = encoder.apply(
            ContentBlockStart(
                index=0,
                block=TextBlock(
                    text="Docs",
                    signature="SIG",
                    citations=(
                        TextCitation(
                            source="openai",
                            value='{"type":"url_citation","url":"https://example.test"}',
                        ),
                    ),
                ),
            )
        )

        by_field: dict[str, list] = {}
        for item in losses:
            by_field.setdefault(item.field, []).append(item)
        self.assertEqual(
            [(item.path, item.reason) for item in by_field.get("signature", [])],
            [("events[1].block", LOSS_UNMAPPED_FIELD)],
        )
        self.assertEqual(
            [item.reason for item in by_field.get("citations", [])],
            [LOSS_UNSUPPORTED_SEMANTIC],
        )
        self.assertEqual(len(losses), 2)
        self.assertEqual(len(events), 1)

        events, losses = encoder.apply(
            ContentBlockDelta(index=0, delta=SignatureDelta(signature="SIG_2"))
        )
        self.assertEqual((events, losses), ([], []))
