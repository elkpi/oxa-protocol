"""Interactions thought signature bindings and checked request gate."""

import unittest

from oxa.google.interactions import (
    InteractionsError,
    InteractionsStreamError,
    StreamDecoder,
    decode_response,
    decode_response_with_signature_bindings,
    encode_request,
    encode_request_json,
    encode_request_json_strict_schema,
    encode_request_strict_schema,
)
from oxa.ir import (
    SIGNATURE_ORIGIN_ANTHROPIC,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    SIGNATURE_ORIGIN_INTERACTIONS,
    Message,
    Request,
    TextBlock,
    ThinkingBlock,
    ToolResultBlock,
    bind_signature,
    call_fingerprint,
    load_request,
    request_signature_ref,
    response_signature_ref,
    signature_fingerprint,
)
from oxa.ir.native import NativeAnnotation

RESPONSE_WIRE = {
    "id": "r",
    "model": "m",
    "status": "completed",
    "steps": [
        {
            "type": "thought",
            "summary": [{"type": "text", "text": "Check"}],
            "signature": "IX_SIG",
        },
        {"type": "model_output", "content": [{"type": "text", "text": "Warm"}]},
    ],
    "usage": {"total_input_tokens": 1, "total_output_tokens": 1},
}


def _request(content=None):
    return Request(
        model="m",
        messages=[
            Message(role="user", content=[TextBlock(text="Weather?")]),
            Message(
                role="assistant",
                content=content
                if content is not None
                else [ThinkingBlock(thinking="Check", signature="IX_SIG")],
            ),
        ],
    )


class InteractionsSignatureDecodeTest(unittest.TestCase):
    def test_explicit_decode_binds_signed_thought_steps(self) -> None:
        response, bindings, losses = decode_response_with_signature_bindings(RESPONSE_WIRE)
        self.assertEqual(losses, [])
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].origin, SIGNATURE_ORIGIN_INTERACTIONS)
        self.assertEqual(bindings[0].ref, response_signature_ref(0))
        self.assertEqual(bindings[0].block_type, "thinking")
        self.assertEqual(bindings[0].signature_fingerprint, signature_fingerprint("IX_SIG"))
        self.assertTrue(bindings[0].matches(response_signature_ref(0), response.content[0]))
        legacy, legacy_losses = decode_response(RESPONSE_WIRE)
        self.assertEqual(legacy, response)
        self.assertEqual(legacy_losses, losses)
        self.assertNotIn("IX_SIG", repr(bindings))

        unsigned = {
            "id": "r",
            "model": "m",
            "status": "completed",
            "steps": [{"type": "thought", "summary": [{"type": "text", "text": "Check"}]}],
        }
        _, unsigned_bindings, _ = decode_response_with_signature_bindings(unsigned)
        self.assertEqual(unsigned_bindings, [])


