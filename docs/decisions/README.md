# 设计决策索引

本目录记录 oxa 的设计取舍，**不是规范**。规范唯一来源是 `spec/`，行为真值是 `vectors/`。任何与规范冲突的内容以规范为准，并应修正本目录中的记录。

文件按模块/功能点组织，文件名不带日期前缀。每个文件开头带有 `NON-NORMATIVE DESIGN DECISION RECORD` 声明；新增决策以带日期和版本的条目追加到对应模块文件，不创建一次性文件。

| 模块 | 文件 | 对应规范 |
|---|---|---|
| IR 与 Loss | [ir.md](ir.md) | `spec/01`–`spec/03` |
| 流式语义 | [streaming.md](streaming.md) | `spec/20` |
| OpenAI Chat Completions | [openai-chat-completions.md](openai-chat-completions.md) | `spec/10` |
| OpenAI Responses | [openai-responses.md](openai-responses.md) | `spec/11` |
| Anthropic Messages | [anthropic-messages.md](anthropic-messages.md) | `spec/12` |
| Google Gemini | [google-gemini.md](google-gemini.md) | `spec/18` |
| Gemini Interactions | [google-interactions.md](google-interactions.md) | `spec/22` |
| Custom Tools | [custom-tools.md](custom-tools.md) | `spec/13` |
| Apply Patch | [apply-patch.md](apply-patch.md) | `spec/14` |
| Native Request Options | [native-request-options.md](native-request-options.md) | `spec/15` |
| Native Tool Declarations | [native-tool-declarations.md](native-tool-declarations.md) | `spec/16` |
| Audio Input | [audio-input.md](audio-input.md) | `spec/19` |
| Schema Dialect | [schema-dialect.md](schema-dialect.md) | `spec/24` |
| Codex Metadata | [codex-metadata.md](codex-metadata.md) | `spec/23` |
| 工程与发布 | [engineering.md](engineering.md) | — |

## 写作规范

每个决策条目的最小结构：

```markdown
### <决策标题>（vX.Y.Z）
- 日期：YYYY-MM-DD
- 问题：
- 选定方案：
- 放弃方案及理由：
- 规范落点：`spec/xx §...`
- 验证与发布：
```

决策记录描述的是“为什么”和“边界”，不复制规范正文，也不使用规范性关键词定义新行为。
