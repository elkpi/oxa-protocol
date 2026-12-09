"""Strict-schema encoding: schema dialects, keyword tables, and the planner
(spec/23).

A schema arrives as a dict that may be a RawJSONObject carrying its source
text. A rewrite builds a fresh RawJSONObject from the compact serialization of
the edited value, so number tokens survive; a schema no rule changes keeps the
object it arrived as, so its source text is written verbatim (N-SC-13).
"""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field, replace
from typing import Any

from oxa._raw_schema import _same_value
from oxa._wire import RawDocument, RawJSONObject, _reject_constant, dump_json
from oxa.ir.loss import Loss
from oxa.ir.types import (
    Request,
    ResponseFormatJsonSchema,
    Tool,
)

SCHEMA_DIALECT_JSON_SCHEMA = "json-schema"
SCHEMA_DIALECT_GEMINI_SCHEMA = "gemini-schema"
SCHEMA_DIALECT_GEMINI_JSON_SCHEMA = "gemini-json-schema"

SCHEMA_TARGET_JSON_SCHEMA = "json-schema"
SCHEMA_TARGET_GEMINI = "gemini"

SCHEMA_MAX_DEPTH = 128
# Object keys are strings. Array indexes stay ints so they address RawDocument
# tokens; JSON Pointer rendering stringifies them.
SchemaPath = tuple[str | int, ...]

_GOOGLE = "google"
_KIND_FUNCTION_PARAMETERS = "function_parameters"
_KIND_RESPONSE_SCHEMA = "response_schema"

_TYPE_NAMES = {"string", "number", "integer", "boolean", "array", "object", "null"}
_INTEGER_KEYWORDS = {"maxItems", "minItems", "minProperties", "maxProperties", "minLength", "maxLength"}


def _no_equivalent(keyword: str) -> str:
    return f'schema keyword "{keyword}" has no verified equivalent on the target schema dialect'


def _invalid_value(keyword: str) -> str:
    return f'schema keyword "{keyword}" has an invalid value'


def _not_object(keyword: str) -> str:
    return f'schema keyword "{keyword}" requires a JSON object schema'


_TYPE_UNSPECIFIED_DETAIL = "schema type TYPE_UNSPECIFIED is not a usable type"
_NULLABLE_DETAIL = 'schema keyword "nullable" requires a single sibling type'
_REF_SIBLING_DETAIL = 'schema keyword "$ref" cannot be combined with sibling keywords'
_DEFS_ROOT_DETAIL = 'schema keyword "$defs" is only allowed at the schema root'

ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL = (
    "the target face requires a non-empty response format name"
)


@dataclass(frozen=True)
class SchemaSite:
    path: str
    schema: dict[str, Any]
    source: str


@dataclass(frozen=True)
class SchemaIssue:
    pointer: str
    keyword: str
    detail: str


@dataclass(frozen=True)
class SchemaPlan:
    host: str
    schema: dict[str, Any] | None
    issues: tuple[SchemaIssue, ...]


def schema_loss(site_path: str, issue: SchemaIssue) -> Loss:
    """Turns an issue of the site at site_path into its loss record (N-SC-11)."""
    return Loss(
        path=site_path + issue.pointer,
        field=issue.keyword,
        reason="unsupported-semantic",
        detail=issue.detail,
    )


def tool_schema_dialect(tool: Tool) -> str:
    """The dialect a function tool's input schema was written in (N-SC-1)."""
    for annotation in tool.native:
        if annotation.source != _GOOGLE or annotation.kind != _KIND_FUNCTION_PARAMETERS:
            continue
        try:
            if json.loads(annotation.value) == "parameters":
                return SCHEMA_DIALECT_GEMINI_SCHEMA
        except (ValueError, TypeError):
            continue
    return SCHEMA_DIALECT_JSON_SCHEMA


def response_schema_dialect(req: Request) -> str:
    """The dialect a response format schema was written in (N-SC-1)."""
    for annotation in req.native:
        if annotation.source == _GOOGLE and annotation.kind == _KIND_RESPONSE_SCHEMA:
            return SCHEMA_DIALECT_GEMINI_SCHEMA
    return SCHEMA_DIALECT_JSON_SCHEMA


