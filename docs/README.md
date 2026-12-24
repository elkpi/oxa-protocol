# oxa documentation map

本仓库的文档分为规范和支撑材料两层。只有 `spec/` 和 `vectors/` 是规范性的；`docs/` 下全部内容都是非规范材料。

## 文档层级

| 层级 | 位置 | 性质 | 用途 |
|---|---|---|---|
| 行为真值 | `vectors/` | 规范性 | golden vectors 定义可观察的转换行为 |
| 结构契约 | `spec/schema/` | 规范性 | IR、loss、vector 与 Codex 报告的 JSON Schema |
| 语义契约 | `spec/*.md` | 规范性 | 映射规则、不变量、loss 语义与流式规则 |
| 设计决策 | `docs/decisions/` | 非规范性 | 记录“为什么这样设计”、放弃过的方案和兼容边界 |
| 研究证据 | `docs/research/` | 非规范性 | 记录外部协议事实、来源与调研快照 |
| 操作与指南 | `docs/release-checklist.md`、`docs/gateway-*.md`、`docs/codex-metadata.md` | 非规范性 | 发布步骤、网关示例与使用说明 |

发生冲突时，优先级固定为：

1. `vectors/`
2. `spec/schema/`
3. `spec/*.md`
4. 其他所有文档

`docs/` 下的任何文件都不得作为需求来源，也不得覆盖 `spec/` 或 `vectors/`。设计变更必须先落到 `spec/`，再落到 `vectors/` 和实现；`docs/decisions/` 只记录理由。

## 模块矩阵

| 模块 | 规范 | 设计决策 | 研究 |
|---|---|---|---|
| IR 与 Loss | `spec/01`、`spec/02` | `docs/decisions/ir.md` | — |
| 流式语义 | `spec/20` | `docs/decisions/streaming.md` | — |
| OpenAI Chat Completions | `spec/10` | `docs/decisions/openai-chat-completions.md` | — |
| OpenAI Responses | `spec/11` | `docs/decisions/openai-responses.md` | `docs/research/openai-responses-websocket.md` |
| Anthropic Messages | `spec/12` | `docs/decisions/anthropic-messages.md` | — |
| SystemOne Jev | `spec/17` | — | `docs/research/systemone-jev.md` |
| Google Gemini | `spec/18` | `docs/decisions/google-gemini.md` | `docs/research/google-gemini.md` |
| Gemini Interactions | `spec/22` | `docs/decisions/google-interactions.md` | `docs/research/google-interactions.md` |
| Custom Tools | `spec/13` | `docs/decisions/custom-tools.md` | — |
| Apply Patch | `spec/14` | `docs/decisions/apply-patch.md` | — |
| Native Request Options | `spec/15` | `docs/decisions/native-request-options.md` | — |
| Native Tool Declarations | `spec/16` | `docs/decisions/native-tool-declarations.md` | — |
| Audio Input | `spec/19` | `docs/decisions/audio-input.md` | `docs/research/audio-input.md` |
| Schema Dialect | `spec/24` | `docs/decisions/schema-dialect.md` | `docs/research/schema-dialect.md` |
| Codex Metadata | `spec/23` | `docs/decisions/codex-metadata.md` | `docs/research/codex-metadata.md` |
| Capability Matrix | `spec/21` | — | `docs/research/capability-matrix.md` |
| 协议缺口盘点 | — | — | `docs/research/protocol-gaps.md` |
| 优化候选 | — | — | `docs/research/optimization-candidates.md` |
| 工程与发布 | — | `docs/decisions/engineering.md` | `docs/research/engineering-roadmap.md` |

## 命名与维护规则

- `docs/decisions/` 与 `docs/research/` 下的文件名使用稳定的模块/功能点名，不带日期前缀。
- 日期、版本、调查基线写在文档正文的条目里。
- 新的设计决策追加到对应模块文件；不要新增一次性日期文件。
- 新的研究记录先归入对应模块文件；如果模块尚不存在，先在两个目录各自的 `README.md` 和本文件登记。
- 实施计划不是仓库文档：放在 `.superpowers/` 或会话临时目录，不提交到 `docs/`。

## 变更大小与产出

- **小改动**：文案澄清、loss 细节、已有规则内的边界修正。更新对应 `spec/` 章节和 `vectors/` 即可。
- **中改动**：单个 face 内新增可选字段或映射能力。更新 `spec/`、`vectors/`，并追加一条 `docs/decisions/<module>.md` 决策记录。
- **大改动**：新 face、新 IR 变体/事件/loss reason、跨 face 新能力、流式语义变化或多语言波次。必须先在 `spec/` 写出正式规范文档并归档，更新 `spec/CHANGELOG.md`，再进入 `vectors/` 与实现。计划文档不能替代规范。

## 目录

- [spec/README.md](../spec/README.md) — 规范的阅读顺序与模块索引
- [vectors/README.md](../vectors/README.md) — golden vectors 与比较规则
- [docs/decisions/README.md](decisions/README.md) — 设计决策索引
- [docs/research/README.md](research/README.md) — 研究记录索引
- [docs/release-checklist.md](release-checklist.md) — 发布前置条件
