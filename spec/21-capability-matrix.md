# 21 — Control-Plane Fidelity Matrix（控制面保真度矩阵）

Status: normative (since 3.2.0). 扩展 [02](02-loss-policy.md)、[10](10-mapping-openai-chat-completions.md)、[11](11-mapping-openai-responses.md)、[12](12-mapping-anthropic-messages.md)、[20](20-streaming-semantics.md)；不引入新 IR 结构、新 loss reason 或新转换行为。

## 1. 目的与范围

一部分调用方把同一组协议面用于「控制面」流量：请求携带特权指令、结构化输出契约、工具选择与输出预算，客户端自行解析响应流并据此执行策略。控制面请求在协议层面**就是普通请求**——oxa 不设 control-plane 专用机制、不识别客户端、不参与路由或授权决策。

本文档的职责是把已有的、分散在 spec/10、11、12、15、18、20 中的映射规则，对一组 vendor-neutral 的控制面语义给出一份权威的 **4×4 跨面定级矩阵**、一条流生命周期契约摘要、以及 loss 契约的稳定性承诺，使网关可以在不解析自由文本 detail 的前提下做出确定性的放行/降级/拒绝决策。

**定级基准（normative）**：矩阵按**规范期望**定级——每格的等级与 loss 锚点由 spec/10、11、12、15、20 的映射规则决定。实现行为与矩阵不符属于实现缺陷，MUST 以修实现或修向量的方式消除，MUST NOT 通过改矩阵迁就实现现状。定级的语义细节一律回指各映射文档；本文档不复制它们的正文。

矩阵覆盖 Chat Completions（CC）、Responses（RE）、Anthropic Messages（AN）、Google Gemini（GM）四个对话面。Jev 面（[17](17-systemone-jev.md)）是评估协议投影，不在本矩阵范围内。非流响应矩阵与流生命周期契约同样适用于 Jev 的适用部分，见 spec/17。

**非目标**：识别任何客户端或产品、检查提示词或会话标识、选择模型或提供方、实现路由/回退/限流、判定工具动作安全性、合成任何 verdict。这些是网关或客户端的职责；oxa 提供的是本矩阵所述的协议保真度。

音频输入的来源、工具结果和跨面报损规则见 [19](19-audio-input.md)；它不是本控制面矩阵中的无条件 P 项，依格式和文件引用来源决定能否映射。Interactions 的请求音频仅在显式输入音频选项启用时可用，见 §4.1 的显式输入音频检查。

## 2. 定级词汇

每个「语义 × 方向」格标注以下之一：

- **P（preserved）**：目标面存在语义等价的表示，转换零语义损失（0 loss 或仅有 spec 规定的 native 回转省略）。
- **D（degraded）**：目标面存在尽力表示，但 MUST 产生确定性 loss；格标注锚点为 `reason | path | field`。
- **U（unsupported）**：语义不可表示。转换 MUST 省略该语义并产生显式 `unsupported-semantic` loss；调用方可确定性映射到请求侧 4xx。MUST NOT 静默丢弃，MUST NOT 合成替代。
- **R（envelope-regenerated）**：该语义属于传输信封（ID、索引、chunk 编号），跨面重建且**不承诺保真**；它是传输事实而非协议语义，不参与 P/D/U 定级。

D 与 U 的区别是契约性区别：D 允许请求继续（调用方决定是否接受降级），U 表示目标面无法承载该语义（调用方通常应拒绝或改道）。两者的判定只依据本矩阵与回指规则，不依据 loss 的 `detail` 文本。

## 3. 控制面语义清单

