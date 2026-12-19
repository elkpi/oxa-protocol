"""Chat Completions compat signature bindings and checked request gate."""

import json
import unittest

from oxa.ir import (
    SIGNATURE_ORIGIN_ANTHROPIC,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    ContentBlockStart,
    Message,
    Request,
    TextBlock,
    ToolResultBlock,
    ToolUseBlock,
    bind_signature,
    call_fingerprint,
    load_request,
    request_signature_ref,
    response_signature_ref,
    signature_fingerprint,
)
from oxa.openai.chatcompletions import (
    StreamDecoder,
    decode_response_json,
    decode_response_json_with_signature_bindings,
    decode_response_with_signature_bindings,
    encode_request,
    encode_request_json_strict_schema,
    encode_request_strict_schema,
)

RESPONSE_WIRE = (
    '{"id":"c","model":"m","choices":[{"index":0,"message":{"role":"assistant",'
    '"content":"ok","tool_calls":[{"id":"call_1","type":"function",'
    '"function":{"name":"weather","arguments":"{\\"city\\":\\"Paris\\"}"},'
    '"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]},'
    '"finish_reason":"tool_calls"}]}'
)


def _tool(signature="SIG_CALL"):
    return ToolUseBlock(id="call_1", name="weather", input='{"city":"Paris"}', signature=signature)


def _request(content=None):
    return Request(
        model="m",
        messages=[
            Message(role="user", content=[TextBlock(text="Weather?")]),
            Message(role="assistant", content=content or [_tool()]),
            Message(
                role="user",
                content=[ToolResultBlock(tool_use_id="call_1", content=[TextBlock(text="18 C")])],
            ),
        ],
    )


