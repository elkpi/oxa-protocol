<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# Schema 方言兼容：事实核对记录

检索日期：2026-12-08。本文只记录实现 `spec/24` 时依据的公开来源与可复核的事实。摘录经自动化抓取工具取得，个别措辞可能在转述中失真；扩展关键字表之前应回到原文逐条核对。仓库侧对应的规范是 `spec/24-schema-dialect-compatibility.md`，设计决策见 `docs/decisions/schema-dialect.md`。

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

### S5 OpenAI 结构化输出

- <https://developers.openai.com/api/docs/guides/structured-outputs>
- "Structured Outputs supports a subset of the JSON Schema language."
- 严格模式：所有字段必须在 `required` 中，对象须 `additionalProperties: false`，可选值用与 `null` 的联合表示。
- 不支持：`allOf`、`not`、`dependentRequired`、`dependentSchemas`、`if`、`then`、`else`；微调模型另不支持字符串、数字、数组的若干约束关键字。
- 嵌套 10 层、5000 个属性等规模限制。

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

## 4. 未核实，未进入实现

- Gemini OpenAPI 宿主是否接受小写 `type`。Vertex AI 的 REST 参考历史上写有 "lowercase values are also accepted"，本次无法抓取该页面核对现行措辞。
- `additionalProperties`、`$defs`、`$ref` 是否属于 REST 的 `Schema` 对象：只在 SDK 的 `SchemaDict` 里看到，S1 的摘录未列出。因此它们不计入 OpenAPI 宿主的可接受表。
- OpenAI 非严格模式下未知关键字是被忽略还是被拒绝；Anthropic 非严格工具的 `input_schema` 是否适用 S4 的清单。
- Interactions 的 `parameters` 与 `schema` 的确切支持清单。`docs/research/docs/research/google-interactions.md` 只记录了「JSON Schema 子集、若干关键字不被强制」。
- 整数 `format`（如 `int32`、`int64`）在各目标宿主上的行为。当前按「未核实即报损」处理。
