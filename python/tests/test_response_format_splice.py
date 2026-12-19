"""The JSON strict entry splices the response format's verified source
(N-SC-13): a rewritten schema must splice its rewritten text, never the
source the plan replaced."""

import unittest

from oxa.anthropic.messages import decode_request_json as anthropic_decode
from oxa.anthropic.messages import encode_request_json_strict_schema


def _request(schema: str, wire_schema: str | None = None):
    raw = (
        '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
        '"output_config":{"format":{"type":"json_schema","schema":'
        + (wire_schema if wire_schema is not None else schema)
        + "}}}"
    )
    return anthropic_decode(raw)[0]


class AnthropicSpliceTest(unittest.TestCase):
    def test_anonymous_format_needs_no_name_on_anthropic(self):
        # N-SC-16: only the OpenAI faces require a format name, so Anthropic
        # writes the anonymous format as it is.
        request = _request('{"type":"object","title":"t"}')
        text, losses = encode_request_json_strict_schema(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"title":"t"', text)
        self.assertNotIn('"name"', text)

    def test_gemini_dialect_schema_is_rewritten_for_anthropic(self):
        # A gemini-schema source aimed at Anthropic is rewritten by R1/R2; the
        # spliced text must be the rewritten one, not the original. The
        # Anthropic encode itself degrades the missing max_tokens.
        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],'
            '"generationConfig":{"responseMimeType":"application/json","responseSchema":'
            '{"type":"OBJECT","nullable":true,"maximum":1.50}}}'
        )
        from oxa.google.gemini import decode_request_json as gemini_decode
        from oxa.anthropic.messages import encode_request_json_strict_schema

        request, _ = gemini_decode(raw)
        text, losses = encode_request_json_strict_schema(request)
        self.assertIsNotNone(text)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason) for loss in losses],
            [("params", "max_tokens", "degraded")],
        )
        self.assertIn('"type":["object","null"]', text)
        self.assertIn('"maximum":1.50', text)
        self.assertNotIn('"nullable"', text)
