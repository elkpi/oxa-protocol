<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# 协议缺口盘点（历史快照）

> 非规范研究记录。本文汇总 2026-10-31、2026-11-05、2026-11-11 三份跨 face 协议缺口盘点，保留当时的规格基线与结论；当前规范以 `spec/` 为准。

## 截至 2026-10-31：三脸协议缺口清单（对照规格 2.4.13）


**调查日期：** 2026-10-31

**状态：** 调研结论。不改 `spec/`，不改实现，不写转换方案的字节级映射。

这是 Chat Completions、Responses、Anthropic Messages 相对 oxa 规格 **2.4.13**（IR contract **0.2.0**）还没接通的官方字段。事实源是三家 API reference；仓库侧以 `spec/10`、`spec/11`、`spec/12`、`spec/15`、`spec/16`、`spec/20` 已写明的 loss 为准。语言之间谁没跟上规格，不在本清单里。

### 版本号

不要把这份清单整包做成 **2.4.14**，也不要做成 **3.0.0**。

规格自己的演进规则（`spec/README.md`）是：patch 修 bug 和小澄清；minor 在同一套 face → IR → face 框架里补能力；major 只给架构重写。新增 sealed union / enum 变体必须写明穷尽匹配的迁移要求，**不因此升 major**。同一系列里已经写明的 loss 语义不能改；新的可选语义用 minor 引进。

| 版本 | 装什么 | 不装什么 |
|---|---|---|
| **2.4.14**（patch） | P0：把代码里已经在报、规格没写的 loss 补进规格。不改变「接通之后的成功路径」。 | 任何会让现有向量从「有 loss」变成「无 loss」的接通。 |
| **2.5.0**（minor） | 下面的 P1。新块、新枚举值都是可选变体。IR contract **保持 0.2.0**，沿用 2.4.11 / 2.4.13 的做法，但 changelog 必须写穷尽匹配的迁移说明。 | 传输层、Realtime、执行工具、通用未知字段透传。 |
| **3.0.0** | 不适用。没有转换管线重写。修订 `spec/16` 的跨脸损失也仍然是 hub-and-spoke 里的映射变化。 | — |

changelog 已经有 2.4.13。P0 用它的下一个 patch。若 2.4.13 实际上还没封板，P0 留在 2.4.13，不要为了一条规格补句再跳号。P1 仍然不进 2.4 系列：接通引用、文件、缓存断点或原生工具，会改掉今天向量里已经钉死的 `unsupported-semantic` / `unmapped-field`。

P3 和「待定」本身不构成一次发布。只补「规格没点名、但通用未知字段审计已经会报 loss」的，不必发版。

### 结论

优先做 **2.5.0** 的是这些 P1。两张脸有、第三张没有，也算 P1；缺的那张脸记有序 loss。

1. 请求 `metadata` 三脸都有，IR 有字段但映射写明丢弃。
2. `developer` 指令身份。Responses 同脸都回不去；Chat Completions 的规格角色表里还没有它。
3. 推理回放凭证：`encrypted_content`、`redacted_thinking`、thinking `signature`。建议一个不透明槽，不解码，密文不进 loss。
4. 引用：Anthropic citations 对 OpenAI annotations。
5. 用户文件：Anthropic `document` 对 Chat `file`、Responses `input_file`。
6. 拒绝正文。终止原因 `refusal` 已经接通；缺的是 refusal 文本和 Anthropic `stop_details`。
7. `verbosity`（Chat 与 Responses；Anthropic 记 loss）。
8. 显式缓存：`prompt_cache_breakpoint` / `prompt_cache_key` 对 Anthropic `cache_control`。规格仍写 OpenAI 没有缓存断点表示，这句已经过时。
9. 并行工具开关：`parallel_tool_calls` 对 `disable_parallel_tool_use`（极性相反）。
10. `logprobs`（两张 OpenAI 脸；Anthropic 记 loss）。
11. Responses `web_search_call` 的流式。非流式块已经在 IR 里。
12. 五个原生工具角色：web search、code execution、computer、MCP、tool search。P1 只接通角色。带日期的 type 字符串各留在原脸，不互相映射，preview 不接正式版。这会建议以后改 `spec/16`，本文件不改。
13. 上下文压缩：Responses `compaction` 对 Anthropic beta `compaction` / `context_management`。

P2 本轮是空的。P0 只有一条规格补写。

### 来源与没核完的部分

| 脸 | Reference |
|---|---|
| Chat Completions | https://platform.openai.com/docs/api-reference/chat/create |
| Responses | https://platform.openai.com/docs/api-reference/responses/create |
| Responses 流式 | https://platform.openai.com/docs/api-reference/responses-streaming |
| Messages | https://docs.anthropic.com/en/api/messages |
| Messages beta | https://platform.claude.com/docs/en/api/http/beta/messages |

没核完，清单里不当成「不存在」：

- Chat Completions 与 Responses 的 `/create` 页面一次抓取是 404，另一次读到了正文。下面 OpenAI 字段以此次读到的正文为准，不是无缓存浏览器的完整快照。
- 独立的 Responses WebSocket 事件参考没打开。只确认 create reference 把 WebSocket `response.create` 写成 Responses 的调用形式，并把 `incomplete_details.reason = steered` 写成 `response.steer` 的结果。见文末「传输差异待核」。
- Anthropic beta 条目多数只确认 header 名是 `anthropic-beta`，没有逐项确认 header 的值。下面只在 reference 有明确句子时写出值。
- 各家 computer / search / code execution 的独立指南页没有逐页打开。类型来自主 reference 里展开的 schema。

官方 schema 自相矛盾、但不单列成 oxa 缺口：Chat 请求和最终 `tool_calls` 已有 `custom`，本次读到的 Chat Completion Chunk 仍把 `delta.tool_calls[].type` 写成可选 `function`，没有 custom delta。

SDK-only 字段不收。Responses 顶层 `output_text` 被 reference 写成 SDK 便捷属性。

### P0 — 规格没承诺

| 项 | 脸 | 现状 | 建议 | 版本 |
|---|---|---|---|---|
| Thinking `signature` 编到 Responses | Anthropic → Responses，以及 IR → Responses 流式 | 规格 N-R-13 和 `spec/20` §11.2 只写了 `encrypted_content` 丢弃，以及 CC 编码丢 signature。仓库调研读到 Go Responses 请求历史、非流式响应和流式编码会对 `ThinkingBlock.Signature` 记 `unmapped-field`（`go/openai/responses/encode.go`、`go/openai/responses/streamout.go`）。这不是规格承诺。 | 2.4.14 把现有损失写进规格。不在 patch 里规定它如何进不透明槽。接通归下面的 P1。 | 2.4.14 |

没把「通用未知字段审计」算成静默丢弃。`spec/02` 已经要求 JSON 入口按存在性报 `unmapped-field`。某个新字段若只是还没点名，先看这条总规则，不单开 P0。

### P1 — 同一角色，IR 没接通

建议动作都是「接通」。有损可以，但必须是有序 loss。没有落点的脸不要造假字段。beta 打标，不能单凭 beta 扩 IR。

#### 请求身份、缓存、采样

| 项 | 官方字段 | IR 今天 | 建议 | 标记 |
|---|---|---|---|---|
| metadata | 三脸都有请求 `metadata`。Anthropic 形状是 `{user_id}`，不是任意字符串图（N-AN-8）。 | `Request.Metadata` 存在。三脸解码都是整图一条 `unmapped-field`，反向同样丢。 | 接通这张图。Anthropic 只保留 `user_id`，其余键记 loss。不要把 `safety_identifier` 塞进这张图，那一对在「待定」。 | — |
| developer | Chat 消息 `role: developer`（规格角色表只有 system / user / assistant / tool）。Responses `developer` 进 `Request.System`，每条 `degraded`，编回 Responses 也恢复不了（N-R-1）。 | 没有指令层级，只有文本化的 System。 | 增加指令层级身份。Anthropic 没有 developer 时记 loss。提取后补的空 user message 仍是结构 `degraded`，不单独立项。 | — |
| verbosity | Chat `verbosity`；Responses `text.verbosity`（`low` / `medium` / `high`）。规格只给 Responses 记了 `unmapped-field`（N-R-8）。 | 无。 | CC ↔ Responses 接通。Anthropic 记 loss。 | — |
| 显式缓存 | Chat / Responses：`prompt_cache_breakpoint`、`prompt_cache_key`、`prompt_cache_options`。Anthropic：`cache_control`（`ephemeral`，ttl `5m` / `1h`），规格用 NativeAnnotation 保留，编到 OpenAI 时逐断点 `unmapped-field`。`spec/15` 的 detail 仍写目标脸没有 cache 表示。 | 只有 Anthropic 原生注解，没有跨脸缓存断点。 | 断点对 `cache_control`。`prompt_cache_key` 只在两张 OpenAI 脸之间回转，Anthropic 记 loss。TTL 枚举对不上的值记 loss，不要把 `30m` 折成 `5m`。`prompt_cache_retention` 已弃用，不新开字段。 | OpenAI 字段本次未标 beta |
| 并行工具 | Chat / Responses `parallel_tool_calls`。Anthropic `tool_choice.disable_parallel_tool_use`。规格明确这两者今天不是互映射（N-AN-19，`spec/15` §3.8）。 | 两边各自丢，或只留 Anthropic 原生注解。 | 接通为一个布尔语义，极性取反。无法表达的一侧记 loss。 | — |
| logprobs | Chat 请求 `logprobs` / `top_logprobs` 已记 `unmapped-field`。Responses 另有请求 `top_logprobs`、`include` 里的 `message.output_text.logprobs`，以及输出文本上的 `logprobs`。 | 无 logprob 载荷。 | 两张 OpenAI 脸接通采样开关和输出 logprob 载荷。Anthropic 记 loss。不要为了 logprobs 改文本块的必填形状。 | — |
| moderation | Chat 与 Responses 请求 `moderation`（model、policy）。 | 规格未点名。 | 两张 OpenAI 脸回转。Anthropic 记 loss。 | — |