def request_schema_sites(req: Request) -> list[SchemaSite]:
    """The schema sites of a request in loss order (spec/23 §2, §8)."""
    sites: list[SchemaSite] = []
    for index, tool in enumerate(req.tools or []):
        if tool.type not in ("", "function"):
            continue
        if tool.input_schema is None:
            continue
        if not isinstance(tool.input_schema, dict):
            raise ValueError("ir: schema must be a JSON object")
        sites.append(
            SchemaSite(
                path=f"tools[{index}].input_schema",
                schema=tool.input_schema,
                source=tool_schema_dialect(tool),
            )
        )
    response_format = req.params.response_format if req.params else None
    if isinstance(response_format, ResponseFormatJsonSchema):
        schema = response_format.schema
        if response_format.schema_raw is not None:
            try:
                parsed = json.loads(response_format.schema_raw, parse_constant=_reject_constant)
            except (ValueError, TypeError) as exc:
                raise ValueError("ir: response format schema source is not valid JSON") from exc
            if not _same_value(parsed, schema):
                raise ValueError("ir: response format schema source no longer matches its value")
            schema = RawJSONObject(response_format.schema_raw)
        sites.append(
            SchemaSite(
                path="params.response_format.schema",
                schema=schema,
                source=response_schema_dialect(req),
            )
        )
    return sites


def validate_schema_fallback_name(name: str) -> None:
    """Rejects a fallback name the OpenAI faces cannot carry (N-SC-17)."""
    if not re.fullmatch(r"[A-Za-z0-9_-]{1,64}", name):
        raise ValueError(
            "ir: schema fallback name must use 1 to 64 letters, digits, underscores, or dashes"
        )


# ---- keyword tables (spec/23 §5) ------------------------------------------

_SHAPE_JSON_SCHEMA: dict[str, str] = {
    "$id": "string", "$schema": "string", "$ref": "string", "$anchor": "string",
    "$dynamicRef": "string", "$dynamicAnchor": "string", "$comment": "string",
    "$defs": "schemas", "definitions": "schemas",
    "items": "schema", "contains": "schema", "propertyNames": "schema",
    "unevaluatedItems": "schema", "unevaluatedProperties": "schema",
    "not": "schema", "if": "schema", "then": "schema", "else": "schema",
    "contentSchema": "schema", "additionalProperties": "booleanOrSchema",
    "properties": "schemas", "patternProperties": "schemas", "dependentSchemas": "schemas",
    "prefixItems": "schemaArray", "allOf": "schemaArray", "anyOf": "schemaArray", "oneOf": "schemaArray",
    "type": "type", "const": "any", "enum": "enum", "multipleOf": "positiveNumber",
    "maximum": "number", "minimum": "number", "exclusiveMaximum": "number", "exclusiveMinimum": "number",
    "maxLength": "integer", "minLength": "integer", "maxItems": "integer", "minItems": "integer",
    "maxContains": "integer", "minContains": "integer", "maxProperties": "integer", "minProperties": "integer",
    "pattern": "string", "uniqueItems": "boolean",
    "required": "nonEmptyStringArray", "dependentRequired": "stringMapArrays",
    "title": "string", "description": "string", "format": "string",
    "contentEncoding": "string", "contentMediaType": "string", "default": "any",
    "deprecated": "boolean", "readOnly": "boolean", "writeOnly": "boolean", "examples": "array",
}

_SHAPE_GEMINI_SCHEMA: dict[str, str] = {
    "type": "typeUpper", "format": "string", "title": "string", "description": "string",
    "pattern": "string", "nullable": "boolean", "enum": "stringArray", "items": "schema",
    "maxItems": "integer", "minItems": "integer", "minProperties": "integer", "maxProperties": "integer",
    "maxLength": "integer", "minLength": "integer", "properties": "schemas",
    "required": "nonEmptyStringArray", "minimum": "number", "maximum": "number",
    "example": "any", "default": "any", "anyOf": "schemaArray", "propertyOrdering": "stringArray",
}

_SHAPE_GEMINI_JSON_SCHEMA: dict[str, str] = {
    keyword: _SHAPE_JSON_SCHEMA[keyword]
    for keyword in (
        "$id", "$defs", "$ref", "$anchor", "type", "format", "title", "description",
        "items", "prefixItems", "minItems", "maxItems", "minimum", "maximum", "anyOf", "oneOf",
        "properties", "additionalProperties", "required",
    )
}
_SHAPE_GEMINI_JSON_SCHEMA["enum"] = "enumScalars"
_SHAPE_GEMINI_JSON_SCHEMA["propertyOrdering"] = "stringArray"


