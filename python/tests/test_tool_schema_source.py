"""Every raw decoder binds a tool schema to its source text, so the strict
planner judges the tokens that arrived and the encoder writes them back
(spec/01 §3.7.1, spec/23 N-SC-4, N-SC-13)."""

import unittest

from oxa.google.gemini import decode_request_json as gemini_decode
from oxa.openai.chatcompletions import decode_request_json
from oxa.openai.chatcompletions import encode_request_strict_schema as chat_strict
from oxa.openai.responses import decode_request_json as responses_decode


def _chat_request(parameters: str):
    raw = (
        '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
        '{"type":"function","function":{"name":"f","parameters":' + parameters + "}}]}"
    )
    return decode_request_json(raw)[0]


class ToolSchemaSourceTest(unittest.TestCase):
    def test_chat_completions_judges_the_source_token(self):
        encoded, losses = chat_strict(_chat_request('{"maxLength":1e2}'), schema_fallback_name="named")
        self.assertIsNone(encoded)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )

    def test_responses_judges_the_source_token(self):
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"maxLength":1e2}}]}'
        )
        request, _ = responses_decode(raw)
        encoded, losses = chat_strict(request, schema_fallback_name="named")
        self.assertIsNone(encoded)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )

    def test_gemini_judges_the_source_token(self):
        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],'
            '"tools":[{"functionDeclarations":[{"name":"f","parameters":'
            '{"type":"STRING","maxLength":1e2}}]}]}'
        )
        request, _ = gemini_decode(raw)
        encoded, losses = chat_strict(request, schema_fallback_name="named")
        self.assertIsNone(encoded)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )

    def test_unrewritten_tokens_are_written_back(self):
        from oxa._wire import dump_json

        raw = (
            '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
            '{"type":"function","function":{"name":"f","parameters":'
            '{"type":"object","multipleOf":1E+2,"default":-0.0}}}]}'
        )
        request, _ = decode_request_json(raw)
        encoded, losses = chat_strict(request, schema_fallback_name="named")
        self.assertIsNotNone(encoded)
        self.assertEqual(losses, [])
        text = dump_json(encoded)
        self.assertIn('"multipleOf":1E+2', text)
        self.assertIn('"default":-0.0', text)
