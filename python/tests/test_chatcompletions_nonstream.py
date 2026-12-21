"""Nonstream behavior tests beyond golden vectors: structural error boundaries, loss details, and modelmap."""

import json
import unittest

from oxa.ir import (
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    STOP_OTHER,
    STOP_STOP_SEQUENCE,
    CacheWriteTokensDetails,
    InputTokensDetails,
    Response,
    TextBlock,
    Usage,
)
from oxa.modelmap import Table
from oxa.openai.chatcompletions import (
    decode_request,
    decode_request_json,
    decode_response,
    decode_response_json,
    encode_request,
    encode_response,
)


class ChatCompletionsNonstreamTest(unittest.TestCase):
    def test_response_format_rejects_non_boolean_strict(self) -> None:
        wire = {
            "model": "gpt-4o",
            "messages": [{"role": "user", "content": "json"}],
            "response_format": {
                "type": "json_schema",
                "json_schema": {
                    "name": "result",
                    "schema": {"type": "object"},
                    "strict": "false",
                },
            },
        }
        with self.assertRaises(ValueError):
            decode_request(wire)

    def test_response_format_rejects_non_string_description(self) -> None:
        wire = {
            "model": "gpt-4o",
            "messages": [{"role": "user", "content": "json"}],
            "response_format": {
                "type": "json_schema",
                "json_schema": {
                    "name": "result",
                    "description": 17,
                    "schema": {"type": "object"},
                },
            },
        }
        with self.assertRaises(ValueError):
            decode_request(wire)

    def test_unknown_role_is_a_structural_error(self) -> None:
        wire = {
            "model": "m",
            "messages": [{"role": "chief", "content": "Hello"}],
        }
        with self.assertRaises(ValueError) as cm:
            decode_request(wire)
        self.assertIn("unknown role 'chief'", str(cm.exception))

    def test_request_without_conversation_messages_is_a_structural_error(self) -> None:
        wire = {
            "model": "m",
            "messages": [{"role": "system", "content": "Be concise."}],
        }
        with self.assertRaises(ValueError) as cm:
            decode_request(wire)
        self.assertIn("request carries no conversation messages", str(cm.exception))

    def test_response_without_choices_is_a_structural_error(self) -> None:
        wire = {
            "id": "r",
            "object": "chat.completion",
            "created": 0,
            "model": "m",
            "choices": [],
        }
        with self.assertRaises(ValueError) as cm:
            decode_response(wire)
        self.assertIn("choices array is required and must not be empty", str(cm.exception))

    def test_missing_finish_reason_is_a_structural_error(self) -> None:
        wire = {
            "id": "r",
            "object": "chat.completion",
            "created": 0,
            "model": "m",
            "choices": [{"index": 0, "message": {"role": "assistant", "content": "hi"}}],
        }
        with self.assertRaises(ValueError) as cm:
            decode_response(wire)
        self.assertIn("finish_reason is missing", str(cm.exception))

    def test_model_map_applies_on_both_directions(self) -> None:
        table = Table({"gpt-4o-mini": "claude-haiku-4-5"})
        req_wire = {
            "model": "gpt-4o-mini",
            "messages": [{"role": "user", "content": "hi"}],
        }
        req_ir, _ = decode_request(req_wire, table=table)
        self.assertEqual(req_ir.model, "claude-haiku-4-5")

        encoded_req, _ = encode_request(req_ir, table=table)
        self.assertEqual(encoded_req["model"], "claude-haiku-4-5")

    def test_encoding_an_ir_stop_other_is_a_structural_error(self) -> None:
        resp = Response(
            id="r",
            model="m",
            content=[TextBlock(text="hi")],
            stop_reason=STOP_OTHER,
            usage=Usage(input_tokens=0, output_tokens=0),
        )
        with self.assertRaises(ValueError) as cm:
            encode_response(resp)
        self.assertIn("no Chat Completions equivalent", str(cm.exception))

    def test_encoding_a_stop_sequence_reports_the_value_loss(self) -> None:
        resp = Response(
            id="r",
            model="m",
            content=[TextBlock(text="hi")],
            stop_reason=STOP_STOP_SEQUENCE,
            stop_sequence="END",
            usage=Usage(input_tokens=0, output_tokens=0),
        )
        out, losses = encode_response(resp)
        self.assertEqual(out["choices"][0]["finish_reason"], "stop")
        self.assertEqual(len(losses), 1)
        self.assertEqual(losses[0].field, "stop_sequence")
        self.assertEqual(losses[0].reason, LOSS_UNMAPPED_VALUE)

    def test_non_function_tool_call_type_is_a_loss(self) -> None:
        wire = {
            "model": "m",
            "messages": [
                {
                    "role": "assistant",
                    "tool_calls": [{"id": "c1", "type": "bash", "function": {"name": "f"}}],
                },
                {"role": "user", "content": "hi"},
            ],
        }
        _, losses = decode_request(wire)
        self.assertTrue(any(l.reason == LOSS_UNSUPPORTED_SEMANTIC for l in losses))

    def test_unsupported_tool_choice_string_is_a_loss(self) -> None:
        wire = {
            "model": "m",
            "messages": [{"role": "user", "content": "hi"}],
            "tool_choice": "custom_mode",
        }
        _, losses = decode_request(wire)
        self.assertTrue(any(l.field == "tool_choice" for l in losses))

    def test_raw_json_rejects_duplicate_object_keys(self) -> None:
        request = (
            '{"model":"m","model":"other","messages":[{"role":"user","content":"hi"}]}'
        )
        response = (
            '{"id":"r","id":"dup","object":"chat.completion","created":0,"model":"m",'
            '"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},'
            '"finish_reason":"stop"}]}'
        )
        for decode, raw in (
            (decode_request_json, request),
            (decode_response_json, response),
        ):
            with self.subTest(raw=raw), self.assertRaisesRegex(
                ValueError, "duplicate object key"
            ):
                decode(raw)

    def test_cache_write_tokens_round_trip_and_details_loss(self) -> None:
        wire = {
            "id": "c",
            "object": "chat.completion",
            "created": 1,
            "model": "m",
            "choices": [
                {
                    "index": 0,
                    "message": {"role": "assistant", "content": "OK"},
                    "finish_reason": "stop",
                }
            ],
            "usage": {
                "prompt_tokens": 10,
                "completion_tokens": 3,
                "total_tokens": 13,
                "prompt_tokens_details": {
                    "cached_tokens": 0,
                    "cache_write_tokens": 0,
                },
            },
        }
        response, losses = decode_response(wire)
        self.assertEqual(losses, [])
        details = response.usage.input_tokens_details
        self.assertIsNotNone(details)
        assert details is not None
        self.assertEqual(details.cached_tokens, 0)
        self.assertEqual(details.cache_write_tokens, 0)

        for bad in (-1, True, "4"):
            wire["usage"]["prompt_tokens_details"]["cache_write_tokens"] = bad
            with self.subTest(cache_write_tokens=bad), self.assertRaises(ValueError):
                decode_response(wire)

        encoded, losses = encode_response(
            Response(
                id="c",
                model="m",
                content=[TextBlock(text="OK")],
                stop_reason="end_turn",
                usage=Usage(
                    input_tokens=10,
                    output_tokens=3,
                    input_tokens_details=InputTokensDetails(
                        cached_tokens=4,
                        cache_write_tokens=0,
                        cache_write_tokens_details=CacheWriteTokensDetails(
                            ttl_12h_tokens=2
                        ),
                    ),
                ),
            )
        )
        self.assertEqual(
            encoded["usage"]["prompt_tokens_details"],
            {"cached_tokens": 4, "cache_write_tokens": 0},
        )
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [
                (
                    "usage.input_tokens_details.cache_write_tokens_details",
                    "cache_write_tokens_details",
                    "unmapped-field",
                )
            ],
        )


