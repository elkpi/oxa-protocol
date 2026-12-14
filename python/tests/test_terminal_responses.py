"""Responses explicit terminal entries (spec/11 extended table, spec/21)."""

import json
import unittest

from oxa.ir import (
    STOP_END_TURN,
    STOP_MAX_TOKENS,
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
    RefusalBlock,
    Response,
    Terminal,
    TextBlock,
    ToolUseBlock,
    Usage,
)
from oxa.ir.terminal import validate_terminal
from oxa.openai.responses import (
    StreamDecoder,
    StreamEncoder,
    decode_response,
    decode_response_json_with_terminal,
    decode_response_with_terminal,
    encode_response_with_terminal,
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
            STOP_REFUSAL,
            "refusal",
            "refusal",
            True,
            1,
        )
        self._check(
            "incomplete content_filter + refusal content",
            _wire("incomplete", incomplete_reason="content_filter", output=_refusal_output()),
            STOP_REFUSAL,
            "refusal",
            "refusal",
            True,
            1,
        )
        self._check(
            "incomplete max_output_tokens + refusal content",
            _wire("incomplete", incomplete_reason="max_output_tokens", output=_refusal_output()),
            STOP_REFUSAL,
            "refusal",
            "refusal",
            True,
            0,
        )

    def test_unknown_status_refusal_has_no_companion(self):
        resp, terminal, losses = decode_response_with_terminal(
            _wire("queued", output=_refusal_output())
        )
        self.assertEqual(resp.stop_reason, STOP_OTHER)
        self.assertIsNone(terminal)
        self.assertEqual(len(losses), 1)

    def test_explicit_refusal_pair_reencodes(self):
        resp, terminal, _ = decode_response_with_terminal(
            _wire("failed", output=_refusal_output())
        )
        assert terminal is not None
        validate_terminal(terminal, resp.stop_reason)
        out, _ = encode_response_with_terminal(resp, terminal)
        self.assertIsNotNone(out)
        self.assertEqual(out["status"], "failed")

    def test_default_entry_unchanged_for_failed_refusal_content(self):
        resp, losses = decode_response(_wire("failed", output=_refusal_output()))
        self.assertEqual(resp.stop_reason, STOP_OTHER)
        self.assertEqual(len(losses), 1)

    def test_json_entry_matches(self):
        wire = _wire("failed", output=_refusal_output())
        resp, terminal, losses = decode_response_json_with_terminal(json.dumps(wire))
        self.assertEqual(resp.stop_reason, STOP_REFUSAL)
        self.assertIsNotNone(terminal)
        assert terminal is not None
        self.assertEqual(terminal.category, "refusal")
        self.assertEqual(len(losses), 1)


def _resp(content, stop_reason):
    return Response(id="r", model="m", content=content, stop_reason=stop_reason, usage=Usage())


class EncodeWithTerminalTest(unittest.TestCase):
    def test_completed_and_refusal_delegate(self):
        out, losses = encode_response_with_terminal(
            _resp([TextBlock(text="hi")], STOP_END_TURN), Terminal("completed")
        )
        assert out is not None
        self.assertEqual(out["status"], "completed")
        self.assertEqual(losses, [])

        out, losses = encode_response_with_terminal(
            _resp([RefusalBlock(refusal="no")], STOP_REFUSAL), Terminal("refusal")
        )
        assert out is not None
        self.assertEqual(out["status"], "failed")
        self.assertEqual(out["error"], {"code": "refusal", "message": "no"})

    def test_requires_action(self):
        with self.assertRaises(ValueError):
            encode_response_with_terminal(_resp([TextBlock(text="x")], STOP_TOOL_USE), Terminal("requires_action"))
        out, _ = encode_response_with_terminal(
            _resp([ToolUseBlock(id="c", name="f", input="{}")], STOP_TOOL_USE),
            Terminal("requires_action", "completed"),
        )
        assert out is not None
        self.assertEqual(out["status"], "completed")
        kinds = [item["type"] for item in out["output"]]
        self.assertIn("function_call", kinds)

    def test_requires_action_apply_patch_only_is_retained(self):
        block = ApplyPatchToolUseBlock(
            id="c", status="completed", operation=ApplyPatchCreateFileOperation(path="a", diff="b")
        )
        out, _ = encode_response_with_terminal(
            _resp([block], STOP_TOOL_USE), Terminal("requires_action", "completed")
        )
        assert out is not None
        self.assertEqual(out["status"], "completed")

    def test_incomplete_reasons(self):
        out, _ = encode_response_with_terminal(
            _resp([TextBlock(text="x")], STOP_MAX_TOKENS), Terminal("incomplete", "max_output_tokens")
        )
        assert out is not None
        self.assertEqual(out["status"], "incomplete")
        self.assertEqual(out["incomplete_details"], {"reason": "max_output_tokens"})

        out, _ = encode_response_with_terminal(
            _resp([TextBlock(text="x")], STOP_OTHER), Terminal("incomplete", "content_filter")
        )
        assert out is not None
        self.assertEqual(out["status"], "incomplete")
        self.assertEqual(out["incomplete_details"], {"reason": "content_filter"})

    def test_incomplete_unknown_native_refused(self):
        out, losses = encode_response_with_terminal(
            _resp([TextBlock(text="x")], STOP_OTHER), Terminal("incomplete", "future")
        )
        self.assertIsNone(out)
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "response.status")

    def test_failed(self):
        out, _ = encode_response_with_terminal(_resp([TextBlock(text="x")], STOP_OTHER), Terminal("failed"))
        assert out is not None
        self.assertEqual(out["status"], "failed")

    def test_failed_with_refusal_body_replays_as_failed(self):
        out, _ = encode_response_with_terminal(
            _resp([RefusalBlock(refusal="no")], STOP_OTHER), Terminal("failed")
        )
        assert out is not None
        self.assertEqual(out["status"], "failed")
        self.assertEqual(out["error"], {"code": "server_error", "message": ""})
        # Round-trip: failed + refusal body must decode back to failed, not refusal.
        _, terminal, _ = decode_response_with_terminal(out)
        assert terminal is not None
        self.assertEqual(terminal.category, "failed")

    def test_cancelled_and_budget_exceeded_refused(self):
        for category in ("cancelled", "budget_exceeded"):
            with self.subTest(category=category):
                out, losses = encode_response_with_terminal(_resp([TextBlock(text="x")], STOP_OTHER), Terminal(category))
                self.assertIsNone(out)
                self.assertEqual(len(losses), 1)
                self.assertEqual(losses[0].detail, f'terminal state "{category}" has no equivalent on the target face')