class ChatSignatureDecodeTest(unittest.TestCase):
    def test_explicit_decode_requires_valid_declared_origin(self) -> None:
        for kwargs, count in (
            ({}, 0),
            ({"expected_signature_origin": "google"}, 0),
            ({"expected_signature_origin": SIGNATURE_ORIGIN_GENERATE_CONTENT}, 1),
        ):
            with self.subTest(kwargs=kwargs):
                response, bindings, losses = decode_response_json_with_signature_bindings(
                    RESPONSE_WIRE,
                    **kwargs,  # type: ignore[arg-type]
                )
                self.assertEqual(losses, [])
                self.assertEqual(len(bindings), count)
                block = response.content[1]
                assert isinstance(block, ToolUseBlock)
                self.assertEqual(block.signature, "SIG_TOOL")
                if count:
                    self.assertEqual(bindings[0].origin, SIGNATURE_ORIGIN_GENERATE_CONTENT)
                    self.assertTrue(bindings[0].matches(response_signature_ref(1), block))
                typed, typed_bindings, _ = decode_response_with_signature_bindings(
                    json.loads(RESPONSE_WIRE),
                    **kwargs,  # type: ignore[arg-type]
                )
                self.assertEqual(typed, response)
                self.assertEqual(typed_bindings, bindings)
                legacy, legacy_losses = decode_response_json(RESPONSE_WIRE)
                self.assertEqual(legacy, response)
                self.assertEqual(legacy_losses, losses)

        foreign, bindings, _ = decode_response_with_signature_bindings(
            json.loads(RESPONSE_WIRE), expected_signature_origin="interactions"
        )
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].origin, "interactions")
        self.assertEqual(len(foreign.content), 2)

    def test_explicit_decode_keeps_binding_metadata(self) -> None:
        _, bindings, _ = decode_response_json_with_signature_bindings(
            RESPONSE_WIRE,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        binding = bindings[0]
        self.assertEqual(binding.ref, response_signature_ref(1))
        self.assertEqual(binding.block_type, "tool_use")
        self.assertEqual(binding.call_id, "call_1")
        self.assertEqual(
            binding.call_fingerprint,
            call_fingerprint("weather", '{"city":"Paris"}'),
        )
        self.assertEqual(binding.signature_fingerprint, signature_fingerprint("SIG_TOOL"))
        self.assertNotIn("SIG_TOOL", repr(binding))


class ChatSignatureStreamTest(unittest.TestCase):
    def test_stream_publishes_bindings_at_flush(self) -> None:
        decoder = StreamDecoder(
            signature_bindings=True,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        chunks = [
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"role":"assistant","content":"ok"}}]}',
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",'
            '"function":{"name":"weather","arguments":"{"}}]}}]}',
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":"tool_calls",'
            '"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"},'
            '"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]}}]}',
        ]
        events = []
        for chunk in chunks:
            events.extend(decoder.feed_json(chunk))
            self.assertEqual(decoder.signature_bindings(), [])
        events.extend(decoder.flush())
        bindings = decoder.signature_bindings()
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].ref, response_signature_ref(1))
        self.assertEqual(bindings[0].call_fingerprint, call_fingerprint("weather", "{}"))
        self.assertEqual(bindings[0].signature_fingerprint, signature_fingerprint("SIG_TOOL"))
        text_start = next(
            event
            for event in events
            if isinstance(event, ContentBlockStart) and isinstance(event.block, TextBlock)
        )
        tool_start = next(
            event
            for event in events
            if isinstance(event, ContentBlockStart) and isinstance(event.block, ToolUseBlock)
        )
        self.assertEqual(text_start.index, 0)
        self.assertEqual(tool_start.index, 1)
        assert isinstance(tool_start.block, ToolUseBlock)
        self.assertEqual(tool_start.block.signature, "SIG_TOOL")
        bindings.clear()
        self.assertEqual(len(decoder.signature_bindings()), 1)

    def test_stream_without_declaration_collects_nothing(self) -> None:
        chunks = [
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",'
            '"function":{"name":"weather","arguments":"{}"}}]}}]}',
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":"tool_calls",'
            '"delta":{"tool_calls":[{"index":0,"extra_content":{"google":'
            '{"thought_signature":"SIG_TOOL"}}}]}}]}',
        ]
        for signature_bindings in (True, False):
            for expected in (None, "google"):
                with self.subTest(signature_bindings=signature_bindings, expected=expected):
                    decoder = StreamDecoder(
                        signature_bindings=signature_bindings,
                        expected_signature_origin=expected,  # type: ignore[arg-type]
                    )
                    for chunk in chunks:
                        decoder.feed_json(chunk)
                    events = decoder.flush()
                    self.assertEqual(decoder.signature_bindings(), [])
                    tool_start = next(
                        event
                        for event in events
                        if isinstance(event, ContentBlockStart)
                        and isinstance(event.block, ToolUseBlock)
                    )
                    assert isinstance(tool_start.block, ToolUseBlock)
                    self.assertEqual(tool_start.block.signature, "SIG_TOOL")

    def test_failed_batch_commits_nothing(self) -> None:
        decoder = StreamDecoder(
            signature_bindings=True,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",'
            '"function":{"name":"weather","arguments":"{}"}}]}}]}'
        )
        with self.assertRaisesRegex(ValueError, "conflicting IDs"):
            decoder.feed_json(
                '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
                '"delta":{"tool_calls":[{"index":0,"extra_content":{"google":'
                '{"thought_signature":"SIG_TOOL"}}},{"index":0,"id":"other"}]}}]}'
            )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}'
        )
        events = decoder.flush()
        tool_start = next(
            event
            for event in events
            if isinstance(event, ContentBlockStart) and isinstance(event.block, ToolUseBlock)
        )
        assert isinstance(tool_start.block, ToolUseBlock)
        self.assertIsNone(tool_start.block.signature)
        self.assertEqual(decoder.signature_bindings(), [])
        self.assertEqual(decoder.losses(), [])

    def test_failed_batch_can_be_retried(self) -> None:
        decoder = StreamDecoder(
            signature_bindings=True,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",'
            '"function":{"name":"weather","arguments":"{}"}}]}}]}'
        )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}'
        )
        with self.assertRaisesRegex(ValueError, "duplicate finish_reason"):
            decoder.feed_json(
                '{"id":"r","model":"m","choices":[{"index":0,'
                '"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,'
                '"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]}}]}'
            )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"extra_content":{"google":'
            '{"thought_signature":"SIG_TOOL"}}}]}}]}'
        )
        events = decoder.flush()
        signed = [
            event
            for event in events
            if isinstance(event, ContentBlockStart)
            and isinstance(event.block, ToolUseBlock)
            and event.block.signature == "SIG_TOOL"
        ]
        self.assertEqual(len(signed), 1)
        self.assertEqual(len(decoder.signature_bindings()), 1)
        self.assertEqual(decoder.losses(), [])

    def test_failed_batch_leaves_no_ghost_loss(self) -> None:
        for read_before in (True, False):
            with self.subTest(read_before=read_before):
                decoder = StreamDecoder(
                    signature_bindings=True,
                    expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
                )
                decoder.feed_json(
                    '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
                    '"delta":{"tool_calls":[{"index":0,"id":"c","type":"function",'
                    '"function":{"name":"f","arguments":"{}"}}]}}]}'
                )
                if read_before:
                    self.assertEqual(decoder.losses(), [])
                with self.assertRaisesRegex(ValueError, "consecutive"):
                    decoder.feed_json(
                        '{"id":"r","model":"m","choices":[{"index":0,'
                        '"finish_reason":null,"delta":{"tool_calls":['
                        '{"index":1,"type":"mystery"},{"index":5,"id":"x"}]}}]}'
                    )
                self.assertEqual(decoder.losses(), [])
                self.assertEqual(decoder.losses_since(), [])
                decoder.feed_json(
                    '{"id":"r","model":"m","choices":[{"index":0,"delta":{},'
                    '"finish_reason":"tool_calls"}]}'
                )
                events = decoder.flush()
                self.assertTrue(
                    any(
                        isinstance(event, ContentBlockStart)
                        and isinstance(event.block, ToolUseBlock)
                        for event in events
                    )
                )
                self.assertEqual(decoder.losses(), [])

    def test_staged_extension_rolls_back_when_binding_chunk_fails(self) -> None:
        decoder = StreamDecoder(
            signature_bindings=True,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"id":"c","extra_content":{"google":'
            '{"thought_signature":"T"}}}]}}]}'
        )
        with self.assertRaisesRegex(ValueError, "consecutive"):
            decoder.feed_json(
                '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
                '"delta":{"tool_calls":[{"index":0,"type":"function",'
                '"function":{"name":"f","arguments":"{}"}},{"index":5,"id":"x"}]}}]}'
            )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,'
            '"delta":{"tool_calls":[{"index":0,"type":"function",'
            '"function":{"name":"f","arguments":"{}"}}]}}]}'
        )
        decoder.feed_json(
            '{"id":"r","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}'
        )
        events = decoder.flush()
        signed = [
            event
            for event in events
            if isinstance(event, ContentBlockStart)
            and isinstance(event.block, ToolUseBlock)
            and event.block.signature == "T"
        ]
        self.assertEqual(len(signed), 1)
        self.assertEqual(len(decoder.signature_bindings()), 1)


