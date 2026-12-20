<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# 音频输入内容块设计方案

**日期：**2026-11-30  
**状态：**已批准并实现（规范 3.5.0，IR 契约 0.3.0）；已在 `feat/audio-input` 分支提交并推送 PR #97，未调用厂商 API 实测。
**范围：**oxa 的请求侧音频输入；五语言实现；Chat Completions、Codex 已实现的 Responses 音频形态、Gemini `generateContent`。本文假设各语言同步交付。  
**关联决策：**`docs/decisions/audio-input.md`；规范见 `spec/19`。

## 1. 目标与结论

在 IR 中增加请求侧 `AudioBlock`，使 CC、Responses 和 Gemini 三个 face 能表示音频输入，并在目标协议和音频来源可表达时通过 IR 转换。面向 Anthropic Messages 和 Jev 时，按既有 loss 契约报告无法表达的音频，由调用方决定是否继续转发。

首期的通用互通能力是 **WAV / MP3 的内联音频**：CC `input_audio`、Codex 的 Responses `input_audio.audio_url`、Gemini `inlineData` 可以在可表示的交集上转换。Responses `file_id` 和 Gemini `fileData.fileUri` 应保留并支持各自同面往返，但不假定跨供应商可用。Gemini 和 Codex 可承载其他音频 MIME，能否发送到具体目标模型由调用方确认。

预计 **30–52 人日**，含规范、golden vectors、Go/TS/Python/Rust/C++、回归和文档，估算误差约 ±40%。先前 **24–40 人日**仅覆盖普通用户消息；本次增加普通及自定义工具结果中的音频处理，增量约 **6–12 人日**。单人串行约 6–11 个工作周，取决于真实后端验证及评审。Codex 是首期 Responses 音频输入协议形态的基线，公开 SDK 是否同步不作为阻碍；但公共服务或具体模型是否接受仍需实测，不能把客户端实现当成服务端保证。

### 1.1 范围

| 包含 | 不包含 |
|---|---|
| user message 中有序的文本与音频；多个音频；内联数据；供应商文件引用 | 音频生成、音频响应内容块、音频/文本的新增流式输出协议 |
| CC、Responses、Gemini 的请求 decode/encode、同面及跨面测试 | STT、TTS、转码、音频解码、上传/下载、URL 抓取 |
| 其他 face 接收 IR 时的报损；五种语言 JSON IR | 依据模型名称内置能力表、凭 model 自动改写或选路 |
| Responses `function_call_output` 和 `custom_tool_call_output` 中的音频，支持 inline 和 file ID | 本期不引入 system/developer/assistant 音频，除非进一步确认 Codex 实际请求要求 |
| 现有文本响应及文本流转换保持可用 | Codex 客户端的录音、上传、历史存储、音频校验、token 预算及重试属于库外职责 |

首期不新增音频流事件。带音频输入的请求仍可由现有代码处理文本响应和已有的文本流；实际模型能否以该组合工作由服务端决定。

## 2. 事实依据与支持边界

