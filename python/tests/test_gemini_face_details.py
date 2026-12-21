"""Focused Gemini face behaviors not pinned by the golden vectors."""

import json
import unittest
from dataclasses import replace

from oxa.google.gemini import (
    StreamDecoder,
    StreamEncoder,
    decode_request,
    decode_response,
    encode_request,
    encode_response,
)
from oxa.ir import (
    AudioBlock,
    AudioSource,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    InputJsonDelta,
    Message,
    MessageStart,
    NativeAnnotation,
    Request,
    Response,
    SignatureDelta,
    TextBlock,
    ThinkingBlock,
    Usage,
    ToolUseBlock,
    load_request,
)
from oxa.openai.chatcompletions import StreamEncoder as ChatStreamEncoder


class GeminiFaceDetailsTest(unittest.TestCase):
    def test_encode_rejects_invalid_audio_sources(self) -> None:
        request = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        AudioBlock(
                            source=AudioSource(
                                type="inline", media_type="audio/wav"
                            )
                        )
                    ],
                )
            ],
        )
        with self.assertRaises(Exception):
            encode_request(request)
        request = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        AudioBlock(
                            source=AudioSource(
                                type="inline",
                                media_type="audio/wav",
                                data="QQ==",
                            ),
                            native=(
                                NativeAnnotation(
                                    source="openai",
                                    kind="prompt_cache_breakpoint",
                                    value="{}",
                                ),
                            ),
                        )
                    ],
                )
            ],
        )
        with self.assertRaises(Exception):
            encode_request(request)
        request = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        AudioBlock(
                            source=AudioSource(
                                type="inline",
                                media_type="audio/wav",
                                data="QQ==",
                                provider="openai",
                                reference_type="file_id",
                                value="fixture",
                            )
                        )
                    ],
                )
            ],
        )
        with self.assertRaises(Exception):
            encode_request(request)
        request = Request(
            model="m",
            messages=[
                Message(
                    role="user",
                    content=[
                        AudioBlock(
                            source=AudioSource(
                                type="inline",
                                media_type="audio/wav",
                                data=7,
                            )
                        )
                    ],
                )
            ],
        )
        with self.assertRaises(Exception):
            encode_request(request)

    def test_response_audio_with_non_string_source_is_structural(self) -> None:
        from oxa.google.gemini import decode_response_json

        raw = (
            '{"candidates":[{"content":{"parts":[{"text":"ok"},'
            '{"inlineData":{"mimeType":"audio/wav","data":false}}]},'
            '"finishReason":"STOP"}]}'
        )
        with self.assertRaises(Exception):
            decode_response_json(raw)

    def test_invalid_tool_answer_turns(self) -> None:
        from oxa.google.gemini import decode_request_json

        prefix = (
            '{"contents":[{"parts":[{"text":"go"}]},'
            '{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"}}]}'
        )
        for suffix in (
            ']}',
            ',{"role":"user","parts":[{"text":"next"}]}]}',
            ',{"role":"model","parts":[{"functionResponse":'
            '{"id":"a","name":"f","response":{"output":"ok"}}}]}]}',
        ):
            with self.subTest(suffix=suffix):
                with self.assertRaisesRegex(ValueError, "preceding assistant calls"):
                    decode_request_json(prefix + suffix)

    def test_cross_turn_function_response_is_rejected(self) -> None:
        from oxa.google.gemini import decode_request_json

        wire = (
            '{"model":"m","contents":[{"parts":[{"text":"go"}]},'
            '{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}}}]},'
            '{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":['
            '{"functionCall":{"id":"a","name":"f","args":{}}},'
            '{"functionCall":{"id":"b","name":"f","args":{}}}]},'
            '{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f",'
            '"response":{"output":"A"}}},{"functionResponse":{"id":"c","name":"f",'
            '"response":{"output":"C"}}}]}]}'
        )
        with self.assertRaisesRegex(ValueError, "preceding assistant calls"):
            decode_request_json(wire)

    def test_function_response_preserves_compact_source(self) -> None:
        from oxa.google.gemini import decode_request_json, encode_request_json

        body = r'{"output": { "2" : 1.00, "1": [1e400,{"z":"\u0061"}] }}'
        wire = (
            '{"model":"m","contents":[{"parts":[{"text":"go"}]},'
            '{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}},'
            '"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":'
            '{"id":"a","name":"f","response":' + body + '}}]}]}'
        )
        request, losses = decode_request_json(wire)
        self.assertEqual(losses, [])
        self.assertEqual(request.messages[2].content[0].content[0].text,
                         r'{"2":1.00,"1":[1e400,{"z":"\u0061"}]}')
        encoded, _ = encode_request_json(request)
        self.assertIn(body, encoded)

    def test_pdf_url_uses_schema_valid_ir_shape(self) -> None:
        from oxa.ir import dump_request
        req, _ = decode_request({"model": "m", "contents": [{"role": "user", "parts": [{"fileData": {"mimeType": "application/pdf", "fileUri": "https://example.com/a.pdf"}}]}]})
        self.assertEqual(dump_request(req)["messages"][0]["content"][0], {"type": "document", "url": "https://example.com/a.pdf"})

    def test_thinking_budget_projects_effort_and_round_trips(self) -> None:
        req, losses = decode_request(
            {
                "model": "m",
                "contents": [{"role": "user", "parts": [{"text": "hi"}]}],
                "generationConfig": {"thinkingConfig": {"thinkingBudget": 8192}},
            }
        )
        self.assertEqual(losses, [])
        self.assertEqual(req.params.reasoning_effort, "medium")
        self.assertEqual(len(req.native), 1)
        ann = req.native[0]
        self.assertEqual(
            (ann.source, ann.kind, ann.value),
            ("google", "thinking_budget", "8192"),
        )
        self.assertIsNotNone(ann.projection)
        self.assertEqual(
            (ann.projection.origin, ann.projection.effort), ("budget", "medium")
        )
        wire, encode_losses = encode_request(req)
        self.assertEqual(encode_losses, [])
        self.assertEqual(
            wire["generationConfig"], {"thinkingConfig": {"thinkingBudget": 8192}}
        )

    def test_dropped_tool_choice_is_omitted(self) -> None:
        request = load_request(
            {
                "specVersion": "0.3.0",
                "model": "m",
                "messages": [
                    {"role": "user", "content": [{"type": "text", "text": "Go"}]}
                ],
                "tools": [
                    {
                        "type": "custom",
                        "name": "code_exec",
                        "description": "Executes text verbatim.",
                        "format": {"type": "text"},
                    }
                ],
                "tool_choice": {
                    "mode": "tool",
                    "name": "code_exec",
                    "tool_type": "custom",
                },
            }
        )
        wire, losses = encode_request(request)
        self.assertNotIn("toolConfig", wire)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason, loss.detail) for loss in losses],
            [
                (
                    "tools[0]",
                    "type",
                    "unsupported-semantic",
                    "Gemini has no custom tool representation",
                ),
                (
                    "tool_choice",
                    "tool_choice",
                    "unsupported-semantic",
                    "Gemini tool choice names a dropped tool",
                ),
            ],
        )

    def test_empty_text_survives_nonstream_round_trip(self) -> None:
        request, losses = decode_request({"contents": [{"parts": [{"text": ""}]}]})
        self.assertEqual(losses, [])
        self.assertEqual(len(request.messages[0].content), 1)
        wire, _ = encode_request(request)
        self.assertEqual(wire["contents"][0]["parts"], [{"text": ""}])

    def test_changed_response_schema_uses_current_value(self) -> None:
        request, _ = decode_request(
            {
                "model": "m",
                "contents": [{"parts": [{"text": "hi"}]}],
                "generationConfig": {"responseSchema": {"type": "STRING", "enum": ["A"]}},
            }
        )
        fmt = request.params.response_format
        edited = replace(
            request,
            params=replace(
                request.params,
                response_format=replace(
                    fmt,
                    schema={"type": "STRING", "enum": ["B"]},
                    schema_raw=None,
                ),
            ),
        )
        wire, losses = encode_request(edited)
        self.assertEqual(losses, [])
        self.assertEqual(
            wire["generationConfig"]["responseSchema"], {"type": "STRING", "enum": ["B"]}
        )

    def test_response_schema_sidecar_mismatch_is_rejected(self) -> None:
        request, _ = decode_request(
            {
                "model": "m",
                "contents": [{"parts": [{"text": "hi"}]}],
                "generationConfig": {"responseSchema": {"type": "STRING", "enum": ["A"]}},
            }
        )
        fmt = request.params.response_format
        edited = replace(
            request,
            params=replace(
                request.params,
                response_format=replace(fmt, schema={"type": "STRING", "enum": ["B"]}),
            ),
        )
        with self.assertRaises(ValueError):
            encode_request(edited)

    def test_both_response_schema_dialects_are_rejected(self) -> None:
        request, _ = decode_request(
            {
                "model": "m",
                "contents": [{"parts": [{"text": "hi"}]}],
                "generationConfig": {"responseSchema": {"type": "STRING"}},
            }
        )
        other = NativeAnnotation(
            source="google", kind="response_json_schema", value='{"type":"STRING"}'
        )
        for native in ([*request.native, other], [other, *request.native]):
            with self.assertRaises(ValueError):
                encode_request(replace(request, native=native))
        # The rule does not depend on params being present.
        with self.assertRaises(ValueError):
            encode_request(replace(request, params=None, native=[*request.native, other]))

    def test_tool_with_both_response_schema_dialects_is_rejected(self) -> None:
        request, _ = decode_request(
            {
                "model": "m",
                "contents": [{"parts": [{"text": "hi"}]}],
                "tools": [
                    {"functionDeclarations": [{"name": "f", "response": {"type": "STRING"}}]}
                ],
            }
        )
        tool = request.tools[0]
        other = NativeAnnotation(
            source="google", kind="response_json_schema", value='{"type":"STRING"}'
        )
        for native in ([*tool.native, other], [other, *tool.native]):
            with self.assertRaises(ValueError):
                encode_request(replace(request, tools=[replace(tool, native=native)]))

    def test_orphan_response_schema_is_not_written(self) -> None:
        request, _ = decode_request(
            {
                "model": "m",
                "contents": [{"parts": [{"text": "hi"}]}],
                "generationConfig": {"responseSchema": {"type": "STRING"}},
            }
        )
        orphan = replace(request, params=replace(request.params, response_format=None))
        wire, losses = encode_request(orphan)
        self.assertEqual(losses, [])
        self.assertNotIn("generationConfig", wire)

    def test_stream_unowned_signature_is_reported(self) -> None:
        decoder = StreamDecoder()
        events = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"parts":[{"text":"","thoughtSignature":"sig"}]},"finishReason":"STOP"}]}'
        )
        self.assertFalse(any(isinstance(event, ContentBlockStart) for event in events))
        self.assertEqual(
            [(loss.field, loss.reason) for loss in decoder.losses()],
            [("thoughtSignature", "unsupported-semantic")],
        )

    def test_each_preview_call_reports_a_loss(self) -> None:
        decoder = StreamDecoder()
        decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"parts":[{"functionCall":{"id":"a","name":"f","partialArgs":[]}},'
            '{"functionCall":{"id":"b","name":"g","partialArgs":[]}}]},"finishReason":"STOP"}]}'
        )
        self.assertEqual(len(decoder.losses()), 2)

    def test_function_call_args_reject_invalid_json_constants(self) -> None:
        """NaN/Infinity in tool arguments are structural errors on both encoders."""
        from oxa.ir import (
            ContentBlockStart,
            ContentBlockStop,
            MessageStart,
            ToolUseBlock,
        )
        from oxa.google.gemini import StreamEncoder, encode_request, encode_request_json
        from oxa.google.gemini.encode import GeminiEncodeError
        from oxa.google.gemini.streamout import GeminiStreamEncodeError

        from oxa.ir import ToolResultBlock, TextBlock

        call = ToolUseBlock(id="c", name="f", input='{"n":NaN}')
        request = Request(
            model="m",
            messages=[
                Message("user", [TextBlock(text="x")]),
                Message("assistant", [call]),
                Message("user", [ToolResultBlock(tool_use_id="c", content=[TextBlock(text="ok")])]),
            ],
        )
        for encode in (encode_request, encode_request_json):
            with self.assertRaises(ValueError):
                encode(request)
        for method in ("apply", "apply_json"):
            encoder = StreamEncoder()
            apply = getattr(encoder, method)
            apply(MessageStart(id="r", model="m"))
            apply(ContentBlockStart(index=0, block=call))
            for _ in range(2):
                with self.assertRaises(GeminiStreamEncodeError) as caught:
                    apply(ContentBlockStop(index=0))
                self.assertIn("functionCall args", str(caught.exception))


    def test_function_call_argument_bytes_survive_json_output(self) -> None:
        from oxa.google.gemini import decode_request_json, encode_request_json

        raw = (
            '{"contents":[{"parts":[{"text":"go"}]},'
            '{"role":"model","parts":[{"functionCall":{"name":"f",'
            '"args":{ "z" : 1.234567890123456789e+02 }},"thoughtSignature":"s"}]},'
            '{"role":"user","parts":[{"functionResponse":{"name":"f",'
            '"response":{"output":"ok"}}}]}]}'
        )
        request, _ = decode_request_json(raw)
        output, _ = encode_request_json(request)
        self.assertIn('"args":{ "z" : 1.234567890123456789e+02 }', output)

    def test_stream_function_call_bytes_survive_json_output(self) -> None:
        encoder = StreamEncoder()
        events = [
            MessageStart(id="r", model="m"),
            ContentBlockStart(
                index=0,
                block=ToolUseBlock(id="c", name="f", input='{ "z" : 1.234567890123456789e+02 }'),
            ),
            ContentBlockStop(index=0),
        ]
        chunks = []
        for event in events:
            output, _ = encoder.apply_json(event)
            chunks.extend(output)
        self.assertTrue(
            any('"args":{ "z" : 1.234567890123456789e+02 }' in chunk for chunk in chunks)
        )

    def test_preview_continuation_is_never_replayed(self) -> None:
        d = StreamDecoder()
        d.feed_json('{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","partialArgs":[],"willContinue":true}}]}}]}')
        events = d.feed_json('{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{"x":1}}}]},"finishReason":"STOP"}]}')
        self.assertFalse(any(isinstance(e, ContentBlockStart) and isinstance(e.block, ToolUseBlock) for e in events))
        self.assertEqual(len(d.losses()), 1)

    def test_synthetic_ids_differ_across_chunks(self) -> None:
        d = StreamDecoder()
        d.feed_json('{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"a","args":{}}}]}}]}')
        events = d.feed_json('{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"b","args":{}}}]},"finishReason":"STOP"}]}')
        ids = [e.block.id for e in events if isinstance(e, ContentBlockStart) and isinstance(e.block, ToolUseBlock)]
        self.assertEqual(len(ids), 2)
        self.assertEqual(len(set(ids)), 2)

    def test_stream_rejects_model_change(self) -> None:
        d = StreamDecoder()
        d.feed({"responseId": "r", "modelVersion": "first"})
        with self.assertRaises(ValueError):
            d.feed({"responseId": "r", "modelVersion": "second"})

    def test_audio_media_conflicts_and_nested_loss_order(self) -> None:
        from oxa.google.gemini import decode_request_json, decode_response_json

        conflict = {"inlineData": {"mimeType": "audio/wav", "data": "QQ=="},
                    "fileData": {"mimeType": "audio/wav", "fileUri": "fixture"}}
        for parts in ([conflict], [{"functionResponse": {"name": "f", "id": "c",
                      "response": {"output": ""}, "parts": [conflict]}}]):
            contents = [{"role": "user", "parts": [{"text": "go"}]},
                        {"role": "model", "parts": [{"functionCall": {"name": "f", "id": "c"}}]},
                        {"role": "user", "parts": parts}]
            with self.assertRaisesRegex(ValueError, "multiple media sources"):
                decode_request_json(json.dumps({"model": "m", "contents": contents}))
        raw = '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}]}'
        _, losses = decode_request_json(raw)
        self.assertEqual([loss.path for loss in losses], [
            "contents[0].parts[0].inlineData.nested", "contents[0].parts[0].sibling"])
        dotted = raw[:-1] + ',"contents[0].parts[0].inlineData.nested":false}'
        _, dotted_losses = decode_request_json(dotted)
        self.assertEqual([(loss.path, loss.field) for loss in dotted_losses], [
            ("contents[0].parts[0].inlineData.nested", "nested"),
            ("contents[0].parts[0].sibling", "sibling"),
            ("contents[0].parts[0].inlineData.nested", "contents[0].parts[0].inlineData.nested")])
        dropped = '{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"sibling":false}]}]}'
        _, dropped_losses = decode_request_json(dropped)
        self.assertEqual([(loss.path, loss.reason) for loss in dropped_losses], [
            ("contents[1].parts[0]", "unsupported-semantic")])
        response = '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f"}},{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]}}]},"finishReason":"STOP"}]}'
        decoded, response_losses = decode_response_json(response)
        self.assertEqual([block.type for block in decoded.content[1].content], [])
        self.assertEqual(len(response_losses), 1)
        self.assertEqual(response_losses[0].path,
                         "candidates[0].content.parts[1].functionResponse.parts[0]")

    def test_image_url_without_mime_is_omitted(self) -> None:
        request = load_request(
            {
                "specVersion": "0.3.0",
                "model": "m",
                "messages": [
                    {
                        "role": "user",
                        "content": [
                            {"type": "text", "text": "look"},
                            {"type": "image", "url": "https://example.test/picture"},
                        ],
                    }
                ],
            }
        )
        wire, losses = encode_request(request)
        self.assertEqual(wire, {"contents": [{"role": "user", "parts": [{"text": "look"}]}]})
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [("messages[0].content[1]", "media_type", "unsupported-semantic")],
        )

    def test_dotted_media_members_and_empty_mime(self) -> None:
        from oxa.google.gemini import decode_request_json

        raw = '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","x.y":false},"after":true}]}]}'
        _, losses = decode_request_json(raw)
        self.assertEqual([loss.field for loss in losses], ["x.y", "after"])
        with self.assertRaisesRegex(ValueError, "mimeType must not be empty"):
            decode_request_json(
                '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"","data":"QQ=="}}]}]}'
            )

    def test_response_losses_follow_source_order(self) -> None:
        from oxa.google.gemini import decode_response_json

        raw = '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{},"callExtra":null},"partExtra":false},{"functionResponse":{"id":"c","name":"f","response":{"output":"ok"},"parts":[{"text":"detail","nestedExtra":1}],"afterParts":0}}]},"finishReason":"STOP"}]}'
        _, losses = decode_response_json(raw)
        self.assertEqual([loss.field for loss in losses],
                         ["callExtra", "partExtra", "nestedExtra", "afterParts"])

    def test_function_object_members_and_response_native(self) -> None:
        from oxa.google.gemini import decode_request_json, decode_response_json

        request = '{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{},"callInner":1}}]},{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"},"respInner":1}}]}]}'
        _, losses = decode_request_json(request)
        self.assertEqual([(loss.path, loss.field) for loss in losses], [
            ("contents[1].parts[0].functionCall.callInner", "callInner"),
            ("contents[2].parts[0].functionResponse.respInner", "respInner"),
        ])
        response = '{"responseId":"resp_fr","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}},{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}'
        decoded, response_losses = decode_response_json(response)
        self.assertEqual(response_losses, [])
        self.assertEqual(decoded.content[1].native, ())

    def test_image_media_metadata_reports_losses_at_exact_paths(self) -> None:
        from oxa.google.gemini import decode_request_json

        raw = '{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAA","displayName":"cat.png","mediaExtra":1}},{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.test/a.pdf","fileExtra":2}}]}],"model":"gemini-2.5-flash"}'
        _, losses = decode_request_json(raw)
        self.assertEqual([(loss.path, loss.field) for loss in losses], [
            ("contents[0].parts[0].inlineData.displayName", "displayName"),
            ("contents[0].parts[0].inlineData.mediaExtra", "mediaExtra"),
            ("contents[0].parts[1].fileData.fileExtra", "fileExtra"),
        ])

    def test_function_response_parts_decode_to_additional_blocks(self) -> None:
        raw = json.dumps(
            {
                "contents": [
                    {
                        "role": "model",
                        "parts": [
                            {
                                "functionCall": {"id": "c1", "name": "weather", "args": {}},
                                "thoughtSignature": "SIG",
                            }
                        ],
                    },
                    {
                        "role": "user",
                        "parts": [
                            {
                                "functionResponse": {
                                    "id": "c1",
                                    "name": "weather",
                                    "response": {"output": ""},
                                    "parts": [
                                        {"text": "detail"},
                                        {
                                            "inlineData": {
                                                "mimeType": "image/png",
                                                "data": "QQ==",
                                            }
                                        },
                                    ],
                                }
                            }
                        ],
                    },
                ]
            }
        )
        request, losses = decode_request(json.loads(raw), raw)
        self.assertEqual(losses, [])
        result = next(
            block
            for message in request.messages
            for block in message.content
            if getattr(block, "type", "") == "tool_result"
        )
        self.assertEqual(len(result.content), 2)
        self.assertEqual(result.content[0].text, "detail")
        self.assertEqual(result.content[1].data, "QQ==")

    def test_encode_multiblock_tool_result_writes_parts(self) -> None:
        request = load_request(
            {
                "specVersion": "0.3.0",
                "model": "m",
                "messages": [
                    {"role": "user", "content": [{"type": "text", "text": "go"}]},
                    {
                        "role": "assistant",
                        "content": [
                            {
                                "type": "tool_use",
                                "id": "c1",
                                "name": "weather",
                                "input": '{"city":"Paris"}',
                                "signature": "SIG",
                            }
                        ],
                    },
                    {
                        "role": "user",
                        "content": [
                            {
                                "type": "tool_result",
                                "tool_use_id": "c1",
                                "content": [
                                    {"type": "text", "text": "detail"},
                                    {
                                        "type": "image",
                                        "media_type": "image/png",
                                        "data": "QQ==",
                                    },
                                ],
                            }
                        ],
                    },
                ],
            }
        )
        wire, losses = encode_request(request)
        self.assertEqual(losses, [])
        response = wire["contents"][2]["parts"][0]["functionResponse"]
        self.assertEqual(response["response"], {"output": ""})
        self.assertEqual(response["parts"][1]["inlineData"]["data"], "QQ==")

    def test_stream_json_feed_keeps_raw_function_arguments(self) -> None:
        decoder = StreamDecoder()
        events = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"role":"model","parts":[{"functionCall":'
            '{"name":"f","args":{ "x" : 1e+02 }}}]},"finishReason":"STOP"}]}'
        )
        start = next(e for e in events if isinstance(e, ContentBlockStart))
        self.assertEqual(start.block.input, '{ "x" : 1e+02 }')

    def test_stream_encoder_omits_synthetic_ids_and_preserves_args(self) -> None:
        encoder = StreamEncoder()
        events = [
            MessageStart(id="r", model="m"),
            ContentBlockStart(
                index=0,
                block=ToolUseBlock(
                    id="gemini_call_0_0",
                    name="f",
                    input='{"x":1e+02}',
                    signature="SIG",
                ),
            ),
            ContentBlockDelta(index=0, delta=InputJsonDelta(partial_json='{"x":')),
            ContentBlockDelta(index=0, delta=InputJsonDelta(partial_json="1e+02}")),
            ContentBlockStop(index=0),
        ]
        chunks = []
        for ev in events:
            produced, _ = encoder.apply(ev)
            chunks.extend(produced)
        part = chunks[-1]["candidates"][0]["content"]["parts"][0]
        self.assertNotIn("id", part["functionCall"])
        self.assertEqual(part["thoughtSignature"], "SIG")

    def test_rejects_empty_audio_and_audits_nested_media_fields(self) -> None:
        from oxa.google.gemini import decode_request_json

        for part in (
            '{"inlineData":{"mimeType":"audio/wav","data":""}}',
            '{"fileData":{"mimeType":"audio/wav","fileUri":""}}',
            '{"inlineData":{"mimeType":"audio/","data":"QQ=="}}',
            '{"fileData":{"mimeType":"audio/","fileUri":"https://example.test/f"}}',
        ):
            with self.assertRaisesRegex(ValueError, "must not be empty"):
                decode_request_json(
                    '{"model":"m","contents":[{"role":"user","parts":[' + part + "]}]}"
                )
        _, losses = decode_request_json(
            '{"model":"m","contents":[{"role":"user","parts":['
            '{"inlineData":{"mimeType":"audio/wav","extension":true,'
            '"displayName":"clip","data":"QQ=="}},'
            '{"fileData":{"mimeType":"audio/wav","fileUri":"fixture",'
            '"extension":false}}]}]}'
        )
        self.assertEqual(
            [(loss.path, loss.reason) for loss in losses],
            [
                ("contents[0].parts[0].inlineData.extension", "unmapped-field"),
                ("contents[0].parts[0].inlineData.displayName", "unmapped-field"),
                ("contents[0].parts[1].fileData.extension", "unmapped-field"),
            ],
        )

    def test_thinking_start_signature_reports_at_block_path(self) -> None:
        encoder = ChatStreamEncoder()
        encoder.apply(MessageStart(id="r", model="m"))
        _, losses = encoder.apply(
            ContentBlockStart(index=0, block=ThinkingBlock(thinking="", signature="SIG"))
        )
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].path, "events[1].block")
        produced, losses = encoder.apply(
            ContentBlockDelta(index=0, delta=SignatureDelta(signature="SIG2"))
        )
        self.assertEqual(produced, [])
        self.assertEqual(losses, [])

    def test_duplicate_synthetic_ids_across_turns_are_structural(self) -> None:
        raw = (
            '{"specVersion":"0.3.0","model":"m","messages":['
            '{"role":"user","content":[{"type":"text","text":"Q"}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"weather","input":"{}"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"A"}]}]},'
            '{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"clock","input":"{}"}]},'
            '{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"B"}]}]}'
            "]}"
        )
        request = load_request(raw)
        with self.assertRaisesRegex(Exception, "duplicate tool-use id"):
            encode_request(request)


    def test_stream_usage_preflight_and_terminal_rollback(self) -> None:
        from oxa.google.gemini.streamin import GeminiStreamError

        decoder = StreamDecoder()
        invalid_usages = (
            '{"promptTokenCount":1,"candidatesTokenCount":-1}',
            '{"promptTokenCount":1,"candidatesTokenCount":2,"thoughtsTokenCount":-1}',
            '{"promptTokenCount":1,"candidatesTokenCount":9223372036854775807,"thoughtsTokenCount":1}',
        )
        for usage in invalid_usages:
            raw = (
                '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
                '{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":'
                + usage
                + "}"
            )
            with self.subTest(usage=usage), self.assertRaises(ValueError):
                decoder.feed_json(raw)
            self.assertEqual(decoder.losses(), [])
        events = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":'
            '{"promptTokenCount":1,"candidatesTokenCount":2,"vendor":3}}'
        )
        self.assertEqual(events[0].id, "r")
        refusal = decoder.feed_json(
            '{"responseId":"r","modelVersion":"m","promptFeedback":'
            '{"blockReason":"SAFETY"}}'
        )
        delta = next(event for event in refusal if event.type == "message_delta")
        self.assertEqual(delta.stop_reason, "refusal")
        self.assertEqual(delta.usage.input_tokens, 1)
        self.assertEqual(delta.usage.output_tokens, 2)
        self.assertIn(
            ("usageMetadata.vendor", "unmapped-field"),
            {(loss.path, loss.reason) for loss in decoder.losses()},
        )

        retry = StreamDecoder()
        with self.assertRaises(GeminiStreamError):
            retry.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
                '{"role":"model","parts":[{}]}}]}'
            )
        events = retry.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}'
        )
        self.assertEqual(events[0].id, "r")

        rollback = StreamDecoder()
        rollback.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}}]}}]}'
        )
        with self.assertRaises(GeminiStreamError):
            rollback.feed_json(
                '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
                '{"role":"model","parts":[{"functionCall":{"id":"c2","name":"g","args":{}}},'
                '{}]},"finishReason":"STOP"}]}'
            )
        self.assertEqual(rollback.losses(), [])
        events = rollback.feed_json(
            '{"responseId":"r","modelVersion":"m","candidates":[{"content":'
            '{"role":"model","parts":[{"functionCall":{"id":"c2","name":"g","args":{}}}]},'
            '"finishReason":"STOP"}]}'
        )
        ids = [
            event.block.id
            for event in events
            if isinstance(event, ContentBlockStart)
            and isinstance(event.block, ToolUseBlock)
        ]
        self.assertEqual(ids, ["c1", "c2"])

    def test_usage_bounds_are_structural(self) -> None:
        with self.assertRaises(ValueError):
            decode_response(
                {
                    "responseId": "r",
                    "modelVersion": "m",
                    "candidates": [{"finishReason": "STOP"}],
                    "usageMetadata": {
                        "candidatesTokenCount": 2**63 - 1,
                        "thoughtsTokenCount": 1,
                    },
                }
            )
        with self.assertRaises(ValueError):
            encode_response(
                Response(
                    id="r",
                    model="m",
                    content=[TextBlock(text="OK")],
                    stop_reason="end_turn",
                    usage=Usage(input_tokens=2**63 - 1, output_tokens=1),
                )
            )


if __name__ == "__main__":
    unittest.main()
