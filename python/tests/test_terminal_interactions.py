"""Interactions explicit decode terminal entry (spec/22, spec/21)."""

import unittest

from oxa.ir import (
    STOP_END_TURN,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    ApplyPatchCreateFileOperation,
    ApplyPatchToolUseBlock,
    CustomToolUseBlock,
    Response,
    Terminal,
    TextBlock,
    ToolUseBlock,
    Usage,
)
from oxa.google.interactions import (
    InteractionsError,
    decode_response,
    decode_response_with_terminal,
    encode_response,
    encode_response_json_with_terminal,
    encode_response_with_terminal,
)


def _iwire(status, *, steps=None, usage=None):
    wire = {"id": "i", "model": "m", "status": status, "steps": steps if steps is not None else []}
    if usage is not None:
        wire["usage"] = usage
    return wire


def _text_steps():
    return [{"type": "model_output", "content": [{"type": "text", "text": "hi"}]}]


def _call_steps():
    return [{"type": "function_call", "id": "c", "name": "f", "arguments": {}}]


class DecodeInteractionsTerminalTest(unittest.TestCase):
    def _check(self, name, wire, stop, category, native, present):
        with self.subTest(name=name):
            resp, terminal, _ = decode_response_with_terminal(wire)
            self.assertEqual(resp.stop_reason, stop)
            if present:
                self.assertIsNotNone(terminal)
                assert terminal is not None
                self.assertEqual(terminal.category, category)
                self.assertEqual(terminal.native, native)
            else:
                self.assertIsNone(terminal)

    def test_status_table(self):
        self._check("completed", _iwire("completed", steps=_text_steps()), "end_turn", "completed", "completed", True)
        self._check("requires_action", _iwire("requires_action", steps=_call_steps()), "tool_use", "requires_action", "requires_action", True)
        self._check("failed", _iwire("failed"), "other", "failed", "failed", True)
        self._check("cancelled", _iwire("cancelled"), "other", "cancelled", "cancelled", True)
        self._check("incomplete", _iwire("incomplete"), "other", "incomplete", "incomplete", True)
        self._check("budget_exceeded", _iwire("budget_exceeded"), "other", "budget_exceeded", "budget_exceeded", True)
        self._check("unknown", _iwire("future"), "other", "", "", False)

    def test_unknown_keeps_unmapped_value_loss(self):
        _, _, losses = decode_response_with_terminal(_iwire("future"))
        self.assertTrue(any(loss.reason == "unmapped-value" for loss in losses))

    def test_in_progress_is_structural_error(self):
        with self.assertRaises(InteractionsError):
            decode_response_with_terminal(_iwire("in_progress"))

    def test_negative_usage_rejected(self):
        with self.assertRaises(InteractionsError):
            decode_response_with_terminal(
                _iwire("completed", steps=_text_steps(), usage={"total_input_tokens": -1, "total_output_tokens": 1})
            )

    def test_default_entry_unchanged_for_failed(self):
        resp, losses = decode_response(_iwire("failed"))
        self.assertEqual(resp.stop_reason, "other")
        self.assertTrue(any(loss.reason == "unmapped-value" for loss in losses))


def _resp(content, stop_reason):
    return Response(id="i", model="m", content=content, stop_reason=stop_reason, usage=Usage())


class EncodeInteractionsTerminalTest(unittest.TestCase):
    def test_status_table(self):
        cases = [
            (Terminal("completed", "completed"), _resp([TextBlock(text="hi")], STOP_END_TURN), "completed"),
            (Terminal("requires_action", "requires_action"), _resp([ToolUseBlock(id="c", name="f", input="{}")], STOP_TOOL_USE), "requires_action"),
            (Terminal("failed", "failed"), _resp([TextBlock(text="hi")], STOP_OTHER), "failed"),
            (Terminal("cancelled", "cancelled"), _resp([TextBlock(text="hi")], STOP_OTHER), "cancelled"),
            (Terminal("incomplete", "incomplete"), _resp([TextBlock(text="hi")], STOP_OTHER), "incomplete"),
            (Terminal("budget_exceeded", "budget_exceeded"), _resp([TextBlock(text="hi")], STOP_OTHER), "incomplete"),
        ]
        for terminal, resp, status in cases:
            with self.subTest(category=terminal.category):
                out, _ = encode_response_with_terminal(resp, terminal)
                assert out is not None
                self.assertEqual(out["status"], status)

    def test_refusal_refused(self):
        out, losses = encode_response_with_terminal(_resp([TextBlock(text="hi")], STOP_REFUSAL), Terminal("refusal", "refusal"))
        self.assertIsNone(out)
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "response.status")

    def test_requires_action_no_call_rejected(self):
        with self.assertRaises(InteractionsError):
            encode_response_with_terminal(_resp([TextBlock(text="hi")], STOP_TOOL_USE), Terminal("requires_action", "requires_action"))

    def test_requires_action_custom_or_apply_patch_only_refused(self):
        custom = _resp([CustomToolUseBlock(id="c", name="f", input="x")], STOP_TOOL_USE)
        out, losses = encode_response_with_terminal(custom, Terminal("requires_action", "requires_action"))
        self.assertIsNone(out)
        self.assertEqual(len(losses), 1)
        patch = _resp([ApplyPatchToolUseBlock(id="c", status="completed", operation=ApplyPatchCreateFileOperation(path="a", diff="b"))], STOP_TOOL_USE)
        out, losses = encode_response_with_terminal(patch, Terminal("requires_action", "requires_action"))
        self.assertIsNone(out)
        self.assertEqual(len(losses), 1)

    def test_negative_usage_rejected(self):
        resp = Response(id="i", model="m", content=[TextBlock(text="hi")], stop_reason=STOP_OTHER, usage=Usage(input_tokens=-1))
        with self.assertRaises(InteractionsError):
            encode_response_with_terminal(resp, Terminal("failed", "failed"))

    def test_json_entry(self):
        text, losses = encode_response_json_with_terminal(_resp([TextBlock(text="hi")], STOP_OTHER), Terminal("failed", "failed"))
        assert text is not None
        self.assertIn('"status":"failed"', text)

    def test_default_entry_unchanged(self):
        out, _ = encode_response(_resp([TextBlock(text="hi")], STOP_END_TURN))
        self.assertEqual(out["status"], "completed")

    def test_case_variant_decode_isolation(self):
        resp, terminal, _ = decode_response_with_terminal(
            {"id": "i", "model": "m", "status": "failed", "STATUS": "cancelled", "steps": []}
        )
        assert terminal is not None
        self.assertEqual(terminal.category, "failed")
        _, terminal, _ = decode_response_with_terminal(
            {"id": "i", "model": "m", "status": "future", "Status": "failed", "steps": []}
        )
        self.assertIsNone(terminal)


if __name__ == "__main__":
    unittest.main()
