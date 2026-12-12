"""Nonstream behavior tests beyond golden vectors: refusal errors, raw json arguments, reordering."""

import json
import unittest

from oxa.anthropic.messages import decode_request as an_decode_request
from oxa.anthropic.messages import encode_request as an_encode_request
from oxa.anthropic.messages import encode_response as an_encode_response
from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNSUPPORTED_SEMANTIC,
    ROLE_ASSISTANT,
    ROLE_USER,
    STOP_END_TURN,
    STOP_TOOL_USE,
    STOP_OTHER,
    STOP_REFUSAL,
    CustomToolFormatGrammar,
    CustomToolResultBlock,
    CustomToolUseBlock,
    ContentBlockStart,
    ContentBlockStop,
    Message,
    MessageDelta,
    MessageStart,
    Params,
    Request,
    Response,
    TextBlock,
    Tool,
    ToolChoice,
    ToolResultBlock,
    ToolUseBlock,
    InputTokensDetails,
    Usage,
)
from oxa.openai.chatcompletions import decode_request as cc_decode_request
from oxa.openai.chatcompletions import encode_request as cc_encode_request
from oxa.openai.chatcompletions import encode_response as cc_encode_response
from oxa.openai.responses import (
    StreamDecoder,
    StreamEncoder,
    decode_request,
    decode_request_json,
    decode_response,
    encode_request,
    encode_response,
)


