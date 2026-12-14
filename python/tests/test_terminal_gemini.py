"""Gemini GenerateContent explicit terminal entries (spec/18, spec/21)."""

import unittest

from oxa.ir import (
    STOP_END_TURN,
    STOP_OTHER,
    STOP_REFUSAL,
    STOP_TOOL_USE,
    ApplyPatchCreateFileOperation,
    ApplyPatchToolUseBlock,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolUseBlock,
    MessageDelta,
    MessageDone,
    MessageStart,
    RefusalBlock,
    Response,
    Terminal,
    TextBlock,
    ToolUseBlock,
    Usage,
)
from oxa.google.gemini import (
    StreamEncoder,
    encode_response_json_with_terminal,
    encode_response_with_terminal,
)


def _resp(content, stop):
    return Response(id="r", model="m", content=content, stop_reason=stop, usage=Usage())


class EncodeGeminiTerminalTest(unittest.TestCase):
    def test_completed_and_refusal_delegate(self):
        out, _ = encode_response_with_terminal(_resp([TextBlock(text="hi")], STOP_END_TURN), Terminal("completed"))
        assert out is not None
        self.assertEqual(out["candidates"][0]["finishReason"], "STOP")
        out, _ = encode_response_with_terminal(_resp([RefusalBlock(refusal="no")], STOP_REFUSAL), Terminal("refusal"))
        assert out is not None
        self.assertEqual(out["candidates"][0]["finishReason"], "SAFETY")

    def test_failed_refused(self):
        out, losses = encode_response_with_terminal(_resp([TextBlock(text="hi")], STOP_OTHER), Terminal("failed"))
        self.assertIsNone(out)
        self.assertEqual(losses[0].path, "response.status")

    def test_requires_action(self):
        with self.assertRaises(ValueError):
            encode_response_with_terminal(_resp([TextBlock(text="x")], STOP_TOOL_USE), Terminal("requires_action"))
        custom = _resp([CustomToolUseBlock(id="c", name="f", input="x")], STOP_TOOL_USE)
        out, losses = encode_response_with_terminal(custom, Terminal("requires_action"))
        self.assertIsNone(out)
        self.assertEqual(losses[0].path, "response.status")
        patch = ApplyPatchToolUseBlock(id="c", status="completed", operation=ApplyPatchCreateFileOperation(path="a", diff="b"))
        out, losses = encode_response_with_terminal(_resp([patch], STOP_TOOL_USE), Terminal("requires_action"))
        self.assertIsNone(out)
        out, _ = encode_response_with_terminal(_resp([ToolUseBlock(id="c", name="f", input="{}")], STOP_TOOL_USE), Terminal("requires_action"))
        assert out is not None
        self.assertEqual(out["candidates"][0]["finishReason"], "STOP")

    def test_json_entry(self):
        text, _ = encode_response_json_with_terminal(_resp([TextBlock(text="hi")], STOP_END_TURN), Terminal("completed"))
        assert text is not None
        self.assertIn("STOP", text)


class EncodeGeminiStreamTerminalTest(unittest.TestCase):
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

    def test_requires_action_no_tool_then_retry(self):
        enc = self._enc(True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action")))
        out, _ = enc.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=Usage(), terminal=Terminal("completed")))
        self.assertEqual(out[-1]["candidates"][0]["finishReason"], "STOP")

    def test_tool_call_stream(self):
        enc = self._enc(True)
        enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{}")))
        enc.apply(ContentBlockStop(index=0))
        out, _ = enc.apply(MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action")))
        self.assertEqual(out[-1]["candidates"][0]["finishReason"], "STOP")

    def test_default_encoder_ignores_companion(self):
        enc = self._enc(False)
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=Usage(), terminal=Terminal("cancelled")))
        self.assertEqual(out[-1]["candidates"][0]["finishReason"], "STOP")
        self.assertEqual(losses, [])

    def test_negative_usage_retry(self):
        enc = self._enc(True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(input_tokens=-1), terminal=Terminal("failed")))
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("failed")))
        self.assertEqual(out, [])
        self.assertEqual(len(losses), 1)

    def test_requires_message_start(self):
        enc = StreamEncoder(terminal_facts=True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("failed")))
        enc.apply(MessageStart(id="r", model="m"))
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("failed")))
        self.assertEqual(out, [])
        self.assertEqual(len(losses), 1)

    def test_empty_tool_name_rejected(self):
        enc = self._enc(True)
        with self.assertRaises(ValueError):
            enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="", input="{}")))
        enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{}")))
        enc.apply(ContentBlockStop(index=0))
        out, _ = enc.apply(MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action")))
        self.assertEqual(out[-1]["candidates"][0]["finishReason"], "STOP")
        with self.assertRaises(ValueError):
            encode_response_with_terminal(
                _resp([ToolUseBlock(id="c", name="", input="{}")], STOP_TOOL_USE),
                Terminal("requires_action"),
            )


if __name__ == "__main__":
    unittest.main()


def _gemini_stream_error():
    from oxa.google.gemini.streamout import GeminiStreamEncodeError

    return GeminiStreamEncodeError


class GeminiStreamErrorTypeTest(unittest.TestCase):
    def test_invalid_usage_raises_gemini_stream_error(self):
        enc = StreamEncoder(terminal_facts=True)
        enc.apply(MessageStart(id="r", model="m"))
        with self.assertRaises(_gemini_stream_error()):
            enc.apply(
                MessageDelta(
                    stop_reason=STOP_OTHER,
                    usage=Usage(input_tokens=-1),
                    terminal=Terminal("failed"),
                )
            )
