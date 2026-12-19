"""Anthropic native thinking signature bindings and checked request gate."""

import json
import unittest

from oxa.anthropic.messages import (
    StreamDecoder,
    decode_response_json,
    decode_response_json_with_signature_bindings,
    decode_response_with_signature_bindings,
    encode_request,
    encode_request_json,
    encode_request_json_strict_schema,
    encode_request_strict_schema,
)
from oxa.ir import (
    SIGNATURE_ORIGIN_ANTHROPIC,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    Message,
    Params,
    Request,
    ResponseFormatJsonSchema,
    TextBlock,
    ThinkingBlock,
    bind_signature,
    load_request,
    request_signature_ref,
    response_signature_ref,
    signature_fingerprint,
)

RESPONSE_WIRE = (
    '{"id":"r","model":"m","content":['
    '{"type":"thinking","thinking":"Check","signature":"ANTH_SIG"},'
    '{"type":"text","text":"Warm"}],'
    '"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}'
)


def _request(thinking=None):
    content = (
        [thinking]
        if thinking is not None
        else [ThinkingBlock(thinking="Check", signature="ANTH_SIG")]
    )
    return Request(
        model="m",
        messages=[
            Message(role="user", content=[TextBlock(text="Weather?")]),
            Message(role="assistant", content=content),
            Message(role="user", content=[TextBlock(text="Go on")]),
        ],
        params=Params(max_tokens=100),
    )


class AnthropicSignatureDecodeTest(unittest.TestCase):
    def test_explicit_decode_binds_thinking_blocks(self) -> None:
        response, bindings, losses = decode_response_json_with_signature_bindings(RESPONSE_WIRE)
        self.assertEqual(losses, [])
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].origin, SIGNATURE_ORIGIN_ANTHROPIC)
        self.assertEqual(bindings[0].ref, response_signature_ref(0))
        self.assertEqual(bindings[0].block_type, "thinking")
        self.assertEqual(bindings[0].signature_fingerprint, signature_fingerprint("ANTH_SIG"))
        self.assertTrue(bindings[0].matches(response_signature_ref(0), response.content[0]))
        legacy, legacy_losses = decode_response_json(RESPONSE_WIRE)
        self.assertEqual(legacy, response)
        self.assertEqual(legacy_losses, losses)
        typed, typed_bindings, _ = decode_response_with_signature_bindings(
            json.loads(RESPONSE_WIRE)
        )
        self.assertEqual(typed, response)
        self.assertEqual(typed_bindings, bindings)
        self.assertNotIn("ANTH_SIG", repr(bindings))

        unsigned = (
            '{"id":"r","model":"m","content":[{"type":"thinking","thinking":"Check"}],'
            '"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}'
        )
        _, bindings, _ = decode_response_json_with_signature_bindings(unsigned)
        self.assertEqual(bindings, [])

    def test_non_string_wire_signature_is_a_structural_error(self) -> None:
        for signature in (5, True, {"a": 1}):
            wire = (
                '{"id":"r","model":"m","content":[{"type":"thinking","thinking":"Check",'
                f'"signature":{json.dumps(signature)}}},'
                '{"type":"text","text":"Warm"}],'
                '"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}'
            )
            with self.subTest(signature=signature):
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    decode_response_json(wire)
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    decode_response_json_with_signature_bindings(wire)
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    decode_response_with_signature_bindings(json.loads(wire))


