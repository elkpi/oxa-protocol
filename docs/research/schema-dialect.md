<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# Schema 方言兼容：事实核对记录

检索日期：2026-12-08；2026-12-22 增补 strict 模式清单的原文逐条核对（见 S4、S5 的「2026-12-22 增补」）。本文只记录实现 `spec/24` 时依据的公开来源与可复核的事实。摘录经自动化抓取工具取得，个别措辞可能在转述中失真；扩展关键字表之前应回到原文逐条核对。仓库侧对应的规范是 `spec/24-schema-dialect-compatibility.md`，设计决策见 `docs/decisions/schema-dialect.md`。

## 1. 结论

- Gemini 有两种 schema 载体，方言不同：`parameters` / `responseSchema` 使用 OpenAPI 3.0 子集的 `Schema` 对象，`type` 是大写枚举名；`parametersJsonSchema` / `responseJsonSchema` 接受 JSON Schema，并有明确的已支持属性清单。
- 两边重叠的部分（`type` 的大小写、`nullable`、`format: "enum"`、整数字符串约束）可以用文档支持的规则等价改写；其余专有关键字没有等价表示，必须显式报损。
- 提供方对 JSON Schema 的支持范围是宿主相关、且随模型代际变化的。oxa 只能核对「有公开清单」的宿主，不能推断模型行为。

## 2. 来源与事实

### S1 Gemini API 参考：`Schema`

- <https://aistudio.google.com/api-reference/caching>（`Schema` 对象；`https://ai.google.dev/api/caching#Schema` 重定向至此）
- 字段：`type`、`format`、`title`、`description`、`nullable`、`enum`、`items`、`maxItems`、`minItems`、`properties`、`required`、`minProperties`、`maxProperties`、`minimum`、`maximum`、`minLength`、`maxLength`、`pattern`、`example`、`anyOf`、`propertyOrdering`、`default`。
- `type` 取值：`TYPE_UNSPECIFIED`（"Not specified, should not be used."）、`STRING`、`NUMBER`、`INTEGER`、`BOOLEAN`、`ARRAY`、`OBJECT`、`NULL`。
- `format`："The format of the data. Any value is allowed, but most do not trigger any special functionality."
- `enum`："Possible values of the element of Type.STRING with enum format."
- `anyOf`："The value should be validated against any (one or more) of the subschemas in the list."
- `propertyOrdering`："Not a standard field in open api spec. Used to determine the order of the properties in the response."
- `default`："Per JSON Schema, this field is intended for documentation generators and doesn't affect validation."
- `maxItems`、`minItems`、`minProperties`、`maxProperties`、`minLength`、`maxLength` 的参考类型是 `string`（proto `int64` 的 JSON 映射）。

### S2 google-genai SDK：`types.py`

- <https://raw.githubusercontent.com/googleapis/python-genai/main/google/genai/types.py>
- `SchemaDict` 在 S1 的字段之外还有 `additionalProperties`（"Can either be a boolean or an object"）、`$defs`（"Only allowed at the root of the schema."）、`$ref`。`format` 的说明："For `NUMBER` type, format can be `float` or `double`."
- `FunctionDeclarationDict.parameters`："Describes the parameters to this function in JSON Schema Object format. Reflects the Open API 3.03 Parameter Object." 示例使用 `type: OBJECT`、`type: STRING`。
- `FunctionDeclarationDict.parameters_json_schema`："Describes the parameters to the function in JSON Schema format."，"This field is mutually exclusive with `parameters`."
- `GenerateContentConfig.response_json_schema`：
  - "This is an alternative to `response_schema` that accepts JSON Schema."
  - "While the full JSON Schema may be sent, not all features are supported."
  - 已支持属性：`$id`、`$defs`、`ref`（即 `$ref`）、`$anchor`、`type`、`format`、`title`、`description`、`enum`（for strings and numbers）、`items`、`prefixItems`、`minItems`、`maxItems`、`minimum`、`maximum`、`anyOf`、`oneOf`（interpreted the same as `anyOf`）、`properties`、`additionalProperties`、`required`；另允许非标准的 `propertyOrdering`。
  - "If `$ref` is set on a sub-schema, no other properties, except for than those starting as a `$`, may be set."
  - "Cyclic references are unrolled to a limited degree and, as such, may only be used within non-required properties."
- `GenerateContentConfig.response_schema`："If `response_schema` doesn't process your schema correctly, try using `response_json_schema` instead."

### S3 Gemini 结构化输出指南

