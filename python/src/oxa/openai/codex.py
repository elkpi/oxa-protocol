"""Codex 客户端元数据只读检查（spec/23）。不改变协议转换或准入策略。"""

import json
import re
from dataclasses import dataclass
from typing import Any, NoReturn

from oxa.openai._codex_fields import CARRIER as _CARRIER
from oxa.openai._codex_fields import FLAT as _FLAT
from oxa.openai._codex_fields import OBSERVED_TURN as _OBSERVED_TURN
from oxa.openai._codex_fields import TURN as _TURN

CARRIER: str = _CARRIER


@dataclass(frozen=True)
class TurnField:
    """内层已声明键及其声明类型。"""

    key: str
    kind: str


@dataclass(frozen=True)
class FieldCatalog:
    """本次发布内置的 Codex 字段清单（spec/23）；三个集合按键名升序。"""

    declared_flat: tuple[str, ...]
    declared_turn: tuple[TurnField, ...]
    observed_turn: tuple[str, ...]


@dataclass(frozen=True)
class TurnClassification:
    """内层键的分类结果；kind 只在 declared 时存在。"""

    classification: str
    kind: str | None
    listed: bool


@dataclass(frozen=True)
class FlatClassification:
    """外层键的分类结果；外层没有 observed 分类。"""

    classification: str
    listed: bool


def catalog() -> FieldCatalog:
    """返回本次发布内置的字段清单；元组按值返回，调用方无法改写内部表。"""
    return FieldCatalog(
        declared_flat=tuple(sorted(_FLAT)),
        declared_turn=tuple(TurnField(key, kind) for key, kind in sorted(_TURN.items())),
        observed_turn=tuple(sorted(_OBSERVED_TURN)),
    )


def classify_turn_key(key: str) -> TurnClassification:
    """按清单对内层 turn 键分类；不读取载荷，不做类型匹配，键名区分大小写。"""
    kind = _TURN.get(key)
    if kind is not None:
        return TurnClassification("declared", kind, True)
    if key in _OBSERVED_TURN:
        return TurnClassification("observed", None, True)
    return TurnClassification("unknown", None, False)


def classify_flat_key(key: str) -> FlatClassification:
    """按清单对外层 client_metadata 键分类；外层没有观测分类。"""
    if key in _FLAT:
        return FlatClassification("declared", True)
    return FlatClassification("unknown", False)


@dataclass(frozen=True)
class Options:
    """零使用默认值；max_fields 可调高到硬上限，其余预算只能收紧。"""

    include_ui_locale: bool = False
    max_request_bytes: int = 0
    max_turn_bytes: int = 0
    max_depth: int = 0
    max_keys: int = 0
    max_fields: int = 0

    def __post_init__(self) -> None:
        # 选项类型错误应报结构错误而非崩溃或静默误判（spec/23）。
        for name in ("max_request_bytes", "max_turn_bytes", "max_depth", "max_keys", "max_fields"):
            value = getattr(self, name)
            if not isinstance(value, int) or isinstance(value, bool):
                raise TypeError(f"{name} must be an integer, got {value!r}")


@dataclass(frozen=True)
class Field:
    path: tuple[str, ...]
    classification: str
    type: str


@dataclass(frozen=True)
class Report:
    source: str
    status: str
    fields: tuple[Field, ...] = ()
    code: str | None = None
    ui_locale: str | None = None

    def to_dict(self) -> dict[str, Any]:
        """路径含不可信键名，请勿直接写入日志。"""
        out: dict[str, Any] = {
            "source": self.source,
            "status": self.status,
            "fields": [
                {"path": list(f.path), "classification": f.classification, "type": f.type}
                for f in self.fields
            ],
        }
        if self.code is not None:
            out["code"] = self.code
        if self.ui_locale is not None:
            out["ui_locale"] = self.ui_locale
        return out


class _InspectionError(ValueError):
    pass


def _limit(n: int, maximum: int) -> int:
    return n if 0 < n < maximum else maximum


def _field_limit(n: int) -> int:
    """报告字段数预算：默认 1,024，可调高到硬上限 1,048,576（spec/23）。"""
    if n <= 0:
        return 1024
    return min(n, 1 << 20)


