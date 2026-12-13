"""Interactions explicit decode terminal entry (spec/22, spec/21)."""

import unittest

from oxa.google.interactions import (
    InteractionsError,
    decode_response,
    decode_response_with_terminal,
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


if __name__ == "__main__":
    unittest.main()
