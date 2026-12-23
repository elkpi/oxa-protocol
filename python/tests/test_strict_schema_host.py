"""Strict-schema host keyword-subset checks (spec/24 §5a, N-SC-18..22)."""

import json
import unittest

from oxa.anthropic.messages import encode_request_json_strict_schema as anthropic_strict
from oxa.ir.schema_dialect import (
    SCHEMA_HOST_ANTHROPIC,
    SCHEMA_HOST_OPENAI_STRICT,
    SCHEMA_DIALECT_JSON_SCHEMA,
    SCHEMA_TARGET_GEMINI,
    SCHEMA_TARGET_JSON_SCHEMA,
    SchemaSite,
    StrictOptions,
    plan_schema,
    plan_schema_hosted,
    plan_strict_request,
    schema_loss,
)
from oxa.openai.chatcompletions import encode_request_strict_schema as cc_strict

JSON_SCHEMA = SCHEMA_DIALECT_JSON_SCHEMA


def hosted_issues(schema: str, target: str, host: str) -> list:
    plan = plan_schema_hosted(
        SchemaSite(path="tools[0].input_schema", schema=json.loads(schema), source=JSON_SCHEMA),
        target,
        host,
    )
    return list(plan.issues)


def issue(pointer: str, keyword: str, detail: str):
    import oxa.ir.schema_dialect as sd

    return sd.SchemaIssue(pointer=pointer, keyword=keyword, detail=detail)


def loss(path: str, issue_obj):
    return schema_loss(path, issue_obj)


class TestPlanSchemaHostedOpenAI(unittest.TestCase):
    def test_one_of_refused_and_check_off_clean(self) -> None:
        schema = '{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}'
        issues = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_OPENAI_STRICT)
        self.assertEqual(
            issues,
            [issue("/properties/x/oneOf", "oneOf", 'schema keyword "oneOf" is not supported by the target host')],
        )
        self.assertEqual(hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, ""), [])
        base = plan_schema(
            SchemaSite(path="", schema=__import__("json").loads(schema), source=JSON_SCHEMA),
            SCHEMA_TARGET_JSON_SCHEMA,
        )
        self.assertEqual(base.issues, ())

    def test_structural_rules_and_value_domains(self) -> None:
        cases = [
            (
                "root array",
                '{"type":"array","items":{"type":"string"}}',
                issue("", "type", 'the schema root must declare type "object"'),
            ),
            (
                "missing additionalProperties",
                '{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}',
                issue("", "additionalProperties", 'schema keyword "additionalProperties" must be set to false on objects'),
            ),
            (
                "property not in required",
                '{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"],"additionalProperties":false}',
                issue("/properties/b", "required", 'every property of an object must be listed in "required"'),
            ),
            (
                "format outside the domain",
                '{"type":"object","properties":{"w":{"type":"string","format":"int64"}},"required":["w"],"additionalProperties":false}',
                issue("/properties/w/format", "format", 'schema keyword "format" has an invalid value'),
            ),
            (
                "annotation outside the table",
                '{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false}',
                issue("/properties/a/title", "title", 'schema keyword "title" is not supported by the target host'),
            ),
            (
                "vendor keyword outside both tables",
                '{"type":"object","properties":{"a":{"type":"string","x-vendor":1}},"required":["a"],"additionalProperties":false}',
                issue("/properties/a/x-vendor", "x-vendor", 'schema keyword "x-vendor" is not supported by the target host'),
            ),
            (
                "external ref",
                '{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}',
                issue("/properties/x/$ref", "$ref", 'schema keyword "$ref" must be an internal reference'),
            ),
        ]
        for name, schema, want in cases:
            got = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_OPENAI_STRICT)
            self.assertEqual(got, [want], name)
        passed = hosted_issues(
            '{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"anyOf":[{"$ref":"#/$defs/node"},{"type":"null"}]}},"required":["value","next"],"additionalProperties":false}},"type":"object","properties":{"root":{"$ref":"#/$defs/node","description":"root"},"tags":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":5},"id":{"type":"string","format":"uuid","pattern":"^[a-f0-9-]+$"},"kind":{"const":"pii"}},"required":["root","tags","id","kind"],"additionalProperties":false}',
            SCHEMA_TARGET_JSON_SCHEMA,
            SCHEMA_HOST_OPENAI_STRICT,
        )
        self.assertEqual(passed, [])