class _Scanner:
    """单遍校验语法、重复键和 Unicode 转义，只保留受预算限制的直接成员。

    与 go/openai/codex/inspect.go、ts/src/openai/codex/index.ts 的 Scanner 同构，
    修改时同步；不构建完整值树，避免大元数据按成员数放大内存（spec/23）。
    """

    __slots__ = ("text", "pos", "end", "collect_cap", "want_key", "truncated")

    def __init__(
        self,
        text: str,
        start: int = 0,
        end: int | None = None,
        collect_cap: int | None = None,
        want_key: str | None = None,
    ) -> None:
        self.text = text
        self.pos = start
        self.end = len(text) if end is None else end
        self.collect_cap = collect_cap
        self.want_key = want_key
        self.truncated = False

    def _fail(self, code: str = "invalid_json") -> NoReturn:
        raise _InspectionError(code)

    def _skip_ws(self) -> None:
        text = self.text
        pos = self.pos
        end = self.end
        while pos < end and text[pos] in " \t\n\r":
            pos += 1
        self.pos = pos

    def _value(self) -> str:
        """解析一个值并递归校验；返回其 JSON 种类。"""
        self._skip_ws()
        text = self.text
        pos = self.pos
        if pos >= self.end:
            self._fail()
        char = text[pos]
        if char == "{":
            self._object(False)
            return "object"
        if char == "[":
            self._array()
            return "array"
        if char == '"':
            self._string(False)
            return "string"
        if char == "t":
            self._literal("true")
            return "boolean"
        if char == "f":
            self._literal("false")
            return "boolean"
        if char == "n":
            self._literal("null")
            return "null"
        if char == "-" or "0" <= char <= "9":
            self._number()
            return "number"
        self._fail()

    def _object(self, collect: bool) -> list[tuple[str, str, int, int]]:
        self.pos += 1  # '{'
        self._skip_ws()
        if self.pos < self.end and self.text[self.pos] == "}":
            self.pos += 1
            return []
        members: list[tuple[str, str, int, int]] = []
        seen: set[str] = set()
        while True:
            self._skip_ws()
            if self.pos >= self.end or self.text[self.pos] != '"':
                self._fail()
            key = self._string(True)
            if key in seen:
                self._fail("duplicate_key")
            seen.add(key)
            self._skip_ws()
            if self.pos >= self.end or self.text[self.pos] != ":":
                self._fail()
            self.pos += 1
            self._skip_ws()
            start = self.pos
            kind = self._value()
            end = self.pos
            if collect and (self.want_key is None or key == self.want_key):
                if self.collect_cap is None or len(members) < self.collect_cap:
                    members.append((key, kind, start, end))
                else:
                    self.truncated = True
            self._skip_ws()
            if self.pos >= self.end:
                self._fail()
            char = self.text[self.pos]
            if char == ",":
                self.pos += 1
            elif char == "}":
                self.pos += 1
                return members
            else:
                self._fail()

    def _array(self) -> None:
        self.pos += 1  # '['
        self._skip_ws()
        if self.pos < self.end and self.text[self.pos] == "]":
            self.pos += 1
            return
        while True:
            self._value()
            self._skip_ws()
            if self.pos >= self.end:
                self._fail()
            char = self.text[self.pos]
            if char == ",":
                self.pos += 1
            elif char == "]":
                self.pos += 1
                return
            else:
                self._fail()

    def _literal(self, word: str) -> None:
        if not self.text.startswith(word, self.pos) or self.pos + len(word) > self.end:
            self._fail()
        self.pos += len(word)

    def _number(self) -> None:
        text = self.text
        end = self.end
        pos = self.pos
        if pos < end and text[pos] == "-":
            pos += 1
        if pos >= end:
            self._fail()
        char = text[pos]
        if char == "0":
            pos += 1
        elif "1" <= char <= "9":
            pos += 1
            while pos < end and "0" <= text[pos] <= "9":
                pos += 1
        else:
            self._fail()
        if pos < end and text[pos] == ".":
            pos += 1
            if pos >= end or not ("0" <= text[pos] <= "9"):
                self._fail()
            while pos < end and "0" <= text[pos] <= "9":
                pos += 1
        if pos < end and text[pos] in "eE":
            pos += 1
            if pos < end and text[pos] in "+-":
                pos += 1
            if pos >= end or not ("0" <= text[pos] <= "9"):
                self._fail()
            while pos < end and "0" <= text[pos] <= "9":
                pos += 1
        self.pos = pos

    def _hex4(self) -> int:
        pos = self.pos
        if pos + 4 > self.end:
            self._fail()
        digits = self.text[pos : pos + 4]
        for char in digits:
            if char not in "0123456789abcdefABCDEF":
                self._fail()
        self.pos = pos + 4
        return int(digits, 16)

    def _string(self, decode: bool) -> str:
        text = self.text
        end = self.end
        start = self.pos
        pos = start + 1  # 跳过开头引号
        escaped = False
        while True:
            if pos >= end:
                self._fail()
            char = text[pos]
            if char == '"':
                self.pos = pos + 1
                if not decode:
                    return ""
                # 无转义时切片即解码结果（Python 切片是独立拷贝）；有转义时交给标准库
                # 解码，避免逐个转义生成中间字符串而放大内存。
                if not escaped:
                    return text[start + 1 : pos]
                return _decode_string_literal(text[start : pos + 1])
            if char < " " or 0xD800 <= ord(char) <= 0xDFFF:
                self._fail()
            if char != "\\":
                pos += 1
                continue
            escaped = True
            pos += 1
            if pos >= end:
                self._fail()
            if text[pos] != "u":
                if text[pos] not in '"\\/bfnrt':
                    self._fail()
                pos += 1
                continue
            self.pos = pos + 1
            codepoint = self._hex4()
            pos = self.pos
            if 0xD800 <= codepoint <= 0xDBFF:
                if pos + 2 > end or text[pos] != "\\" or text[pos + 1] != "u":
                    self._fail()
                self.pos = pos + 2
                low = self._hex4()
                pos = self.pos
                if not 0xDC00 <= low <= 0xDFFF:
                    self._fail()
            elif 0xDC00 <= codepoint <= 0xDFFF:
                self._fail()

    def open_document(self) -> list[tuple[str, str, int, int]]:
        """校验整份文档并要求根为对象；返回源顺序的直接成员。"""
        self._skip_ws()
        if self.pos >= self.end:
            self._fail()
        if self.text[self.pos] != "{":
            self._value()
            self._skip_ws()
            if self.pos != self.end:
                self._fail()
            self._fail("type_mismatch")
        members = self._object(True)
        self._skip_ws()
        if self.pos != self.end:
            self._fail()
        return members