class AnthropicSignatureStreamTest(unittest.TestCase):
    def test_non_string_stream_signature_is_a_structural_error(self) -> None:
        head = (
            '{"type":"message_start","message":{"id":"r","model":"m",'
            '"content":[],"usage":{"input_tokens":1,"output_tokens":0}}}'
        )
        for enabled in (True, False):
            with self.subTest(collector=enabled):
                decoder = StreamDecoder(signature_bindings=enabled)
                decoder.feed_json(head)
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    decoder.feed_json(
                        '{"type":"content_block_start","index":0,'
                        '"content_block":{"type":"thinking","thinking":"","signature":5}}'
                    )
                # The slot was never consumed: a valid start still binds.
                decoder.feed_json(
                    '{"type":"content_block_start","index":0,'
                    '"content_block":{"type":"thinking","thinking":""}}'
                )
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    decoder.feed_json(
                        '{"type":"content_block_delta","index":0,'
                        '"delta":{"type":"signature_delta","signature":{"a":1}}}'
                    )
                decoder.feed_json(
                    '{"type":"content_block_delta","index":0,'
                    '"delta":{"type":"signature_delta","signature":"ANTH_SIG"}}'
                )
                decoder.feed_json('{"type":"content_block_stop","index":0}')
                bindings = decoder.signature_bindings()
                if enabled:
                    self.assertEqual(len(bindings), 1)
                else:
                    self.assertEqual(bindings, [])
    def test_stream_collector_publishes_after_signature_delta_and_stop(self) -> None:
        frames = [
            '{"type":"message_start","message":{"id":"r","model":"m",'
            '"content":[],"usage":{"input_tokens":1,"output_tokens":0}}}',
            '{"type":"content_block_start","index":0,'
            '"content_block":{"type":"thinking","thinking":""}}',
            '{"type":"content_block_delta","index":0,'
            '"delta":{"type":"thinking_delta","thinking":"Check"}}',
            '{"type":"content_block_delta","index":0,'
            '"delta":{"type":"signature_delta","signature":"ANTH_SIG"}}',
            '{"type":"content_block_stop","index":0}',
            '{"type":"message_delta","delta":{"stop_reason":"end_turn"},'
            '"usage":{"input_tokens":1,"output_tokens":1}}',
            '{"type":"message_stop"}',
        ]
        for enabled in (True, False):
            decoder = StreamDecoder(signature_bindings=enabled)
            for raw in frames[:4]:
                decoder.feed_json(raw)
                if enabled:
                    self.assertEqual(decoder.signature_bindings(), [])
            decoder.feed_json(frames[4])
            bindings = decoder.signature_bindings()
            if enabled:
                self.assertEqual(len(bindings), 1)
                self.assertEqual(bindings[0].origin, SIGNATURE_ORIGIN_ANTHROPIC)
                self.assertEqual(bindings[0].ref, response_signature_ref(0))
                self.assertEqual(
                    bindings[0].signature_fingerprint,
                    signature_fingerprint("ANTH_SIG"),
                )
                bindings.clear()
                self.assertEqual(len(decoder.signature_bindings()), 1)
            else:
                self.assertEqual(bindings, [])
            for raw in frames[5:]:
                decoder.feed_json(raw)
            decoder.flush()
            self.assertEqual(decoder.losses(), [])

    def test_typed_feed_and_raw_feed_agree(self) -> None:
        frames = [
            '{"type":"message_start","message":{"id":"r","model":"m",'
            '"content":[],"usage":{"input_tokens":1,"output_tokens":0}}}',
            '{"type":"content_block_start","index":0,'
            '"content_block":{"type":"thinking","thinking":""}}',
            '{"type":"content_block_delta","index":0,'
            '"delta":{"type":"signature_delta","signature":"ANTH_SIG"}}',
            '{"type":"content_block_stop","index":0}',
            '{"type":"message_delta","delta":{"stop_reason":"end_turn"},'
            '"usage":{"input_tokens":1,"output_tokens":1}}',
            '{"type":"message_stop"}',
        ]
        results = []
        for raw_mode in (True, False):
            decoder = StreamDecoder(signature_bindings=True)
            events = []
            for raw in frames:
                events.extend(decoder.feed_json(raw) if raw_mode else decoder.feed(json.loads(raw)))
            decoder.flush()
            results.append((decoder.signature_bindings(), len(events)))
        self.assertEqual(results[0], results[1])
        self.assertEqual(len(results[0][0]), 1)