def _created():
    return {
        "type": "response.created",
        "response": {"id": "r", "object": "response", "status": "in_progress", "model": "m", "output": []},
    }


def _refusal_stream():
    part = {"type": "refusal", "refusal": "no"}
    return [
        _created(),
        {
            "type": "response.output_item.added",
            "output_index": 0,
            "item": {"type": "message", "id": "msg_1", "role": "assistant", "status": "in_progress", "content": []},
        },
        {"type": "response.content_part.added", "output_index": 0, "item_id": "msg_1", "content_index": 0, "part": part},
        {"type": "response.content_part.done", "output_index": 0, "item_id": "msg_1", "content_index": 0, "part": part},
        {
            "type": "response.output_item.done",
            "output_index": 0,
            "item": {"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": [part]},
        },
        {
            "type": "response.completed",
            "response": {
                "id": "r",
                "object": "response",
                "status": "completed",
                "model": "m",
                "output": [{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": [part]}],
            },
        },
    ]


def _feed(decoder, events):
    out = []
    for ev in events:
        out.extend(decoder.feed(ev))
    return out


class StreamDecodeTerminalFactsTest(unittest.TestCase):
    def test_failed_terminal_attached(self):
        decoder = StreamDecoder(terminal_facts=True)
        out = _feed(decoder, [
            _created(),
            {"type": "response.failed", "response": {"id": "r", "object": "response", "status": "failed", "model": "m", "output": []}},
        ])
        delta = next(e for e in out if isinstance(e, MessageDelta))
        assert delta.terminal is not None
        self.assertEqual(delta.terminal.category, "failed")
        self.assertEqual(delta.stop_reason, STOP_OTHER)
        self.assertIsNotNone(decoder.terminal)
        assert decoder.terminal is not None
        self.assertEqual(decoder.terminal.category, "failed")

    def test_default_decoder_has_no_terminal(self):
        decoder = StreamDecoder()
        out = _feed(decoder, [
            _created(),
            {"type": "response.failed", "response": {"id": "r", "object": "response", "status": "failed", "model": "m", "output": []}},
        ])
        delta = next(e for e in out if isinstance(e, MessageDelta))
        self.assertIsNone(delta.terminal)
        self.assertIsNone(decoder.terminal)

    def test_failed_event_with_completed_status_rejected_then_retried(self):
        decoder = StreamDecoder(terminal_facts=True)
        _feed(decoder, [_created()])
        bad = {"type": "response.failed", "response": {"id": "r", "object": "response", "status": "completed", "model": "m", "output": []}}
        with self.assertRaises(ValueError):
            decoder.feed(bad)
        self.assertEqual(decoder.losses(), [])
        self.assertIsNone(decoder.terminal)
        good = {"type": "response.failed", "response": {"id": "r", "object": "response", "status": "failed", "model": "m", "output": []}}
        out = decoder.feed(good)
        delta = next(e for e in out if isinstance(e, MessageDelta))
        assert delta.terminal is not None
        self.assertEqual(delta.terminal.category, "failed")

    def test_refusal_stream_terminal(self):
        decoder = StreamDecoder(terminal_facts=True)
        out = _feed(decoder, _refusal_stream())
        delta = next(e for e in out if isinstance(e, MessageDelta))
        self.assertEqual(delta.stop_reason, STOP_REFUSAL)
        assert delta.terminal is not None
        self.assertEqual(delta.terminal.category, "refusal")
        self.assertEqual(delta.terminal.native, "refusal")

    def test_refusal_stream_default_projection(self):
        decoder = StreamDecoder()
        out = _feed(decoder, _refusal_stream())
        delta = next(e for e in out if isinstance(e, MessageDelta))
        self.assertEqual(delta.stop_reason, STOP_END_TURN)
        self.assertIsNone(delta.terminal)


class StreamEncodeTerminalFactsTest(unittest.TestCase):
    def _started(self, *, terminal_facts):
        enc = StreamEncoder(terminal_facts=terminal_facts)
        enc.apply(MessageStart(id="r", model="m"))
        return enc

    def test_failed_writes_response_failed(self):
        enc = self._started(terminal_facts=True)
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("failed")))
        self.assertEqual(out[-1]["type"], "response.failed")
        self.assertEqual(out[-1]["response"]["status"], "failed")
        self.assertEqual(losses, [])
        events, _ = enc.apply(MessageDone())
        self.assertEqual(events, [])

    def test_cancelled_consumes_delta_with_one_loss(self):
        enc = self._started(terminal_facts=True)
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("cancelled")))
        self.assertEqual(out, [])
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "response.status")
        # MessageDone closes silently after a permanently refused delta.
        self.assertEqual(enc.apply(MessageDone())[0], [])

    def test_default_encoder_ignores_companion(self):
        enc = self._started(terminal_facts=False)
        out, losses = enc.apply(
            MessageDelta(stop_reason=STOP_END_TURN, usage=Usage(), terminal=Terminal("cancelled"))
        )
        self.assertEqual(out[-1]["type"], "response.completed")
        self.assertEqual(losses, [])

    def test_requires_action_without_call_rejected_then_retried(self):
        enc = self._started(terminal_facts=True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action", "completed")))
        # Retry with a completed delta succeeds.
        out, _ = enc.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=Usage(), terminal=Terminal("completed")))
        self.assertEqual(out[-1]["type"], "response.completed")

    def test_requires_action_with_retained_call(self):
        enc = self._started(terminal_facts=True)
        enc.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{}")))
        enc.apply(ContentBlockStop(index=0))
        out, _ = enc.apply(
            MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage(), terminal=Terminal("requires_action", "completed"))
        )
        self.assertEqual(out[-1]["type"], "response.completed")

    def test_permanent_refusal_negative_usage_rejected_then_retried(self):
        enc = self._started(terminal_facts=True)
        with self.assertRaises(ValueError):
            enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(input_tokens=-1), terminal=Terminal("cancelled")))
        out, losses = enc.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(), terminal=Terminal("cancelled")))
        self.assertEqual(out, [])
        self.assertEqual(len(losses), 1)


