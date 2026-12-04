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

    def test_type_consistent_stream_flag_reaches_the_face_decoder(self):
        # With matching JSON types the binding check is transparent, so each
        # face sees the value and applies its own rule. The expected outcome per
        # face is pinned so a skipped or mis-firing binding check both fail.
        text = [{"role": "user", "content": "hi"}]
        cases = [
            # label, module, base request, behaviour for stream: 1
            ("anthropic", anthropic, {"model": "m", "max_tokens": 1, "messages": text}, "loss"),
            ("chatcompletions", chatcompletions, {"model": "m", "messages": text}, "schema error"),
            ("responses", responses, {"model": "m", "input": "hi"}, "loss"),
        ]
        for label, module, base, behaviour in cases:
            with self.subTest(face=label, stream=1):
                wire = {**base, "stream": 1}
                if behaviour == "schema error":
                    # Chat Completions validates stream as a boolean: the face's
                    # own message, never the binding one.
                    with self.assertRaisesRegex(ValueError, "^chatcompletions: stream must be a boolean"):
                        module.decode_request(wire, json.dumps(wire))
                else:
                    _, losses = module.decode_request(wire, json.dumps(wire))
                    self.assertIn(("stream", "stream", "unmapped-field"), [
                        (loss.path, loss.field, loss.reason) for loss in losses
                    ])
            # stream: true is a well-formed value on every face.
            with self.subTest(face=label, stream=True):
                wire = {**base, "stream": True}
                module.decode_request(wire, json.dumps(wire))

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

    # Native first events, one per face, taken from the golden stream vectors.
    _FIRST_EVENTS = [
        (
            "anthropic",
            '{"type":"message_start","message":{"id":"m1","model":"m","content":[]}}',
        ),
        (
            "chatcompletions",
            '{"id":"chatcmpl-1","object":"chat.completion.chunk","created":0,"model":"m",'
            '"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}',
        ),
        (
            "responses",
            '{"type":"response.created","response":{"id":"resp_1","object":"response",'
            '"status":"in_progress","model":"m","output":[]}}',
        ),
    ]

    @staticmethod
    def _decode_event(module, payload):
        """Feeds payload to a fresh decoder twice: with its raw text bound and
        unbound. Returns (bound_events, bound_losses, unbound_events, unbound_losses)."""
        bound = module.StreamDecoder()
        bound_events = bound.feed(json.loads(payload), payload)
        unbound = module.StreamDecoder()
        unbound_events = unbound.feed(json.loads(payload))
        return (
            bound_events,
            [(loss.path, loss.field, loss.reason) for loss in bound.losses()],
            unbound_events,
            [(loss.path, loss.field, loss.reason) for loss in unbound.losses()],
        )

    def test_raw_text_binding_clears_for_real_stream_events(self):
        # A type-consistent raw binding must be transparent: binding the raw
        # text of a real first event yields exactly what the unbound call yields.
        modules = {
            "anthropic": anthropic,
            "chatcompletions": chatcompletions,
            "responses": responses,
        }
        for label, payload in self._FIRST_EVENTS:
            with self.subTest(face=label):
                module = modules[label]
                bound_events, bound_losses, unbound_events, unbound_losses = (
                    self._decode_event(module, payload)
                )
                # The event really decodes: a stream opens with an IR event.
                self.assertTrue(bound_events, "first event must produce an IR event")
                self.assertEqual(
                    [type(event) for event in bound_events],
                    [type(event) for event in unbound_events],
                )
                self.assertEqual(bound_events, unbound_events)
                self.assertEqual(bound_losses, unbound_losses)

    def test_unbound_stream_event_shares_the_binding_type_check(self):
        # The same check must guard every JSON type, not just booleans: a wire
        # value may never be validated against raw text spelling another type.
        modules = {
            "anthropic": anthropic,
            "chatcompletions": chatcompletions,
            "responses": responses,
        }
        mismatches = [
            ("string vs number", {"id": 1}, '{"id":"1"}'),
            ("null vs false", {"id": False}, '{"id":null}'),
            ("object vs array", {"id": []}, '{"id":{}}'),
        ]
        for label, module in modules.items():
            for name, wire, raw in mismatches:
                with self.subTest(face=label, case=name):
                    with self.assertRaisesRegex(
                        ValueError, "raw text does not match the input object"
                    ):
                        module.StreamDecoder().feed(wire, raw)
