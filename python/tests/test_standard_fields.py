"""Tests for Responses-standard fields carried by the shared IR."""

import unittest

from oxa.ir import (
    CodecError,
    dump_block,
    dump_request,
    dump_response,
    load_block,
    load_request,
    load_response,
)


class StandardFieldCodecTest(unittest.TestCase):
    def test_block_phase_and_reasoning_kind_round_trip(self) -> None:
        for block in (
            {"type": "text", "text": "answer", "phase": "final_answer"},
            {"type": "refusal", "refusal": "no", "phase": "commentary"},
            {"type": "thinking", "thinking": "step", "kind": "reasoning_text"},
        ):
            with self.subTest(block=block):
                self.assertEqual(dump_block(load_block(block)), block)

    def test_request_nested_phase_round_trip(self) -> None:
        data = {
            "specVersion": "0.3.0",
            "model": "m",
            "messages": [
                {"role": "user", "content": [{"type": "text", "text": "question"}]},
                {"role": "assistant", "content": [
                    {"type": "text", "text": "answer", "phase": "final_answer"},
                    {"type": "thinking", "thinking": "step", "kind": "reasoning_text"},
                ]},
            ],
        }
        self.assertEqual(dump_request(load_request(data)), data)

    def test_cache_write_zero_and_ttl_round_trip(self) -> None:
        data = {
            "specVersion": "0.3.0",
            "id": "r", "model": "m", "content": [], "stop_reason": "end_turn",
            "usage": {
                "input_tokens": 5, "output_tokens": 1,
                "input_tokens_details": {
                    "cached_tokens": 0, "cache_write_tokens": 0,
                    "cache_write_tokens_details": {"ttl_30m_tokens": 0, "ttl_12h_tokens": 3},
                },
            },
        }
        self.assertEqual(dump_response(load_response(data)), data)

    def test_invalid_phase_and_kind_are_rejected(self) -> None:
        for block in (
            {"type": "text", "text": "x", "phase": "draft"},
            {"type": "refusal", "refusal": "x", "phase": 1},
            {"type": "thinking", "thinking": "x", "kind": "other"},
        ):
            with self.subTest(block=block), self.assertRaises((CodecError, ValueError, TypeError)):
                load_block(block)

    def test_invalid_cache_write_counts_are_rejected(self) -> None:
        for details in (
            {"cached_tokens": 0, "cache_write_tokens": -1},
            {"cached_tokens": 0, "cache_write_tokens_details": {"ttl_30m_tokens": True}},
            {"cached_tokens": 0, "cache_write_tokens_details": []},
            {"cache_write_tokens": 1},
        ):
            data = {
                "specVersion": "0.3.0", "id": "r", "model": "m",
                "content": [], "stop_reason": "end_turn",
                "usage": {"input_tokens": 0, "output_tokens": 0, "input_tokens_details": details},
            }
            with self.subTest(details=details), self.assertRaises((CodecError, ValueError, TypeError)):
                load_response(data)


