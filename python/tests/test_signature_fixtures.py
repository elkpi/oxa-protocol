"""Shared P1b fixtures: checked request cases and the signed Gemini tool loop."""

import json
import unittest
from pathlib import Path

from oxa._wire import RawDocument
from oxa.anthropic.messages import encode_request_json as anthropic_encode_request_json
from oxa.google.gemini import (
    decode_response_json,
    decode_response_json_with_signature_bindings,
)
from oxa.google.gemini import encode_request_json as gemini_encode_request_json
from oxa.google.interactions import encode_request_json as interactions_encode_request_json
from oxa.ir import (
    SIGNATURE_ORIGIN_GENERATE_CONTENT,
    SIGNATURE_ORIGIN_INTERACTIONS,
    ContentBlockDelta,
    ContentBlockStart,
    ContentBlockStop,
    InputJsonDelta,
    Message,
    MessageDelta,
    MessageDone,
    MessageStart,
    Request,
    TextBlock,
    ToolResultBlock,
    ToolUseBlock,
    call_fingerprint,
    dump_response,
    load_request,
    request_signature_ref,
    response_signature_ref,
)
from oxa.openai.chatcompletions import StreamDecoder as ChatStreamDecoder
from oxa.openai.chatcompletions import StreamEncoder as ChatStreamEncoder
from oxa.openai.chatcompletions import encode_request as chat_encode_request
from oxa.vectest import compare_json, find_repo_root


def _repo_root() -> Path:
    root = find_repo_root()
    assert root is not None
    return root


class SignatureRequestCasesTest(unittest.TestCase):
    def test_request_cases_drive_checked_entries(self) -> None:
        root = _repo_root()
        cases = json.loads(
            (root / "testdata" / "signature-origin" / "request-cases.json").read_text(
                encoding="utf-8"
            )
        )
        self.assertEqual(len(cases), 6)
        for name, case in cases.items():
            with self.subTest(name=name):
                face, _mode, short = name.split(".", 2)
                vector = json.loads(
                    (root / "vectors" / face / "nonstream" / f"{short}.json").read_text(
                        encoding="utf-8"
                    )
                )
                self.assertIn("signature-origin", vector["tags"])
                request = load_request(vector["input"])
                origin = case["origin"]
                options = (
                    {"expected_signature_origin": origin}
                    if origin is not None
                    else {"signature_bindings": []}
                )
                if face == "gemini":
                    rendered, losses = gemini_encode_request_json(request, **options)
                    actual = json.loads(rendered)
                elif face == "chatcompletions":
                    self.assertIn("gemini-compat-encode", vector["tags"])
                    actual, losses = chat_encode_request(
                        request, gemini_compat_output=True, **options
                    )
                elif face == "anthropic":
                    rendered, losses = anthropic_encode_request_json(request, **options)
                    actual = json.loads(rendered)
                else:
                    rendered, losses = interactions_encode_request_json(request, **options)
                    actual = json.loads(rendered)
                self.assertIsNotNone(actual)
                compare_json(case["expected_output"], actual)
                self.assertEqual([loss.to_dict() for loss in losses], case["expected_losses"])
                self.assertNotIn("SIG_", repr(losses))


