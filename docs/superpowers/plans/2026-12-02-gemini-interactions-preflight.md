# Gemini Interactions 协议核验计划

**目标：** 在编写规范和实施计划前，确定 Interactions API 的目标 wire 契约，消除可能导致五语言实现分歧的事实缺口。

**关联设计：** [Gemini Interactions 方案评估](../specs/2026-12-02-gemini-interactions-design.md)

**范围：** 当前阶段只读取 Google 官方资料和仓库，产出协议核验记录；不实现转换器、不修改正式规范或 vectors、不发起实际模型请求。除非用户另行要求，主会话直接执行，不启动子代理。

## 工作单元 1：锁定数据形状

- 输入：Google 官方 [Interactions 迁移说明](https://ai.google.dev/gemini-api/docs/interactions-breaking-changes-may-2026)、[流式说明](https://ai.google.dev/gemini-api/docs/streaming)、[函数调用说明](https://ai.google.dev/gemini-api/docs/function-calling)、与目标 revision 对应的官方 API reference 和 SDK 类型定义。
- 产物：`docs/research/gemini-interactions-wire-contract.md`，逐项列出来源 URL、读取日期、endpoint/revision、请求及响应字段、事件类型、字段类型和官方资料冲突。
- 验收：分别给出 text、多轮、图片/PDF、工具声明及结果、thinking、usage、结构化输出的示例或明确列出证据缺口；区分 POST 输出步骤与 GET 完整时间线；不得把检索摘要作为唯一证据。
- 验证：逐项检查记录中的 URL 指向原始官方资料；核对字段与对应示例或 SDK 类型一致；通过 `rg -n 'endpoint|revision|POST|GET|function|thinking|usage|未解决' docs/research/gemini-interactions-wire-contract.md` 检查覆盖项。
- 超时和停止：单个来源读取尝试不超过 2 分钟；来源不可用、资料冲突无法解决或超出 30 分钟则停止该来源，将缺口记录在产物中，不猜测。
- 清理：不保存临时下载或凭据；若必须下载公开资料，存入仓库外专用临时目录，用后删除。

## 工作单元 2：核对 IR 可表达性

- 输入：工作单元 1 产物和 `spec/01-intermediate-representation.md`、`spec/02-loss-policy.md`、`spec/15-native-request-options.md`、`spec/20-streaming-semantics.md`，以及五语言现有 Gemini 与 IR 类型。
- 产物：在工作单元 1 的记录追加映射矩阵；每行包含原生字段或事件、IR 对应、可逆性、loss/error、适用条件及现有规范引用。
- 验收：至少覆盖缺失历史与孤立工具结果、并行调用、函数参数字节、thought 签名、服务端工具、引用来源、流式终止与状态、usage 和结构化输出。每项明确标记已证实或待核实；对潜在 IR 扩展说明最小必要条件和兼容性影响。
- 验证：逐行对照 IR 不变量和官方来源；检查所有不支持情形均有拟议处理，不将语义缺口误标为结构错误。
- 超时和停止：30 分钟内未能对某项获得依据则标为未解决并继续；如输入契约未锁定，停止制定依赖该契约的映射。
- 清理：不创建后台任务或中间工件；保留最终研究记录。

## 工作单元 3：规划实现

- 输入：前两个工作单元的研究记录、关联设计和各语言向量 runner。
- 产物：独立的完整实施计划，明确规范 → schema（需要时）→ vectors/manifest → 五语言实现的依赖、具体接口、测试命令和验收标准；单独说明预计变更的文件和潜在兼容性影响。
- 验收：核心场景没有未解决的 wire 或 IR 阻塞项；五语言 runner 都有可验证的接入步骤；状态和 history 的 loss/error 规则可由向量机械验证。
- 验证：逐项对照关联设计的验收清单与各 runner 的实际入口；每条测试命令应能在当前仓库定位到对应工具或测试入口。
- 超时和停止：发现任何核心契约冲突或无法表达的语义时停止实施计划，记录证据和后果；不通过猜测补齐函数签名或测试期望。
- 清理：不提交或创建 worktree；临时文件在工作单元结束后清理。

以上是准备阶段计划，不是可直接执行的产品实现计划。实际产品实现仍需要基于核验后的规范、向量和接口细化。
