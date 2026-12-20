"""Runs the shared Interactions vectors against the Python implementation."""

import json
import unittest

from oxa.google import interactions
from oxa.google.interactions import (
    StreamDecoder,
    StreamEncoder,
    decode_request,
    decode_response,
    encode_request,
    encode_request_json,
    encode_response,
)
from oxa.ir import (
    AudioBlock,
    AudioSource,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    ImageBlock,
    InputJsonDelta,
    Message,
    MessageDelta,
    MessageDone,
    MessageStart,
    Request,
    TextBlock,
    TextDelta,
    ThinkingBlock,
    ToolResultBlock,
    ToolUseBlock,
    Usage,
)
from oxa.vectest import find_repo_root, load_vectors, run_nonstream_vector


class InteractionsVectorsTest(unittest.TestCase):
    def test_function_arguments_preserve_source_json_in_request_and_response(self) -> None:
        arguments = '{ "city": "P\\u0061ris", "n": 1e+01 }'
        call = '{"type":"function_call","id":"c1","name":"weather","arguments":' + arguments + '}'
        request_raw = (
            '{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},' + call
            + ',{"type":"function_result","call_id":"c1","result":"ok"}]}'
        )
        response_raw = (
            '{"id":"r","model":"m","status":"requires_action","steps":[' + call + ']}'
        )
        request, request_losses = decode_request(json.loads(request_raw), request_raw)
        response, response_losses = decode_response(json.loads(response_raw), response_raw)
        self.assertEqual(request.messages[1].content[0].input, arguments)
        self.assertEqual(response.content[0].input, arguments)
        self.assertEqual(request_losses + response_losses, [])

    def test_json_encoders_preserve_function_argument_bytes(self) -> None:
        arguments = '{ "city": "P\\u0061ris", "n": 1e+01 }'
        call = '{"type":"function_call","id":"c1","name":"weather","arguments":' + arguments + '}'
        request_raw = '{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},' + call + ',{"type":"function_result","call_id":"c1","result":"ok"}]}'
        response_raw = '{"id":"r","model":"m","status":"requires_action","steps":[' + call + ']}'
        request, _ = decode_request(json.loads(request_raw), request_raw)
        response, _ = decode_response(json.loads(response_raw), response_raw)
        encode_req = getattr(interactions, "encode_request_json", None)
        encode_resp = getattr(interactions, "encode_response_json", None)
        self.assertTrue(callable(encode_req))
        self.assertTrue(callable(encode_resp))
        self.assertIn(arguments, encode_req(request)[0])
        self.assertIn(arguments, encode_resp(response)[0])

    def test_tool_requires_parameters_and_generation_config_is_an_object(self) -> None:
        with self.assertRaises(interactions.InteractionsError):
            decode_request(
                {"model": "m", "input": "hi", "tools": [{"type": "function", "name": "f"}]}
            )
        with self.assertRaises(interactions.InteractionsError):
            decode_request({"model": "m", "input": "hi", "generation_config": "x"})

    def test_parsed_object_without_source_reports_degraded_arguments(self) -> None:
        request, losses = decode_request(
            {
                "model": "m",
                "input": [
                    {"type": "user_input", "content": [{"type": "text", "text": "hi"}]},
                    {"type": "function_call", "id": "c1", "name": "f", "arguments": {"a": 1}},
                    {"type": "function_result", "call_id": "c1", "result": "ok"},
                ],
            }
        )
        self.assertEqual(request.messages[1].content[0].input, '{"a":1}')
        self.assertIn(("input[1]", "arguments", "degraded"), [(loss.path, loss.field, loss.reason) for loss in losses])

    def test_named_tool_choice_reports_a_loss_and_empty_thought_is_an_error(self) -> None:
        from oxa.ir import Message, Request, ToolChoice

        request, losses = encode_request(
            Request(
                model="m",
                messages=[Message("user", [TextBlock(text="hi")])],
                tool_choice=ToolChoice(mode="tool", name="f", tool_type="function"),
            )
        )
        self.assertNotIn("generation_config", request)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [("tool_choice", "tool_choice", "unmapped-field")],
        )
        with self.assertRaises(interactions.InteractionsError):
            encode_request(
                Request(
                    model="m",
                    messages=[Message("assistant", [ThinkingBlock(thinking="")])],
                )
            )

    def test_malformed_field_types_are_structural_errors(self) -> None:
        wire_cases = [
            {"model": "m", "input": "hi", "system_instruction": None},
            {"model": "m", "input": "hi", "tools": None},
            {"model": "m", "input": "hi", "tools": {}},
            {"model": "m", "input": "hi", "tools": [5]},
            {"model": "m", "input": "hi", "generation_config": None},
            {"model": "m", "input": "hi", "generation_config": {"temperature": "0.5"}},
            {"model": "m", "input": "hi", "generation_config": {"temperature": None}},
            {"model": "m", "input": "hi", "generation_config": {"top_p": True}},
            {"model": "m", "input": "hi", "generation_config": {"max_output_tokens": 1.7}},
            {"model": "m", "input": "hi", "generation_config": {"max_output_tokens": "64"}},
            {"model": "m", "input": "hi", "generation_config": {"stop_sequences": "END"}},
            {"model": "m", "input": "hi", "generation_config": {"stop_sequences": [5]}},
            {"model": "m", "input": "hi", "generation_config": {"stop_sequences": [None]}},
            {"model": "m", "input": [{"type": "text", "text": None}]},
            {"model": "m", "input": "hi", "generation_config": {"tool_choice": None}},
            {"model": "m", "input": "hi", "response_format": None},
            {"model": "m", "input": "hi", "response_format": {"type": "text", "mime_type": "application/json", "schema": None}},
            {"model": "m", "input": [{"type": "text"}]},
            {"model": "m", "input": [5]},
            {"model": "m", "input": [{"type": "thought", "summary": [5]}]},
            {"model": "m", "input": [{"type": "thought", "summary": [{"type": "text"}], "signature": 5}]},
            {"model": "m", "input": [{"type": "function_call", "id": "c", "name": "f", "arguments": {}}, {"type": "function_result", "call_id": "c", "result": "ok", "is_error": "false"}]},
            {"model": "m", "input": [{"type": "function_call", "id": "c", "name": "f", "arguments": {}}, {"type": "function_result", "call_id": "c", "result": "ok", "is_error": None}]},
            {"model": "m", "input": [{"type": "image", "mime_type": "image/png"}]},
            {"model": "m", "input": [{"type": "image", "mime_type": "image/png", "data": ""}]},
            {"model": "m", "input": [{"type": "image", "mime_type": "", "data": "QQ=="}]},
        ]
        for wire in wire_cases:
            with self.subTest(wire=wire):
                with self.assertRaises(interactions.InteractionsError):
                    decode_request(wire)
        response_cases = [
            {"id": "r", "model": "m", "status": "completed", "usage": [1, 2]},
            {"id": "r", "model": "m", "status": "completed", "usage": {"total_input_tokens": "3"}},
            {"id": "r", "model": "m", "status": "completed", "usage": {"total_output_tokens": 1.7}},
            {"id": "r", "model": "m", "status": "completed", "usage": None},
            {"id": "r", "model": "m", "status": "completed", "steps": [5]},
        ]
        for wire in response_cases:
            with self.subTest(wire=wire):
                with self.assertRaises(interactions.InteractionsError):
                    decode_response(wire)

    def test_encoder_validates_tools_tool_use_and_media(self) -> None:
        from oxa.ir import ImageBlock, Message, Request, Tool

        user = [Message("user", [TextBlock(text="hi")])]
        for request in (
            Request(model="m", messages=user, tools=[Tool(name="f")]),
            Request(model="m", messages=user, tools=[Tool(name="f", input_schema=[])]),
            Request(model="m", messages=user, tools=[Tool(name="", input_schema={})]),
            Request(model="m", messages=[Message("assistant", [ToolUseBlock(id="", name="", input="{}")])]),
        ):
            with self.subTest(request=request):
                with self.assertRaises(interactions.InteractionsError):
                    encode_request(request)

    def test_stream_decoder_requires_delta_fields_and_consistent_status(self) -> None:
        created = {"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}}
        completed = {"event_type": "interaction.completed", "interaction": {"status": "completed"}}
        stop = {"event_type": "step.stop", "index": 0}

        def start(kind: str, **extra: object) -> dict:
            return {"event_type": "step.start", "index": 0, "step": {"type": kind, **extra}}

        rejected = [
            [created, start("model_output"), {"event_type": "step.delta", "index": 0, "delta": {"type": "text"}}, stop, completed],
            [created, start("model_output"), {"event_type": "step.delta", "index": 0, "delta": {"type": "text", "text": None}}, stop, completed],
            [created, start("thought"), {"event_type": "step.delta", "index": 0, "delta": {"type": "thought_summary"}}, stop, completed],
            [created, start("function_call", id="c", name="f"), {"event_type": "step.delta", "index": 0, "delta": {"type": "arguments_delta", "arguments": None}}, stop, {"event_type": "interaction.completed", "interaction": {"status": "requires_action"}}],
            [created, start("model_output"), {"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature"}}, stop, completed],
            [created, {"event_type": "interaction.completed", "interaction": {"status": "completed", "usage": None}}],
            [created, start("model_output"), {"event_type": "step.delta", "index": 0, "delta": {"type": "text", "text": "a"}}, stop, {"event_type": "interaction.completed", "interaction": {"status": "requires_action"}}],
        ]
        for events in rejected:
            with self.subTest(events=events):
                decoder = StreamDecoder()
                with self.assertRaises(interactions.InteractionsStreamError):
                    for event in events:
                        decoder.feed(event)
                    decoder.flush()

        accepted = [
            [created, start("model_output"), {"event_type": "step.delta", "index": 0, "delta": {"type": "text", "text": "a"}}, stop, completed],
            [created, start("function_call", id="c", name="f"), stop, {"event_type": "interaction.completed", "interaction": {"status": "requires_action"}}],
        ]
        for events in accepted:
            with self.subTest(events=events):
                decoder = StreamDecoder()
                for event in events:
                    decoder.feed(event)
                decoder.flush()

    def test_stream_encoder_validates_identity_and_tool_blocks(self) -> None:
        start = MessageStart(id="i", model="m")
        cases = [
            [MessageStart(id="", model="m")],
            [MessageStart(id="i", model="")],
            [start, ContentBlockStart(index=0, block=ToolUseBlock(id="", name="f", input="{}"))],
            [start, ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="", input="{}"))],
            [start, ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="null"))],
            [start, ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{a:}"))],
        ]
        for events in cases:
            with self.subTest(events=events):
                encoder = StreamEncoder()
                with self.assertRaises(interactions.InteractionsStreamError):
                    for event in events:
                        encoder.apply(event)

    def test_stream_rejects_wrong_native_index_and_argument_mismatch(self) -> None:
        for kind in ("model_output", "google_search_call"):
            for event in ({"event_type": "step.stop", "index": 8}, {"event_type": "step.delta", "index": 8, "delta": {"type": "text", "text": "x"}}):
                decoder = StreamDecoder()
                decoder.feed({"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}})
                decoder.feed({"event_type": "step.start", "index": 0, "step": {"type": kind}})
                with self.assertRaises(interactions.InteractionsStreamError):
                    decoder.feed(event)
        encoder = StreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        encoder.apply(ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input='{"n":7}')))
        encoder.apply(ContentBlockDelta(index=0, delta=InputJsonDelta(partial_json="{}")))
        with self.assertRaises(interactions.InteractionsStreamError):
            encoder.apply(ContentBlockStop(index=0))

    def test_stream_encoder_rejects_out_of_grammar_ir(self) -> None:
        start = MessageStart(id="s", model="m")
        text = ContentBlockStart(index=0, block=TextBlock(text=""))
        tool = ContentBlockStart(index=0, block=ToolUseBlock(id="c", name="f", input="{}"))
        delta = lambda index, value: ContentBlockDelta(index=index, delta=value)  # noqa: E731
        stop = lambda index: ContentBlockStop(index=index)  # noqa: E731
        message_delta = MessageDelta(stop_reason="end_turn", usage=Usage())
        done = MessageDone()
        cases = [
            [delta(0, TextDelta(text="a")), message_delta, done],
            [text, stop(0), message_delta, done],
            [start, start, message_delta, done],
            [start, ContentBlockStart(index=1, block=TextBlock(text="")), message_delta, done],
            [start, delta(0, TextDelta(text="a")), message_delta, done],
            [start, text, delta(0, InputJsonDelta(partial_json="{}")), stop(0), message_delta, done],
            [start, tool, delta(0, TextDelta(text="a")), stop(0), message_delta, done],
            [start, ContentBlockStart(index=0, block=ImageBlock(media_type="image/png", data="QQ==")), delta(0, TextDelta(text="a")), stop(0), message_delta, done],
            [start, text, delta(1, TextDelta(text="a")), stop(0), message_delta, done],
            [start, text, stop(1), message_delta, done],
            [start, text, message_delta],
            [start, done],
            [start, message_delta, message_delta, done],
        ]
        for events in cases:
            with self.subTest(events=[type(event).__name__ for event in events]):
                encoder = StreamEncoder()
                with self.assertRaises(interactions.InteractionsStreamError):
                    for event in events:
                        encoder.apply(event)
        encoder = StreamEncoder()
        for event in [
            start,
            text,
            delta(0, TextDelta(text="a")),
            stop(0),
            ContentBlockStart(index=1, block=ToolUseBlock(id="c", name="f", input="{}")),
            delta(1, InputJsonDelta(partial_json="{}")),
            stop(1),
            MessageDelta(stop_reason="tool_use", usage=Usage()),
            done,
        ]:
            encoder.apply(event)

    def test_encoder_media_and_signature_losses(self) -> None:
        from oxa.ir import DocumentBlock, ImageBlock, Message, Request, Response, ToolUseBlock as TUB

        def encode_req(messages: list) -> tuple[dict, list]:
            return encode_request(Request(model="m", messages=messages))

        wire, losses = encode_req([Message("user", [TextBlock(text="hi"), ImageBlock(url="https://example.invalid/p.png")])])
        self.assertEqual(wire["input"], [{"type": "user_input", "content": [{"type": "text", "text": "hi"}]}])
        self.assertEqual([(x.path, x.field, x.reason) for x in losses], [("messages[0].content[1]", "type", "unsupported-semantic")])
        _, losses = encode_req([Message("user", [TextBlock(text="hi"), DocumentBlock(file_id="files/abc")])])
        self.assertEqual([(x.path, x.reason) for x in losses], [("messages[0].content[1]", "unsupported-semantic")])
        _, losses = encode_req([Message("user", [TextBlock(text="hi")]), Message("assistant", [TextBlock(text="x", signature="SIG")])])
        self.assertEqual([(x.path, x.field, x.reason) for x in losses], [("messages[1].content[0]", "signature", "unmapped-field")])
        wire, losses = encode_response(Response(id="r", model="m", stop_reason="end_turn", content=[TextBlock(text="hi", signature="SIG")], usage=Usage()))
        self.assertNotIn("SIG", str(wire))
        self.assertEqual([(x.path, x.field, x.reason) for x in losses], [("content[0]", "signature", "unmapped-field")])

    def test_encoder_rejects_status_call_mismatch(self) -> None:
        from oxa.ir import CustomToolUseBlock, Message, Request, Response, ToolUseBlock as TUB
        with self.assertRaises(interactions.InteractionsError):
            encode_response(Response(id="r", model="m", stop_reason="tool_use", content=[CustomToolUseBlock(id="c", name="f", input="x")], usage=Usage()))
        with self.assertRaises(interactions.InteractionsError):
            encode_response(Response(id="r", model="m", stop_reason="end_turn", content=[TUB(id="c", name="f", input="{}")], usage=Usage()))
        # tool_use with a retained call encodes
        encode_response(Response(id="r", model="m", stop_reason="tool_use", content=[TUB(id="c", name="f", input="{}")], usage=Usage()))
        # stream encoder: tool block then end_turn is rejected
        enc = StreamEncoder()
        for event in [MessageStart(id="r", model="m"), ContentBlockStart(index=0, block=TUB(id="c", name="f", input="{}")), ContentBlockStop(index=0)]:
            enc.apply(event)
        with self.assertRaises(interactions.InteractionsStreamError):
            enc.apply(MessageDelta(stop_reason="end_turn", usage=Usage()))

    def test_failed_step_start_commits_no_state(self) -> None:
        decoder = StreamDecoder()
        decoder.feed({"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}})
        for bad in (
            {"event_type": "step.start", "index": 0, "step": 5},
            {"event_type": "step.start", "index": 0, "step": {"type": "function_call", "name": "f"}},
            {"event_type": "step.start", "index": 3, "step": {"type": "function_call", "id": "c"}},
        ):
            with self.subTest(bad=bad):
                with self.assertRaises(interactions.InteractionsStreamError):
                    decoder.feed(bad)
                self.assertIsNone(decoder._native_index)
        # A valid start still works after the failed ones.
        decoder.feed({"event_type": "step.start", "index": 0, "step": {"type": "model_output"}})
        self.assertEqual(decoder._native_index, 0)

    def test_stream_decoder_rejects_signature_ordering(self) -> None:
        created = {"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}}
        stop = {"event_type": "step.stop", "index": 0}
        cases = [
            [created, {"event_type": "step.start", "index": 0, "step": {"type": "model_output"}},
             {"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature", "signature": "S"}},
             {"event_type": "step.delta", "index": 0, "delta": {"type": "text", "text": "late"}}],
            [created, {"event_type": "step.start", "index": 0, "step": {"type": "model_output"}},
             {"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature", "signature": "S1"}},
             {"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature", "signature": "S2"}}],
            [created, {"event_type": "step.start", "index": 0, "step": {"type": "function_call", "id": "c", "name": "f"}},
             {"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature", "signature": "S"}},
             {"event_type": "step.delta", "index": 0, "delta": {"type": "arguments_delta", "arguments": "{}"}}],
        ]
        for events in cases:
            with self.subTest(events=events):
                decoder = StreamDecoder()
                with self.assertRaises(interactions.InteractionsStreamError):
                    for event in events:
                        decoder.feed(event)

    def test_response_loss_order_includes_native_status(self) -> None:
        raw = '{"status":"failed","id":"r","model":"m","z":1,"steps":[{"type":"model_output","content":[{"type":"text","text":"hi","future":null}]}],"a":3}'
        _, losses = decode_response(json.loads(raw), raw_text=raw)
        self.assertEqual([loss.path for loss in losses], ["status", "z", "steps[0].content[0].future", "a"])

    def test_stream_event_type_null_does_not_fall_back(self) -> None:
        decoder = StreamDecoder()
        with self.assertRaises(interactions.InteractionsStreamError):
            decoder.feed({"event_type": None, "type": "interaction.created", "interaction": {"id": "r", "model": "m"}})

    def test_empty_signature_does_not_poison_block(self) -> None:
        decoder = StreamDecoder()
        decoder.feed({"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}})
        decoder.feed({"event_type": "step.start", "index": 0, "step": {"type": "model_output"}})
        with self.assertRaises(interactions.InteractionsStreamError):
            decoder.feed({"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature", "signature": ""}})
        decoder.feed({"event_type": "step.delta", "index": 0, "delta": {"type": "thought_signature", "signature": "S"}})

    def test_completion_identity_mismatch_is_rejected(self) -> None:
        decoder = StreamDecoder()
        decoder.feed({"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}})
        decoder.feed({"event_type": "step.start", "index": 0, "step": {"type": "model_output"}})
        with self.assertRaises(interactions.InteractionsStreamError):
            decoder.feed({"event_type": "interaction.completed", "interaction": {"id": "other", "status": "completed"}})
        decoder.feed({"event_type": "interaction.completed", "interaction": {"id": "r", "status": "completed"}})

    def test_tool_choice_object_requires_allowed_tools(self) -> None:
        with self.assertRaises(interactions.InteractionsError):
            decode_request({"model": "m", "input": "hi", "generation_config": {"tool_choice": {"disable": True}}})
        _, losses = decode_request({"model": "m", "input": "hi", "generation_config": {"tool_choice": {"allowed_tools": [{"name": "f"}]}}})
        self.assertEqual([(loss.path, loss.reason) for loss in losses], [("generation_config.tool_choice", "degraded")])

    def test_input_type_non_string_is_structural_error(self) -> None:
        for kind in (["text"], {"nested": True}, 5):
            with self.subTest(kind=kind), self.assertRaises(interactions.InteractionsError):
                decode_request({"model": "m", "input": {"type": kind}})

    def test_tool_call_text_run_and_thought_round_trip(self) -> None:
        request = Request(
            model="m",
            messages=[
                Message("user", [TextBlock(text="Weather?")]),
                Message("assistant", [
                    ToolUseBlock(id="fc_1", name="weather", input="{}"),
                    TextBlock(text="Checking."),
                    TextBlock(text="Still checking."),
                    ThinkingBlock(thinking="Hmm"),
                ]),
                Message("user", [ToolResultBlock(tool_use_id="fc_1", content=[TextBlock(text="18 C")])]),
            ],
        )
        wire, _ = encode_request_json(request)
        got, _ = decode_request(json.loads(wire), raw_text=wire)
        self.assertEqual([(m.role, len(m.content)) for m in got.messages], [("user", 1), ("assistant", 4), ("user", 1)])

    def test_response_media_is_dropped_with_loss(self) -> None:
        raw = '{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"chart"},{"type":"image","mime_type":"image/png","data":"AA=="},{"type":"document","mime_type":"application/pdf","data":"AA=="}]}]}'
        result, losses = decode_response(json.loads(raw), raw_text=raw)
        self.assertEqual([type(block).__name__ for block in result.content], ["TextBlock"])
        self.assertEqual([(loss.path, loss.reason) for loss in losses], [
            ("steps[0].content[1]", "unsupported-semantic"),
            ("steps[0].content[2]", "unsupported-semantic"),
        ])

    def test_completion_empty_id_is_rejected(self) -> None:
        decoder = StreamDecoder()
        decoder.feed({"event_type": "interaction.created", "interaction": {"id": "r", "model": "m"}})
        with self.assertRaises(interactions.InteractionsStreamError):
            decoder.feed({"event_type": "interaction.completed", "interaction": {"id": "", "status": "completed"}})
        decoder.feed({"event_type": "interaction.completed", "interaction": {"id": None, "status": "completed"}})

    def test_stream_feed_requires_an_object(self) -> None:
        for bad in (None, [], "str", 1):
            with self.subTest(bad=bad), self.assertRaises(interactions.InteractionsStreamError):
                StreamDecoder().feed(bad)

    def test_response_format_schema_raw_round_trip(self) -> None:
        raw = '{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":{ "type" : "object" , "title" : "Test" }}}'
        request, _ = decode_request(json.loads(raw), raw_text=raw)
        self.assertEqual(request.params.response_format.schema_raw, '{ "type" : "object" , "title" : "Test" }')
        wire, _ = encode_request_json(request)
        self.assertIn('{ "type" : "object" , "title" : "Test" }', wire)

    def test_stream_encoder_rejects_custom_fragment_mismatch(self) -> None:
        from oxa.ir import CustomToolInputDelta, CustomToolUseBlock

        encoder = StreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        encoder.apply(ContentBlockStart(index=0, block=CustomToolUseBlock(id="c", name="f", input="abc")))
        encoder.apply(ContentBlockDelta(index=0, delta=CustomToolInputDelta(text="xyz")))
        with self.assertRaises(interactions.InteractionsStreamError):
            encoder.apply(ContentBlockStop(index=0))

        encoder = StreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        encoder.apply(ContentBlockStart(index=0, block=CustomToolUseBlock(id="c", name="f", input="abc")))
        encoder.apply(ContentBlockDelta(index=0, delta=CustomToolInputDelta(text="ab")))
        encoder.apply(ContentBlockDelta(index=0, delta=CustomToolInputDelta(text="c")))
        encoder.apply(ContentBlockStop(index=0))

    def test_model_map_applies_on_both_directions(self) -> None:
        from oxa.modelmap import Table

        request, _ = decode_request({"model": "in", "input": "hi"}, table=Table({"in": "ir"}))
        self.assertEqual(request.model, "ir")
        wire, _ = encode_request_json(request, table=Table({"ir": "out"}))
        self.assertIn('"out"', wire)
        decoder = StreamDecoder(Table({"in": "ir"}))
        events = decoder.feed({"event_type": "interaction.created", "interaction": {"id": "r", "model": "in"}})
        self.assertEqual(events[0].model, "ir")
        encoder = StreamEncoder(Table({"ir": "out"}))
        wire_events, _ = encoder.apply(MessageStart(id="r", model="ir"))
        self.assertIn('"out"', json.dumps(wire_events))

    def test_tool_schema_preserves_number_spelling(self) -> None:
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"object","properties":{"x":{"type":"number",'
            '"maximum":0.12345678901234567890123456789}}}}]}'
        )
        request, source_losses = decode_request(json.loads(raw), raw_text=raw)
        wire, target_losses = encode_request_json(request)
        self.assertIn("0.12345678901234567890123456789", wire)
        self.assertEqual(source_losses, [])
        self.assertEqual(target_losses, [])

    def test_disable_parallel_native_omission_is_not_duplicated(self) -> None:
        from oxa.ir import ToolChoice
        from oxa.ir.native import NativeAnnotation, NativeOmission
        from oxa.ir.types import Message, Request

        request = Request(
            model="m",
            messages=[Message("user", [TextBlock(text="hi")])],
            tool_choice=ToolChoice(mode="auto", disable_parallel=True),
            native=(NativeAnnotation(
                source="anthropic",
                kind="disable_parallel_tool_use",
                value='true',
                omission=NativeOmission(field="disable_parallel_tool_use", reason="unmapped-field"),
            ),),
        )
        _, losses = encode_request(request)
        self.assertEqual([(loss.path, loss.field) for loss in losses], [("tool_choice", "disable_parallel")])

    def test_response_logprobs_reports_loss(self) -> None:
        from oxa.ir import Usage
        from oxa.ir.types import Response

        wire, losses = encode_response(Response(
            id="r", model="m", stop_reason="end_turn", usage=Usage(),
            content=[TextBlock(text="x", logprobs='[{"token":"x","logprob":-1}]')],
        ))
        self.assertEqual(wire["steps"], [{"type": "model_output", "content": [{"type": "text", "text": "x"}]}])
        self.assertEqual([(loss.path, loss.field, loss.reason) for loss in losses], [("content[0]", "logprobs", "unmapped-field")])

    def test_tool_schema_precision_through_ir_and_targets(self) -> None:
        from oxa.google.gemini import encode_request_json as encode_gemini
        from oxa.anthropic.messages import encode_request_json as encode_anthropic
        from oxa.ir.codec import dump_request_json, load_request

        for value in ("0.12345678901234567890123456789", "1e400"):
            raw = (
                '{"model":"m","input":"hi","tools":[{"name":"f","type":"function",'
                '"parameters":{"maximum":' + value + '}}]}'
            )
            request, _ = decode_request(json.loads(raw), raw_text=raw)
            reloaded = load_request(dump_request_json(request))
            for encode in (encode_request_json, encode_anthropic, encode_gemini):
                wire, _ = encode(reloaded)
                self.assertIn(value, wire)

    def test_stale_wire_raw_binding_is_rejected(self) -> None:
        raw = '{"model":"m","input":"hi","tools":[{"name":"f","type":"function","parameters":{"const":true}}]}'
        wire = json.loads(raw)
        wire["tools"][0]["parameters"]["const"] = 1
        with self.assertRaises(interactions.InteractionsError):
            decode_request(wire, raw_text=raw)

    def test_distinct_native_annotation_is_not_deduped(self) -> None:
        from oxa.ir import ToolChoice
        from oxa.ir.native import NativeAnnotation, NativeOmission
        from oxa.ir.types import Message, Request

        request = Request(
            model="m",
            messages=[Message("user", [TextBlock(text="hi")])],
            tool_choice=ToolChoice(mode="auto", disable_parallel=True),
            native=(NativeAnnotation(
                source="anthropic",
                kind="top_k",
                value="5",
                omission=NativeOmission(field="disable_parallel_tool_use", reason="unmapped-field"),
            ),),
        )
        _, losses = encode_request(request)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tool_choice", "disable_parallel"), ("native[0]", "disable_parallel_tool_use")],
        )

    def test_round_trip_via_both_public_encoders(self) -> None:
        from oxa.ir import ToolResultBlock, ToolUseBlock

        request = Request(
            model="m",
            messages=[
                Message("user", [TextBlock(text="hi")]),
                Message("assistant", [ToolUseBlock(id="a", name="f", input='{ "count": 1 }')]),
                Message("user", [ToolResultBlock(tool_use_id="a", content=[TextBlock(text="ok")])]),
            ],
        )
        wire, _ = encode_request(request)
        raw, _ = encode_request_json(request)
        result, losses = decode_request(wire, raw_text=raw)
        self.assertEqual(result.messages[1].content[0].input, '{ "count": 1 }')
        self.assertEqual(losses, [])

    def test_input_audio_opt_in_decode_preserves_order_and_audits_fields(self) -> None:
        wire = {
            "model": "m",
            "input": [
                {"type": "text", "text": "Listen"},
                {"type": "audio", "data": "QUJD", "mime_type": "audio/OGG", "channels": 2, "sample_rate": 16000},
                {"type": "text", "text": "after"},
            ],
        }
        legacy, legacy_losses = decode_request(wire)
        self.assertEqual(
            [type(block) for block in legacy.messages[0].content],
            [TextBlock, TextBlock],
        )
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in legacy_losses],
            [("input[1]", "type", "unsupported-semantic")],
        )

        request, losses = decode_request(wire, input_audio=True)
        content = request.messages[0].content
        self.assertEqual([type(block) for block in content], [TextBlock, AudioBlock, TextBlock])
        self.assertEqual(content[1].source.type, "inline")
        self.assertEqual(content[1].source.media_type, "audio/OGG")
        self.assertEqual(content[1].source.data, "QUJD")
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [
                ("input[1].channels", "channels", "unmapped-field"),
                ("input[1].sample_rate", "sample_rate", "unmapped-field"),
            ],
        )

        uri_request, uri_losses = decode_request(
            {
                "model": "m",
                "input": [
                    {"type": "text", "text": "Listen"},
                    {"type": "audio", "uri": "https://example.test/a.wav", "mime_type": "audio/wav", "channels": 2},
                ],
            },
            input_audio=True,
        )
        self.assertEqual([type(block) for block in uri_request.messages[0].content], [TextBlock])
        self.assertEqual(len(uri_losses), 1)
        self.assertEqual(uri_losses[0].path, "input[1]")
        self.assertEqual(
            uri_losses[0].detail,
            "audio input has no representation on the target face",
        )

        step_request, step_losses = decode_request(
            {
                "model": "m",
                "input": [
                    {
                        "type": "user_input",
                        "content": [
                            {"type": "audio", "data": "QUJD", "mime_type": "audio/ogg", "channels": 2, "sample_rate": 16000},
                        ],
                    },
                ],
            },
            input_audio=True,
        )
        step_content = step_request.messages[0].content
        self.assertEqual([type(block) for block in step_content], [AudioBlock])
        self.assertEqual(step_content[0].source.media_type, "audio/ogg")
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in step_losses],
            [
                ("input[0].content[0].channels", "channels", "unmapped-field"),
                ("input[0].content[0].sample_rate", "sample_rate", "unmapped-field"),
            ],
        )

        assistant, assistant_losses = decode_request(
            {
                "model": "m",
                "input": [
                    {"type": "user_input", "content": [{"type": "text", "text": "q"}]},
                    {"type": "model_output", "content": [{"type": "audio", "data": 5, "uri": None}]},
                ],
            },
            input_audio=True,
        )
        self.assertEqual(len(assistant.messages), 1)
        self.assertEqual(assistant_losses[0].path, "input[1].content[0]")

        _, response_losses = decode_response(
            {
                "id": "r",
                "model": "m",
                "status": "completed",
                "steps": [{"type": "model_output", "content": [{"type": "audio", "data": 5}]}],
            }
        )
        self.assertEqual(response_losses[0].path, "steps[0].content[0]")

    def test_input_audio_shape_errors_are_structural(self) -> None:
        bad_items = [
            {"type": "audio"},
            {"type": "audio", "data": "QQ==", "mime_type": "audio/wav", "uri": "https://x"},
            {"type": "audio", "data": "QQ==", "mime_type": "audio/wav", "uri": None},
            {"type": "audio", "data": None, "mime_type": "audio/wav"},
            {"type": "audio", "data": "", "mime_type": "audio/wav"},
            {"type": "audio", "data": 5, "mime_type": "audio/wav"},
            {"type": "audio", "data": "QQ=="},
            {"type": "audio", "data": "QQ==", "mime_type": ""},
            {"type": "audio", "data": "QQ==", "mime_type": 5},
            {"type": "audio", "data": "QQ==", "mime_type": "audio/"},
            {"type": "audio", "data": "QQ==", "mime_type": "image/png"},
            {"type": "audio", "uri": 5},
            {"type": "audio", "uri": ""},
            {"type": "audio", "uri": "https://x", "mime_type": "image/png"},
        ]
        for item in bad_items:
            with self.subTest(item=item):
                with self.assertRaises(interactions.InteractionsError):
                    decode_request(
                        {"model": "m", "input": [{"type": "text", "text": "hi"}, item]},
                        input_audio=True,
                    )
        _, losses = decode_request(
            {
                "model": "m",
                "input": [
                    {"type": "text", "text": "hi"},
                    {"type": "audio", "data": 5, "mime_type": "image/png"},
                ],
            }
        )
        self.assertEqual(len(losses), 1)

    def test_input_audio_opt_in_encode_preserves_inline_blocks(self) -> None:
        from oxa.ir.native import NativeAnnotation

        inline = AudioBlock(
            source=AudioSource(type="inline", media_type="audio/ogg", data="QUJD")
        )
        request = Request(
            model="m",
            messages=[
                Message(
                    "user",
                    [TextBlock(text="Listen"), inline, TextBlock(text="after")],
                )
            ],
        )
        legacy, legacy_losses = encode_request(request)
        self.assertNotIn("audio", json.dumps(legacy))
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in legacy_losses],
            [("messages[0].content[1]", "type", "unsupported-semantic")],
        )
        wire, losses = encode_request(request, input_audio=True)
        self.assertEqual(
            wire,
            {
                "model": "m",
                "input": [
                    {
                        "type": "user_input",
                        "content": [
                            {"type": "text", "text": "Listen"},
                            {"type": "audio", "mime_type": "audio/ogg", "data": "QUJD"},
                            {"type": "text", "text": "after"},
                        ],
                    }
                ],
            },
        )
        self.assertEqual(losses, [])
        strict_wire, strict_losses = encode_request(request, strict_schema=True, input_audio=True)
        self.assertEqual(strict_losses, [])
        self.assertIn("audio", json.dumps(strict_wire))

        annotated = AudioBlock(
            source=AudioSource(type="inline", media_type="audio/wav", data="QQ=="),
            native=(NativeAnnotation(source="future_provider", kind="marker", value="true"),),
        )
        _, annotated_losses = encode_request(
            Request(model="m", messages=[Message("user", [annotated])]),
            input_audio=True,
        )
        self.assertEqual(
            [(loss.path, loss.field) for loss in annotated_losses],
            [("messages[0].content[0].native[0]", "source")],
        )

    def test_input_audio_encode_omits_references_and_tool_result_audio(self) -> None:
        reference = Request(
            model="m",
            messages=[
                Message(
                    "user",
                    [
                        AudioBlock(
                            source=AudioSource(
                                type="reference",
                                provider="google",
                                reference_type="file_uri",
                                value="https://x",
                                media_type="audio/ogg",
                            )
                        ),
                        TextBlock(text="Keep"),
                    ],
                )
            ],
        )
        wire, losses = encode_request(reference, input_audio=True)
        self.assertNotIn('"audio"', json.dumps(wire))
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("messages[0].content[0]", "type")],
        )
        self.assertEqual(
            losses[0].detail,
            "audio input has no representation on the target face",
        )

        invalid_sources = Request(
            model="m",
            messages=[
                Message(
                    "user",
                    [
                        TextBlock(text="Keep"),
                        AudioBlock(
                            source=AudioSource(type="inline", media_type="image/png", data="QQ==")
                        ),
                        AudioBlock(
                            source=AudioSource(type="inline", media_type="audio/wav", data="")
                        ),
                    ],
                )
            ],
        )
        _, invalid_losses = encode_request(invalid_sources, input_audio=True)
        self.assertEqual(
            [(loss.path, loss.field) for loss in invalid_losses],
            [
                ("messages[0].content[1]", "type"),
                ("messages[0].content[2]", "type"),
            ],
        )

        inline = AudioBlock(
            source=AudioSource(type="inline", media_type="audio/ogg", data="QUJD")
        )
        tool_turn = Request(
            model="m",
            messages=[
                Message("user", [TextBlock(text="go")]),
                Message("assistant", [ToolUseBlock(id="c", name="f", input="{}"), inline]),
                Message(
                    "user",
                    [
                        ToolResultBlock(
                            tool_use_id="c",
                            content=[
                                TextBlock(text="a"),
                                inline,
                                TextBlock(text="b"),
                            ],
                        )
                    ],
                ),
            ],
        )
        tool_wire, tool_losses = encode_request(tool_turn, input_audio=True)
        self.assertEqual(
            tool_wire["input"][-1],
            {"type": "function_result", "call_id": "c", "result": "ab"},
        )
        self.assertEqual(
            [(loss.path, loss.field) for loss in tool_losses],
            [
                ("messages[1].content[1]", "type"),
                ("messages[2].content[0].content[1]", "type"),
            ],
        )
        with self.assertRaises(interactions.InteractionsError):
            encode_request(tool_turn)

        # A tool result left with no text after the audio drop is a structural
        # error even with the option enabled.
        audio_only_result = Request(
            model="m",
            messages=[
                Message("user", [TextBlock(text="go")]),
                Message(
                    "user",
                    [ToolResultBlock(tool_use_id="c", content=[inline])],
                ),
            ],
        )
        with self.assertRaises(interactions.InteractionsError):
            encode_request(audio_only_result, input_audio=True)

    def test_nonstream_vectors(self) -> None:
        root = find_repo_root()
        if root is None:
            self.skipTest("repository root not found")
            return
        vectors = load_vectors(root, "interactions", "nonstream")
        self.assertEqual(len(vectors), 63)
        for vector in vectors:
            with self.subTest(vector=vector.name):
                run_nonstream_vector(
                    vector,
                    decode_request=decode_request,
                    decode_response=decode_response,
                    encode_request=encode_request,
                    encode_response=encode_response,
                )



    def test_dropped_step_is_transparent_to_joining(self) -> None:
        wire = {
            "model": "m",
            "input": [
                {"type": "user_input", "content": [{"type": "text", "text": "q"}]},
                {"type": "function_call", "id": "c", "name": "f", "arguments": {}},
                {"type": "future_step"},
                {"type": "model_output", "content": [{"type": "text", "text": "check"}]},
                {"type": "function_result", "call_id": "c", "result": "ok"},
            ],
        }
        request, losses = decode_request(wire)
        self.assertEqual(len(request.messages), 3)
        self.assertEqual(len(request.messages[1].content), 2)
        self.assertIn("unsupported-semantic", [loss.reason for loss in losses])

    def test_assistant_first_input_is_structural_error(self) -> None:
        for wire in (
            {"model": "m", "input": [{"type": "model_output", "content": [{"type": "text", "text": "hi"}]}]},
            {"model": "m", "input": {"type": "future_step"}},
        ):
            with self.subTest(wire=wire), self.assertRaises(interactions.InteractionsError):
                decode_request(wire)

    def test_mutated_schema_source_is_rejected(self) -> None:
        raw = '{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":{"const":true}}}'
        request, _ = decode_request(json.loads(raw), raw_text=raw)
        request.params.response_format.schema["const"] = 1
        with self.assertRaises(ValueError):
            encode_request_json(request)

    def test_encoder_rejects_assistant_first_request(self) -> None:
        from oxa.ir import Message, Request
        with self.assertRaises(interactions.InteractionsError):
            encode_request(Request(model="m", messages=[Message("assistant", [TextBlock(text="x")])]))

    def test_infinite_schema_source_is_rejected(self) -> None:
        from oxa.ir import Message, Params, Request, ResponseFormatJsonSchema
        request = Request(
            model="m",
            messages=[Message("user", [TextBlock(text="hi")])],
            params=Params(response_format=ResponseFormatJsonSchema(schema={"maximum": float("inf")}, schema_raw='{"maximum":Infinity}')),
        )
        with self.assertRaises(ValueError):
            encode_request_json(request)

    def test_stream_encoder_emits_initial_block_content(self) -> None:
        encoder = StreamEncoder()
        decoder = StreamDecoder()
        text = ""
        for event in [
            MessageStart(id="r", model="m"),
            ContentBlockStart(index=0, block=TextBlock(text="opening")),
            ContentBlockStop(index=0),
            MessageDelta(stop_reason="end_turn", usage=Usage()),
            MessageDone(),
        ]:
            wires, _ = encoder.apply(event)
            for wire in wires:
                for emitted in decoder.feed(wire):
                    delta = getattr(emitted, "delta", None)
                    if delta is not None and delta.__class__.__name__ == "TextDelta":
                        text += delta.text
        self.assertEqual(text, "opening")

    def test_stream_model_mapping(self) -> None:
        from oxa.ir import MessageStart
        from oxa.modelmap import Table

        table = Table({"wire-model": "caller-model"})
        created = {"event_type": "interaction.created", "interaction": {"id": "r", "model": "wire-model"}}
        self.assertEqual(StreamDecoder(table=table).feed(created)[0].model, "caller-model")
        out = StreamEncoder(table=table).apply(MessageStart(id="r", model="wire-model"))[0][0]
        self.assertEqual(out["interaction"]["model"], "caller-model")

if __name__ == "__main__":
    unittest.main()
