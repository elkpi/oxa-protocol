"""Tests for the oxa.vectest package."""

import importlib
import json
import tempfile
import threading
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

from oxa._wire import RawJSONObject
from oxa.ir import Loss
from oxa.jev.number_token import NumberToken
from oxa.vectest import (
    FloatToken,
    compare_json,
    compare_losses,
    find_repo_root,
    load_vectors,
)


class VectestHarnessTest(unittest.TestCase):
    def test_tagged_encode_options_are_scoped_to_target_and_direction(self) -> None:
        from dataclasses import replace

        from oxa.openai import responses
        from oxa.vectest.runner import _tagged_encode_options, run_nonstream_vector

        self.assertEqual(
            _tagged_encode_options(["gemini-compat-encode"], "anthropic", True), {}
        )
        self.assertEqual(
            _tagged_encode_options(
                ["gemini-compat-encode"], "chatcompletions", True
            ),
            {"gemini_compat_output": True},
        )
        self.assertEqual(
            _tagged_encode_options(
                ["official-audio-encode"], "chatcompletions", True
            ),
            {},
        )
        self.assertEqual(
            _tagged_encode_options(["official-audio-encode"], "responses", True),
            {"official_audio_output": True},
        )
        # The audio option is request-only; a response encoder has no such
        # keyword, so a tagged response vector runs through the real runner.
        self.assertEqual(
            _tagged_encode_options(["official-audio-encode"], "responses", False),
            {},
        )
        root = find_repo_root()
        assert root is not None
        base = next(
            vector
            for vector in load_vectors(root, "responses", "nonstream")
            if vector.name == "responses.nonstream.annotations-response-from-ir"
        )
        tagged = replace(base, tags=[*base.tags, "official-audio-encode"])
        run_nonstream_vector(
            tagged,
            responses.decode_request,
            responses.decode_response,
            responses.encode_request,
            responses.encode_response,
        )

    def test_find_repo_root(self) -> None:
        root = find_repo_root()
        self.assertIsNotNone(root)
        assert root is not None
        self.assertTrue((root / "vectors").is_dir())
        self.assertTrue((root / ".git").exists())

    def test_load_vectors_loads_and_sorts(self) -> None:
        root = find_repo_root()
        self.assertIsNotNone(root)
        assert root is not None
        vectors = load_vectors(root, "chatcompletions", "nonstream")
        self.assertGreater(len(vectors), 0)
        names = [v.name for v in vectors]
        self.assertEqual(names, sorted(names))

    def test_loader_extracts_top_level_input_when_expected_output_contains_input(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary) / "vectors" / "cross" / "nonstream"
            directory.mkdir(parents=True)
            (directory / "example.json").write_text(
                '{"expected_output":{"input":"wrong"},'
                '"input":{"model":"m","input":"right"}}',
                encoding="utf-8",
            )
            vector = load_vectors(temporary, "cross", "nonstream")[0]
            self.assertEqual(json.loads(vector.input_raw), vector.input)
            self.assertEqual(vector.input_raw, '{"model":"m","input":"right"}')

    def test_loads_all_spec2_vectors(self) -> None:
        root = find_repo_root()
        self.assertIsNotNone(root)
        assert root is not None
        vectors = []
        for face, mode in (
            ("anthropic", "nonstream"),
            ("anthropic", "stream"),
            ("chatcompletions", "nonstream"),
            ("chatcompletions", "stream"),
            ("cross", "nonstream"),
            ("cross", "stream"),
            ("jev", "nonstream"),
            ("responses", "nonstream"),
            ("responses", "stream"),
            ("gemini", "nonstream"),
            ("gemini", "stream"),
            ("interactions", "nonstream"),
            ("interactions", "stream"),
        ):
            vectors.extend(load_vectors(root, face, mode))
        manifest = json.loads((root / "vectors" / "manifest.json").read_text())
        self.assertEqual(len(vectors), len(manifest["vectors"]))
        self.assertEqual(
            sum(v.spec_version == "0.2.0" for v in vectors),
            sum(
                1
                for item in manifest["vectors"]
                if json.loads(
                    (root / "vectors" / item["file"]).read_text(encoding="utf-8")
                )["spec_version"]
                == "0.2.0"
            ),
        )

    def test_compare_json_treats_supported_spec_versions_as_transitional_equivalents(self) -> None:
        compare_json(
            {"specVersion": "0.1.0", "nested": {"specVersion": "0.2.0"}},
            {"specVersion": "0.2.0", "nested": {"specVersion": "0.1.0"}},
        )
        with self.assertRaises(AssertionError):
            compare_json({"specVersion": "0.1.0", "value": 1}, {"specVersion": "0.2.0", "value": 2})

    def test_compare_json_structural_equality(self) -> None:
        # Key order insensitive
        compare_json({"a": 1, "b": "two"}, {"b": "two", "a": 1})

        # Arrays are ordered
        compare_json([1, 2, 3], [1, 2, 3])
        with self.assertRaises(AssertionError):
            compare_json([1, 2, 3], [1, 3, 2])

        # Integers stay integers (INV-7)
        with self.assertRaises(AssertionError):
            compare_json({"x": 1}, {"x": 1.0})

        # Bool vs int
        with self.assertRaises(AssertionError):
            compare_json({"x": True}, {"x": 1})

    def test_compare_json_compares_decimals_exactly(self) -> None:
        # vectors/README.md rule 2: numbers compare numerically and exactly.
        long_decimal = "0.12345678901234567890123456789"
        rounded = "0.12345678901234568"
        # Within-range rounding is a difference, whichever side is expected.
        for expected, actual in [
            (FloatToken(long_decimal), FloatToken(rounded)),
            (FloatToken(rounded), FloatToken(long_decimal)),
            (FloatToken(long_decimal), float(rounded)),
        ]:
            with self.subTest(expected=expected, actual=actual):
                with self.assertRaisesRegex(AssertionError, "number differs"):
                    compare_json(expected, actual)
        # Equivalent spellings of one exact value are equal.
        compare_json(FloatToken("10.0"), FloatToken("1e+01"))
        compare_json(FloatToken("1.50"), FloatToken("1.5"))
        compare_json(FloatToken("1e2"), FloatToken("100.0"))
        # A token matches the builtin number holding the same exact value.
        compare_json(FloatToken("0.5"), 0.5)
        compare_json(FloatToken("7"), 7)
        # The derived identity must not be writable independently of the token.
        first = FloatToken("1.0")
        second = FloatToken("2.0")
        with self.assertRaises(AttributeError):
            second.identity = first.identity
        with self.assertRaises(AssertionError):
            compare_json(first, second)
        # A changed token must not reuse the identity cached at construction.
        changed = FloatToken("1.0")
        changed.token = "2.0"
        compare_json(changed, FloatToken("2.0"))
        with self.assertRaises(AssertionError):
            compare_json(changed, FloatToken("1.0"))

    def test_float_token_cache_stays_consistent_when_token_changes_during_read(self) -> None:
        module = importlib.import_module("oxa.vectest.compare")
        original = module._decimal_identity
        started = threading.Event()
        resume = threading.Event()
        token = FloatToken("1.0")
        token.token = "2.0"

        def paused_identity(value):
            if value == "2.0":
                started.set()
                if not resume.wait(5):
                    raise TimeoutError("identity calculation did not resume")
            return original(value)

        with patch.object(module, "_decimal_identity", side_effect=paused_identity):
            with ThreadPoolExecutor(max_workers=1) as pool:
                future = pool.submit(lambda: token.identity)
                try:
                    self.assertTrue(started.wait(5))
                    token.token = "3.0"
                finally:
                    resume.set()
                self.assertEqual(future.result(timeout=5), "+2e0")
        compare_json(token, FloatToken("3.0"))
        with self.assertRaises(AssertionError):
            compare_json(token, FloatToken("2.0"))

    def test_compare_json_keeps_integer_type_fidelity_for_tokens(self) -> None:
        # INV-7 holds for every pairing of token and builtin numbers: an integer
        # literal never matches a float literal, and bool is not a number.
        equal_pairs = [
            # token vs token, integer literals
            (FloatToken("1"), FloatToken("1")),
            (NumberToken("1"), NumberToken("1")),
            (NumberToken("1"), FloatToken("1")),
            (FloatToken("1"), NumberToken("1")),
            # token vs token, float literals with equivalent spellings
            (FloatToken("1.0"), FloatToken("1.00")),
            (FloatToken("10.0"), NumberToken("1e+01")),
            # token vs builtin, integer literals
            (FloatToken("2"), 2),
            (2, FloatToken("2")),
            (NumberToken("2"), 2),
            # token vs builtin, float literals
            (FloatToken("2.5"), 2.5),
            (2.5, NumberToken("2.5")),
            (FloatToken("10.0"), 10.0),
        ]
        for expected, actual in equal_pairs:
            with self.subTest(expected=repr(expected), actual=repr(actual)):
                compare_json(expected, actual)

        mismatching_pairs = [
            # integer literal vs float literal, in every representation pairing
            (FloatToken("1.0"), NumberToken("1")),
            (NumberToken("1"), FloatToken("1.0")),
            (FloatToken("1.0"), 1),
            (1, FloatToken("1.0")),
            (NumberToken("1.0"), 1),
            (1, NumberToken("1.0")),
            (FloatToken("1"), 1.0),
            (1.0, FloatToken("1")),
            # a bool is never a number
            (FloatToken("1"), True),
            (False, NumberToken("0")),
        ]
        for expected, actual in mismatching_pairs:
            with self.subTest(expected=repr(expected), actual=repr(actual)):
                with self.assertRaises(AssertionError):
                    compare_json(expected, actual)

    def test_compare_json_accepts_long_exponent_with_leading_zeros(self) -> None:
        spelling = "1e+" + "0" * 4500 + "1"
        compare_json(FloatToken(spelling), FloatToken("10.0"))
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary) / "vectors" / "cross" / "nonstream"
            directory.mkdir(parents=True)
            (directory / "example.json").write_text(
                '{"input":{},"expected_output":{"n":' + spelling + '}}', encoding="utf-8"
            )
            vectors = load_vectors(Path(temporary), "cross", "nonstream")
            compare_json(vectors[0].expected_output, {"n": 10.0})

    def test_compare_json_applies_zero_and_exponent_rule(self) -> None:
        # Zero matches any spelling of zero, however large the exponent (rule 2).
        for a, b in [
            ("0.0e-99999999999999999999", "0e-99999999999999999999"),
            ("0.0e9999999999999999999999", "0.0"),
            ("10e999999999999999999", "10e999999999999999999"),
        ]:
            with self.subTest(a=a, b=b):
                compare_json(FloatToken(a), FloatToken(b))

        # An integer zero does not match a float zero (INV-7).
        with self.assertRaises(AssertionError):
            compare_json(FloatToken("0"), FloatToken("0.0e-99999999999999999999"))

        # A non-zero token beyond the exponent bound is rejected at construction,
        # like the other harnesses, rather than compared through a rounded float.
        with self.assertRaises(ValueError):
            FloatToken("1e1000000000000000000")

        # Inside a raw carrier such a token fails the comparison as a path-bearing
        # AssertionError, not a bare ValueError from the decoder.
        carrier = RawJSONObject('{"n":1e-1000000000000000000}')
        with self.assertRaisesRegex(AssertionError, r"^n: invalid JSON number token"):
            compare_json({"n": 0.0}, {"n": carrier})

    def test_compare_json_compares_carriers_by_their_source_text(self) -> None:
        long_decimal = "0.12345678901234567890123456789"
        raw = '{"maximum":%s}' % long_decimal
        expected = {"maximum": FloatToken(long_decimal)}

        # The materialized dict holds a rounded float; the source text does not.
        carrier = RawJSONObject(raw)
        self.assertEqual(carrier["maximum"], float(long_decimal))
        compare_json(expected, carrier)
        compare_json(carrier, carrier)

        # A plain dict with the rounded float is not the same value.
        with self.assertRaisesRegex(AssertionError, "number differs"):
            compare_json(expected, {"maximum": float(long_decimal)})

        # An edited carrier would fail real encoding, so it must fail here too
        # instead of passing on its stale source text — on either side.
        replaced = RawJSONObject(raw)
        replaced["maximum"] = 1.0
        added_key = RawJSONObject(raw)
        added_key["extra"] = True
        for stale in (replaced, added_key):
            with self.subTest(carrier=dict(stale)):
                with self.assertRaisesRegex(AssertionError, "no longer matches"):
                    compare_json(expected, stale)
                with self.assertRaisesRegex(AssertionError, "no longer matches"):
                    compare_json(stale, expected)

    def test_compare_json_does_not_hide_or_mutate_missing_tool_groups(self) -> None:
        actual = {"messages": []}
        with self.assertRaises(AssertionError):
            compare_json({"messages": [], "tool_change_groups": []}, actual)
        self.assertEqual(actual, {"messages": []})

    def test_compare_losses_multiset(self) -> None:
        l1 = Loss(path="p", field="f", reason="r", detail="d1")
        l2 = Loss(path="p", field="f", reason="r", detail="d2")
        # Same key, two instances
        compare_losses([l1, l2], [l2, l1])

        # Missing instance
        with self.assertRaises(AssertionError):
            compare_losses([l1, l2], [l1])

        # Unexpected instance
        with self.assertRaises(AssertionError):
            compare_losses([l1], [l1, l2])


if __name__ == "__main__":
    unittest.main()
