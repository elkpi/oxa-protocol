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


class JsonStrictEntryTest(unittest.TestCase):
    """The public JSON strict entry keeps every verified schema source byte for
    byte (spec/23 N-SC-13, §11). A refusal returns no text."""

    def test_chat_completions_keeps_number_tokens(self):
        from oxa.openai.chatcompletions import encode_request_json_strict_schema as cc_json_strict

        raw = (
            '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
            '{"type":"function","function":{"name":"f","parameters":'
            '{"type":"object","multipleOf":1E+2,"default":-0}}}],'
            '"response_format":{"type":"json_schema","json_schema":{"name":"n",'
            '"schema":{"type":"object","properties":{"x":{"type":"number","default":-0.50}}}}}}'
        )
        request, _ = decode_request_json(raw)
        text, losses = cc_json_strict(request, schema_fallback_name="named")
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"multipleOf":1E+2', text)
        self.assertIn('"default":-0}', text)
        self.assertIn('"default":-0.50', text)
        self.assertIn('"name":"n"', text)

    def test_anthropic_keeps_number_tokens(self):
        from oxa.anthropic.messages import decode_request_json as anthropic_decode
        from oxa.anthropic.messages import encode_request_json_strict_schema as anthropic_json_strict

        raw = (
            '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
            '"tools":[{"name":"f","input_schema":{"type":"object","multipleOf":1E+2,"default":-0.0}}]}'
        )
        request, _ = anthropic_decode(raw)
        text, losses = anthropic_json_strict(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"multipleOf":1E+2', text)
        self.assertIn('"default":-0.0', text)

    def test_gemini_keeps_the_source_verbatim(self):
        from oxa.google.gemini import decode_request_json as gemini_decode
        from oxa.google.gemini import encode_request_json_strict_schema as gemini_json_strict

        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
            '{"functionDeclarations":[{"name":"f","parameters":'
            '{"type":"OBJECT","maximum":1.50,"nullable":true}}]}]}'
        )
        request, _ = gemini_decode(raw)
        text, losses = gemini_json_strict(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        # N-SC-9 step 1: a gemini-schema source aimed at Gemini is written
        # back exactly as it arrived, without R1 or R2.
        self.assertIn('"parameters":{"type":"OBJECT","maximum":1.50,"nullable":true}', text)

    def test_interactions_keeps_number_tokens(self):
        import json as _json

        from oxa.google.interactions import decode_request as interactions_decode
        from oxa.google.interactions import encode_request_json_strict_schema as interactions_json_strict

        raw = (
            '{"model":"m","input":[{"type":"user_input","content":['
            '{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"object","multipleOf":1E+2}}]}'
        )
        request, _ = interactions_decode(_json.loads(raw), raw)
        text, losses = interactions_json_strict(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"multipleOf":1E+2', text)

    def test_responses_refusal_returns_no_text(self):
        from oxa.openai.responses import decode_request_json as responses_decode
        from oxa.openai.responses import encode_request_json_strict_schema as responses_json_strict

        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"object","maxLength":1e2}}]}'
        )
        request, _ = responses_decode(raw)
        text, losses = responses_json_strict(request)
        self.assertIsNone(text)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )
