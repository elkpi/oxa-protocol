"""Normative comparison rules of vectors/README.md.

1. Structural JSON equality (key order irrelevant, arrays ordered, strings exact).
2. Integers stay integers — 1 does not match 1.0 (spec/01 INV-7).
3. Raw JSON strings are JSON strings, covered by rule 1.
4. Losses compare as unordered multisets keyed on (path, field, reason).
"""

from __future__ import annotations

import json
import re
from collections import Counter
from decimal import Decimal
from typing import Any

from oxa._wire import RawJSONObject
from oxa.ir import Loss

# Largest exponent magnitude a comparison accepts for non-zero numbers
# (vectors/README.md rule 2). Also the bound every other harness uses.
MAX_EXPONENT_MAGNITUDE = 999_999_999_999_999_999

# JSON number grammar (RFC 8259): -?int(.frac)?([eE][+-]?exp)?
_DECIMAL_TOKEN = re.compile(r"(-?)([0-9]+)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?")


class FloatToken:
    """A parsed JSON number that remembers its exact source token.

    Vector documents are read with ``parse_float=FloatToken`` so expected
    decimals keep their full precision; a plain ``float`` would round them to
    binary and hide within-range precision loss (vectors/README.md rule 2).

    Duck-typed like the Jev face's ``NumberToken`` (exposes ``token``) so one
    comparison path serves both, but owned by the harness: a face must not
    become a dependency of the vector runner. The exact value rides in
    ``identity`` — a canonical decimal-identity string — never a binary float,
    so numbers outside a float's range still compare exactly.

    A non-zero token whose exponent magnitude exceeds
    ``MAX_EXPONENT_MAGNITUDE`` raises ValueError at construction, like the
    Rust/TypeScript/C++ harnesses; zero is accepted at any exponent.
    """

    __slots__ = ("token", "_identity_cache")

    def __init__(self, token: str) -> None:
        self.token = token
        self._identity_cache = (token, _decimal_identity(token))

    def _identity_for(self, token: str) -> str:
        cached_token, cached_identity = self._identity_cache
        if token == cached_token:
            return cached_identity
        identity = _decimal_identity(token)
        self._identity_cache = (token, identity)
        return identity

    @property
    def identity(self) -> str:
        """Return the identity for a snapshot of the current token."""
        return self._identity_for(self.token)

    def __repr__(self) -> str:  # pragma: no cover - debugging aid
        return f"FloatToken({self.token!r})"


def _decimal_identity(token: str) -> str:
    """Canonical identity of a JSON number token (vectors/README.md rule 2).

    Mirrors the Rust/TypeScript/C++ decimal-identity functions: sign,
    significant digits with leading/trailing zeros stripped, and a decimal
    exponent. Two tokens with the same identity are the same exact value
    regardless of spelling (``10.0`` == ``1e+01``; ``1.50`` == ``1.5``).

    Zero is exact at any exponent (checked before the bound). A non-zero token
    whose exponent magnitude exceeds ``MAX_EXPONENT_MAGNITUDE`` raises
    ValueError, and a malformed token raises ValueError — the caller reports a
    comparison failure rather than falling back to a float.
    """
    match = _DECIMAL_TOKEN.fullmatch(token)
    if match is None:
        raise ValueError(f"invalid JSON number token {token}")
    sign_char, int_part, fraction, exp_text = match.groups()
    fraction = fraction or ""
    digits = int_part + fraction
    if not digits.strip("0"):
        return "+0e0"
    exponent_text = exp_text or "0"
    exponent_digits = exponent_text.lstrip("+-").lstrip("0") or "0"
    if len(exponent_digits) > len(str(MAX_EXPONENT_MAGNITUDE)):
        raise ValueError(f"invalid JSON number token {token}")
    exponent = int(exponent_digits)
    if exponent > MAX_EXPONENT_MAGNITUDE:
        raise ValueError(f"invalid JSON number token {token}")
    if exponent_text.startswith("-"):
        exponent = -exponent
    significant = digits.lstrip("0")
    scale = len(fraction) - exponent - (len(significant) - len(significant.rstrip("0")))
    sign = "-" if sign_char else "+"
    return f"{sign}{significant.rstrip('0')}e{scale}"


