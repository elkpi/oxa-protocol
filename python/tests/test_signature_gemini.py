"""Gemini signature bindings, stream collection and checked request gate."""

import json
import unittest

from oxa.google.gemini import (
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
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    SIGNATURE_ORIGIN_INTERACTIONS,
    ContentBlockStart,
    Message,
    Request,
    TextBlock,
    ThinkingBlock,
    ToolResultBlock,
    ToolUseBlock,
    bind_signature,
    call_fingerprint,
    load_request,
    request_signature_ref,
    response_signature_ref,
    signature_fingerprint,
)


def _tool(id_="call_1", name="weather", input_='{"city":"Paris"}', signature="SIG_CALL"):
    return ToolUseBlock(id=id_, name=name, input=input_, signature=signature)


def _request(content, result_id="call_1"):
    return Request(
        model="m",
        messages=[
            Message(role="user", content=[TextBlock(text="Weather?")]),
            Message(role="assistant", content=content),
            Message(
                role="user",
                content=[ToolResultBlock(tool_use_id=result_id, content=[TextBlock(text="18 C")])],
            ),
        ],
    )


def _signed_request():
    return _request(
        [
            TextBlock(text="Checking", signature="SIG_TEXT"),
            ThinkingBlock(thinking="Check", signature="SIG_THINK"),
            _tool(),
            TextBlock(text="", signature="SIG_EMPTY"),
        ]
    )


class GeminiSignatureDecodeTest(unittest.TestCase):
    def test_explicit_decode_binds_final_positions(self) -> None:
        raw = (
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
            '"parts":[{"text":"plan","thought":true,"thoughtSignature":"A"},{"text":"answer"},'
            '{"text":"","thoughtSignature":"B"},'
            '{"functionCall":{"name":"f","args":{}},"thoughtSignature":"C"}]},'
            '"finishReason":"STOP"}]}'
        )
        response, bindings, losses = decode_response_json_with_signature_bindings(raw)
        self.assertEqual(losses, [])
        self.assertEqual(len(bindings), 3)
        self.assertEqual(len(response.content), 3)
        for index, binding in enumerate(bindings):
            self.assertEqual(binding.origin, SIGNATURE_ORIGIN_GENERATE_CONTENT)
            self.assertEqual(binding.ref, response_signature_ref(index))
            self.assertTrue(binding.matches(response_signature_ref(index), response.content[index]))
        self.assertEqual(bindings[0].block_type, "thinking")
        self.assertEqual(bindings[0].signature_fingerprint, signature_fingerprint("A"))
        self.assertEqual(bindings[1].block_type, "text")
        self.assertEqual(bindings[1].signature_fingerprint, signature_fingerprint("B"))
        self.assertEqual(bindings[2].block_type, "tool_use")
        self.assertEqual(bindings[2].signature_fingerprint, signature_fingerprint("C"))

        legacy, legacy_losses = decode_response_json(raw)
        self.assertEqual(legacy, response)
        self.assertEqual(len(legacy_losses), len(losses))
        typed, typed_bindings, _ = decode_response_with_signature_bindings(json.loads(raw))
        self.assertEqual(typed_bindings, bindings)
        self.assertEqual(typed, response)
        self.assertNotIn("SIG", repr(bindings))

        with self.assertRaises(ValueError):
            decode_response_json_with_signature_bindings('{"responseId":"r","responseId":"s"}')


