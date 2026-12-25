# oxa — C++ Reference Implementation

Pure, in-process protocol-conversion library for OpenAI Chat Completions,
OpenAI Responses, and Anthropic Messages in C++20.

Like the Go, Rust, and Python implementations, oxa in C++ is not a proxy, HTTP
client, router, retry layer, authentication service, or model capability
database. It provides deterministic, pure conversions between protocol wire
structures and oxa's shared Intermediate Representation (IR).

## Architecture

- **Hub-and-spoke**: Spoke namespaces (`oxa::openai::chatcompletions`,
  `oxa::openai::responses`, `oxa::anthropic::messages`) implement only
  `face → IR` and `IR → face`. No direct face-to-face conversions.
- **Zero third-party runtime dependencies**: Standard C++20 STL only
  (`<string>`, `<vector>`, `<variant>`, `<optional>`, `<memory>`, etc.).
- **Exception-free error handling**: Uses `oxa::Status` and `oxa::StatusOr<T>`
  (Abseil style) with `-fno-exceptions` support across the entire library.
- **Dedicated lightweight JSON**: Self-contained `oxa::json::Value` with source
  span tracking, guaranteed raw JSON string preservation (spec/01 INV-1),
  integer/float distinction (INV-7), and duplicate object key rejection.
- **Opaque tool inputs (INV-1)**: Tool call arguments and streaming delta
  fragments remain unparsed raw JSON text.
- **Shared Golden Vectors**: Conforms to the exact same shared `vectors/` golden
  suite (45 Chat Completions + 41 Anthropic + 58 Responses + 20 cross-protocol
  + 21 stream = 185 golden vectors) as Go, TypeScript, Rust, and Python.

## Building and Testing

Requirements: CMake 3.20+ and a C++20 compliant compiler (GCC 11+, Clang 14+,
AppleClang 14+, or MSVC 19.30+).

```bash
# Configure CMake
cmake -B cpp/build -S cpp

# Build library and test suite
cmake --build cpp/build --parallel

# Run all tests
ctest --test-dir cpp/build --output-on-failure
```

## Installation and Downstream Consumption

oxa provides standard CMake package configuration targets (`oxa::oxa`):

```bash
# Install to desired prefix
cmake --install cpp/build --prefix /path/to/prefix
```

Downstream CMake projects can consume oxa via `find_package`:

```cmake
find_package(oxa CONFIG REQUIRED)
target_link_libraries(your_app PRIVATE oxa::oxa)
```

## Vectors Location Convention

Test harnesses locate the shared `vectors/` suite by walking up parent
directories from `cpp/` until finding a directory containing both `vectors/`
and `.git/`. Tests skip cleanly if the repository root is absent (e.g. when
building a standalone package archive).

## 原始 JSON 入口

各 face 的 request/response converter 保留既有 `std::string_view` overload；
stream decoder 新增 `feed(std::string_view)`。解析后的 `json::Value` 也执行字段审计；
有源文本时按节点 span 合并 losses，并保留 Anthropic tool input 的 `raw_slice()`。
没有 source span 的程序内构造对象只保证确定性与 canonical encoding。

`ir::dump_request_checked` 返回 `StatusOr<json::Value>`：先校验工具 strict 的类型适用范围及 native 约束，再用 `ir::load_request` 校验输出，并返回原始输出对象，不改写 schema 等不透明值。推荐直接构造 IR 的调用方使用此入口。

为保持兼容，`ir::dump_request` 仍直接返回 `json::Value`，不提供错误返回值；它保留非法的非 function `strict` 字段，`ir::load_request` 会拒绝该输出。三个 face 的 request encoder 均会执行 `ir::validate_tool_strict`。

## 签名工具回合

显式解码入口 `decode_response_with_signature_bindings`（`json::Value` 与 `std::string_view` overload）返回 `ir::SignatureConversion<ir::Response>{value, bindings, losses}`，`bindings` 按响应块顺序记录非文档的来源绑定。流式解码在 face `Options` 中设置 `signatures.bindings`（空 vector 也可以）即可启用收集；消费 `feed` / `flush` 后用 `signature_bindings()` 读取已完成块的快照。Chat 兼容通道还需在 `signatures.expected_origin` 声明来源。IR JSON 不保存绑定，快照归调用方所有。

```cpp
auto decoded = oxa::google::gemini::decode_response_with_signature_bindings(raw_json);
if (!decoded.ok() || !decoded->losses.empty()) {
    // 检查并处理 loss；需要签名回放的调用方遇到签名 loss 应停止发送。
}
const auto assistant = static_cast<std::int64_t>(req.messages.size());
req.messages.push_back(oxa::ir::Message{"assistant", decoded->value.content});
req.messages.push_back(oxa::ir::Message{"user", results});
std::vector<oxa::ir::SignatureBinding> history;
for (const auto& binding : decoded->bindings) {
    history.push_back(binding.at(oxa::ir::request_signature_ref(
        assistant, binding.ref.block_index)));
}
oxa::google::gemini::Options opts;
opts.signatures.bindings = std::move(history);
auto encoded = oxa::google::gemini::encode_request(req, opts);
```

设置 `signatures.bindings`（即使为空）或 `signatures.expected_origin` 会启用受检请求编码：仅在原位置解析匹配绑定，未绑定块才可使用 `expected_origin` 声明；未验证、来源不符或已改动的签名会被省略并为每个块记录一条 loss。受检入口与 strict-schema 入口组合使用。`ir::SignatureCollector`、`ir::make_signature_collector`、`ir::SignatureGate` 与 `ir::make_signature_gate` 可直接在 `oxa/ir.hpp` 中使用。默认入口与 IR JSON 保持不变；指纹只用于发现改动，不能鉴别不可信绑定或验证提供方签名。

## Grounding 网页引用

显式入口 `oxa::google::gemini::decode_response_with_citations`（`json::Value` 与 `std::string_view` 重载）返回 `ir::CitationConversion<ir::Response>{value, citations, losses}`；`oxa::openai::responses::encode_response_with_citations(resp, citations)` 与 `oxa::openai::chatcompletions::encode_response_with_citations(resp, citations)` 分别将引用渲染为 `url_citation` 注释与 `message.annotations[].url_citation` 嵌套注释。流式解码设置 `gemini::Options::citations`，在最终 `MessageDelta::citations` 上交付；Responses 流式编码器设置 `responses::Options::citations` 并报告每条引用的编码缺口 loss。默认入口与 IR JSON 不变。
