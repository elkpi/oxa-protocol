<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# 2026-12-24 优化候选（v4.3.0 基线）

**调查日期：** 2026-12-24

**基线：** `main` 提交 `a166cdb8`（`chore(release): prepare v4.3.0`）。本地 tag `v4.3.0` 与 `go/v4.3.0` 存在。共享向量套件在 changelog 中记为 1119。本次没有核 npm / PyPI / crates.io 是否已经出现 4.3.0，也不把旧的记忆清单当作现状。

**问题：** 在当前规范已经写明的行为之外，还有哪些改动值得排期，哪些不该动。

**范围：** 只读 `spec/`、`CHANGELOG.md`、`docs/decisions/`、`docs/research/` 和 Go fuzz 测试的函数签名。没有改实现，没有重抓三家在线 API reference。2026-10-31 的 `protocol-gaps.md` 只在它和现行规范冲突时被标成过时。

## 结论

值得做的只有三条，而且必须串行，一条一个 PR：

1. 先做 Anthropic **N-AN-15** 里被推迟的 server-tool 例外。今天合法的 wire 会被结构错误拒绝。
2. 再做 Anthropic **N-AN-16** 的 `text` / `content` document source。规范自己标了 future additive，而且只影响同脸。
3. 这两条落地之后再决定要不要做下一件协议事。Chat Completions 没有引用落点，不能把刚做好的 Gemini grounding 原样复制过去。开做之前必须重读现行官方 reference。

工程上只保留一件：Go 已经有工具参数 fuzz，其他语言没有同一套语料回放。不要为了这个先做跨语言性能对比。

下面这些看起来像缺口，但现行规范已经规定保持损失或禁止互转。排进实现会改掉已经发布的 loss，按 spec/21 §8 第 5 条属于破坏性变更。

## 已经落地，不要再开

这些在 v4.3.0 changelog 和对应规范里是已发布行为，不是待办：

- 严格 schema 宿主关键字子集（spec/24 §5a，N-SC-18–N-SC-22），默认关闭。Interactions 没有公开清单，决策记录写明不做（`docs/decisions/schema-dialect.md`，2026-12-22）。
- Gemini grounding 网页引用的显式入口，只投影到 Responses（spec/21 §5.1 注 ⁶，spec/20 §11.5 N-S-13）。默认解码仍按 N-GM-17 对 metadata 报 `unmapped-field`。
- 显式响应终态伴随数据，五语言都有（spec/21 §4 终态表；spec/CHANGELOG.md 4.2.0）。
- Responses 同脸的 `reasoning_text`、`phase`、cache-write usage（spec/11 N-R-13 / N-R-13a / N-R-13b，自 4.2.0）。
- 同来源文本引用进 IR：Responses `annotations`（N-R-18）、Anthropic `citations`（N-AN-18）。跨来源仍然是 `unsupported-semantic`，这是现行规则，不是漏实现。

## 建议排期

### T1 — N-AN-15 server-tool 前置例外

**证据：** spec/12 N-AN-15。mid-conversation `system` 必须跟在 `user` 后面。规范写明：assistant 以 server tool result 结尾后再跟 system 的官方例外，**本版不识别**，任何 assistant 前置都是结构错误，「recognizing it is deferred to a follow-up release」。

**为什么值得做：** 这不是新能力。Anthropic 允许的一种消息排列，今天被 oxa 整份拒绝。失败模式是结构错误，不是有序 loss，调用方无法降级继续。

**边界：** 不新增 IR 字段。识别成功后仍按现有规则折进 `Request.System`，并保留那条 `degraded` loss（位置仍然保不住）。不要把 tool_addition / tool_removal 的 N-AN-22 路径卷进来。

**版本：** 行为从「结构错误」变成「成功解码 + degraded」。这是调用方可观察的变化，单独一个 minor，不要塞进别的 PR。

**完成条件：** spec/12 改完这句话；至少一条向量覆盖「assistant 以 server tool result 结尾 + 后续 system」；五语言同一向量通过；不识别时的非法排列（system 后直接 user、`messages[0]` 是 system）仍然是结构错误。

### T2 — N-AN-16 plain-text / content document source

**证据：** spec/12 N-AN-16。`source.type` 为 plain-text / content 时，整块一条 `unsupported-semantic`，「candidates for a future additive extension」。`base64` / `url` / `file` 已经映射。

**为什么排在 T1 后面：** 今天已经是显式 loss，不是误拒。价值限于 Anthropic 同脸回转。OpenAI 的 `file` / `input_file` 不是这两种 source；2026-10-31 盘点因此没有把它升成跨面项，这个判断和现行规范一致。

**边界：** 只增加 Anthropic 同脸的 source 形式。编到 Chat Completions 或 Responses 时，这两种 source 继续整块 loss。不要为此新增 IR 变体，除非现有 `DocumentBlock` 的字段组合表达不了；表达不了就停，先改规范再写代码。

**版本：** 单独 minor。不和 T1 同一 commit。

### T3 — 门禁，不是实现

**不要**把 v4.3.0 的 grounding 显式入口复制到 Chat Completions。

**证据：** spec/10 的损失表把 `source: "openai"` 和 `source: "anthropic"` 的 citations 编到 Chat Completions 都记为 `unsupported-semantic`（N-R-18 / N-AN-18）。Responses 才有同来源 `annotations` 回写（spec/11 N-R-18）以及显式 `WebCitation` → `url_citation`（N-R-25）。spec/21 §5.1 注 ⁶ 写明其他目标面没有显式投影入口。

2026-10-31 的 `protocol-gaps.md` 写过 Chat 返回 `url_citation`。那是历史快照，不是现行规范。本次没有重读 OpenAI reference，不能把那句话当成今天的 wire 事实。