class ChatSignatureEncodeTest(unittest.TestCase):
    def test_checked_compat_replays_or_rejects_by_origin(self) -> None:
        request = _request()
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            _tool(),
        )
        assert binding is not None

        standard, losses = encode_request(
            request,
            gemini_compat_output=False,
            signature_bindings=[binding],
        )
        self.assertIsNotNone(standard)
        assert standard is not None
        self.assertEqual(len(losses), 1)
        self.assertIn("gemini_compat_output", losses[0].detail)
        self.assertNotIn("extra_content", standard["messages"][1]["tool_calls"][0])

        legacy, legacy_losses = encode_request(request, gemini_compat_output=True)
        self.assertEqual(legacy_losses, [])
        assert legacy is not None
        declared, losses = encode_request(
            request,
            gemini_compat_output=True,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        self.assertEqual(losses, [])
        self.assertEqual(declared, legacy)

        exact, losses = encode_request(
            request,
            gemini_compat_output=True,
            signature_bindings=[binding],
        )
        self.assertEqual(losses, [])
        self.assertEqual(exact, legacy)

        foreign, losses = encode_request(
            request,
            gemini_compat_output=True,
            expected_signature_origin=SIGNATURE_ORIGIN_ANTHROPIC,
        )
        self.assertIsNotNone(foreign)
        assert foreign is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin "anthropic" is not accepted by target "chatcompletions"',
        )
        self.assertNotIn("extra_content", foreign["messages"][1]["tool_calls"][0])

        empty, losses = encode_request(request, gemini_compat_output=True, signature_bindings=[])
        self.assertIsNotNone(empty)
        assert empty is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "chatcompletions"',
        )
        self.assertNotIn("extra_content", empty["messages"][1]["tool_calls"][0])

    def test_stale_and_moved_bindings_never_fall_back(self) -> None:
        request = _request()
        stale = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            _tool(),
        )
        assert stale is not None
        stale = stale.at(request_signature_ref(1, 0))
        stale = type(stale)(
            origin=stale.origin,
            ref=stale.ref,
            block_type=stale.block_type,
            call_id=stale.call_id,
            call_fingerprint=call_fingerprint("weather", "{}"),
            signature_fingerprint=stale.signature_fingerprint,
        )
        out, losses = encode_request(
            request,
            gemini_compat_output=True,
            signature_bindings=[stale],
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].detail, "signature binding does not match this block")
        self.assertNotIn("extra_content", out["messages"][1]["tool_calls"][0])

        moved = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 1),
            _tool(),
        )
        assert moved is not None
        out, losses = encode_request(request, gemini_compat_output=True, signature_bindings=[moved])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "chatcompletions"',
        )
        self.assertNotIn("extra_content", out["messages"][1]["tool_calls"][0])

    def test_text_signatures_keep_legacy_loss_under_gate(self) -> None:
        request = _request([TextBlock(text="Checking", signature="SIG_TEXT"), _tool()])
        out, losses = encode_request(
            request,
            gemini_compat_output=True,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "messages[1].content[0].signature")
        self.assertEqual(losses[0].reason, "unmapped-field")
        self.assertIn("no signature field", losses[0].detail)
        self.assertNotIn("SIG_TEXT", repr(losses))
        self.assertEqual(
            out["messages"][1]["tool_calls"][0]["extra_content"]["google"]["thought_signature"],
            "SIG_CALL",
        )

    def test_duplicate_binding_positions_are_structural(self) -> None:
        request = _request()
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            _tool(),
        )
        assert binding is not None
        with self.assertRaisesRegex(ValueError, "duplicate signature binding"):
            encode_request(
                request,
                gemini_compat_output=True,
                signature_bindings=[binding, binding],
            )

    def test_strict_schema_composes_with_gate(self) -> None:
        request = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"q"}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"call_1",'
            '"name":"weather","input":"{}","signature":"SIG_CALL"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1",'
            '"content":[{"type":"text","text":"ok"}]}]}],'
            '"params":{"response_format":{"type":"json_schema","name":"n",'
            '"schema":{"type":"object","properties":{"x":{"type":"string"}}}}}}'
        )
        for options, allowed in (
            ({"expected_signature_origin": SIGNATURE_ORIGIN_GENERATE_CONTENT}, True),
            ({"signature_bindings": []}, False),
        ):
            with self.subTest(allowed=allowed):
                wire, losses = encode_request_strict_schema(
                    request,
                    gemini_compat_output=True,
                    **options,  # type: ignore[arg-type]
                )
                self.assertIsNotNone(wire)
                assert wire is not None
                tool_calls = wire["messages"][1]["tool_calls"]
                self.assertEqual("extra_content" in tool_calls[0], allowed)
                self.assertEqual(len(losses), 0 if allowed else 1)
                text, json_losses = encode_request_json_strict_schema(
                    request,
                    gemini_compat_output=True,
                    **options,  # type: ignore[arg-type]
                )
                assert text is not None
                self.assertEqual("SIG_CALL" in text, allowed)
                self.assertEqual(json_losses, losses)

        rejected = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"q"}]}],'
            '"tools":[{"type":"function","name":"t","input_schema":{"type":"banana"}}]}'
        )
        refused, refusal_losses = encode_request(
            rejected,
            strict_schema=True,
            gemini_compat_output=True,
            signature_bindings=[],
        )
        self.assertIsNone(refused)
        self.assertTrue(refusal_losses)
        self.assertEqual(refusal_losses[0].reason, "unsupported-semantic")

    def test_invalid_declared_origin_reports_unknown(self) -> None:
        out, losses = encode_request(
            _request(),
            gemini_compat_output=True,
            expected_signature_origin="google",  # type: ignore[arg-type]
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin "unknown" is not accepted by target "chatcompletions"',
        )
        self.assertNotIn("extra_content", out["messages"][1]["tool_calls"][0])


if __name__ == "__main__":
    unittest.main()