#### 内容块

| 项 | 官方字段 | IR 今天 | 建议 | 标记 |
|---|---|---|---|---|
| 推理回放凭证 | Responses reasoning `encrypted_content`（可经 `include: reasoning.encrypted_content` 取回），丢弃并记 `unmapped-field`（N-R-13）。Anthropic `redacted_thinking.data` 同脸保留，编到 OpenAI 整块 `unsupported-semantic`，禁止把密文写成文本或写进 loss（N-AN-17）。thinking `signature` 在 Anthropic 和 CC 有规格；Responses 见 P0。 | `RedactedThinkingBlock`、`ThinkingBlock.Signature` 只在部分脸上有落点。 | 一个不透明槽，只做原样搬运。不解码。密文不进 loss detail。某一侧没有 wire 落点时记 loss，不造可见 thinking 文本。本清单不规定三种凭证的字节如何互转。 | — |
| 引用 | Anthropic 五类 citation 已进 `TextCitation`，编到 OpenAI 只留正文并记 `unsupported-semantic`（N-AN-18）。Responses 非空 annotations 记 `unmapped-field`；类型有 `file_citation`、`url_citation`、`container_file_citation`、`file_path`。Chat 返回 annotation 类型 `url_citation`。 | 有 citation 结构，没接到 OpenAI annotations。 | 接通。位置类型对不上的记 loss。Anthropic 回放时非空 `file_id` 的现有损失保留到映射写清为止。 | — |
| 用户文件 | Anthropic `document`：source `base64` / `url` / `file` 已保真；`text` / `content` 规格写明 future，整块 `unsupported-semantic`（N-AN-16）。Chat 内容块 `file`（`file_data` / `file_id` / `filename`）。Responses `input_file`（另有 `file_url`、`detail`）。规格仍认为两张 OpenAI 脸没有 document 契约，整块丢弃。 | 有 `DocumentBlock`，只从 Anthropic 三种 source 进来。 | 接通「用户提供的文件」这个角色。source 种类对不上时记 loss。`plain-text` / `content` 仍只有 Anthropic 有，不因此把整个角色降成 P3；这两种 source 编到 OpenAI 继续 loss。 | — |
| 拒绝正文 | 终止原因已经接通：CC `content_filter` → `refusal`；Responses `refusal` → `failed` + `error.code = refusal`；Anthropic `stop_reason: refusal` → `refusal`。没接通的是正文：Chat / Responses 的 `refusal` 内容，以及 Anthropic `stop_details`（`category`、`explanation`）。 | 只有停止原因，没有拒绝正文块。 | 接通正文。Anthropic 的 category 枚举在 OpenAI 无落点时记 loss。不要再加一个停止原因。 | — |

#### 同脸流式断点

| 项 | 官方字段 | IR 今天 | 建议 |
|---|---|---|---|
| `web_search_call` 流式 | Responses 事件 `response.web_search_call.in_progress` / `searching` / `completed`。非流式 N-R-16 已恢复 ID、status、action。流式对任何目标脸，包括 Responses 自己，都是整项 loss、没有内容事件（`spec/20` §9）。 | 有 `WebSearchCallBlock`。 | 流式路径发出与非流式相同的块。跨脸仍然可以再记 `unsupported-semantic`，但 Responses 自己的流式不该丢。 |

`function_call_output` 和 Anthropic `server_tool_use` 的流式今天也是整项 `unsupported-semantic`（`spec/20` §9、§10.2）。它们不单独立项，跟下面的工具角色一起做：角色接通了，流式就要能发出对应的块。

#### 原生工具角色

`spec/16` 今天只做同源 opaque 声明：跨来源整份声明 `unsupported-semantic`，并且写明不新增 `server_tool_use`、结果块、响应和历史映射。下面每条都是在建议以后改这条约定。声明、调用、结果要一起看。只回转声明不算接通。

P1 不把日期版本互相映射，也不把 preview 接成正式版。每个 type 字符串在原脸保留。原脸回转丢了自己的 type 字符串，才是那一行的保真问题。

| 角色 | 原脸 type（各留各的字符串） | 今天 | 标记 |
|---|---|---|---|
| web search | Responses `web_search`、`web_search_2025_08_26`；preview：`web_search_preview`、`web_search_preview_2025_03_11`。Anthropic `web_search_20250305`、`web_search_20260209`、`web_search_20260318`。Chat 是请求字段 `web_search_options`，不是 tools[] 成员。调用记录：Responses `web_search_call`；Anthropic `server_tool_use` + `web_search_tool_result`。 | 声明可同源 opaque。调用只在 Responses 非流式进 IR，跨脸丢。 | preview 与正式版不互映射 |
| code execution | Responses `code_interpreter`。Anthropic `code_execution_20250522`、`code_execution_20250825`、`code_execution_20260120`、`code_execution_20260521`。 | 同上，跨脸声明丢弃。结果块没有 IR。 | 不把 bash、text editor 并进这一角色 |
| computer | Responses `computer`；preview：`computer_use_preview`。Anthropic beta：`computer_20241022`、`computer_20250124`、`computer_20251124`。常规 reference 另有 `computer_toolset_20260801`（工具集，可以没有 `name`）。 | 声明 opaque。无计算机动作块。 | preview 不接正式版；Anthropic 带日期的 computer 工具标 beta。`browser_toolset` 不并进，见待定 |
| MCP | Responses 工具 `mcp`，以及 item：`mcp_list_tools`、`mcp_call`、`mcp_approval_request`、`mcp_approval_response`。Anthropic beta：`mcp_servers`、`mcp_toolset`、`mcp_tool_use`、`mcp_tool_result`。 | Responses 声明可同源保留。没有审批 / list 的跨脸落点。 | Anthropic 侧 beta。inline `mcp_toolset` 的明确 header 值是 `anthropic-beta: mcp-client-2026-09-15` |
| tool search | Responses `tool_search`（`execution: server / client`）。Anthropic `tool_search_tool_bm25_20251119`、`tool_search_tool_regex_20251119` 及不带日期的别名。 | 声明 opaque。 | `execution: client` 在另一张脸没有落点时记 loss，不要折成 server |

容器和 namespace 不是第六个角色。Responses `namespace` 已由 N-R-15 同源重组；编到没有容器的脸是已登记的 `degraded`。见附录。

#### 上下文压缩

| 项 | 官方字段 | IR 今天 | 建议 | 标记 |
|---|---|---|---|---|
| compaction | Responses：`context_management[]`（读到的 type 是 `compaction`）、item `compaction`、输入 `compaction_trigger`。Anthropic beta：请求 `compaction: {type: summarize}`、`context_management.edits[]` 含 `compact_20260112`，以及 `clear_tool_uses_20250919`、`clear_thinking_20251015`；停止原因另有 `compaction`。 | Anthropic `context_management` 是原生注解。未知 edit 整项 loss。没有接到 Responses 的 compaction。 | 接通「压缩上下文」这个角色。Anthropic 的 clear-tool / clear-thinking edit 在 Responses 没有同名落点时记 loss，不要当成 compaction 本身。 | Anthropic 手动 compaction 为 beta，header 名 `anthropic-beta`，本次没读到逐项值 |

### P2 — 规格写了 deferred，且现在两侧都有

没有。

最接近的两条都不满足「两侧现在都有同一种东西」：

- Anthropic document 的 `source.type = text / content` 规格写成 future。OpenAI 新出现的是 `file` / `input_file`，不是这种 source。角色归 P1，这两种 source 仍只在 Anthropic。
- 规格推迟识别的「assistant 以 server tool result 结尾时，后面可以跟 system」（N-AN-15）仍是 Anthropic 单侧例外，不是两家都有的字段。继续推迟，不升 P2。

### P3 — 只有一张脸有

不扩 IR。原脸保真回写；别的脸记有序 loss。已经在规格里记过 loss 的，不重复列在这里，去附录。