| # | 语义 | IR 承载 | CC wire | RE wire | AN wire | GM wire | 权威规则 |
|---|------|---------|---------|---------|---------|---------|----------|
| 1 | privileged instruction | `System[]`（`SystemBlock.Role`: system/developer tier） | `system` / `developer` 消息 | `instructions` / developer item | 顶层 `system` | spec/01 §3.2；N-R-5；N-AN-* |
| 2 | 结构化输出 | `Params.ResponseFormat` | `response_format`（嵌套 `json_schema`） | `text.format`（扁平） | `output_config.format` | 默认原样携带；严格入口下按 [23](24-schema-dialect-compatibility.md) 定级。N-CC-13；N-R-14；N-AN-12 |
| 3 | 强制工具选择（具名） | `ToolChoice{Mode:"tool", Name}` | `tool_choice` 具名对象 | `tool_choice` 具名对象 | `tool_choice.type:"tool"` | N-CC-7；N-R-9；N-AN-6 |
| 4 | 禁用工具（`none`） | `ToolChoice{Mode:"none"}` | `tool_choice:"none"` | `tool_choice:"none"` | `tool_choice.type:"none"` | N-CC-7；N-R-9；N-AN-6 |
| 5 | 工具循环历史 | `ToolUseBlock` + `ToolResultBlock` | assistant `tool_calls` + `role:"tool"` | `function_call` / `function_call_output` 项 | `tool_use` / `tool_result` 块 | N-CC-*；N-R-5；N-AN-* |
| 6 | 输出预算 | `Params.MaxOutputTokens` | `max_tokens` / `max_completion_tokens` | `max_output_tokens` | `max_tokens` | N-CC-*；N-R-*；N-AN-*；N-NAT-2 |
| 7 | 响应正文文本 | `TextBlock` | message `content` | `output_text` | `text` 块 | 各面映射 |
| 8 | 停止原因 | `Response.StopReason` + `StopSequence` | `finish_reason` | `status` | `stop_reason` / `stop_sequence` | 各面映射；N-S-1 |
| 9 | usage | `Response.Usage` | usage chunk / 非流 usage | `response.completed` usage | `message_delta` usage / 非流 usage | spec/20 §2.2 |
| 10 | 流终端类型 | `MessageDelta` + `MessageDone` | `finish_reason` chunk（usage-only 尾块 MAY 跟随） | `response.completed` / `.incomplete` / `.failed` | `message_delta` → `message_stop` | N-S-1；N-S-5/6/7 |
| — | 响应关联标识 | （传输信封） | chunk `id` / `index` | response/item `id` | `message_start` `id` / block `index` | spec/20 §2.3 |

语义 1–6 为请求侧，7–10 为响应侧；第 10 行（响应关联标识）不设 IR 语义，只有传输信封表示。

## 4. 请求转换矩阵（4×4）

方向记号：`R→C` 表示 Responses 源 → Chat Completions 目标。列顺序固定：R→R、R→A、R→C、A→R、A→C、A→A、C→R、C→A、C→C。

| 语义 | R→R | R→A | R→C | A→R | A→C | A→A | C→R | C→A | C→C |
|------|-----|-----|-----|-----|-----|-----|-----|-----|-----|
| privileged instruction | P | P | P | P | P | P | P | D¹ | P |
| 结构化输出 | P | D² | P | U³ | U³ | P | P | D² | P |
| 强制工具选择（具名） | P | P | P | P | P | P | P | P | P |
| 禁用工具（`none`） | P | P | P | P | P | P | P | P | P |
| 工具循环历史 | P | P | P | P | P | P | P | P | P |
| 输出预算 | P | P | P | P | P | P | P | P | P |

降级与不支持格的 loss 锚点（每格一条语义 omission 一条 loss，spec/02 §6）：

- **¹ C→A privileged instruction**：`degraded | system[i].role | role`（Chat `developer` 消息降为 Anthropic system 内容；Anthropic 无 developer tier。detail 固定提及 "Anthropic has no developer role"）。i 为该指令块在 `System[]` 中的下标。
- **² R→A 与 C→A 结构化输出**：`unmapped-field | params.response_format.name | name` 与 `unmapped-field | params.response_format.strict | strict`（N-AN-12：Anthropic 只承载 schema；若源带 description 再加一条 `params.response_format.description`）。
- **³ A→R 与 A→C 结构化输出**：默认编码下 `unsupported-semantic | params.response_format | name`，整个 format 省略，MUST NOT 合成 name（N-R-14 / N-CC-13）。这是本矩阵唯一的 unsupported 格。严格入口下按 [23](24-schema-dialect-compatibility.md) 定级：调用方给出的后备名可以写出该 format，无法验证的关键字则拒绝整份请求。

其余格为 P 的依据：N-CC-7 / N-R-9 / N-AN-6 的工具选择 1:1 映射、工具循环与预算的 1:1 映射（`max_completion_tokens` 经 N-NAT-2 native 保留）、 privileged instruction 的 system/developer tier 映射（spec/01 §3.2）。

未知字段与未知枚举值始终按 spec/02 报 `unmapped-field` / `unmapped-value`，与上表「已知但不可表示」的语义区别开：前者是输入审计，后者是能力定级。

**终态（停止原因）补充**：默认入口维持各行现有的 StopReason 投影；显式终态入口按目标面的已确认能力写出，不能确认等价时按 spec/02 §4.2 记一条 `response.status` 诊断且不写原生终态。