def _is_token_number(value: Any) -> bool:
    """True for a token-preserving number wrapper (FloatToken, Jev NumberToken)
    or a bare Decimal produced by a face."""
    if isinstance(value, Decimal):
        return True
    if isinstance(value, (bool, int, float)) or value is None:
        return False
    return isinstance(getattr(value, "token", None), str)


def _literal_text(value: Any, is_token: bool) -> str | None:
    """The source spelling of a JSON number, or None when value is not one."""
    if isinstance(value, bool) or value is None:
        return None
    if is_token:
        token = getattr(value, "token", None)
        if isinstance(token, str):
            return token
        if isinstance(value, Decimal):
            return str(value)
        return None
    if isinstance(value, int):
        return str(value)
    if isinstance(value, float):
        return repr(value)
    return None


def _is_integer_number(text: str) -> bool:
    """Whether a validated number spelling has no fraction or exponent."""
    return not any(ch in text for ch in ".eE")


def _carrier_source(carrier: RawJSONObject) -> Any:
    """Parses a raw carrier's source text, mirroring what dump_json emits.

    A carrier whose materialized dict no longer matches its retained raw text
    would fail real encoding with "raw JSON no longer matches its value"; the
    comparison must fail the same way instead of silently comparing the stale
    source text. The staleness check reuses dump_json's exact comparison
    (plain-float parse), then re-parses with exact tokens for the actual
    comparison.
    """
    from oxa._raw_schema import _same_value
    from oxa._wire import _reject_constant

    if not _same_value(json.loads(carrier.raw, parse_constant=_reject_constant), dict(carrier)):
        raise AssertionError(
            "raw JSON no longer matches its value: the carrier dict was edited "
            "after construction and would fail encoding"
        )
    return json.loads(carrier.raw, parse_float=FloatToken)


def compare_json(expected: Any, actual: Any, path: str = "") -> None:
    """Compares two parsed JSON values structurally under INV-7.

    Raises AssertionError describing the first mismatch path.
    """
    # A raw carrier keeps its source text; compare what it will emit, so opaque
    # schema numbers are compared by their exact decimal token, not the rounded
    # Python floats materialized from them. A token the harness cannot represent
    # exactly fails the comparison here with its path, not as a bare ValueError.
    if isinstance(expected, RawJSONObject) or isinstance(actual, RawJSONObject):
        loc = path or "<root>"
        try:
            if isinstance(expected, RawJSONObject):
                expected = _carrier_source(expected)
            if isinstance(actual, RawJSONObject):
                actual = _carrier_source(actual)
        except ValueError as exc:
            raise AssertionError(f"{loc}: {exc}") from exc

    expected_is_token = _is_token_number(expected)
    actual_is_token = _is_token_number(actual)
    if expected_is_token or actual_is_token:
        # A token-preserving wrapper compares by exact decimal identity against
        # builtin numbers (Jev carries raw number literals, INV-1); builtin-vs-
        # builtin comparisons below keep the INV-7 int/float distinction.
        loc = path or "<root>"
        # Use the same spelling snapshots for type checks and normalization,
        # even if a caller changes a token while this comparison is running.
        expected_text = _literal_text(expected, expected_is_token)
        actual_text = _literal_text(actual, actual_is_token)
        if expected_text is None or actual_text is None:
            raise AssertionError(
                f"type mismatch at {loc}: a token-preserving number cannot "
                "match a non-number"
            )
        if _is_integer_number(expected_text) != _is_integer_number(actual_text):
            raise AssertionError(
                f"type mismatch at {loc}: integer does not match float (INV-7)"
            )
        try:
            expected_identity = (
                expected._identity_for(expected_text) if isinstance(expected, FloatToken)
                else _decimal_identity(expected_text)
            )
            actual_identity = (
                actual._identity_for(actual_text) if isinstance(actual, FloatToken)
                else _decimal_identity(actual_text)
            )
        except ValueError as exc:
            raise AssertionError(f"{loc}: {exc}") from exc
        if expected_identity != actual_identity:
            raise AssertionError(
                f"number differs at {loc}: expected {expected_text}, got {actual_text}"
            )
        return

    if isinstance(expected, bool) or isinstance(actual, bool):
        if not (isinstance(expected, bool) and isinstance(actual, bool)):
            loc = path or "<root>"
            raise AssertionError(
                f"type mismatch at {loc}: expected {type(expected).__name__}, got {type(actual).__name__}"
            )
        if expected != actual:
            loc = path or "<root>"
            raise AssertionError(f"bool differs at {loc}: expected {expected}, got {actual}")
        return

    if isinstance(expected, int) or isinstance(actual, int):
        if not (isinstance(expected, int) and isinstance(actual, int)):
            loc = path or "<root>"
            raise AssertionError(
                f"type mismatch at {loc}: expected {type(expected).__name__}, got {type(actual).__name__}"
            )
        if expected != actual:
            loc = path or "<root>"
            raise AssertionError(f"int differs at {loc}: expected {expected}, got {actual}")
        return

    if isinstance(expected, float) or isinstance(actual, float):
        if not (isinstance(expected, float) and isinstance(actual, float)):
            loc = path or "<root>"
            raise AssertionError(
                f"type mismatch at {loc}: expected {type(expected).__name__}, got {type(actual).__name__}"
            )
        if expected != actual:
            loc = path or "<root>"
            raise AssertionError(f"float differs at {loc}: expected {expected}, got {actual}")
        return

    if isinstance(expected, str) or isinstance(actual, str):
        if not (isinstance(expected, str) and isinstance(actual, str)):
            loc = path or "<root>"
            raise AssertionError(
                f"type mismatch at {loc}: expected {type(expected).__name__}, got {type(actual).__name__}"
            )
        if expected != actual:
            loc = path or "<root>"
            raise AssertionError(f"string differs at {loc}: expected {expected!r}, got {actual!r}")
        return

    if expected is None or actual is None:
        if expected is not actual:
            loc = path or "<root>"
            raise AssertionError(f"null differs at {loc}: expected {expected}, got {actual}")
        return

    if isinstance(expected, list) or isinstance(actual, list):
        if not (isinstance(expected, list) and isinstance(actual, list)):
            loc = path or "<root>"
            raise AssertionError(
                f"type mismatch at {loc}: expected {type(expected).__name__}, got {type(actual).__name__}"
            )
        if len(expected) != len(actual):
            loc = path or "<root>"
            raise AssertionError(
                f"array length mismatch at {loc}: expected {len(expected)}, got {len(actual)}"
            )
        for i, (exp_item, act_item) in enumerate(zip(expected, actual)):
            compare_json(exp_item, act_item, f"{path}[{i}]")
        return

    if isinstance(expected, dict) or isinstance(actual, dict):
        if not (isinstance(expected, dict) and isinstance(actual, dict)):
            loc = path or "<root>"
            raise AssertionError(
                f"type mismatch at {loc}: expected {type(expected).__name__}, got {type(actual).__name__}"
            )
        for k, v in expected.items():
            if k not in actual:
                loc = path or "<root>"
                raise AssertionError(f"missing key {k!r} at {loc}")
            subpath = f"{path}.{k}" if path else str(k)
            if (
                k == "specVersion"
                and isinstance(v, str)
                and isinstance(actual[k], str)
                and v in ("0.1.0", "0.2.0", "0.3.0")
                and actual[k] in ("0.1.0", "0.2.0", "0.3.0")
            ):
                continue
            compare_json(v, actual[k], subpath)
        for k in actual:
            if k not in expected:
                loc = path or "<root>"
                raise AssertionError(f"unexpected key {k!r} at {loc}")
        return

    loc = path or "<root>"
    raise AssertionError(f"unhandled JSON type at {loc}: {type(expected)}")


def compare_losses(expected: list[Loss], reported: list[Loss]) -> None:
    """Compares losses as an unordered multiset keyed on (path, field, reason).

    detail is informational and not part of the matching key.
    """
    exp_counts: Counter[tuple[str, str, str]] = Counter(
        (loss.path, loss.field, loss.reason) for loss in expected
    )
    rep_counts: Counter[tuple[str, str, str]] = Counter(
        (loss.path, loss.field, loss.reason) for loss in reported
    )

    problems: list[str] = []
    for key, count in exp_counts.items():
        if rep_counts.get(key, 0) < count:
            problems.append(
                f"expected loss not reported (or reported fewer times): "
                f"path={key[0]!r} field={key[1]!r} reason={key[2]!r}"
            )
    for key, count in rep_counts.items():
        if exp_counts.get(key, 0) < count:
            problems.append(
                f"unexpected loss reported: path={key[0]!r} field={key[1]!r} reason={key[2]!r}"
            )

    if problems:
        raise AssertionError("; ".join(problems))