def _shape_table(dialect: str) -> dict[str, str]:
    if dialect == SCHEMA_DIALECT_GEMINI_SCHEMA:
        return _SHAPE_GEMINI_SCHEMA
    if dialect == SCHEMA_DIALECT_GEMINI_JSON_SCHEMA:
        return _SHAPE_GEMINI_JSON_SCHEMA
    return _SHAPE_JSON_SCHEMA


def _type_name_spelled(text: str, dialect: str) -> bool:
    if dialect == SCHEMA_DIALECT_GEMINI_SCHEMA:
        return text == text.upper() and text.lower() in _TYPE_NAMES
    return text in _TYPE_NAMES


def _is_integer_text(text: str) -> bool:
    return bool(re.fullmatch(r"0|[1-9][0-9]*", text))


def _is_non_negative_integer(token: str) -> bool:
    negative = token.startswith("-")
    digits = token[1:] if negative else token
    if "e" in digits or "E" in digits:
        return False
    integer, _, fraction = digits.partition(".")
    return bool(integer) and not re.search(r"[1-9]", fraction) and not (
        negative and re.search(r"[1-9]", integer)
    )


def _is_positive(token: str) -> bool:
    if token.startswith("-"):
        return False
    significand = re.split(r"[eE]", token, maxsplit=1)[0]
    return bool(re.search(r"[1-9]", significand))


def _escape_pointer(name: str) -> str:
    return name.replace("~", "~0").replace("/", "~1")


def _pointer(path: SchemaPath) -> str:
    return "" if not path else "/" + "/".join(_escape_pointer(str(part)) for part in path)


def _is_number(value: Any) -> bool:
    return isinstance(value, (int, float)) and not isinstance(value, bool)


@dataclass
class _Edit:
    path: SchemaPath
    value: Any = None
    remove: bool = False


