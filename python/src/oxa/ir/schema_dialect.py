"""Strict-schema encoding: schema dialects, keyword tables, and the planner
(spec/24).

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
    """The schema sites of a request in loss order (spec/24 §2, §8)."""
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


# ---- keyword tables (spec/24 §5) ------------------------------------------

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
    cycle: set[int] = field(default_factory=set)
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
                # else is left for Table G to judge (spec/24 §6).
                scalar = obj["type"]
                upper_type = scalar
                if isinstance(scalar, str) and scalar in _TYPE_NAMES:
                    upper_type = scalar.upper()
                    self.edits.append(_Edit(type_path, upper_type))
        drop_format = drop_nullable = widen_type = False
        children: list[tuple[dict[str, Any], SchemaPath, int]] = []
        for keyword, value in obj.items():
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
            if "$ref" in obj and any(
                key != "$ref" and not key.startswith("$") for key in obj
            ):
                self._issue(path, "$ref", _REF_SIBLING_DETAIL)
            if not at_root and "$defs" in obj:
                self._issue(path + ("$defs",), "$defs", _DEFS_ROOT_DETAIL)
        if id(obj) in self.cycle:
            self._issue(path, "$ref", _CYCLIC_REQUIRED_DETAIL)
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
    other = {(issue.pointer, issue.keyword) for issue in fallback}
    common = [issue for issue in preferred if (issue.pointer, issue.keyword) in other]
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


def _container_depth(value: Any, depth: int) -> bool:
    """N-SC-12: the root is level 1 and every nested object or array adds one.
    Returns whether any schema object declares a "$ref" keyword, so callers
    can skip reference-cycle analysis for reference-free schemas."""
    if not isinstance(value, (dict, list)):
        return False
    if depth > SCHEMA_MAX_DEPTH:
        raise ValueError(f"ir: schema nesting exceeds {SCHEMA_MAX_DEPTH} levels")
    if isinstance(value, dict):
        has_ref = "$ref" in value
        for child in value.values():
            if isinstance(child, (dict, list)) and _container_depth(child, depth + 1):
                has_ref = True
        return has_ref
    has_ref = False
    for child in value:
        if isinstance(child, (dict, list)) and _container_depth(child, depth + 1):
            has_ref = True
    return has_ref


def plan_schema(site: SchemaSite, target: str) -> SchemaPlan:
    """Prepares one site for a target with the host check of N-SC-18 off
    (spec/24 §7). Raises ValueError on a structural error of N-SC-12;
    violations come back in issues."""
    return plan_schema_hosted(site, target, "")


def plan_schema_hosted(site: SchemaSite, target: str, host: str) -> SchemaPlan:
    """Prepares one site for a target with the host profile of N-SC-18:
    host is "" for off, or a profile value checked against the gated sites
    of a json-schema target. The Gemini target ignores host except for the
    default cycle rule of N-SC-21, which both entries apply. Number tokens
    come from a RawJSONObject's source text; a plain dict has only its parsed
    values."""
    if not isinstance(site.schema, dict):
        raise ValueError("ir: schema must be a JSON object")
    raw = getattr(site.schema, "raw", None)
    # Use number tokens only while the source still describes this object. An
    # edited value must be judged on its current token, not the stale text.
    source = _matching_source(site.schema, raw)
    has_ref = _container_depth(site.schema, 1)
    gemini_source = site.source == SCHEMA_DIALECT_GEMINI_SCHEMA
    if target == SCHEMA_TARGET_JSON_SCHEMA:
        planner = _Planner(SCHEMA_DIALECT_JSON_SCHEMA, rewrite=gemini_source, source=source)
        planner.walk(site.schema, (), 1)
        if planner.issues:
            return SchemaPlan(host="", schema=None, issues=tuple(planner.issues))
        planned_schema = _rewritten(site.schema, planner)
        if host:
            # N-SC-18: the host check runs only after planning is clean and
            # sees the rewritten schema.
            cycle = (
                _cycle_node_ids(planned_schema, required_only=False)
                if host == SCHEMA_HOST_ANTHROPIC and has_ref
                else set()
            )
            validator = _HostValidator(host, cycle)
            validator.walk(planned_schema, (), True)
            if validator.issues:
                return SchemaPlan(host="", schema=None, issues=tuple(validator.issues))
        return SchemaPlan(
            host=SCHEMA_DIALECT_JSON_SCHEMA,
            schema=planned_schema,
            issues=(),
        )
    if target == SCHEMA_TARGET_GEMINI:
        if gemini_source:
            return SchemaPlan(host=SCHEMA_DIALECT_GEMINI_SCHEMA, schema=site.schema, issues=())
        # N-SC-21: the Table GJ cycle rule is part of the default check and
        # emits its losses at each cycle subschema's pre-order position.
        preferred = _Planner(
            SCHEMA_DIALECT_GEMINI_JSON_SCHEMA,
            rules=True,
            cycle=(
                _cycle_node_ids(site.schema, required_only=True)
                if has_ref
                else set()
            ),
            source=source,
        )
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


# --- spec/24 §5a: host keyword subsets (N-SC-18..22) ---

SCHEMA_HOST_OPENAI_STRICT = "openai-strict"
SCHEMA_HOST_ANTHROPIC = "anthropic"

_HOST_ROOT_DETAIL = 'the schema root must declare type "object"'
_HOST_ADDITIONAL_PROPERTIES_DETAIL = (
    'schema keyword "additionalProperties" must be set to false on objects'
)
_HOST_REQUIRED_DETAIL = 'every property of an object must be listed in "required"'
_HOST_RECURSIVE_DETAIL = "recursive schemas are not supported by the target host"
_HOST_REF_INTERNAL_DETAIL = 'schema keyword "$ref" must be an internal reference'
_CYCLIC_REQUIRED_DETAIL = "cyclic references are only supported in non-required properties"
_ANY_OF_SIBLING_DETAIL = 'schema keyword "anyOf" cannot be combined with constraint keywords'
_ALL_OF_CONFLICT_DETAIL = 'schema keyword "allOf" cannot combine schemas with conflicting types'


def _host_no_equivalent(keyword: str) -> str:
    return f'schema keyword "{keyword}" is not supported by the target host'


def _all_of_nested_detail(keyword: str) -> str:
    return (
        f'schema keyword "allOf" cannot contain a member that directly holds "{keyword}"'
    )


_HOST_FORMAT_VALUES = {
    SCHEMA_HOST_OPENAI_STRICT: {
        "date-time", "time", "date", "duration", "email", "hostname", "ipv4",
        "ipv6", "uuid",
    },
    SCHEMA_HOST_ANTHROPIC: {
        "date-time", "time", "date", "duration", "email", "hostname", "uri",
        "ipv4", "ipv6", "uuid",
    },
}

_HOST_TABLES = {
    SCHEMA_HOST_OPENAI_STRICT: {
        "$ref", "$defs", "definitions", "properties", "required",
        "additionalProperties", "anyOf", "enum", "const", "minLength",
        "maxLength", "pattern", "format", "multipleOf", "maximum", "minimum",
        "exclusiveMaximum", "exclusiveMinimum", "minItems", "maxItems", "items",
        "description", "type",
    },
    SCHEMA_HOST_ANTHROPIC: {
        "$ref", "$defs", "definitions", "properties", "required",
        "additionalProperties", "anyOf", "allOf", "enum", "const", "pattern",
        "format", "items", "minItems", "title", "description", "default", "type",
    },
}

_HOST_ANY_OF_SIBLINGS = {
    "type", "properties", "additionalProperties", "required", "items", "enum",
    "const", "multipleOf", "maximum", "minimum", "exclusiveMaximum",
    "exclusiveMinimum", "maxLength", "minLength", "pattern", "minItems",
    "maxItems", "allOf", "oneOf", "not", "if", "then", "else", "$ref",
}


def _host_scalar_enum(value: Any) -> bool:
    if isinstance(value, bool) or value is None or isinstance(value, str):
        return True
    return _is_number(value)


def _host_is_object_schema(obj: dict[str, Any]) -> bool:
    declared = obj.get("type")
    if declared is None:
        return "properties" in obj
    if isinstance(declared, str):
        return declared == "object"
    if isinstance(declared, list):
        return any(item == "object" for item in declared)
    return False


def _host_type_set(obj: dict[str, Any]) -> set[str] | None:
    declared = obj.get("type")
    if declared is None:
        return None
    names: set[str] = set()
    if isinstance(declared, str):
        names.add(declared)
    elif isinstance(declared, list):
        names.update(item for item in declared if isinstance(item, str))
    return names


class _HostValidator:
    """Checks a planned schema against the host profile of N-SC-18
    (spec/24 §5a). It runs only after planning reported no violation and sees
    the rewritten schema."""

    def __init__(self, host: str, cycle: set[int]) -> None:
        self.host = host
        self.cycle = cycle
        self.issues: list[SchemaIssue] = []

    def _issue(self, path: SchemaPath, keyword: str, detail: str) -> None:
        self.issues.append(SchemaIssue(pointer=_pointer(path), keyword=keyword, detail=detail))

    def walk(self, obj: dict[str, Any], path: SchemaPath, at_root: bool) -> None:
        children: list[tuple[dict[str, Any], SchemaPath]] = []
        any_of_at = "anyOf" in obj
        table = _HOST_TABLES[self.host]
        for keyword, value in obj.items():
            at = path + (keyword,)
            if keyword not in table:
                if not (
                    self.host == SCHEMA_HOST_ANTHROPIC
                    and any_of_at
                    and keyword in _HOST_ANY_OF_SIBLINGS
                ):
                    self._issue(at, keyword, _host_no_equivalent(keyword))
            else:
                self._host_member(keyword, value, at)
            shape = _SHAPE_JSON_SCHEMA.get(keyword)
            if shape is not None:
                children.extend(_host_shape_children(value, shape, at))
        self._host_structural(obj, path, at_root, any_of_at)
        if id(obj) in self.cycle:
            self._issue(path, "$ref", _HOST_RECURSIVE_DETAIL)
        for child, child_path in children:
            self.walk(child, child_path, False)

    def _host_member(self, keyword: str, value: Any, at: SchemaPath) -> None:
        if keyword == "$ref":
            if isinstance(value, str) and not value.startswith("#"):
                self._issue(at, keyword, _HOST_REF_INTERNAL_DETAIL)
        elif keyword == "format":
            if not (isinstance(value, str) and value in _HOST_FORMAT_VALUES[self.host]):
                self._issue(at, keyword, _invalid_value(keyword))
        elif keyword == "minItems":
            if self.host == SCHEMA_HOST_ANTHROPIC and not (
                _is_number(value) and value in (0, 1)
            ):
                self._issue(at, keyword, _invalid_value(keyword))
        elif keyword == "enum":
            if isinstance(value, list) and not all(_host_scalar_enum(item) for item in value):
                self._issue(at, keyword, _invalid_value(keyword))
        elif keyword == "const":
            if not _host_scalar_enum(value):
                self._issue(at, keyword, _invalid_value(keyword))
        elif keyword == "additionalProperties":
            if value is not False:
                self._issue(at, keyword, _invalid_value(keyword))

    def _host_structural(
        self, obj: dict[str, Any], path: SchemaPath, at_root: bool, any_of_at: bool
    ) -> None:
        if self.host == SCHEMA_HOST_ANTHROPIC:
            # Rule 3: one loss for the combination, at the anyOf member
            # position (N-SC-22).
            if any_of_at:
                for keyword in obj:
                    if keyword != "anyOf" and keyword in _HOST_ANY_OF_SIBLINGS:
                        self._issue(path + ("anyOf",), "anyOf", _ANY_OF_SIBLING_DETAIL)
                        break
            # Rules 4 and 5: allOf composition, on two or more members.
            all_of = obj.get("allOf")
            if isinstance(all_of, list) and len(all_of) >= 2:
                members = [item if isinstance(item, dict) else None for item in all_of]
                types = [_host_type_set(member) if member is not None else None for member in members]
                for mi, member in enumerate(members):
                    if member is None:
                        continue
                    # Rule 5: directly held composition keywords in document order.
                    for keyword in member:
                        if keyword in ("$ref", "anyOf", "allOf"):
                            self._issue(
                                path + ("allOf", mi, keyword),
                                keyword,
                                _all_of_nested_detail(keyword),
                            )
                    # Rule 4: directly declared types disjoint from an earlier
                    # member's, reported once at the later member.
                    declared = types[mi]
                    if declared:
                        for earlier in types[:mi]:
                            if earlier and earlier.isdisjoint(declared):
                                self._issue(
                                    path + ("allOf", mi),
                                    "allOf",
                                    _ALL_OF_CONFLICT_DETAIL,
                                )
                                break
        # Rules on every object schema: an explicit additionalProperties:
        # false (Table O rule 2, Table A rule 1) and, on OpenAI, every
        # property in required (Table O rule 3).
        if _host_is_object_schema(obj):
            if "additionalProperties" not in obj:
                self._issue(path, "additionalProperties", _HOST_ADDITIONAL_PROPERTIES_DETAIL)
            if self.host == SCHEMA_HOST_OPENAI_STRICT:
                required = set()
                req_list = obj.get("required")
                if isinstance(req_list, list):
                    required.update(item for item in req_list if isinstance(item, str))
                properties = obj.get("properties")
                if isinstance(properties, dict):
                    for name in properties:
                        if name not in required:
                            self._issue(
                                path + ("properties", name),
                                "required",
                                _HOST_REQUIRED_DETAIL,
                            )
        # Table O rule 1: the root is a single-type object and not an anyOf.
        if at_root and self.host == SCHEMA_HOST_OPENAI_STRICT:
            root_object = obj.get("type") == "object"
            if any_of_at:
                root_object = False
            if not root_object:
                self._issue(path, "type", _HOST_ROOT_DETAIL)


def _host_shape_children(
    value: Any, shape: str, at: SchemaPath
) -> list[tuple[dict[str, Any], SchemaPath]]:
    if isinstance(value, list):
        if shape != "schemaArray":
            return []
        return [
            (item, at + (index,))
            for index, item in enumerate(value)
            if isinstance(item, dict)
        ]
    if not isinstance(value, dict):
        return []
    if shape == "schemas":
        return [
            (child, at + (name,))
            for name, child in value.items()
            if isinstance(child, dict)
        ]
    if shape in ("schema", "booleanOrSchema"):
        return [(value, at)]
    return []


def _cycle_node_ids(root: dict[str, Any], required_only: bool) -> set[int]:
    """Returns the ids of the subschemas on a reference cycle (N-SC-21).
    Table GJ passes required_only=True to drop every property edge entering a
    non-required property; Table A analyzes the full graph."""
    edges: dict[int, list[tuple[int, bool, bool]]] = {}
    order: list[int] = []

    def visit(obj: dict[str, Any]) -> int:
        node_id = id(obj)
        if node_id in edges:
            return node_id
        order.append(node_id)
        edges[node_id] = []
        required = set()
        req_list = obj.get("required")
        if isinstance(req_list, list):
            required.update(item for item in req_list if isinstance(item, str))
        for keyword, value in obj.items():
            if keyword == "$ref":
                if isinstance(value, str):
                    target = _decode_ref_target(root, value)
                    if target is not None:
                        edges[node_id].append((id(target), False, False))
            elif keyword == "properties":
                if isinstance(value, dict):
                    for name, child in value.items():
                        if isinstance(child, dict):
                            edges[node_id].append((id(child), True, name in required))
                            visit(child)
            elif keyword in ("$defs", "definitions", "patternProperties", "dependentSchemas"):
                if isinstance(value, dict):
                    for child in value.values():
                        if isinstance(child, dict):
                            edges[node_id].append((id(child), False, False))
                            visit(child)
            elif keyword in (
                "items", "contains", "propertyNames", "unevaluatedItems",
                "unevaluatedProperties", "not", "if", "then", "else",
                "contentSchema", "additionalProperties",
            ):
                if isinstance(value, dict):
                    edges[node_id].append((id(value), False, False))
                    visit(value)
            elif keyword in ("prefixItems", "anyOf", "allOf", "oneOf"):
                if isinstance(value, list):
                    for item in value:
                        if isinstance(item, dict):
                            edges[node_id].append((id(item), False, False))
                            visit(item)
        return node_id

    visit(root)
    # Strongly connected components (iterative Tarjan) over id keys.
    positions = {node_id: index for index, node_id in enumerate(order)}
    adjacency: list[list[int]] = [[] for _ in order]
    for node_index, node_id in enumerate(order):
        for target_id, property_edge, required_edge in edges[node_id]:
            if required_only and property_edge and not required_edge:
                continue
            if target_id in positions:
                adjacency[node_index].append(positions[target_id])
    count = len(order)
    num = [-1] * count
    low = [-1] * count
    on_stack = [False] * count
    stack: list[int] = []
    on_cycle: set[int] = set()
    counter = 0
    frames: list[tuple[int, int]] = []
    for start in range(count):
        if num[start] != -1:
            continue
        frames.append((start, 0))
        while frames:
            node_index, next_index = frames[-1]
            successors = adjacency[node_index]
            if next_index == 0 and num[node_index] == -1:
                num[node_index] = counter
                low[node_index] = counter
                counter += 1
                stack.append(node_index)
                on_stack[node_index] = True
            if next_index < len(successors):
                successor = successors[next_index]
                frames[-1] = (node_index, next_index + 1)
                if num[successor] == -1:
                    frames.append((successor, 0))
                elif on_stack[successor] and num[successor] < low[node_index]:
                    low[node_index] = num[successor]
                continue
            frames.pop()
            if low[node_index] == num[node_index]:
                component = []
                while stack:
                    top = stack.pop()
                    on_stack[top] = False
                    component.append(top)
                    if top == node_index:
                        break
                if len(component) >= 2 or node_index in adjacency[node_index]:
                    on_cycle.update(component)
            if frames:
                parent = frames[-1][0]
                if low[node_index] < low[parent]:
                    low[parent] = low[node_index]
    return {order[index] for index in on_cycle}


def _decode_ref_target(root: dict[str, Any], reference: str) -> dict[str, Any] | None:
    """Resolves the internal reference of N-SC-21: "#" or "#/segments" over
    the member names of properties, $defs, and definitions, over the element
    indexes of items, prefixItems, anyOf, allOf, and oneOf, and through an
    object-valued additionalProperties."""
    if reference == "#":
        return root
    if not reference.startswith("#/"):
        return None
    current: dict[str, Any] = root
    in_group = False
    segments = reference[2:].split("/")
    index = 0
    while index < len(segments):
        raw_segment = segments[index]
        segment = raw_segment.replace("~1", "/").replace("~0", "~")
        index += 1
        if in_group:
            child = current.get(segment)
            if not isinstance(child, dict):
                return None
            current = child
            in_group = False
            continue
        if segment in ("prefixItems", "anyOf", "allOf", "oneOf"):
            array = current.get(segment)
            if not isinstance(array, list) or index >= len(segments):
                return None
            position_raw = segments[index].replace("~1", "/").replace("~0", "~")
            index += 1
            try:
                position = int(position_raw)
            except ValueError:
                return None
            if position < 0 or position >= len(array):
                return None
            child = array[position]
            if not isinstance(child, dict):
                return None
            current = child
            continue
        if segment in ("properties", "$defs", "definitions"):
            group = current.get(segment)
            if not isinstance(group, dict):
                return None
            current = group
            in_group = True
            continue
        if segment in ("items", "additionalProperties"):
            child = current.get(segment)
            if not isinstance(child, dict):
                return None
            current = child
            continue
        return None
    return None if in_group else current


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
    host_schema: str = ""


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


def _request_site_host(req: Request, site: SchemaSite, target: str, profile: str) -> str:
    """Applies the gate of N-SC-18 to one site: an OpenAI profile checks a
    site only when its strict flag is true; the Anthropic profile checks the
    response-format site unconditionally and a tool only under strict. A site
    that fails the gate, a Gemini target, and an empty profile all keep the
    check off."""
    if target != SCHEMA_TARGET_JSON_SCHEMA or not profile:
        return ""
    if profile not in (SCHEMA_HOST_OPENAI_STRICT, SCHEMA_HOST_ANTHROPIC):
        return ""
    if site.path == "params.response_format.schema":
        if profile == SCHEMA_HOST_ANTHROPIC:
            return profile
        response_format = req.params.response_format if req.params else None
        if isinstance(response_format, ResponseFormatJsonSchema) and response_format.strict is True:
            return profile
        return ""
    match = re.fullmatch(r"tools\[(\d+)\]\.input_schema", site.path)
    if match:
        tools = req.tools or []
        index = int(match.group(1))
        if index < len(tools) and tools[index].strict is True:
            return profile
    return ""


def plan_strict_request(req: Request, target: str, options: StrictOptions) -> StrictRequestPlan:
    """Plans every schema site of a request (spec/24 §7, §12). Raises
    ValueError on a structural error or a malformed fallback name."""
    if options.schema_fallback_name:
        validate_schema_fallback_name(options.schema_fallback_name)
    sites = request_schema_sites(req)
    planned: list[SchemaPlan] = []
    losses: list[Loss] = []
    request = req
    changed = False
    for site in sites:
        result = plan_schema_hosted(
            site, target, _request_site_host(req, site, target, options.host_schema)
        )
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
