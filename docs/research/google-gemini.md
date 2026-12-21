<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# Gemini face 可行性评估

**调查日期：** 2026-11-26

**状态：** 调研结论 + 共识决策记录。不改 `spec/`，不改实现，不加向量，不提交 git。

结论来自 grilling 访谈，共 34 项决策（Q1–Q34），其中 5 项在访谈中途修订（见附录 A 的「修订」列）。协议事实以一手 wire 文档为准；oxa 侧事实以当前 main 的规格正文为准（spec 3.3.0，IR contract 0.3.0，646 向量）。本文不写字节级映射，不预设版本号之外的发布日期。

## 1. 结论

**可行，条件成立。**

Gemini native `generateContent` 是一张**对话 face**：`contents[]` 是 role + 有序 part 列表，与 IR 的 message + block 模型同构。这一点与 Jev 不同——Jev 是把评估协议投影到对话 IR 上，Gemini 是与 CC / RE / AN 并列的第五张对话脸，接入成本低、价值高。

与 Jev 相反的地方在于 IR 策略：Jev 不扩 IR；Gemini **必须扩两处**，都是跨面有语义角色的扩展，不是单脸怪癖：

1. **part 级推理签名。** Gemini 的 `thoughtSignature` 是 part 元数据，可挂在 `text` 与 `functionCall` 上；Gemini 3 对 `functionCall` 上的签名强制回传，缺失即 400。IR 现有的 `ThinkingBlock.Signature` 宿主不对齐。
2. **spec/01 §5.2 事件语法。** 流式下签名总在最后到达，现有语法没有承载它的 delta。

真正的工程风险有三个，密度都在规格评审上：

- **签名链在跨 provider 循环中断开，且 oxa 无状态救不了。** 上游优先场景下，Gemini 响应里的签名转给 OpenAI / Anthropic 客户端时必然丢失；客户端回传的历史没有签名，再编码到 Gemini 3 会被拒。oxa 的选择是显式报损，不做隐式修复。
- **schema 方言不翻译。** `parameters` / `responseSchema` 的 Gemini 写法会原样带到 OpenAI，上游可能拒绝，而 loss 列表里看不出来。
- **流式形状未实测。** 函数调用与签名在流下的到达顺序，一手文档只给了部分信息。见 §8 待实测清单。

## 2. 协议事实（wire）

来源见 §9。规范快照以 Developer API `v1beta` 为准，抓取日期 2026-11-26（Q34）。

### 2.1 端点

| 端点 | 说明 |
|---|---|
| `POST /v1beta/models/{model}:generateContent` | 非流式 |
| `POST /v1beta/models/{model}:streamGenerateContent` | 流式，chunk 是部分的 `GenerateContentResponse` |
| `?alt=sse` | SSE 分帧：每 chunk 一个 `data:` 行，无 `event:` 字段，无 `[DONE]` |
| 不带 `alt` | 默认分帧是流式的 JSON 数组，需要增量数组解析器 |

model 在 URL 路径里。请求体的 `model` 字段是可选的：官方 curl 示例与 Vertex 请求体都不带它，JS SDK 放在请求体里。

### 2.2 请求

| 字段 | 形状 | 说明 |
|---|---|---|
| `contents[]` | `Content` 数组，必填 | `role`（`user` \| `model`，可空）+ `parts[]` |
| `systemInstruction` | `Content` | 官方标注 text only |
| `tools[]` | `Tool` 数组 | 每项一种工具类型，见 §2.5 |
| `toolConfig.functionCallingConfig` | `mode`、`allowedFunctionNames` | `mode`：`AUTO` \| `ANY` \| `NONE` \| `VALIDATED` |
| `generationConfig` | 对象 | 见 §2.3 |
| `safetySettings[]` | `category` + `threshold` | 请求级安全阈值 |
| `cachedContent` | string | `cachedContents/{id}` |
| `labels` | string map | |
| 其他 | | `retrievalConfig`、`continuationToken` |

### 2.3 GenerationConfig

| 字段 | 说明 |
|---|---|
| `temperature`、`topP`、`topK` | 采样参数。3.6 Flash 及更新的模型忽略 `temperature` / `topP` / `topK` |
| `maxOutputTokens` | 缺省值随模型而定 |
| `stopSequences` | 最多 5 条 |
| `candidateCount` | 缺省 1；多候选在流式下不支持 |
| `seed`、`presencePenalty`、`frequencyPenalty` | |
| `responseMimeType` | `text/plain` \| `application/json` \| `text/x.enum` |
| `responseSchema` | OpenAPI 3.0 子集的 `Schema` 对象 |
| `responseJsonSchema` | 标准 JSON Schema |
| `responseLogprobs`、`logprobs` | logprob 开关与 top 数量 |
| `thinkingConfig.thinkingLevel` | `MINIMAL` \| `LOW` \| `MEDIUM` \| `HIGH` \| `XHIGH` |
| `thinkingConfig.thinkingBudget` | 思考 token 预算；Gemini 3 起弃用，Gemini 4 不支持 |
| `thinkingConfig.includeThoughts` | 是否返回思考摘要 |

