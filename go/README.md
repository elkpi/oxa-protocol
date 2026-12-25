# oxa Go module

Module path: `github.com/elkpi/oxa-protocol/go/v4`.

Go reference implementation of oxa pure protocol-conversion library.

## Layout

- `ir/` — the neutral intermediate representation types, JSON codec, and streaming invariant checker.
- `openai/chatcompletions/` — Chat Completions request/response conversion and streaming decoder/encoder with tool call aggregation.
- `openai/responses/` — OpenAI Responses request/response conversion and streaming decoder/encoder with function call aggregation.
- `anthropic/messages/` — Anthropic Messages request/response conversion and streaming decoder/encoder with block/input_json_delta aggregation.
- `sse/` — standalone byte-level Server-Sent Events frame decoder and encoder (spec/20 §6).
- `modelmap/` — model renaming table with identity fallback (spec/03).
- `cmd/veccheck/` — golden-vector validation and manifest generation tool.
- `internal/vectest/` — vector test harness loading vectors from the repository root.

## Running veccheck

From `go/`:

    go run ./cmd/veccheck -root ..                 # validate all vectors
    go run ./cmd/veccheck -root .. -write-manifest # regenerate vectors/manifest.json
    go run ./cmd/veccheck -root .. -check-manifest # CI: verify manifest is fresh
    go run ./cmd/veccheck -root .. -schema-only    # just compile the schemas

From the repo root, `make vectors` runs the same check.

## Tests

From `go/`:

    go test ./... -race

From the repo root, `make test` runs the Go test suite.

## Dependencies

Zero third-party runtime dependencies. Standard library only (`encoding/json`, `io`, etc.).

`github.com/santhosh-tekuri/jsonschema/v6` is used only by `cmd/veccheck` for JSON Schema 2020-12 validation as a dev/CI tool.

## 原始 JSON 入口

对 provider JSON 调用各 face 的 `DecodeRequestJSON(raw, opts...)` /
`DecodeResponseJSON(raw, opts...)`；流 decoder 使用 `FeedJSON(raw)`。
它们保留未映射字段的存在信息和 Anthropic tool input 原文；不要先
`json.Unmarshal` 到 wire struct 后再期待 converter 恢复已丢失的字段。
原有 typed 接口保留给程序内构造的输入。

## 签名工具回合

使用 `DecodeResponseJSONWithSignatureBindings` 同时取得响应和来源绑定。流式解码在 `NewStreamDecoder` 上加 `WithSignatureBindings()`，消费 `Feed` / `FeedJSON` 和 `Flush` 后读取 `SignatureBindings()`。快照只包含已关闭的块。绑定属于调用方，IR JSON 不保存它。

例如，将 GenerateContent 响应的所有块按原序追加到 `req.Messages`，再追加调用方准备的 `results`（`[]ir.Block`，与工具调用逐一配对）。

```go
resp, bindings, losses, err := gemini.DecodeResponseJSONWithSignatureBindings(raw)
if err != nil || len(losses) != 0 {
    return nil, losses, err
}
assistant := len(req.Messages)
req.Messages = append(req.Messages,
    ir.Message{Role: ir.RoleAssistant, Content: resp.Content},
    ir.Message{Role: ir.RoleUser, Content: results},
)
for _, b := range bindings {
    history = append(history, b.At(ir.RequestSignatureRef(assistant, b.Ref.BlockIndex)))
}
return gemini.EncodeRequestJSON(req, gemini.WithSignatureBindings(history...))
```

`history` 是 `[]ir.SignatureBinding`，包含已有历史的绑定。若块被重排，请按实际的新位置调用 `At`。传入空列表也会启用检查。发送前检查 `losses`，要求签名回放的调用方遇到签名损失时应停止发送。

Chat 兼容流输出仍需 `chatcompletions.WithGeminiCompatOutput()`。返回时可携带原生绑定，或在受控通道解码时同时使用 `WithSignatureBindings()` 和 `WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent)`。单独的 `extra_content.google.thought_signature` 无法证明来源。请求编码时的声明覆盖所有未绑定的签名宿主，混合历史建议只传逐块绑定。指纹用于发现编辑，不能鉴别伪造的绑定或验证提供方签名。完整示例见[跨回合测试](internal/vectest/signature_loop_test.go)。

## Grounding 网页引用

显式入口 `gemini.DecodeResponseJSONWithCitations(raw)` / `DecodeResponseWithCitations` 在保留原 `Response` 的同时返回非文档 `[]ir.WebCitation`；`responses.EncodeResponseWithCitations(resp, citations)` 将其渲染为 `output_text` 的 `url_citation` 注释，`chatcompletions.EncodeResponseWithCitations(resp, citations)` 渲染为 `message.annotations[].url_citation` 嵌套注释（均使用 UTF-16 code unit 偏移）。流式解码在 `NewStreamDecoder(gemini.WithCitations())` 上开启，于最终 `MessageDelta` 携带引用；Responses 流式编码器以 `responses.WithCitations()` 读取该伴随数据并报告编码缺口 loss。默认入口不变，失败范围/索引报 L31–L35。样例与边界见 `testdata/grounding-citations/cases.json`。