@dataclass
class _Planner:
    dialect: str
    rewrite: bool = False
    upper: bool = False
    rules: bool = False
    issues: list[SchemaIssue] = field(default_factory=list)
    edits: list[_Edit] = field(default_factory=list)
    source: RawDocument | None = None

    def _number_at(self, value: Any, path: SchemaPath) -> str:
        """The source token when the schema text still has one (N-SC-4)."""
        if isinstance(value, bool):
            return ""
        token = getattr(value, "token", None)
        if isinstance(token, str):
            return token
        if self.source is not None:
            span = self.source.tokens.get(path)
            if span is not None:
                text = self.source.text[span[0] : span[1]]
                if text[:1] in "-0123456789":
                    return text
        return json.dumps(value)

    def _issue(self, path: SchemaPath, keyword: str, detail: str) -> None:
        self.issues.append(SchemaIssue(pointer=_pointer(path), keyword=keyword, detail=detail))

    def walk(self, obj: dict[str, Any], path: SchemaPath, depth: int) -> None:
        if depth > SCHEMA_MAX_DEPTH:
            raise ValueError(f"ir: schema nesting exceeds {SCHEMA_MAX_DEPTH} levels")
        keys = list(obj.keys())
        at_root = len(path) == 0
        # type_state: 0 absent, 1 one type name, 2 a type array, 3 rejected.
        type_state = 0
        type_name: str | None = None
        # Type issues are found first because nullable needs the rewritten type,
        # then emitted when the walk reaches type (N-SC-11 document order).
        deferred_type: list[SchemaIssue] = []
        # The value Table G validates: R1 may have rewritten a type name.
        upper_type: Any = None
        if "type" in obj:
            type_path = path + ("type",)
            if self.rewrite:
                saved = self.issues
                self.issues = []
                rewritten = self._rewrite_type(obj["type"], type_path)
                if rewritten is not None:
                    self.edits.append(_Edit(type_path, rewritten))
                current = obj["type"] if rewritten is None else rewritten
                if isinstance(current, list) and not current and not self.issues:
                    self._issue(type_path, "type", _invalid_value("type"))
                deferred_type = self.issues
                self.issues = saved
                if deferred_type:
                    type_state = 3
                elif isinstance(current, str):
                    type_state = 1
                    type_name = current
                else:
                    type_state = 2
            elif self.upper:
                # R1: only an already-lowercase type name is rewritten; anything
                # else is left for Table G to judge (spec/23 §6).
                scalar = obj["type"]
                upper_type = scalar
                if isinstance(scalar, str) and scalar in _TYPE_NAMES:
                    upper_type = scalar.upper()
                    self.edits.append(_Edit(type_path, upper_type))
        drop_format = drop_nullable = widen_type = False
        children: list[tuple[dict[str, Any], SchemaPath, int]] = []
        for keyword in keys:
            value = obj[keyword]
            at = path + (keyword,)
            if self.upper and keyword == "type":
                # R1 rewrites the type; Table G validates the rewritten spelling.
                value = upper_type
            if self.rewrite:
                if keyword == "type":
                    self.issues.extend(deferred_type)
                    continue
                if keyword == "nullable":
                    if value is False:
                        drop_nullable = True
                    elif value is not True:
                        self._issue(at, "nullable", _invalid_value("nullable"))
                    elif type_state == 1:
                        widen_type = drop_nullable = True
                    elif type_state in (0, 2):
                        self._issue(at, "nullable", _NULLABLE_DETAIL)
                        drop_nullable = True
                    else:
                        drop_nullable = True
                    continue
                if keyword == "format":
                    if value == "enum" and isinstance(obj.get("enum"), list):
                        drop_format = True
                    else:
                        self._issue(at, "format", _no_equivalent("format"))
                    continue
                if keyword in _INTEGER_KEYWORDS and isinstance(value, str) and _is_integer_text(value):
                    self.edits.append(_Edit(at, int(value)))
                    continue
            shape = _shape_table(self.dialect).get(keyword)
            if shape is None:
                self._issue(at, keyword, _no_equivalent(keyword))
                continue
            children.extend(self._check_shape(value, shape, at, keyword, depth))
        if drop_format:
            self.edits.append(_Edit(path + ("format",), remove=True))
        if drop_nullable:
            self.edits.append(_Edit(path + ("nullable",), remove=True))
        if widen_type:
            self.edits.append(_Edit(path + ("type",), [type_name, "null"]))
        if self.rules:
            if "$ref" in obj and any(key != "$ref" and not key.startswith("$") for key in keys):
                self._issue(path, "$ref", _REF_SIBLING_DETAIL)
            if not at_root and "$defs" in obj:
                self._issue(path + ("$defs",), "$defs", _DEFS_ROOT_DETAIL)
        for node, child_path, child_depth in children:
            self.walk(node, child_path, child_depth)

    def _rewrite_type(self, value: Any, path: SchemaPath) -> Any:
        def convert(text: str) -> str | None:
            name = text.lower()
            if name == "type_unspecified":
                self._issue(path, "type", _TYPE_UNSPECIFIED_DETAIL)
                return None
            if name not in _TYPE_NAMES:
                self._issue(path, "type", _invalid_value("type"))
                return None
            return name

        if isinstance(value, list):
            items: list[Any] = []
            changed = False
            for item in value:
                if not isinstance(item, str):
                    self._issue(path, "type", _invalid_value("type"))
                    return None
                name = convert(item)
                if name is None:
                    return None
                if name == item:
                    items.append(item)
                else:
                    changed = True
                    items.append(name)
            return items if changed else None
        if not isinstance(value, str):
            self._issue(path, "type", _invalid_value("type"))
            return None
        name = convert(value)
        return None if name is None or name == value else name

    def _check_shape(
        self, value: Any, shape: str, path: SchemaPath, keyword: str, depth: int
    ) -> list[tuple[dict[str, Any], SchemaPath, int]]:
        def invalid() -> None:
            self._issue(path, keyword, _invalid_value(keyword))

        def child(node: Any, child_path: SchemaPath, child_depth: int):
            if isinstance(node, dict):
                return [(node, child_path, child_depth)]
            self._issue(child_path, keyword, _not_object(keyword))
            return []

        if isinstance(value, list):
            if shape in ("any", "array", "enum"):
                return []
            if shape in ("stringArray", "nonEmptyStringArray", "enumScalars"):
                if shape == "nonEmptyStringArray" and len(value) == 0:
                    invalid()
                    return []
                for item in value:
                    if not isinstance(item, str) and not (shape == "enumScalars" and _is_number(item)):
                        invalid()
                        break
                return []
            if shape == "type":
                if len(value) == 0:
                    invalid()
                    return []
                for item in value:
                    if isinstance(item, str) and item.lower() == "type_unspecified":
                        self._issue(path, keyword, _TYPE_UNSPECIFIED_DETAIL)
                    elif not isinstance(item, str) or not _type_name_spelled(item, self.dialect):
                        invalid()
                return []
            if shape == "schemaArray":
                out: list[tuple[dict[str, Any], SchemaPath, int]] = []
                for index, item in enumerate(value):
                    out.extend(child(item, path + (index,), depth + 2))
                return out
            invalid()
            return []
        if isinstance(value, dict):
            if shape == "any":
                return []
            if shape == "schemas":
                out = []
                for name in value:
                    out.extend(child(value[name], path + (name,), depth + 2))
                return out
            if shape == "stringMapArrays":
                for name, listed in value.items():
                    if (
                        not isinstance(listed, list)
                        or len(listed) == 0
                        or not all(isinstance(item, str) for item in listed)
                    ):
                        self._issue(path + (name,), keyword, _invalid_value(keyword))
                return []
            if shape in ("schema", "booleanOrSchema"):
                return child(value, path, depth + 1)
            invalid()
            return []
        if shape == "any":
            return []
        if shape == "string":
            if not isinstance(value, str):
                invalid()
            return []
        if shape in ("boolean", "booleanOrSchema"):
            if not isinstance(value, bool):
                invalid()
            return []
        if shape == "number":
            if not _is_number(value):
                invalid()
            return []
        if shape == "positiveNumber":
            if not _is_number(value) or not _is_positive(self._number_at(value, path)):
                invalid()
            return []
        if shape == "integer":
            if not _is_number(value) or not _is_non_negative_integer(self._number_at(value, path)):
                invalid()
            return []
        if shape in ("type", "typeUpper"):
            if isinstance(value, str) and value.lower() == "type_unspecified":
                self._issue(path, keyword, _TYPE_UNSPECIFIED_DETAIL)
                return []
            if not isinstance(value, str) or not _type_name_spelled(value, self.dialect):
                invalid()
            return []
        if shape in ("schemas", "schema", "schemaArray"):
            self._issue(path, keyword, _not_object(keyword))
            return []
        invalid()
        return []

    def apply(self, root: dict[str, Any]) -> dict[str, Any]:
        if not self.edits:
            return root
        node: Any = root
        for edit in self.edits:
            node = _update_path(node, edit.path, edit)
        return node


