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

除 Interactions 外，各 face 导出 `decode_request_json(raw_text, table=None)` /
`decode_response_json(raw_text, table=None)`。Interactions 使用
`decode_request(wire, raw_text)` / `decode_response(wire, raw_text)` 接收原文。
Chat Completions、Responses、Anthropic Messages 和 Gemini 的 stream decoder 支持
`feed_json(raw_text)`。旧 dict 接口仍可用；若同时提供 `raw_text`，它必须对应该 dict——调用方 dict 里的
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

Chat Completions、Responses、Anthropic Messages、Gemini 和 Interactions 五个 face
均导出 `encode_request_json_strict_schema(...)`，参数与各自的
`encode_request_strict_schema(...)` 一致。两个 OpenAI face 支持用
`schema_fallback_name` 为匿名响应格式命名。

默认的 `encode_request_json` 沿用 v4.0.0 的序列化行为：工具 schema 的默认
输出取决于解码时保留的原文载体及其来源（Chat Completions、Responses 与
Gemini 写解析值；Anthropic、Interactions 与 IR 文档写紧凑的原始 token），
而不是仅由目标协议决定。普通 `dump_request_json` / `load_request` 中转不是
精确保真载体：空白会被丢弃，拼写按来源可能被改写（Anthropic、Interactions
与 IR 来源保留数字 token，OpenAI 与 Gemini 来源会写解析值），严格判断也会
针对新 token 重新进行；需要重复使用时请直接保留 IR 对象或原始报文。严格入口
的 JSON 文本返回
`(text, losses)`，其中 `text` 是请求的 JSON 字符串；拒绝时返回
`(None, losses)`，结构错误则抛出异常。若解码时提供了原文，未改写的 schema
会保留花括号内的空白、成员顺序和数字拼写。只有实际改写的 schema 才会紧凑
输出，未被规则修改的数字仍保留 `-0`、`1.00`、`1E+2` 等原始拼写
（spec/24 N-SC-13）。

对 Responses，`encode_request` 的第三个位置参数是 `official_audio_output`，
与已发布的 v4.0.0 一致；该 face 的 `strict_schema` 和 `schema_fallback_name`
只能用关键字传入。其他 face 的第三个位置参数各不相同（Chat Completions 是
`gemini_compat_output`，其余 face 是 `strict_schema`）。跨 face 使用严格编码
时，调用各 face 的 `encode_request_strict_schema` /
`encode_request_json_strict_schema`，不要靠位置参数选择它。

## 签名工具回合

四个面都提供 `decode_response_with_signature_bindings(...)` 同时取得响应和来源
绑定，Gemini、Anthropic 与 Chat Completions 另有接收 JSON 文本的
`decode_response_json_with_signature_bindings(...)`。流式解码在
`StreamDecoder(..., signature_bindings=True)` 上开启，消费 `feed`（有
`feed_json` 的面也可用）和 `flush` 后读取 `signature_bindings()`。快照只包含已
关闭的块。绑定属于调用方，IR JSON 不保存它。

例如，将 GenerateContent 响应的所有块按原序追加到 `req.messages`，再追加调用
方准备的 `results`（与工具调用逐一配对）。

```python
response, bindings, losses = gemini.decode_response_json_with_signature_bindings(raw)
if losses:
    raise RuntimeError(losses)
assistant = len(req.messages)
req.messages.append(Message(role="assistant", content=response.content))
req.messages.append(Message(role="user", content=results))
history = [
    b.at(request_signature_ref(assistant, b.ref.block_index)) for b in bindings
]
wire, losses = gemini.encode_request_json(req, signature_bindings=history)
```

`history` 是 `list[SignatureBinding]`，包含已有历史的绑定。若块被重排，请按
实际的新位置调用 `at`。传入空列表也会启用检查。发送前检查 `losses`，要求签
名回放的调用方遇到签名损失时应停止发送。

Chat 兼容流输出仍需 `encode_request(..., gemini_compat_output=True)`。返回时
可携带原生绑定，或在受控通道解码时同时使用 `signature_bindings=True` 与
`expected_signature_origin=SIGNATURE_ORIGIN_GENERATE_CONTENT`。单独的
`extra_content.google.thought_signature` 无法证明来源。请求编码时的声明覆盖
所有未绑定的签名宿主，混合历史建议只传逐块绑定。指纹用于发现编辑，不能鉴别
伪造的绑定或验证提供方签名。完整示例见
[跨回合测试](tests/test_signature_fixtures.py)。

## Grounding 网页引用

显式入口 `gemini.decode_response_with_citations(wire, ...)`（及 `decode_response_json_with_citations(raw, ...)`）返回 `(response, citations, losses)`，其中 `citations` 是 `WebCitation` 列表；`responses.encode_response_with_citations(response, citations)` 与 `chatcompletions.encode_response_with_citations(response, citations)` 分别渲染为扁平 `url_citation` 注释与 `message.annotations[].url_citation` 嵌套注释。流式解码使用 `StreamDecoder(..., citations=True)`，在终态 `MessageDelta.citations` 上携带引用；`responses.StreamEncoder(..., citations=True)` 报告无法附着的编码缺口 loss。默认入口与 IR JSON 不变；失败范围/索引报 L31–L35。