def test_literal_root_key_and_dropped_audio_keep_source_order() -> None:
        from oxa.openai.chatcompletions import decode_request_json

        message = {
            "role": "user",
            "content": [
                {"type": "text", "text": "go", "earlier": True},
                {"type": "input_audio", "input_audio": {"format": "ogg", "data": "QQ=="}},
            ],
        }
        key = "messages[0].content[1]"
        first = json.dumps({key: False, "model": "m", "messages": [message]})
        last = json.dumps(
            {"model": "m", "messages": [message], "after": True, key: False}
        )
        cases = [
            (
                first,
                [
                    (key, key, "unmapped-field"),
                    ("messages[0].content[0].earlier", "earlier", "unmapped-field"),
                    ("messages[0].content[1]", "type", "unsupported-semantic"),
                ],
            ),
            (
                last,
                [
                    ("messages[0].content[0].earlier", "earlier", "unmapped-field"),
                    ("messages[0].content[1]", "type", "unsupported-semantic"),
                    ("after", "after", "unmapped-field"),
                    (key, key, "unmapped-field"),
                ],
            ),
        ]
        for raw, expected in cases:
            _, losses = decode_request_json(raw)
            assert [(loss.path, loss.field, loss.reason) for loss in losses] == expected


if __name__ == "__main__":
    unittest.main()