| 终态类别 | Responses | Interactions | Chat Completions | Anthropic Messages | Gemini |
|---|---|---|---|---|---|
| `completed` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `requires_action` | ✅¹ | ✅¹ | ✅¹ | ✅¹ | ✅¹ |
| `incomplete` | 条件支持² | ✅ | 拒绝 | 拒绝 | 拒绝 |
| `failed` | ✅ | ✅ | 拒绝 | 拒绝 | 拒绝 |
| `cancelled` | 拒绝 | ✅ | 拒绝 | 拒绝 | 拒绝 |
| `budget_exceeded` | 拒绝 | ✅³ | 拒绝 | 拒绝 | 拒绝 |
| `refusal` | ✅ | 拒绝 | ✅ | ✅ | ✅ |

¹ 目标必须保留至少一个调用块；一个都保留不了时返回一条 `response.status` loss 且不写原生终态，源 IR 完全没有调用块则是结构错误。Responses 保留普通、custom 与 apply_patch 调用；Chat Completions 与 Anthropic Messages 保留普通与 custom 调用；Gemini 只保留普通函数调用；Interactions 只保留 `function_call` step。

² 只接受 `max_output_tokens` 与 `content_filter` 两个 `Native` 原因；其他 `incomplete` 原因不可编码。

³ Interactions 仍解码旧的 `budget_exceeded` 状态 token；编码时因 `BUDGET_EXCEEDED` 已弃用而写 `incomplete`。

Gemini 流式只接受 `text`、`thinking` 与普通 `tool_use` 块；custom 或 apply_patch 块在流式是结构错误。因此「调用全部被丢弃 → 终态拒绝」只适用于 Gemini 非流式；流式在出现这些块时即停止。

来源端目前只有 Responses 与 Interactions 提供解码伴随数据；Chat Completions、Anthropic Messages、Gemini 只提供显式编码入口。默认入口既不返回也不读取伴随数据。本阶段已有 Go、TypeScript、Rust、Python 与 C++ 实现。

### 4.1 Gemini 扩展列（规范 3.4.0）

三个对话面之间的 3×3 子矩阵保持上表不变；Gemini 相关方向单列如下，与上表共同构成 4×4。列顺序：G→R、G→A、G→C、R→G、A→G、C→G、G→G。

| 语义 | G→R | G→A | G→C | R→G | A→G | C→G | G→G |
|------|-----|-----|-----|-----|-----|-----|-----|
| privileged instruction | P | P | P | D¹ | D¹ | D¹ | P |
| 结构化输出 | P² | P² | P² | P² | P² | P² | P |
| 强制工具选择（具名） | P | P | P | P | P | P | P |
| 禁用工具（`none`） | P | P | P | P | P | P | P |
| 工具循环历史 | R | R | R | P | P | P | R |
| 输出预算 | P | P | P | P | P | P | P |
| part 级推理签名 | D³ | D³ | P/D³ | D⁴ | D⁴ | P/D⁴ | P |
| `source: google` native tool | U⁵ | U⁵ | U⁵ | U⁵ | U⁵ | U⁵ | P |
| `safetySettings` | U⁶ | U⁶ | U⁶ | — | — | — | P |
| `topK` / thinking native kinds | D/U⁷ | P/D⁷ | U⁷ | — | — | — | P |

- **¹ R/A/C→G privileged instruction**：developer 层级 system block 在目标面无对应层级，`degraded | system[i] | role`（N-GM-21，L14）。
- **² 结构化输出**：两套 schema 方言原样携带、不翻译，因此定级为 P；方言被上游拒绝的风险是已记录的盲区（research R2），不属于 loss。
- **³ G→R/A/C 签名**：`unmapped-field | <block path>.signature | signature`（Wave 0a 规则），块其余部分正常转换。自 3.7.0 起 G→C：默认仍为 D³（与 G→R/G→A 一致）；仅当调用方启用 Gemini 兼容输出（`gemini_compat_output`）时 `tool_use` 块签名经 `extra_content.google.thought_signature` 保留（P，N-CC-18），`text` 块签名仍 D。G→G 零损。
- **⁴ R/A/C→G 签名**：带签名的块原样写回；无签名的 function-call 历史 `degraded | messages[i].content[j] | signature`（N-GM-27，L17）。自 3.7.0 起 C→G：Chat 工具调用签名经 `extra_content.google.thought_signature` 解码后写入 Part 的 `thoughtSignature`（与 `functionCall` 同级，P，N-CC-18）；无签名的 Chat function-call 历史仍 D。
- **⁵ native tool**：跨面整项省略，`unsupported-semantic | tools[i] | type`，detail 为 N-NT-3 原文（L15）。
- **⁶ safetySettings**：`unsupported-semantic | native[i] | safety_settings`（L26）。
- **⁷ topK/thinking kinds**：`topK` 到 AN 为 P，到 CC/RE 为 U（`unmapped-field`，L29）；`thinking_budget` 为 D/U（L19/L20），`thinking_include_thoughts` 为 U（`unmapped-field`，L28），`thinking_level` 已投影为 P。

