"""Contract tests for the deterministic performance workload generator."""

from __future__ import annotations

import hashlib
import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent
sys.path.insert(0, str(ROOT))

import generate  # noqa: E402


EXPECTED_NAMES = {
    "chat_text",
    "chat_tools",
    "responses_containers",
    "anthropic_nested_tool_result",
    "anthropic_schema_no_ref",
    "chat_stream_text",
    "chat_stream_tools",
    "responses_stream_text",
    "gemini_stream_text",
    "sse_chunked",
}


class WorkloadGeneratorTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.out = Path(self._tmp.name)
        self.manifest = generate.generate_workloads(self.out)

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def test_manifest_names_digests_and_completeness(self) -> None:
        self.assertEqual(self.manifest["schema_version"], 1)
        entries = {entry["name"]: entry for entry in self.manifest["workloads"]}
        self.assertEqual(set(entries), EXPECTED_NAMES)
        self.assertEqual(len(entries), len(self.manifest["workloads"]))
        for name, entry in entries.items():
            path = self.out / entry["file"]
            self.assertTrue(path.is_file(), name)
            data = path.read_bytes()
            self.assertEqual(entry["bytes"], len(data), name)
            self.assertEqual(entry["sha256"], hashlib.sha256(data).hexdigest(), name)
            self.assertIn("languages", entry)
            self.assertIn("operations", entry)

    def test_generation_is_byte_deterministic(self) -> None:
        with tempfile.TemporaryDirectory() as other:
            other_dir = Path(other)
            other_manifest = generate.generate_workloads(other_dir)
            self.assertEqual(self.manifest, other_manifest)
            for entry in self.manifest["workloads"]:
                name = entry["file"]
                self.assertEqual(
                    (self.out / name).read_bytes(), (other_dir / name).read_bytes(), name
                )

    def test_request_workload_shapes(self) -> None:
        chat_text = json.loads((self.out / "chat_text.json").read_text(encoding="utf-8"))
        self.assertEqual(len(chat_text["messages"]), 512)
        self.assertEqual(chat_text["messages"][0]["role"], "user")

        chat_tools = json.loads((self.out / "chat_tools.json").read_text(encoding="utf-8"))
        self.assertEqual(len(chat_tools["tools"]), 128)

        responses = json.loads(
            (self.out / "responses_containers.json").read_text(encoding="utf-8")
        )
        node = {"tools": responses["tools"]}
        kinds = []
        for _ in range(8):
            self.assertEqual(len(node["tools"]), 1)
            node = node["tools"][0]
            kinds.append(node["type"])
        self.assertEqual(kinds, ["namespace", "toolbox"] * 4)
        self.assertEqual(len(node["tools"]), 64)

        anthropic = json.loads(
            (self.out / "anthropic_nested_tool_result.json").read_text(encoding="utf-8")
        )
        self.assertEqual(len(anthropic["messages"]), 12)
        results = [
            block
            for message in anthropic["messages"]
            for block in message["content"]
            if isinstance(block, dict) and block.get("type") == "tool_result"
        ]
        self.assertEqual(len(results), 4)
        for block in results:
            self.assertEqual(len(block["content"]), 128)

        schema_wire = json.loads(
            (self.out / "anthropic_schema_no_ref.json").read_text(encoding="utf-8")
        )
        schema = schema_wire["tools"][0]["input_schema"]
        for _ in range(8):
            self.assertEqual(schema["type"], "array")
            schema = schema["items"]
        self.assertEqual(len(schema["properties"]), 64)
        self.assertEqual(len(schema["required"]), 64)
        self.assertNotIn("$ref", json.dumps(schema_wire))

    def test_stream_workload_line_counts(self) -> None:
        expected = {
            "chat_stream_text.jsonl": 2051,
            "chat_stream_tools.jsonl": 419,
            "responses_stream_text.jsonl": 1031,
            "gemini_stream_text.jsonl": 1025,
        }
        for name, count in expected.items():
            lines = (self.out / name).read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(lines), count, name)
            for line in lines:
                self.assertIsInstance(json.loads(line), dict, name)

    def test_sse_workload_decodes_to_256_events(self) -> None:
        payload = json.loads((self.out / "sse_chunked.json").read_text(encoding="utf-8"))
        self.assertEqual(payload["events"], 256)
        text = "".join(payload["chunks"])
        self.assertEqual(text.count("\n\n"), 256)
        self.assertEqual(text.count('"n":'), 256)
        self.assertGreater(payload["events"], 0)
        self.assertGreater(len(payload["chunks"]), payload["events"])


if __name__ == "__main__":
    unittest.main()
