"""Cross-face terminal companion conversions through the IR (spec/22)."""

import unittest

from oxa.ir import MessageDelta
from oxa.google.interactions import (
    StreamDecoder as InteractionsDecoder,
    StreamEncoder as InteractionsEncoder,
    decode_response_with_terminal as interactions_decode,
    encode_response_with_terminal as interactions_encode,
)
from oxa.openai.chatcompletions import encode_response_with_terminal as chat_encode
from oxa.openai.responses import (
    StreamDecoder as ResponsesDecoder,
    StreamEncoder as ResponsesEncoder,
    decode_response_with_terminal as responses_decode,
    encode_response_with_terminal as responses_encode,
)


def _created():
    return {"event_type": "interaction.created", "interaction": {"id": "i", "model": "m", "status": "in_progress"}}


def _completed(status):
    return {"event_type": "interaction.completed", "interaction": {"id": "i", "model": "m", "status": status}}


def _refusal_stream():
    part = {"type": "refusal", "refusal": "no"}
    return [
        {"type": "response.created", "response": {"id": "r", "object": "response", "status": "in_progress", "model": "m", "output": []}},
        {"type": "response.output_item.added", "output_index": 0, "item": {"type": "message", "id": "msg_1", "role": "assistant", "status": "in_progress", "content": []}},
        {"type": "response.content_part.added", "output_index": 0, "item_id": "msg_1", "content_index": 0, "part": part},
        {"type": "response.content_part.done", "output_index": 0, "item_id": "msg_1", "content_index": 0, "part": part},
        {"type": "response.output_item.done", "output_index": 0, "item": {"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": [part]}},
        {"type": "response.completed", "response": {"id": "r", "object": "response", "status": "completed", "model": "m", "output": [{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": [part]}]}},
    ]


class CrossFaceTerminalTest(unittest.TestCase):
    def test_interactions_failed_stream_to_responses(self):
        dec = InteractionsDecoder(terminal_facts=True)
        events = dec.feed(_created()) + dec.feed(_completed("failed"))
        enc = ResponsesEncoder(terminal_facts=True)
        out = []
        for ev in events:
            out.extend(enc.apply(ev)[0])
        self.assertEqual(out[-1]["type"], "response.failed")

    def test_interactions_cancelled_stream_to_responses_refused(self):
        dec = InteractionsDecoder(terminal_facts=True)
        events = dec.feed(_created()) + dec.feed(_completed("cancelled"))
        enc = ResponsesEncoder(terminal_facts=True)
        out, losses = [], []
        for ev in events:
            chunks, l = enc.apply(ev)
            out.extend(chunks)
            losses.extend(l)
        self.assertFalse(any(e.get("type") == "response.completed" for e in out))
        self.assertTrue(any(l.path == "response.status" for l in losses))

    def test_responses_refusal_stream_to_interactions_refused(self):
        dec = ResponsesDecoder(terminal_facts=True)
        events = []
        for ev in _refusal_stream():
            events.extend(dec.feed(ev))
        enc = InteractionsEncoder(terminal_facts=True)
        out, losses = [], []
        for ev in events:
            chunks, l = enc.apply(ev)
            out.extend(chunks)
            losses.extend(l)
        self.assertFalse(any(e.get("event_type") == "interaction.completed" for e in out))
        self.assertTrue(any(l.path == "response.status" for l in losses))

    def test_interactions_failed_nonstream_to_responses(self):
        resp, terminal, _ = interactions_decode({"id": "i", "model": "m", "status": "failed", "steps": []})
        assert terminal is not None
        out, _ = responses_encode(resp, terminal)
        assert out is not None
        self.assertEqual(out["status"], "failed")

    def test_responses_failed_to_interactions(self):
        resp, terminal, _ = responses_decode({"id": "r", "object": "response", "status": "failed", "model": "m", "output": []})
        assert terminal is not None
        out, _ = interactions_encode(resp, terminal)
        assert out is not None
        self.assertEqual(out["status"], "failed")

    def test_interactions_budget_exceeded_to_chat_refused(self):
        resp, terminal, _ = interactions_decode({"id": "i", "model": "m", "status": "budget_exceeded", "steps": []})
        assert terminal is not None
        out, losses = chat_encode(resp, terminal)
        self.assertIsNone(out)
        self.assertEqual(losses[0].path, "response.status")

    def test_responses_refusal_to_interactions_refused(self):
        wire = {"id": "r", "object": "response", "status": "completed", "model": "m",
                "output": [{"type": "message", "content": [{"type": "refusal", "refusal": "no"}]}]}
        resp, terminal, _ = responses_decode(wire)
        assert terminal is not None
        out, losses = interactions_encode(resp, terminal)
        self.assertIsNone(out)
        self.assertEqual(losses[0].path, "response.status")

    def test_responses_incomplete_same_face(self):
        wire = {"id": "r", "object": "response", "status": "incomplete", "model": "m", "output": [],
                "incomplete_details": {"reason": "max_output_tokens"}}
        resp, terminal, _ = responses_decode(wire)
        assert terminal is not None
        out, _ = responses_encode(resp, terminal)
        assert out is not None
        self.assertEqual(out["status"], "incomplete")
        self.assertEqual(out["incomplete_details"], {"reason": "max_output_tokens"})

    def test_interactions_unknown_status_has_no_companion(self):
        _, terminal, losses = interactions_decode({"id": "i", "model": "m", "status": "future", "steps": []})
        self.assertIsNone(terminal)
        self.assertTrue(any(l.reason == "unmapped-value" for l in losses))


if __name__ == "__main__":
    unittest.main()
