# oxa — Python Reference Implementation

Pure, in-process protocol-conversion library for OpenAI Chat Completions,
OpenAI Responses, and Anthropic Messages in Python.

Like the Go and Rust implementations, oxa in Python is not a proxy, HTTP
client, router, retry layer, authentication service, or model capability
database. It provides deterministic, pure conversions between protocol wire
structures and oxa's shared Intermediate Representation (IR).

## Architecture

- **Hub-and-spoke**: Spoke packages (`oxa.openai.chatcompletions`,
  `oxa.openai.responses`, `oxa.anthropic.messages`) implement only `face → IR`
  and `IR → face`. No direct face-to-face conversions.
- **Zero runtime dependencies**: Pure Python standard library only
  (`dataclasses`, `typing`, `json`, `enum`, etc.).
- **Opaque tool inputs (INV-1)**: Tool call arguments and streaming delta
  fragments remain unparsed raw JSON text.
- **Shared Golden Vectors**: Conforms to the exact same shared `vectors/` golden
  suite as Go and Rust.

## Installation

```bash
pip install elkpi-oxa
```

Import in Python:

```python
import oxa
from oxa.openai.chatcompletions import decode_request
```

## Development

The project uses [`uv`](https://docs.astral.sh/uv/) for development and
environment management:

```bash
cd python

# Sync virtualenv and development dependencies
uv sync

# Run tests
uv run pytest

# Type check
uv run mypy

# Lint & format check
uv run ruff check .
uv run ruff format --check .
```

## Vectors Location Convention

Test harnesses locate the shared `vectors/` suite by walking up parent
directories from `python/` until finding a directory containing both `vectors/`
and `.git/`. Tests skip cleanly if the repository root is absent (e.g. when
building a standalone package archive).

## 原始 JSON 入口

各 face 导出 `decode_request_json(raw_text, table=None)` /
`decode_response_json(raw_text, table=None)`；stream decoder 支持 `feed_json(raw_text)`。
旧 dict 接口仍可用；若同时提供 `raw_text`，它必须对应该 dict——调用方 dict 里的
schema 值与原文不一致时（例如先解码再改写工具 schema 后又传入原文），解码返回
结构错误，不会静默使用旧原文（spec/01 §3.7.1）。参数原文按完整对象/数组
路径提取，不再通过 tool ID 的字符串位置关联。空 loss 列表不是业务准入证明。

Gemini 的 `encode_request_json`、`encode_response_json` 和流式编码器的
`apply_json` 输出 JSON 文本，并保留 `functionCall.args` 的原始文本。使用普通
`encode_request`、`encode_response` 或 `apply` 获得的 dict 可直接供程序处理；
若随后用标准库 `json.dumps` 序列化，数字和空白可能被重新格式化。dict 里的
schema 值在内存中被改写后，其保留的原文即失效：任何 JSON 文本编码都会报
结构错误，而不是把过期原文发出去（spec/01 §3.7.1）。

## 严格 schema 的 JSON 入口

四个 face 均导出 `encode_request_json_strict_schema(...)`，参数与其 typed
strict 入口一致（OpenAI face 另有 `schema_fallback_name`）。拒绝时返回
`(None, losses)`；成功时返回 JSON 文本，每个已验证的 schema 原文按字节写回
（spec/23 N-SC-13），`-0`、`1.00`、`1E+2` 等非规范数字 token 保持原拼写。