- <https://aistudio.google.com/docs/structured-output>
- "Gemini's structured output mode supports a subset of the JSON Schema specification."
- `type` 支持 `string`、`number`、`integer`、`boolean`、`object`、`array`、`null`；为空值时写成类型数组（如 `{"type": ["string", "null"]}`）。
- 对象：`properties`、`required`、`additionalProperties`。字符串：`enum`、`format`。数字与整数：`enum`、`minimum`、`maximum`。数组：`items`、`prefixItems`、`minItems`、`maxItems`。
- 不强制：`minLength`、`maxLength`、`minProperties`、`maxProperties`、`uniqueItems`、`contains`、`minContains`、`maxContains`——"the API automatically strips and ignores them during request normalization rather than returning an error"。"minItems and maxItems are enforced."
- 示例使用 `anyOf` 与 `$defs` / `$ref`。
- 标注为 Preview，"available only to Gemini 4 and Gemini 3 series models"。

### S4 Anthropic 结构化输出

- <https://platform.claude.com/docs/en/build-with-claude/structured-outputs>
- 支持：基础类型（含 `null`）；`enum` 与 `const`（仅字符串、数字、布尔、null）；`anyOf` 与 `allOf`（除下列例外）；`$ref`、`$defs`、`definitions`；`default`；`required` 与 `additionalProperties`（对象须为 `false`）；列出的字符串 `format`；数组 `minItems`（仅 0 和 1）。
- 不支持：递归 schema；`oneOf`；`not`；与 `type`、`properties` 等并列的 `anyOf`；相互冲突或含嵌套组合的 `allOf`；枚举内的复杂类型；外部 `$ref`；数值约束（`minimum`、`maximum`、`multipleOf`）；字符串约束（`minLength`、`maxLength`）；`minItems` 0/1 之外的数组约束；非 `false` 的 `additionalProperties`。
- "If you use an unsupported feature, you'll receive a 400 error with details."
- "JSON outputs and strict tool use share the listed JSON Schema limitations."
- `output_config.format` 的示例不带 `name`。

**2026-12-22 增补**（来源：<https://platform.claude.com/docs/en/build-with-claude/structured-outputs/schema-rules>）：

- 支持清单原文逐条核对，与上面记录一致；字符串 `format` 允许值为 `date-time`、`time`、`date`、`duration`、`email`、`hostname`、`uri`、`ipv4`、`ipv6`、`uuid`（含 `uri`）。
- `pattern` 的正则内容另有限制：不支持组反向引用（`\1`）、先行/后行断言（`(?=...)`、`(?!...))`）、词边界（`\b`、`\B`）、大范围的复杂 `{n,m}` 量词。oxa 不解析正则内容，这类非法性只能由宿主运行时报 400。
- "Recursive schemas" 明确列在不支持清单（返回 400），与 OpenAI 支持递归形成对照。
- 同层禁令原文："`anyOf` in the same schema object as keywords such as `type` or `properties` (annotations such as `title` and `description` are fine)"——即 annotation 类成员（`title`、`description`）与 `anyOf` 同层可以。
- `allOf` 两条例外原文：成员相互冲突（例如不同 `type` 值）不支持；`allOf` 含两个及以上成员且其中之一直接包含 `$ref`、`anyOf` 或 `allOf` 不支持。
- 数值约束、字符串约束、`minItems` 0/1 之外的数组约束、非 `false` 的 `additionalProperties` 均返回 400。
- 另有编译复杂度限制（参数总数、grammar 大小、180 秒编译超时）与 24 小时 grammar 缓存；这些是数量与延迟限制，不属于关键字子集，oxa 不校验。

### S5 OpenAI 结构化输出

- <https://developers.openai.com/api/docs/guides/structured-outputs>
- "Structured Outputs supports a subset of the JSON Schema language."
- 严格模式：所有字段必须在 `required` 中，对象须 `additionalProperties: false`，可选值用与 `null` 的联合表示。
- 不支持：`allOf`、`not`、`dependentRequired`、`dependentSchemas`、`if`、`then`、`else`；微调模型另不支持字符串、数字、数组的若干约束关键字。
- 嵌套 10 层、5000 个属性等规模限制。

**2026-12-22 增补**（同页现行版本逐条核对）：