class TestPlanSchemaHostedAnthropic(unittest.TestCase):
    def test_value_domains_and_structural_rules(self) -> None:
        cases = [
            (
                "anyOf beside type",
                '{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}',
                issue("/anyOf", "anyOf", 'schema keyword "anyOf" cannot be combined with constraint keywords'),
            ),
            (
                "allOf conflicting types",
                '{"type":"object","properties":{"u":{"allOf":[{"type":"string"},{"type":"number"}]}},"required":["u"],"additionalProperties":false}',
                issue("/properties/u/allOf/1", "allOf", 'schema keyword "allOf" cannot combine schemas with conflicting types'),
            ),
            (
                "allOf member holding a ref",
                '{"type":"object","properties":{"u":{"allOf":[{"$ref":"#/definitions/x"},{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}]}},"required":["u"],"additionalProperties":false}',
                issue("/properties/u/allOf/0/$ref", "$ref", 'schema keyword "allOf" cannot contain a member that directly holds "$ref"'),
            ),
            (
                "minItems beyond one",
                '{"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["i"],"additionalProperties":false}',
                issue("/properties/i/minItems", "minItems", 'schema keyword "minItems" has an invalid value'),
            ),
            (
                "numeric constraint",
                '{"type":"object","properties":{"n":{"type":"number","minimum":0}},"required":["n"],"additionalProperties":false}',
                issue("/properties/n/minimum", "minimum", 'schema keyword "minimum" is not supported by the target host'),
            ),
            (
                "external ref",
                '{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}',
                issue("/properties/x/$ref", "$ref", 'schema keyword "$ref" must be an internal reference'),
            ),
        ]
        for name, schema, want in cases:
            got = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC)
            self.assertEqual(got, [want], name)
        passed = hosted_issues(
            '{"type":"object","properties":{"c":{"const":"pii","description":"marker"},"n":{"type":"string","default":"n/a","title":"N"},"r":{"type":"string","pattern":"^re:","format":"uri"},"i":{"type":"array","items":{"type":"string"},"minItems":0}},"required":["c","n","r","i"],"additionalProperties":false}',
            SCHEMA_TARGET_JSON_SCHEMA,
            SCHEMA_HOST_ANTHROPIC,
        )
        self.assertEqual(passed, [])


class TestPlanSchemaAnthropicCycles(unittest.TestCase):
    def test_every_cycle_member_refused(self) -> None:
        schema = '{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false}'
        issues = hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC)
        self.assertEqual(
            issues,
            [
                issue("/$defs/node", "$ref", "recursive schemas are not supported by the target host"),
                issue("/$defs/node/properties/next", "$ref", "recursive schemas are not supported by the target host"),
            ],
        )
        self.assertEqual(hosted_issues(schema, SCHEMA_TARGET_JSON_SCHEMA, ""), [])


class TestPlanSchemaGJCyclicRefs(unittest.TestCase):
    def test_required_closure_refused_optional_accepted(self) -> None:
        required = hosted_issues(
            '{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}',
            SCHEMA_TARGET_GEMINI,
            "",
        )
        self.assertEqual(
            required,
            [
                issue("/$defs/node", "$ref", "cyclic references are only supported in non-required properties"),
                issue("/$defs/node/properties/next", "$ref", "cyclic references are only supported in non-required properties"),
            ],
        )
        optional = plan_schema_hosted(
            SchemaSite(
                path="tools[0].input_schema",
                schema=json.loads(
                    '{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"$ref":"#/$defs/node"}},"required":["value"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}'
                ),
                source=JSON_SCHEMA,
            ),
            SCHEMA_TARGET_GEMINI,
            "",
        )
        self.assertEqual(optional.host, "gemini-json-schema")
        self.assertEqual(optional.issues, ())


class TestPlanStrictRequestHostGate(unittest.TestCase):
    def test_gates(self) -> None:
        from oxa.ir.constants import ROLE_USER
        from oxa.ir.types import (
            Message,
            Params,
            ResponseFormatJsonSchema,
            TextBlock,
            Tool,
        )
        from oxa.ir.types import Request as IrRequest

        one_of = json.loads('{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}')
        format_schema = json.loads('{"type":"object","properties":{"y":{"oneOf":[{"type":"string"}]}},"required":["y"],"additionalProperties":false}')
        want = loss(
            "params.response_format.schema",
            issue("/properties/y/oneOf", "oneOf", 'schema keyword "oneOf" is not supported by the target host'),
        )

        def request(tool_strict, format_strict):
            return IrRequest(
                model="m",
                messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
                tools=[
                    Tool(
                        name="gated",
                        input_schema=one_of,
                        **({"strict": tool_strict} if tool_strict is not None else {}),
                    )
                ],
                params=Params(
                    response_format=ResponseFormatJsonSchema(
                        name="answer",
                        schema=format_schema,
                        **({"strict": format_strict} if format_strict is not None else {}),
                    )
                ),
            )

        openai_options = StrictOptions(
            response_format_name_required=False, host_schema=SCHEMA_HOST_OPENAI_STRICT
        )
        plan = plan_strict_request(request(True, True), SCHEMA_TARGET_JSON_SCHEMA, openai_options)
        self.assertIsNone(plan.request)
        self.assertEqual(len(plan.losses), 2)
        plan = plan_strict_request(request(None, True), SCHEMA_TARGET_JSON_SCHEMA, openai_options)
        self.assertIsNone(plan.request)
        self.assertEqual(list(plan.losses), [want])
        plan = plan_strict_request(request(None, None), SCHEMA_TARGET_JSON_SCHEMA, openai_options)
        self.assertIsNotNone(plan.request)
        self.assertEqual(list(plan.losses), [])
        anthropic_options = StrictOptions(
            response_format_name_required=False, host_schema=SCHEMA_HOST_ANTHROPIC
        )
        plan = plan_strict_request(request(None, None), SCHEMA_TARGET_JSON_SCHEMA, anthropic_options)
        self.assertIsNone(plan.request)
        self.assertEqual(list(plan.losses), [want])
        off = plan_strict_request(
            request(True, True),
            SCHEMA_TARGET_JSON_SCHEMA,
            StrictOptions(response_format_name_required=False),
        )
        self.assertIsNotNone(off.request)
        self.assertEqual(list(off.losses), [])


