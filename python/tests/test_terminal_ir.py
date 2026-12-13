"""IR terminal companion and usage-validation contract (spec/01, 11, 20, 22)."""

import unittest

from oxa.ir import (
    TERMINAL_BUDGET_EXCEEDED,
    LOSS_UNSUPPORTED_SEMANTIC,
    ApplyPatchCreateFileOperation,
    ApplyPatchToolUseBlock,
    CustomToolUseBlock,
    MessageDelta,
    OutputTokensDetails,
    InputTokensDetails,
    Terminal,
    TextBlock,
    ToolUseBlock,
    Usage,
    classify_tool_calls,
    dump_event,
    load_event,
    terminal_not_encodable_loss,
    validate_terminal,
    validate_usage,
)


def _presence(blocks):
    p = classify_tool_calls(blocks)
    return (p.any, p.function_like, p.function)


class ClassifyToolCallsTest(unittest.TestCase):
    def test_text_only(self):
        self.assertEqual(_presence([TextBlock(text="hi")]), (False, False, False))

    def test_function_tool_use(self):
        self.assertEqual(
            _presence([ToolUseBlock(id="c", name="f", input="{}")]), (True, True, True)
        )

    def test_custom_tool_use(self):
        self.assertEqual(
            _presence([CustomToolUseBlock(id="c", name="f", input="x")]), (True, True, False)
        )

    def test_apply_patch_tool_use(self):
        block = ApplyPatchToolUseBlock(
            id="c", status="completed", operation=ApplyPatchCreateFileOperation(path="a", diff="b")
        )
        self.assertEqual(_presence([block]), (True, False, False))

    def test_mixed(self):
        blocks = [
            TextBlock(text="t"),
            ToolUseBlock(id="c1", name="f", input="{}"),
            CustomToolUseBlock(id="c2", name="g", input="y"),
        ]
        self.assertEqual(_presence(blocks), (True, True, True))


class TerminalNotEncodableLossTest(unittest.TestCase):
    def test_budget_exceeded(self):
        loss = terminal_not_encodable_loss(Terminal(TERMINAL_BUDGET_EXCEEDED))
        self.assertEqual(loss.path, "response.status")
        self.assertEqual(loss.field, "status")
        self.assertEqual(loss.reason, LOSS_UNSUPPORTED_SEMANTIC)
        self.assertEqual(
            loss.detail, 'terminal state "budget_exceeded" has no equivalent on the target face'
        )


class ValidateTerminalTest(unittest.TestCase):
    def test_ok_combinations(self):
        cases = [
            ("completed", "end_turn"),
            ("completed", "stop_sequence"),
            ("requires_action", "tool_use"),
            ("incomplete", "max_tokens"),
            ("incomplete", "other"),
            ("failed", "other"),
            ("cancelled", "other"),
            ("budget_exceeded", "other"),
            ("refusal", "refusal"),
        ]
        for category, stop in cases:
            with self.subTest(category=category, stop=stop):
                validate_terminal(Terminal(category), stop)  # must not raise

    def test_mismatches(self):
        for category, stop in [
            ("completed", "tool_use"),
            ("failed", "end_turn"),
            ("refusal", "other"),
        ]:
            with self.subTest(category=category, stop=stop):
                with self.assertRaises(ValueError):
                    validate_terminal(Terminal(category), stop)

    def test_incomplete_native_binding(self):
        validate_terminal(Terminal("incomplete", "max_output_tokens"), "max_tokens")
        validate_terminal(Terminal("incomplete", "content_filter"), "other")
        validate_terminal(Terminal("incomplete", None), "max_tokens")
        validate_terminal(Terminal("incomplete", None), "other")
        with self.assertRaises(ValueError):
            validate_terminal(Terminal("incomplete", "max_output_tokens"), "other")
        with self.assertRaises(ValueError):
            validate_terminal(Terminal("incomplete", "content_filter"), "max_tokens")


class ValidateUsageTest(unittest.TestCase):
    def test_zero_ok(self):
        validate_usage(Usage())

    def test_negative_total(self):
        with self.assertRaises(ValueError):
            validate_usage(Usage(input_tokens=-1))

    def test_overflow_total(self):
        with self.assertRaises(ValueError):
            validate_usage(Usage(output_tokens=2**63))

    def test_non_int_total(self):
        with self.assertRaises(ValueError):
            validate_usage(Usage(input_tokens=1.5))  # type: ignore[arg-type]

    def test_negative_detail(self):
        with self.assertRaises(ValueError):
            validate_usage(Usage(input_tokens_details=InputTokensDetails(cached_tokens=-1)))
        with self.assertRaises(ValueError):
            validate_usage(Usage(output_tokens_details=OutputTokensDetails(reasoning_tokens=-1)))


class MessageDeltaTerminalNotSerializedTest(unittest.TestCase):
    def test_terminal_excluded_from_ir_json(self):
        delta = MessageDelta(stop_reason="end_turn", usage=Usage(), terminal=Terminal("completed"))
        dumped = dump_event(delta)
        self.assertNotIn("terminal", dumped)
        loaded = load_event(dumped)
        self.assertIsInstance(loaded, MessageDelta)
        self.assertIsNone(loaded.terminal)


if __name__ == "__main__":
    unittest.main()
