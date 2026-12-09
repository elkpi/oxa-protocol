"""Byte and token checks the structural vector comparison does not lock."""

import json
import unittest

from oxa.google.gemini import decode_request_json as gemini_decode
from oxa.google.gemini import encode_request_strict_schema as gemini_strict
from oxa.google.interactions import decode_request as interactions_decode
from oxa.ir.schema_dialect import StrictRequestPlan, tool_host
from oxa.openai.chatcompletions import encode_request_strict_schema as chat_strict


def _gemini_response(schema: str):
    raw = (
        '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],'
        '"generationConfig":{"responseMimeType":"application/json","responseSchema":'
        + schema
        + "}}"
    )
    return gemini_decode(raw)


class SchemaDialectTokenTest(unittest.TestCase):
    def test_array_child_numbers_use_source_tokens(self):
        tiny, _ = _gemini_response(
            '{"type":"OBJECT","anyOf":[{"type":"NUMBER","multipleOf":1e-400}]}'
        )
        encoded, losses = chat_strict(tiny, schema_fallback_name="named")
        self.assertIsNotNone(encoded)
        self.assertFalse(any("multipleOf" in loss.path for loss in losses))

        exponent, _ = _gemini_response(
            '{"type":"OBJECT","anyOf":[{"type":"ARRAY","minItems":1e0}]}'
        )
        refused, losses = chat_strict(exponent, schema_fallback_name="named")
        self.assertIsNone(refused)
        self.assertTrue(any(loss.path.endswith("/minItems") for loss in losses))

    def test_edited_tool_schema_source_fails_closed(self):
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"array","minItems":1,"items":{"type":"string","minLength":1}}}]}'
        )
        request, _ = interactions_decode(json.loads(raw), raw)
        request.tools[0].input_schema["minItems"] = -1
        with self.assertRaises(ValueError):
            gemini_strict(request)

    def test_type_edited_tool_schema_cannot_write_stale_tokens(self):
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"string","minLength":1,"default":1,"title":"old"}}]}'
        )
        request, _ = interactions_decode(json.loads(raw), raw)
        request.tools[0].input_schema["default"] = True
        with self.assertRaises(ValueError):
            gemini_strict(request)

    def test_invalid_tool_schema_source_is_a_structural_error(self):
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"number","multipleOf":1}}]}'
        )
        request, _ = interactions_decode(json.loads(raw), raw)
        request.tools[0].input_schema.raw = "{"
        with self.assertRaises(ValueError):
            chat_strict(request, schema_fallback_name="named")

    def test_negative_tool_host_is_absent(self):
        self.assertEqual(tool_host(StrictRequestPlan(None, (), ()), -1), "")
        self.assertEqual(tool_host(StrictRequestPlan(None, (), (), tool_hosts=("host",)), -1), "")


def _chat_request(parameters: str):
    raw = (
        '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
        '{"type":"function","function":{"name":"f","parameters":' + parameters + "}}]}"
    )
    from oxa.openai.chatcompletions import decode_request_json

    return decode_request_json(raw)[0]


class GeminiTypeCheckTest(unittest.TestCase):
    """Table G judges the `type` member on the host the plan falls back to
    (spec/23 N-SC-5, N-SC-6, §6)."""

    def test_mixed_case_type_is_refused(self):
        for spelled in ('"String"', '"sTrInG"'):
            request = _chat_request('{"type":' + spelled + "}")
            encoded, losses = gemini_strict(request)
            self.assertIsNone(encoded, spelled)
            self.assertEqual(
                [(loss.path, loss.field) for loss in losses],
                [("tools[0].input_schema/type", "type")],
                spelled,
            )

    def test_non_string_type_is_refused(self):
        for spelled in ("5", "true", "null", "[]", "{}"):
            request = _chat_request('{"type":' + spelled + "}")
            encoded, losses = gemini_strict(request)
            self.assertIsNone(encoded, spelled)
            self.assertEqual(
                [(loss.path, loss.field) for loss in losses],
                [("tools[0].input_schema/type", "type")],
                spelled,
            )

    def test_nested_mixed_case_type_is_refused(self):
        request = _chat_request('{"type":"string","items":{"type":"String"}}')
        encoded, losses = gemini_strict(request)
        self.assertIsNone(encoded)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/items/type", "type")],
        )

    def test_type_array_keeps_the_json_schema_host(self):
        # N-SC-9 step 2: the JSON Schema host accepts the array, so it is
        # written verbatim and never reaches the OpenAPI host.
        request = _chat_request('{"type":["string","null"]}')
        encoded, losses = gemini_strict(request)
        self.assertIsNotNone(encoded)
        self.assertEqual(losses, [])
        self.assertEqual(
            encoded["tools"][0]["functionDeclarations"][0]["parametersJsonSchema"],
            {"type": ["string", "null"]},
        )

    def test_type_array_refuses_when_the_openapi_host_is_the_only_option(self):
        # `default` is a Table G keyword only, so the plan falls back to the
        # OpenAPI host, which takes one type name (spec/23 §6). The two host
        # checks share no violation, so the JSON Schema host's is reported.
        request = _chat_request('{"type":["string"],"default":1}')
        encoded, losses = gemini_strict(request)
        self.assertIsNone(encoded)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/default", "default")],
        )