| 字段 | 脸 | 备注 |
|---|---|---|
| `frequency_penalty`、`presence_penalty`、`logit_bias` | Chat | 采样专有。 |
| `modalities`、`audio`、`input_audio` | Chat | 音频输入输出。流式最后一条音频更新可以只有 expiry。 |
| `prediction` | Chat | 预测内容。用量里的 accepted / rejected prediction tokens 跟这条一起，不单开 IR。 |
| `seed` | Chat | reference 标了 Beta，没有额外 beta header。 |
| `n` 以外的单 choice 行为 | — | `n` / 多 choice 规格已处理，见附录。 |
| `background`、`previous_response_id`、`conversation`、`truncation`、`max_tool_calls`、`include`、`prompt`（模板 id / variables / version） | Responses | 会话续接和请求开关。`include` 是取回可选载荷的开关，载荷本身归对应 P1，不把整个 include 枚举做成 IR。 |
| assistant `phase`（`commentary` / `final_answer`） | Responses | 中间解说对最终回答。 |
| `access_programs.cyber` | Responses | 访问策略，不是工具语义。 |
| `file_search` 及 `file_search_call` | Responses | 向量库检索。Anthropic 没有对应工具。 |
| `image_generation` 及四条流式事件 | Responses | 含 `partial_image`。特定模型的透明背景 reference 另标 preview。 |
| `web_fetch_*` 及 `web_fetch_tool_result` | Anthropic | 抓取页面，不是 web search。 |
| `memory_20250818` | Anthropic | — |
| `inference_geo` | Anthropic | 响应 usage 里也有。 |
| advisor 工具与 `advisor_tool_result` | Anthropic beta | `advisor_20260301`。 |
| `fallback`、`fallbacks`、`fallback_credit_token` | Anthropic beta | 对象形式的明确 header 是 `anthropic-beta: fallback-credit-2026-07-01`。`server-side-fallback-2026-07-01` 只在 fallback 说明里读到。 |
| 输入块 `tool_addition` / `tool_removal` | Anthropic beta | 明确要求 `anthropic-beta: inline-tools-2026-09-15`。 |
| `thinking.block_binding`、`input_transformations`、`thinking_delta.estimated_tokens` | Anthropic beta | 后两者的明确 header 分别是 `thinking-binding-controls-2026-08-01`、`thinking-token-count-2026-05-13`。 |
| `output_config.task_budget`、`speed` | Anthropic beta | `speed` 是否等于 `service_tier` 见待定，这里先不要接。 |

弃用但仍在 reference 里的字段（Chat `max_tokens`、`functions` / `function_call`、`user`、`prompt_cache_retention`；Responses `generate_summary`、`prompt_cache_retention`；Anthropic 顶层 `output_format`、以及标了 Deprecated 的 `temperature` / `top_k` / `top_p`）不新开 IR。已经有映射的维持现状。

### 待定 — 不写接通建议

角色是否相同，这次定不了。不要在 2.5.0 里硬接。

| 候选 | 为什么不定 |
|---|---|
| Responses `shell` / `local_shell` 对 Anthropic `bash_*` | 都是命令执行，参数和结果形状不一样。Q20 明确不凭「都是工具」接通。 |
| `reasoning.summary` 对 `thinking.display` | 都在管推理怎么展示。一个是请求偏好，一个是 `summarized` / `omitted` / beta `updates`。 |
| 三脸的 `service_tier` | 枚举几乎对不上。Chat / Responses 有 `flex` / `scale` / `priority` / `fast`；Anthropic 请求侧是 `auto` / `standard_only`。Anthropic beta `speed` 也不要并进来，除非单独证明它就是 tier。 |
| Responses program replay fingerprint 对 Anthropic `encrypted_code_execution_result` | 都像代码执行的回放凭证。证据不够把它们收成 Q16 那个推理槽，也不够单开一个 P1 槽。 |
| Anthropic `text_editor_*` 对 Responses `apply_patch` | 都在改文件。Apply Patch 是 create / delete / update 操作；text editor 是 view / create / str_replace。规格禁止把 Apply Patch 伪装成 function 或 custom。 |
| Responses `configuration_update` 对 Anthropic 按消息的 `output_config.effort` | 都是对话中途改生成设置。一个是输入 item，一个是 beta 消息字段。 |
| Anthropic skills 对 Responses shell / container 的 `skill_reference` | 都叫 skill。宿主分别是 Messages `container.skills` 和 shell 环境。 |
| `safety_identifier` / 旧 `user` 对 Anthropic `metadata.user_id` | 都像终端用户标识。OpenAI 写明 `user` 正在被 `safety_identifier` 和缓存键取代。不进 metadata 的 P1。 |
| `browser_toolset_20260801` 对 computer | 浏览器工具集不是计算机操作工具的一个日期版本。 |

### 附录 — 规格已经处理

这些有跨脸损失或有损保真，但是规格写明了，而且没有新的未接通角色。不要为它们再开一轮 IR。

| 项 | 规格怎么处理的 |
|---|---|
| Responses `encrypted_content` 以外的 reasoning 附加属性（`summary` 偏好等） | N-R-8 / N-R-13：effort 以外记 `unmapped-field`。`summary` 对 `thinking.display` 的角色问题在待定，不推翻这条损失。 |
| `store`、`stream`、`stream_options` | `spec/15`：OpenAI 家族回转。`store: true` 到 Anthropic 是 `unsupported-semantic`，`false` 零损失。`stream` 跨脸零损失。 |
| `defer_loading`、`eager_input_streaming` | AN ↔ Responses 的 `defer_loading: true` 无损；到 Chat 是 `degraded`。`eager_input_streaming: true` 到两张 OpenAI 脸是 `degraded`，`false` 零损失。 |
| 结构化输出名称、description、strict | 2.4.13 已接通 JSON Schema。Anthropic 没有 name 时整段格式省略并报损失，不合成名字。 |
| Apply Patch | 只在 Responses 保真。CC / Anthropic 整段 `unsupported-semantic`。无官方 diff 增量事件，不补。和 text editor 的关系在待定。 |
| Custom grammar、`async` / `caller` / `allowed_callers` | grammar 到 Anthropic 记 `unsupported-semantic`。那些 SDK 属性逐字段 loss。`namespace` 已由 N-R-15 补上，不算缺口。 |
| 工具容器 / namespace | 同源重组。到 CC / Anthropic 逐容器 `degraded`，调用名仍可用。 |
| 普通 function 的多模态 tool result、`is_error` | CC / Responses 只拼文本。Custom 结果的 text / image 已经另有规则，不要混。 |
| Custom 结果里的 `input_file`、仅 `file_id` 的图片、image `detail` | 按项 `unsupported-semantic` 或 `unmapped-field`。空数组仍保留关联身份。 |
| 图片 URL 规范化 | 只收绝对 https 和 `image/*` 的 base64 data URL。 |
| 无签名 thinking 编回 Anthropic | 仍输出 thinking，并记 `degraded`（可能被拒绝）。 |
| Stop sequence 身份 | Responses 没有 stop 参数。CC / Responses 把 `stop_sequence` 收成普通 stop，记 `unmapped-value`。 |
| 多 choice、`choices[1:]` | 非流式只转 `choices[0]`。流式额外 choice 和 chunk logprob 被规格标成 envelope，不要求再补一条 loss。 |
| Responses 非 `max_output_tokens` 的 incomplete reason、失败状态 | 收成 `other` 加 loss。完整 provider error 模型不是 IR 的形状。`steered` 见下方待核，不改这条。 |
| 工具结果与文本的重排、缺 `max_tokens` 时填 4096 | 已登记 `degraded`。 |
| 未知字段 | JSON 入口按 `spec/02` 报损丢弃。不允许借 NativeAnnotation 做通用透传。 |
| 用量已接通的细分 | `cached_tokens`、`reasoning_tokens`、Anthropic cache creation / cache read。reference 里多出来的 audio / image / text token、prediction token、`server_tool_use` 计数、`thinking_tokens`，没逐项核对是否已经落到这些字段。核对前不新开 P1。 |

### 传输差异待核

Responses WebSocket 的连接、握手、`response.create`、lane 和重连不进 oxa。已有调研认为每个 response 的服务端事件复用 Responses 流式模型（`docs/research/docs/research/openai-responses-websocket.md`）。

这次 reference 额外点了两处名字，但没打开独立 WebSocket 事件页，所以不标 P1：

- WebSocket 客户端命令 `response.steer`
- `incomplete_details.reason: steered`

在读到事件表之前，只能说「可能比 SSE 多一个控制结果」，不能说 oxa 缺了一块内容模型。Realtime（`/v1/realtime`）仍是另一套协议，不进这三张脸。

### 明确不做

- HTTP 转发、代理、重试、鉴权、凭据。
- 模型能力表、上下文窗口、按模型决定参数能不能用。`modelmap` 保持调用方替换表，不做内置别名。
- 脸到脸的直接转换，或为编排再加第四张脸。
- 字节级流式往返、复刻 chunk 边界。比较的是 IR 语义。
- 让 `go/sse` 理解 JSON、`[DONE]` 或 WebSocket 帧。
- WebSocket / Realtime 客户端。
- 执行工具、Apply Patch、解释 diff、编译 grammar、按 `strict` 改写 JSON Schema。
- 把未知字段塞进 native 注解冒充保真。

### 建议的落地顺序

