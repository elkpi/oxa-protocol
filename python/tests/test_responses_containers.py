"""Responses tool container grouping behavior and path pre-parsing invariants."""

from __future__ import annotations

import json
import sys
import unittest
from unittest import mock

import oxa.openai.responses.decode as responses_decode
import oxa.openai.responses.encode as responses_encode
from oxa.ir import ROLE_USER, Message, Request, TextBlock, Tool
from oxa.ir.native import NativeAnnotation
from oxa.openai.responses import decode_request_json, encode_request


def _container_tool(
    path: list[dict[str, str]], leaf: str, description: str | None = None
) -> Tool:
    return Tool(
        name=".".join([entry["name"] for entry in path] + [leaf]),
        description=description,
        input_schema={"type": "object"},
        native=(
            NativeAnnotation(
                source="openai",
                kind="container",
                value=json.dumps({"path": path}, separators=(",", ":")),
            ),
        ),
    )


def _request(tools: list[Tool]) -> Request:
    return Request(
        model="m",
        messages=[Message(role=ROLE_USER, content=[TextBlock(text="go")])],
        tools=tools,
    )


class ResponsesContainerGroupingTest(unittest.TestCase):
    def test_encodes_nested_containers_with_one_path_parse_per_distinct_payload(self) -> None:
        path = [
            {
                "type": "namespace" if index % 2 == 0 else "toolbox",
                "name": f"group_{index}",
            }
            for index in range(8)
        ]
        tools = [_container_tool(path, f"tool_{index}") for index in range(64)]
        original_loads = json.loads
        path_parses = 0

        def counting_loads(text: object, *args: object, **kwargs: object) -> object:
            nonlocal path_parses
            if isinstance(text, str) and text.startswith('{"path":'):
                frame = sys._getframe(1)
                while frame is not None and frame.f_code.co_name != "parse_container_path":
                    frame = frame.f_back
                if frame is not None:
                    path_parses += 1
            return original_loads(text, *args, **kwargs)

        with mock.patch.object(
            responses_encode.json, "loads", side_effect=counting_loads
        ):
            wire, losses = encode_request(_request(tools))

        self.assertEqual(losses, [])
        self.assertEqual(path_parses, 1)
        node = wire["tools"][0]
        for level, entry in enumerate(path):
            self.assertEqual(node["type"], entry["type"])
            self.assertEqual(node["name"], entry["name"])
            children = node["tools"]
            if level == len(path) - 1:
                self.assertEqual(len(children), 64)
                self.assertEqual(
                    children[0],
                    {
                        "type": "function",
                        "name": "tool_0",
                        "parameters": {"type": "object"},
                    },
                )
                self.assertEqual(
                    children[-1],
                    {
                        "type": "function",
                        "name": "tool_63",
                        "parameters": {"type": "object"},
                    },
                )
            else:
                self.assertEqual(len(children), 1)
                node = children[0]

    def test_keeps_container_order_for_mixed_direct_and_nested_tools(self) -> None:
        outer = {"type": "namespace", "name": "outer"}
        wire, losses = encode_request(
            _request(
                [
                    _container_tool(
                        [outer, {"type": "toolbox", "name": "inner"}], "deep"
                    ),
                    _container_tool([outer], "direct"),
                    _container_tool(
                        [outer, {"type": "namespace", "name": "n", "description": "left"}],
                        "a",
                    ),
                    _container_tool([outer], "middle"),
                    _container_tool(
                        [outer, {"type": "namespace", "name": "n", "description": "right"}],
                        "b",
                    ),
                    _container_tool([outer, {"type": "namespace", "name": "n"}], "c"),
                ]
            )
        )
        self.assertEqual(losses, [])
        self.assertEqual(
            wire["tools"],
            [
                {
                    "type": "namespace",
                    "name": "outer",
                    "tools": [
                        {
                            "type": "toolbox",
                            "name": "inner",
                            "tools": [
                                {
                                    "type": "function",
                                    "name": "deep",
                                    "parameters": {"type": "object"},
                                }
                            ],
                        },
                        {
                            "type": "function",
                            "name": "direct",
                            "parameters": {"type": "object"},
                        },
                        {
                            "type": "namespace",
                            "name": "n",
                            "description": "left",
                            "tools": [
                                {
                                    "type": "function",
                                    "name": "a",
                                    "parameters": {"type": "object"},
                                }
                            ],
                        },
                        {
                            "type": "function",
                            "name": "middle",
                            "parameters": {"type": "object"},
                        },
                        {
                            "type": "namespace",
                            "name": "n",
                            "description": "right",
                            "tools": [
                                {
                                    "type": "function",
                                    "name": "b",
                                    "parameters": {"type": "object"},
                                }
                            ],
                        },
                        {
                            "type": "namespace",
                            "name": "n",
                            "tools": [
                                {
                                    "type": "function",
                                    "name": "c",
                                    "parameters": {"type": "object"},
                                }
                            ],
                        },
                    ],
                }
            ],
        )

    def test_decodes_nested_container_tools_with_shared_path_metadata(self) -> None:
        entries = [
            {
                "type": "namespace" if index % 2 == 0 else "toolbox",
                "name": f"group_{index}",
                "description": f"level {index}",
            }
            for index in range(8)
        ]
        leaves = [
            {
                "type": "function",
                "name": f"tool_{index}",
                "parameters": {"type": "object"},
            }
            for index in range(64)
        ]
        nested: object = {**entries[-1], "tools": leaves}
        for entry in reversed(entries[:-1]):
            nested = {**entry, "tools": [nested]}
        raw = json.dumps({"model": "gpt-5.5", "input": "go", "tools": [nested]})
        original_dumps = json.dumps
        container_serializations = 0

        def counting_dumps(obj: object, *args: object, **kwargs: object) -> str:
            nonlocal container_serializations
            if isinstance(obj, dict) and set(obj) == {"path"}:
                container_serializations += 1
            return original_dumps(obj, *args, **kwargs)

        with mock.patch.object(
            responses_decode.json, "dumps", side_effect=counting_dumps
        ):
            req, losses = decode_request_json(raw)

        self.assertEqual(losses, [])
        self.assertEqual(len(req.tools or []), 64)
        self.assertEqual(container_serializations, len(entries))
        expected_value = json.dumps({"path": entries}, separators=(",", ":"))
        prefix = ".".join(entry["name"] for entry in entries)
        for index, tool in enumerate(req.tools or []):
            self.assertEqual(tool.name, f"{prefix}.tool_{index}")
            self.assertEqual(len(tool.native), 1)
            self.assertEqual(tool.native[0].value, expected_value)

    def test_additional_tools_nested_container_round_trips(self) -> None:
        wire = {
            "model": "gpt-5.5",
            "input": [
                {"type": "message", "role": "user", "content": "go"},
                {
                    "type": "additional_tools",
                    "role": "developer",
                    "tools": [
                        {
                            "type": "namespace",
                            "name": "editor",
                            "description": "Code editing tools",
                            "tools": [
                                {
                                    "type": "function",
                                    "name": "submit_patch",
                                    "parameters": {"type": "object"},
                                    "strict": True,
                                }
                            ],
                        }
                    ],
                },
            ],
        }
        req, losses = decode_request_json(json.dumps(wire))
        self.assertEqual(losses, [])
        self.assertEqual(len(req.tool_change_groups), 1)
        tool = req.tool_change_groups[0].parts[0].change.tool
        self.assertIsNotNone(tool)
        self.assertEqual(tool.name, "editor.submit_patch")
        self.assertEqual(
            tool.native[0].value,
            '{"path":[{"type":"namespace","name":"editor",'
            '"description":"Code editing tools"}]}',
        )

        encoded, encode_losses = encode_request(req)
        self.assertEqual(encode_losses, [])
        item = encoded["input"][-1]
        self.assertEqual(item["type"], "additional_tools")
        self.assertEqual(item["role"], "developer")
        self.assertEqual(
            item["tools"],
            [
                {
                    "type": "namespace",
                    "name": "editor",
                    "description": "Code editing tools",
                    "tools": [
                        {
                            "type": "function",
                            "name": "submit_patch",
                            "parameters": {"type": "object"},
                            "strict": True,
                        }
                    ],
                }
            ],
        )


if __name__ == "__main__":
    unittest.main()
