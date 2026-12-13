"""Responses explicit terminal entries (spec/11 extended table, spec/21)."""

import json
import unittest

from oxa.ir import (
    STOP_END_TURN,
    STOP_MAX_TOKENS,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    Terminal,
)
from oxa.openai.responses import (
    decode_response,
    decode_response_json_with_terminal,
    decode_response_with_terminal,
)


def _wire(status, *, output=None, error=None, incomplete_reason=None):
    wire = {"id": "r", "object": "response", "status": status, "model": "m", "output": output or []}
    if error is not None:
        wire["error"] = error
    if incomplete_reason is not None:
        wire["incomplete_details"] = {"reason": incomplete_reason}
    return wire


def _refusal_output():
    return [{"type": "message", "content": [{"type": "refusal", "refusal": "no"}]}]


def _function_call_output():
    return [{"type": "function_call", "id": "fc", "call_id": "c", "name": "f", "arguments": "{}"}]


class DecodeWithTerminalTest(unittest.TestCase):
    def _check(self, name, wire, stop, category, native, present, losses):
        with self.subTest(name=name):
            resp, terminal, out_losses = decode_response_with_terminal(wire)
            self.assertEqual(resp.stop_reason, stop, "stop_reason")
            self.assertEqual(len(out_losses), losses, "loss count")
            if present:
                self.assertIsNotNone(terminal, "terminal present")
                assert terminal is not None
                self.assertEqual(terminal.category, category)
                self.assertEqual(terminal.native, native)
            else:
                self.assertIsNone(terminal, "terminal absent")

    def test_native_status_table(self):
        self._check("completed", _wire("completed"), STOP_END_TURN, "completed", "completed", True, 0)
        self._check(
            "completed+call",
            _wire("completed", output=_function_call_output()),
            STOP_TOOL_USE,
            "requires_action",
            "completed",
            True,
            0,
        )
        self._check(
            "incomplete max_output_tokens",
            _wire("incomplete", incomplete_reason="max_output_tokens"),
            STOP_MAX_TOKENS,
            "incomplete",
            "max_output_tokens",
            True,
            0,
        )
        self._check(
            "incomplete content_filter",
            _wire("incomplete", incomplete_reason="content_filter"),
            STOP_OTHER,
            "incomplete",
            "content_filter",
            True,
            1,
        )
        self._check(
            "incomplete unknown reason",
            _wire("incomplete", incomplete_reason="future"),
            STOP_OTHER,
            "incomplete",
            None,
            True,
            1,
        )
        self._check(
            "failed error refusal",
            _wire("failed", error={"code": "refusal", "message": "no"}),
            STOP_REFUSAL,
            "refusal",
            "refusal",
            True,
            0,
        )
        self._check(
            "completed refusal content",
            _wire("completed", output=_refusal_output()),
            STOP_REFUSAL,
            "refusal",
            "refusal",
            True,
            0,
        )
        self._check(
            "failed other error",
            _wire("failed", error={"code": "server_error", "message": "down"}),
            STOP_OTHER,
            "failed",
            "failed",
            True,
            1,
        )
        self._check(
            "failed no error", _wire("failed"), STOP_OTHER, "failed", "failed", True, 1
        )
        self._check(
            "unknown status", _wire("queued"), STOP_OTHER, "", "", False, 1
        )

    def test_refusal_content_wins_over_failed_status(self):
        self._check(
            "failed + refusal content",
            _wire("failed", output=_refusal_output()),
            STOP_OTHER,
            "refusal",
            "refusal",
            True,
            1,
        )
        self._check(
            "incomplete content_filter + refusal content",
            _wire("incomplete", incomplete_reason="content_filter", output=_refusal_output()),
            STOP_OTHER,
            "refusal",
            "refusal",
            True,
            1,
        )

    def test_default_entry_unchanged_for_failed_refusal_content(self):
        resp, losses = decode_response(_wire("failed", output=_refusal_output()))
        self.assertEqual(resp.stop_reason, STOP_OTHER)
        self.assertEqual(len(losses), 1)

    def test_json_entry_matches(self):
        wire = _wire("failed", output=_refusal_output())
        resp, terminal, losses = decode_response_json_with_terminal(json.dumps(wire))
        self.assertEqual(resp.stop_reason, STOP_OTHER)
        self.assertIsNotNone(terminal)
        assert terminal is not None
        self.assertEqual(terminal.category, "refusal")
        self.assertEqual(len(losses), 1)


if __name__ == "__main__":
    unittest.main()