1. **2.4.14**：只补 Responses signature 的规格句子，并加一条锁定「今天就是 loss」的向量。
2. **2.5.0 第一刀**：metadata、developer、verbosity、并行工具开关、显式缓存。都是请求字段，块联合体动得少。
3. **2.5.0 第二刀**：引用、用户文件、拒绝正文、推理回放凭证、`web_search_call` 流式。会加可选块或可选槽。
4. **2.5.0 第三刀，单独评审**：五个原生工具角色。每刀只做一个角色，先声明和同脸调用回转，再考虑跨脸。不要在一刀里把日期版本对齐。

待定表里的项没有单独评审之前不进这三刀。

## 截至 2026-11-05：协议缺口跟进（对照规格 2.5.1）


**调查日期：** 2026-11-05

**状态：** 调研结论。不改 `spec/`，不改实现，不改向量，不提交 git。不写字节级映射。

对照的是当前 main 的规格 **2.5.1**（IR contract **0.2.0**，`spec/README.md`）。仓库侧「已支持」只看规格正文。语言实现谁没跟上规格，不进这份清单。唯一例外是文内那条 P0：规格没写、Go 已经在报的 loss，并给出文件路径。

上次清单是 `docs/research/docs/research/protocol-gaps.md`，对照的是规格 2.4.13。那份 P1 里已经在 2.5.0 接通的，本轮不再当成缺口。

判定只收 wire：请求/响应 JSON、SSE/WebSocket 事件、会改变消息形状的 beta header。产品模式、CLI、运行时策略、模型能力、定价、限流、HTTP 客户端、鉴权、重试、路由、工具执行、Realtime 传输本身，都不算缺口。

一个特性只有在至少一张脸的 wire 上出现，并且转换时会丢信息或记 loss，才算缺口。两张脸有、第三张没有：缺的那张脸记有序 loss，不造假字段。

### 1. 结论

用户点名的三项都不进 oxa 转换层。

**Claude auto mode：不支持，也不该支持。** 官方有两处同名，都不是 `POST /v1/messages` 的字段。Claude Code 的 auto 是权限模式：`permissions.defaultMode` 取 `"auto"`，或 `claude --permission-mode auto`。另一个模型（文档称 classifier）在动作执行前做审查，deny/ask 规则先于它生效。Managed Agents 的 auto 是工具集上的 `permission_policy: {"type":"auto"}`，beta header 是 `managed-agents-2026-04-01`，事件上有 `evaluated_permission` 和 `evaluation`。那是 `/v1/agents` 与 `/v1/sessions`，不是 Messages。Messages 里已有的 `tool_choice` `"auto"` 是另一件事，规格已经映射。把 auto mode 接进 oxa，会变成权限策略引擎，越界。

**safeguards_classifier：没核完，已打开的官方页里没有这个 wire 字段。** 在 Claude Code 权限文档、auto mode 配置、Managed Agents 权限策略、Messages 总览、Chat/Responses create reference、beta header 说明里，字符串 `safeguards_classifier` 都没有出现。文档写的是 classifier，或「safety classifiers 拒绝请求」。后者落到 Messages 上是已接通的 `stop_reason: refusal` 与 `stop_details`，不是一个名叫 `safeguards_classifier` 的字段。不能据此写成「全网不存在」。Codex app-server 协议全文本轮没逐页打开。

**codex reviewer：不支持，也不该支持。** 和转换层有关的 wire 不在三张脸上。Agents API（beta）创建会话 `POST /v1/agents/sessions` 有字符串字段 `review`：`"auto_review"` 或 `"none"`，省略等于 `"none"`。官方原句是 automatic review 把 Codex harness 的 “Approve for me” 带到 agents；由 OpenAI 管理的 reviewer model 按风险和用户指令批准或拒绝。同一页写明：只设 `review` 不会配置 sandbox，也不改变环境的网络限制。Responses create 的参数表里没有 `review`。Codex Code Review 的自定义规则是产品/app-server 侧的事。接进 oxa 会变成审批执行器。

官网相对 2026-10-31 清单、且本轮在 reference 里读到的新 wire，只有两条，都是单脸、没有跨脸角色：Responses 请求 `image.context_compression`，以及 Messages beta `thread`。都不建议进近期 minor。

仍值得做的旧缺口没有消失：推理回放密文、`logprobs`、`web_search_call` 的流式、Anthropic `cache_control` 对 OpenAI 缓存断点、压缩上下文、原生工具的调用/结果。另有一条 P0：Go 把 thinking `signature` 编到 Responses 时已经报 `unmapped-field`，规格没写这句话。

### 2. 来源与没核完的部分

| 读到的页面 | 用来核什么 |
|---|---|
| https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create | Chat create 顶层参数 |
| https://developers.openai.com/api/reference/resources/responses/methods/create | Responses create 顶层参数，含 `image.context_compression` |
| https://platform.claude.com/docs/en/api/messages | Messages 总览；`docs.anthropic.com/en/api/messages` 打开后落到这页 |
| https://platform.claude.com/docs/en/api/beta-headers | `anthropic-beta` 怎么送；端点级 header |
| https://platform.claude.com/docs/en/build-with-claude/message-threads | `thread` 对象与 beta 值 |
| https://platform.claude.com/docs/en/release-notes/overview | 2026-10-01 之后的 API 变更条目 |
| https://platform.claude.com/docs/en/managed-agents/permission-policies | Managed Agents 的 `permission_policy.type = auto` |
| https://code.claude.com/docs/en/permission-modes | Claude Code auto 权限模式 |
| https://code.claude.com/docs/en/auto-mode-config | classifier 信任哪些仓库/域名 |
| https://developers.openai.com/api/docs/guides/agents-api/sessions/approvals | Agents 会话 `review` |
| `spec/README.md`、`spec/CHANGELOG.md`、`spec/10`、`spec/11`、`spec/12`、`spec/15`、`spec/16`、`spec/20` | 当前规格写保留还是写丢 |

没核完，不当成「不存在」：

- `https://platform.openai.com/docs/api-reference/responses/create` 这次返回 403。OpenAI 字段以 `developers.openai.com` 的 create reference 为准，不是无缓存浏览器的完整快照。
- Responses streaming events 专页（https://developers.openai.com/api/reference/resources/responses/streaming-events）本轮没有逐条重读。流式缺口只沿用规格已经写明的 `web_search_call` 整项 loss，不新报「没见到的事件」。
- https://developers.openai.com/api/docs/guides/agents/guardrails-approvals 第一次抓取的摘录写：Responses API 与 Agents SDK 不会自动继承 Codex Auto-review，且该摘录没有 wire 字段名。本轮没能再打开正文核对原句。Codex 的判定以 approvals 页的原句为准。
- Codex app-server 协议、computer / search / code execution 的独立指南，没有逐页打开。
- Messages create 的逐字段 schema 页没有单独再抓一份；`thread` 以 message-threads 指南和 2026-11-02 发布说明为准。

Chat create 顶层参数与 10-31 清单一致，没有新的顶层名字：`audio`、`frequency_penalty`、`function_call`、`functions`、`logit_bias`、`logprobs`、`max_completion_tokens`、`max_tokens`、`metadata`、`modalities`、`moderation`、`n`、`parallel_tool_calls`、`prediction`、`presence_penalty`、`prompt_cache_key`、`prompt_cache_options`、`prompt_cache_retention`、`reasoning_effort`、`response_format`、`safety_identifier`、`seed`、`service_tier`、`stop`、`store`、`stream`、`stream_options`、`temperature`、`tool_choice`、`tools`、`top_logprobs`、`top_p`、`user`、`verbosity`、`web_search_options`。

Responses create 顶层里，10-31 清单没单独写出的是 `image`（子字段 `context_compression`）。其余顶层名仍是当时那一批：`access_programs`、`background`、`context_management`、`conversation`、`include`、`input`、`instructions`、`max_output_tokens`、`max_tool_calls`、`metadata`、`model`、`moderation`、`parallel_tool_calls`、`previous_response_id`、`prompt`、`prompt_cache_key`、`prompt_cache_options`、`prompt_cache_retention`、`reasoning`、`safety_identifier`、`service_tier`、`store`、`stream`、`stream_options`、`temperature`、`text`、`tool_choice`、`tools`、`top_logprobs`、`top_p`、`truncation`、`user`。

### 3. 2.5.x 已接通，本轮不再列为缺口

规格 2.5.0（2026-11-01）和 2.5.1（2026-11-03）已经写进 changelog 的，不要再按 10-31 清单报一遍。

