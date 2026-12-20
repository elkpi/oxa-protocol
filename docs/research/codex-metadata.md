<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# Codex 客户端扩展协议兼容调研（v4.1.0 方案 B 依据）

2026-12-15 · 已确认采用方案 B（独立只读检查器），版本 4.1.0 · 基线 `v4.0.0`（`116ecb3d`）

> **历史记录说明**：本文写于方案确认之前，正文中 "4.0.1""方案 A""建议确认 A 或 B" 均为当时的候选描述，已被上方的决定取代；正文按原样保留，不逐处改写。


## 1. 结论与需要确认的决策

网关已经处理了 Desktop 的 `ui_locale`。OXA 可以解决另一个问题：每次客户端给请求添加字段时，维护者能否判断它出现在哪一层、现有转换是否仍然正确、哪些内容不能被当作普通 `metadata` 转发？

**建议 `4.0.1` 交付 Codex Responses 请求元数据兼容样例、字段清单和五语言回归保障。** 原始请求仍按 `4.0.0` 解码，既不解析内层字符串也不把整个客户端元数据带到其他服务。字段清单可供网关比对，不作为执行白名单。**如果验收标准是调用 OXA 就能识别内层 `ui_locale`，这项交付不够**；应选择独立的只读检查 API，按 minor 发布，或让独立组件自行版本化。

这里的“Codex 客户端扩展协议”是本方案的工作名称。已核实的是 Codex 向 Responses 发送的客户端元数据，不是一个有独立版本号的完整公开协议。本文不承诺兼容全部 Desktop、CLI、App Server RPC、WebSocket 会话、工具执行或后端私有能力。

## 2. 证据、范围与局限

| 调研项 | 结果 | 可信边界 |
|---|---|---|
| OXA 发布基线 | `v4.0.0` 五语言原始请求入口、版本规则、970 条共享向量；按 issue 样例验证过 Go、Python | TS、Rust、C++ 只读静态核对；未运行五语言全套 |
| Codex 生产端 | `rust-v0.178.0-alpha.5` 解析到 `9776d3c2ab8e0f822058177ea4db70103e76fcd6`；核对 7 个 Rust 源文件及测试的 Git blob 哈希 | 完整归档下载返回 EOF，改用固定提交的 Git 树与逐文件源码；不是全库扫描，也不是 Desktop 二进制验证 |
| 对外接口 | 核对 OpenAI 官方 Responses HTTP、WebSocket 文档和 `openai-python` 创建请求类型 | Exa 搜索额度受限，改查官方参考资料和固定 SDK 源码；未向服务端发请求 |
| Desktop 现象 | 用户提供的 `codex-ui-locale-compatibility-issue.md` 第 29–53 行记录原始字段路径与网关判定 | 单个样例；当前网关已兼容由用户确认，本次未检查网关代码或采集真实流量 |

未使用真实会话数据做外部查询。若要承诺支持 Desktop 的具体版本，需要另行取得脱敏样本；开源 Rust 标签与 Desktop 版本号相同不证明二进制一致。

## 3. 线上的数据到底有几层