def _number_token(value: Any) -> str:
    """The source token of a number, which RawJSONObject parsing keeps."""
    if isinstance(value, bool):
        return ""
    token = getattr(value, "token", None)
    if isinstance(token, str):
        return token
    return json.dumps(value)


def _update_path(node: Any, path: SchemaPath, edit: _Edit) -> Any:
    if len(path) == 0:
        return edit.value
    head, rest = path[0], path[1:]
    remove = len(rest) == 0 and edit.remove

    def descend(old: Any) -> Any:
        return _update_path(old, rest, edit)

    if isinstance(node, list):
        copy = list(node)
        index = head if isinstance(head, int) else int(head)
        if remove:
            del copy[index]
        else:
            copy[index] = descend(copy[index])
        return copy
    copy = dict(node)
    if remove:
        del copy[head]
    else:
        copy[head] = descend(copy[head])
    return copy


def _common_issues(preferred: list[SchemaIssue], fallback: list[SchemaIssue]) -> tuple[SchemaIssue, ...]:
    common = [
        issue
        for issue in preferred
        if any(other.pointer == issue.pointer and other.keyword == issue.keyword for other in fallback)
    ]
    return tuple(common or preferred)


def _matching_source(schema: dict[str, Any], raw: Any) -> RawDocument | None:
    """The source document when its parsed value still equals `schema`.

    A stale or invalid source is a structural error before the planner runs
    (spec/01 §3.7.1): neither the rewrite nor the wire serialization may fall
    back to text that no longer describes the value."""
    if not isinstance(raw, str):
        return None
    try:
        document = RawDocument(raw)
    except ValueError as exc:
        # A repeated member name keeps its own message (N-SC-12).
        if str(exc).startswith("duplicate object key:"):
            raise
        raise ValueError("ir: schema source is not valid JSON") from exc
    if not _same_value(document.data, schema):
        raise ValueError("ir: schema source no longer matches its value")
    return document