| 项 | 规格现在怎么处理 |
|---|---|
| `metadata` | `Request.Metadata`。CC / Responses 字符串图双向零损失。Anthropic 只留 `user_id`，其余键 `unmapped-field`。 |
| `developer` | system 块可选 `role: "developer"`。Responses 同脸可回转。Anthropic 文本仍进 system，逐块 `degraded`。 |
| `verbosity` | `Params.Verbosity`。CC 与 Responses 双向。Anthropic 编码报损。 |
| 用户文件 | `input_file` / Chat `file` / Anthropic `document` 进 `DocumentBlock`。对不上的 source、`filename`、`detail` 仍按项 loss。 |
| 拒绝正文 | `RefusalBlock`。CC `message.refusal`、Responses `type: "refusal"`、Anthropic `stop_details.explanation` 互通。`category` 编到 OpenAI 是 `unsupported-semantic`。 |
| 并行工具 | `ToolChoice.disable_parallel`。`parallel_tool_calls` 与 `disable_parallel_tool_use` 极性取反。 |
| OpenAI 缓存键与断点 | `prompt_cache_key`、`prompt_cache_options`、`prompt_cache_breakpoint` 在两张 OpenAI 脸之间零损失。编到 Anthropic 是 `unmapped-field`。这不是「已经和 `cache_control` 接上」，见下一节。 |
| 引用进 IR | `TextCitation.source` 增加 `"openai"`。Responses `output_text.annotations` 同脸可回转。编到另一来源仍是规格写明的整段省略，不是没槽。 |
| thinking 预算表 | `budget_tokens <= 1024` 改为 `minimal`。这是映射修订，不是新字段。 |
| 空 `additional_tools` | 2.5.1：空数组是 no-op，一条 `unmapped-field`，不拆 run。 |

引用的跨脸省略留在规格里（N-AN-18 的 detail 写目标脸保不住位置和回放元数据）。2.5.0 已经选择整段省略，不是漏做的槽。除非以后单独立项做位置类型投影，否则不排进近期补充。

### 4. 仍开放、且规格仍写丢弃的旧缺口

P0 只有一条。P1 是同一语义角色，规格今天记 loss，或根本没槽。不发明别的 P0。

#### P0 — 规格没写、Go 已经在报

Thinking `signature` 编到 Responses。N-R-13 只写 `encrypted_content` 丢弃，以及其他 `reasoning` 属性记 `unmapped-field`。`spec/20` §11.2 写的是 CC 编码上的 `SignatureDelta`，以及 `encrypted_content` 事件被吸收。没有写 Responses 编码路径上的 signature。

Go 已经在报，本轮只核对了 Go：

- `go/openai/responses/encode.go`：请求路径约 479–483 行，detail `Responses request reasoning items carry no provider signature`；响应路径约 619–623 行，detail `Responses reasoning items carry no provider signature`。都是 `unmapped-field`。
- `go/openai/responses/streamout.go` 约 205–212 行：`SignatureDelta` 记 `unmapped-field`，detail `Responses carries no signature delta in streaming reasoning`。

建议只做规格补句，把今天的 loss 写死。不要在这条里规定它如何进不透明槽。其他语言有没有同一条 loss，本轮不查。

#### P1 — 规格仍写丢，值得做

| 项 | 规格今天 | 建议 | beta |
|---|---|---|---|
| 推理回放密文 `encrypted_content` | N-R-13：丢弃并记 `unmapped-field`。Anthropic `redacted_thinking` 同脸保留，编到 OpenAI 整块 `unsupported-semantic`（N-AN-17），密文禁止写进 loss。 | 一个不透明槽，原样搬运，不解码。没有 wire 落点的那张脸记 loss，不造可见 thinking 文本。与上面的 P0 分开：P0 只记录现状。 | reference 未标 beta |
| `logprobs` / `top_logprobs` | `spec/10` 请求表写明 `unmapped-field`，loss catalog 写 log-probability sampling 没有 IR 等价物。Responses create 另有 `top_logprobs`；`spec/11` 映射表没点这个名字，未点名的按 `spec/02` 报损。 | 两张 OpenAI 脸接通采样开关和输出载荷。Anthropic 记 loss。不要改文本块的必填形状。 | 未标 |
| `web_search_call` 流式 | 非流式 N-R-16 已进 `WebSearchCallBlock`。`spec/20` 与 N-R-16 写流式对任何目标脸，包括 Responses 自己，都是整项 `unsupported-semantic`，不发内容事件。 | 同脸流式发出与非流式相同的块。跨脸仍可再记 `unsupported-semantic`。 | 未标 |
| 显式缓存断点跨脸 | OpenAI 三个 `prompt_cache_*` 已在家族内回转。Anthropic `cache_control` 仍是 NativeAnnotation。`spec/15` §3.2 仍写：编到 CC / Responses 时 detail 为 `anthropic-native cache breakpoint; the target face has no cache_control representation`。这句在 2.5.0 之后已经过时：OpenAI 有断点字段，只是没和 `cache_control` 接上。 | 断点对 `cache_control`。对不上的 TTL 记 loss，不要把 `1h` 折成别的值。`prompt_cache_key` 继续只在两张 OpenAI 脸之间回转。 | OpenAI 字段 reference 未标 beta |
| 压缩上下文 | Anthropic `context_management` 是原生注解。`spec/15` §3.3 只识别 `clear_tool_uses_20250919` 与 `clear_thinking_20251015`。未知 edit `type` 整项 `unsupported-semantic`。Responses create 的 `context_management` 是数组，元素里读到 `type` 与 `compact_threshold`，说明是 “Context management configuration for this request.” `spec/11` 映射表没有这项。 | 接通「压缩上下文」这个角色。clear-tool / clear-thinking 在 Responses 没有同名落点时记 loss，不要当成 compaction 本身。 | Anthropic 侧仍是 beta 能力；本轮没在 reference 里逐项读到 compaction edit 的 header 值。Responses 字段未标 beta |
| 原生工具的调用和结果 | `spec/16` 只做同源 opaque 声明。跨来源整份声明 `unsupported-semantic`。正文写明不新增 `server_tool_use`、结果块、响应和历史映射。`web_search_call` 非流式是声明之外已经单开的块，不代表其他角色已接通。 | 角色接通要声明、调用、结果一起看。带日期的 type 字符串各留各的脸。preview 不接正式版。这是单独评审，不放进下面的前几步。 | 部分 Anthropic 工具带 beta；以 `spec/16` 已写的范围为限，本轮不重开工具指南 |

仍丢、但不排期：请求 `reasoning` 上除 `effort` 以外的属性（含 summary 偏好）按 N-R-13 记 `unmapped-field`。它和 `thinking.display` 是不是同一角色，10-31 清单标成待定。本轮没有新的一手证据把它们收成一个字段，不推翻那条损失。

规格没点名、只靠 `spec/02` 未知字段审计的，不升成新 P1，也不为它们发版。10-31 清单里的 `moderation`（create reference：可选对象，子字段 `model`、`policy`；两张 OpenAI 脸都有，说明是请求级审核配置）仍是这种情况。Anthropic 没有同名字段。要做的话是两张 OpenAI 脸回转，优先级低于上表里规格已经写明的 loss。

### 5. 新缺口

相对 10-31 清单，本轮在官方 reference 里新读到、且规格没有槽的，只有下面两行。都是 P3：只有一张脸，对另外两张脸没有可对齐的角色。原脸若出现，按 `spec/02` 报 `unmapped-field` 即可。不要扩 IR，不要造另外两张脸的字段。

| 项 | 官方字段 | 脸 | IR / 规格今天 | 建议 | beta | 来源 |
|---|---|---|---|---|---|---|
| 图像上下文压缩 | Responses 请求 `image`，可选对象。子字段 `context_compression`：`"auto"` \| `"enabled"` \| `"disabled"`。读到的句子：Controls image context optimization. Defaults to `auto`, which uses the model, transport, and input to select a policy. Use `enabled` to require compression support or `disabled` to turn it off. Chat create 参数表里没有同名字段。 | 仅 Responses | 映射表没点名 | 不进近期。它是压缩策略，不是可跨脸搬运的图像内容。 | reference 未标 | https://developers.openai.com/api/reference/resources/responses/methods/create |
| 消息线程 | Messages 请求增加 `thread`。创建：`{"type":"create"}`。续接：`{"type":"continue","previous_message_id":"<id>"}`。指南写：后面的请求只送新消息，`system` 和 `tools` 沿用创建时的值；线程在最后一次请求 5 分钟后过期，最迟 1 小时删除。响应仍是普通 message。 | 仅 Messages | 映射表没点名 | 不进近期。这是服务端会话续接，同类于 Responses 的 `previous_response_id`（10-31 已列为单脸，不扩 IR）。续接失败时的重放由调用方保留全文，不是转换层的职责。 | `anthropic-beta: message-threads-2026-08-12`。发布说明日期 2026-11-02。 | https://platform.claude.com/docs/en/build-with-claude/message-threads ；https://platform.claude.com/docs/en/release-notes/overview |

发布说明里同期还有这些，不是三张脸的新内容字段，不进缺口表：Messages 请求体上限从 32 MB 提到 128 MB（2026-10-28）；Opus 4.8 的 `speed: "fast"` 将于 2026-11-30 移除（`speed` 在 10-31 已是单脸待定）；Usage and Cost Analytics、Claude Tag、Models API 的 `line` / `capabilities.*` 都不是这三张脸。

### 6. 明确排除

