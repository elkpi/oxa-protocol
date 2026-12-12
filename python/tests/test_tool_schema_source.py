"""Every raw decoder binds a tool schema to its source text, so the strict
planner judges the tokens that arrived and the encoder writes them back
(spec/01 §3.7.1, spec/23 N-SC-4, N-SC-13)."""

import json
import unittest

from oxa._wire import RawDocument
from oxa.anthropic.messages import decode_request_json as anthropic_decode
from oxa.anthropic.messages import encode_request_json as anthropic_json
from oxa.anthropic.messages import encode_request_json_strict_schema as anthropic_entry
from oxa.google.gemini import decode_request_json as gemini_decode
from oxa.google.gemini import encode_request_json as gemini_json
from oxa.google.gemini import encode_request_json_strict_schema as gemini_entry
from oxa.google.interactions import decode_request as interactions_decode
from oxa.google.interactions import encode_request_json as interactions_json
from oxa.google.interactions import encode_request_json_strict_schema as interactions_entry
from oxa.ir import dump_request_json, load_request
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
        # The JSON strict entry is the byte-fidelity path; a default entry may
        # serialize the carrier another way (spec/23 §11, §13).
        raw = (
            '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
            '{"type":"function","function":{"name":"f","parameters":'
            '{"type":"object","multipleOf":1E+2,"default":-0.0}}}]}'
        )
        request, _ = decode_request_json(raw)
        text, losses = chat_entry(request, schema_fallback_name="named")
        self.assertIsNotNone(text)
        self.assertEqual(losses, [])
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


DEFAULT_SCHEMA = '{ "type" : "object", "title" : "A&B", "maximum" : 1.00, "default" : -0 }'
PARSED_SCHEMA = '{"type":"object","title":"A&B","maximum":1.0,"default":0}'
COMPACT_SCHEMA = '{"type":"object","title":"A&B","maximum":1.00,"default":-0}'
REWRITTEN_GEMINI_SCHEMA = '{"type":"OBJECT","title":"A&B","maximum":1.00,"default":-0}'

SOURCE_WIRES = {
    "chatcompletions": (
        '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
        '{"type":"function","function":{"name":"f","parameters":' + DEFAULT_SCHEMA + "}}]}"
    ),
    "responses": (
        '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
        '"parameters":' + DEFAULT_SCHEMA + "}]}"
    ),
    "anthropic": (
        '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
        '"tools":[{"name":"f","input_schema":' + DEFAULT_SCHEMA + "}]}"
    ),
    "gemini": (
        '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
        '{"functionDeclarations":[{"name":"f","parametersJsonSchema":' + DEFAULT_SCHEMA + "}]}]}"
    ),
    "interactions": (
        '{"model":"m","input":[{"type":"user_input","content":['
        '{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f",'
        '"parameters":' + DEFAULT_SCHEMA + "}]}"
    ),
}
IR_WIRE = (
    '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":['
    '{"type":"text","text":"hi"}]}],"tools":[{"name":"f","input_schema":'
    + DEFAULT_SCHEMA
    + "}]}"
)
FORMAT_WIRES = {
    "chatcompletions": (
        '{"model":"m","messages":[{"role":"user","content":"hi"}],'
        '"response_format":{"type":"json_schema","json_schema":{"name":"n","schema":'
        + DEFAULT_SCHEMA
        + "}}}"
    ),
    "responses": (
        '{"model":"m","input":"hi","text":{"format":{"type":"json_schema",'
        '"name":"n","schema":' + DEFAULT_SCHEMA + "}}}"
    ),
    "anthropic": (
        '{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":"hi"}],'
        '"output_config":{"format":{"type":"json_schema","schema":' + DEFAULT_SCHEMA + "}}}"
    ),
    "gemini": (
        '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],'
        '"generationConfig":{"responseMimeType":"application/json","responseSchema":'
        + DEFAULT_SCHEMA
        + "}}"
    ),
    "interactions": (
        '{"model":"m","input":"hi","response_format":{"type":"text",'
        '"mime_type":"application/json","schema":' + DEFAULT_SCHEMA + "}}"
    ),
}
IR_FORMAT_WIRE = (
    '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":['
    '{"type":"text","text":"hi"}]}],"params":{"response_format":{"type":"json_schema",'
    '"name":"n","schema":' + DEFAULT_SCHEMA + "}}}"
)