class GeminiSignatureStreamTest(unittest.TestCase):
    def test_stream_collector_publishes_at_stop(self) -> None:
        for enabled in (True, False):
            decoder = StreamDecoder(signature_bindings=enabled)
            decoder.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
                '"parts":[{"text":"start"},{"text":"","thoughtSignature":"S"},'
                '{"functionCall":{"id":"c","name":"f","args":{"x":1}},"thoughtSignature":"T"}]}}]}'
            )
            if enabled:
                self.assertEqual(len(decoder.signature_bindings()), 1)
            decoder.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}'
            )
            bindings = decoder.signature_bindings()
            if not enabled:
                self.assertEqual(bindings, [])
                continue
            self.assertEqual(len(bindings), 2)
            self.assertEqual(bindings[0].ref, response_signature_ref(0))
            self.assertEqual(bindings[0].signature_fingerprint, signature_fingerprint("S"))
            self.assertEqual(bindings[1].ref, response_signature_ref(1))
            self.assertEqual(bindings[1].call_id, "c")
            self.assertEqual(bindings[1].call_fingerprint, call_fingerprint("f", '{"x":1}'))
            self.assertEqual(bindings[1].signature_fingerprint, signature_fingerprint("T"))
            bindings.clear()
            self.assertEqual(len(decoder.signature_bindings()), 2)

    def test_failed_batch_commits_nothing(self) -> None:
        decoder = StreamDecoder(signature_bindings=True)
        decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
            '"parts":[{"text":"x"}]}}]}'
        )
        with self.assertRaisesRegex(ValueError, "duplicate"):
            decoder.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
                '"parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"},'
                '{"functionCall":{"id":"c","name":"f","args":{}}}]}}]}'
            )
        self.assertEqual(decoder.signature_bindings(), [])
        events = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}'
        )
        decoder.flush()
        self.assertFalse(
            any(
                isinstance(event, ContentBlockStart)
                and isinstance(event.block, ToolUseBlock)
                and event.block.signature
                for event in events
            )
        )
        self.assertEqual(decoder.signature_bindings(), [])
        self.assertEqual(decoder.losses(), [])

    def test_failed_batch_can_be_retried(self) -> None:
        decoder = StreamDecoder(signature_bindings=True)
        decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
            '"parts":[{"text":"x"}]}}]}'
        )
        with self.assertRaisesRegex(ValueError, "duplicate"):
            decoder.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
                '"parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"},'
                '{"functionCall":{"id":"c","name":"f","args":{}}}]}}]}'
            )
        decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",'
            '"parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"}]}}]}'
        )
        events = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}'
        )
        decoder.flush()
        calls = [
            event.block
            for event in events
            if isinstance(event, ContentBlockStart) and isinstance(event.block, ToolUseBlock)
        ]
        self.assertEqual(len(calls), 1)
        assert isinstance(calls[0], ToolUseBlock)
        self.assertEqual(calls[0].signature, "T")
        self.assertEqual(len(decoder.signature_bindings()), 1)
        self.assertEqual(decoder.losses(), [])