| face | 输入形态及证据 | 本方案承诺 |
|---|---|---|
| CC | [OpenAI 官方 API](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create)：`input_audio` 中有 base64 `data`、`format` 为 `wav` / `mp3` | user message 中 WAV/MP3 输入的转换 |
| Responses | [Codex 内容模型](https://github.com/openai/codex/blob/ae78265f08244e7543e783f217a8b07102653208/codex-rs/protocol/src/models.rs#L967)和 [mock 测试](https://github.com/openai/codex/blob/ae78265f08244e7543e783f217a8b07102653208/codex-rs/core/tests/suite/scenarios_audio_file_tests.rs#L17)实现 `audio_url` 或 `file_id`；[公开 Python SDK](https://raw.githubusercontent.com/openai/openai-python/main/src/openai/types/responses/response_input_content_param.py)消息输入类型尚未列出 audio | 明确称为 **Codex-compatible Responses 形态**；做到 oxa 端协议转换，但不把它描述成所有公共 `/v1/responses` 模型的已验证稳定能力 |
| Gemini | [generateContent API](https://aistudio.google.com/api-reference/generate-content)定义 `inlineData`、`fileData` 和 MIME 字段；本仓库 [spec/18](../../spec/18-mapping-google-gemini.md)目前尚不支持音频 | user content 的音频 inline/fileData；目标模型及格式支持由调用方验证 |
| Anthropic Messages | [原生请求类型](https://github.com/anthropics/anthropic-sdk-python/blob/main/src/anthropic/types/content_block_param.py)未列 audio；[OpenAI 兼容层](https://platform.claude.com/docs/en/cli-sdks-libraries/libraries/openai-sdk)明确拒绝 `input_audio` | 不能发明音频块；目标编码时省略音频并报 loss |
| Jev | [spec/17](../../spec/17-systemone-jev.md)是评估协议映射 | 按 N-JEV-10 等既有语义及粒度报损 |

公有 Responses 的实际接受范围、data URL 是否只允许某些 MIME、文件权限和模型支持尚需单独验证。Codex 的 [音频预处理](https://github.com/openai/codex/blob/ae78265f08244e7543e783f217a8b07102653208/codex-rs/utils/audio/src/lib.rs#L278)要求 `audio_url` 为含 base64 的 data URL；[测试](https://github.com/openai/codex/blob/ae78265f08244e7543e783f217a8b07102653208/codex-rs/utils/audio/src/audio_preparation_tests.rs#L9)明确将普通 HTTPS 音频 URL 替换为文本占位符。另有独立的 `file_id` 引用。这个事实限定 Codex 客户端行为，不证明所有服务端拒绝远程 URL。oxa 首期只支持 data URL 和 file ID，不访问网络。Evals 的 `input_audio: {data, format}` 是另一个已出现的类型，不自动当作本方案的 Responses wire 形态。

## 3. 备选与选择

1. **各 face 原始字段透传：**初期编码较少，但其他 face 无法理解音频语义，不符合跨协议转换的核心目标。
2. **统一 `AudioBlock` 并区分来源（推荐）：**内联音频作为通用语义；文件引用携带来源和引用类型。相同数据可以跨面转换，同时禁止伪造文件访问能力。
3. **通用 `MediaBlock` 一次重构所有媒体：**未来可统一 image/document/audio，但会扩大既有行为及迁移范围，本次收益不足以抵消回归成本。

以下具体数据结构为**设计提案**；提交规范前需要根据仓库 schema/version 规则与五语言公开 API 最终敲定。

## 4. IR 设计

### 4.1 结构

`AudioBlock` 出现在请求侧 user message 的普通内容、`ToolResultBlock.Content` 或 `CustomToolResultBlock.Output` 数组中，保持各自内容顺序。扩展 [spec/13](../../spec/13-custom-tools.md) 当前仅允许 text/image 的 custom 结果约束；字符串与数组的区别保持不变，工具结果必须遵循 INV-3/INV-4 的 ID 和类型匹配。`source` 为可区分的联合类型：

```json
{
  "type": "audio",
  "source": {
    "type": "inline",
    "media_type": "audio/wav",
    "data": "QQ=="
  }
}
```

```json
{
  "type": "audio",
  "source": {
    "type": "reference",
    "provider": "openai",
    "reference_type": "file_id",
    "value": "file_example"
  }
}
```

```json
{
  "type": "audio",
  "source": {
    "type": "reference",
    "provider": "google",
    "reference_type": "file_uri",
    "value": "https://example.test/provider-file",
    "media_type": "audio/mpeg"
  }
}
```

| 字段 | 规则 |
|---|---|
| `source.type` | 必须为 `inline` 或 `reference`；两者字段互斥 |
| `inline.media_type` | 必填、非空的 `audio/*` MIME 字符串；保留原值，编码时以受控别名表识别可映射格式 |
| `inline.data` | 必填、非空 base64 字符串；按现有媒体约定视作不透明内容，不解码、不重编码、不判断音频是否真实可播放 |
| `reference.provider` | `openai` 或 `google`；标识引用所属 provider，不表示调用方一定有访问权 |
| `reference.reference_type` | 当前仅 `openai/file_id` 或 `google/file_uri` 组合合法 |
| `reference.value` | 非空、不透明；不解析其内容、不推断跨账号可访问性 |
| `reference.media_type` | 可选；Google `file_uri` 在对应映射要求的情况下保留 MIME；OpenAI `file_id` 不要求可推断 MIME |
| `native` | 可选；仅保存规范允许、已识别的来源元数据，不能用来保存未知字段或替代 block 内容 |

保持 inline MIME 原样，避免无故改变 Gemini 同面输入。CC 格式名及 Responses data URL 前缀按确定规则规范化输出，保证**音频内容语义和 base64 字符串**保真；不默认承诺所有 data URL 前缀大小写或 JSON 文字形式的字节级往返。若后续需要原始拼写无损回放，应明确 native annotation 的值一致性和失效条件后另行增加，不能回放与已修改 block 不一致的数据。

`AudioBlock` 不进入响应侧 `Block` union 或流式事件 schema。schema、所有语言的 sealed variant、IR JSON 编解码与验证都要一起更新；根据项目现行版本策略发布 IR contract/版本迁移说明。现有穷尽匹配者需增加处理分支。

### 4.2 格式与不变量

- CC `format: "wav"` ↔ `audio/wav`；`"mp3"` ↔ `audio/mpeg`。对 `audio/x-wav`、`audio/wave`、`audio/vnd.wave`、`audio/mp3` 等别名，建议按小写忽略大小写进行映射识别；IR 保留原 MIME，映射到只有 `wav/mp3` 的目标时说明 MIME 标签规范化，不把它宣传为原始字段字节级保真。别名表需规范与 vectors 固定；不猜测 codec 或转码。
- 不支持的 MIME 仍可保存在 IR；只有编码到不能表示该 MIME 的 face 时，对整个音频块报 `unsupported-semantic` 并省略。不能将 `audio/ogg` 冒充 `audio/mpeg`。
- 不下载 URI、不将 `file_id` 当成 URL、不跨 provider 改写引用。相同 provider 的账号、权限或过期问题也由调用方负责。
- 已知字段缺失、类型错误或来源字段冲突，按具体 face 的结构规则返回 error；一个结构合法但目标不能表达的媒体、格式或来源，应按 [spec/02](../../spec/02-loss-policy.md) 报 loss。无论何种情况，不把音频数据或 URI 内容放入 loss detail。
- user message、普通工具结果和 custom 工具结果覆盖 Codex 已确认的请求输入位置；system/developer/assistant 中的音频没有纳入已核实范围。其他位置的可解析音频按对应 face 语义报损。各类工具调用和结果必须继续满足 INV-3/INV-4。

## 5. Face 映射

以下 `AAA...` 仅为示意，黄金向量应使用短小有效的合成数据。顺序为输入消息的块顺序；未展示的外层请求字段沿用现有映射。

### 5.1 CC

```json
{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"}}
```

- **Decode：**user `input_audio` 的 `wav`/`mp3` → inline `AudioBlock`；保留数据字符串及与它相邻的 text 顺序。缺失对象、必要字段缺失或类型错误按规范定义为结构错误；未知 `format` 的处理作为合法但不可映射值固定为整块 `unsupported-semantic` loss。
- **Encode：**inline 音频且 MIME 对应 WAV/MP3 → `input_audio`；非映射 MIME、reference，以及其他不支持位置 → 每块一条 `unsupported-semantic` loss。存在音频时使用 content parts 数组。
- 对普通和 custom 工具结果中的音频，若 CC 工具结果形态不能表达该音频则逐块报损并保留其余内容；不把工具结果改写为 user 音频消息，也不伪造工具类别。非音频结果沿用既有映射。
- 不添加 CC 音频生成 `audio`/`modalities` 配置，也不支持 assistant 历史音频。

### 5.2 Responses：Codex-compatible 输入形态

```json
{"type":"input_audio","audio_url":"data:audio/wav;base64,QQ=="}
```

```json
{"type":"input_audio","file_id":"file_example"}
```

- **Decode：**user message content 中 `audio_url` 的受支持 data URL → inline `AudioBlock`；`file_id` → `provider=openai`、`reference_type=file_id` 的 reference。两个字段必须互斥。首期不承诺普通 `https:` `audio_url`；其可解析但无法映射的形式报整块 loss，绝不请求该 URL。是否可以扩展需要后端证据和明确的来源语义。
- **Encode：**inline → `audio_url` data URL；OpenAI file ID → `file_id`。Google URI 等来源 → 整块 loss。user message 使用 content parts 数组，维持相邻 text/audio 顺序。
- 此 wire 类型的实现依据是 Codex；Responses SDK 公共 input union 存在差异。文档、fidelity matrix、发布说明必须将此能力标记为 **Codex-compatible；公开 API 的模型/端点兼容性未验证**。
- **工具结果：**`function_call_output.output` 数组中的 `input_audio` ↔ `ToolResultBlock.Content` 中的 `AudioBlock`；`custom_tool_call_output.output` 数组中的 `input_audio` ↔ `CustomToolResultBlock.Output` 数组中的 `AudioBlock`。保留 text/audio 顺序、`call_id`、普通与 custom 类别，及 custom 的字符串/数组区别。两种 source 均支持 `audio_url` data URL 和 `file_id`；按字段级审计未知字段。现有 [Codex mock 场景](https://github.com/openai/codex/blob/ae78265f08244e7543e783f217a8b07102653208/codex-rs/core/tests/suite/scenarios_audio_file_tests.rs#L89)覆盖这两类工具结果；服务端是否接受仍取决于模型及后端。
- **格式基线：**Codex 音频预处理识别 WAV、MP3、M4A/MP4、WebM、OGG 及其已实现别名，参见 [Codex MIME 列表](https://github.com/openai/codex/blob/ae78265f08244e7543e783f217a8b07102653208/codex-rs/utils/audio/src/lib.rs#L129)。oxa 保留 `audio/*` MIME 与不透明数据，因此能表示这些格式；不复制 Codex 的 base64 解码、媒体有效性验证、大小限制和转码逻辑。前者是 wire 表达对齐，后者属于客户端行为差异。

### 5.3 Gemini `generateContent`

```json
{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}
```

```json
{"fileData":{"mimeType":"audio/mpeg","fileUri":"https://example.test/provider-file"}}
```

- **Decode：**user part 的 `inlineData` 中 `audio/*` → inline；`fileData` 中 `audio/*` → `google/file_uri`，保留 MIME。不是音频的其他不支持媒体仍按现有 N-GM-18 整 part 报损。
- **Encode：**inline → `inlineData`；Google file URI + MIME → `fileData`；OpenAI file ID 等不匹配来源 → 整块报损。
- 普通 `functionResponse.parts` 的音频 ↔ `ToolResultBlock.Content` 音频；遵循 [N-GM-9](../../spec/18-mapping-google-gemini.md) 已有的 response 派生文本、`parts` 顺序及调用匹配规则。自定义工具结果在 Gemini 的既有映射若不可表示，则按现有整项 loss，不伪装成普通工具结果。只做字符串和结构变换，不判断目标模型实际接受的 MIME、编码或文件 URI。

### 5.4 Anthropic 与 Jev

- **Anthropic encode：**对于每个普通音频块按原顺序记一条 `unsupported-semantic`，省略该块；文本继续按现有规则编码。Anthropic 输入方向不引入虚构的音频类型。
- **Jev：**遵循 [N-JEV-10](../../spec/17-systemone-jev.md) 等已有按消息或内容定义的粒度，避免重复报损；不强制所有 face 使用相同 loss 数量。
- 当转换造成目标消息没有可表达内容时，沿用或在 mapping 中补充可机械验证的空内容处理，且保留原有 loss。不能通过合成“转写内容”掩盖丢失；不能因为语义丢失违反项目契约而直接让库报错。若对应协议不接受空内容，调用方应检查 loss 后拒绝上游请求。具体每个 face 的空消息 wire 形态须在规格与 golden vectors 中逐一固定，并验证其与现有结构要求相容。

## 6. 跨协议转换矩阵

| IR 音频来源 | 目标 CC | 目标 Responses（Codex-compatible） | 目标 Gemini | Anthropic / Jev |
|---|---|---|---|---|
| inline WAV/MP3 | 输出 `input_audio` | 输出 data URL | 输出 `inlineData` | loss，省略音频 |
| inline 其他 `audio/*` | loss | 按可表示的 data URL 输出；模型支持不作保证 | 输出 `inlineData`；模型支持不作保证 | loss，省略音频 |
| OpenAI `file_id` | loss；不能下载 | 输出同一 `file_id`；可访问性不保证 | loss；不能跨 provider 引用 | loss，省略音频 |
| Google `file_uri` | loss；不能下载 | loss；不能假定 Responses 能访问 | 输出相同 URI 和 MIME；可访问性不保证 | loss，省略音频 |

此表针对普通 user message。普通工具结果的音频，Responses 可在 `function_call_output` 保留，Gemini 在 `functionResponse.parts` 可表达时保留，CC/Anthropic 对不支持部分报损；custom 工具结果在 Responses 可保留，Gemini 按既有 custom 结果整体不支持的语义报损，CC/Anthropic 对无法表达的音频报损。只转换已确认的目标位置，不把 tool result 变成 user message。来源引用限制与上表相同。

图中的“输出”只表示 oxa 能组装目标 wire，并不保证目标服务端或模型接受该数据。跨 face 的 loss 由 source decode 与 target encode 各自生成后按现有规范顺序合并；原路径不添加自创阶段前缀。

## 7. 兼容性、安全与资源

- **兼容性：**新增 IR 变体会影响 sealed enum 的穷尽匹配、JSON schema 消费方和五语言公共类型。修改前评估版本策略、IR contract version、迁移指南和跨版本向量；无需预设主版本号。
- **未知字段：**按现有字段审计记录 `unmapped-field`；若整个音频块已记录 `unsupported-semantic` 且丢弃，不重复记录其内部字段。loss 顺序及路径按现有 [spec/02](../../spec/02-loss-policy.md) 规则执行。
- **隐私：**loss、错误、日志、测试输出不得包含音频 base64、data URL、文件 URI 或 ID；需要定位时用字段路径与固定 detail。向量只用合成短 payload。
- **内存：**base64 长度约为原始字节的 4/3；10 MiB 音频约 13.33 MiB base64，尚不含 JSON 和中间复制。首期沿用现有 JSON 文档式 API，不宣称常量内存或零拷贝；尺寸限制与网关日志策略由调用方负责。
- **模型适配：**即使格式可映射，目标模型仍可能拒绝。oxa 不做能力探测、计费估计、回退或自动调用语音转写。

## 8. Golden vectors 与验收

完成以结果工件为准，不以实现者口头说明为准。具体 vector 数量由规范设计决定，至少覆盖：

1. **同面：**CC WAV/MP3；Responses data URL/file ID；Gemini inline/file URI 和多个支持 MIME；保持数据及消息顺序。
2. **跨面：**CC WAV/MP3 → Responses/Gemini 及反向；Responses ↔ Gemini；混合 text/audio/text 与多音频。
3. **来源限制：**OpenAI file ID → CC/Gemini 报损；Google URI → CC/Responses 报损；其他 MIME → CC 报损；无法表达时 Anthropic 和 Jev 按各自粒度报损。
4. **结构及审计：**缺字段、错类型、两种 source 同时出现、未知 format、空值、未知字段、data URL 变体、audio 以不支持角色出现。
5. **Codex 工具结果：**普通和 custom 工具结果中的 inline/file ID，同面往返、混合 text/audio 顺序、ID 和类别匹配、字符串/数组区别；普通工具结果与 Gemini 的跨面；目标不支持时精确报损；所有音频被省略后的空结果。
6. **格式基线：**WAV、MP3、M4A/MP4、WebM、OGG 及 Codex 的 MIME 别名；不误认 oxa 做音频有效性验证。
7. **边界：**消息全部音频且目标不支持；空 content 回退及 loss 顺序；多块中只丢一块；不在 detail 复制音频；原有文本流和非音频向量不回归。
8. **共享覆盖：**每种语言都执行同一批相应 face 与 cross vectors；manifest 更新并检查；每种语言至少一次 IR JSON schema 的 round-trip 和不合法结构校验。

运行 `make vectors`、Go 的测试与 lint，并按项目各语言 CI 的现行命令执行格式、构建、完整测试。增加真实 API 冒烟前，先约定账号、目标模型、格式、费用及数据来源；未实测时在发布说明中保留限制，不将 mock 测试描述为服务端支持证明。

## 9. 工作量与推进顺序

| 工作单元 | 人日 | 交付与验收 |
|---|---:|---|
| 规范与 schema | 5–8 | 更新 spec/01、02、10/11/12/13/17/18、21 与 IR schema；覆盖普通/custom 工具结果及版本迁移 |
| Golden vectors | 4–6 | 消息及工具结果正反例、确定的 loss/path/order，manifest 可验证 |
| Go 参考实现 | 6–9 | IR JSON、三 face 请求/工具结果映射、其他 face 报损、共享向量及回归通过 |
| TS / Python / Rust / C++ | 12–20 | 四语言完成对应 IR、映射、报损及共享向量 |
| 集成、文档和评审修复 | 3–9 | 五语言现行 CI、消费者迁移、兼容性边界及最终审查 |
| **合计** | **30–52** | 五语言全部完成；真实厂商权限/额外业务接入未计入 |

工作单元依赖遵循仓库契约：**规格 → vectors/manifest → 参考实现 → 其他语言 → 集成验证**。可按语言逐个交付 reviewable 变更，但整体承诺只有五语言与共享向量通过后才算完成。每个单元开始前确定输入边界、唯一产物、机械验收、运行超时和停止/清理条件；不要求后台任务或子代理。需要独立审查时，当前会话自审不能替代独立审查。

## 10. 需要评审定案的事项

1. 已确定：首期以 Codex 实现的 Responses 音频输入 wire 为基线，含用户消息、普通及自定义工具结果；公开 SDK 是否同步不作为前置条件。
2. `AudioBlock.source` 的公开 JSON 表达及版本策略；特别是 `openai/file_id` 和 `google/file_uri` 的来源约束。
3. 各目标 face 的工具结果报损粒度、空结果和调用匹配；不得通过改变角色或工具类别模拟目标协议支持。
4. 当目标无法表达整条音频消息时，各 face 的空内容输出及调用方 loss 策略，须与现有 loss-policy 契约相容。
5. 若要承诺真实服务端兼容，选定模型与后端，分别验证 Responses data URL、file ID、普通及 custom 工具结果，以及 Gemini inline/file URI。没有这些实测时仍可实现 wire 转换，但发布说明不能承诺服务端接受。

## 11. 实现结果（2026-11-30）

- 规范：新增 `spec/19-audio-input.md`，更新 IR schema、Chat/Responses/Anthropic/Custom Tools/Jev/Gemini 映射与能力矩阵；规范版本 3.5.0，IR 契约保持 0.3.0。
- 共享向量：新增用户音频、Responses 普通/自定义工具结果、Gemini `functionResponse.parts`、来源/格式/远程 URL/未知字段报损、跨面报损；总数 779，manifest 校验通过。
- 五语言：Go、TypeScript、Python、Rust、C++ 均完成 `AudioBlock`、请求/工具结果映射与不支持目标报损；各自全量测试通过。
- 验证：`make vectors`（779/779）、Go `go vet`/全量测试、TypeScript generate/check/fmt/413 tests、Python 275 tests、Rust fmt/全量测试、C++ 19/19 tests。
- 未验证：真实 OpenAI/Gemini API 的模型兼容性、真实 `file_id`/`file_uri` 可访问性；未进行跨语言之外的独立代码审查。