def _container_depth(value: Any, depth: int) -> None:
    """N-SC-12: the root is level 1 and every nested object or array adds one."""
    if not isinstance(value, (dict, list)):
        return
    if depth > SCHEMA_MAX_DEPTH:
        raise ValueError(f"ir: schema nesting exceeds {SCHEMA_MAX_DEPTH} levels")
    children = value.values() if isinstance(value, dict) else value
    for child in children:
        _container_depth(child, depth + 1)


def plan_schema(site: SchemaSite, target: str) -> SchemaPlan:
    """Prepares one site for a target (spec/23 §7). Raises ValueError on a
    structural error of N-SC-12; violations come back in issues."""
    if not isinstance(site.schema, dict):
        raise ValueError("ir: schema must be a JSON object")
    raw = getattr(site.schema, "raw", None)
    # Use number tokens only while the source still describes this object. An
    # edited value must be judged on its current token, not the stale text.
    source = _matching_source(site.schema, raw)
    _container_depth(site.schema, 1)
    gemini_source = site.source == SCHEMA_DIALECT_GEMINI_SCHEMA
    if target == SCHEMA_TARGET_JSON_SCHEMA:
        planner = _Planner(SCHEMA_DIALECT_JSON_SCHEMA, rewrite=gemini_source, source=source)
        planner.walk(site.schema, (), 1)
        if planner.issues:
            return SchemaPlan(host="", schema=None, issues=tuple(planner.issues))
        return SchemaPlan(
            host=SCHEMA_DIALECT_JSON_SCHEMA,
            schema=_rewritten(site.schema, planner),
            issues=(),
        )
    if target == SCHEMA_TARGET_GEMINI:
        if gemini_source:
            return SchemaPlan(host=SCHEMA_DIALECT_GEMINI_SCHEMA, schema=site.schema, issues=())
        preferred = _Planner(SCHEMA_DIALECT_GEMINI_JSON_SCHEMA, rules=True, source=source)
        preferred.walk(site.schema, (), 1)
        if not preferred.issues:
            return SchemaPlan(host=SCHEMA_DIALECT_GEMINI_JSON_SCHEMA, schema=site.schema, issues=())
        fallback = _Planner(SCHEMA_DIALECT_GEMINI_SCHEMA, upper=True, source=source)
        fallback.walk(site.schema, (), 1)
        if not fallback.issues:
            return SchemaPlan(
                host=SCHEMA_DIALECT_GEMINI_SCHEMA,
                schema=_rewritten(site.schema, fallback),
                issues=(),
            )
        return SchemaPlan(host="", schema=None, issues=_common_issues(preferred.issues, fallback.issues))
    raise ValueError(f'ir: unsupported schema target "{target}"')


def _rewritten(schema: dict[str, Any], planner: _Planner) -> dict[str, Any]:
    """The schema with the planner's edits applied, as a RawJSONObject.

    When the input carries its source text, the serialization copies every
    unchanged token verbatim, so number spellings survive a rewrite
    (N-SC-13). A schema no rule changed is returned as it arrived."""
    if not planner.edits:
        return schema
    edited = planner.apply(schema)
    source = getattr(schema, "raw", None)
    if isinstance(source, str):
        return RawJSONObject(_serialize_with_source_tokens(edited, source))
    return RawJSONObject(dump_json(edited))


def _serialize_with_source_tokens(edited: Any, source: str) -> str:
    """Serializes the edited value compactly, copying the tokens of the source
    text wherever the edit kept the original value."""
    document = RawDocument(source)

    def source_value(path: tuple[str | int, ...]) -> Any:
        node = document.data
        for part in path:
            node = node[part]
        return node

    def write(value: Any, path: tuple[str | int, ...]) -> str:
        span = document.tokens.get(path)
        if (
            span is not None
            and not isinstance(value, (dict, list))
            and value == source_value(path)
        ):
            return document.text[span[0] : span[1]]
        if isinstance(value, dict):
            return "{" + ",".join(
                json.dumps(key, ensure_ascii=False) + ":" + write(child, path + (key,))
                for key, child in value.items()
            ) + "}"
        if isinstance(value, list):
            return "[" + ",".join(write(child, path + (index,)) for index, child in enumerate(value)) + "]"
        return json.dumps(value, ensure_ascii=False)

    return write(edited, ())


@dataclass(frozen=True)
class StrictOptions:
    response_format_name_required: bool
    schema_fallback_name: str = ""
    anonymous_name_loss_detail: str = ""