if __name__ == "__main__":
    unittest.main()


class EncodeResponsesUsageTest(unittest.TestCase):
    def test_explicit_encode_rejects_invalid_usage(self):
        resp = Response(
            id="r", model="m", content=[TextBlock(text="hi")],
            stop_reason=STOP_END_TURN, usage=Usage(input_tokens=-1),
        )
        with self.assertRaises(ValueError):
            encode_response_with_terminal(resp, Terminal("completed"))


class ResponsesTerminalFieldTypeTest(unittest.TestCase):
    def test_malformed_terminal_members_are_structural(self):
        cases = [
            {"id": "r", "object": "response", "status": 42, "model": "m", "output": []},
            {"id": "r", "object": "response", "status": "completed", "error": "bad",
             "model": "m", "output": []},
            {"id": "r", "object": "response", "status": "incomplete",
             "incomplete_details": {"reason": 2}, "model": "m", "output": []},
            {"id": "r", "object": "response", "status": "completed",
             "error": {"code": 5}, "model": "m", "output": []},
        ]
        for wire in cases:
            with self.subTest(wire=wire):
                with self.assertRaises(ValueError):
                    decode_response(wire)
                with self.assertRaises(ValueError):
                    decode_response_with_terminal(wire)

    def test_stream_malformed_status_rejected_then_retried(self):
        dec = StreamDecoder(terminal_facts=True)
        dec.feed({"type": "response.created", "response": {
            "id": "r", "model": "m", "status": "in_progress", "output": [],
        }})
        before = len(dec.losses())
        with self.assertRaises(ValueError):
            dec.feed({"type": "response.completed", "response": {
                "id": "r", "object": "response", "status": 42, "model": "m", "output": [],
            }})
        self.assertEqual(len(dec.losses()), before)
        self.assertIsNone(dec.terminal)
        out = dec.feed({"type": "response.completed", "response": {
            "id": "r", "object": "response", "status": "completed", "model": "m", "output": [],
        }})
        delta = next(e for e in out if isinstance(e, MessageDelta))
        self.assertEqual(delta.stop_reason, STOP_END_TURN)
        self.assertIsNotNone(delta.terminal)
        dec.flush()