class ResponsesNonstreamTest(unittest.TestCase):
    def test_additional_tools_literal_standard_is_retained_without_loss(self) -> None:
        item = {"type": "additional_tools", "role": "developer", "tools": [], "$standard": {"value": 1}}
        request, losses = decode_request({"model": "m", "input": [
            {"role": "user", "content": "go"}, item,
        ]})
        self.assertEqual(losses, [])
        encoded, _ = encode_request(request)
        self.assertEqual(encoded["input"][-1]["$standard"], {"value": 1})

    def test_stream_terminal_losses_anchor_at_response(self) -> None:
        decoder = StreamDecoder()
        decoder.feed({"type": "response.created", "response": {
            "id": "r", "object": "response", "status": "in_progress", "model": "m", "output": [],
        }})
        decoder.feed({"type": "response.failed", "response": {
            "id": "r", "object": "response", "status": "failed", "model": "m",
            "error": {"code": "server_error", "message": "boom"},
            "service_tier": "default", "output": [],
        }, "vendor_extra": None})
        self.assertEqual(
            [loss.path for loss in decoder.losses()],
            ["response.error", "response.service_tier", "vendor_extra"],
        )

    def test_derived_total_overflow_is_structural(self) -> None:
        usage = Usage(input_tokens=2**63 - 1, output_tokens=1)
        with self.assertRaises(TypeError):
            encode_response(Response(
                id="r", model="m", content=[], stop_reason=STOP_END_TURN, usage=usage,
            ))
        encoder = StreamEncoder()
        decoder = StreamDecoder()

        def apply(event):
            chunks, _ = encoder.apply(event)
            for chunk in chunks:
                decoder.feed(chunk)
            return chunks

        apply(MessageStart(id="r", model="m"))
        apply(ContentBlockStart(index=0, block=TextBlock(text="ok")))
        apply(ContentBlockStop(index=0))
        with self.assertRaises(TypeError):
            encoder.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=usage))
        for leaf in (True, 1.5, 2**63):
            with self.assertRaises(TypeError):
                encoder.apply(MessageDelta(
                    stop_reason=STOP_END_TURN,
                    usage=Usage(
                        input_tokens=1,
                        output_tokens=1,
                        input_tokens_details=InputTokensDetails(cached_tokens=leaf),
                    ),
                ))
        with self.assertRaises(TypeError):
            encoder.apply(MessageDelta(
                stop_reason=STOP_END_TURN,
                usage=Usage(
                    input_tokens=1,
                    output_tokens=1,
                    input_tokens_details=InputTokensDetails(cached_tokens=-1),
                ),
            ))
        # A rejected event must not advance the loss ordinal: the next
        # signature loss still anchors at this event's ordinal (spec/20 s2.2).
        signature_chunks, signature_losses = encoder.apply(ContentBlockStart(
            index=1, block=TextBlock(text="more", signature="sig"),
        ))
        self.assertEqual([loss.path for loss in signature_losses], ["events[3].block"])
        for chunk in signature_chunks:
            decoder.feed(chunk)
        for chunk in encoder.apply(ContentBlockStop(index=1))[0]:
            decoder.feed(chunk)
        chunks = apply(MessageDelta(
            stop_reason=STOP_END_TURN,
            usage=Usage(input_tokens=1, output_tokens=1),
        ))
        self.assertEqual(
            [chunk["type"] for chunk in chunks],
            ["response.output_item.done", "response.completed"],
        )
        decoder.flush()

    def test_stream_part_loss_absorbs_part_members(self) -> None:
        import json as jsonlib
        decoder = StreamDecoder()
        decoder.feed({"type": "response.created", "response": {
            "id": "r", "object": "response", "status": "in_progress", "model": "m", "output": [],
        }}, raw_text=jsonlib.dumps({"type": "response.created", "response": {
            "id": "r", "object": "response", "status": "in_progress", "model": "m", "output": [],
        }}))
        added = {"type": "response.output_item.added", "output_index": 0,
                 "item": {"type": "message", "id": "msg_1", "role": "assistant",
                          "status": "in_progress", "content": []}}
        decoder.feed(added, raw_text=jsonlib.dumps(added))
        part = {"type": "refusal", "refusal": "no", "vendor_detail": None}
        ident = {"output_index": 0, "item_id": "msg_1", "content_index": 0, "part": part}
        added = {"type": "response.content_part.added", **ident, "vendor_added": None}
        decoder.feed(added, raw_text=jsonlib.dumps(added))
        done = {"type": "response.content_part.done", **ident,
                "part": {**part, "vendor_done": None}}
        decoder.feed(done, raw_text=jsonlib.dumps(done))
        decoder.feed({"type": "response.output_item.done", "output_index": 0,
                      "item": {"type": "message", "id": "msg_1", "role": "assistant",
                               "status": "completed", "content": [part]}})
        self.assertEqual(
            [(loss.path, loss.reason) for loss in decoder.losses()],
            [
                ("output[0].content[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("vendor_added", LOSS_UNMAPPED_FIELD),
            ],
        )

    def test_stream_skipped_units_absorb_only_their_own_payload(self) -> None:
        import json as jsonlib
        from pathlib import Path
        root = Path(__file__).resolve().parents[2]
        events = jsonlib.loads(
            (root / "vectors" / "responses" / "stream" /
             "skipped-unit-absorption-to-ir.json").read_text()
        )["input"]["events"]
        decoder = StreamDecoder()
        for event in events:
            decoder.feed_json(jsonlib.dumps(event))
        self.assertEqual(
            [(loss.path, loss.reason) for loss in decoder.losses()],
            [
                ("output[0].content[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("vendor_event", LOSS_UNMAPPED_FIELD),
                ("output[0].content[1]", LOSS_UNSUPPORTED_SEMANTIC),
                ("part.vendor_added", LOSS_UNMAPPED_FIELD),
                ("part.vendor_done", LOSS_UNMAPPED_FIELD),
                ("item.content[2].vendor_out", LOSS_UNMAPPED_FIELD),
                ("response.output[0].content[2].vendor_term_out", LOSS_UNMAPPED_FIELD),
            ],
        )

        skipped = StreamDecoder()
        skipped.feed_json(jsonlib.dumps({
            "type": "response.created",
            "response": {"id": "r", "object": "response", "status": "in_progress",
                         "model": "m", "output": []},
        }))
        output = {"type": "function_call_output", "id": "out_1", "call_id": "c",
                  "output": "done"}
        skipped.feed_json(jsonlib.dumps({
            "type": "response.output_item.added", "output_index": 0,
            "item": {**output, "vendor_item": None},
        }))
        skipped.feed_json(jsonlib.dumps({
            "type": "response.output_item.done", "output_index": 0,
            "item": {**output, "vendor_snap": None}, "vendor_event": None,
        }))
        self.assertEqual(
            [(loss.path, loss.reason) for loss in skipped.losses()],
            [
                ("output[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("vendor_event", LOSS_UNMAPPED_FIELD),
            ],
        )

        created = {"type": "response.created", "response": {
            "id": "r", "object": "response", "status": "in_progress",
            "model": "m", "output": []}}

        def run(events: list[dict]) -> StreamDecoder:
            stream = StreamDecoder()
            for event in events:
                stream.feed_json(jsonlib.dumps(event))
            return stream

        # The terminal snapshot is matched by item id and type, not array
        # position: omitting the skipped first item must not absorb the
        # message that shifts into its place.
        shifted = run([
            created,
            {"type": "response.output_item.added", "output_index": 0,
             "item": {"type": "function_call_output", "id": "out_1",
                      "call_id": "c", "output": "done"}},
            {"type": "response.output_item.done", "output_index": 0,
             "item": {"type": "function_call_output", "id": "out_1",
                      "call_id": "c", "output": "done"}},
            {"type": "response.output_item.added", "output_index": 1,
             "item": {"type": "message", "id": "msg_1", "role": "assistant",
                      "status": "in_progress", "content": []}},
            {"type": "response.content_part.added", "output_index": 1,
             "item_id": "msg_1", "content_index": 0,
             "part": {"type": "output_text", "text": ""}},
            {"type": "response.output_text.delta", "output_index": 1,
             "item_id": "msg_1", "content_index": 0, "delta": "ok"},
            {"type": "response.output_text.done", "output_index": 1,
             "item_id": "msg_1", "content_index": 0, "text": "ok"},
            {"type": "response.content_part.done", "output_index": 1,
             "item_id": "msg_1", "content_index": 0,
             "part": {"type": "output_text", "text": "ok"}},
            {"type": "response.output_item.done", "output_index": 1,
             "item": {"type": "message", "id": "msg_1", "role": "assistant",
                      "status": "completed",
                      "content": [{"type": "output_text", "text": "ok"}]}},
            {"type": "response.completed", "response": {
                "id": "r", "object": "response", "status": "completed",
                "model": "m", "output": [{
                    "type": "message", "id": "msg_1", "role": "assistant",
                    "status": "completed", "content": [{
                        "type": "output_text", "text": "ok",
                        "vendor_term": None}]}],
                "usage": {"input_tokens": 1, "output_tokens": 2,
                          "total_tokens": 3}}},
        ])
        self.assertEqual(
            [(loss.path, loss.reason) for loss in shifted.losses()],
            [
                ("output[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("response.output[0].content[0].vendor_term", LOSS_UNMAPPED_FIELD),
            ],
        )

        # A snapshot part that no longer matches the dropped part's native
        # type is not inside the dropped unit.
        retyped = run([
            created,
            {"type": "response.output_item.added", "output_index": 0,
             "item": {"type": "message", "id": "msg_1", "role": "assistant",
                      "status": "in_progress", "content": []}},
            {"type": "response.content_part.added", "output_index": 0,
             "item_id": "msg_1", "content_index": 0,
             "part": {"type": "refusal", "refusal": "a", "vendor_a": None}},
            {"type": "response.content_part.done", "output_index": 0,
             "item_id": "msg_1", "content_index": 0,
             "part": {"type": "refusal", "refusal": "a"}},
            {"type": "response.content_part.added", "output_index": 0,
             "item_id": "msg_1", "content_index": 1,
             "part": {"type": "output_text", "text": ""}},
            {"type": "response.output_text.delta", "output_index": 0,
             "item_id": "msg_1", "content_index": 1, "delta": "ok"},
            {"type": "response.output_text.done", "output_index": 0,
             "item_id": "msg_1", "content_index": 1, "text": "ok"},
            {"type": "response.content_part.done", "output_index": 0,
             "item_id": "msg_1", "content_index": 1,
             "part": {"type": "output_text", "text": "ok"}},
            {"type": "response.output_item.done", "output_index": 0,
             "item": {"type": "message", "id": "msg_1", "role": "assistant",
                      "status": "completed", "content": [
                          {"type": "output_text", "text": "replaced",
                           "vendor_snap": None},
                          {"type": "output_text", "text": "ok"}]}},
            {"type": "response.completed", "response": {
                "id": "r", "object": "response", "status": "completed",
                "model": "m", "output": [],
                "usage": {"input_tokens": 1, "output_tokens": 2,
                          "total_tokens": 3}}},
        ])
        self.assertEqual(
            [(loss.path, loss.reason) for loss in retyped.losses()],
            [
                ("output[0].content[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("item.content[0].vendor_snap", LOSS_UNMAPPED_FIELD),
            ],
        )

        # A skipped reasoning summary part keeps its `summary[i]` path and is
        # anchored at the event's `part` member; it does not add an
        # empty-summary item loss on top.
        summary = run([
            created,
            {"type": "response.output_item.added", "output_index": 0,
             "item": {"type": "reasoning", "id": "reason", "summary": []}},
            {"type": "response.reasoning_summary_part.added", "output_index": 0,
             "item_id": "reason", "content_index": 0,
             "part": {"type": "vendor_summary", "text": "x"},
             "vendor_after_part": None},
            {"type": "response.reasoning_summary_part.done", "output_index": 0,
             "item_id": "reason", "content_index": 0,
             "part": {"type": "vendor_summary", "text": "x"}},
            {"type": "response.output_item.done", "output_index": 0,
             "item": {"type": "reasoning", "id": "reason",
                      "status": "completed", "summary": [{
                          "type": "vendor_summary", "text": "x",
                          "vendor_snap": None}]}},
            {"type": "response.completed", "response": {
                "id": "r", "object": "response", "status": "completed",
                "model": "m", "output": [],
                "usage": {"input_tokens": 1, "output_tokens": 2,
                          "total_tokens": 3}}},
        ])
        self.assertEqual(
            [(loss.path, loss.reason) for loss in summary.losses()],
            [
                ("output[0].summary[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("vendor_after_part", LOSS_UNMAPPED_FIELD),
            ],
        )

        # An empty item id cannot identify a snapshot entry when another
        # streamed item has the same empty id and type: the message keeps its
        # loss.
        empty_ids = run([
            created,
            {"type": "response.output_item.added", "output_index": 0,
             "item": {"type": "message", "id": "", "role": "user",
                      "status": "in_progress", "content": []}},
            {"type": "response.output_item.done", "output_index": 0,
             "item": {"type": "message", "id": "", "role": "user",
                      "status": "completed", "content": []}},
            {"type": "response.output_item.added", "output_index": 1,
             "item": {"type": "message", "id": "", "role": "assistant",
                      "status": "in_progress", "content": []}},
            {"type": "response.content_part.added", "output_index": 1,
             "item_id": "", "content_index": 0,
             "part": {"type": "output_text", "text": ""}},
            {"type": "response.output_text.delta", "output_index": 1,
             "item_id": "", "content_index": 0, "delta": "ok"},
            {"type": "response.output_text.done", "output_index": 1,
             "item_id": "", "content_index": 0, "text": "ok"},
            {"type": "response.content_part.done", "output_index": 1,
             "item_id": "", "content_index": 0,
             "part": {"type": "output_text", "text": "ok"}},
            {"type": "response.output_item.done", "output_index": 1,
             "item": {"type": "message", "id": "", "role": "assistant",
                      "status": "completed",
                      "content": [{"type": "output_text", "text": "ok"}]}},
            {"type": "response.completed", "response": {
                "id": "r", "object": "response", "status": "completed",
                "model": "m", "output": [{
                    "type": "message", "id": "", "role": "assistant",
                    "status": "completed", "content": [{
                        "type": "output_text", "text": "ok",
                        "vendor_term": None}]}],
                "usage": {"input_tokens": 1, "output_tokens": 2,
                          "total_tokens": 3}}},
        ])
        self.assertEqual(
            [(loss.path, loss.reason) for loss in empty_ids.losses()],
            [
                ("output[0]", LOSS_UNSUPPORTED_SEMANTIC),
                ("response.output[0].content[0].vendor_term", LOSS_UNMAPPED_FIELD),
            ],
        )

        # An event whose shape does not declare an index treats it as an
        # ordinary extension, not a type violation.
        extensions = run([
            {**created, "output_index": "vendor"},
            {"type": "response.completed", "content_index": "vendor",
             "response": {"id": "r", "object": "response", "status": "completed",
                          "model": "m", "output": [],
                          "usage": {"input_tokens": 0, "output_tokens": 0,
                                    "total_tokens": 0}}},
        ])
        self.assertEqual(
            [(loss.path, loss.reason) for loss in extensions.losses()],
            [
                ("output_index", LOSS_UNMAPPED_FIELD),
                ("content_index", LOSS_UNMAPPED_FIELD),
            ],
        )

        # Lifecycle decoding and raw auditing share one strict integer rule:
        # a string, boolean, or fractional index is a structural error.
        for bad in ("0", True, 0.5):
            stream = StreamDecoder()
            stream.feed_json(jsonlib.dumps(created))
            with self.assertRaises(ValueError):
                stream.feed_json(jsonlib.dumps({
                    "type": "response.output_item.added",
                    "output_index": bad,
                    "item": {"type": "message", "id": "msg_1",
                             "role": "assistant", "status": "in_progress",
                             "content": []}}))

    def test_stream_part_loss_anchors_at_source(self) -> None:
        import json as jsonlib
        decoder = StreamDecoder()
        decoder.feed({"type": "response.created", "response": {
            "id": "r", "object": "response", "status": "in_progress", "model": "m", "output": [],
        }}, raw_text=jsonlib.dumps({"type": "response.created", "response": {
            "id": "r", "object": "response", "status": "in_progress", "model": "m", "output": [],
        }}))
        added = {"type": "response.output_item.added", "output_index": 0,
                 "item": {"type": "message", "id": "msg_1", "role": "assistant",
                          "status": "in_progress", "content": []}}
        decoder.feed(added, raw_text=jsonlib.dumps(added))
        part = {"type": "response.content_part.added", "output_index": 0,
                "item_id": "msg_1", "content_index": 0,
                "part": {"type": "output_image"},
                "vendor_extra": None, "output[0].content[0]": None}
        decoder.feed(part, raw_text=jsonlib.dumps(part))
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in decoder.losses()],
            [
                ("output[0].content[0]", "type", LOSS_UNSUPPORTED_SEMANTIC),
                ("vendor_extra", "vendor_extra", LOSS_UNMAPPED_FIELD),
                ("output[0].content[0]", "output[0].content[0]", LOSS_UNMAPPED_FIELD),
            ],
        )

    def test_rejected_usage_shape_rolls_the_loss_ordinal_back(self) -> None:
        encoder = StreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        encoder.apply(ContentBlockStart(index=0, block=TextBlock(text="ok")))
        encoder.apply(ContentBlockStop(index=0))
        for bad in (None, {"input_tokens": 1, "output_tokens": 1}):
            with self.assertRaises(TypeError):
                encoder.apply(MessageDelta(stop_reason=STOP_END_TURN, usage=bad))
        _, signature_losses = encoder.apply(ContentBlockStart(
            index=1, block=TextBlock(text="more", signature="sig"),
        ))
        self.assertEqual([loss.path for loss in signature_losses], ["events[3].block"])

    def test_reasoning_ciphertext_type_rules(self) -> None:
        import json as jsonlib
        def resp(cipher):
            return {"id":"r","object":"response","status":"completed","model":"m","output":[
                {"type":"reasoning","id":"rs","summary":[],"encrypted_content":cipher},
                {"type":"message","role":"assistant","content":[{"type":"output_text","text":"Answer."}]}]}
        _, losses = decode_response(resp(None), jsonlib.dumps(resp(None)))
        self.assertEqual([(l.path,l.reason) for l in losses], [("output[0]","unsupported-semantic")])
        with self.assertRaises(ValueError):
            decode_response(resp(5), jsonlib.dumps(resp(5)))
        message = {"id":"r","object":"response","status":"completed","model":"m","output":[
            {"type":"message","role":"assistant","content":[{"type":"output_text","text":"a"}],"encrypted_content":5}]}
        _, losses = decode_response(message, jsonlib.dumps(message))
        self.assertEqual([(l.path,l.reason) for l in losses], [("output[0].encrypted_content","unmapped-field")])
        # The request entrypoint rejects a non-string reasoning ciphertext too.
        req = {"model":"m","input":[
            {"type":"message","role":"user","content":"go"},
            {"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"t"}],"encrypted_content":5}]}
        with self.assertRaises(ValueError):
            decode_request(req, jsonlib.dumps(req))
        # The stream snapshot entrypoint rejects it as well.
        from oxa.openai.responses import StreamDecoder
        decoder = StreamDecoder()
        with self.assertRaises(ValueError):
            for ev in [
                {"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}},
                {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}},
                {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[],"encrypted_content":5}},
            ]:
                decoder.feed(ev, raw_text=jsonlib.dumps(ev))

    def test_rejected_grammar_order_rolls_the_loss_ordinal_back(self) -> None:
        encoder = StreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        encoder.apply(ContentBlockStart(index=0, block=TextBlock(text="ok")))
        with self.assertRaises(ValueError):
            encoder.apply(MessageDelta(
                stop_reason=STOP_END_TURN,
                usage=Usage(input_tokens=1, output_tokens=1),
            ))
        encoder.apply(ContentBlockStop(index=0))
        _, signature_losses = encoder.apply(ContentBlockStart(
            index=1, block=TextBlock(text="more", signature="sig"),
        ))
        self.assertEqual([loss.path for loss in signature_losses], ["events[3].block"])

    def test_rejected_terminal_stop_reason_permits_a_retry(self) -> None:
        encoder = StreamEncoder()
        decoder = StreamDecoder()

        def apply(event):
            chunks, _ = encoder.apply(event)
            for chunk in chunks:
                decoder.feed(chunk)
            return chunks

        apply(MessageStart(id="r", model="m"))
        apply(ContentBlockStart(index=0, block=TextBlock(text="ok")))
        apply(ContentBlockStop(index=0))
        with self.assertRaises(ValueError):
            encoder.apply(MessageDelta(stop_reason=STOP_OTHER, usage=Usage(
                input_tokens=1, output_tokens=1,
            )))
        # A rejected event must not advance the loss ordinal (spec/20 s2.2).
        signature_chunks, signature_losses = encoder.apply(ContentBlockStart(
            index=1, block=TextBlock(text="more", signature="sig"),
        ))
        self.assertEqual([loss.path for loss in signature_losses], ["events[3].block"])
        for chunk in signature_chunks:
            decoder.feed(chunk)
        for chunk in encoder.apply(ContentBlockStop(index=1))[0]:
            decoder.feed(chunk)
        chunks = apply(MessageDelta(
            stop_reason=STOP_END_TURN,
            usage=Usage(input_tokens=1, output_tokens=1),
        ))
        self.assertEqual(
            [chunk["type"] for chunk in chunks],
            ["response.output_item.done", "response.completed"],
        )
        decoder.flush()

    def test_additional_tools_are_not_promoted_to_initial_tools(self) -> None:
        request, losses = decode_request({"model": "m", "input": [
            {"role": "user", "content": "go"},
            {"type": "additional_tools", "role": "developer", "tools": [
                {"type": "function", "name": "later", "parameters": {"type": "object"}}
            ]},
        ]})
        self.assertFalse(request.tools)
        self.assertEqual(losses, [])
        self.assertEqual(len(request.tool_change_groups), 1)
        group = request.tool_change_groups[0]
        self.assertEqual((group.message_index, group.content_index), (1, -1))
        self.assertEqual(group.parts[0].change.tool.name, "later")
        from oxa.ir.codec import dump_request, load_request
        self.assertEqual(load_request(dump_request(request)), request)

    def test_compaction_ir_preserves_null_and_tool_changes(self) -> None:
        from oxa.ir.codec import dump_request, load_request
        document = {"specVersion": "0.3.0", "model": "m", "messages": [{"role": "user", "content": [
            {"type": "compaction", "content": None, "signature": "", "tool_changes": [
                {"op": "remove", "ref": {"type": "tool_reference", "name": "old"}}
            ]}
        ]}]}
        self.assertEqual(dump_request(load_request(document)), document)

    def test_empty_additional_tools_is_no_op(self) -> None:
        with_empty = {
            "model": "m",
            "input": [
                {"type": "additional_tools", "role": "developer", "tools": []},
                {"type": "message", "role": "user", "content": "hello"},
            ],
            "tools": [
                {"type": "function", "name": "existing", "parameters": {"type": "object"}}
            ],
        }
        without_empty = {
            "model": "m",
            "input": [{"type": "message", "role": "user", "content": "hello"}],
            "tools": [
                {"type": "function", "name": "existing", "parameters": {"type": "object"}}
            ],
        }

        req, losses = decode_request(with_empty)
        expected, _ = decode_request(without_empty)
        self.assertEqual(len(req.tool_change_groups), 1)
        self.assertEqual(req.tool_change_groups[0].parts, [])
        self.assertEqual(losses, [])

    def test_empty_additional_tools_requires_explicit_array(self) -> None:
        cases = (
            {"type": "additional_tools"},
            {"type": "additional_tools", "tools": None},
            {"type": "additional_tools", "tools": "not-array"},
        )
        for item in cases:
            with self.subTest(item=item):
                wire = {
                    "model": "m",
                    "input": [
                        item,
                        {"type": "message", "role": "user", "content": "hi"},
                    ],
                }
                with self.assertRaises(ValueError):
                    decode_request(wire)

    def test_empty_additional_tools_does_not_split_runs(self) -> None:
        empty = {"type": "additional_tools", "role": "developer", "tools": []}
        call_a = {"type": "function_call", "call_id": "a", "name": "a", "arguments": "{}"}
        call_b = {"type": "function_call", "call_id": "b", "name": "b", "arguments": "{}"}
        result_a = {"type": "function_call_output", "call_id": "a", "output": "a"}
        result_b = {"type": "function_call_output", "call_id": "b", "output": "b"}

        with_empty, losses = decode_request({
            "model": "m",
            "input": [{"role": "user", "content": "hi"}, call_a, empty, call_b, result_a, result_b],
        })
        without_empty, _ = decode_request({
            "model": "m",
            "input": [{"role": "user", "content": "hi"}, call_a, call_b, result_a, result_b],
        })
        self.assertEqual([(g.message_index, g.content_index, g.parts) for g in with_empty.tool_change_groups], [(1, 1, [])])
        self.assertEqual(losses, [])

        with_split_results, losses = decode_request({
            "model": "m",
            "input": [{"role": "user", "content": "hi"}, call_a, call_b, result_a, empty, result_b],
        })
        results_baseline, _ = decode_request({
            "model": "m",
            "input": [{"role": "user", "content": "hi"}, call_a, call_b, result_a, result_b],
        })
        self.assertEqual([(g.message_index, g.content_index, g.parts) for g in with_split_results.tool_change_groups], [(2, 1, [])])
        self.assertEqual(losses, [])

    def test_additional_tools_survives_between_tool_results(self) -> None:
        change = {"type": "additional_tools", "role": "developer", "tools": []}
        wire = {"model": "m", "input": [
            {"role": "user", "content": "go"},
            {"type": "function_call", "call_id": "a", "name": "a", "arguments": "{}"},
            {"type": "function_call", "call_id": "b", "name": "b", "arguments": "{}"},
            {"type": "function_call_output", "call_id": "a", "output": "a"},
            change,
            {"type": "function_call_output", "call_id": "b", "output": "b"},
        ]}
        req, losses = decode_request(wire)
        self.assertEqual(losses, [])
        encoded, losses = encode_request(req)
        self.assertEqual(losses, [])
        self.assertEqual([item.get("type") for item in encoded["input"]][3:], ["function_call_output", "additional_tools", "function_call_output"])
        self.assertEqual(encoded["input"][4], change)

    def test_additional_tools_after_a_merged_run_uses_message_position(self) -> None:
        change = {"type": "additional_tools", "role": "developer", "tools": []}
        wire = {"model": "m", "input": [
            {"role": "user", "content": "go"},
            {"type": "function_call", "call_id": "a", "name": "a", "arguments": "{}"},
            {"type": "function_call", "call_id": "b", "name": "b", "arguments": "{}"},
            {"type": "function_call_output", "call_id": "a", "output": "a"},
            {"type": "function_call_output", "call_id": "b", "output": "b"},
            {"role": "user", "content": "continue"}, change,
        ]}
        req, losses = decode_request(wire)
        self.assertEqual(losses, [])
        self.assertEqual((req.tool_change_groups[0].message_index, req.tool_change_groups[0].content_index), (len(req.messages), -1))
        encoded, losses = encode_request(req)
        self.assertEqual(losses, [])
        self.assertEqual(encoded["input"][-1], change)

    def test_text_format_rejects_non_boolean_strict(self) -> None:
        wire = {
            "model": "gpt-4o",
            "input": "json",
            "text": {
                "format": {
                    "type": "json_schema",
                    "name": "result",
                    "schema": {"type": "object"},
                    "strict": "false",
                }
            },
        }
        with self.assertRaises(ValueError):
            decode_request(wire)

    def test_text_format_rejects_non_string_description(self) -> None:
        wire = {
            "model": "gpt-4o",
            "input": "json",
            "text": {
                "format": {
                    "type": "json_schema",
                    "name": "result",
                    "description": 17,
                    "schema": {"type": "object"},
                }
            },
        }
        with self.assertRaises(ValueError):
            decode_request(wire)

    def test_decodes_function_call_arguments_without_normalizing_their_json_text(self) -> None:
        wire = {
            "model": "gpt-4o-mini",
            "input": [
                {
                    "type": "function_call",
                    "call_id": "call_1",
                    "name": "weather",
                    "arguments": '{"temperature":1e+01}',
                }
            ],
        }
        req, losses = decode_request(wire)
        self.assertEqual(len(losses), 0)
        self.assertEqual(len(req.messages), 1)
        self.assertEqual(req.messages[0].role, ROLE_ASSISTANT)
        first_block = req.messages[0].content[0]
        self.assertIsInstance(first_block, ToolUseBlock)
        assert isinstance(first_block, ToolUseBlock)
        self.assertEqual(first_block.input, '{"temperature":1e+01}')

    def test_encodes_tool_results_before_normal_user_content_and_reports_reordering(self) -> None:
        req = Request(
            model="gpt-4o-mini",
            messages=[
                Message(
                    role=ROLE_USER,
                    content=[
                        TextBlock(text="Use the tool result."),
                        ToolResultBlock(
                            tool_use_id="call_1",
                            content=[TextBlock(text="Sunny")],
                        ),
                    ],
                )
            ],
        )
        out, losses = encode_request(req)
        self.assertTrue(any(l.reason == LOSS_DEGRADED and l.field == "ordering" for l in losses))
        self.assertEqual(len(out["input"]), 2)
        self.assertEqual(out["input"][0]["type"], "function_call_output")
        self.assertEqual(out["input"][1]["role"], "user")

    def test_encodes_refusal_with_the_required_empty_error_message(self) -> None:
        resp = Response(
            id="resp_1",
            model="gpt-4o-mini",
            content=[TextBlock(text="I cannot fulfill this request.")],
            stop_reason=STOP_REFUSAL,
            usage=Usage(input_tokens=10, output_tokens=5),
        )
        out, losses = encode_response(resp)
        self.assertEqual(out["status"], "failed")
        self.assertEqual(out["error"]["code"], "refusal")
        self.assertEqual(out["error"]["message"], "")

    def test_custom_tool_required_fields_are_not_defaulted(self) -> None:
        with self.assertRaises(ValueError):
            decode_request({"model": "m", "input": [{"type": "custom_tool_call", "call_id": "c", "name": "exec"}]})
        with self.assertRaises(ValueError):
            decode_request({"model": "m", "input": [{"type": "custom_tool_call_output", "call_id": "c"}]})
        with self.assertRaises(ValueError):
            decode_response({"id": "r", "model": "m", "status": "completed", "output": [{"type": "custom_tool_call", "call_id": "c", "name": "exec"}]})

    def test_custom_result_only_response_keeps_end_turn(self) -> None:
        # A custom tool result is not a tool call: only a call selects tool_use
        # (spec/13 N-C-3). The shared vector pins the same behavior.
        wire = {
            "id": "r", "object": "response", "status": "completed", "model": "m",
            "output": [{"type": "custom_tool_call_output", "id": "o", "status": "completed", "call_id": "c", "output": "done"}],
            "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
        }
        resp, losses = decode_response(wire)
        self.assertEqual(resp.stop_reason, STOP_END_TURN)
        self.assertEqual(losses, [])
        called, _ = decode_response({
            "id": "r", "object": "response", "status": "completed", "model": "m",
            "output": [{"type": "custom_tool_call", "id": "ct", "status": "completed", "call_id": "c", "name": "f", "input": "x"}],
        })
        self.assertEqual(called.stop_reason, STOP_TOOL_USE)

    def test_custom_output_audits_supported_parts_but_not_unsupported_descendants(self) -> None:
        wire = {
            "model": "m",
            "tools": [{"type": "custom", "name": "exec", "format": {"type": "grammar", "syntax": "regex", "definition": ".*", "extra": False}}],
            "input": [
                {"role": "user", "content": "go"},
                {"type": "custom_tool_call", "call_id": "c", "name": "exec", "input": "not JSON\r\n"},
                {"type": "custom_tool_call_output", "call_id": "c", "output": [
                    {"type": "input_text", "text": "x", "image_url": None},
                    {"type": "input_file", "file_id": "f", "text": "opaque"},
                ]},
            ],
        }
        _, losses = decode_request_json(json.dumps(wire))
        self.assertTrue(any(l.reason == LOSS_UNMAPPED_FIELD and l.path == "tools[0].format.extra" for l in losses))
        self.assertTrue(any(l.reason == LOSS_UNMAPPED_FIELD and l.path == "input[2].output[0].image_url" for l in losses))
        unsupported = [l for l in losses if l.reason == LOSS_UNSUPPORTED_SEMANTIC and l.path == "input[2].output[1]"]
        self.assertEqual(len(unsupported), 1)
        self.assertFalse(any(l.path.startswith("input[2].output[1].") for l in losses))

    def test_custom_output_content_elements_must_be_objects(self) -> None:
        # A non-object element is a structural error; only an object element
        # that cannot be expressed records a per-item loss (spec/13 N-C-2).
        with self.assertRaises(ValueError):
            decode_request({"model": "m", "input": [
                {"role": "user", "content": "go"},
                {"type": "custom_tool_call", "call_id": "c", "name": "f", "input": "x"},
                {"type": "custom_tool_call_output", "call_id": "c", "output": [{"type": "input_text", "text": "a"}, 5]},
            ]})
        with self.assertRaises(ValueError):
            decode_request({"model": "m", "input": [
                {"role": "user", "content": "go"},
                {"type": "function_call", "call_id": "c", "name": "f", "arguments": "{}"},
                {"type": "function_call_output", "call_id": "c", "output": [{"type": "input_text", "text": "a"}, 5]},
            ]})
        with self.assertRaises(ValueError):
            decode_response({"id": "r", "model": "m", "status": "completed", "output": [
                {"type": "custom_tool_call_output", "id": "o", "status": "completed", "call_id": "c",
                 "output": [{"type": "input_text", "text": "a"}, 5]},
            ]})

    def test_custom_tools_supported_in_cc_and_anthropic(self) -> None:
        req = Request(
            model="m",
            messages=[Message(role=ROLE_USER, content=[CustomToolResultBlock(tool_use_id="c", output="")])],
            tools=[Tool(name="exec", type="custom")],
            tool_choice=ToolChoice(mode="any"),
            params=Params(max_tokens=1024),
        )
        for encoder in (cc_encode_request, an_encode_request):
            wire, losses = encoder(req)
            self.assertIn("tools", wire)
            self.assertIn("tool_choice", wire)
            self.assertEqual(len(losses), 0)

        response = Response(id="r", model="m", content=[CustomToolUseBlock(id="c", name="exec", input="not JSON")], stop_reason="tool_use", usage=Usage())
        for encoder, expected in ((cc_encode_response, "tool_calls"), (an_encode_response, "tool_use")):
            wire, losses = encoder(response)
            self.assertEqual(wire["choices"][0]["finish_reason"] if encoder is cc_encode_response else wire["stop_reason"], expected)
            self.assertEqual(len(losses), 0)

        patch_req = Request(
            model="m",
            messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
            tools=[Tool(name="apply_patch", type="apply_patch")],
            tool_choice=ToolChoice(mode="any"),
        )
        for encoder in (cc_encode_request, an_encode_request):
            wire, losses = encoder(patch_req)
            self.assertNotIn("tools", wire)
            self.assertNotIn("tool_choice", wire)
            self.assertTrue(any(l.reason == LOSS_UNSUPPORTED_SEMANTIC for l in losses))

    def test_conflicting_function_declaration_not_promoted_to_custom(self) -> None:
        wire = {
            "model": "claude-3-5-sonnet-20241022",
            "max_tokens": 1024,
            "tools": [
                {
                    "name": "echo",
                    "input_schema": {
                        "type": "object",
                        "properties": {"input": {"type": "string"}, "extra": {"type": "string"}},
                        "required": ["input"],
                    },
                }
            ],
            "messages": [
                {"role": "user", "content": "hi"},
                {
                    "role": "assistant",
                    "content": [
                        {"type": "tool_use", "id": "call_1", "name": "echo", "input": {"input": "hello"}}
                    ],
                },
                {
                    "role": "user",
                    "content": [{"type": "tool_result", "tool_use_id": "call_1", "content": "ok"}],
                },
            ],
        }
        req, losses = an_decode_request(wire)
        self.assertEqual(len(losses), 0)
        self.assertEqual(req.tools[0].type, "function")
        self.assertIsInstance(req.messages[1].content[0], ToolUseBlock)
        self.assertIsInstance(req.messages[2].content[0], ToolResultBlock)

    def test_custom_tool_result_array_preserved(self) -> None:
        req = Request(
            model="m",
            messages=[
                Message(role=ROLE_USER, content=[TextBlock(text="hi")]),
                Message(role=ROLE_ASSISTANT, content=[CustomToolUseBlock(id="c", name="run", input="cmd")]),
                Message(
                    role=ROLE_USER,
                    content=[
                        CustomToolResultBlock(
                            tool_use_id="c",
                            output=[TextBlock(text="line 1"), TextBlock(text="line 2")],
                        )
                    ],
                ),
            ],
        )
        wire, losses = cc_encode_request(req)
        self.assertEqual(len(losses), 0)
        self.assertIsInstance(wire["messages"][2]["content"], list)
        self.assertEqual(len(wire["messages"][2]["content"]), 2)
        decoded, decode_losses = cc_decode_request(wire)
        self.assertEqual(len(decode_losses), 0)
        result = decoded.messages[2].content[0]
        self.assertIsInstance(result, CustomToolResultBlock)
        self.assertIsInstance(result.output, list)
        self.assertEqual(len(result.output), 2)

    def test_grammar_format_loss_on_anthropic_encode(self) -> None:
        req = Request(
            model="m",
            messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
            tools=[
                Tool(
                    name="calc",
                    type="custom",
                    format=CustomToolFormatGrammar(syntax="regex", definition="[0-9]+"),
                )
            ],
            params=Params(max_tokens=1024),
        )
        _, losses = an_encode_request(req)
        self.assertTrue(
            any(l.path == "tools[0].format" and l.reason == LOSS_UNSUPPORTED_SEMANTIC for l in losses)
        )

    def test_chatcompletions_preserves_missing_format_and_reports_unknown_format(self) -> None:
        wire_missing = {
            "model": "m",
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "custom", "custom": {"name": "c"}}],
        }
        req_missing, losses_missing = cc_decode_request(wire_missing)
        self.assertEqual(len(losses_missing), 0)
        self.assertIsNone(req_missing.tools[0].format)

        wire_unknown = {
            "model": "m",
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "custom", "custom": {"name": "c", "format": {"type": "unknown_fmt"}}}],
        }
        req_unknown, losses_unknown = cc_decode_request(wire_unknown)
        self.assertTrue(any(l.reason == LOSS_UNSUPPORTED_SEMANTIC for l in losses_unknown))
        self.assertIsNone(req_unknown.tools[0].format)

    def test_rejects_explicit_null_audio_sources(self) -> None:
        for source in ('"audio_url":null', '"file_id":null'):
            with self.assertRaises((ValueError, TypeError)):
                decode_request_json(
                    '{"model":"m","input":[{"role":"user","content":['
                    '{"type":"input_audio",' + source + "}]}]}"
                )

    def test_nested_audio_plus_extension_source_is_structural_error(self) -> None:
        for extra in ('"audio_url":"data:audio/wav;base64,QQ=="', '"file_id":"f"'):
            with self.assertRaises((ValueError, TypeError)):
                decode_request_json(
                    '{"model":"m","input":[{"role":"user","content":['
                    '{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"},'
                    + extra + "}]}]}"
                )

    def test_audio_encodes_as_data_url_by_default_and_nested_with_option(self) -> None:
        from oxa.ir import AudioBlock, AudioSource

        chat = {
            "model": "m",
            "messages": [
                {
                    "role": "user",
                    "content": [
                        {"type": "text", "text": "Listen"},
                        {"type": "input_audio", "input_audio": {"data": "QUJD", "format": "mp3"}},
                    ],
                }
            ],
        }
        req, _ = cc_decode_request(chat)

        # Default encoding is unchanged: inline audio stays a data URL.
        wire, losses = encode_request(req)
        self.assertEqual(losses, [])
        self.assertEqual(
            wire["input"][0]["content"][1],
            {"type": "input_audio", "audio_url": "data:audio/mpeg;base64,QUJD"},
        )

        wire, losses = encode_request(req, official_audio_output=True)
        self.assertEqual(losses, [])
        self.assertEqual(
            wire["input"][0]["content"][1],
            {"type": "input_audio", "input_audio": {"data": "QUJD", "format": "mp3"}},
        )

        # Other inline MIME keeps the data URL even with the option enabled.
        request = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        AudioBlock(source=AudioSource(type="inline", media_type="audio/ogg", data="QQ=="))
                    ],
                )
            ],
        )
        wire, losses = encode_request(request, official_audio_output=True)
        self.assertEqual(losses, [])
        self.assertEqual(
            wire["input"][0]["content"][0],
            {"type": "input_audio", "audio_url": "data:audio/ogg;base64,QQ=="},
        )

    def test_audio_in_assistant_history_is_dropped_without_validating_payload(self) -> None:
        for source in (42, None, ["QQ==", "wav"], {"data": "QQ==", "format": "wav"}):
            req, losses = decode_request(
                {
                    "model": "m",
                    "input": [
                        {"role": "user", "content": "go"},
                        {
                            "role": "assistant",
                            "content": [{"type": "output_text", "text": "keep"}, {"type": "input_audio", "input_audio": source}],
                        },
                    ],
                }
            )
            self.assertEqual([block.text for block in req.messages[1].content], ["keep"])
            self.assertEqual(
                [(l.path, l.reason) for l in losses],
                [("input[1].content[1]", LOSS_UNSUPPORTED_SEMANTIC)],
            )

    def test_encoding_ir_stop_other_is_a_structural_error(self) -> None:
        resp = Response(
            id="resp_1",
            model="gpt-4o-mini",
            content=[TextBlock(text="hi")],
            stop_reason=STOP_OTHER,
            usage=Usage(input_tokens=0, output_tokens=0),
        )
        with self.assertRaises(ValueError) as cm:
            encode_response(resp)
        self.assertIn("no Responses equivalent", str(cm.exception))