@dataclass(frozen=True)
class StrictRequestPlan:
    request: Request | None
    sites: tuple[SchemaPlan, ...]
    losses: tuple[Loss, ...]
    tool_hosts: tuple[str, ...] = ()
    response_host: str = ""


def _with_tool_schema(req: Request, index: int, schema: dict[str, Any]) -> Request:
    tools = list(req.tools or [])
    tools[index] = replace(tools[index], input_schema=schema)
    return replace(req, tools=tools)


def _with_response_format(
    req: Request, response_format: ResponseFormatJsonSchema, *, drop_raw: bool
) -> Request:
    assert req.params is not None
    # A rewritten schema invalidates the retained source text. A name-only
    # change must keep a source that still matches the schema.
    raw = getattr(response_format.schema, "raw", None)
    if isinstance(raw, str):
        # The rewritten document carries the source tokens (N-SC-13). Keep that
        # text as schema_raw so the face encoder does not print 1.500 as 1.5.
        response_format = replace(response_format, schema_raw=raw)
    elif drop_raw and response_format.schema_raw is not None:
        response_format = replace(response_format, schema_raw=None)
    return replace(req, params=replace(req.params, response_format=response_format))


def _with_site_schema(req: Request, path: str, schema: dict[str, Any]) -> Request:
    match = re.fullmatch(r"tools\[(\d+)\]\.input_schema", path)
    if match:
        return _with_tool_schema(req, int(match.group(1)), schema)
    response_format = req.params.response_format if req.params else None
    if not isinstance(response_format, ResponseFormatJsonSchema):
        return req
    return _with_response_format(req, replace(response_format, schema=schema), drop_raw=True)


def tool_host(plan: StrictRequestPlan, index: int) -> str:
    """The host dialect planned for tools[index].input_schema, or ""."""
    if index < 0 or index >= len(plan.tool_hosts):
        return ""
    return plan.tool_hosts[index]


def response_format_host(plan: StrictRequestPlan) -> str:
    """The host dialect planned for the response format schema, or ""."""
    return plan.response_host


def plan_strict_request(req: Request, target: str, options: StrictOptions) -> StrictRequestPlan:
    """Plans every schema site of a request (spec/23 §7, §12). Raises
    ValueError on a structural error or a malformed fallback name."""
    if options.schema_fallback_name:
        validate_schema_fallback_name(options.schema_fallback_name)
    sites = request_schema_sites(req)
    planned: list[SchemaPlan] = []
    losses: list[Loss] = []
    request = req
    changed = False
    for site in sites:
        result = plan_schema(site, target)
        planned.append(result)
        if result.issues:
            losses.extend(schema_loss(site.path, issue) for issue in result.issues)
            continue
        if result.schema is not site.schema:
            changed = True
            request = _with_site_schema(request, site.path, result.schema or {})
    response_format = req.params.response_format if req.params else None
    anonymous = (
        options.response_format_name_required
        and isinstance(response_format, ResponseFormatJsonSchema)
        and not response_format.name
    )
    if anonymous and not options.schema_fallback_name:
        losses.append(
            Loss(
                path="params.response_format",
                field="name",
                reason="unsupported-semantic",
                detail=options.anonymous_name_loss_detail or ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL,
            )
        )
    tool_hosts = [""] * len(req.tools or [])
    response_host = ""
    for site, result in zip(sites, planned):
        match = re.fullmatch(r"tools\[(\d+)\]\.input_schema", site.path)
        if match:
            index = int(match.group(1))
            if index < len(tool_hosts):
                tool_hosts[index] = result.host
        elif site.path == "params.response_format.schema":
            response_host = result.host
    hosts = tuple(tool_hosts)
    if losses:
        return StrictRequestPlan(request=None, sites=(), losses=tuple(losses))
    if not changed and not anonymous:
        return StrictRequestPlan(
            request=request, sites=tuple(planned), losses=(),
            tool_hosts=hosts, response_host=response_host,
        )
    if anonymous and isinstance(response_format, ResponseFormatJsonSchema):
        # The format may already carry a rewritten schema; the name is added
        # on top of that, never on the caller's original.
        current = request.params.response_format if request.params else None
        base = current if isinstance(current, ResponseFormatJsonSchema) else response_format
        request = _with_response_format(
            request, replace(base, name=options.schema_fallback_name), drop_raw=False
        )
    return StrictRequestPlan(
        request=request, sites=tuple(planned), losses=(),
        tool_hosts=hosts, response_host=response_host,
    )