| 项 | 一手来源里它是什么 | 为什么不进 oxa |
|---|---|---|
| Claude Code auto mode | 权限模式，不是 Messages 字段。权限文档：auto mode 让 Claude 不必对常规动作逐次询问；另一个 classifier 在执行前审查，挡住超出请求、指向未识别基础设施、或看起来受恶意内容驱动的动作。显式 ask 规则仍然会提示。设置键是 `permissions.defaultMode: "auto"`。同页没有字符串 `safeguards_classifier`。 | 产品运行时策略。wire 上没有可转换的 Messages 字段。接进来就是策略引擎。https://code.claude.com/docs/en/permission-modes |
| Managed Agents `permission_policy.type = "auto"` | 工具集 `default_config.permission_policy` 或单个工具的 `configs[]`。取值还有 `always_allow`、`always_ask`。`auto` 由服务端对每次调用给出运行、拒绝或暂停待批。事件 `agent.tool_use` / `agent.mcp_tool_use` 带 `evaluated_permission`（`"allow"` / `"ask"` / `"deny"`）和 `evaluation`。`evaluation.type = "auto"` 时，拒绝的 `reason_code` 读到 `"high_risk"`，暂停读到 `"indeterminate"`。beta：`managed-agents-2026-04-01`。适用端点是 `/v1/agents`、`/v1/sessions`、`/v1/environments`。 | 不是三张脸。而且语义是「服务端决定工具能不能跑」。oxa 不执行工具，也不做审批。https://platform.claude.com/docs/en/managed-agents/permission-policies |
| `safeguards_classifier` | 本轮打开的官方页没有这个字段名。Claude Code 文档把审查者叫 classifier。发布说明写 Claude Fable 5 的 safety classifiers 会拒绝请求；那在 Messages 上是已接通的 refusal / `stop_details`，不是新字段。 | 没有可转换的 wire 字段就不进。没读完的协议页见第 2 节，不把「没核完」写成「不存在」。 |
| Codex reviewer / Agents `review` | approvals 页原句：Set the session’s `review` field。`"auto_review"`：Automatically approve or deny supported requests based on the action’s risks and the user’s instructions in the conversation。`"none"`：Automatic review is not applied。省略则为 `"none"`。创建示例是 `client.beta.agents.sessions.create({..., review: "auto_review"})`，路径是 `/v1/agents/sessions`。同一页：Automatic review brings the “Approve for me” functionality of the Codex harness to your agents。Setting `review` alone does not configure sandboxing。Automatic review does not change the environment’s network restrictions。 | 不是 CC / Responses / Messages 的字段。批准或拒绝工具副作用是执行器。Responses create 参数表没有 `review`。https://developers.openai.com/api/docs/guides/agents-api/sessions/approvals |
| Codex Code Review 产品与 app-server | 官方博客把自定义 review 规则放在 Codex 产品上，并提到 app-server 通知 `rawResponseItem/completed` 不应改名。本轮没打开该协议的完整事件表。 | 产品/运行时协议，不是三张脸的响应事件。在事件表读完之前，不把它报成 Responses 流式缺口。https://developers.openai.com/blog/custom-code-review-rules-for-codex |
| Responses WebSocket 传输、Realtime | 已有调研：WebSocket mode 每个 response 的服务端事件复用 Responses 流式模型；连接、`response.create`、`response.steer`、lane 不是 oxa 的事。Realtime 是另一套协议。 | 传输层与第四张脸。见 `docs/research/docs/research/openai-responses-websocket.md`。 |
| HTTP 客户端、鉴权、重试、路由、模型能力表、定价、限流、SDK 便捷属性 | 项目契约已排除。Responses 顶层 `output_text`、SDK 的 `messages.thread()` helper 属于调用方便捷，不是另一套 wire。 | 不进转换层。 |

Messages 的 `tool_choice` 取值 `"auto"` 继续按现有工具选择映射，不要和上面的 auto mode 合并。

### 7. 建议的补充顺序

只排序。不写字节级映射，不把下面任何一步写成已经发布的版本号。

1. **patch。** 只把 Go 已经在报的 Responses signature loss 写进规格，并加一条锁定「今天就是 loss」的向量。不接通不透明槽。
2. **下一次 minor 的第一刀。** `encrypted_content` 的不透明槽（密文不进 loss detail）；`logprobs` / `top_logprobs`（只在两张 OpenAI 脸）；`web_search_call` 的同脸流式。三块互不依赖，可以分开提交。
3. **同一 minor 的第二刀，单独评审。** 把 Anthropic `cache_control` 和 OpenAI `prompt_cache_breakpoint` 接成同一角色，并改掉 `spec/15` §3.2 那句「目标脸没有 cache 表示」。TTL 对不上就 loss。
4. **再往后，单独评审。** 压缩上下文。然后才是五个原生工具角色的调用和结果；每刀一个角色，先同脸回转，日期版本不互映射。
5. **不进 oxa。** auto mode、`safeguards_classifier`、Codex reviewer / Agents `review`、`image.context_compression`、Messages `thread`、Realtime、WebSocket/HTTP 传输、通用未知字段透传。

10-31 清单里标成待定的（shell 对 bash、`reasoning.summary` 对 `thinking.display`、`service_tier`、Apply Patch 对 text editor、`safety_identifier` 对 `metadata.user_id` 等）本轮没有新的一手证据，维持待定，不进上面五步。

## 截至 2026-11-11：适合落地的下一批（对照规格 3.2.0）


**调查日期：** 2026-11-11

**状态：** 调研结论。不改 `spec/`，不改实现，不改向量，不提交 git。不写字节级映射。

对照的是当前 main 的规格 **3.2.0**（IR contract **0.3.0**，`spec/README.md`）。「已支持」只看规格正文；实现只用来核对规格已经写明的丢弃是否真的发生。语言之间谁没跟上规格，不进这份清单。

上一份缺口清单是 `docs/research/docs/research/protocol-gaps.md`，对照的是规格 2.5.1。那份里已经在 2.5.2–3.2.0 接通的，本轮不再当成缺口。

判定沿用上次：只收 wire（请求/响应 JSON、SSE 事件、会改变消息形状的 beta header）。产品模式、CLI、运行时策略、模型能力、定价、限流、HTTP 客户端、鉴权、重试、路由、工具执行、Realtime / Live 传输本身，都不算缺口。一个特性只有在至少一张脸的 wire 上出现，并且转换时会丢信息，才算缺口。两张脸有、第三张没有：缺的那张脸记有序 loss，不造假字段。

### 1. 结论

2026-11-05 之后，官方新增的、值得 oxa 接的 wire 很少。发布说明里的新条目大多是模型行为、企业控制台或另一套 API。三张对话脸上仍值得做的，是上次清单没做完、而且规格今天仍会丢掉的几项。其中会把**已经生成的对话状态**丢掉的，优先于只丢请求开关的。

建议落地的顺序：

1. **Responses 的 `compaction` 项，同脸回转。** 今天请求 `input[]`、响应 `output[]`、流式 `output_item.done` 都把它当未知项丢掉。这是服务端压缩后必须原样带回的检查点。密文不能译到 Anthropic 的 compaction 块上，也不要复用那块「只能出现在 `messages[0].content[0]`」的位置规则。
2. **各脸自己的压缩触发器，先同脸留住。** Anthropic `context_management.edits[].type = "compact_20260112"` 不在 spec/15 §3.3 的白名单里，同脸回转会被整项跳过。Responses 请求上的 `context_management: [{type: "compaction", compact_threshold}]` 规格映射表没有这个名字。两套触发器形状不同，第一刀不要互相折算。
3. **显式缓存断点跨脸。** Anthropic `cache_control` 和 OpenAI `prompt_cache_breakpoint` 都是「这块内容上有一个显式断点」。TTL 词汇没有交集（`"5m"` / `"1h"` 对 `"30m"` / `"12h"`），断点可以对齐，TTL 必须记 loss，不能折算。spec/15 §3.2 那句「目标脸没有 cache 表示」在 2.5.0 之后已经不成立。
4. **`logprobs` / `top_logprobs`，只在两张 OpenAI 脸。** 规格今天写明没有 IR 等价物。范围比上面三项小。
5. **原生工具的调用和结果，单独评审，一次一个角色。** 声明已经按来源不透明回转；`server_tool_use` 和结果块规格明确不做。先做 web search 的同脸历史，不要把带日期的 type 字符串互映射。

不进 oxa：消息线程、`previous_response_id`、`conversation`、`fallbacks`、`image.context_compression`、`access_programs`、Agents / Managed Agents、Realtime、WebSocket 传输。理由在第 6 节。

### 2. 来源