### 显式签名来源检查（Go 参考实现；TypeScript、Rust、Python 与 C++ 已对齐）

以上各格仍描述默认路径。显式响应解码和流式收集提供块级来源，调用方将绑定移动到请求位置。仅下表列出的目标宿主支持受控回放（spec/01 §3.10）。解码批次是事务性的：批次中途失败不提交缓冲状态，失败批次里记录的签名既不进入 IR 事件，也不发布绑定（spec/20 §2.6）。

| 来源 | 目标请求 | 已验证子集 |
|---|---|---|
| GenerateContent | GenerateContent | text、thinking、tool_use，含经受控 Chat 兼容流返回的函数调用 |
| GenerateContent | Chat Completions | 仅开启 `gemini_compat_output` 的 tool_use |
| Anthropic | Anthropic | thinking |
| Interactions | Interactions | thought，流式 text 和 function_call 的签名在请求侧无宿主 |

Chat 扩展没有原生来源证明。受控通道须由调用方声明来源或携带留存的绑定。异源、未核验或失效的签名按块省略并报损（spec/02 §4.3），包括两个 Google 协议之间的转换。

### 显式输入音频检查（spec/19 N-AUD-5；Go 参考实现；TypeScript、Rust、Python 与 C++ 已对齐）

Interactions 的请求音频仅在调用方启用 `input_audio` 选项时映射（Go `WithInputAudio`、TypeScript `inputAudio`、Rust `Config::input_audio`、Python `input_audio`、C++ `Options::input_audio`；向量 tag `input-audio`）。默认入口保留原 `unsupported-semantic` loss，不进入 IR。启用后只映射请求 user 内容中的 inline `audio`（`data` 与 `audio/*` `mime_type`，值原样保留）；URI 引用、非 user 位置和 IR reference 仍报损。

| 来源 | 目标请求 | 已验证子集 |
|---|---|---|
| Interactions inline audio | Interactions | user 内容 inline `audio/*`；URI 报损 |
| Interactions inline audio | Gemini | 任意 `audio/*` inline，经 IR 保留 MIME 与数据 |
| Gemini inline audio | Interactions | 仅 inline；`fileData` reference 报损 |
| Interactions inline audio | Chat Completions | 仅 wav/mp3 别名；其他 MIME 报损 |
| Chat Completions inline audio | Interactions | wav/mp3 映射为 `audio/wav` / `audio/mpeg` |
| Interactions inline audio | Responses | inline 映射为 data URL（N-AUD-2） |
| Responses inline audio | Interactions | 嵌套或 data URL inline；`file_id` reference 报损 |
| Interactions audio | Anthropic | 无音频输入块，报损（N-AUD-4） |

## 5. 响应转换矩阵（4×4）

| 语义 | R→R | R→A | R→C | A→R | A→C | A→A | C→R | C→A | C→C |
|------|-----|-----|-----|-----|-----|-----|-----|-----|-----|
| 响应正文文本 | P | P | P | P | P | P | P | P | P |
| 工具调用 | P | P | P | P | P | P | P | P | P |
| 停止原因 | P | P | P | P | P | P | P | P | P |
| usage | P | P | P | P | P | P | P | P | P |
| 响应关联标识 | R | R | R | R | R | R | R | R | R |

响应侧三面映射为 1:1（各映射文档）；refusal、thinking、citations、web_search_call、Apply Patch 等扩展语义不在控制面清单内，其定级回指 spec/11、12、13、14、16、20 的对应规则与 loss catalog。R 格的含义见 §2：ID 与索引由目标面重建，内容语义不受影响。自 4.2.0 起，Responses reasoning content（`ThinkingBlock.Kind: "reasoning_text"`）、message item `Phase` 与 cache-write usage 在 R→R 为 P；Chat Completions 映射 `cache_write_tokens` 1:1，其余无对应字段的目标面/成员按 spec/11 N-R-13 / N-R-13a / N-R-13b 报 `unmapped-field`（块级 `phase`/`kind` 或 usage detail 成员），不得静默丢弃。Jev 对 `ThinkingBlock` 仍按整块 `unsupported-semantic`、对 `input_tokens_details` 按整对象 `unmapped-field` 省略（spec/17）。