### 2.4 Part

part 是一个 union，取其一：`text`、`inlineData`、`fileData`、`functionCall`、`functionResponse`、`executableCode`、`codeExecutionResult`、`toolCall`、`toolResponse`。另有 part 级元数据：`thought`（布尔）、`thoughtSignature`、`videoMetadata`、`documentMetadata`、`mediaResolution`、`mediaProcessing`、`displayName`、`partMetadata` 等。

| part | 形状 |
|---|---|
| `text` | string |
| `inlineData` | `mimeType` + `data`（base64），可带 `displayName` |
| `fileData` | `fileUri` + 可选 `mimeType` |
| `functionCall` | `name`（必填）、`args`（JSON object，可选）、`id`（可选） |
| `functionResponse` | `name`（必填）、`response`（JSON object，必填）、`id`（可选）、`parts[]`（多模态结果） |
| `executableCode` / `codeExecutionResult` | 内置代码执行的往返 |
| `toolCall` / `toolResponse` | 服务端工具往返，`toolType` + `args` / `response` + `id` |

### 2.5 Tool

`tools[]` 的每一项可以带：`functionDeclarations[]`、`googleSearch`、`googleSearchRetrieval`、`codeExecution`、`urlContext`、`fileSearch`、`googleMaps`、`mcpServers[]`、`computerUse`。

`FunctionDeclaration`：`name`（必填）、`description`（参考页标 required）、`parameters`（OpenAPI `Schema`）与 `parametersJsonSchema`（标准 JSON Schema）互斥，`response` 与 `responseJsonSchema` 互斥。

### 2.6 响应

| 字段 | 说明 |
|---|---|
| `candidates[]` | 每项：`index`、`content`、`finishReason`、`finishMessage`、`safetyRatings`、`citationMetadata`、`groundingMetadata`、`urlContextMetadata`、`avgLogprobs`、`logprobsResult`、`tokenCount`、`continuationToken` |
| `promptFeedback` | `blockReason` + `safetyRatings`；被拦时没有 candidates |
| `usageMetadata` | 见下表 |
| `responseId`、`modelVersion` | 信封 |
| `modelStatus`、`serviceTier` | |

`finishReason` 取值：`STOP`、`MAX_TOKENS`、`SAFETY`、`RECITATION`、`LANGUAGE`、`OTHER`、`BLOCKLIST`、`PROHIBITED_CONTENT`、`SPII`、`MALFORMED_FUNCTION_CALL`、`UNEXPECTED_TOOL_CALL`、`TOO_MANY_TOOL_CALLS`、`MISSING_THOUGHT_SIGNATURE`、`MALFORMED_RESPONSE`、`ESCALATION`、`PUP_LIMITED_DISABLED`、`CONTINUATION`，以及一组 `IMAGE_*`。

**usageMetadata 的关键差异：`candidatesTokenCount` 不含思考 token。** IR 与 OpenAI 的 `output_tokens` 含。

| 字段 | 含义 |
|---|---|
| `promptTokenCount` | 含缓存部分 |
| `cachedContentTokenCount` | 命中的缓存部分 |
| `candidatesTokenCount` | 所有候选的输出，不含思考 |
| `thoughtsTokenCount` | 思考 token |
| `toolUsePromptTokenCount` | 工具使用提示的 token |
| `totalTokenCount` | 上述各项之和，派生 |
| `*TokensDetails[]` | 按模态的明细 |

### 2.7 流式

以下来自第三方实测记录（§9 的 S4）与 Google 文档，不是 oxa 自己的抓包：

- `usageMetadata` 每个 chunk 都有，是累计值；`responseId` 与 `modelVersion` 每个 chunk 重复。
- `finishReason` 只在最后一个 chunk 出现。
- Gemini 3 的最后一个 chunk 常是一个 `text: ""` 的 part，携带本轮的 `thoughtSignature`。
- 思考摘要以 `thought: true` 的 text part 先于正文到达。
- 函数调用参数的增量流（`partialArgs` / `willContinue`）需要 Vertex 专有的 `streamFunctionCallArguments` 开关，是预览特性。Developer API 在客户端就拒绝这个开关。

### 2.8 thought signature 规则

- 签名是 part 元数据，"可以出现在任何 content part 上"。
- 含 `functionCall` 的响应必须把签名回传；并行调用时只有**第一个** `functionCall` 带签名。
- 调用与结果不能交错：必须是全部调用在前、全部结果在后。
- 非函数调用的响应可能在最后一个 part 上带签名；回传是推荐而非强制。
- 转移来自其他模型的历史时，可以填 `skip_thought_signature_validator`，文档称这是最后手段。
- 不能把带签名的 part 与不带的合并，也不能合并两个带签名的 part。

### 2.9 Grounding 与网页引用（P2a 补充，2026-12-20）