_ESCAPE = re.compile(r'\\(?:u[0-9a-fA-F]{4}|["\\/bfnrt])')
# 孤立代理码点在 surrogatepass 编码下是 ED A0..BF xx；合法的 U+D000..U+D7FF
# 虽然是 ED 开头，但第二个字节是 80..9F，不能仅凭 ED 判定。
_SURROGATE_UTF8 = re.compile(rb"\xed[\xa0-\xbf]")


def _decoded_size(text: str, start: int, end: int) -> int:
    """[start, end) 内已校验的字符串字面量解码后的 UTF-8 字节数；不构造解码结果。"""
    total = 0
    last = start + 1  # 跳过开头引号
    ascii_only = text.isascii()

    def segment_bytes(a: int, b: int) -> int:
        if a >= b:
            return 0
        if ascii_only:
            return b - a
        segment = text[a:b]
        return len(segment) if segment.isascii() else len(segment.encode())

    for match in _ESCAPE.finditer(text, last, end - 1):
        # 高代理已在上一轮把 last 推到低代理转义之后，finditer 仍会返回低代理匹配。
        if match.start() < last:
            continue
        total += segment_bytes(last, match.start())
        token = match.group()
        if token[1] != "u":
            total += 1
            last = match.end()
            continue
        codepoint = int(token[2:], 16)
        if 0xD800 <= codepoint <= 0xDBFF:
            # 已校验：高代理后紧跟低代理转义，两个转义合计 4 字节。
            total += 4
            last = match.end() + 6
            continue
        total += 1 if codepoint < 0x80 else 2 if codepoint < 0x800 else 3
        last = match.end()
    total += segment_bytes(last, end - 1)
    return total


def _utf8_size(text: str, budget: int) -> tuple[int, bool]:
    """分块计算字符串的 UTF-8 字节数及是否可编码。

    预算先于编码合法性（spec/23）：孤立代理码点按 3 字节计入。
    _SURROGATE_UTF8 只匹配代理码点编码（ED A0..BF），不会误判 U+D000..U+D7FF；
    分块避免为整份请求再复制一份字节。
    """
    total = 0
    valid = True
    for start in range(0, len(text), 1 << 20):
        chunk = text[start : start + (1 << 20)].encode("utf-8", "surrogatepass")
        if valid and b"\xed" in chunk and _SURROGATE_UTF8.search(chunk):
            valid = False
        total += len(chunk)
        if total > budget:
            return total, True
    return total, valid


def _decode_string_literal(literal: str) -> str:
    try:
        value = json.loads(literal)
    except (UnicodeError, ValueError):
        raise _InspectionError("invalid_json") from None
    if not isinstance(value, str):
        raise _InspectionError("type_mismatch")
    try:
        value.encode("utf-8")
    except UnicodeError:
        raise _InspectionError("invalid_json") from None
    return value


