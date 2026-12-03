"""Tests for the oxa.vectest package."""

import json
import tempfile
import unittest
from pathlib import Path

from oxa.ir import Loss
from oxa.vectest import (
    compare_json,
    compare_losses,
    find_repo_root,
    load_vectors,
)


class VectestHarnessTest(unittest.TestCase):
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
        self.assertEqual(len(vectors), 892)
        self.assertEqual(sum(v.spec_version == "0.2.0" for v in vectors), 420)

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