class GeminiSignatureEncodeTest(unittest.TestCase):
    def test_legacy_executes_without_options(self) -> None:
        request = _signed_request()
        out, losses = encode_request(request)
        self.assertEqual(losses, [])
        self.assertIsNotNone(out)
        assert out is not None
        parts = out["contents"][1]["parts"]
        self.assertEqual(len(parts), 4)
        self.assertEqual(parts[3]["thoughtSignature"], "SIG_EMPTY")

    def test_declared_same_origin_replays_every_signature(self) -> None:
        request = _signed_request()
        checked, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
        )
        legacy, _ = encode_request(request)
        self.assertEqual(losses, [])
        self.assertEqual(checked, legacy)

    def test_foreign_declaration_omits_and_reports_each_block(self) -> None:
        request = _signed_request()
        out, losses = encode_request(
            request, expected_signature_origin=SIGNATURE_ORIGIN_INTERACTIONS
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 4)
        for index, loss in enumerate(losses):
            self.assertEqual(loss.path, f"messages[1].content[{index}].signature")
            self.assertEqual(loss.field, "signature")
            self.assertEqual(loss.reason, "unmapped-field")
            self.assertEqual(
                loss.detail,
                'signature origin "interactions" is not accepted by target "gemini"',
            )
        parts = out["contents"][1]["parts"]
        self.assertEqual(len(parts), 3)
        self.assertEqual(parts[0]["text"], "Checking")
        self.assertEqual(parts[1]["text"], "Check")
        self.assertTrue(parts[1]["thought"])
        self.assertNotIn("thoughtSignature", parts[0])
        self.assertNotIn("thoughtSignature", parts[1])
        self.assertNotIn("thoughtSignature", parts[2])
        raw, json_losses = encode_request_json(
            request, expected_signature_origin=SIGNATURE_ORIGIN_INTERACTIONS
        )
        self.assertNotIn("SIG_", raw)
        self.assertNotIn("thoughtSignature", raw)
        self.assertEqual(json_losses, losses)

    def test_unverified_and_invalid_origin_report_fixed_details(self) -> None:
        request = _request([_tool()])
        out, losses = encode_request(request, signature_bindings=[])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "gemini"',
        )
        self.assertNotIn("thoughtSignature", out["contents"][1]["parts"][0])

        out, losses = encode_request(
            request,
            expected_signature_origin="google",  # type: ignore[arg-type]
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin "unknown" is not accepted by target "gemini"',
        )
        self.assertNotIn("thoughtSignature", out["contents"][1]["parts"][0])

    def test_exact_binding_replays_others_get_nothing(self) -> None:
        request = _signed_request()
        tool = request.messages[1].content[2]
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 2),
            tool,
        )
        assert binding is not None
        out, losses = encode_request(request, signature_bindings=[binding])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 3)
        for loss in losses:
            self.assertEqual(
                loss.detail,
                'signature origin is not verified for target "gemini"',
            )
        parts = out["contents"][1]["parts"]
        self.assertEqual(parts[2]["thoughtSignature"], "SIG_CALL")
        self.assertNotIn("thoughtSignature", parts[0])

        shifted = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"Weather?"}]},'
            '{"role":"assistant","content":['
            '{"type":"text","text":"Checking"},'
            '{"type":"tool_use","id":"call_1","name":"weather","input":"{\\"city\\":\\"Paris\\"}","signature":"SIG_CALL"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":['
            '{"type":"text","text":"18 C"}]}]}]}'
        )
        saved = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            tool,
        )
        assert saved is not None
        out, losses = encode_request(shifted, signature_bindings=[saved])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "gemini"',
        )
        self.assertNotIn("thoughtSignature", out["contents"][1]["parts"][1])

    def test_changed_calls_invalidate_bindings(self) -> None:
        base = _tool()
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            base,
        )
        assert binding is not None
        for name, tool in (
            ("changed input", _tool(input_="{}")),
            ("changed signature", _tool(signature="SIG!")),
            ("changed id", _tool(id_="other")),
            ("changed name", _tool(name="climate")),
        ):
            with self.subTest(name=name):
                request = _request([tool], result_id=tool.id)
                out, losses = encode_request(
                    request,
                    signature_bindings=[binding],
                    expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
                )
                self.assertIsNotNone(out)
                assert out is not None
                self.assertEqual(len(losses), 1, name)
                self.assertEqual(
                    losses[0].detail,
                    "signature binding does not match this block",
                )
                self.assertNotIn("thoughtSignature", out["contents"][1]["parts"][0], name)

    def test_moved_binding_grants_nothing(self) -> None:
        request = _request([_tool()])
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 1),
            _tool(),
        )
        assert binding is not None
        out, losses = encode_request(request, signature_bindings=[binding])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(
            losses[0].detail,
            'signature origin is not verified for target "gemini"',
        )
        self.assertNotIn("thoughtSignature", out["contents"][1]["parts"][0])

    def test_unsigned_first_call_keeps_degraded_loss(self) -> None:
        request = _request([_tool(signature=None)])
        out, losses = encode_request(
            request,
            expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT,
        )
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "messages[1].content[0]")
        self.assertEqual(losses[0].reason, "degraded")
        self.assertIn("carries no thought signature", losses[0].detail)
        self.assertNotIn("thoughtSignature", out["contents"][1]["parts"][0])

    def test_empty_string_first_call_signature_reports_the_degraded_loss(self) -> None:
        # An empty signature is not a signature (spec/schema: minLength 1);
        # the first tool call reports the same degraded loss as a missing one,
        # on the default path and under a gate. The default path keeps writing
        # the verbatim empty string; a gate omission drops the field entirely.
        for options, expect_written in (
            ({}, True),
            ({"expected_signature_origin": SIGNATURE_ORIGIN_GENERATE_CONTENT}, False),
        ):
            with self.subTest(options=options):
                request = _request([_tool(signature="")])
                out, losses = encode_request(request, **options)
                self.assertIsNotNone(out)
                assert out is not None
                self.assertEqual(len(losses), 1)
                self.assertEqual(losses[0].path, "messages[1].content[0]")
                self.assertEqual(losses[0].reason, "degraded")
                self.assertIn("carries no thought signature", losses[0].detail)
                part = out["contents"][1]["parts"][0]
                if expect_written:
                    self.assertEqual(part["thoughtSignature"], "")
                else:
                    self.assertNotIn("thoughtSignature", part)
        # A later call with an empty signature keeps the loss-free mapping.
        request = _request([_tool(), _tool(id_="call_2", signature="")])
        _out, losses = encode_request(request)
        self.assertEqual(losses, [])

    def test_duplicate_call_ids_and_synthetic_ids_are_structural(self) -> None:
        request = _request([_tool(), _tool()])
        with self.assertRaisesRegex(ValueError, "duplicate"):
            encode_request(request, signature_bindings=[])
        synthetic = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"Q"}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"weather","input":"{}"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"A"}]}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"clock","input":"{}"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"B"}]}]}]}'
        )
        with self.assertRaisesRegex(ValueError, "duplicate tool-use id"):
            encode_request(synthetic)

    def test_gate_uses_original_positions_after_merge(self) -> None:
        request = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"Q"}]},'
            '{"role":"assistant","content":[{"type":"text","text":"A","signature":"TEXT"}]},'
            '{"role":"assistant","content":[{"type":"thinking","thinking":"B","signature":"THINK"}]}]}'
        )
        thinking = request.messages[2].content[0]
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(2, 0),
            thinking,
        )
        assert binding is not None
        out, losses = encode_request(request, signature_bindings=[binding])
        self.assertIsNotNone(out)
        assert out is not None
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "messages[1].content[0].signature")
        contents = out["contents"]
        self.assertEqual(len(contents), 2)
        parts = contents[1]["parts"]
        self.assertEqual(len(parts), 2)
        self.assertNotIn("thoughtSignature", parts[0])
        self.assertEqual(parts[1]["thoughtSignature"], "THINK")

    def test_strict_schema_composes_with_gate(self) -> None:
        request = load_request(
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"Weather?"}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"weather",'
            '"input":"{\\"city\\":\\"Paris\\"}","signature":"SIG_CALL"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":['
            '{"type":"text","text":"18 C"}]}]}]}'
        )
        for signature_kwargs, allowed in (
            ({"expected_signature_origin": SIGNATURE_ORIGIN_GENERATE_CONTENT}, True),
            ({"signature_bindings": []}, False),
        ):
            with self.subTest(allowed=allowed):
                wire, losses = encode_request_strict_schema(request, **signature_kwargs)
                self.assertIsNotNone(wire)
                assert wire is not None
                rendered = json.dumps(wire)
                self.assertEqual("SIG_CALL" in rendered, allowed)
                self.assertEqual("thoughtSignature" in rendered, allowed)
                self.assertEqual(len(losses), 0 if allowed else 1)
                text, json_losses = encode_request_json_strict_schema(request, **signature_kwargs)
                assert text is not None
                self.assertEqual("SIG_CALL" in text, allowed)
                self.assertEqual(json_losses, losses)

    def test_duplicate_binding_positions_are_structural(self) -> None:
        request = _request([_tool()])
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            _tool(),
        )
        assert binding is not None
        with self.assertRaisesRegex(ValueError, "duplicate signature binding"):
            encode_request(request, signature_bindings=[binding, binding])

    def test_non_string_signature_under_a_gate_raises_the_face_error(self) -> None:
        from oxa.google.gemini.encode import GeminiEncodeError

        request = _request([_tool(signature=5)])
        with self.assertRaisesRegex(GeminiEncodeError, "signature must be a string"):
            encode_request(
                request, expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT
            )


if __name__ == "__main__":
    unittest.main()
