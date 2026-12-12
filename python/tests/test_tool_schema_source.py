"""Every raw decoder binds a tool schema to its source text, so the strict
planner judges the tokens that arrived and the encoder writes them back
(spec/01 §3.7.1, spec/23 N-SC-4, N-SC-13)."""

import json
import unittest

from oxa._wire import RawDocument, dump_json
from oxa.anthropic.messages import decode_request_json as anthropic_decode
from oxa.anthropic.messages import encode_request_json as anthropic_json
from oxa.anthropic.messages import encode_request_json_strict_schema as anthropic_entry
from oxa.google.gemini import decode_request_json as gemini_decode
from oxa.google.gemini import encode_request_json as gemini_json
from oxa.google.gemini import encode_request_json_strict_schema as gemini_entry
from oxa.google.interactions import decode_request as interactions_decode
from oxa.google.interactions import encode_request_json as interactions_json
from oxa.google.interactions import encode_request_json_strict_schema as interactions_entry
from oxa.openai.chatcompletions import decode_request_json
from oxa.openai.chatcompletions import encode_request_json_strict_schema as chat_entry
from oxa.openai.chatcompletions import encode_request_strict_schema as chat_strict
from oxa.openai.responses import decode_request_json as responses_decode
from oxa.openai.responses import encode_request_json_strict_schema as responses_entry

# One schema per face, spelled the way that face's own host writes it.
JSON_SCHEMA = (
    '{\n  "type" : "object",\n  "maximum" : 1.00,\n'
    '  "default" : -0,\n  "multipleOf" : 1E+2\n}'
)
GEMINI_SCHEMA = '{\n  "type" : "OBJECT",\n  "maximum" : 1.00,\n  "default" : -0\n}'

DECODERS = {
    "chatcompletions": decode_request_json,
    "responses": responses_decode,
    "anthropic": anthropic_decode,
    "gemini": gemini_decode,
}
ENTRIES = {
    "chatcompletions": chat_entry,
    "responses": responses_entry,
    "anthropic": anthropic_entry,
    "gemini": gemini_entry,
    "interactions": interactions_entry,
}


def _chat_request(parameters: str):
    raw = (
        '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
        '{"type":"function","function":{"name":"f","parameters":' + parameters + "}}]}"
    )
    return decode_request_json(raw)[0]


def _request_for(face: str, raw: str):
    """The IR request a face's JSON entry receives for its own wire."""
    if face == "interactions":
        return interactions_decode(json.loads(raw), raw)[0]
    return DECODERS[face](raw)[0]


