# 23 — Codex 客户端元数据检查（profile 1）

这是与协议转换并列的可选纯函数，不是新 face。它不读 HTTP、维护会话、推断客户端身份、鉴权、改变请求或发出 `ir.Loss`。普通 Responses 转换仍遵守 [11 §3](11-mapping-openai-responses.md)。检查成功不表示允许执行或允许转发。

## 输入

- `inspect_request` 接受原始请求 JSON 文本。只对根对象精确的 `client_metadata` 做结构检查，不要求 `model`、`input`，也不校验其余业务字段。该成员缺席为 `absent`；存在时必须是对象，每个值必须是字符串。空对象也为 `parsed`。
- 仅 `client_metadata["x-codex-turn-metadata"]` 的字符串内容作为第二份 JSON 文本解析一次，根必须是对象。`inspect_turn` 也直接接受这样的对象文本（例如调用方取出的兼容头值，不含 HTTP 头名或额外引号）。两种入口都不递归解析其他字符串、不展开嵌套对象。调用方分开检查 body 和 header，不合并、不要求相等。
- 字段名区分大小写，按 JSON 解转义后的字符串匹配。不按点号拆分。两份文档的所有对象（包括未检查业务语义的部分）都拒绝重复键；拒绝非法 UTF-8、孤立代理码点、非 JSON 数字和尾随文档。

## 输出与隐私

报告包含 `source`（`request` 或 `turn`，指入口）、`status` 和 `fields` 数组。结构由 [codex-report.schema.json](schema/codex-report.schema.json) 锁定。`parsed` 依源顺序列出外层映射的直接成员；紧随 turn 载体列出内层直接成员，再继续外层。直接 `turn` 输入只有内层成员。每项包含：

- `path`：外层 `["client_metadata", key]`，内层 `["client_metadata", "x-codex-turn-metadata", key]`，直接检查时也用同一逻辑路径。
- `classification`：按 [profile 1 清单](../docs/codex-metadata-fields.json) 在实际层级匹配。`declared` 是固定上游版本有证据的键，`observed` 仅为实测扩展（目前仅内层 `ui_locale`），其余 `unknown`。不得基于前缀放行，不读取客户端自报版本切换规则。
- `type`：实际 JSON 种类 `string`、`number`、`boolean`、`object`、`array`、`null`。清单中已声明的固定类型须匹配；`any` 不检查深层语义。未知内层键允许任意 JSON 值；观测键只记录实际类型，不把观测当强制上游契约。

默认不含原值。仅显式指定 `include_ui_locale` 且内层 `ui_locale` 为字符串时，成功报告附带原样 `ui_locale`（包括空串，不规范化、不作为语言指令）。提取只针对内层 `ui_locale` 键本身，与分类相互独立：将来 `ui_locale` 从 `observed` 升级为 `declared` 时仍可提取，其他 `observed` 键不会被提取。不得返回其他原值、请求片段或解析器错误文本。路径含调用方提供的不可信键名，库不记录日志；调用方也不应直接记录报告。

`absent` 和失败报告的 `fields` 为空，不能保留部分结果或提取值。仅失败报告带 `code`：

| status | code |
|---|---|
| `malformed` | `invalid_json`（含非法 Unicode）、`duplicate_key`、`type_mismatch` |
| `limit_exceeded` | `byte_limit`、`depth_limit`、`key_limit`、`field_limit` |

## 资源边界

每份文档先按 UTF-8 字节数检查（调用方以字符串传入且含孤立代理码点时，该码点按 3 字节计），再检查原始输入的编码合法性（非法 UTF-8、原始孤立代理码点），随后在构建 JSON 树之前扫描字符串之外的容器深度和对象键数，按遇到的首个超限返回。深度包含根容器；键数按整份文档所有层累计。内层重新计数，取外层解码后的字符串为输入；内层的字节预算在解码载体字符串之前按解码后的 UTF-8 字节数判定，超限返回 `byte_limit`，不为内层构造解码副本。报告另设字段数预算：`max_fields` 默认 1,024，硬上限 1,048,576，可传入正整数调整（超过硬上限按硬上限），累计跨外层与内层计数，超限报 `field_limit`——真实元数据只有几十个键，该预算防止报告本身按输入键数放大内存。其余预算未设置或零使用默认值，调用方可传入正整数收紧，不得放宽硬上限：`max_request_bytes` 32 MiB，`max_turn_bytes` 1 MiB，`max_depth` 128，`max_keys` 1,048,576。限制为包含上界的本地预算，不是客户端字段的合法性声明。默认值按真实请求规模选取：带图片的请求可超过 8 MiB，工具 schema 的总键数可超过 16,384，上游将工具清单注明为不设上限，128 层低于五种实现解析器的安全上限。

报告中的键名和提取值是与输入不共享存储的拷贝：调用方长期持有报告时，不得因此延长请求文本的生命周期。请求根对象只保留 `client_metadata` 成员的位置，其余顶层成员只校验、不留存；失败报告不保留已分配的字段容量。

错误优先级：字节预算先行，即使输入同时含非法编码也返回 `byte_limit`；其后检查原始输入编码合法性，非法 UTF-8 或原始孤立代理码点返回 `invalid_json`；再后是与语法无关的深度/键数预检，先于语法、`\u` 转义合法性（如孤立代理码点转义）与重复键错误——同一文档既超深度或键数预算又含语法、转义或重复键错误时，返回该预算超限。预检遇到无法配对的闭合符时不把层级减到零以下（按零处理），其合法性由后续语法检查裁决。语法错误与重复键之间的先后不保证（两者状态均为 `malformed`）。字段数预算不在语法无关的预检阶段，而在报告构造、枚举字段时执行；它与类型不匹配等其他内容错误的先后不保证。同一份内层 turn 文本经由请求体或直接传入时，各阶段的判定必须一致。解析失败不得产生部分结果。

## 演进

[检查语料](../testdata/codex-metadata.json) 独立于转换向量，锁定原始输入和完整报告。升级清单需标记来源提交、比较层级/路径/类型/证据增删，逐项审阅，更新 profile 版本与五语言语料；不得从网络动态更新。没有明确生产端依据不得把观测键升级为声明键。

清单是键名的唯一定义来源：五门实现的字段表均由 `scripts/generate-codex-fields.py` 生成，不得手写或手改；`--check` 在清单与生成表不一致、或清单在同一层重复定义键时失败，属于发布前必过检查。清单不支持上述两层以外的位置或外层 `observed` 分类，生成器遇到即报错，而不是静默丢弃。生成器同时校验 `profile` 为正整数、每组 `source` 非空、`path` 为字符串数组、键名为可打印 ASCII，并拒绝清单原始 JSON 中的重复键，把 profile 编号写入生成文件头。

各语言的解析策略可以不同（流式扫描或复用语言自带 JSON 解析器），但必须满足同一份 [共享检查语料](../testdata/codex-metadata.json) 和 [报告 schema](schema/codex-report.schema.json)。