class AnthropicSignatureEncodeTest(unittest.TestCase):
    def test_declared_same_origin_replays_signature(self) -> None:
        request = _request()
        out, losses = encode_request(request, expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC)
        self.assertEqual(losses, [])
        assert out is not None
        self.assertEqual(out["messages"][1]["content"][0]["signature"], "ANTH_SIG")
        legacy, _ = encode_request(request)
        self.assertEqual(out, legacy)

    def test_foreign_declaration_keeps_text_and_omits_signature(self) -> None:
        request = _request()
        out, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "messages[1].content[0].signature")
        self.assertEqual(losses[0].field, "signature")
        self.assertEqual(losses[0].reason, "unmapped-field")
        self.assertEqual(
            losses[0].detail,
            'signature origin "generate_content" is not accepted by target "anthropic"',
        )
        block = out["messages"][1]["content"][0]
        self.assertEqual(block["type"], "thinking")
        self.assertEqual(block["thinking"], "Check")
        self.assertNotIn("signature", block)
        raw, json_losses = encode_request_json(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        self.assertNotIn("ANTH_SIG", raw)
        self.assertEqual(json_losses, losses)

    def test_empty_bindings_report_unverified(self) -> None:
        out, losses = encode_request(_request(), signature_bindings=[])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "anthropic"',
        )
        self.assertNotIn("signature", out["messages"][1]["content"][0])

    def test_exact_binding_replays_and_stale_does_not(self) -> None:
        request = _request()
        thinking = request.messages[1].content[0]
        binding = bind_signature(
            SIGNATURE_ORIGIN_ANTHROPIC,
            request_signature_ref(1, 0),
            thinking,
        )
        assert binding is not None
        out, losses = encode_request(request, signature_bindings=[binding])
        self.assertEqual(losses, [])
        assert out is not None
        self.assertEqual(out["messages"][1]["content"][0]["signature"], "ANTH_SIG")

        changed = _request(ThinkingBlock(thinking="Check", signature="ANTH_SIG!"))
        out, losses = encode_request(changed, signature_bindings=[binding])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].detail, "signature binding does not match this block")
        self.assertNotIn("signature", out["messages"][1]["content"][0])

    def test_unsigned_thinking_keeps_degraded_loss(self) -> None:
        unsigned = _request(ThinkingBlock(thinking="Check"))
        _, legacy_losses = encode_request(unsigned)
        self.assertEqual(len(legacy_losses), 1)
        self.assertEqual(legacy_losses[0].reason, "degraded")
        out, losses = encode_request(unsigned, expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].reason, "degraded")
        self.assertEqual(losses[0].detail, legacy_losses[0].detail)

    def test_text_and_tool_signatures_keep_legacy_losses(self) -> None:
        request = load_request(
            '{"specVersion":"0.3.0","model":"m","params":{"max_tokens":100},'
            '"messages":['
            '{"role":"user","content":[{"type":"text","text":"Weather?"}]},'
            '{"role":"assistant","content":['
            '{"type":"text","text":"Checking","signature":"SIG_TEXT"},'
            '{"type":"tool_use","id":"call_1","name":"weather","input":"{}","signature":"SIG_CALL"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1",'
            '"content":[{"type":"text","text":"18 C"}]}]}]}'
        )
        _, losses = encode_request(request, expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC)
        self.assertEqual(len(losses), 2)
        for index, item in enumerate(losses):
            self.assertEqual(item.path, f"messages[1].content[{index}].signature")
            self.assertEqual(item.reason, "unmapped-field")
            self.assertIn("no signature field on text or tool_use", item.detail)

    def test_strict_schema_composes_with_gate(self) -> None:
        request = _request()
        for options, allowed in (
            ({"expected_signature_origin": SIGNATURE_ORIGIN_ANTHROPIC}, True),
            ({"expected_signature_origin": SIGNATURE_ORIGIN_GENERATE_CONTENT}, False),
        ):
            with self.subTest(allowed=allowed):
                wire, losses = encode_request_strict_schema(
                    request,
                    **options,  # type: ignore[arg-type]
                )
                self.assertIsNotNone(wire)
                assert wire is not None
                block = wire["messages"][1]["content"][0]
                self.assertEqual("signature" in block, allowed)
                self.assertEqual(len(losses), 0 if allowed else 1)
                text, json_losses = encode_request_json_strict_schema(
                    request,
                    **options,  # type: ignore[arg-type]
                )
                assert text is not None
                self.assertEqual("ANTH_SIG" in text, allowed)
                self.assertEqual(json_losses, losses)

    def test_checked_json_preserves_schema_source(self) -> None:
        schema = '{ "type" : "object", "properties" : { "n" : {"type":"string"} } }'
        request = Request(
            model="m",
            messages=[
                Message(role="user", content=[TextBlock(text="q")]),
                Message(
                    role="assistant",
                    content=[ThinkingBlock(thinking="check", signature="ANTH_SIG")],
                ),
            ],
            params=Params(
                max_tokens=64,
                response_format=ResponseFormatJsonSchema(
                    schema={"type": "object", "properties": {"n": {"type": "string"}}},
                    schema_raw=schema,
                ),
            ),
        )
        raw, losses = encode_request_json(
            request, expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC
        )
        self.assertEqual(losses, [])
        self.assertIn(schema, raw)
        legacy, _ = encode_request_json(request)
        self.assertEqual(raw, legacy)

        edited = Request(
            model=request.model,
            messages=request.messages,
            params=Params(
                max_tokens=64,
                response_format=ResponseFormatJsonSchema(
                    schema={
                        "type": "object",
                        "properties": {"n": {"type": "string"}},
                        "title": "new",
                    },
                    schema_raw=schema,
                ),
            ),
        )
        with self.assertRaisesRegex(ValueError, "does not match"):
            encode_request_json(edited, expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC)

    def test_block_encoders_require_positions_with_a_gate(self) -> None:
        from oxa.anthropic.messages.encode import (
            encode_request_block,
            encode_request_blocks,
        )
        from oxa.ir import SignatureGate

        block = ThinkingBlock(thinking="Check", signature="ANTH_SIG")
        gate = SignatureGate(SIGNATURE_ORIGIN_ANTHROPIC, "anthropic", [], None)
        with self.assertRaisesRegex(ValueError, "original block position"):
            encode_request_block(block, "messages[0].content[0]", signature_gate=gate)
        with self.assertRaisesRegex(ValueError, "original message index"):
            encode_request_blocks([block], "messages[0].content", signature_gate=gate)


if __name__ == "__main__":
    unittest.main()