- 外部事实来自 Gemini `GenerateContentResponse` 的 `groundingMetadata` / `citationMetadata` 与 Responses `url_citation` annotation 文档；条目按 2026-12-20 基线记录。
- `GroundingSupport.Segment.partIndex` 指向 candidate `content.parts` 的 0-based 下标；`segment.startIndex` / `endIndex` 是 part 文本内 UTF-8 字节半开偏移（start 含、end 不含），`segment.text` 是原文切片。
- `groundingChunks[i].web` 提供 `uri` 与可选 `title`；`retrievedContext`、`maps` 或其他 chunk 成员没有网页 URL 等价。`groundingSupports[i].groundingChunkIndices` 引用 chunk 列表，重复索引不去重。
- 流式响应中 `groundingChunks` 只含当前 chunk 的增量，`groundingChunkIndices` 按跨所有 chunk 累积的全局列表解析；metadata 可以晚于正文 chunk 到达。
- `citationMetadata.citationSources[i]` 的映射成员为 `uri`、`title`、`startIndex`、`endIndex`；`startIndex`/`endIndex` 同为 UTF-8 字节偏移，`title` 并非所有官方来源都提供，`license`/`publicationDate` 等成员无 IR 等价。
- Responses `url_citation` annotation 使用 `type`、`url`、`title`、`start_index`、`end_index`；官方文档未明确 offset 单位与包含性，本仓库为跨面确定性采用 `output_text` 文本的 UTF-16 code unit 半开范围，不切开代理对。
- 设计影响：只投影可核实的网页 URL 与范围，不合成标题、URL 或出处；失效范围与不可用 chunk/source 报 loss；默认入口不做投影；流式 metadata 晚到时以非文档伴随数据交付，并在 Responses 流式编码器报编码缺口。

## 3. 方向与链路（共识）

```
OpenAI / Anthropic 客户端 → face→IR → IR → gemini.Encode → Gemini 上游        （首要）
OpenAI / Anthropic 客户端 ← face.Encode ← IR ← gemini.Decode ← Gemini 上游
Gemini 客户端 → gemini.Decode → IR → CC / RE / AN.Encode → OpenAI / Anthropic
Gemini 客户端 ← gemini.Encode ← IR ← CC / RE / AN.Decode
```

两个方向同一期交付，上游优先（Q3）。Gemini 是第五张对话 face，所有转换经 IR 组合，不写 face-to-face 转换（Q2）。非流式与流式都做（Q6）。JSON 数组分帧留给调用方，`go/sse` 不解析它。

## 4. IR 扩展（Wave 0，跨五语言）

这是与 Jev 的根本差别：Jev 不扩 IR，Gemini 扩两处。两处都是 additive optional，IR contract 保持 0.3.0。

### 4.1 part 级签名（Q10）

`TextBlock` 与 `ToolUseBlock` 新增可选 `signature`（不透明字符串，INV-1 纪律）。语义是"该块携带 provider 的推理回放状态"。

- Gemini → IR：`functionCall` part 上的签名归该 `ToolUseBlock`；文本 part 上的签名归该 `TextBlock`；`thought: true` part 上的签名归 `ThinkingBlock`。
- IR → Gemini：签名写回原 part。
- IR → CC / RE / AN：`TextBlock` 与 `ToolUseBlock` 上的签名报 `unmapped-field`（field `signature`，每块一条）。`ThinkingBlock.Signature` 沿用既有规则。

**跨 provider 的限制（Q32）。** IR 不记录签名来源。Gemini 客户端历史里的 thought 签名会原样写进 Anthropic 的 `thinking.signature`，反之亦然；Anthropic 的签名是它自己签发的令牌，外来签名是否被拒未实测。3.4.0 沿用既有规则原样携带，由网关在编码到 Anthropic 之前自行清除外来签名。

### 4.2 事件语法（Q17）

spec/01 §5.2 放宽：`TextBlock` 与 `ToolUseBlock` 在各自 delta 之后接受至多一个 `signature_delta`，与 `ThinkingBlock` 的现有规则一致。流式签名只走 delta，不放在 `content_block_start` 的 block 上。

备选 (S1) 不动事件语法，迟到的签名变成零 delta 的空 `TextBlock`；被否的原因是流式聚合与非流式 IR 形状不一致，转成 RE / AN 流时会漏出空 text part。

### 4.3 native tool 的 `source: "google"`（Q16）

走 spec/16 的 `Tool{type: "native", source: "google", name, definition}`。Gemini 的 `Tool` 项没有 `type` 判别式，N-NT-1 需要为 `google` 增加规则：判别式与 `name` 取 Tool 项的唯一成员键（如 `googleSearch`）。一个 Tool 项同时含多个类型时拆成多个 native tool，同面回转按相邻合并。

## 5. 映射锚点（共识决策）

### 5.1 请求：Gemini → IR