class TestSchemaRefCyclesTermination(unittest.TestCase):
    def test_single_node_self_reference_is_refused(self) -> None:
        schema = '{"$ref":"#"}'
        cases = [
            (SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC,
             "recursive schemas are not supported by the target host"),
            (SCHEMA_TARGET_GEMINI, "",
             "cyclic references are only supported in non-required properties"),
        ]
        for target, host, detail in cases:
            with self.subTest(target=target):
                self.assertEqual(hosted_issues(schema, target, host), [issue("", "$ref", detail)])

    def test_terminates(self) -> None:
        root = '{"type":"object","properties":{"self":{"$ref":"#"}},"required":["self"],"additionalProperties":false}'
        self.assertEqual(len(hosted_issues(root, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC)), 2)
        mutual = '{"$defs":{"a":{"type":"object","properties":{"b":{"$ref":"#/$defs/b"}},"required":["b"],"additionalProperties":false},"b":{"type":"object","properties":{"a":{"$ref":"#/$defs/a"}},"required":["a"],"additionalProperties":false}},"type":"object","properties":{"s":{"$ref":"#/$defs/a"}},"required":["s"],"additionalProperties":false}'
        self.assertEqual(len(hosted_issues(mutual, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC)), 4)
        chain = '{"$defs":{"n0":{"type":"object","properties":{"out":{"$ref":"#/$defs/n0"}},"required":["out"],"additionalProperties":false}},"type":"object","properties":{"s":{"$ref":"#/$defs/n0"}},"required":["s"],"additionalProperties":false}'
        self.assertEqual(len(hosted_issues(chain, SCHEMA_TARGET_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC)), 2)


class TestFaceWiring(unittest.TestCase):
    def test_chatcompletions_gates(self) -> None:
        from oxa.ir.constants import ROLE_USER
        from oxa.ir.types import Message, TextBlock, Tool
        from oxa.ir.types import Request as IrRequest

        req = IrRequest(
            model="m",
            messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
            tools=[Tool(name="g", strict=True, input_schema=json.loads('{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}'))],
        )
        value, losses = cc_strict(req, host_schema_validation=True)
        self.assertIsNone(value)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason, loss.detail) for loss in losses],
            [
                (
                    "tools[0].input_schema/properties/x/oneOf",
                    "oneOf",
                    "unsupported-semantic",
                    'schema keyword "oneOf" is not supported by the target host',
                )
            ],
        )
        loose = IrRequest(
            model="m",
            messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
            tools=[Tool(name="loose", input_schema=json.loads('{"type":"object","properties":{"v":{"oneOf":[{"type":"string"}]}},"required":["v"],"additionalProperties":false}'))],
        )
        value, losses = cc_strict(loose, host_schema_validation=True)
        self.assertIsNotNone(value)
        self.assertEqual(losses, [])

    def test_anthropic_format_unconditional(self) -> None:
        import json

        from oxa.ir.constants import ROLE_USER
        from oxa.ir.types import Message, Params, ResponseFormatJsonSchema, TextBlock
        from oxa.ir.types import Request as IrRequest

        req = IrRequest(
            model="m",
            messages=[Message(role=ROLE_USER, content=[TextBlock(text="hi")])],
            params=Params(
                response_format=ResponseFormatJsonSchema(
                    name="answer",
                    schema=json.loads('{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}'),
                )
            ),
        )
        text, losses = anthropic_strict(req, host_schema_validation=True)
        self.assertIsNone(text)
        self.assertEqual(
            [(loss.path, loss.field, loss.reason, loss.detail) for loss in losses],
            [
                (
                    "params.response_format.schema/anyOf",
                    "anyOf",
                    "unsupported-semantic",
                    'schema keyword "anyOf" cannot be combined with constraint keywords',
                )
            ],
        )


if __name__ == "__main__":
    unittest.main()