def test_literal_root_key_and_dropped_audio_keep_source_order() -> None:
    from oxa.openai.responses import decode_request_json

    content = [
        {"type": "input_text", "text": "go", "earlier": True},
        {"type": "input_audio", "audio_url": "https://example.test/clip"},
    ]
    key = "input[0].content[1]"
    first = json.dumps(
        {key: False, "model": "m", "input": [{"role": "user", "content": content}]}
    )
    last = json.dumps(
        {
            "model": "m",
            "input": [{"role": "user", "content": content}],
            "after": True,
            key: False,
        }
    )
    cases = [
        (
            first,
            [
                (key, key, "unmapped-field"),
                ("input[0].content[0].earlier", "earlier", "unmapped-field"),
                ("input[0].content[1]", "type", "unsupported-semantic"),
            ],
        ),
        (
            last,
            [
                ("input[0].content[0].earlier", "earlier", "unmapped-field"),
                ("input[0].content[1]", "type", "unsupported-semantic"),
                ("after", "after", "unmapped-field"),
                (key, key, "unmapped-field"),
            ],
        ),
    ]
    for raw, expected in cases:
        _, losses = decode_request_json(raw)
        assert [(loss.path, loss.field, loss.reason) for loss in losses] == expected


class ResponsesUsageAliasTest(unittest.TestCase):
        def test_usage_detail_legacy_spelling_rules(self) -> None:
            base = {
                "id": "r",
                "object": "response",
                "status": "completed",
                "model": "m",
                "output": [{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "OK"}]}],
                "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
            }

            def body(usage_extra):
                return {**base, "usage": {**base["usage"], **usage_extra}}

            with self.assertRaises(TypeError):
                decode_response(body({"input_token_details": "bad"}))
            response, losses = decode_response(body({"input_token_details": None}))
            self.assertEqual(losses, [])
            self.assertIsNone(response.usage.input_tokens_details)
            with self.assertRaises(ValueError):
                decode_response(
                    body({"input_tokens_details": {"cached_tokens": 1}, "input_token_details": {"cached_tokens": 2}})
                )
            for bad in (1.5, True, "3", None):
                with self.assertRaises(TypeError):
                    decode_response(body({"input_tokens_details": {"cached_tokens": bad}}))


