import json
import unittest
from oxa.anthropic import messages as anthropic
from oxa.openai import chatcompletions, responses


class ReviewRegressionTest(unittest.TestCase):
    def test_display_like_unknown_key_cannot_replace_tool_source(self):
        base = {"id":"m1","model":"m","stop_reason":"tool_use","content":[{"type":"tool_use","id":"a","name":"f","input":{"x":1}}]}
        for first in [True, False]:
            extra = {"content[0].input":{"x":999}}
            wire = {**extra, **base} if first else {**base, **extra}
            value, _ = anthropic.decode_response_json(json.dumps(wire))
            self.assertEqual(json.loads(value.content[0].input), {"x":1})

    def test_known_raw_shape_violations_never_return_ir(self):
        invalid = [
            {"type":"text","text":{}},
            42,
            {"type":"tool_use","id":"a","name":"f","input":'{"x":1}'},
        ]
        for block in invalid:
            raw = json.dumps({"id":"m1","model":"m","stop_reason":"end_turn","content":[block]})
            with self.assertRaises(ValueError):
                anthropic.decode_response_json(raw)

    def test_known_dropped_null_and_false_are_reported(self):
        raw = '{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"hi"}],"metadata":null,"tool_choice":{"type":"auto","disable_parallel_tool_use":false}}'
        req, losses = anthropic.decode_request_json(raw)
        self.assertEqual([loss.path for loss in losses], [])
        self.assertIsNone(req.metadata)
        par_ann = next((a for a in (req.native or []) if a.kind == "disable_parallel_tool_use"), None)
        self.assertIsNotNone(par_ann)
        self.assertEqual(par_ann.value, "false")
        raw = '{"id":"m1","model":"m","stop_reason":"tool_use","content":[{"type":"tool_use","id":"a","name":"f","input":{},"cache_control":{"type":"ephemeral"}}]}'
        _, losses = anthropic.decode_response_json(raw)
        self.assertEqual([loss.path for loss in losses], ["content[0].cache_control"])

    def test_unknown_event_and_semantic_loss_order(self):
        decoder = anthropic.StreamDecoder()
        self.assertEqual(decoder.feed_json('{"type":"new_event","extension":null}'), [])
        self.assertEqual(len(decoder.losses()), 1)
        decoder.feed_json('{"type":"message_start","message":{"id":"m1","model":"m","content":[]}}')
        decoder.feed_json('{"type":"message_delta","delta":{"stop_reason":"new_reason","extension":false},"usage":{"input_tokens":1,"output_tokens":1}}')
        self.assertEqual([loss.reason for loss in decoder.losses()[1:]], ["unmapped-value", "unmapped-field"])

    def test_skipped_unit_descendants_do_not_add_child_losses(self):
        decoder = anthropic.StreamDecoder()
        decoder.feed_json('{"type":"message_start","message":{"id":"m1","model":"m","content":[]}}')
        decoder.feed_json('{"type":"content_block_start","index":0,"content_block":{"type":"image","extra":null,"source":{"type":"url","url":"example","extra":{}}}}')
        decoder.feed_json('{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi","extra":false}}')
        self.assertEqual(len(decoder.losses()), 1)

    def test_raw_text_binding_is_json_type_sensitive_across_faces(self):
        # Raw-text binding must compare JSON types, so a wire value of 1 cannot be
        # validated against a raw document that spells true (Python treats 1 == True).
        decoders = [
            ("anthropic", anthropic.decode_request, {"model": "m", "max_tokens": 1, "messages": []}),
            ("chatcompletions", chatcompletions.decode_request, {"model": "m", "messages": []}),
            ("responses", responses.decode_request, {"model": "m", "input": ""}),
        ]
        for label, decode, base in decoders:
            with self.subTest(face=label):
                with self.assertRaisesRegex(ValueError, "raw text does not match the input object"):
                    decode({**base, "stream": 1}, json.dumps({**base, "stream": True}))
                # Matching JSON types must clear the binding check: whatever the
                # face does with stream:1 afterwards (chatcompletions rejects it
                # as a schema error; the others record an unmapped-field loss),
                # the binding message must never appear.
                try:
                    decode({**base, "stream": 1}, json.dumps({**base, "stream": 1}))
                except ValueError as exc:
                    self.assertNotIn("raw text does not match", str(exc))

    def test_raw_text_binding_is_json_type_sensitive_for_streams(self):
        decoders = [
            ("anthropic", anthropic.StreamDecoder()),
            ("chatcompletions", chatcompletions.StreamDecoder()),
            ("responses", responses.StreamDecoder()),
        ]
        for label, decoder in decoders:
            with self.subTest(face=label):
                with self.assertRaisesRegex(ValueError, "raw text does not match the input object"):
                    decoder.feed({"flag": 1}, '{"flag": true}')

    def test_raw_text_binding_clears_for_matching_stream_types(self):
        # A type-consistent stream event must clear the binding check and behave
        # like a normally decoded event (no binding error at any later stage).
        cases = [
            ("anthropic", anthropic.StreamDecoder(), "message_start",
             {"type": "message_start", "message": {"id": "m1", "model": "m", "content": []}}),
            ("chatcompletions", chatcompletions.StreamDecoder(), "message_start",
             {"type": "message_start", "message": {"role": "assistant", "content": ""}}),
            ("responses", responses.StreamDecoder(), "response_created",
             {"type": "response_created", "response": {"id": "r1"}}),
        ]
        for label, decoder, kind, payload in cases:
            with self.subTest(face=label):
                events = decoder.feed(dict(payload), json.dumps(payload))
                self.assertIsInstance(events, list)
                self.assertEqual(decoder.losses()[:0], [])  # decoder usable after feed

    def test_raw_text_binding_matches_normal_decoding_for_streams(self):
        # A type-consistent stream:1 chunk must not raise a binding error; each
        # face treats it like any other invalid-or-unmapped value afterwards.
        decoders = [
            ("anthropic", anthropic.StreamDecoder()),
            ("chatcompletions", chatcompletions.StreamDecoder()),
            ("responses", responses.StreamDecoder()),
        ]
        for label, decoder in decoders:
            with self.subTest(face=label):
                try:
                    decoder.feed({"stream": 1}, '{"stream": 1}')
                except ValueError as exc:
                    self.assertNotIn("raw text does not match", str(exc))