| Gemini wire | IR 落点 | 约定 | 决策 |
|---|---|---|---|
| `systemInstruction.parts[]` | `System[]` | 一段对一块；developer 层级逐块 `degraded` | Q19 |
| `contents[].role` | `Message.Role` | `user`/`model`；缺省仅当 `contents[0]` 时按 `user`，其余结构 error | Q28 |
| `contents[].parts[]` | `Message.Content` | 按序 | |
| `text` part | `TextBlock` | `thought: true` → `ThinkingBlock` | |
| `inlineData`（`image/*`） | `ImageBlock{MediaType, Data}` | | Q18 |
| `fileData`（image mime） | `ImageBlock{URL}` | | Q18 |
| `inlineData`（`application/pdf`） | `DocumentBlock{MediaType, Data}` | | Q18 |
| `fileData`（pdf） | `DocumentBlock{URL}` | | Q18 |
| 音频、视频、其他文档、生成图 | — | 整个 part 一条 `unsupported-semantic` | Q18 |
| part 级元数据 | — | 逐字段 `unmapped-field` | Q18 |
| `functionCall` | `ToolUseBlock` | `args` 原始文本进 `Input`；`id` 缺失时合成 | Q11 |
| `functionResponse` | `ToolResultBlock` | 见 §5.3 | Q12 |
| `functionDeclarations[]` | `Tools[]`（function） | `name`、`description`、schema 原样 | Q13a |
| 内置工具项 | `Tools[]`（native，`source: google`） | 见 §4.3 | Q16 |
| `toolConfig` | `ToolChoice` | 见下表 | Q19 |
| `generationConfig` | `Params` | 见 §5.2 | Q19、Q20 |
| `safetySettings` | `Request.Native`（`safety_settings`） | 同面零损 | Q15 |
| `topK` | `Request.Native`（`top_k`） | 与 Anthropic 同 kind | Q19 |
| `thinkingBudget`、`includeThoughts` | `Request.Native` | 见 §5.2 | Q19 |
| 请求体 `model` | `Request.Model` | 缺省时用 `WithRequestModel` | Q26 |

**tool choice（Q19）**

| Gemini | IR |
|---|---|
| `AUTO` | `auto` |
| `ANY` | `any` |
| `ANY` + 单个 `allowedFunctionNames` | `tool` + name |
| `ANY` + 多个 `allowedFunctionNames` | `any` + `degraded` |
| `NONE` | `none` |
| `VALIDATED` | `auto` + `degraded` |

**连续同角色 contents（Q25）**

- 解码 1:1 不合并；`functionResponse` 分散在多个 user content 时按 INV-4 合并成一条 IR user 消息。
- 编码时合并相邻同角色消息（parts 顺序拼接，不报损）；含 `ToolResultBlock` 的 user 消息不与下一条合并。
- 依据：Gemini 历史上对连续同角色 contents 返回 400（"Please ensure that multiturn requests alternate between user and model"），2026 年年中仍有报告；Vercel 团队在 2026-07 与 2026-10 对线上 `gemini-2.5-flash` 未能复现。另有反馈称把纯文本 user 轮并进只含 `functionResponse` 的 user 轮后，Gemini 3 会把文本当成工具结果的续写。
- 残余风险：`[user(工具结果)] [user(文本)]` 保持连续。

### 5.2 参数

| Gemini | IR | 约定 | 决策 |
|---|---|---|---|
| `temperature`、`topP`、`maxOutputTokens`、`stopSequences` | `Params` 同名字段 | 1:1 | Q19 |
| `responseLogprobs`、`logprobs` | `Params.Logprobs` / `TopLogprobs` | 1:1 | Q19 |
| `responseMimeType` + schema | `Params.ResponseFormat` | `application/json` + schema → `json_schema`；无 schema → `json_object`；`text/plain` → `text`；`text/x.enum` 用 mime 侧车注解保住 | Q19、Q13a |
| `thinkingLevel` | `Params.ReasoningEffort` | 1:1；IR `max` → `XHIGH` + `degraded` | Q19 |
| `thinkingBudget` | `Native` + 预算表投影 | 仅当没有 `thinkingLevel` 时投影到 `ReasoningEffort`（沿用 Anthropic 的预算表） | Q19 |
| `includeThoughts` | `Native` | | Q19 |
| `seed`、惩罚项、`candidateCount`、`labels`、`cachedContent`、`retrievalConfig` | — | `unmapped-field` | Q19 |
| IR `Metadata`、工具 `strict`、`DisableParallel` | — | `unmapped-field` | Q19 |

**schema 原样携带（Q13a）。** `parameters` 与 `parametersJsonSchema`、`responseSchema` 与 `responseJsonSchema` 都原样进 IR，零翻译、零报损；native 注解记住来源字段，同面编码写回原字段；两者同时出现是结构 error。其他面把注解当拼写标记静默省略，同 `max_completion_tokens` 的处理。

代价：大写 `TYPE_*`、`propertyOrdering` 这类 Gemini 专有写法也会原样带到 OpenAI。oxa 既不翻译也不检测，上游可能拒绝而 loss 列表里看不出来。方言翻译器列为后续 minor 的首要候选。

### 5.3 工具循环

**合成 ID（Q11、Q11a、Q11b）。** IR 的 `ToolUseBlock.ID` 必填，Gemini 的 `functionCall.id` 可选。