| 读到的页面或文件 | 用来核什么 |
|---|---|
| `spec/README.md`、`spec/CHANGELOG.md` 2.5.2–3.2.0 | 上次清单之后规格已经写了什么 |
| `spec/11` §3、§4、loss catalog；`go/openai/responses/decode.go`、`streamin.go` | 未知 Responses item 的丢弃 |
| `spec/15` §3.2、§3.3、§3.7；`go/anthropic/messages/request_native.go` | 缓存断点与 context edit 白名单 |
| `spec/12` N-AN-22；`spec/16` §1；`spec/20` 对 `server_tool_use` 的行 | compaction 块的位置约束、原生工具声明的边界 |
| `spec/00` §2 | 路由、鉴权、重试不是 oxa 的事 |
| https://developers.openai.com/api/reference/resources/responses/methods/create | Responses create 的 `context_management`、`image.context_compression` |
| https://developers.openai.com/api/docs/guides/compaction | 服务端压缩与 `/responses/compact` 要回放什么 |
| https://developers.openai.com/api/reference/resources/responses/methods/compact | `type: "compaction"` 项的字段；外层对象是 `response.compaction` |
| https://developers.openai.com/api/reference/resources/responses/streaming-events | `response.compaction.compacting` 不携带摘要；密文在 `output_item.done` |
| https://developers.openai.com/api/docs/changelog | 2026-11-02 至 2026-11-05 的 API 变更 |
| https://platform.claude.com/docs/en/release-notes/overview | 2026-10-15 之后的 Messages 变更，读到 2026-11-09 |
| https://platform.claude.com/docs/en/build-with-claude/compaction | 按需压缩与阈值压缩是两条 beta |
| https://platform.claude.com/docs/en/build-with-claude/compaction-threshold | `compact_20260112` 的请求形状 |
| https://platform.claude.com/docs/en/api/beta | `thread`、`fallbacks`、`speed`、`task_budget`、按需 `compaction` 参数 |

没核完，不当成「不存在」：

- Chat Completions create 的逐字段页本轮没有重抓。2026-11 的 OpenAI changelog 没有给 `/v1/chat/completions` 加新的内容字段；上次清单里的顶层参数表仍作 Chat 的基线。
- Anthropic 按需压缩页（`compaction-on-demand`）没有逐字段重读。按需请求参数以 beta Messages schema 里出现的顶层 `compaction`（`type: "summarize"`，可选 `instructions`）和发布说明 2026-09-14 的句子为准。
- Responses 流式事件页对 compaction 项的摘录，输入侧字段是 `encrypted_content`、`type`、`id`；compact 端点返回侧另有可选 `created_by`。两处是否还有未摘出的字段，本轮不发明。
- 原生工具结果块（`web_search_tool_result`、`bash_code_execution_tool_result`、advisor 结果）的当前字段表没有重开。第 5 节只沿用 spec/16 已经写明的边界。

### 3. 2.5.2 之后已接通，本轮不再列为缺口

| 项 | 规格现在怎么处理 |
|---|---|
| Thinking `signature` 编到 Responses | 2.5.2 写进 N-R-13 与 spec/20 §11.2。三条固定 detail，不放进 `encrypted_content`。 |
| 推理回放密文 | 2.5.2 的 `EncryptedContentBlock`。Responses 同脸回转，包括流式挂到未关闭的 reasoning 项。CC 与 Anthropic 各一条 `unsupported-semantic`，detail 不含密文。不译成 `redacted_thinking`。 |
| `web_search_call` 同脸流式 | 2.5.2。`output_item.done` 发出与非流式相同的块。进度事件（`.in_progress`、`.searching`、`.completed`）仍是整项 `unsupported-semantic`，不改状态。跨脸仍省略。 |
| `tool_reference` | 2.5.3。Anthropic 同脸回转；CC 与 Responses 整块 `unsupported-semantic`。 |
| 对话中途工具变更与 Anthropic compaction **块** | 3.0.0。`CompactionBlock` 只允许作为 `messages[0].content[0]`，同脸原样回写。编到 CC / Responses 是 `unsupported-semantic`，detail 为 `Anthropic compaction block cannot be represented on the target face`。 |
| 控制面矩阵 | 3.2.0 的 spec/21。不新增 IR、不新增 loss reason。本轮不把它当成未做的协议缺口。 |

进度事件仍丢，是有意的：官方流式页写 `response.compaction.compacting` 也不携带摘要、不改输出项。web search 的进度事件维持现状，不单独立项。

### 4. 值得落地

#### 4.1 Responses `compaction` 项（同脸，先做）

官方项：

- `type` 恒为 `"compaction"`。
- `encrypted_content` 为字符串，是压缩摘要的密文，不供人读。
- `id` 可选。compact 端点的返回项上还有可选 `created_by`。
- 服务端压缩由请求里的 `context_management` 触发；独立端点是 `POST /responses/compact`，返回对象的 `object` 是 `"response.compaction"`，不是普通 `"response"`。下一次 `/responses` 必须把返回的 `output` 原样放进 `input`，不能只留这一项（独立端点的输出里还可以有保留下来的 message）。

oxa 今天：

- 规格列举的 input 项类型没有 `compaction`。未知 `input[].type` 是一条 `unsupported-semantic`（spec/11 §3 与 loss catalog）。
- 响应 `output[]` 的在册类型是 message、`function_call`、`reasoning`、`web_search_call`。Go 对未知输出项走 default：`unsupported-semantic`，detail `Responses output item type %q has no IR equivalent`（`go/openai/responses/decode.go`）。
- 流式未知输出项同样是 `unsupported-semantic`，detail `Responses streaming output item type %q is not decoded`（`go/openai/responses/streamin.go`）。

所以一条已经压过的 Responses 历史，只要经过 oxa 再送回去，检查点就没了。这是转换层会破坏官方要求回放的状态，不是「多一个请求开关」。

做法上的约束：

- 同脸：不透明搬运 `encrypted_content`，不解码，不写入 loss detail。`id` 与 `created_by` 若出现，同脸保留；本轮没在输入 schema 里见到 `created_by` 时，不要为了对称去造。
- 不要复用 Anthropic `CompactionBlock` 的位置规则。那个块只能是 `messages[0]` 的第一块（N-AN-22）。Responses 的 compaction 项可以跟在保留下来的 user message 后面。硬套会把合法历史判成结构错误。
- 跨脸：一条 `unsupported-semantic`，不把密文写进 Anthropic `encrypted_content`，也不把 Anthropic 的可读 `content` 合成 OpenAI 密文。两边的密文都是本提供方的回放状态，另一家服务器不会认。
- 流式：只在 `output_item.done` 上取最终密文。`response.compaction.compacting` 按 web search 进度事件的方式记一条 loss，不发内容增量。
- `POST /responses/compact` 这个端点本身不进 oxa。oxa 不发 HTTP。要接的是出现在 `input[]` / `output[]` 里的项。调用方若把 `object: "response.compaction"` 整包当成普通 response 来解码，外层信封差在哪，本轮没有逐字段对过，不在这一刀里承诺。

来源：compact 方法参考、compaction 指南、streaming events、spec/11、spec/12 N-AN-22、Go decoder。

#### 4.2 压缩触发器（同脸留住，先不跨脸折算）

这是三件不同的 wire，上次清单把它们收成「压缩上下文」一个角色。本轮把形状核清之后，第一刀应该拆开。

| Wire | 脸 | 规格今天 | 建议 |
|---|---|---|---|
| `context_management.edits[]` 里 `type: "compact_20260112"`，`trigger: {type: "input_tokens", value}`，可选 `pause_after_compaction`。beta `compact-2026-01-12`。 | Messages | spec/15 §3.3 只认 `clear_tool_uses_20250919` 与 `clear_thinking_20251015`。未知 edit type 整项 `unsupported-semantic`，不进 native。Go 的 default 分支 detail 为 `unsupported context edit type %q`，且不放进保留的 edits（`request_native.go`）。同脸回转会丢掉阈值压缩。 | 把这个 edit type 加入白名单，同脸原样回转。`pause_after_compaction` 是它的字段，不要丢了再套默认。 |
| 顶层 `compaction`：`type: "summarize"`，可选 `instructions`。beta `compact-2026-09-04`。请求的是「现在就总结，响应里只放 compaction 块」。 | Messages | 请求映射表没有这个名字。未知顶层字段按 spec/02 报 `unmapped-field` 并丢掉。响应里的 compaction **块** 3.0.0 已经回转。 | 请求参数同脸 native 保留。没有这个参数，网关会把一次压缩请求变成一次普通补全。 |
| `context_management: [{type: "compaction", compact_threshold}]`。`compact_threshold` 最小 1000。reference 未标 beta。 | Responses | spec/11 映射表没有 `context_management`。 | 同脸 native 保留。不要映射成 Anthropic 的 edit。 |

明确不要在第一刀做的折算：

- `clear_tool_uses_*` / `clear_thinking_*` 不是压缩。Responses 没有同名落点，继续记 loss。
- Anthropic 的 token 触发器和 Responses 的 `compact_threshold` 都是「超过 N 个 token 就压缩」，但暂停、回放位置、beta 都不同。要收成同一个 IR 角色，单独评审；在那之前跨脸记 loss，不合成另一家的触发器。
- 按需 `compaction.instructions` 是替换默认总结提示词的字符串。Responses 的触发器没有这个字段。不能把提示词塞进 `compact_threshold`。

来源：compaction 总览、compaction-threshold 请求体、beta Messages schema、Responses create reference、spec/15 §3.3、spec/11 §3。

#### 4.3 显式缓存断点（跨脸，TTL 不对齐）

两边现在都有「在这块内容上放一个显式断点」：