class InteractionsSignatureStreamTest(unittest.TestCase):
    def test_stream_collector_publishes_after_stop(self) -> None:
        decoder = StreamDecoder(signature_bindings=True)
        events = [
            {
                "event_type": "interaction.created",
                "interaction": {"id": "r", "model": "m"},
            },
            {
                "event_type": "step.start",
                "index": 0,
                "step": {"type": "thought", "summary": []},
            },
            {
                "event_type": "step.delta",
                "index": 0,
                "delta": {
                    "type": "thought_summary",
                    "content": {"type": "text", "text": "Check"},
                },
            },
            {
                "event_type": "step.delta",
                "index": 0,
                "delta": {"type": "thought_signature", "signature": "IX_SIG"},
            },
        ]
        for event in events:
            decoder.feed(event)
        self.assertEqual(decoder.signature_bindings(), [])
        decoder.feed({"event_type": "step.stop", "index": 0})
        bindings = decoder.signature_bindings()
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].origin, SIGNATURE_ORIGIN_INTERACTIONS)
        self.assertEqual(bindings[0].ref, response_signature_ref(0))
        self.assertEqual(bindings[0].signature_fingerprint, signature_fingerprint("IX_SIG"))
        bindings.clear()
        self.assertEqual(len(decoder.signature_bindings()), 1)

    def test_function_call_signature_delta_binds_tool_block(self) -> None:
        decoder = StreamDecoder(signature_bindings=True)
        frames = [
            {
                "event_type": "interaction.created",
                "interaction": {"id": "r", "model": "m"},
            },
            {
                "event_type": "step.start",
                "index": 0,
                "step": {"type": "thought", "summary": []},
            },
            {
                "event_type": "step.delta",
                "index": 0,
                "delta": {"type": "thought_signature", "signature": "S"},
            },
            {"event_type": "step.stop", "index": 0},
            {
                "event_type": "step.start",
                "index": 7,
                "step": {"type": "function_call", "id": "call", "name": "f"},
            },
            {
                "event_type": "step.delta",
                "index": 7,
                "delta": {"type": "arguments_delta", "arguments": "{ }"},
            },
            {
                "event_type": "step.delta",
                "index": 7,
                "delta": {"type": "thought_signature", "signature": "T"},
            },
            {"event_type": "step.stop", "index": 7},
        ]
        for frame in frames[:4]:
            decoder.feed(frame)
        self.assertEqual(len(decoder.signature_bindings()), 1)
        for frame in frames[4:-1]:
            decoder.feed(frame)
        self.assertEqual(len(decoder.signature_bindings()), 1)
        decoder.feed(frames[-1])
        bindings = decoder.signature_bindings()
        self.assertEqual(len(bindings), 2)
        self.assertEqual(bindings[1].origin, SIGNATURE_ORIGIN_INTERACTIONS)
        self.assertEqual(bindings[1].ref, response_signature_ref(1))
        self.assertEqual(bindings[1].call_fingerprint, call_fingerprint("f", "{ }"))
        self.assertEqual(bindings[1].signature_fingerprint, signature_fingerprint("T"))

    def test_failed_stop_publishes_no_binding(self) -> None:
        decoder = StreamDecoder(signature_bindings=True)
        for frame in (
            {
                "event_type": "interaction.created",
                "interaction": {"id": "r", "model": "m"},
            },
            {
                "event_type": "step.start",
                "index": 4,
                "step": {"type": "thought", "summary": []},
            },
            {
                "event_type": "step.delta",
                "index": 4,
                "delta": {"type": "thought_signature", "signature": "S"},
            },
        ):
            decoder.feed(frame)
        with self.assertRaises(InteractionsStreamError):
            decoder.feed({"event_type": "step.stop", "index": 5})
        self.assertEqual(decoder.signature_bindings(), [])
        decoder.feed({"event_type": "step.stop", "index": 4})
        self.assertEqual(len(decoder.signature_bindings()), 1)

    def test_legacy_stream_decoder_collects_nothing(self) -> None:
        decoder = StreamDecoder()
        for frame in (
            {
                "event_type": "interaction.created",
                "interaction": {"id": "r", "model": "m"},
            },
            {
                "event_type": "step.start",
                "index": 0,
                "step": {"type": "thought", "summary": []},
            },
            {
                "event_type": "step.delta",
                "index": 0,
                "delta": {"type": "thought_signature", "signature": "S"},
            },
            {"event_type": "step.stop", "index": 0},
        ):
            decoder.feed(frame)
        self.assertEqual(decoder.signature_bindings(), [])


