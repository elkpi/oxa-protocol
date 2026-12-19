"""Anthropic Messages explicit terminal entries (spec/12, spec/21)."""

import unittest
from dataclasses import replace

from oxa.ir import (
    STOP_END_TURN,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    ApplyPatchCreateFileOperation,
    ApplyPatchToolUseBlock,
    ContentBlockStart,
    ContentBlockStop,
    MessageDelta,
    MessageDone,
    MessageStart,
    OutputTokensDetails,
    RefusalBlock,
    Response,
    Terminal,
    TextBlock,
    ToolUseBlock,
    Usage,
)
from oxa.anthropic.messages import (
    StreamEncoder,
    encode_response,
    encode_response_with_terminal,
)


def _resp(content, stop):
    return Response(id="r", model="m", content=content, stop_reason=stop, usage=Usage())


class EncodeAnthropicTerminalTest(unittest.TestCase):
    def test_completed_and_refusal_delegate(self):
        out, _ = encode_response_with_terminal(_resp([TextBlock(text="hi")], STOP_END_TURN), Terminal("completed"))
        assert out is not None
        self.assertEqual(out["stop_reason"], "end_turn")
        out, _ = encode_response_with_terminal(_resp([RefusalBlock(refusal="no")], STOP_REFUSAL), Terminal("refusal"))
        assert out is not None
        self.assertEqual(out["stop_reason"], "refusal")

    def test_failed_refused(self):
        out, losses = encode_response_with_terminal(_resp([TextBlock(text="hi")], STOP_OTHER), Terminal("failed"))
        self.assertIsNone(out)
        self.assertEqual(losses[0].path, "response.status")

    def test_requires_action(self):
        with self.assertRaises(ValueError):
            encode_response_with_terminal(_resp([TextBlock(text="x")], STOP_TOOL_USE), Terminal("requires_action"))
        patch = ApplyPatchToolUseBlock(id="c", status="completed", operation=ApplyPatchCreateFileOperation(path="a", diff="b"))
        out, losses = encode_response_with_terminal(_resp([patch], STOP_TOOL_USE), Terminal("requires_action"))
        self.assertIsNone(out)
        self.assertEqual(losses[0].path, "response.status")
        out, _ = encode_response_with_terminal(_resp([ToolUseBlock(id="c", name="f", input="{}")], STOP_TOOL_USE), Terminal("requires_action"))
        assert out is not None
        self.assertEqual(out["stop_reason"], "tool_use")


class EncodeAnthropicStreamTerminalTest(unittest.TestCase):
    def _enc(self, terminal_facts):
        enc = StreamEncoder(terminal_facts=terminal_facts)
        enc.apply(MessageStart(id="r", model="m"))
        return enc

    def test_failed_empty_then_done(self):
        enc = self._enc(True)
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("failed")))
        self.assertEqual(out, [])
        self.assertEqual(len(losses), 1)
        self.assertEqual(enc.apply(MessageDone())[0], [])
        with self.assertRaises(ValueError):
            enc.apply(MessageDone())

    def test_requires_action_no_block_then_retry(self):
        enc = self._enc(True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action")))
        out, _ = enc.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=Usage(), terminal=Terminal("completed")))
        self.assertEqual(out[-1]["delta"]["stop_reason"], "end_turn")

    def test_tool_call_stream(self):
        enc = self._enc(True)
        enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{}")))
        enc.apply(ContentBlockStop(index=0))
        out, _ = enc.apply(MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action")))
        self.assertEqual(out[-1]["delta"]["stop_reason"], "tool_use")

    def test_default_encoder_ignores_companion(self):
        enc = self._enc(False)
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=Usage(), terminal=Terminal("cancelled")))
        self.assertEqual(out[-1]["delta"]["stop_reason"], "end_turn")
        self.assertEqual(losses, [])

    def test_negative_usage_retry(self):
        enc = self._enc(True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(input_tokens=-1), terminal=Terminal("failed")))
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("failed")))
        self.assertEqual(out, [])
        self.assertEqual(len(losses), 1)

    def test_tool_argument_bytes_preserved(self):
        args = '{ "key": 1e+01, "b": "\\u0041" }'
        resp = _resp([ToolUseBlock(id="c", name="f", input=args)], STOP_TOOL_USE)
        out, _ = encode_response_with_terminal(resp, Terminal("requires_action"))
        assert out is not None
        from oxa._wire import dump_json

        self.assertIn(args, dump_json(out))
        for bad in ("{", "[]"):
            invalid = _resp([ToolUseBlock(id="c", name="f", input=bad)], STOP_TOOL_USE)
            with self.assertRaises(ValueError):
                encode_response(invalid)
            with self.assertRaises(ValueError):
                encode_response_with_terminal(invalid, Terminal("requires_action"))
        enc = self._enc(True)
        with self.assertRaises(ValueError):
            enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{")))
        enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input=args)))
        out, _ = enc.apply(ContentBlockStop(index=0))
        self.assertEqual(out[0]["delta"]["partial_json"], args)

    def test_negative_usage_detail_rejected(self):
        resp = replace(
            _resp([TextBlock(text="hi")], STOP_END_TURN),
            usage=Usage(output_tokens_details=OutputTokensDetails(reasoning_tokens=-1)),
        )
        with self.assertRaises(ValueError):
            encode_response_with_terminal(resp, Terminal("completed"))


if __name__ == "__main__":
    unittest.main()
