<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：无直接规范模块；涉及 README、docs/release-checklist.md 与 CI。
-->

# 工程与发布设计决策

## 当前设计

工程侧决策覆盖跨协议向量、发布前置条件、安装产物消费验证、可靠性回放与多语言发布自动化。这些不改变协议行为；发布步骤见 `docs/release-checklist.md`。

## 决策记录

### M8 跨协议向量与发布就绪（v1.0.0）

- 日期：2026-09-01
- 问题：已有各 face 的 to-ir/from-ir 向量，但没有验证 `source.Decode → IR → target.Encode` 的组合；README 仍停留在 pre-v1 描述。
- 选定方案：新增 12 条 `protocol-to-protocol` 非流式向量（六对有序 face × request/response）；组合仅在测试 harness 中执行；在 `spec/02 §6` 定义跨协议 loss 合并顺序（source decode losses 后接 target encode losses）；README、CHANGELOG、release checklist 同步更新。
- 放弃方案：新增生产用 face-to-face converter；跨流式向量（当时仅 M8 非流式）。
- 规范落点：`spec/02 §6`、`vectors/README.md`。
- 验证与发布：v1.0.0 发布前完成。

### Post-v1 加固（v1.0.1）

- 日期：2026-09-06
- 问题：源码树内测试通过不等于安装产物可被外部消费者验证；Go fuzz 能力没有可重放的回归闭环。
- 选定方案：新增四语言 clean-consumer 夹具（Go module、Rust package、Python wheel/sdist、C++ CMake install）、独立 `consumers` CI job、确定性流分片 corpus 与 bounded replay；修正依赖与版本声明。临时消费者只写 runner 临时目录，不上传 registry。
- 放弃方案：把安装验证藏在源码测试 job；将随机 fuzz 输出直接作为 golden。
- 规范落点：`docs/release-checklist.md`、`.github/workflows/ci.yml`、`testdata/stream-fragment-corpus.json`。
- 验证与发布：v1.0.1。

### TypeScript 实现支持（v1.0.x）

- 日期：2026-09-09
- 问题：需要第五种语言实现，且不能引入 HTTP、provider SDK、全局状态或运行时依赖耦合。
- 选定方案：`ts/` 作为 ESM 包 `@elkpi/oxa`，实现 ir/modelmap/sse 与三个现有 face；提供 typed API、状态流式 API 与 thin `AsyncIterable` 辅助；使用 lossless JSON tree 保留数字与大整数；CI 覆盖 Node 20+、Web Runtime、打包与 clean consumer。包从 `0.x` 开始，行为由同一套向量锁定。
- 放弃方案：CJS 输出；provider SDK 集成；npm preview release。
- 规范落点：`README.md`、`spec/README.md` 版本策略、`ts/`。
- 验证与发布：TypeScript release gates 通过后发布。

### TypeScript release-blocker remediation

- 日期：2026-09-16
- 问题：TypeScript 在 N-AN-4、流式 int64 usage、INV-2–INV-4、Responses N-S-3 上存在发布阻塞差异。
- 选定方案：加入 `tool_use.input` 的 raw `inputText` sidecar；流式 usage 使用 bigint/整数 token；统一 IR request validator；Responses 跳过单元显式跟踪并保证一损包含。四项均先写红测，再实现。
- 规范落点：`spec/12 N-AN-4`、`spec/01`、`spec/20 N-S-3`。
- 验证与发布：TypeScript 首发前全绿；审查记录归档于 Git 历史。

### 发布与版本纪律

- 日期：2026-09-17 起持续维护
- 选定方案：实现包版本、书面 spec 版本、IR contract `specVersion` 三轴分别声明；tag、GitHub Release 和 registry 发布必须显式授权；CI 只验证、不发布；release checklist 是唯一发布前置条件清单。
- 规范落点：`docs/release-checklist.md`、`CHANGELOG.md`、`spec/CHANGELOG.md`。
- 验证与发布：每个版本按 checklist 执行。

### 增量单测覆盖率（试运行）

- 日期：2027-01-02
- 问题：现有 CI 只验证测试通过，无法衡量 PR 新增或修改的五语言可执行代码是否被测试实际执行。
- 选定方案：五语言统一产出 LCOV，共享纯 stdlib 的 `scripts/coverage/diff_coverage.py` 计算按语言增量行覆盖率（门槛 80%）；CI 以矩阵 job 采集、聚合 job 发布一份 PR 评论与 `diff-coverage-report` commit status；测试文件与生成文件不计入分母；`COVERAGE_ENFORCE=0` 试运行只报告，校准后改 1 启用门禁。
- 放弃方案：单 job 串行五语言（耗时过长）；只接 Go（跨语言变更留盲区）；diff-cover/Codecov 等外部工具或服务（引入外部依赖，与仓库纯 stdlib scripts 风格不一致）；仅看合计门槛（会掩盖单语言低覆盖）。
- 规范落点：无协议规范变更；涉及 `.github/workflows/ci.yml` 与 `scripts/coverage/`。
- 验证与发布：共享逻辑单测与 CI 试运行校准后启用门禁；不影响既有测试、向量与发布流程。