class InteractionsSignatureEncodeTest(unittest.TestCase):
    def test_declared_same_origin_replays_signature(self) -> None:
        request = _request()
        out, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_INTERACTIONS
        )
        self.assertEqual(losses, [])
        assert out is not None
        self.assertEqual(out["input"][1]["signature"], "IX_SIG")
        legacy, _ = encode_request(request)
        self.assertEqual(out, legacy)

    def test_foreign_declaration_keeps_summary_and_omits_signature(self) -> None:
        request = _request()
        out, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "messages[1].content[0].signature")
        self.assertEqual(
            losses[0].detail,
            'signature origin "generate_content" is not accepted by target "interactions"',
        )
        step = out["input"][1]
        self.assertEqual(step["type"], "thought")
        self.assertEqual(step["summary"][0]["text"], "Check")
        self.assertNotIn("signature", step)
        raw, json_losses = encode_request_json(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertNotIn("IX_SIG", raw)
        self.assertEqual(json_losses, losses)

    def test_rejected_signature_only_thought_disappears(self) -> None:
        request = _request([ThinkingBlock(thinking="", signature="IX_SIG")])
        legacy, legacy_losses = encode_request(request)
        self.assertEqual(legacy_losses, [])
        assert legacy is not None
        self.assertEqual(legacy["input"][1]["signature"], "IX_SIG")
        out, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin "generate_content" is not accepted by target "interactions"',
        )
        self.assertEqual(len(out["input"]), 1)

    def test_rejected_signature_only_thought_omits_native_annotation_loss(self) -> None:
        annotation = NativeAnnotation(
            source="anthropic",
            kind="cache_control",
            value='{"type":"ephemeral"}',
        )
        request = _request(
            [
                ThinkingBlock(
                    thinking="",
                    signature="IX_SIG",
                    native=(annotation,),
                )
            ]
        )
        out, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(out["input"]), 1)
        self.assertEqual(
            [(loss.path, loss.detail) for loss in losses],
            [
                (
                    "messages[1].content[0].signature",
                    'signature origin "generate_content" is not accepted by target "interactions"',
                )
            ],
        )

    def test_retained_thought_reports_native_annotation_loss_after_signature_loss(self) -> None:
        request = _request(
            [
                ThinkingBlock(
                    thinking="Check",
                    signature="IX_SIG",
                    native=(
                        NativeAnnotation(
                            source="anthropic",
                            kind="cache_control",
                            value='{"type":"ephemeral"}',
                        ),
                    ),
                )
            ]
        )
        _, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertEqual(
            [(loss.path, loss.detail) for loss in losses],
            [
                (
                    "messages[1].content[0].signature",
                    'signature origin "generate_content" is not accepted by target "interactions"',
                ),
                (
                    "messages[1].content[0].native[0]",
                    "Interactions has no native annotation representation",
                ),
            ],
        )

    def test_empty_bindings_and_stale_binding(self) -> None:
        out, losses = encode_request(_request(), signature_bindings=[])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "interactions"',
        )
        self.assertNotIn("signature", out["input"][1])

        request = _request()
        binding = bind_signature(
            SIGNATURE_ORIGIN_INTERACTIONS,
            request_signature_ref(1, 0),
            ThinkingBlock(thinking="Check", signature="IX_SIG"),
        )
        assert binding is not None
        replay, losses = encode_request(request, signature_bindings=[binding])
        self.assertEqual(losses, [])
        assert replay is not None
        self.assertEqual(replay["input"][1]["signature"], "IX_SIG")

        changed = _request([ThinkingBlock(thinking="Check", signature="IX_SIG!")])
        out, losses = encode_request(changed, signature_bindings=[binding])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].detail, "signature binding does not match this block")
        self.assertNotIn("signature", out["input"][1])

    def test_originally_empty_thought_stays_structural(self) -> None:
        request = _request([ThinkingBlock(thinking="")])
        with self.assertRaisesRegex(InteractionsError, "thought is empty"):
            encode_request(request, expected_signature_origin=SIGNATURE_ORIGIN_INTERACTIONS)

    def test_text_and_tool_signatures_keep_existing_losses(self) -> None:
        text_request = _request([TextBlock(text="Check", signature="SIG_TEXT")])
        _, losses = encode_request(
            text_request, expected_signature_origin=SIGNATURE_ORIGIN_INTERACTIONS
        )
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "messages[1].content[0]")
        self.assertEqual(losses[0].reason, "unmapped-field")
        self.assertIn("model_output steps have no signature field", losses[0].detail)

        tool_request = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"Q"}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"call_1",'
            '"name":"f","input":"{}","signature":"SIG_CALL"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1",'
            '"content":[{"type":"text","text":"ok"}]}]}]}'
        )
        _, tool_losses = encode_request(
            tool_request, expected_signature_origin=SIGNATURE_ORIGIN_INTERACTIONS
        )
        self.assertEqual(len(tool_losses), 1)
        self.assertEqual(tool_losses[0].path, "messages[1].content[0]")
        self.assertIn("function_call steps have no signature field", tool_losses[0].detail)

    def test_strict_schema_composes_and_keeps_refusal(self) -> None:
        request = _request()
        wire, losses = encode_request_strict_schema(
            request,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        self.assertIsNotNone(wire)
        assert wire is not None
        self.assertEqual(len(losses), 1)
        self.assertNotIn("signature", wire["input"][1])
        text, json_losses = encode_request_json_strict_schema(
            request,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        assert text is not None
        self.assertNotIn("IX_SIG", text)
        self.assertEqual(json_losses, losses)

        refused_request = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"q"}]}],'
            '"tools":[{"type":"function","name":"t","input_schema":{"type":"banana"}}]}'
        )
        legacy, legacy_losses = encode_request_json_strict_schema(refused_request)
        self.assertIsNone(legacy)
        self.assertTrue(legacy_losses)
        checked, checked_losses = encode_request_json_strict_schema(
            refused_request, signature_bindings=[]
        )
        self.assertIsNone(checked)
        self.assertEqual(checked_losses, legacy_losses)

    def test_broken_pairing_and_duplicate_bindings_are_structural(self) -> None:
        broken = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        ToolResultBlock(
                            tool_use_id="call_1",
                            content=[TextBlock(text="ok")],
                        )
                    ],
                )
            ],
        )
        with self.assertRaisesRegex(InteractionsError, "INV-3"):
            encode_request(broken, signature_bindings=[])

        request = _request()
        binding = bind_signature(
            SIGNATURE_ORIGIN_INTERACTIONS,
            request_signature_ref(1, 0),
            ThinkingBlock(thinking="Check", signature="IX_SIG"),
        )
        assert binding is not None
        with self.assertRaisesRegex(InteractionsError, "duplicate signature binding"):
            encode_request(request, signature_bindings=[binding, binding])

    def test_declared_origin_does_not_relabel_other_origins(self) -> None:
        request = _request()
        out, losses = encode_request(request, expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC)
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin "anthropic" is not accepted by target "interactions"',
        )


if __name__ == "__main__":
    unittest.main()
