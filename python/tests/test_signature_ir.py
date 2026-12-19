"""Signature origin bindings and checked request gate (spec/01 §3.10, spec/02 §4.3)."""

import unittest

from oxa.ir import (
    LOSS_UNMAPPED_FIELD,
    SIGNATURE_ORIGIN_ANTHROPIC,
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    SIGNATURE_ORIGIN_INTERACTIONS,
    ApplyPatchDeleteFileOperation,
    ApplyPatchToolUseBlock,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolUseBlock,
    Message,
    Request,
    Response,
    SignatureBinding,
    SignatureCollector,
    SignatureDelta,
    SignatureGate,
    SignatureOptions,
    TextBlock,
    ThinkingBlock,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
    bind_signature,
    call_fingerprint,
    dump_response,
    is_signature_origin,
    request_signature_ref,
    response_signature_bindings,
    response_signature_ref,
    signature_fingerprint,
    validate_tool_pairs,
)


def tool_use(id_, name, input_, signature):
    return ToolUseBlock(id=id_, name=name, input=input_, signature=signature)


def tool_result(id_):
    return ToolResultBlock(
        tool_use_id=id_,
        content=[TextBlock(text="18 C")],
    )


def request_with(content):
    messages = []
    for index, blocks in enumerate(content):
        messages.append(Message(role="assistant" if index % 2 == 1 else "user", content=blocks))
    return Request(model="m", messages=messages)