### 5.1 Gemini 扩展列（规范 3.4.0）

| 语义 | G→R | G→A | G→C | R→G | A→G | C→G | G→G |
|------|-----|-----|-----|-----|-----|-----|-----|
| 响应正文文本 | P | P | P | P | P | P | P |
| 工具调用 | P | P | P | P | P | P | P |
| 停止原因 | D¹ | D¹ | D¹ | P | P | P | P |
| usage | P² | P² | P² | P² | P² | P² | P |
| 响应关联标识 | R | R | R | R | R | R | R |
| grounding 网页引用（显式引用入口） | P⁶ | — | P⁶ | — | — | — | — |
| part 级推理签名 | D³ | D³ | D³/P³ | — | — | P | P |
| 额外候选 | U⁴ | U⁴ | U⁴ | — | — | — | — |
| 被拦提示（无候选） | D⁵ | D⁵ | D⁵ | — | — | — | P |

- **¹ G→R/A/C 停止原因**：过滤类 `finishReason` 在解码时已降级为 `refusal`，`degraded | candidates[0].finishReason | finishReason`（L11）；`OTHER` 及其余为 `unmapped-value`（L12）。
- **² usage**：G 的 `candidatesTokenCount` 不含思考 token，解码时与 `thoughtsTokenCount` 相加，`output_tokens` 语义与其他面一致（N-GM-34）。
- **³ 签名**：响应块上的签名默认在非 G 目标面省略，`unmapped-field`（L3 同源规则）；G→C 例外：`tool_use` 块签名在启用 Gemini 兼容输出（`gemini_compat_output`）时经 `extra_content.google.thought_signature` 保留（P，N-CC-18），`text` 块签名仍省略；C→G：Chat 工具调用的签名写回 Part 的 `thoughtSignature`（与 `functionCall` 同级，P，N-CC-18）。
- **⁴ 额外候选**：解码即省略，`unsupported-semantic | candidates[i] | type`（L7）。
- **⁵ 被拦提示**：`refusal` + `degraded | promptFeedback.blockReason | blockReason`（L9）。反向 R/A/C→G 的 `RefusalBlock` 渲染为文本并 `degraded`（L22）。
- **⁶ grounding 网页引用**：仅显式引用入口提供。默认 Gemini 响应解码对 `citationMetadata`/`groundingMetadata` 保持 N-GM-17 的整项 `unmapped-field`；显式解码返回带可验证文本范围的 `WebCitation` 非文档伴随数据，显式 Responses 编码把它渲染为 output_text 的扁平 `url_citation` 注释，显式 Chat Completions 编码把它渲染为 `message.annotations[].url_citation` 嵌套注释（N-GM-63–65、N-R-25、N-CC-19、N-S-13）。其他目标面没有显式投影入口。

## 6. 流生命周期契约

流语义的完整规范在 [spec/20](20-streaming-semantics.md)；本节只声明跨面消费方依赖的契约要点：

1. **终端观察表**：CC 的 `finish_reason`（usage-only 尾块 MAY 跟随）、RE 的 `response.completed` / `.incomplete` / `.failed`、AN 的 `message_delta` → `message_stop`、GM 的保留候选 `finishReason`（N-S-1、N-S-12）。
2. **禁假终端**：解码器 MUST NOT 在原生生机缺失时虚构 stop reason、usage 或终端事件（N-S-1）；上游流在部分文本交付后失败时，不存在任何产生成功终端的路径。
3. **增量保真**：文本 delta 保序、工具参数分片按遭遇顺序拼接等价（INV-5/INV-6；N-S-9 等价规则；M7 工具参数聚合 N-S-10）。
4. **信封重建**：目标面的 chunk/item ID 与索引由编码器重建（spec/20 §2.3 允许合成），**不承诺跨面 round-trip 保真**；调用方 MUST NOT 假设跨面流保持传输标识恒等。同面 round-trip 的信封保真由各面向量锁定。
5. **usage 保留**：流式 usage 经 IR 语义保留（spec/20 §2.2、各面 profile）。

## 7. `stream` 请求标志的传输语义

请求体中的 `stream` 标志是**调用方的传输意图**，不是协议负载语义：