class ToolSchemaSourceTest(unittest.TestCase):
    def test_chat_completions_judges_the_source_token(self):
        encoded, losses = chat_strict(
            _chat_request('{"maxLength":1e2}'), schema_fallback_name="named"
        )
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
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
            '{"functionDeclarations":[{"name":"f","parameters":'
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
        raw = (
            '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
            '{"type":"function","function":{"name":"f","parameters":'
            '{"type":"object","multipleOf":1E+2,"default":-0}}}],'
            '"response_format":{"type":"json_schema","json_schema":{"name":"n",'
            '"schema":{"type":"object","properties":{"x":{"type":"number","default":-0.50}}}}}}'
        )
        request, _ = decode_request_json(raw)
        text, losses = chat_entry(request, schema_fallback_name="named")
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"multipleOf":1E+2', text)
        self.assertIn('"default":-0}', text)
        self.assertIn('"default":-0.50', text)
        self.assertIn('"name":"n"', text)

    def test_anthropic_keeps_number_tokens(self):
        raw = (
            '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
            '"tools":[{"name":"f","input_schema":'
            '{"type":"object","multipleOf":1E+2,"default":-0.0}}]}'
        )
        request, _ = anthropic_decode(raw)
        text, losses = anthropic_entry(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"multipleOf":1E+2', text)
        self.assertIn('"default":-0.0', text)

    def test_gemini_keeps_the_source_verbatim(self):
        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
            '{"functionDeclarations":[{"name":"f","parameters":'
            '{"type":"OBJECT","maximum":1.50,"nullable":true}}]}]}'
        )
        request, _ = gemini_decode(raw)
        text, losses = gemini_entry(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        # N-SC-9 step 1: a gemini-schema source aimed at Gemini is written
        # back exactly as it arrived, without R1 or R2.
        self.assertIn('"parameters":{"type":"OBJECT","maximum":1.50,"nullable":true}', text)

    def test_interactions_keeps_number_tokens(self):
        raw = (
            '{"model":"m","input":[{"type":"user_input","content":['
            '{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"object","multipleOf":1E+2}}]}'
        )
        request, _ = interactions_decode(json.loads(raw), raw)
        text, losses = interactions_entry(request)
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
        self.assertIn('"multipleOf":1E+2', text)

    def test_responses_refusal_returns_no_text(self):
        raw = (
            '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
            '"parameters":{"type":"object","maxLength":1e2}}]}'
        )
        request, _ = responses_decode(raw)
        text, losses = responses_entry(request)
        self.assertIsNone(text)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )

    def test_unrewritten_schema_keeps_its_arrived_bytes(self):
        # N-SC-13: a schema no rule changed is written exactly as it arrived,
        # whitespace inside the outer braces included, on every face whose
        # JSON strict entry carries schema source bytes.
        raws = {
            "chatcompletions": (
                '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
                '{"type":"function","function":{"name":"f","parameters":'
                + JSON_SCHEMA
                + "}}]}"
            ),
            "responses": (
                '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
                '"parameters":' + JSON_SCHEMA + "}]}"
            ),
            "anthropic": (
                '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
                '"tools":[{"name":"f","input_schema":' + JSON_SCHEMA + "}]}"
            ),
            "gemini": (
                '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
                '{"functionDeclarations":[{"name":"f","parameters":' + GEMINI_SCHEMA + "}]}]}"
            ),
            "interactions": (
                '{"model":"m","input":[{"type":"user_input","content":['
                '{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f",'
                '"parameters":' + JSON_SCHEMA + "}]}"
            ),
        }
        for face, raw in raws.items():
            with self.subTest(face=face):
                text, losses = ENTRIES[face](_request_for(face, raw))
                self.assertEqual(losses, [], face)
                schema = GEMINI_SCHEMA if face == "gemini" else JSON_SCHEMA
                self.assertIn(schema, text, face)

    def test_each_site_keeps_or_compacts_on_its_own(self):
        # N-SC-13 applies to each site independently: a rewritten tool schema
        # is compact while a tool and a response format no rule changed are
        # written exactly as they arrived, in the same document.
        rewritten = '{\n  "type" : "OBJECT",\n  "maximum" : 1.50\n}'
        kept_tool = '{\n  "type" : "object",\n  "default" : -0\n}'
        kept_format = '{\n  "type" : "object",\n  "title" : "r"\n}'
        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
            '{"functionDeclarations":['
            '{"name":"rw","parameters":' + rewritten + "},"
            '{"name":"keep","parameters":' + kept_tool + "}]}],"
            '"generationConfig":{"responseMimeType":"application/json",'
            '"responseSchema":' + kept_format + "}}"
        )
        request, _ = gemini_decode(raw)
        text, _ = anthropic_entry(request)
        # Bound to the path, not the whole document: a splice that lands on the
        # wrong tool fails here.
        document = RawDocument(text)
        self.assertEqual(
            document.field(("tools", 0, "input_schema")),
            '{"type":"object","maximum":1.50}',
        )
        self.assertEqual(document.field(("tools", 1, "input_schema")), kept_tool)
        self.assertEqual(
            document.field(("output_config", "format", "schema")), kept_format
        )


class DefaultJsonSerializationTest(unittest.TestCase):
    """A default JSON entry keeps the serialization its face released. Only a
    strict entry writes a schema no rule changed at its arrived bytes
    (spec/23 §13, N-SC-13)."""

    SCHEMA = '{ "type" : "object", "title" : "A&B", "maximum" : 1.00, "default" : -0 }'
    COMPACT = '{"type":"object","title":"A&B","maximum":1.00,"default":-0}'

    def test_anthropic_compacts_its_tool_schema(self):
        raw = (
            '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
            '"tools":[{"name":"f","input_schema":' + self.SCHEMA + "}]}"
        )
        request, _ = anthropic_decode(raw)
        text, losses = anthropic_json(request)
        self.assertEqual(losses, [])
        self.assertIn('"input_schema":' + self.COMPACT, text)
        strict, losses = anthropic_entry(request)
        self.assertEqual(losses, [])
        self.assertIn('"input_schema":' + self.SCHEMA, strict)

    def test_interactions_compacts_its_tool_schema(self):
        raw = (
            '{"model":"m","input":[{"type":"user_input","content":['
            '{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f",'
            '"parameters":' + self.SCHEMA + "}]}"
        )
        request, _ = interactions_decode(json.loads(raw), raw)
        text, losses = interactions_json(request)
        self.assertEqual(losses, [])
        self.assertIn('"parameters":' + self.COMPACT, text)
        strict, losses = interactions_entry(request)
        self.assertEqual(losses, [])
        self.assertIn('"parameters":' + self.SCHEMA, strict)

    def test_gemini_serializes_its_parsed_tool_schema(self):
        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
            '{"functionDeclarations":[{"name":"f","parametersJsonSchema":'
            + self.SCHEMA
            + "}]}]}"
        )
        request, _ = gemini_decode(raw)
        text, losses = gemini_json(request)
        self.assertEqual(losses, [])
        # Released v4.0.0: the parsed value, so 1.00 and -0 normalize.
        self.assertIn(
            '"parametersJsonSchema":{"type":"object","title":"A&B","maximum":1.0,"default":0}',
            text,
        )

    def test_ir_json_keeps_the_released_tool_schema_bytes(self):
        from oxa.ir import dump_request_json

        raw = (
            '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
            '"tools":[{"name":"f","input_schema":' + self.SCHEMA + "}]}"
        )
        request, _ = anthropic_decode(raw)
        self.assertIn('"input_schema":' + self.COMPACT, dump_request_json(request))
