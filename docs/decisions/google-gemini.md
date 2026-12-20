<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/18-mapping-google-gemini.md
-->

# Google Gemini 设计决策

## 当前设计

Gemini GenerateContent face 覆盖请求、响应与流式转换，支持 part 级签名、Google 原生工具声明与 Chat 兼容签名映射。规范正文见 `spec/18`；行为由 `vectors/gemini/` 与 `vectors/cross/` 锁定。

## 决策记录

### Gemini face 与 part-level signature（v3.4.0）

- 日期：2026-11-26
- 问题：Gemini 的 `generateContent` 与现有三脸在 part、工具、签名和流式生命周期上不同，无法由现有 face 直接覆盖。
- 选定方案：新增独立 Gemini face；`TextBlock`/`ToolUseBlock` 增加可选 opaque `signature`，流式允许一条尾部 `signature_delta`；原生 Google 工具声明使用 `source:"google"` 的 `Tool.Type=native`；不能承载签名的目标面按块报 `unmapped-field`。
- 放弃方案：把 Gemini 当作 OpenAI 兼容变体；将签名转换为其他 provider 的凭证。
- 规范落点：`spec/18`、`spec/01 §3.4/§3.10`、`spec/16 N-NT-1`、`spec/20 N-S-12`。
- 验证与发布：v3.4.0。

### Chat 兼容通道的 `thought_signature`（v3.7.0）

- 日期：2026-12-07
- 选定方案：Gemini 的 OpenAI-compatibility `extra_content.google.thought_signature` 映射为 IR tool signature；编码仅在显式 Gemini-compatible 选项下输出。
- 规范落点：`spec/10 N-CC-18`、`spec/18`。
- 验证与发布：v3.7.0。

## 待实现设计：Grounding 与引用（P2a）

> 状态：待实现。以下内容来自已确认的 v3.8 设计，尚未形成规范条文或向量；正式立项时先输出 `spec/` 文档。

**公开入口：** 扩展 Gemini 响应解码和 Responses 响应编码；从现有 `groundingMetadata` / `citationMetadata` 提取可验证的网页引用。先做非流，之后用已核实的原生流片段扩展同一投影。初期跨面目标是 Responses 可证明等价的 URL 引用，不声称每种来源、位置或重放元数据都可跨面承载。

- 归一化数据包含 URL、原生提供的标题和可验证的文本范围；不合成标题、URL 或出处。范围明确绑定对应文本块，按已核实的源与目的 offset 定义转换，不切断 UTF-8 或 UTF-16 字符；落不到合法文本范围的引用报损，不猜测插入点。使用含中文及非 BMP 字符的 fixture 锁定偏移。候选选择仍按原规范，只处理保留候选。未映射的 metadata 子成员保持审计，不把服务端检索执行历史转成函数调用。
- 流里前置正文仍实时转发。只在目标接口允许已核实的引用附着位置时投影；原生 metadata 到得太晚时，以显式终态伴随数据交付给调用方并报告目标编码缺口，不重开已结束的块，不整流缓冲。旧 `CitationDelta` 与旧 IR 文档行为不变。

**首个红→绿案例：** 带明确原生文本范围的单条 Gemini 网页引用转为 Responses 注释，同时保留原正文。再覆盖失效索引、跨字符偏移、多个引用、流中晚到 metadata 及默认行为。对应 `spec/18`、`spec/11`、`spec/20`、`spec/21`。

**规范落点（待创建）：** `spec/18` 新增 grounding/citation 规则；`spec/11` 增加 Responses 注释映射；`spec/20` 增加流式投影规则；`spec/21` 更新覆盖矩阵。