- 支持的类型清单原文："string、number、boolean、integer、object、array、enum、anyOf"。`oneOf` 既不在支持清单也不在不支持清单——白名单语义下视为不支持（现行 2024 年版指南曾明说不支持）。
- 支持的约束原文：字符串 `minLength`、`maxLength`、`pattern`、`format`（允许值 `date-time`、`time`、`date`、`duration`、`email`、`hostname`、`ipv4`、`ipv6`、`uuid`）；数字 `multipleOf`、`maximum`、`exclusiveMaximum`、`minimum`、`exclusiveMinimum`；数组 `minItems`、`maxItems`（无值域限制）。
- 根规则原文："Root objects must not be `anyOf` and must be an object"——根必须是 `type: "object"`，不能是 `anyOf`；判别联合只能嵌在对象内部。
- "All fields must be `required`"：对象的每个属性都必须出现在 `required` 中，可选值用 `type` 数组加 `null` 表示；`additionalProperties: false` "must always be set in objects"（缺失同样不被接受）。
- "`$defs`/definitions are supported"，`$ref` 支持，且 "Recursive schemas are supported"——官方示例含 `"$ref": "#"` 根递归与 `$defs` 自引用（必需属性路径上的环也接受，如 `linked_list` 示例）。
- `const` 未列入支持清单，但规模限制条款写有 "string values in `enum` and `const` can total up to 120,000 Unicode code points"，说明 API 接受 `const`；`enum` 支持清单明确列出，但规模条款只量化字符串长度，未列出复合取值。按白名单语义（未核实即拒）把 OpenAI 表 `enum` 元素与 `const` 值都限定为标量 `string`/`number`/`boolean`/`null`（与 Anthropic 的取值域一致）记入。待实现核对时若有出入再修正。
- `patternProperties` 只出现在「微调模型额外不支持」清单中，基础模型是否接受无明文；白名单语义下不计入支持表。
- `description` 在官方示例与 Tips 中广泛使用，视为支持的 annotation；`title`、`default`、`examples` 未出现于该指南，白名单语义下不计入。
- 另有复杂度限制：5000 属性、10 层嵌套、120,000 码点、1000 个 enum 值——数量限制，不属于关键字子集，oxa 不校验。
- 指南提供本地 lint 工具（`lint_schema` / `lintSchema`）并要求附带 `job_input_rules.json`；机器可读规则文件本身未能抓取到，若日后取得可据其精化关键字表。
- 该指南仅说明 `$ref`/`$defs` 受支持且示例为文档内引用，未单列外部 `$ref` 的限制；N-SC-20 rule 6 的外部 `$ref` 拒绝原文证据来自本文件 S4 的 Anthropic schema-rules，oxa 按该规则将其同时应用于 Table O 与 Table A。

## 3. 由事实得到的实现决定

| 决定 | 依据 |
|---|---|
| 来源方言只由 IR 上已有的 Gemini 原生注解判定；没有注解即按 IR 契约视为 JSON Schema | S2 两个 `parameters` 字段互斥，解码时已记录来源成员 |
| 目标是 Gemini 且来源不是它的 OpenAPI 宿主时，优先写 JSON Schema 载体，其次回落到 OpenAPI 宿主并改写 | S2 "try using `response_json_schema` instead"；设计稿要求优先可保留原文的载体 |
| `type` 总是规范到目标宿主的大小写，不依赖「小写也被接受」 | S1、S2 均没有小写被接受的说明 |
| `nullable`、`format: "enum"`、整数字符串约束可改写 | S1 对 `enum`、`nullable` 的定义；S3 的类型数组；S1 的 `string` 类型约束字段 |
| 其它 `format` 值、`example`、`propertyOrdering` 报损 | S1 无 JSON Schema 对应物，或语义不同（S1 `propertyOrdering` 影响输出顺序；S4、S5 对 `format` 有各自的强制规则） |
| JSON Schema 载体的额外结构规则（`$ref` 的兄弟成员、`$defs` 仅限根、`enum` 元素类型）纳入核对 | S2 明文 |
| 本期不对 OpenAI、Anthropic、Interactions 目标做关键字子集核对，只做 JSON Schema 结构合法性校验 | S4、S5 的清单只覆盖部分宿主，且区分严格与非严格模式；没有完整清单的宿主不能推断 |
| **2026-12-22**：Level 2 对 `json-schema` 目标脸启用宿主关键字子集校验——OpenAI 两脸按站点 `strict` 标志门控启用 S5 子集，Anthropic 的 `output_config.format` 恒启用 S4 子集、工具仅在 `strict: true` 时启用；Gemini GJ 宿主补「环仅限非必需属性」校验；Interactions 无公开清单，继续不做 | S4/S5 的「2026-12-22 增补」；S2 的 cyclic refs 说明 |

## 4. 未核实，未进入实现

- Gemini OpenAPI 宿主是否接受小写 `type`。Vertex AI 的 REST 参考历史上写有 "lowercase values are also accepted"，本次无法抓取该页面核对现行措辞。
- `additionalProperties`、`$defs`、`$ref` 是否属于 REST 的 `Schema` 对象：只在 SDK 的 `SchemaDict` 里看到，S1 的摘录未列出。因此它们不计入 OpenAPI 宿主的可接受表。
- OpenAI 非严格模式下未知关键字是被忽略还是被拒绝；Anthropic 非严格工具的 `input_schema` 是否适用 S4 的清单。
- Interactions 的 `parameters` 与 `schema` 的确切支持清单。`docs/research/google-interactions.md` 只记录了「JSON Schema 子集、若干关键字不被强制」。
- 整数 `format`（如 `int32`、`int64`）在各目标宿主上的行为。当前按「未核实即报损」处理。