def _prepare(raw: str | bytes, budget: int, options: Options) -> str:
    """先查字节预算与输入编码，再执行语法无关的深度/键数预检（spec/23）。"""
    if isinstance(raw, bytes):
        if len(raw) > budget:
            raise _InspectionError("byte_limit")
        try:
            text = raw.decode("utf-8")
        except UnicodeError:
            raise _InspectionError("invalid_json") from None
    else:
        text = raw
        if len(text) > budget:  # 码点数不超过 UTF-8 字节数
            raise _InspectionError("byte_limit")
        if not text.isascii():
            size, valid = _utf8_size(text, budget)
            if size > budget:
                raise _InspectionError("byte_limit")
            if not valid:
                raise _InspectionError("invalid_json")
    _preflight(text, options)
    return text


def _remaining_fields(options: Options, fields: list[Field]) -> int:
    return max(0, _field_limit(options.max_fields) - len(fields))


def _preflight(text: str, options: Options) -> None:
    """语法无关的预算扫描：深度、键数按首个超限返回，先于语法与重复键（spec/23）。"""
    max_depth = _limit(options.max_depth, 128)
    max_keys = _limit(options.max_keys, 1 << 20)
    depth = keys = 0
    quoted = escaped = False
    for char in text:
        if escaped:
            escaped = False
        elif quoted and char == "\\":
            escaped = True
        elif char == '"':
            quoted = not quoted
        elif not quoted:
            if char in "[{":
                depth += 1
                if depth > max_depth:
                    raise _InspectionError("depth_limit")
            elif char in "]}":
                if depth > 0:
                    depth -= 1
            elif char == ":":
                keys += 1
                if keys > max_keys:
                    raise _InspectionError("key_limit")


def _push_field(fields: list[Field], options: Options, field: Field) -> None:
    """字段数预算跨外层与内层累计（spec/23）；超限报 field_limit。"""
    if len(fields) + 1 > _field_limit(options.max_fields):
        raise _InspectionError("field_limit")
    fields.append(field)


def _turn(raw: str | bytes, options: Options, fields: list[Field]) -> str | None:
    text = _prepare(raw, _limit(options.max_turn_bytes, 1 << 20), options)
    scanner = _Scanner(text, collect_cap=_remaining_fields(options, fields))
    members = scanner.open_document()
    if scanner.truncated:
        raise _InspectionError("field_limit")
    locale = None
    for name, kind, start, end in members:
        expected = _TURN.get(name)
        if expected not in (None, "any", kind):
            raise _InspectionError("type_mismatch")
        classification = (
            "declared" if expected else "observed" if name in _OBSERVED_TURN else "unknown"
        )
        _push_field(
            fields, options, Field(("client_metadata", _CARRIER, name), classification, kind)
        )
        if name == "ui_locale" and options.include_ui_locale is True and kind == "string":
            locale = _decode_string_literal(text[start:end])
    return locale


def _inspect(raw: str | bytes, options: Options, source: str) -> Report:
    fields: list[Field] = []
    locale = None
    try:
        if source == "turn":
            locale = _turn(raw, options, fields)
        else:
            text = _prepare(raw, _limit(options.max_request_bytes, 32 << 20), options)
            root_scanner = _Scanner(text, want_key="client_metadata")
            root = root_scanner.open_document()
            if not root:
                return Report(source, "absent")
            _, kind, meta_start, meta_end = root[0]
            if kind != "object":
                raise _InspectionError("type_mismatch")
            meta_scanner = _Scanner(
                text,
                start=meta_start,
                end=meta_end,
                collect_cap=_remaining_fields(options, fields),
            )
            members = meta_scanner.open_document()
            if meta_scanner.truncated:
                raise _InspectionError("field_limit")
            for name, kind, start, end in members:
                if kind != "string":
                    raise _InspectionError("type_mismatch")
                classification = "declared" if name in _FLAT else "unknown"
                _push_field(
                    fields, options, Field(("client_metadata", name), classification, "string")
                )
                if name == _CARRIER:
                    # 内层字节预算先于载体解码（spec/23）：超限时不构造解码副本。
                    if _decoded_size(text, start, end) > _limit(options.max_turn_bytes, 1 << 20):
                        raise _InspectionError("byte_limit")
                    locale = _turn(_decode_string_literal(text[start:end]), options, fields)
    except _InspectionError as exc:
        code = str(exc)
        status = "limit_exceeded" if code.endswith("_limit") else "malformed"
        return Report(source, status, code=code)
    except (UnicodeError, json.JSONDecodeError):
        return Report(source, "malformed", code="invalid_json")
    return Report(source, "parsed", tuple(fields), ui_locale=locale)


def inspect_request(raw: str | bytes, options: Options = Options()) -> Report:
    """只检查请求元数据，不要求 model 或 input。"""
    return _inspect(raw, options, "request")


def inspect_turn(raw: str | bytes, options: Options = Options()) -> Report:
    """检查 turn JSON 文本，例如兼容头值。"""
    return _inspect(raw, options, "turn")
