<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/16-native-tool-declarations.md
-->

# Native Tool Declarations 设计决策

## 当前设计

原生工具声明携带 `Tool.Type=native`、`Name`、`Source` 与 opaque `Definition`；`source` 标识声明的来源协议，`definition` 是完整原始 JSON 对象文本。同来源完整回转，跨来源逐声明省略并报 `unsupported-semantic`，不得伪装成 function。规范正文见 `spec/16`；行为由 `vectors/**/native-tool*` 锁定。

## 决策记录

### Anthropic 原生工具声明（v2.4.5）

- 日期：2026-10-21
- 问题：Anthropic Advisor 等原生工具没有 function `input_schema`，原实现把整个合法请求判为结构错误。
- 选定方案：新增 `Tool.Type=native`、`source:"anthropic"`、opaque `definition`；保留 `model`、`max_uses`、`caching`、`cache_control` 与未知嵌套配置；跨来源省略声明并报损，强制 choice 同步省略。
- 放弃方案：要求原生工具提供 function schema；把原生声明拆成 function。
- 规范落点：`spec/16 N-NT-1/N-NT-2`、`spec/01 §3.5`。
- 验证与发布：v2.4.5。

### OpenAI Responses 原生工具声明（v2.4.9）

- 日期：2026-10-24
- 选定方案：`web_search`、`file_search`、`code_interpreter`、`computer`、`mcp`、`tool_search` 等平台原生工具声明映射为 `source:"openai"` 的 native Tool，`definition` 原文保留；同源回转完整恢复。
- 规范落点：`spec/16 N-NT-5`。
- 验证与发布：v2.4.9。

### Google 原生工具身份（v3.4.0）

- 日期：2026-11-26
- 选定方案：`source:"google"` 的 native Tool 使用单成员 JSON 对象（键为工具名）作为 definition；当前其他 face 不能恢复该声明，跨来源省略并报 `unsupported-semantic`。
- 规范落点：`spec/16 N-NT-1`、`spec/18`。
- 验证与发布：v3.4.0。