class SignatureIrTest(unittest.TestCase):
    def test_origin_closed_set(self) -> None:
        for origin in (
            SIGNATURE_ORIGIN_ANTHROPIC,
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            SIGNATURE_ORIGIN_INTERACTIONS,
        ):
            self.assertTrue(is_signature_origin(origin))
        for origin in ("", "google", "Anthropic", "gemini", None, 1):
            self.assertFalse(is_signature_origin(origin))

    def test_fingerprints(self) -> None:
        self.assertEqual(signature_fingerprint("SIG"), "97e4d819fa492642")
        self.assertEqual(call_fingerprint("weather", '{"city":"Paris"}'), "7719e565d15636ef")
        self.assertEqual(signature_fingerprint(""), "cbf29ce484222325")

    def test_ref_positions_and_paths(self) -> None:
        response = response_signature_ref(2)
        self.assertEqual(response.message_index, -1)
        self.assertEqual(response.block_index, 2)
        self.assertEqual(response.block_path(), "content[2]")
        request = request_signature_ref(1, 0)
        self.assertEqual(request.block_path(), "messages[1].content[0]")

    def test_bind_and_move(self) -> None:
        block = tool_use("call_1", "weather", '{"city":"Paris"}', "SIG")
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, response_signature_ref(0), block
        )
        self.assertIsNotNone(binding)
        assert binding is not None
        self.assertEqual(binding.origin, SIGNATURE_ORIGIN_GENERATE_CONTENT)
        self.assertEqual(binding.block_type, "tool_use")
        self.assertEqual(binding.call_id, "call_1")
        self.assertEqual(
            binding.call_fingerprint,
            call_fingerprint("weather", '{"city":"Paris"}'),
        )
        self.assertEqual(binding.signature_fingerprint, signature_fingerprint("SIG"))

        moved = binding.at(request_signature_ref(1, 0))
        self.assertEqual(moved.ref, request_signature_ref(1, 0))
        self.assertEqual(moved.call_fingerprint, binding.call_fingerprint)
        self.assertEqual(moved.signature_fingerprint, binding.signature_fingerprint)
        self.assertTrue(moved.matches(request_signature_ref(1, 0), block))
        self.assertFalse(binding.matches(request_signature_ref(1, 0), block))
        self.assertTrue(binding.matches(response_signature_ref(0), block))

    def test_matches_rejects_any_change(self) -> None:
        block = tool_use("call_1", "weather", '{"city":"Paris"}', "SIG")
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, response_signature_ref(0), block
        )
        self.assertIsNotNone(binding)
        assert binding is not None
        position = request_signature_ref(1, 0)
        self.assertFalse(
            binding.matches(
                request_signature_ref(1, 1),
                tool_use("call_1", "weather", '{"city":"Paris"}', "SIG"),
            )
        )
        self.assertFalse(
            binding.matches(position, tool_use("call_1", "weather", '{"city":"Paris"}', "SIG!"))
        )
        self.assertFalse(
            binding.matches(position, tool_use("other", "weather", '{"city":"Paris"}', "SIG"))
        )
        self.assertFalse(
            binding.matches(position, tool_use("call_1", "climate", '{"city":"Paris"}', "SIG"))
        )
        self.assertFalse(binding.matches(position, tool_use("call_1", "weather", "{}", "SIG")))
        self.assertFalse(
            binding.matches(position, tool_use("call_1", "weather", '{"city":"Paris"}', None))
        )
        self.assertIsNone(
            bind_signature(
                SIGNATURE_ORIGIN_GENERATE_CONTENT,
                response_signature_ref(0),
                tool_use("call_1", "weather", '{"city":"Paris"}', None),
            )
        )
        self.assertIsNone(
            bind_signature(
                "google",
                response_signature_ref(0),
                tool_use("call_1", "weather", "{}", "SIG"),
            )
        )
        self.assertIsNotNone(
            bind_signature(
                SIGNATURE_ORIGIN_GENERATE_CONTENT,
                response_signature_ref(0),
                ThinkingBlock(thinking="check", signature="SIG"),
            )
        )

    def test_response_bindings_follow_final_positions(self) -> None:
        response = Response(
            id="r",
            model="m",
            content=[
                TextBlock(text="hi"),
                ThinkingBlock(thinking="check", signature="ANTH_SIG"),
            ],
            stop_reason="end_turn",
            usage=Usage(),
        )
        bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_ANTHROPIC)
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].ref, response_signature_ref(1))
        self.assertEqual(bindings[0].block_type, "thinking")
        self.assertEqual(
            bindings[0].signature_fingerprint,
            signature_fingerprint("ANTH_SIG"),
        )

    def test_gate_requires_supported_target(self) -> None:
        with self.assertRaisesRegex(ValueError, "invalid signature target"):
            SignatureGate(SIGNATURE_ORIGIN_ANTHROPIC, "gemini")
        SignatureGate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "chatcompletions")
        SignatureGate(SIGNATURE_ORIGIN_ANTHROPIC, "anthropic")
        SignatureGate(SIGNATURE_ORIGIN_INTERACTIONS, "interactions")

    def test_gate_rejects_invalid_or_duplicate_positions(self) -> None:
        signed = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(0, 0),
            tool_use("call_1", "weather", "{}", "SIG"),
        )
        assert signed is not None
        stale = signed.at(response_signature_ref(0))
        with self.assertRaisesRegex(ValueError, "invalid request signature position"):
            SignatureGate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [stale], None)
        with self.assertRaisesRegex(ValueError, "duplicate signature binding"):
            SignatureGate(
                SIGNATURE_ORIGIN_GENERATE_CONTENT,
                "gemini",
                [signed, signed],
                None,
            )

    def test_gate_decisions_use_fixed_details(self) -> None:
        block = tool_use("call_1", "weather", '{"city":"Paris"}', "SIG")
        bound = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            block,
        )
        assert bound is not None

        resolved = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [bound], None
        ).resolve(request_signature_ref(1, 0), block, "messages[1].content[0]")
        self.assertEqual(resolved[0], "SIG")
        self.assertIsNone(resolved[1])

        signature, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [], None
        ).resolve(request_signature_ref(1, 0), block, "messages[1].content[0]")
        self.assertEqual(signature, "")
        assert loss is not None
        self.assertEqual(loss.path, "messages[1].content[0].signature")
        self.assertEqual(loss.field, "signature")
        self.assertEqual(loss.reason, LOSS_UNMAPPED_FIELD)
        self.assertEqual(loss.detail, 'signature origin is not verified for target "gemini"')

        _, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "gemini",
            [],
            SIGNATURE_ORIGIN_INTERACTIONS,
        ).resolve(request_signature_ref(1, 0), block, "messages[1].content[0]")
        assert loss is not None
        self.assertEqual(
            loss.detail,
            'signature origin "interactions" is not accepted by target "gemini"',
        )

        foreign = bind_signature(
            SIGNATURE_ORIGIN_ANTHROPIC,
            request_signature_ref(1, 0),
            block,
        )
        assert foreign is not None
        _, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "gemini",
            [foreign],
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
        ).resolve(request_signature_ref(1, 0), block, "messages[1].content[0]")
        assert loss is not None
        self.assertEqual(
            loss.detail,
            'signature origin "anthropic" is not accepted by target "gemini"',
        )

        changed = tool_use("call_1", "weather", "{}", "SIG")
        _, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "gemini",
            [bound],
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
        ).resolve(request_signature_ref(1, 0), changed, "messages[1].content[0]")
        assert loss is not None
        self.assertEqual(loss.detail, "signature binding does not match this block")

        _, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            "gemini",
            [],
            "unknown-origin",  # type: ignore[arg-type]
        ).resolve(request_signature_ref(1, 0), block, "messages[1].content[0]")
        assert loss is not None
        self.assertEqual(
            loss.detail,
            'signature origin "unknown" is not accepted by target "gemini"',
        )

    def test_gate_grants_other_positions_nothing(self) -> None:
        block = tool_use("call_1", "weather", '{"city":"Paris"}', "SIG")
        twin = tool_use("call_1", "weather", '{"city":"Paris"}', "SIG")
        bound = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            block,
        )
        assert bound is not None
        signature, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [bound], None
        ).resolve(request_signature_ref(1, 1), twin, "messages[1].content[1]")
        self.assertEqual(signature, "")
        assert loss is not None
        self.assertEqual(loss.detail, 'signature origin is not verified for target "gemini"')

    def test_unsigned_blocks_resolve_without_loss(self) -> None:
        unsigned = tool_use("call_1", "weather", "{}", None)
        signature, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [], None
        ).resolve(request_signature_ref(1, 0), unsigned, "messages[1].content[0]")
        self.assertEqual(signature, "")
        self.assertIsNone(loss)

    def test_non_string_signature_is_a_structural_error(self) -> None:
        for signature in (5, True, {"a": 1}, ["a"]):
            with self.subTest(signature=signature):
                block = tool_use("call_1", "weather", "{}", signature)
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    bind_signature(
                        SIGNATURE_ORIGIN_GENERATE_CONTENT,
                        request_signature_ref(1, 0),
                        block,
                    )
                gate = SignatureGate(
                    SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [], None
                )
                with self.assertRaisesRegex(ValueError, "signature must be a string"):
                    gate.resolve(request_signature_ref(1, 0), block, "messages[1].content[0]")

    def test_diagnostics_never_carry_signature_text(self) -> None:
        block = tool_use("call_1", "weather", '{"city":"Paris"}', "SIG_TOOL")
        binding = bind_signature(
            SIGNATURE_ORIGIN_GENERATE_CONTENT,
            request_signature_ref(1, 0),
            block,
        )
        assert binding is not None
        self.assertNotIn("SIG_TOOL", repr(binding))
        _, loss = SignatureGate(
            SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", [binding], None
        ).resolve(request_signature_ref(1, 1), block, "messages[1].content[1]")
        assert loss is not None
        self.assertNotIn("SIG_TOOL", repr(loss))

    def test_options_enable_checked_replay_only_when_present(self) -> None:
        self.assertFalse(SignatureOptions().enabled)
        self.assertTrue(SignatureOptions(bindings=[]).enabled)
        self.assertTrue(SignatureOptions(expected_origin=SIGNATURE_ORIGIN_ANTHROPIC).enabled)

    def test_request_gate_validates_tool_pairs_first(self) -> None:
        options = SignatureOptions(bindings=[])
        request = request_with(
            [
                [TextBlock(text="q")],
                [tool_use("call_1", "weather", "{}", "SIG")],
                [tool_result("call_1")],
            ]
        )
        gate = options.request_gate(request, SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini")
        self.assertIsNotNone(gate)
        broken = request_with([[tool_result("call_1")]])
        with self.assertRaisesRegex(ValueError, "INV-3"):
            options.request_gate(broken, SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini")
        legacy = SignatureOptions().request_gate(
            broken, SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini"
        )
        self.assertIsNone(legacy)

    def test_tool_pair_validation_matches_the_reference(self) -> None:
        user_call = request_with([[tool_use("call_1", "w", "{}", None)]])
        with self.assertRaisesRegex(ValueError, "assistant role"):
            validate_tool_pairs(user_call)

        duplicate = request_with(
            [
                [TextBlock(text="q")],
                [
                    tool_use("call_1", "w", "{}", None),
                    tool_use("call_1", "w", "{}", None),
                ],
                [tool_result("call_1")],
            ]
        )
        with self.assertRaisesRegex(ValueError, "duplicate or empty call id"):
            validate_tool_pairs(duplicate)

        empty = request_with(
            [
                [TextBlock(text="q")],
                [tool_use("", "w", "{}", None)],
                [tool_result("")],
            ]
        )
        with self.assertRaisesRegex(ValueError, "duplicate or empty call id"):
            validate_tool_pairs(empty)

        swapped = request_with(
            [
                [TextBlock(text="q")],
                [
                    tool_use("call_1", "w", "{}", None),
                    tool_use("call_2", "w", "{}", None),
                ],
                [tool_result("call_2"), tool_result("call_1")],
            ]
        )
        with self.assertRaisesRegex(ValueError, "identity/type/order mismatch"):
            validate_tool_pairs(swapped)

        closed = request_with(
            [
                [TextBlock(text="q")],
                [tool_use("call_1", "w", "{}", None)],
                [tool_result("call_1")],
            ]
        )
        validate_tool_pairs(closed)

        for block in (
            CustomToolUseBlock(id="c", name="f", input="x"),
            ApplyPatchToolUseBlock(
                id="a",
                status="completed",
                operation=ApplyPatchDeleteFileOperation(path="x"),
            ),
        ):
            calls = request_with([[TextBlock(text="q")], [block]])
            with self.assertRaisesRegex(ValueError, "following results"):
                validate_tool_pairs(calls)

    def test_collector_publishes_at_block_stop(self) -> None:
        collector = SignatureCollector(SIGNATURE_ORIGIN_GENERATE_CONTENT)
        self.assertEqual(collector.bindings(), [])
        collector.observe(
            [
                ContentBlockStart(
                    index=0,
                    block=tool_use("call_1", "weather", '{"city":"Paris"}', "SIG_TOOL"),
                )
            ]
        )
        self.assertEqual(collector.bindings(), [])
        collector.observe([ContentBlockStop(index=0)])
        bindings = collector.bindings()
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].ref, response_signature_ref(0))
        self.assertEqual(
            bindings[0].signature_fingerprint,
            signature_fingerprint("SIG_TOOL"),
        )
        self.assertEqual(
            bindings[0].call_fingerprint,
            call_fingerprint("weather", '{"city":"Paris"}'),
        )

        collector.observe(
            [
                ContentBlockStart(index=1, block=TextBlock(text="plain")),
                ContentBlockStop(index=1),
            ]
        )
        self.assertEqual(len(collector.bindings()), 1)

        late = SignatureCollector(SIGNATURE_ORIGIN_ANTHROPIC)
        late.observe(
            [
                ContentBlockStart(index=3, block=ThinkingBlock(thinking="")),
                ContentBlockDelta(index=3, delta=SignatureDelta(signature="ANTH_SIG")),
            ]
        )
        self.assertEqual(late.bindings(), [])
        late.observe([ContentBlockStop(index=3)])
        bindings = late.bindings()
        self.assertEqual(len(bindings), 1)
        self.assertEqual(
            bindings[0].signature_fingerprint,
            signature_fingerprint("ANTH_SIG"),
        )

        mismatch = SignatureCollector(SIGNATURE_ORIGIN_GENERATE_CONTENT)
        mismatch.observe(
            [
                ContentBlockStart(
                    index=2,
                    block=tool_use("call_1", "weather", "{}", "SIG_TOOL"),
                ),
                ContentBlockDelta(index=2, delta=SignatureDelta(signature="SIG")),
                ContentBlockStop(index=9),
            ]
        )
        self.assertEqual(mismatch.bindings(), [])

    def test_collector_returns_a_snapshot(self) -> None:
        collector = SignatureCollector(SIGNATURE_ORIGIN_GENERATE_CONTENT)
        collector.observe(
            [
                ContentBlockStart(
                    index=0,
                    block=tool_use("call_1", "weather", "{}", "SIG"),
                ),
                ContentBlockStop(index=0),
            ]
        )
        snapshot = collector.bindings()
        self.assertEqual(len(snapshot), 1)
        snapshot.clear()
        self.assertEqual(len(collector.bindings()), 1)

    def test_bindings_are_not_serialized(self) -> None:
        response = Response(
            id="r",
            model="m",
            content=[tool_use("c", "f", "{}", "SIG")],
            stop_reason="tool_use",
            usage=Usage(),
        )
        bindings = response_signature_bindings(response, SIGNATURE_ORIGIN_GENERATE_CONTENT)
        self.assertEqual(len(bindings), 1)
        document = dump_response(response)
        self.assertNotIn("bindings", document)
        self.assertNotIn("signatureFingerprint", document)
        self.assertNotIn("callFingerprint", document)
        # A binding never equals a serialized block or carries token text.
        self.assertIsInstance(bindings[0], SignatureBinding)
        self.assertNotIn("SIG", repr(bindings[0]))


if __name__ == "__main__":
    unittest.main()