class SignedToolLoopFixtureTest(unittest.TestCase):
    def _load(self):
        root = _repo_root()
        text = (root / "testdata" / "signature-origin" / "gemini-chat-tool-loop.json").read_text(
            encoding="utf-8"
        )
        fixture = json.loads(text)
        raw_response = RawDocument(text).field("gemini_response")
        assert raw_response is not None
        return fixture, raw_response

    def test_signed_gemini_tool_loop_survives_chat_compat_stream(self) -> None:
        fixture, raw_response = self._load()
        response, bindings, losses = decode_response_json_with_signature_bindings(raw_response)
        self.assertEqual(losses, [])
        self.assertEqual(len(bindings), 1)
        self.assertEqual(bindings[0].origin, SIGNATURE_ORIGIN_GENERATE_CONTENT)
        legacy, _ = decode_response_json(raw_response)
        self.assertEqual(legacy, response)
        ir_json = json.dumps(dump_response(response))
        for field in ("bindings", "signatureFingerprint", "callFingerprint"):
            self.assertNotIn(field, ir_json)
        tool = response.content[0]
        assert isinstance(tool, ToolUseBlock)
        self.assertEqual(
            bindings[0].call_fingerprint,
            call_fingerprint("weather", '{"city": "Paris", "unit":"c"}'),
        )
        self.assertTrue(bindings[0].matches(response_signature_ref(0), tool))

        encoder = ChatStreamEncoder(gemini_compat_output=True)
        events = [MessageStart(id=response.id, model=response.model)]
        events.append(ContentBlockStart(index=0, block=tool))
        fragments = fixture["fragments"]
        for fragment in fragments:
            events.append(ContentBlockDelta(index=0, delta=InputJsonDelta(partial_json=fragment)))
        events.append(ContentBlockStop(index=0))
        events.append(MessageDelta(stop_reason=response.stop_reason, usage=response.usage))
        events.append(MessageDone())
        chunks = []
        for event in events:
            produced, chunk_losses = encoder.apply(event)
            self.assertEqual(chunk_losses, [])
            chunks.extend(produced)
        signature_chunks = [chunk for chunk in chunks if "thought_signature" in json.dumps(chunk)]
        self.assertEqual(len(signature_chunks), 1)

        for mode, declaration in (
            ("declared", SIGNATURE_ORIGIN_GENERATE_CONTENT),
            ("saved", None),
            ("unverified", None),
            ("foreign", SIGNATURE_ORIGIN_INTERACTIONS),
            ("stale", None),
            ("changed-token", None),
            ("changed-id", None),
            ("wrong-result", None),
            ("duplicate-call", None),
        ):
            with self.subTest(mode=mode):
                decoder = ChatStreamDecoder(
                    signature_bindings=True,
                    expected_signature_origin=declaration,
                )
                for chunk in chunks:
                    decoder.feed(chunk)
                    self.assertEqual(decoder.signature_bindings(), [])
                batch = decoder.flush()
                self.assertEqual(decoder.losses(), [])
                streamed_call = None
                parts = []
                for event in batch:
                    if isinstance(event, ContentBlockStart) and isinstance(
                        event.block, ToolUseBlock
                    ):
                        streamed_call = event.block
                    elif isinstance(event, ContentBlockDelta) and isinstance(
                        event.delta, InputJsonDelta
                    ):
                        parts.append(event.delta.partial_json)
                assert streamed_call is not None
                self.assertEqual(parts, fragments)
                self.assertEqual(streamed_call.input, "".join(fragments))
                self.assertEqual(streamed_call.signature, " SIG_TOOL+/= ")
                self.assertTrue(bindings[0].matches(response_signature_ref(0), streamed_call))

                decoder_bindings = decoder.signature_bindings()
                if mode in ("declared", "foreign"):
                    self.assertEqual(len(decoder_bindings), 1)
                    bindings_for_request = [decoder_bindings[0].at(request_signature_ref(1, 0))]
                elif mode == "unverified":
                    bindings_for_request = []
                else:
                    bindings_for_request = [bindings[0].at(request_signature_ref(1, 0))]

                if mode == "stale":
                    call_block = ToolUseBlock(
                        id=streamed_call.id,
                        name=streamed_call.name,
                        input="{}",
                        signature=streamed_call.signature,
                    )
                elif mode == "changed-token":
                    call_block = ToolUseBlock(
                        id=streamed_call.id,
                        name=streamed_call.name,
                        input=streamed_call.input,
                        signature=f"{streamed_call.signature}!",
                    )
                elif mode == "changed-id":
                    call_block = ToolUseBlock(
                        id="other",
                        name=streamed_call.name,
                        input=streamed_call.input,
                        signature=streamed_call.signature,
                    )
                else:
                    call_block = streamed_call

                user_block = fixture["user_block"]
                result_fixture = fixture["tool_result"]
                result_text = result_fixture["content"][0]["text"]

                result_id = (
                    "other"
                    if mode in ("wrong-result", "changed-id")
                    else result_fixture["tool_use_id"]
                )
                result_block = ToolResultBlock(
                    tool_use_id=result_id,
                    content=[TextBlock(text=result_text)],
                )
                assistant_content = (
                    [call_block, call_block] if mode == "duplicate-call" else [call_block]
                )
                user_content = (
                    [result_block, result_block] if mode == "duplicate-call" else [result_block]
                )
                request = Request(
                    model=response.model,
                    messages=[
                        Message(role="user", content=[TextBlock(text=user_block["text"])]),
                        Message(role="assistant", content=assistant_content),
                        Message(role="user", content=user_content),
                    ],
                )
                if mode in ("wrong-result", "duplicate-call"):
                    with self.assertRaisesRegex(ValueError, "INV-3|duplicate"):
                        gemini_encode_request_json(request, signature_bindings=bindings_for_request)
                    continue
                rendered, losses = gemini_encode_request_json(
                    request, signature_bindings=bindings_for_request
                )
                value = json.loads(rendered)
                if mode in ("declared", "saved"):
                    self.assertEqual(losses, [])
                    compare_json(fixture["expected_gemini_request"], value)
                    self.assertIn('{"city": "Paris", "unit":"c"}', rendered)
                    self.assertEqual(
                        value["contents"][1]["parts"][0]["thoughtSignature"],
                        " SIG_TOOL+/= ",
                    )
                elif mode == "unverified":
                    self.assertEqual(len(losses), 1)
                    self.assertEqual(
                        losses[0].detail,
                        'signature origin is not verified for target "gemini"',
                    )
                elif mode == "foreign":
                    self.assertEqual(len(losses), 1)
                    self.assertEqual(
                        losses[0].detail,
                        'signature origin "interactions" is not accepted by target "gemini"',
                    )
                else:
                    self.assertEqual(len(losses), 1)
                    self.assertEqual(
                        losses[0].detail,
                        "signature binding does not match this block",
                    )
                self.assertNotIn("SIG_TOOL", repr(losses))


if __name__ == "__main__":
    unittest.main()