if __name__ == "__main__":
    unittest.main()


class ResponsesStreamUsageAliasTest(unittest.TestCase):
    def test_rejected_terminal_usage_can_be_retried(self) -> None:
        from oxa.openai.responses.streamin import StreamDecoder

        decoder = StreamDecoder()
        base = {
            "id": "r",
            "object": "response",
            "status": "completed",
            "model": "m",
            "output": [],
            "usage": {"input_tokens": 10, "output_tokens": 2, "total_tokens": 12},
        }
        decoder.feed({"type": "response.created", "response": {**base, "status": "in_progress"}})
        bad = {
            **base,
            "usage": {
                **base["usage"],
                "input_tokens_details": {"cached_tokens": 2},
                "input_token_details": {"cached_tokens": 3},
            },
        }
        with self.assertRaises(ValueError):
            decoder.feed({"type": "response.completed", "response": bad})
        events = decoder.feed({"type": "response.completed", "response": base})
        self.assertEqual([event.type for event in events], ["message_delta", "message_done"])
        self.assertEqual(decoder.flush(), [])

        null_decoder = StreamDecoder()
        null_decoder.feed({"type": "response.created", "response": {**base, "status": "in_progress"}})
        null_events = null_decoder.feed(
            {
                "type": "response.completed",
                "response": {**base, "usage": {**base["usage"], "input_token_details": None}},
            }
        )
        self.assertEqual([event.type for event in null_events], ["message_delta", "message_done"])