class StandardFieldCrossFaceTest(unittest.TestCase):
    def test_responses_nested_output_phase_losses(self) -> None:
        from oxa.ir import (
            CustomToolResultBlock,
            Message,
            Request,
            Response,
            TextBlock,
            ToolResultBlock,
            Usage,
        )
        from oxa.openai.responses import encode_request, encode_response

        for content, expected_path in (
            (
                [Message(role="user", content=[TextBlock(text="go")]),
                 Message(role="user", content=[
                     ToolResultBlock(
                         tool_use_id="call_1",
                         content=[TextBlock(text="ok", phase="commentary")],
                     )
                 ])],
                "messages[1].content[0].content[0].phase",
            ),
            (
                [Message(role="user", content=[TextBlock(text="go")]),
                 Message(role="user", content=[
                     CustomToolResultBlock(
                         tool_use_id="call_1",
                         output=[TextBlock(text="ok", phase="commentary")],
                     )
                 ])],
                "messages[1].content[0].output[0].phase",
            ),
        ):
            _, losses = encode_request(Request(model="m", messages=content))
            self.assertIn(
                (expected_path, "phase", "unmapped-field"),
                {(loss.path, loss.field, loss.reason) for loss in losses},
            )
        _, losses = encode_response(
            Response(
                id="r",
                model="m",
                content=[
                    CustomToolResultBlock(
                        tool_use_id="call_1",
                        output=[TextBlock(text="ok", phase="commentary")],
                    )
                ],
                stop_reason="end_turn",
                usage=Usage(),
            )
        )
        self.assertIn(
            ("content[0].output[0].phase", "phase", "unmapped-field"),
            {(loss.path, loss.field, loss.reason) for loss in losses},
        )

    def test_face_encoders_reject_invalid_standard_fields(self) -> None:
        from oxa import jev
        from oxa.anthropic.messages import encode_response as an_encode_response
        from oxa.google.gemini import encode_response as gemini_encode_response
        from oxa.google.interactions import encode_response as interactions_encode_response
        from oxa.ir import (
            ContentBlockStart,
            Message,
            MessageStart,
            RefusalBlock,
            Request,
            Response,
            TextBlock,
            ThinkingBlock,
            Usage,
        )
        from oxa.openai.chatcompletions import encode_response as cc_encode_response
        from oxa.openai.responses import encode_response as responses_encode_response

        responses = (
            Response(id="r", model="m", content=[TextBlock(text="x", phase="vendor")],
                     stop_reason="end_turn", usage=Usage()),
            Response(id="r", model="m", content=[RefusalBlock(refusal="x", phase="vendor")],
                     stop_reason="end_turn", usage=Usage()),
            Response(id="r", model="m", content=[ThinkingBlock(thinking="x", kind="vendor")],
                     stop_reason="end_turn", usage=Usage()),
        )
        for name, encode in (
            ("chatcompletions", cc_encode_response),
            ("anthropic", an_encode_response),
            ("gemini", gemini_encode_response),
            ("interactions", interactions_encode_response),
            ("jev", jev.encode_response),
            ("responses", responses_encode_response),
        ):
            for response in responses:
                with self.subTest(face=name, content=response.content), self.assertRaises(ValueError):
                    encode(response)

        request = Request(
            model="m",
            messages=[Message(role="assistant", content=[TextBlock(text="x", phase="vendor")])],
        )
        from oxa.anthropic.messages import encode_request as an_encode_request
        from oxa.google.gemini import encode_request as gemini_encode_request
        from oxa.google.interactions import encode_request as interactions_encode_request
        from oxa.openai.chatcompletions import encode_request as cc_encode_request
        from oxa.openai.responses import encode_request as responses_encode_request

        for name, encode in (
            ("chatcompletions", cc_encode_request),
            ("anthropic", an_encode_request),
            ("gemini", gemini_encode_request),
            ("interactions", interactions_encode_request),
            ("responses", responses_encode_request),
        ):
            with self.subTest(face=name, request=True), self.assertRaises(ValueError):
                encode(request)

        from oxa.anthropic.messages import StreamEncoder as AnthropicEncoder
        from oxa.google.gemini import StreamEncoder as GeminiEncoder
        from oxa.google.interactions import StreamEncoder as InteractionsEncoder
        from oxa.openai.chatcompletions import StreamEncoder as ChatEncoder
        from oxa.openai.responses import StreamEncoder as ResponsesEncoder

        for name, cls in (
            ("chatcompletions", ChatEncoder),
            ("anthropic", AnthropicEncoder),
            ("gemini", GeminiEncoder),
            ("interactions", InteractionsEncoder),
            ("responses", ResponsesEncoder),
        ):
            for block in (TextBlock(text="x", phase="vendor"), ThinkingBlock(thinking="x", kind="vendor")):
                encoder = cls()
                encoder.apply(MessageStart(id="r", model="m"))
                with self.subTest(face=name, stream=block), self.assertRaises(ValueError):
                    encoder.apply(ContentBlockStart(index=0, block=block))