# v4.0.0 default serialization by source: the OpenAI and Gemini wire decoders
# left a parsed value; the others kept the source tokens.
DEFAULT_EXPECTED = {
    "chatcompletions": PARSED_SCHEMA,
    "responses": PARSED_SCHEMA,
    "gemini": PARSED_SCHEMA,
    "anthropic": COMPACT_SCHEMA,
    "interactions": COMPACT_SCHEMA,
    "ir": COMPACT_SCHEMA,
}


def _wire_request(source: str, wires: dict[str, str], ir_wire: str):
    if source == "ir":
        return load_request(ir_wire)
    raw = wires[source]
    if source == "interactions":
        return interactions_decode(json.loads(raw), raw)[0]
    return DECODERS[source](raw)[0]


def _source_request(source: str):
    return _wire_request(source, SOURCE_WIRES, IR_WIRE)


def _format_request(source: str):
    return _wire_request(source, FORMAT_WIRES, IR_FORMAT_WIRE)


def _format_schema_at(text: str) -> str | None:
    """The response format schema of an encoded request, whatever its path."""
    document = RawDocument(text)
    data = document.data
    if "output_config" in data:
        return document.field(("output_config", "format", "schema"))
    if "generationConfig" in data:
        config = data["generationConfig"]
        member = "responseSchema" if "responseSchema" in config else "responseJsonSchema"
        return document.field(("generationConfig", member))
    if "response_format" in data:
        return document.field(("response_format", "schema"))
    return document.field(("params", "response_format", "schema"))


def _tool_schema_at(text: str) -> str | None:
    """The tool schema of an encoded request, whatever its face's path."""
    document = RawDocument(text)
    tool = document.data["tools"][0]
    if "functionDeclarations" in tool:
        return _gemini_default_schema(text)
    if "function" in tool:
        return document.field(("tools", 0, "function", "parameters"))
    if "input_schema" in tool:
        return document.field(("tools", 0, "input_schema"))
    return document.field(("tools", 0, "parameters"))


def _format_schema_losses(losses) -> list[tuple[str, str]]:
    """Losses that name the response-format schema site itself, not the
    unrelated name, max_tokens or native-annotation losses."""
    return [
        (loss.path, loss.field)
        for loss in losses
        if loss.path.startswith("params.response_format.schema")
    ]


def _schema_losses(losses) -> list[tuple[str, str]]:
    """Losses that name a schema site; other faces report unrelated ones (an
    unset max_tokens, a native annotation) that the matrix does not judge."""
    return [
        (loss.path, loss.field)
        for loss in losses
        if loss.path.startswith("tools[0].input_schema")
        or loss.path.startswith("params.response_format")
    ]


def _gemini_default_schema(text: str) -> str | None:
    document = RawDocument(text)
    declaration = document.data["tools"][0]["functionDeclarations"][0]
    member = "parametersJsonSchema" if "parametersJsonSchema" in declaration else "parameters"
    return document.field(("tools", 0, "functionDeclarations", 0, member))