**允许的下一步只是读文档：** 对照现行 Chat Completions 响应 schema，确认 `annotations` / `url_citation` 是否仍在、字段形状是否够接一条显式入口。不够就停。够了才单独立项，而且必须是显式入口，默认编码保持现在的 loss。默认路径一旦开始写出 annotations，就改了已发布的 loss 锚点。

Interactions 流式终态不在此列。spec/22 N-IX-13 的扩展入口已经规定 `failed` / `cancelled` / `budget_exceeded` / `incomplete` 走 `interaction.completed.interaction.status`。spec/CHANGELOG.md 4.2.0 里「carriers remain unverified」是当时的发布说明，不是现行规范的未决句。`docs/research/google-interactions.md` 仍写着 SDK 事件类型未逐行核对、`error` 与 `interaction.completed` 的先后未锁定；那份笔记早于 spec/22 的现行句子。下一件 Interactions 功能之前应重读官方 status / streaming 页，但不要据此再实现一遍终态。

## 质量项，插在 T2 之后的空档

**证据：** `go/sse/sse_fuzz_test.go` 的 `FuzzDecoder`；`go/openai/chatcompletions/streaming_test.go` 的 `FuzzStreamToolArguments`；`go/openai/responses/streaming_test.go` 的 `FuzzStreamFunctionCallArguments`；`go/anthropic/messages/streaming_test.go` 的 `FuzzStreamToolUseArguments`。Chat 的种子包含空串、`1e+01`、非 ASCII，分片含空 fragment。仓库里没有 `func Benchmark`。2026-09-04 的 `engineering-roadmap.md` 要求四种语言共用 corpus；这一条仍只在 Go 成立。

**做法：** 不新造框架。Go fuzz 最小化出的失败样本回写 `vectors/`。其他语言只回放这份 corpus。负向生命周期（乱序、重复终端、index 跳跃）如果 Go fuzz 还没覆盖，先补 Go，再共享样本。

**不做：** 跨语言吞吐对比。`engineering-roadmap.md` 阶段 D2 的前提（固定 workload、同 runner、只作同语言回归）现在仍不成立。spec/00 §3 也不把字节级流式往返当目标。

## 不要排期

| 看起来像缺口 | 现行规则 | 为什么不动 |
|---|---|---|
| 原生工具跨来源互转（web search、code execution、computer、MCP、tool search） | spec/16 §1、N-NT-3：跨来源整份省略，不得伪装成 function 或近似 builtin | 2026-10-31 盘点的建议没有写进规范。要做就是新的大规范，会改已发布的 `unsupported-semantic` |
| Responses `context_management` 对 Anthropic edits | spec/11 N-R-23：跨面 `unmapped-field`，禁止合成 Anthropic `context_management.edits` | 同脸已接通。跨脸合成是规范明确禁止的 |
| 把 `encrypted_content`、`redacted_thinking`、块级 `signature` 收成一个槽 | spec/01：三者都是不透明凭证，且写明 not interchangeable | 同脸搬运已存在。互转会泄漏或改写密文 |
| Anthropic citations 与 OpenAI annotations 互相翻译 | spec/12 N-AN-18、spec/11 N-R-18、spec/20 §11.4：跨来源一条 `unsupported-semantic`，正文保留 | 同来源回转已完成。去掉这条 loss 是 spec/21 §8 第 5 条意义上的破坏性变更 |
| Interactions 宿主 schema 白名单 | `docs/decisions/schema-dialect.md`：没有公开清单，不推断 | 白名单语义是「未核实即拒」。没有官方表就不能加 |
| 把 Responses / Anthropic 的 `stream` 做成和 Chat 一样的 native | spec/21 §7：不对称是有意行为；调用方不得用请求体标志推断是否流式 | 对齐是一次 minor 规范变更，收益低 |
| 单脸字段（`n`、`modalities`、`prediction`、`seed`、`file_search`、`image_generation`、`service_tier` 等） | spec/00 §2 非目标包含模型能力表；spec/02 对未建模字段已经审计 | 2026-10-31 盘点标为 P3。第二张脸出现同角色之前不扩 IR |
| 传输、路由、鉴权、重试、Realtime / WebSocket 作为 face | spec/00 §2 | 调用方拥有传输 |
| 五语言终态编码的结构去重 | 本次没有对照五份实现 | 没有新的行为缺陷证据，不做纯重构 |

## 推进节奏

一次只做一个任务。顺序是规范 → 向量 → 五语言 → changelog。不把 T1 和 T2 放进同一个 commit。

| 顺序 | 任务 | 开始条件 | 停止条件 |
|---|---|---|---|
| 0 | 确认 v4.3.0 注册表发布是否已完成 | tag 已在本地 | 未完成就先发完。本次没有代核注册表 |
| 1 | T1 N-AN-15 | 上一步结束 | 向量锁定例外路径；非法排列仍是结构错误。做不到「只认 server tool result 结尾」就保持结构错误，不要放宽成任意 assistant 前置 |
| 2 | T2 N-AN-16 | T1 合并 | 同脸回转锁定；跨脸仍是整块 loss。`DocumentBlock` 表达不了就停在规范，不写实现 |
| 3 | T3 只读官方 Chat annotations | T2 合并或明确放弃 | reference 没有可接的 `url_citation` 就停止，不写 spec |
| 4 | Go fuzz 样本回写向量，其他语言只回放 | T2 之后的空档，或 T1/T2 被阻塞时 | 不引入 benchmark，不把随机 fuzz 放进 PR CI |

T1 和 T2 各自是一个 minor。中间不夹带重构、不夹带 grounding 或 schema 表增长。spec/24 §13 允许宿主关键字表在供应商文档化之后以 minor 增长；没有新的官方关键字之前，不主动扩表。