class ResponsesUsageCountTest(unittest.TestCase):
    def test_detail_count_missing_or_out_of_range_is_an_error(self) -> None:
        base = {
            "id": "r",
            "object": "response",
            "status": "completed",
            "model": "m",
            "output": [],
            "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
        }

        def body(details):
            return {**base, "usage": {**base["usage"], **details}}

        for name in ("input_tokens_details", "input_token_details"):
            with self.assertRaises(TypeError):
                decode_response(body({name: {}}))
            for bad in (-1, 2**63):
                with self.assertRaises(TypeError):
                    decode_response(body({name: {"cached_tokens": bad}}))

    def test_null_usage_is_absent(self) -> None:
        from oxa.openai.responses.streamin import StreamDecoder

        base = {"id": "r", "object": "response", "status": "completed", "model": "m", "output": []}
        response, losses = decode_response({**base, "usage": None})
        self.assertEqual(losses, [])
        self.assertEqual(response.usage.input_tokens, 0)

        decoder = StreamDecoder()
        decoder.feed({"type": "response.created", "response": {**base, "status": "in_progress"}})
        events = decoder.feed({"type": "response.completed", "response": {**base, "usage": None}})
        self.assertEqual([event.type for event in events], ["message_delta", "message_done"])
        self.assertEqual(events[0].usage.input_tokens, 0)