- 缺失时合成 `gemini_call_<contents 下标>_<parts 下标>`。
- 编码器见到带前缀的 ID 就省略 `id`；原生 ID 原样携带、原位回写，`functionResponse.id` 仅在对应调用带原生 ID 时输出。
- 业务方经 `WithToolUseIDGenerator(prefix, gen func(ToolUseIDContext) string)` 注入规则；合成 ID 恒等于 `prefix + gen(ctx)`，前缀不变量由构造保证。`ToolUseIDContext` 含 `ContentIndex`、`PartIndex`、`Name`、`Input`。
- 默认前缀 `gemini_call_`，默认后缀 `<contents 下标>_<parts 下标>`；向量只走默认。
- 不校验回调返回值；并发安全与确定性由业务方负责。五语言提供等价选项。
- 其他面照常收到合成 ID，不报损（ID 属于信封）。

**工具结果（Q12、Q12a）。** `functionResponse.response` 是任意 JSON object。

- 解码：`{"output": X}` → 一个 `TextBlock`（X 为字符串取其本身，否则取 canonical JSON 文本）；`{"error": X}` → `TextBlock` + `IsError: true`；其他 object → 一个 `TextBlock`，内容为整个 object 的 canonical JSON。
- 编码：`IsError: false` → `{"output": <text>}`；`IsError: true` → `{"error": <text>}`；多 block 或含非文本 block 时走 `functionResponse.parts[]`。
- 保真：`ToolResultBlock` 上的 native 注解（`function_response`）保存原始 `response` 的 raw 文本。编码回 Gemini 时，内容未被修改就原样写回；被修改过或来自其他面，走 `output`/`error` 封装。其他面把这条注解视为已完整投影，静默省略。
- 配对（Q28）：双方都带原生 `id` 时按 `id`，否则按 `name` + 顺序；配不上或 `name` 不一致是结构 error。

**无签名的 functionCall 历史（Q10a）。** IR → Gemini 时，若某一步 functionCall 的首个调用块没有 `signature`，省略 `thoughtSignature` 并记一条 `degraded`（field `signature`）。oxa 不合成占位值，不提供专门的 encoder 选项。网关要保住循环，就在编码前往 `ToolUseBlock.Signature` 回填缓存的签名，或填 `skip_thought_signature_validator`。

### 5.4 响应：Gemini → IR

| Gemini | IR | 约定 | 决策 |
|---|---|---|---|
| `candidates[0].content.parts[]` | `Response.Content` | 其余候选每个一条 `unsupported-semantic` | Q15 |
| `responseId` | `Response.ID` | | Q15 |
| `modelVersion` | `Response.Model` | | Q15 |
| `finishReason` | `Response.StopReason` | 见下表 | Q14a |
| `promptFeedback.blockReason`（无 candidates） | `StopReason = refusal` | 一条 `degraded` | Q14 |
| `usageMetadata` | `Usage` | 见下 | Q20 |
| `safetyRatings`、`citationMetadata`、`groundingMetadata`、`urlContextMetadata`、`logprobsResult`、`avgLogprobs`、`finishMessage`、`tokenCount`、`modelStatus`、`serviceTier` | — | 逐项 `unmapped-field` | Q15 |

**finishReason（Q14a）**

| 方向 | 映射 |
|---|---|
| 解码 | `STOP` → `end_turn`；`STOP` 且含 `functionCall` → `tool_use`；`MAX_TOKENS` → `max_tokens`；均零损 |
| 解码 | 过滤类（`SAFETY`、`RECITATION`、`LANGUAGE`、`BLOCKLIST`、`PROHIBITED_CONTENT`、`SPII`、`ESCALATION`、`PUP_LIMITED_DISABLED`、`IMAGE_*`）→ `refusal` + 一条 `degraded` |
| 解码 | 其余一律（含 `OTHER`）→ `other` + `unmapped-value` |
| 编码 | `end_turn`、`tool_use` → `STOP`；`stop_sequence` → `STOP` + `unmapped-value`；`max_tokens` → `MAX_TOKENS` |
| 编码 | `refusal` → `SAFETY`，不报损（IR → face 渲染默认值的既有约定） |
| 编码 | IR `other` → 结构 error（三张现有面的共同规定） |

**usage（Q20）**

| IR | Gemini |
|---|---|
| `OutputTokens` | `candidatesTokenCount + thoughtsTokenCount` |
| `OutputTokensDetails.ReasoningTokens` | `thoughtsTokenCount` |
| `InputTokens` | `promptTokenCount`（两者都含缓存） |
| `InputTokensDetails.CachedTokens` | `cachedContentTokenCount` |
| — | `totalTokenCount`，派生免报损 |
| — | `toolUsePromptTokenCount`、模态明细，`unmapped-field` |

**IR → Gemini 响应**（Q28）：`RefusalBlock` 作为普通文本 part 输出，记 `degraded`。

### 5.5 流式 profile（Q27）