class CrossFaceSerializationMatrixTest(unittest.TestCase):
    """A default JSON entry writes a tool schema the way its source face
    released it, whichever target reads the IR; a strict entry writes the
    arrived bytes, or the compact rewrite when the target host differs
    (spec/23 §13, N-SC-13)."""

    def test_default_entries_follow_the_source_face(self):
        for source, expected in DEFAULT_EXPECTED.items():
            request = _source_request(source)
            with self.subTest(source=source, target="anthropic"):
                text, losses = anthropic_json(request)
                self.assertEqual(_schema_losses(losses), [])
                self.assertEqual(_tool_schema_at(text), expected)
            with self.subTest(source=source, target="gemini"):
                text, losses = gemini_json(request)
                self.assertEqual(_schema_losses(losses), [])
                self.assertEqual(_tool_schema_at(text), expected)
            with self.subTest(source=source, target="interactions"):
                text, losses = interactions_json(request)
                self.assertEqual(_schema_losses(losses), [])
                self.assertEqual(_tool_schema_at(text), expected)
            with self.subTest(source=source, target="ir"):
                self.assertEqual(_tool_schema_at(dump_request_json(request)), expected)

    def test_strict_entries_write_the_arrived_bytes(self):
        for source in DEFAULT_EXPECTED:
            request = _source_request(source)
            for target, entry in ENTRIES.items():
                with self.subTest(source=source, target=target):
                    text, losses = entry(request)
                    self.assertEqual(_schema_losses(losses), [])
                    # Table GJ rejects `default`, so the plan rewrites for the
                    # gemini-schema host (N-SC-9 step 3); every other target
                    # writes the arrived bytes.
                    expected = (
                        REWRITTEN_GEMINI_SCHEMA if target == "gemini" else DEFAULT_SCHEMA
                    )
                    self.assertEqual(_tool_schema_at(text), expected)

    def test_default_entries_keep_the_format_source_bytes(self):
        # The response format is the other schema site of spec/23 §2. A
        # default entry writes its source bytes from every source, the IR
        # JSON document included, and to every target.
        targets = {
            "anthropic": anthropic_json,
            "gemini": gemini_json,
            "interactions": interactions_json,
            "ir": None,
        }
        for source in [*FORMAT_WIRES, "ir"]:
            request = _format_request(source)
            for target, encode in targets.items():
                with self.subTest(source=source, target=target):
                    if encode is None:
                        text = dump_request_json(request)
                    else:
                        text, losses = encode(request)
                        self.assertEqual(_format_schema_losses(losses), [])
                    self.assertEqual(_format_schema_at(text), DEFAULT_SCHEMA)


class ReleasedDefaultsTest(unittest.TestCase):
    """The OpenAI sources keep the released numeric-limit errors, and the
    released IR JSON boundary is explicit (spec/23 §13)."""

    def test_openai_sources_keep_the_released_limit_errors(self):
        wires = {
            "chatcompletions": (
                '{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":['
                '{"type":"function","function":{"name":"f","parameters":{"maximum":1e400}}}]}'
            ),
            "responses": (
                '{"model":"m","input":"hi","tools":[{"type":"function","name":"f",'
                '"parameters":{"maximum":1e400}}]}'
            ),
        }
        for source, raw in wires.items():
            request = DECODERS[source](raw)[0]
            for target, encode in {
                "anthropic": anthropic_json,
                "gemini": gemini_json,
                "interactions": interactions_json,
                "ir": dump_request_json,
            }.items():
                with self.subTest(source=source, target=target):
                    with self.assertRaises(ValueError):
                        encode(request)

    def test_ir_json_round_trip_reports_a_fresh_number_token(self):
        # The default IR JSON is the released compact/parsed form, not a
        # byte-exact carrier: a token that the strict planner rejected can
        # become a valid one after a dump/load round trip. Callers that need
        # the original judgment keep the IR object or the raw wire text.
        raw = (
            '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":['
            '{"functionDeclarations":[{"name":"f","parametersJsonSchema":'
            '{"maxLength":1e2}}]}]}'
        )
        request, _ = gemini_decode(raw)
        text, losses = chat_entry(request, schema_fallback_name="named")
        self.assertIsNone(text)
        self.assertEqual(
            [(loss.path, loss.field) for loss in losses],
            [("tools[0].input_schema/maxLength", "maxLength")],
        )
        ir_text = dump_request_json(request)
        self.assertIn('"maxLength":100.0', ir_text)
        forwarded, losses = chat_entry(
            load_request(ir_text), schema_fallback_name="named"
        )
        self.assertIsNotNone(forwarded)
        self.assertEqual(losses, [])