- Anthropic `cache_control`：`type` 必须是 `"ephemeral"`，`ttl` 只允许 `"5m"` 与 `"1h"`（spec/15 §3.2）。
- OpenAI `prompt_cache_breakpoint`：对象，`mode` 只允许 `"explicit"`，`ttl` 只允许 `"30m"` 与 `"12h"`（spec/15 §3.7）。宿主是请求侧的 text / image / document / system 块。

没有任何一个 TTL 值两边都能写。所以可共享的角色只是「此处有显式断点」。TTL、Anthropic 的 `type`、OpenAI 的 `mode` 跨脸都记 loss，不把 `"1h"` 折成 `"12h"` 或 `"30m"`。

对不上、继续记 loss 的部分：

- Anthropic 打在工具声明、顶层请求、以及 OpenAI 断点宿主名单之外的块上的 `cache_control`。
- OpenAI 的 `prompt_cache_key` 和 `prompt_cache_options`（请求级，`ttl` 只允许 `"30m"`）。它们不是断点位置。2.5.0 已经在两张 OpenAI 脸之间回转，编到 Anthropic 继续 `unmapped-field`。

spec/15 §3.2 与 §4 仍写：编到 CC / Responses 时 detail 为 `anthropic-native cache breakpoint; the target face has no cache_control representation`。这句话在 2.5.0 引入 `prompt_cache_breakpoint` 之后是错的。行为上的 loss 还在，因为两个注解没有接成同一个角色。改这句话要和映射一起做，不要单独改 detail：spec/21 §8 禁止调用方解析 detail，但改契约句子仍应跟向量一起落地。

这是行为变更（今天丢失的断点，明天会出现在另一张脸上），按 minor，并在 changelog 里写迁移说明。

来源：spec/15 §3.2、§3.7、§4；上次清单第 4 节已指出这句话过时，3.2.0 仍未改。

#### 4.4 `logprobs` / `top_logprobs`（OpenAI 家族）

spec/10 请求表写明这两项是 `unmapped-field`，loss catalog 的理由是 log-probability sampling 没有 IR 等价物。Responses create 另有 `top_logprobs`；未点名的字段按 spec/02 报损。compact 参考页的示例里，`output_text` 可以带 `logprobs` 数组（`token`、`bytes`、`logprob`、`top_logprobs`）。本轮没有把 Chat 与 Responses 的响应侧 schema 逐字段对完，所以这一刀的范围应先定成：两张 OpenAI 脸的请求开关，加上已经在参考示例里出现的响应数组；Anthropic 记 loss。不要改文本块的必填形状，不要为了 logprobs 解析文本。

优先级低于 4.1–4.3。它不破坏多轮回放。

#### 4.5 原生工具的调用和结果（单独评审）

spec/16 只覆盖带 `name`（或 Responses 的 `server_label` / 已知内置 type）的 `tools[]` 声明。原文写明：不新增 `server_tool_use`、`advisor_tool_result`、响应、流式或历史映射；无 `name` 的 toolset 不在范围内。spec/20 对 Anthropic `server_tool_use` 与 provider-hosted tool 是一条 `unsupported-semantic`，子事件被吸收。

声明侧因此已经能跟上带日期的新 type：`web_search_20260209`、`code_execution_20260521` 这类只要仍是带 `name` 的声明，就在 `definition` 里原样回转，不需要为每个日期加白名单（N-NT-2）。缺的是调用和结果。`web_search_call` 是唯一已经单开的结果块，而且规格禁止把它改写成 `server_tool_use`。

建议仍是一次一个角色，先同脸：

- 第一角色是 web search 的历史。Responses 已有 `WebSearchCallBlock`。Anthropic 侧是另一套块，不要合成。
- `computer_toolset_20260801` 若声明里没有 `name`，继续落在 spec/16 的排除项里，不要为了 Fable 5.2 的 400 行为去加模型能力表。spec/00 禁止模型知识；2026-11-09 的发布说明是服务器按模型拒绝旧工具，不是新的消息形状。
- Advisor 的结果块维持 spec/16 的排除，直到单独评审。2026-11-09 只是收紧了 advisor 的 `model` 配对，没有新的结果字段。

### 5. 同脸 native 保留，但不进前几刀

这些字段官方有，规格映射表没有，同脸回转会按未知字段丢掉。它们没有第二张脸的落点，也不是回放状态。做成 native annotation（与 `top_k` 同一模式）即可，不要造另一张脸的字段。

| 字段 | 脸 | beta | 为什么靠后 |
|---|---|---|---|
| `speed`: `"standard"` \| `"fast"` | Messages | 当前模型（含 2026-11-09 的 Fable 5.2）不需要 beta header。Opus 4.8 的 fast 将于 2026-11-30 移除，那是服务器行为。 | 生成速度，不是内容。上次清单已标成单脸。 |
| `output_config.task_budget` | Messages | `task-budgets-2026-03-13` | 给模型看的 token 预算。beta schema 写 `total` 最小 1024；另一份指南写最小 20000。本轮不裁定哪个是服务器真正执行的下限。 |
| `messages[].clear_at`、消息级 `output_config` | Messages | `clear_at` 对应 `mid-conversation-system-clear-at-2026-08-21`；消息级 effort 对应 `mid-conversation-output-config-2026-07-01` | 规格已经点名并记 `unmapped-field`（N-AN-22）。补的是存储，不是发现。 |
| `moderation`、`service_tier`、`safety_identifier` | CC 与 Responses | reference 未标 | 上次清单已列为低于写明 loss 的项。本轮没有新的跨脸角色。 |

`reasoning` 上除 `effort` 以外的属性（含 summary 偏好）仍按 N-R-13 记 `unmapped-field`。它和 `thinking.display` 是不是同一角色，上次标成待定。本轮没有新的一手证据，不推翻。

### 6. 明确不做

| 项 | 它是什么 | 为什么不进 |
|---|---|---|
| Messages `thread` | `{"type":"create"}` 或 `{"type":"continue","previous_message_id"}`。beta `message-threads-2026-08-12`。2026-11-02 发布。后续请求只送新消息，线程在最后一次请求 5 分钟后过期。 | 服务端会话续接，同类于 Responses 的 `previous_response_id`。续接失败时重放全文是调用方的事。 |
| Responses `conversation`、`previous_response_id` | 服务端把历史接到这次请求上。 | 同上。不是可搬运的消息内容。 |
| `fallbacks` | beta `server-side-fallback-2026-07-01`。被安全策略拒绝时按顺序换模型；`"default"` 用服务器推荐的替身。 | 换模型重试是路由。spec/00 §2 禁止 failover。已接通的是 `stop_reason: refusal` 与 `stop_details`，不是这条重试链。 |
| `image.context_compression` | Responses 请求 `image.context_compression`：`"auto"` \| `"enabled"` \| `"disabled"`。响应里只回 `"enabled"` \| `"disabled"`。 | 图像压缩策略，不是可搬运的图像字节。上次已列为单脸。 |
| `access_programs` | Responses create 的顶层对象，选择组织被授权使用的访问程序。 | 授权范围，不是消息语义。不进转换层，也不在本文展开其子字段。 |
| 2026-11-09 的 preserved thinking | 改写更早的 `system`、`tools` 或消息后再回放 Fable / Mythos 5.2 的 thinking 块，服务器回 400。换模型时服务器丢掉这些块。 | 服务器对回放的约束。oxa 已经原样搬运 thinking 块。不新增字段，也不要在转换层替调用方改写历史。 |
| Agents API、Managed Agents、Realtime、Live、Images、WebSocket | 另一套端点或传输。OpenAI 2026-11-02 至 11-05 的 changelog 是 Live SIP、图像模型和 GPT-6-Cyber，不是这三张脸的新内容字段。 | 项目契约已排除。模型名走 modelmap 的恒等透传，不加能力表。 |
| Claude Code auto mode、Codex reviewer | 上次清单已排除。本轮发布说明没有把它们做成 Messages 或 Responses 的字段。 | 权限策略与审批执行。 |

### 7. 建议的提交切分

只排序。每刀仍走规格 → 向量 → 实现。不写字节级映射，不预支版本号。

1. Responses `compaction` 项的同脸回转（请求、响应、`output_item.done`）。新 IR 变体，五语言一起。不碰 Anthropic `CompactionBlock` 的位置规则。
2. Anthropic `compact_20260112` 加入 spec/15 白名单。与第 1 刀分开：一张脸的触发器，另一张脸的历史项。
3. Responses `context_management` 数组的同脸 native 保留。不映射到第 2 刀。
4. 按需压缩的顶层 `compaction` 参数，同脸 native 保留。响应块已经有了，这一刀只补请求。
5. 缓存断点跨脸。TTL 不折算。同时改掉 spec/15 §3.2 那句过时的 detail。这是行为变更。
6. `logprobs` / `top_logprobs`。先把响应侧 schema 对完再写规格。
7. web search 调用/结果的同脸历史。跨脸仍记 loss。Advisor、无 name 的 toolset、computer 的模型配对不进这一刀。

`speed`、`task_budget`、`clear_at`、消息级 `output_config` 可以插在任意两刀之间，每项一个 commit。它们不阻塞上面七步。