| 位置 | 公开源码证据 | 对 OXA 的含义 |
|---|---|---|
| `metadata` | [OpenAI 创建请求类型](https://github.com/openai/openai-python/blob/59acf71bc9c45061d41ca8b929d7c36368ed77a9/src/openai/types/responses/response_create_params.py#L135) 明确声明；该文件中没有 `client_metadata`、`x-codex-turn-metadata`、`ui_locale` | 按现有 `Request.Metadata` 处理。不能据 SDK 缺少某字段推断服务端必拒绝该字段 |
| `client_metadata` | [HTTP 请求结构](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/codex-api/src/common.rs#L410-L440) 和 [WS 创建事件](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/codex-api/src/common.rs#L470-L535) 中是可选的字符串到字符串映射 | 与 `metadata` 并列，不能合并或互作别名；也不能假设出现它就一定是 Codex |
| `client_metadata["x-codex-turn-metadata"]` | [请求体构造](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L425-L461) 生成 JSON **字符串**，并列还有会话、线程、窗口等扁平键 | 只在显式检查时对这个精确键额外解析一次；其他字符串不自动当作 JSON。字段允许缺席 |
| HTTP/WS 兼容头 `x-codex-turn-metadata` | [来源说明](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L232-L238) 与 [头部生成](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L464-L493) 明确去掉 `tool_namespaces_info` | 请求体为完整信息来源，头是投影；不得要求两者逐字节相等。头的读取、重复头与冲突裁决归网关 |
| App Server 输入 | [`turn/start` 与补丁](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L213-L229) 和 [`turn/steer`](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L340-L353) 支持实验性附加字符串，保护保留键，补丁后应用 | 这条机制能解释为何 `ui_locale` 不必是 Rust 固定成员；不能证明 Desktop 究竟采用哪条注入路径。不在 OXA 内重演补丁合并 |

**路径就是语义的一部分。** [上游测试](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/app-server/tests/suite/v2/client_metadata.rs#L170-L245) 显示内层 `parent_response_id` 可以是调用方关联字符串，外层没有这个键；[客户端构造逻辑](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/client.rs#L1627-L1657) 对外层同名键和 `guardian_credits_requested` 有专门处理。[贡献者接口](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/model_request.rs#L28-L55) 还允许增加部分外层键。因此内外两层都是开放集合，已知键不代表可信，不能只按字段名或 `x-codex-` 前缀放行，也不能把内层同名键提升到外层。

[公开 HTTP 文档](https://developers.openai.com/api/reference/resources/responses/methods/create) 与 [WebSocket 文档](https://developers.openai.com/api/reference/resources/responses/websocket-events) 分别描述两种请求。Codex 的 [WS 路径](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/client.rs#L2644-L2652) 会附加 `x-codex-turn-state`，并可能发送 [增量 input、previous_response_id 与 generate:false](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/client.rs#L2734-L2761)。这些都不是 `ui_locale` 一类字段。识别其中的元数据不意味着能转换整场 WS 会话，也不能把它们作为普通跟踪字段丢弃后声称请求等价。

## 4. 字段盘点与约束

该版本 [CodexTurnMetadataPayload](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L710-L774) 有 **30 个可选成员和一个展开的字符串扩展表**。以下是按用途整理的清单，分组为本报告建议，不是官方准入分级。

| 分组 | 数量 | 成员 |
|---|---:|---|
| 标识、窗口与父子关系 | 13 | `installation_id`、`session_id`、`thread_id`、`agent_name`、`turn_id`、`window_id`、`window_number`、`context_window_id`、`forked_from_thread_id`、`forked_from_ordinal_exclusive`、`parent_thread_id`、`parent_turn_id`、`root_turn_id` |
| 请求、来源与时间 | 6 | `request_kind`、`history_initialization`、`subagent_kind`、`thread_source`、`turn_trigger`、`turn_started_at_unix_ms` |
| 环境、审查与工具上下文 | 8 | `guardian_recorded_items`、`sandbox`、`sandbox_mode`、`auto_review_enabled`、`node_repl_auto_review_required`、`node_repl_disabled`、`workspaces`、`tool_namespaces_info` |
| 历史、分析与压缩 | 3 | `history_ingest_requested`、`analytics_enabled`、`compaction` |

- [`request_kind`](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L172-L202) 至少有 `turn`、`prewarm`、`compaction`、`memory`。不同请求不总含相同标识，不能强制每次都有 `turn_id`。`workspaces` 可含仓库地址与提交标识，不能把值写入诊断日志。
- [通用配置校验](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L588-L625) 的 16 个扩展、键 64 字节、值 128 字节限制针对该配置路径。`filter_extra_metadata` 是另一条只过滤保留键的路径。**不能把 16/64/128 套到整个客户端映射、所有 App Server 输入或全部内置字段。**
- [8,096 字节目标](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L47-L49) 针对序列化的 ASCII turn JSON；[裁剪逻辑](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L635-L680) 存在直接返回超目标原文的分支。[边界测试](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata_tests.rs#L59-L88) 也体现了远端 URL 的特殊处理。不能据此定义全局结构错误。
- `ui_locale` 在 issue 中为 `"zh-CN"`；核对的七个文件均未出现这个字面量。清单将其标为 `observed`，不是 `declared`。没有确认其空值、语言标签标准、最大值或服务端语义。若调用方需要，可把非空、无控制字符、UTF-8 ≤128 字节作为**本地策略示例**，不强制 BCP 47，不修改提示词、语言偏好、路由或权限。

## 5. OXA 基线和版本边界

[发布基线](https://github.com/elkpi/oxa-protocol/tree/116ecb3db580715555926791ef2f299b748e8cd9) 的请求入口：Go `go/openai/responses/rawjson.go:78`；TypeScript `ts/src/openai/responses/nonstream.ts:136`；Python `python/src/oxa/openai/responses/decode.py:1065`；Rust `rust/crates/oxa-responses/src/rawjson.rs:36`；C++ `cpp/src/openai/responses.cpp:1919`。应从原始 JSON 验证，不能依赖已丢失未知字段的 typed 对象。

Go、Python 现有样例解码成功。按样例键序，两条 `unmapped-field` 分别为 `stream` 和 `client_metadata`；只删除 `ui_locale`，IR 与完整 Loss 列表不变。重新编码不带这两个字段。这个结果仅证明已有转换器兼容**携带**扩展的请求，并未回转保留扩展。

| 约束（均为 `v4.0.0`） | 方案影响 |
|---|---|
| `spec/00-scope-and-architecture.md:43-54` | 纯进程内转换。请求头、网络、会话、鉴权、重试与准入策略由调用方负责 |
| `spec/02-loss-policy.md:76-82,96-107,131-133,148-162` | 一个未建模属性产生一条 Loss，不递归审计其值。外层 JSON 重复键仍是结构错误。请求不适用 `unmapped-standard-field` |
| `spec/11-mapping-openai-responses.md:98`；`spec/15-native-request-options.md:25` | 不复用 `metadata`，不借 `Native` 透传未知项 |
| `spec/21-capability-matrix.md:141-157` | `stream` 单独报损，调用方决定传输模式。默认 Loss 的 reason/path/field 语义和顺序保证不可在补丁中改变；不新增 `metadata_dropped` 为 OXA reason |
| `CHANGELOG.md:6`；`spec/README.md:62-76` | 项目允许 patch 小功能，但冻结规则要求新可选语义走 minor。稳定公开 API 建议按 minor 处理，不能只凭默认关闭就认定是 patch |
| `spec/schema/vector.schema.json:22-28,44-55,85-96,115` | 现有向量描述协议与 IR 转换，不能直接塞入 `expected_inspection` 或新 `codex` face。独立检查语料应另放 |

## 6. 三种交付选择

### A. `4.0.1` 兼容基线（推荐，和已有网关互补）

1. **规范澄清**：在 `spec/11` 说明两个 metadata 名称的区别和按整体报损的适用条件；补充 `docs/` 网关接入说明。不能把“转换成功”写成“安全放行”或“保真回转”。
2. **可复用清单**：在 `docs/` 附带一份机器可读、非规范性的参考清单，与工具示例分开。每项包含来源层、路径片段数组、观察到的类型、证据级别 `declared/observed`、来源提交与行号、敏感性提示。内外同名键分列，未知键不自动归入 `observed`。不含 `allow`、`drop`、原值或实际会话标识，不把它当稳定 SDK 接口。网关可将自己的策略清单与它比对，差异交给维护者判断。
3. **共享回归**：按第 7 节为现有 `responses/nonstream` 增加 6 条请求转 IR 向量，更新 manifest。`stream:true` 在这里是请求体字段，不需要新增 SSE 事件测试。协议转换器预期零改动，若某个实现与既有规范不符，单列 bug 证据再修复。
4. **演进约定**：后续更新时只对照明确的生产端提交，按“新增路径、类型变化、层级迁移、移除”生成审阅差异。对 `observed` 升级为 `declared` 必须提供新的一手证据。不会因清单升级自动改变网关决策。

**能做什么**：维护者能复用字段清单、追踪上游变化、验证五语言默认行为。**不能做什么**：应用无法通过现有 OXA 解码结果取到 `ui_locale`。若没有独立发包的实际价值，可以只合入维护分支、随下一次补丁发布。

### B. 增加运行时只读检查器（要实际读字段时选这个）

建议作为后续 minor 的独立命名空间，不改现有解码器签名，不引入新 face。若 `main` 尚未就绪，独立组件自有版本也是选择，但需要单独维护发布和依赖，不建议为单一字段立即拆包。

- 输入为原始请求 JSON；允许另一个纯函数接收调用方已取出的 turn JSON 文本。只读，不重写请求，不自动识别客户端身份，不访问 HTTP 或 WS 对象。缺少 `client_metadata` 时返回 `absent`，有映射但没有 turn 键时仍可报告外层字段，不能把这种情况误判为错误。
- 两层分开：外层对象及其字符串值；精确匹配 turn 键后只解析该字符串一次，要求对象。重复键、类型不符、无效编码、超出局部预算分别诊断。支持对键数、字节数、深度设定本地上限，先检查再分配；与生产端参考值分开。不能通过反序列化整个请求再序列化的方式修改工具参数或数字原文。
- 输出为独立报告，区分 `absent`、`parsed`、`malformed`、`limit_exceeded` 和逐项 `declared/observed/unknown`。用路径数组区分字面点号与层级，记录所在层和类型，按源码顺序排列；默认不返回原始值、不记录未知键原文到日志，不给出准入结论。若产品需要读取 locale 值，单独显式选择返回最小字段；不要返回整个元数据树。
- 例如 issue 样例应识别 `request_kind`、`turn_id` 为内置字符串，`ui_locale` 为观察到的字符串。检查失败只影响检查结果；现有转换器仍独立执行自己的校验。网关可以按自身策略拒绝，不能仅因检查器返回 `parsed` 就放行。若同时取得 body 与 header，分开检查并标记来源，冲突不自动合并。
- 五门语言共享独立测试语料和一致的诊断码，检查器不依赖其他协议面；`ir.Loss`、`Request.Native`、`sse`、编码器和其他 face 不变。新增字段是否改变既有检查结果需要单独版本化清单，不从 User-Agent 猜测协议版本。

### C. 把 `client_metadata` 纳入 IR 或自动回放（本次不选）

这会把本来不转发的环境、项目、工具和会话数据带到下游，并改变既有报损。即使只在 Responses 同面回放，也无法证明目标与来源具有相同的会话或信任范围。只有明确提出同一后端保真需求、建立来源约束并完成单独的版本评估后再议。

## 7. 可机械验收的测试矩阵

以下都是**待实施**的验收项，不是本次测试通过声明。A 的六条共享向量使用合成数据，均要求 `model/input` 原样映射；除注明外不带 `stream`，每条只报一个顶层 `unmapped-field | client_metadata | client_metadata`。

| 编号 | 输入差异 | 预期额外断言 |
|---|---|---|
| A1 | issue 原始形态，`stream` 在扩展之前 | 先报 `stream` 再报 `client_metadata`，无内层 Loss |
| A2 | 仅删除 A1 的 `ui_locale` | 与 A1 的 IR、Loss 和顺序完全相同 |
| A3 | 同时有正常 `metadata`、扁平 `client_metadata`，无 turn 键 | 只有 `metadata` 进入 IR；客户端键不混入 |
| A4 | 内层有未知键、工作区和工具信息，内外层有同名 `parent_response_id` | 不向 IR、Loss 详情或重编码结果泄露原值 |
| A5 | 外层 JSON 合法，turn 值为损坏的 JSON 字符串 | 默认转换不尝试解析字符串，不升格为结构错误 |
| A6 | `client_metadata` 为非预期类型，紧跟另一个未知根字段 | 依次仅报两个根字段，不能因未知值的类型失败 |

独立语言测试另查：外层重复键报结构错误；内层重复键仍只是字符串内容；同面重编码与可用跨面编码无泄露；普通 `metadata` 错误校验不变；工具参数字节保真。不能在一条 `to-ir` 向量里假装已经覆盖重新编码。

B 还需单独验证：无元数据、只有扁平键、未知同级键、内外重复键与转义等价键、嵌套伪路径、空值及非字符串、截断和双重编码、UTF-8 多字节边界、过深/过大输入、四种 `request_kind`、body 比 header 多工具清单、WS 专属键、敏感标记不进入日志、检查结果不改变原转换结果。若采用本地大小限制，必须测上限前一字节、等于上限和超一字节，不把上游的配置限制当作 API 强制限制。

## 8. 实施顺序、发布条件与待补证据

- **批准后才开始**：从 `v4.0.0` 创建独立维护分支，若用 worktree 则放在 `.worktrees/`。不从正在改造的 `main` 取实现，不覆盖主线 manifest。
- A 的顺序：规范澄清 → 清单与引用校验 → 6 条向量并重新生成 manifest → 必要的语言测试与网关示例。应验证原有 970 条内容不变，新增后为 976 条；五门语言各自执行整套并核对数量，执行 `make vectors` 和 `go/` 下 `go run ./cmd/veccheck -root .. -check-manifest`。未齐全前不宣传五语言验证通过。
- 规范、向量、不同模块修复、发布分别提交。后续回移 `main` 时只挑选对应变更，在目标分支重新生成 manifest；不直接带回旧版本号或冻结的向量总数。发布和推送另行确认。
- 若选 B，先确定是否需要返回 `ui_locale` 的实际值，还是只要求存在性与类型；再确定独立组件还是后续 minor。要宣称 Desktop/CLI 端到端兼容，仍需经授权的脱敏样本：各至少一份普通请求、工具续轮、仅 header 或 body/header 差异、一次 WS 创建帧。只保留字段形状与合成标识，不收集凭据、工作区路径、真实仓库地址、会话或提示词。

**本轮建议确认 A 或 B。** A 锁定已有兼容性，B 增加可调用的运行时能力。两者都不要求改动已完成兼容的网关策略。