| 情形 | 规则 |
|---|---|
| 终止 | 保留候选出现 `finishReason` 即发 `message_delta` + `message_done`，`Flush` 只确认；之后再来 chunk，或流结束仍无终止条件，都是结构 error |
| 被拦提示 | chunk 只有 `promptFeedback.blockReason` 时以 `refusal` 终止 |
| 文本 | 连续纯文本 part 归并成一个 `TextBlock` run；`text: ""` 且无签名的 part 是 no-op |
| 签名 | 按所在 part 归属：`functionCall` → 该调用；文本 part → 打开的文本块；thought part → 打开的 thinking 块；找不到归属则一条 `unsupported-semantic` |
| 函数调用 | 经典模式下参数整块到达，按 M7 缓冲到闭合后一次回放 |
| `partialArgs` / `willContinue` | Vertex 专有预览特性；整个调用一条 `unsupported-semantic` 并吸收后续 chunk |
| usage | 每个 chunk 累计，取最后一次 |
| 流式 loss | 重复出现的字段每个字段每条流只报一次，后续吸收 |
| 编码 | `message_start` 不产出 chunk；`text_delta`、`thinking_delta` 各出一个 chunk；工具块在 `content_block_stop` 出一个完整 `functionCall` chunk；`message_delta` 出带 `finishReason` 与 usage 的终止 chunk；`responseId`、`modelVersion` 每个 chunk 都带 |

流式签名只走 `signature_delta`（§4.2）。

### 5.6 google native kinds 的跨面报损（Q29）

| kind | 同面 | 跨面 |
|---|---|---|
| `safety_settings` | 原样写回 | `unsupported-semantic` |
| `function_response`、`function_parameters`、`response_schema`、`response_mime_type` | 原样写回 | 静默省略 |
| `thinking_budget` | 原样写回 | 没有 `thinkingLevel` 时一条 `degraded`；有时 `unmapped-field` |
| `thinking_include_thoughts` | 原样写回 | `unmapped-field` |
| `top_k` | 原样写回 | 到 Anthropic 1:1；到 OpenAI `unmapped-field` |

显式修改优先沿用 spec/15 §5.1：调用方改过 `ReasoningEffort` 后 `thinkingLevel` 跟随新值，原 `thinking_budget` 不再回写并记 `degraded`。

### 5.7 服务端工具历史（Q16）

`toolCall`、`toolResponse`、`executableCode`、`codeExecutionResult` part 本期不进 IR，每个 part 一条 `unsupported-semantic`。IR 没有通用的服务端工具块，Anthropic 的那一对是其专属形状，硬套会造假。

## 6. 预期 loss 目录（草案）

| 项 | 方向 | 类型 | 决策 |
|---|---|---|---|
| `TextBlock` / `ToolUseBlock` 的 `signature` → CC / RE / AN | IR → face | `unmapped-field` | Q10 |
| 无签名的 functionCall 历史 → Gemini | IR → 请求 | `degraded` | Q10a |
| OpenAPI 方言 schema 带到其他面 | — | **无 loss**（已知盲区） | Q13a |
| 过滤类 `finishReason` | 响应 → IR | `degraded` | Q14a |
| `OTHER` 及其余 `finishReason` | 响应 → IR | `unmapped-value` | Q14a |
| `stop_sequence` → Gemini | IR → 响应 | `unmapped-value` | Q14a |
| IR `max` → `XHIGH` | IR → 请求 | `degraded` | Q19 |
| `thinkingBudget` 投影 | 双向 | `degraded` | Q19 |
| `ANY` + 多个名字、`VALIDATED` | 请求 → IR | `degraded` | Q19 |
| developer 层级 system block → Gemini | IR → 请求 | `degraded` | Q19 |
| `RefusalBlock` → Gemini 响应 | IR → 响应 | `degraded` | Q28 |
| 多余候选 | 响应 → IR | `unsupported-semantic` | Q15 |
| 音频、视频等 part | 请求/响应 → IR | `unsupported-semantic` | Q18 |
| 服务端工具历史 part | 请求/响应 → IR | `unsupported-semantic` | Q16 |
| `partialArgs` 流式调用 | 响应流 → IR | `unsupported-semantic` | Q27 |
| `safetySettings` → 其他面 | IR → 请求 | `unsupported-semantic` | Q15、Q29 |
| 其他来源的 native tool → Gemini，`source: google` → 其他面 | IR → 请求 | `unsupported-semantic` | Q16 |
| `seed`、惩罚项、`candidateCount` 等 | 请求 → IR | `unmapped-field` | Q19 |
| 响应元数据 | 响应 → IR | `unmapped-field` | Q15 |
| part 级元数据 | 请求 → IR | `unmapped-field` | Q18 |
| 无签名归属的流式 part | 响应流 → IR | `unsupported-semantic` | Q27 |

## 7. 范围排除

- Gemini 的 OpenAI 兼容端点（CC face 已覆盖）、Interactions API（另立 face）。
- JSON 数组流式分帧；Vertex 专属字段的保真。
- 方言翻译、grounding 引用默认投影（P2a 起仅通过显式伴随入口投影）、服务端工具历史保真、签名来源标记。
- 模型别名与能力判断（modelmap identity）。

## 8. 风险与待实测

| # | 风险 | 缓解 |
|---|---|---|
| R1 | 跨 provider 工具循环的签名断链 | 显式报损 + 网关指南（回填 / 占位值） |
| R2 | OpenAPI 方言原样带到 OpenAI，上游拒绝但无 loss | 指南写明；方言翻译器是后续首要候选 |
| R3 | 连续同角色 contents 被拒 | 编码时合并，含工具结果的消息除外；残余组合列入待实测 |
| R4 | 外来签名写进 Anthropic 的 `thinking.signature` | 指南写明由网关清除 |
| R5 | 流式形状按 fixture 设计，与线上不符 | 待实测清单；标注"待实测确认" |
| R6 | 每个 wave 的 PR 都要同步 TS / Python 的向量总数断言 | 列入每个 PR 的检查项 |

