"""Streaming unit tests beyond golden vectors: lifecycle order, error paths, and grammar constraints."""

import json
import unittest

from oxa.anthropic.messages import (
    StreamDecoder as AnthropicStreamDecoder,
)
from oxa.anthropic.messages import (
    StreamEncoder as AnthropicStreamEncoder,
)
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_END_TURN,
    STOP_TOOL_USE,
    ApplyPatchCreateFileOperation,
    ApplyPatchToolUseBlock,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    CustomToolInputDelta,
    CustomToolUseBlock,
    MessageDelta,
    MessageDone,
    MessageStart,
    Usage,
)
from oxa.openai.chatcompletions import (
    StreamDecoder as ChatCompletionsStreamDecoder,
)
from oxa.openai.chatcompletions import (
    StreamEncoder as ChatCompletionsStreamEncoder,
)
from oxa.openai.responses import (
    StreamDecoder as ResponsesStreamDecoder,
)
from oxa.openai.responses import (
    StreamEncoder as ResponsesStreamEncoder,
)


class StreamUnitTests(unittest.TestCase):
    def _responses_custom_open(self) -> ResponsesStreamDecoder:
        dec = ResponsesStreamDecoder()
        dec.feed({"type": "response.created", "response": {"id": "r", "model": "m"}})
        dec.feed({"type": "response.output_item.added", "output_index": 0, "item": {"type": "custom_tool_call", "id": "ctc_0", "call_id": "c", "name": "exec", "input": ""}})
        return dec

    def test_responses_custom_done_snapshots_do_not_duplicate_deltas(self) -> None:
        dec = self._responses_custom_open()
        dec.feed({"type": "response.custom_tool_call_input.delta", "item_id": "ctc_0", "output_index": 0, "delta": "raw"})
        dec.feed({"type": "response.custom_tool_call_input.done", "item_id": "ctc_0", "output_index": 0, "input": "raw"})
        dec.feed({"type": "response.custom_tool_call_input.done", "item_id": "ctc_0", "output_index": 0, "input": "raw"})
        events = dec.feed({"type": "response.output_item.done", "output_index": 0, "item": {"type": "custom_tool_call", "id": "ctc_0", "call_id": "c", "name": "exec", "input": "raw"}})
        self.assertEqual(len(events), 3)
        self.assertIsInstance(events[0].block, CustomToolUseBlock)
        self.assertEqual(events[1].delta, CustomToolInputDelta(text="raw"))

    def test_responses_custom_snapshot_conflicts_and_missing_fields_fail(self) -> None:
        dec = self._responses_custom_open()
        with self.assertRaises(ValueError):
            dec.feed({"type": "response.custom_tool_call_input.delta", "item_id": "ctc_0", "output_index": 0})
        with self.assertRaises(ValueError):
            dec.feed({"type": "response.custom_tool_call_input.delta", "item_id": "ctc_0", "output_index": 0, "delta": None})
        dec.feed({"type": "response.custom_tool_call_input.delta", "item_id": "ctc_0", "output_index": 0, "delta": ""})
        dec.feed({"type": "response.custom_tool_call_input.done", "item_id": "ctc_0", "output_index": 0, "input": ""})
        with self.assertRaises(ValueError):
            dec.feed({"type": "response.custom_tool_call_input.done", "item_id": "ctc_0", "output_index": 0, "input": "x"})

    def test_responses_custom_item_requires_added_input_and_done_snapshot(self) -> None:
        dec = ResponsesStreamDecoder()
        dec.feed({"type": "response.created", "response": {"id": "r", "model": "m"}})
        with self.assertRaises(ValueError):
            dec.feed({"type": "response.output_item.added", "output_index": 0, "item": {"type": "custom_tool_call", "id": "ctc_0", "call_id": "c", "name": "exec"}})
        dec = self._responses_custom_open()
        events = dec.feed({"type": "response.output_item.done", "output_index": 0, "item": {"type": "custom_tool_call", "id": "ctc_0", "call_id": "c", "name": "exec", "input": ""}})
        self.assertEqual(events[1].delta, CustomToolInputDelta(text=""))

    def test_unsupported_stream_encoders_absorb_apply_patch_and_degrade_stop(self) -> None:
        stream = [
            MessageStart(id="r", model="m"),
            ContentBlockStart(
                index=0,
                block=ApplyPatchToolUseBlock(
                    id="p",
                    status="in_progress",
                    operation=ApplyPatchCreateFileOperation(path="a.txt", diff=""),
                ),
            ),
            ContentBlockStop(index=0),
            MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage()),
            MessageDone(),
        ]
        for encoder, terminal in ((ChatCompletionsStreamEncoder(), "stop"), (AnthropicStreamEncoder(), "end_turn")):
            wire, losses = [], []
            for event in stream:
                emitted, event_losses = encoder.apply(event)
                wire.extend(emitted)
                losses.extend(event_losses)
            self.assertEqual(sum(l.reason == LOSS_UNSUPPORTED_SEMANTIC for l in losses), 1)
            self.assertEqual(sum(l.reason == LOSS_DEGRADED for l in losses), 1)
            if terminal == "stop":
                self.assertEqual(wire[-1]["choices"][0]["finish_reason"], "stop")
            else:
                self.assertEqual(wire[-2]["delta"]["stop_reason"], "end_turn")

    def test_supported_stream_encoders_emit_custom_tool_calls(self) -> None:
        stream = [
            MessageStart(id="r", model="m"),
            ContentBlockStart(index=0, block=CustomToolUseBlock(id="c", name="exec", input="raw")),
            ContentBlockDelta(index=0, delta=CustomToolInputDelta(text="raw")),
            ContentBlockStop(index=0),
            MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage()),
            MessageDone(),
        ]
        for encoder in (ChatCompletionsStreamEncoder(), AnthropicStreamEncoder()):
            wire, losses = [], []
            for event in stream:
                emitted, event_losses = encoder.apply(event)
                wire.extend(emitted)
                losses.extend(event_losses)
            self.assertEqual(len(losses), 0)
            self.assertTrue(len(wire) > 0)

    def test_anthropic_custom_tool_multi_fragment_stream(self) -> None:
        stream = [
            MessageStart(id="r", model="m"),
            ContentBlockStart(index=0, block=CustomToolUseBlock(id="c", name="exec", input="ab")),
            ContentBlockDelta(index=0, delta=CustomToolInputDelta(text="a")),
            ContentBlockDelta(index=0, delta=CustomToolInputDelta(text="b")),
            ContentBlockStop(index=0),
            MessageDelta(stop_reason=STOP_TOOL_USE, usage=Usage()),
            MessageDone(),
        ]
        encoder = AnthropicStreamEncoder()
        wire, losses = [], []
        for event in stream:
            emitted, event_losses = encoder.apply(event)
            wire.extend(emitted)
            losses.extend(event_losses)
        self.assertEqual(len(losses), 0)
        joined = "".join(w["delta"]["partial_json"] for w in wire if w.get("type") == "content_block_delta" and "delta" in w)
        parsed = json.loads(joined)
        self.assertEqual(parsed, {"input": "ab"})

    def test_chatcompletions_decoder_flush_twice_is_error(self) -> None:
        dec = ChatCompletionsStreamDecoder()
        dec.feed(
            {
                "id": "c1",
                "model": "m",
                "choices": [{"index": 0, "delta": {"content": "hi"}, "finish_reason": "stop"}],
            }
        )
        dec.flush()
        with self.assertRaises(ValueError) as cm:
            dec.flush()
        self.assertIn("flushed twice", str(cm.exception))

    def test_chatcompletions_rejects_duplicate_object_keys(self) -> None:
        for raw in (
            '{"choices":[{"delta":{"content":"a"},"delta":{"role":null},"finish_reason":"stop"}]}',
            '{"choices":[{"delta":{"content":"a"},"finish_reason":"stop"}],'
            '"choices":[{"delta":{"content":"b"},"finish_reason":"stop"}]}',
        ):
            with self.subTest(raw=raw), self.assertRaisesRegex(ValueError, "duplicate object key"):
                ChatCompletionsStreamDecoder().feed_json(raw)

    def test_chatcompletions_rejects_conflicting_tool_type(self) -> None:
        dec = ChatCompletionsStreamDecoder()
        dec.feed({"id": "m", "model": "model", "choices": [{"index": 0, "delta": {"tool_calls": [
            {"index": 0, "id": "c", "type": "function", "function": {"name": "f", "arguments": "{}"}},
        ]}}]})
        with self.assertRaisesRegex(ValueError, "conflicting tool types"):
            dec.feed({"id": "m", "model": "model", "choices": [{"index": 0, "delta": {"tool_calls": [
                {"index": 0, "type": "custom", "custom": {"name": "other", "input": "raw"}},
            ]}}]})

    def test_chatcompletions_rejects_invalid_tool_indexes_before_lookup(self) -> None:
        dec = ChatCompletionsStreamDecoder()
        dec.feed({"id": "m", "model": "m", "choices": [{"delta": {"tool_calls": [
            {"index": 0, "id": "c", "type": "function", "function": {"name": "f", "arguments": "{}"}},
        ]}}]})
        for invalid in ("0", -1, False, 2):
            with self.subTest(index=invalid), self.assertRaisesRegex(ValueError, "tool_calls index"):
                dec.feed({"id": "m", "model": "m", "choices": [{"delta": {"tool_calls": [
                    {"index": invalid, "type": "vendor_tool"},
                ]}}]})
        self.assertEqual(dec.losses(), [])

    def test_chatcompletions_conflicting_role_is_rejected(self) -> None:
        dec = ChatCompletionsStreamDecoder()
        dec.feed(
            {
                "id": "c1",
                "model": "m",
                "choices": [{"index": 0, "delta": {"role": "assistant"}, "finish_reason": None}],
            }
        )
        with self.assertRaises(ValueError) as cm:
            dec.feed(
                {
                    "id": "c1",
                    "model": "m",
                    "choices": [{"index": 0, "delta": {"role": "user"}, "finish_reason": "stop"}],
                }
            )
        self.assertIn("already started", str(cm.exception))

    def test_chatcompletions_late_role_after_content_only_start_is_rejected(self) -> None:
        dec = ChatCompletionsStreamDecoder()
        dec.feed(
            {
                "id": "c1",
                "model": "m",
                "choices": [{"index": 0, "delta": {"content": "hi"}, "finish_reason": None}],
            }
        )
        with self.assertRaises(ValueError):
            dec.feed(
                {
                    "id": "c1",
                    "model": "m",
                    "choices": [{"index": 0, "delta": {"role": "assistant"}, "finish_reason": "stop"}],
                }
            )

    def test_chatcompletions_repeated_role_is_tolerated(self) -> None:
        dec = ChatCompletionsStreamDecoder()
        dec.feed(
            {
                "id": "c1",
                "model": "m",
                "choices": [{"index": 0, "delta": {"role": "assistant"}, "finish_reason": None}],
            }
        )
        dec.feed(
            {
                "id": "c1",
                "model": "m",
                "choices": [{"index": 0, "delta": {"role": "assistant", "content": ""}, "finish_reason": "stop"}],
            }
        )
        dec.flush()

    def test_anthropic_decoder_feed_after_stop_is_error(self) -> None:
        dec = AnthropicStreamDecoder()
        dec.feed({"type": "message_start", "message": {"id": "m1", "model": "m"}})
        dec.feed(
            {
                "type": "content_block_start",
                "index": 0,
                "content_block": {"type": "text", "text": ""},
            }
        )
        dec.feed({"type": "content_block_stop", "index": 0})
        dec.feed(
            {
                "type": "message_delta",
                "delta": {"stop_reason": "end_turn"},
                "usage": {"output_tokens": 1},
            }
        )
        dec.feed({"type": "message_stop"})
        with self.assertRaises(ValueError) as cm:
            dec.feed({"type": "message_stop"})
        self.assertIn("after message_stop", str(cm.exception))

    def _responses_skipped_part_open(self) -> ResponsesStreamDecoder:
        dec = ResponsesStreamDecoder()
        dec.feed(
            {
                "type": "response.created",
                "response": {
                    "id": "r1",
                    "object": "response",
                    "status": "in_progress",
                    "model": "m",
                    "output": [],
                },
            }
        )
        dec.feed(
            {
                "type": "response.output_item.added",
                "output_index": 0,
                "item": {
                    "type": "message",
                    "id": "i1",
                    "role": "assistant",
                    "status": "in_progress",
                    "content": [],
                },
            }
        )
        dec.feed(
            {
                "type": "response.content_part.added",
                "item_id": "i1",
                "output_index": 0,
                "content_index": 0,
                "part": {"type": "output_image"},
            }
        )
        return dec

    def test_responses_unknown_descendant_of_skipped_part_is_absorbed(self) -> None:
        dec = self._responses_skipped_part_open()
        events = dec.feed(
            {
                "type": "response.output_image.delta",
                "item_id": "i1",
                "output_index": 0,
                "content_index": 0,
                "delta": "x",
            }
        )
        self.assertEqual(events, [])
        self.assertEqual(len(dec.losses()), 1)
        self.assertEqual(dec.losses()[0].path, "output[0].content[0]")
        self.assertEqual(dec.losses()[0].reason, "unsupported-semantic")

    def test_responses_unknown_descendant_with_wrong_item_is_error(self) -> None:
        dec = self._responses_skipped_part_open()
        with self.assertRaises(ValueError) as cm:
            dec.feed(
                {
                    "type": "response.output_image.delta",
                    "item_id": "other",
                    "output_index": 0,
                    "content_index": 0,
                    "delta": "x",
                }
            )
        self.assertIn("does not match", str(cm.exception))
        self.assertEqual(len(dec.losses()), 1)

    def test_responses_identity_less_unknown_event_records_one_loss(self) -> None:
        dec = ResponsesStreamDecoder()
        dec.feed(
            {
                "type": "response.created",
                "response": {
                    "id": "r1",
                    "object": "response",
                    "status": "in_progress",
                    "model": "m",
                    "output": [],
                },
            }
        )
        events = dec.feed({"type": "response.weird_event"})
        self.assertEqual(events, [])
        self.assertEqual(len(dec.losses()), 1)
        self.assertEqual(dec.losses()[0].path, "type")

    def test_responses_decoder_unstarted_event_is_error(self) -> None:
        dec = ResponsesStreamDecoder()
        with self.assertRaises(ValueError) as cm:
            dec.feed(
                {
                    "type": "response.output_item.added",
                    "output_index": 0,
                    "item": {"type": "message"},
                }
            )
        self.assertIn("before response.created", str(cm.exception))

    def test_responses_encoder_apply_after_termination_is_error(self) -> None:
        enc = ResponsesStreamEncoder()
        enc.apply(MessageStart(id="r1", model="m"))
        enc.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=Usage()))
        enc.apply(MessageDone())
        with self.assertRaises(ValueError) as cm:
            enc.apply(MessageStart(id="r2", model="m"))
        self.assertIn("after stream termination", str(cm.exception))


if __name__ == "__main__":
    unittest.main()