- **CC**：自 2.4.10 起作为 `Request.Native`（`kind: "stream"`）受限保留（N-NAT-2），同面 round-trip 精准还原，跨面转换 0 loss 静默省略。
- **RE / AN**：无 native 表示；decode 按 spec/02 报 `unmapped-field | stream | stream`（v3.1.0 现状，三面不对称，本节如实记录为有意行为）。
- **调用方契约**：一次转换是否流式由调用方选择的转换器 API（streaming decoder/encoder 与 nonstreaming converter）决定；MUST NOT 依赖请求体标志推断目标行为。`err == nil` 且无 stream 相关 loss 时，语义负载已完整转换；流式与否是调用侧事实。

将 RE/AN 对齐到 CC 的 native 保留属于 spec 变更，必须走 minor 版本 + 向量锁定流程；在此之前上表即契约。

## 8. Loss 稳定性承诺

调用方可以据以做策略决策的稳定契约（与 spec/02 一致并升格为兼容性承诺）：

1. `LossReason` 是五值闭集：`unmapped-field`、`unmapped-standard-field`、`unmapped-value`、`unsupported-semantic`、`degraded`。已发布值 MUST NOT 删除或改变含义。`unmapped-standard-field` 的引入同时重新分类了此前输出为 `unmapped-field` 的已列出响应字段；依据第 5 条，这一默认行为变化需要 major 版本。穷尽匹配 reason 或按旧 `(path, field, reason)` 策略过滤的调用方必须更新匹配规则；新 reason 仍表示字段被丢弃。
2. `Loss.Path` 恒为源文档 root-relative 路径，按遭遇顺序确定性产出（spec/02 §3、§7）。
3. `Loss.Field` 标识符一经发布不再改名。
4. 每个语义 omission 产出一条 loss，不按字节或事件重复计数（spec/02 §6）。
5. 版本规则：新增 reason 值允许 minor；改变已发布 reason/path/field 语义或顺序保证属于破坏性变更，MUST 走 major 并附迁移说明。
6. 4.2.0 将 Responses `input_tokens_details.cache_write_tokens` 与 `cache_write_tokens_details` 从 `unmapped-standard-field` 丢弃提升为 IR 建模字段；旧调用方观察到的这两条 loss 消失，字段本身经 IR 保留。跨面到无等价字段的目标面时，同一路径仍按 `unmapped-field` 报字段丢弃（spec/11 N-R-13b）。

`Loss.Detail` 是补充信息，不构成契约；调用方 MUST NOT 解析其文本做决策。

## 9. 格级向量锁定

golden vectors 是本矩阵的可执行形式。自 3.2.0 起：

- 每一个 D 格与 U 格 MUST 有至少一个 golden vector 锁定其 loss 锚点（`(path, field, reason)` 集）；新增此类格 MUST 与锁定向量同 commit。
- §4 的每行至少一个 P 格由跨面请求向量覆盖（现状已满足）。
- §6 的流契约 MUST 由跨面流向量锁定：`vectors/cross/stream/` 向量（源面 native 事件 → 目标面 native 事件，经 IR 事件流组合）自 3.2.0 起进入向量 schema 的合法组合。五语言的 vectest 等价框架（Go `RunCrossStream` 与 TypeScript、Rust、Python、C++ 的对应 runner）MUST 按 [vectors/README.md](../vectors/README.md#cross-stream-vectors) 的同一比较规则执行该目录全部向量，MUST NOT 将该目录误交给非流或单面流 runner，MUST NOT 修改向量期望迁就实现。

3.2.0 落地的锁定集合（五语言已全数执行通过）：

- R→A 结构化输出 degraded 锚点：`cross.nonstream.responses-to-anthropic-json-schema-request`；
- C→A privileged instruction degraded 锚点（含 schema 降级）：`cross.nonstream.chatcompletions-to-anthropic-developer-json-schema-request`；
- 禁用工具（`none`）：RE 面 `responses.nonstream.tool-choice-none-{to,from}-ir` 与全部 6 个跨面向量 `cross.nonstream.{responses,anthropic,chatcompletions}-to-{chatcompletions,responses,anthropic}-tool-choice-none`；
- `cross/stream/` 全部 9 对：`{responses,anthropic,chatcompletions}-to-{responses,anthropic,chatcompletions}-multi-delta-text`（文本 delta 分片与信封重建断言）、`chatcompletions-to-anthropic-tool-arguments`（工具参数分片）、`chatcompletions-to-anthropic-usage-only-terminal`（usage-only 终止）。

3.4.0 起的 Gemini 锁定集合：

- §4.1 的 D/U 锚点：`gemini.nonstream.request-native-tools-to-ir`（native tool、safety settings、thinking kinds）、`chatcompletions-to-gemini-tool-loop-request`（无签名历史 degraded）、`gemini-to-chatcompletions-tool-loop-request`（source google 省略）；
- §5.1 的 D/U 锚点：`gemini.nonstream.response-refusal-to-ir`（被拦提示）、`gemini.nonstream.response-text-to-ir`（usage 与签名）、`responses-to-gemini-tool-response`（refusal 渲染为文本）；
- Gemini 流的 6 个有序对：`vectors/cross/stream/` 中 `*-to-gemini-*` 与 `gemini-to-*-*` 的 text/tool/thinking 向量（N-S-12）。

spec/19 N-AUD-5 落地的 Interactions 输入音频锁定集合（五语言已全数执行通过）：

- 输入形态：`interactions.nonstream.audio-step-request-to-ir`（`user_input` step 内容与 `channels`/`sample_rate` 的 `unmapped-field` 锚点）、`interactions.nonstream.audio-single-item-request-to-ir`（单个 content item 即整个 `input`）；
- 选项开启的不支持位置：`interactions.nonstream.audio-tool-result-request-from-ir`（工具结果文本保留、音频省略锚点）、`interactions.nonstream.audio-reference-loss-from-ir`（IR reference 省略）；assistant 音频的位置按 spec/19 §1 由 IR 解码拒绝，只能由程序化构造的各语言单测锁定，不进入向量化；
- 默认入口：`interactions.nonstream.audio-request-from-ir`（N-IX-15 既有省略）；
- 选项开启的映射往返：`interactions.nonstream.audio-inline-request-to-ir`、`interactions.nonstream.audio-inline-request-from-ir`、`interactions.nonstream.audio-uri-request-to-ir`（URI 报损）；
- 显式输入音频检查表的跨面行：`cross.nonstream.interactions-to-responses-audio-request`、`cross.nonstream.responses-to-interactions-audio-request`（嵌套 `input_audio`）、`cross.nonstream.responses-to-interactions-audio-url-request`（data URL）、`cross.nonstream.responses-to-interactions-audio-file-loss`（`file_id` reference 报损）、`cross.nonstream.interactions-to-gemini-audio-request`、`cross.nonstream.gemini-to-interactions-audio-request`、`cross.nonstream.gemini-to-interactions-audio-file-loss`（`fileData` reference 报损）、`cross.nonstream.chatcompletions-to-interactions-audio-request`、`cross.nonstream.interactions-to-chatcompletions-audio-request`、`cross.nonstream.interactions-to-chatcompletions-audio-mime-loss`、`cross.nonstream.interactions-to-anthropic-audio-request`（N-AUD-4 报损）、`cross.nonstream.interactions-to-chatcompletions-audio-strict-schema-request`（与 `strict-schema` 标签组合）。

Interactions 面的 `image`/`document` 成员语义由 `interactions.nonstream.image-document-null-uri-request-to-ir`（spec/22 N-IX-4：`uri` 为显式 `null` 视为存在，五语言一致丢弃并报损）与 `interactions.nonstream.media-invalid-fields-request-to-ir`（空或非字符串 `uri` 报损、`document` 空或非字符串字段报损）锁定；`image` 的空或非字符串 `data`/`mime_type` 为结构错误，由各语言单测锁定。

Gemini grounding 网页引用是显式入口的非文档 `WebCitation` 伴随数据（spec/01 §4.3），不进入 IR 文档；非流式显式转换由 `grounding-citations` tag 的 Gemini→Responses 与 Gemini→ChatCompletions golden vectors 锁定（含 N-CC-19 的 Chat 显式编码），流式伴随数据由 `gemini.stream.grounding-web-citations-to-ir` 与 `gemini.stream.grounding-web-citation-losses-to-ir` 的 `expected_citations`/`expected_losses` 字段锁定（IR 事件 JSON 仍不含该字段），共享夹具 `testdata/grounding-citations/cases.json` 在五语言覆盖 Gemini 解码与 Responses 编码的更多正反例（N-GM-63–66、N-R-25、N-S-13）。

4.6.0 的锁定集合（五语言全数执行通过）：

- Anthropic resumption（N-AN-25）：同脸向量
  `anthropic.nonstream.resumption-request-to-ir`、
  `anthropic.nonstream.resumption-request-from-ir`、
  `anthropic.nonstream.resumption-disabled-request-to-ir`、
  `anthropic.nonstream.resumption-empty-token-request-to-ir`、
  `anthropic.nonstream.resumption-empty-token-request-from-ir`、
  `anthropic.nonstream.resumption-response-to-ir`、
  `anthropic.nonstream.resumption-response-from-ir`、
  `anthropic.nonstream.resumption-empty-token-response-to-ir`、
  `anthropic.nonstream.resumption-unknown-type-response-to-ir`、
  `anthropic.nonstream.resumption-refusal-response-to-ir`、
  `anthropic.nonstream.resumption-refusal-response-from-ir`、
  `anthropic.nonstream.incomplete-content-response-to-ir`、
  `anthropic.stream.resumption-to-ir`、
  `anthropic.stream.resumption-from-ir`、
  `anthropic.stream.resumption-unknown-type-to-ir`、
  `anthropic.stream.stop-details-without-resumption-to-ir`；
  跨面向量 `cross.nonstream.anthropic-to-responses-resumption-request`、
  `cross.nonstream.anthropic-to-responses-resumption-response`、
  `cross.nonstream.anthropic-to-gemini-resumption-request`、
  `cross.nonstream.anthropic-to-gemini-resumption-response`、
  `cross.nonstream.anthropic-to-chatcompletions-resumption-request`、
  `cross.nonstream.anthropic-to-chatcompletions-resumption-response`、
  `cross.nonstream.anthropic-to-interactions-resumption-request`、
  `cross.nonstream.anthropic-to-interactions-resumption-response` 与
  `cross.stream.anthropic-to-responses-resumption`。
- Interactions `system_input`（N-IX-23）：同脸向量
  `interactions.nonstream.system-input-request-to-ir`、
  `interactions.nonstream.system-input-request-from-ir`、
  `interactions.nonstream.system-input-empty-to-ir`、
  `interactions.nonstream.system-input-losses-to-ir`、
  `interactions.nonstream.system-input-audio-content-to-ir`、
  `interactions.nonstream.system-input-tail-to-ir`、
  `interactions.nonstream.system-input-tail-from-ir`、
  `interactions.nonstream.system-input-encode-losses-from-ir`；跨面向量
  `cross.nonstream.interactions-to-anthropic-system-input-request`、
  `cross.nonstream.anthropic-to-interactions-mid-conversation-system-request`、
  `cross.nonstream.anthropic-to-interactions-tail-system-request`、
  `cross.nonstream.interactions-to-chatcompletions-system-input-request`。
- Compaction 与 tool-native 静默丢弃补齐（N-GM-38、N-IX-24、N-R-22、N-JEV-10）：
  `cross.nonstream.responses-to-gemini-compaction-item-request`、
  `cross.nonstream.responses-to-interactions-compaction-item-request`、
  `jev.nonstream.compaction-item-loss-request-from-ir`、
  `cross.nonstream.anthropic-to-gemini-compaction-block-request`、
  `cross.nonstream.anthropic-to-interactions-compaction-block-request`、
  `cross.nonstream.anthropic-to-gemini-tool-native-request` 与
  `cross.nonstream.anthropic-to-interactions-tool-native-request`。
- Review 补充向量：`interactions.nonstream.system-input-google-native-loss-from-ir`、
  `interactions.nonstream.system-input-assistant-boundary-loss-from-ir`、
  `interactions.nonstream.request-native-host-losses-from-ir`、
  `gemini.nonstream.request-native-host-losses-from-ir`、
  `jev.nonstream.system-native-loss-request-from-ir`；compaction 响应与流式
  向量分别为 `gemini.nonstream.compaction-item-loss-response-from-ir`、
  `interactions.nonstream.compaction-item-loss-response-from-ir`、
  `jev.nonstream.compaction-item-loss-response-from-ir`、
  `gemini.stream.compaction-item-loss-from-ir` 和
  `interactions.stream.compaction-item-loss-from-ir`。
- `tool_change_groups` 的既有静默丢弃补齐（N-GM-35、N-IX-23、N-JEV-10）：
  `cross.nonstream.anthropic-to-gemini-mid-conversation-system-request`、
  `cross.nonstream.anthropic-to-interactions-mid-conversation-system-request`、
  `jev.nonstream.tool-change-loss-request-from-ir`。

## 10. 参考

- [02 — Loss Policy](02-loss-policy.md)：loss 记录结构、顺序、约定。
- [10](10-mapping-openai-chat-completions.md) / [11](11-mapping-openai-responses.md) / [12](12-mapping-anthropic-messages.md)：各面映射规则与 loss catalog（N-CC-*、N-R-*、N-AN-*）。
- [15](15-native-request-options.md)：native annotation 与传输标志保留（N-NAT-*）。
- [20](20-streaming-semantics.md)：流契约（N-S-*）。
- 向量盘点依据：`docs/research/capability-matrix.md`（v3.1.0 实测记录）。