**待实测清单**

1. 流式下函数调用之后是否还有带签名的空文本 part
2. `functionDeclarations[].description` 能否省略（Q28 按 SDK 惯例省略，不补空串）
3. 连续同角色 contents 的现行接受情况，含 `[user(工具结果)] [user(文本)]`
4. 请求体写入 `model` 是否被所有端点接受
5. 外来签名写入 Anthropic `thinking.signature` 的实际行为

**写 spec/18 时定稿、随 spec PR 评审的细则**

- `functionResponse.parts[]` 的 `$ref` 嵌套方式与 `displayName` 合成
- user part 上出现 `thoughtSignature`、只有签名没有文本的 thought part 的落点
- 流式编码各 chunk 的字段全集

## 9. 里程碑

| Wave | 内容 | 触及面 |
|---|---|---|
| 0 | `ir.schema.json` 的 `signature` 字段与 `signature_delta` 规则；五语言 IR 类型、聚合器与 CC / RE / AN 编码器的签名报损；TS 生成类型；向量落在现有面目录下 | 五语言 |
| Go | spec/18、spec 修订、Gemini 向量、`go/google/gemini`、`deps` 白名单、网关指南、SSE 分片语料 | Go |
| TS | `ts/src/google/gemini`、npm export、消费者套件 | TS |
| Rust | crate `oxa-gemini`、aggregate 导出、消费者套件 | Rust |
| Python | `python/src/oxa/google/gemini` | Python |
| C++ | `cpp/include/oxa/google/gemini.hpp` | C++ |
| 发布 | spec 3.4.0，五语言统一发布 | 全部 |

向量覆盖（Q21）：Gemini 与 CC / RE / AN 的 6 个有序对，非流各覆盖请求与响应；流式 6 对各覆盖文本、工具参数、thinking；另有 `jev→gemini`（请求）与 `gemini→jev`（响应）各一条。`spec/21` 在 3.4.0 内从 3×3 扩为 4×4，每个 D / U 格至少一条锁定向量。

附加交付物（Q31）：`docs/gateway-openai-client-to-gemini-upstream.md`、`testdata/stream-fragment-corpus.json` 的 Gemini SSE 分片样本、README 支持矩阵与 `ci/consumers` 示例、`spec/90` 的 GM 词条。

**后续候选（不在 3.4.0）**：OpenAPI 方言翻译器、grounding 引用投影（P2a 已以显式入口实现，见 §2.9）、服务端工具历史保真、签名来源标记、Gemini Interactions API。

## 10. 来源

**Gemini wire（抓取日期 2026-11-26）**

- <https://ai.google.dev/api/generate-content> — 方法、`GenerateContentResponse`、`Candidate`、`Content`、`Part`、`Tool`、`Schema`
- <https://aistudio.google.com/api-reference/generate-content/generate-content> — 请求体、`ToolConfig`、`FunctionCallingConfig`、`GenerationConfig`
- <https://aistudio.google.com/api-reference/generate-content/stream-generate-content> — 流式端点与 `UsageMetadata`
- <https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/thinking/thought-signatures> — 签名规则、并行调用、`skip_thought_signature_validator`
- <https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/tools/function-calling> — 流式函数调用参数（`partialArgs`）、结果顺序约定
- <https://docs.cloud.google.com/gemini-enterprise-agent-platform/reference/rest/v1beta1/GenerateContentResponse> — `UsageMetadata`
- <https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/thinking> — 思考与签名

**第三方实测记录（非 oxa 抓包）**

- S4：<https://git.spboucher.ai/doc-api/blob/main/docs/gemini/streaming.md> — SSE 与 JSON 数组分帧、Gemini 3 末尾签名 chunk（2026-09-18 实测）
- Vercel AI SDK 提交 `0710a0db`（<https://github.com/vercel/ai/commit/0710a0dbef82a2b28baf916034bf2946dc8a4fbc>）— 空文本 part 上的 `thoughtSignature` 处理
- Vercel AI SDK issue 15950（<https://github.com/vercel/ai/issues/15950>）— 连续同角色 contents 未复现
- gemini-cli issue 8204（<https://github.com/google-gemini/gemini-cli/issues/8204>）— alternation 400
- pydantic-ai issue 12092（<https://github.com/pydantic/pydantic-ai/issues/12092>）— Vertex `streamFunctionCallArguments` 的 chunk 形状
- hermes-agent `agent/gemini_native_adapter.py`（<https://github.com/NousResearch/hermes-agent>）— 同角色合并与工具结果续写问题

**oxa 侧事实**