class ResponsesUsageTotalsTest(unittest.TestCase):
    def test_negative_or_out_of_range_totals_are_errors_on_both_paths(self) -> None:
        from oxa.openai.responses.streamin import StreamDecoder

        base = {"id": "r", "object": "response", "status": "completed", "model": "m", "output": []}
        for totals in (
            {"input_tokens": -1, "output_tokens": 0, "total_tokens": -1},
            {"input_tokens": 2**63, "output_tokens": 0, "total_tokens": 0},
        ):
            with self.assertRaises(TypeError):
                decode_response({**base, "usage": totals})
            decoder = StreamDecoder()
            decoder.feed({"type": "response.created", "response": {**base, "status": "in_progress"}})
            with self.assertRaises(TypeError):
                decoder.feed({"type": "response.completed", "response": {**base, "usage": totals}})

    def test_non_object_usage_is_an_error_on_both_paths(self) -> None:
        from oxa.openai.responses.streamin import StreamDecoder

        base = {"id": "r", "object": "response", "status": "completed", "model": "m", "output": []}
        for shape in ([], False, "usage"):
            with self.assertRaises(TypeError):
                decode_response({**base, "usage": shape})
            decoder = StreamDecoder()
            decoder.feed({"type": "response.created", "response": {**base, "status": "in_progress"}})
            with self.assertRaises(TypeError):
                decoder.feed({"type": "response.completed", "response": {**base, "usage": shape}})


class ResponsesStrictFlagTest(unittest.TestCase):
    """The strict-schema flags are keyword-only, so a positional call fails
    instead of silently selecting a different encoder (spec/23 N-SC-2)."""

    def _request(self) -> Request:
        return Request(
            model="m",
            messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
        )

    def test_positional_strict_flags_are_rejected(self) -> None:
        with self.assertRaises(TypeError):
            encode_request(self._request(), None, False, True)
        with self.assertRaises(TypeError):
            encode_request(self._request(), None, False, False, "named")

    def test_keyword_strict_flag_still_selects_the_strict_encoder(self) -> None:
        # A schema the strict encoder must refuse. The default encoder writes
        # it, so the assertion fails if the flag is ignored.
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"maxLength":1e2}}]}'
        )
        request, _ = decode_request_json(raw)
        document, _ = encode_request(request)
        self.assertIsNotNone(document)
        refused, losses = encode_request(request, strict_schema=True)
        self.assertIsNone(refused)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )
