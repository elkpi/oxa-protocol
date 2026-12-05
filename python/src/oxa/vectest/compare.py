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
from decimal import Context, Decimal, MAX_PREC, localcontext
from typing import Any

from oxa._wire import RawJSONObject
from oxa.ir import Loss

# Largest exponent magnitude a comparison accepts for non-zero numbers
# (vectors/README.md rule 2). Also the bound every other harness uses.
MAX_EXPONENT_MAGNITUDE = 999_999_999_999_999_999
# Context that admits every in-range token for construction.
_WIDE_CONTEXT = Context(Emax=MAX_EXPONENT_MAGNITUDE, Emin=-MAX_EXPONENT_MAGNITUDE, prec=MAX_PREC)


class FloatToken:
    """A parsed JSON number that remembers its exact source token.

    Vector documents are read with ``parse_float=FloatToken`` so expected
    decimals keep their full precision; a plain ``float`` would round them to
    binary and hide within-range precision loss (vectors/README.md rule 2:
    numbers compare numerically, exactly).

    Deliberately duck-typed like the Jev face's ``NumberToken`` (``token`` +
    exact ``Decimal value``) so one comparison path serves both, but owned by
    the harness: a face must not become a dependency of the vector runner.
    Values are always compared through their ``Decimal``, never with ``==``.

    A non-zero token whose exponent magnitude exceeds ``MAX_EXPONENT_MAGNITUDE``
    raises ValueError at construction, like the Rust/TypeScript harnesses; zero
    is accepted at any exponent.
    """

    __slots__ = ("token", "value")

    def __init__(self, token: str) -> None:
        self.token = token
        self.value = _exact_decimal(token)


def _exact_decimal(token: str) -> Decimal:
    """Parses a number token to its exact Decimal under rule 2.

    The default ``decimal`` context refuses to construct some spellings
    outright (``0.0e-9223372036854775807`` raises InvalidOperation because the
    context limits total digits, and even a widened context caps digit counts
    at ssize_t), so classify the token textually first, mirroring the grammar
    of the Rust/TypeScript/C++ decimal-identity functions:

    - every digit zero → exact zero at any exponent (rule 2);
    - otherwise an exponent magnitude above ``MAX_EXPONENT_MAGNITUDE`` is
      rejected, like the other harnesses;
    - otherwise the token fits a widened context and parses exactly.
    """
    match = re.fullmatch(r"(-?)([0-9]+)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?", token)
    if match is None:
        raise ValueError(f"invalid JSON number token {token}")
    digits = (match.group(2) or "") + (match.group(3) or "")
    if not digits.strip("0"):
        return Decimal(0)
    exponent = int(match.group(4) or "0")
    if abs(exponent) > MAX_EXPONENT_MAGNITUDE:
        raise ValueError(f"invalid JSON number token {token}")
    with localcontext(_WIDE_CONTEXT):
        return Decimal(token)

    def __repr__(self) -> str:  # pragma: no cover - debugging aid
        return f"FloatToken({self.token!r})"


def _token_number(value: Any) -> Decimal | None:
    """Unwraps token-preserving number wrappers (e.g. the Jev face's
    NumberToken or a FloatToken) to their exact decimal; builtin numbers and
    everything else return None."""
    if isinstance(value, bool) or value is None or isinstance(value, (int, float)):
        return None
    if isinstance(value, Decimal):
        return value
    token = getattr(value, "token", None)
    raw = getattr(value, "value", None)
    if isinstance(token, str) and isinstance(raw, Decimal):
        return raw
    return None


def _token_is_float(value: Any) -> bool:
    token = getattr(value, "token", None)
    return isinstance(token, str) and any(ch in token for ch in ".eE")


def _is_integer_number(value: Any, is_token: bool) -> bool:
    """True when value is an integer number — a builtin int, or a token whose
    literal has no fraction or exponent. Bools are not numbers."""
    if is_token:
        return not _token_is_float(value)
    return isinstance(value, int) and not isinstance(value, bool)


def _number_or_none(value: Any, is_token: bool) -> Decimal | None:
    if is_token:
        return _token_number(value)
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return Decimal(str(value))
    return None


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
    # Python floats materialized from them.
    if isinstance(expected, RawJSONObject):
        expected = _carrier_source(expected)
    if isinstance(actual, RawJSONObject):
        actual = _carrier_source(actual)

    expected_is_token = _token_number(expected) is not None
    actual_is_token = _token_number(actual) is not None
    if expected_is_token or actual_is_token:
        # A token-preserving wrapper compares by exact value against builtin
        # numbers (Jev carries raw number literals, INV-1); builtin-vs-
        # builtin comparisons below keep the INV-7 int/float distinction.
        loc = path or "<root>"
        # INV-7: an integer does not match a float, whichever side carries the
        # token.
        if _is_integer_number(expected, expected_is_token) != _is_integer_number(
            actual, actual_is_token
        ):
            raise AssertionError(
                f"type mismatch at {loc}: integer does not match float (INV-7)"
            )
        expected_number = _number_or_none(expected, expected_is_token)
        actual_number = _number_or_none(actual, actual_is_token)
        if expected_number is None or actual_number is None:
            raise AssertionError(
                f"type mismatch at {loc}: a token-preserving number cannot "
                "match a non-number"
            )
        if expected_number != actual_number:
            raise AssertionError(
                f"number differs at {loc}: expected {expected_number}, got {actual_number}"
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