- `spec/01-intermediate-representation.md` — Block 联合体、§5.2 delta 对应、INV-1、INV-3、INV-4
- `spec/02-loss-policy.md`、`spec/03-model-handling.md` — 报损与模型处理原则
- `spec/10`、`spec/11`、`spec/12` — 三张对话面的映射、停止原因与 usage 规则
- `spec/15-native-request-options.md` — `NativeAnnotation`、§5.1 显式修改优先
- `spec/16-native-tool-declarations.md` — N-NT-1 至 N-NT-4（Responses 侧的回写规则在 spec/11 的 N-R-15）
- `spec/20-streaming-semantics.md` — N-S-1 至 N-S-11、M7 缓冲
- `spec/21-capability-matrix.md` — 定级词汇与格级向量锁定
- `docs/research/systemone-jev.md` — 新增 face 的先例
- `go/openai/chatcompletions/streamout.go`、`go/anthropic/messages/encode.go` — 停止原因编码的现行行为
- `python/tests/test_vectest.py`、`ts/test/vectest.test.ts` — 硬编码的向量总数 646

## 附录 A：共识决策记录（grilling，2026-11-26）

| # | 决策 | 结论 |
|---|---|---|
| Q1 | 协议身份 | native `generateContent`；不做 OpenAI 兼容端点与 Interactions API |
| Q2 | 定位 | 第五张对话 face，经 IR 组合 |
| Q3 | 方向 | 双向同期交付，上游优先 |
| Q4 | 版本 | spec 3.4.0，IR contract 保持 0.3.0 |
| Q5 | 语言波次 | Go 先行，然后 TS、Rust、Python、C++（Q22 在其前增加 Wave 0） |
| Q6 | 流式 | 本期做；JSON 数组分帧留给调用方 |
| Q7 | 规格文档 | `spec/18-mapping-google-gemini.md`，规则 ID `N-GM-*`；语言见 Q30 |
| Q8 | 命名 | `google/gemini`、`vectors/gemini/`、`gemini` |
| Q9 | 研究先行 | 本文；不改 spec、实现、向量 |
| Q10 | 签名的 IR 宿主 | `TextBlock` 与 `ToolUseBlock` 加可选 `signature` |
| Q10（修订） | 签名的 IR 宿主 | 决策不变；理由更正：扩 IR 不能保住跨面循环 |
| Q10a | 无签名的 functionCall 历史 | 省略并记 `degraded`；oxa 不合成占位值，网关回填 |
| Q11 | 合成 ID | 前缀识别，同面省略 |
| Q11（修订） | 合成 ID | 编码器分不清合成与原生 ID |
| Q11a | 合成 ID | `gemini_call_<contents>_<parts>`，前缀识别 |
| Q11b | 合成 ID 回调 | `WithToolUseIDGenerator(prefix, gen)` |
| Q12 | 工具结果 | 结构化解封装（`output` / `error`） |
| Q12a | 工具结果保真 | native `function_response` 保存原文，未修改时原样写回 |
| Q13 | schema 方言 | 最初：OpenAPI 方言整项报损省略 |
| Q13a | schema 方言 | 两套字段一律原样携带，不翻译 |
| Q14 | `finishReason` | 初版映射 |
| Q14a | `finishReason` | 对齐既有约定：`OTHER` 报损；`refusal` 编码不报损；IR `other` 为结构 error |
| Q15 | 多候选与安全元数据 | 只取 `candidates[0]`；`safetySettings` native 保留；其余报损 |
| Q16 | 服务端工具 | 声明走 `source: google` 的 native tool；历史 part 本期不进 IR |
| Q17 | 流式签名 | (S2) 放宽 §5.2，接受 `signature_delta` |
| Q18 | 媒体边界 | 只收图片与 PDF |
| Q19 | 请求侧范围 | 见 §5.1、§5.2 |
| Q20 | usage | `OutputTokens = candidates + thoughts` |
| Q21 | 跨面向量 | 6 对全覆盖；`spec/21` 扩为 4×4 |
| Q22 | 交付切片 | 增加 Wave 0；向量总数断言逐 PR 同步 |
| Q23 | 流式抓包 | 无实测数据；按 SDK fixture 设计，标注待实测 |
| Q25 | 连续同角色 | 编码合并，含工具结果的消息除外 |
| Q26 | 请求体缺 `model` | `WithRequestModel` |
| Q27 | 流式 profile | 见 §5.5 |
| Q28 | 消息细则 | 见 §5.1、§5.3、§5.4 |
| Q29 | native kinds 跨面报损 | 见 §5.6 |
| Q30 | spec/18 语言 | 英文 |
| Q31 | 附加交付物 | 网关指南、分片语料、README、术语表 |
| Q32 | 跨 provider 签名 | 原样携带；网关清除；来源标记为后续候选 |
| Q33 | grounding 引用 | 3.4.0 不投影；P2a（2026-12-20）改为显式入口的非文档伴随投影，默认仍不投影（见 §2.9） |
| Q34 | 规范快照 | Developer API `v1beta` |

**访谈中没有以问题形式提出、在复核时直接更正的事项**：第二轮 Q12 / Q13 的选项正文出现输出乱码，已当场重述；第二轮获批的 8 条中有 4 条经复核修订（Q10 的理由、Q11、Q12、Q13）。
