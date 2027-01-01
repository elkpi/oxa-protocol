# oxa specification

This directory contains the normative specification for oxa, a collection of
pure protocol-conversion libraries translating between five protocol faces —
OpenAI Chat Completions (CC), OpenAI Responses, Anthropic Messages, SystemOne
Jev, and Google Gemini —
through a hub-and-spoke intermediate representation (IR). The specification
is the contract every implementation (Go first, then TypeScript, Rust, Python,
and C++) MUST satisfy.

The specification versions itself independently of the implementations.
Current spec version: **4.6.0**. The IR contract is **0.3.0**.
Custom Tools 扩展见 [13](13-custom-tools.md)，专用 Apply Patch 见 [14](14-apply-patch.md)，原生请求配置保真见 [15](15-native-request-options.md)，原生工具声明保真见 [16](16-native-tool-declarations.md)，SystemOne Jev face 映射见 [17](17-systemone-jev.md)，Google Gemini face 映射见 [18](18-mapping-google-gemini.md)，请求侧音频输入见 [19](19-audio-input.md)，Gemini Interactions 映射见 [22](22-mapping-gemini-interactions.md)（非流式与流式均已实现），控制面保真度矩阵见 [21](21-capability-matrix.md)。

The golden suite currently contains **1184 vectors**, covering reasoning,
usage granularity, Responses reasoning content/message phase/cache-write
usage, signature bindings, response terminal states, strict-schema
encoding, Responses tool containers, structured-output format mapping,
Responses developer instructions, Custom Tools, Apply Patch, Native Request
Options, Native Tool Declarations, the SystemOne Jev face, the Google
Gemini face (including grounding web-citation companions), request-side
audio input, and the Interactions face. The Interactions face has 63
non-streaming vectors, 10 streaming vectors, and cross-protocol text,
tool, thinking, and audio vectors with Chat Completions, Anthropic Messages,
Responses, and Gemini, executed by all five implementations.
All five implementations execute the Gemini face and cross vectors through
their nonstream and cross-stream composition runners (spec/21 §9).
The 19 Jev vectors are covered by all five implementations (Go, TypeScript,
Rust, Python, and C++; spec/17). The
SystemOne Jev face
targets implementation release **v3.1.0**, published once every language
wave passes this same suite — a minor bump (a new face inside the existing
framework) with the IR contract staying at 0.3.0. See [CHANGELOG.md](CHANGELOG.md)
and the versioning policy below.

## Versioning policy

The specification carries two version axes:

- **Spec version** — declared here and recorded in
  [CHANGELOG.md](CHANGELOG.md): the version of the written specification
  itself. 版本位的含义以本文的最新 evolution ladder 为准：BUG/小 feature 升 patch，
  框架内补充能力升 minor，大的架构重构升 major。新增 sealed-union/enum 变体
  必须说明消费者穷尽匹配的迁移要求，但不自动提升 major。
- **IR contract version** — the `specVersion` property declared in
  [`spec/schema/ir.schema.json`](schema/ir.schema.json) and echoed by
  every vector's `spec_version`: the version of the IR document shapes
  themselves. It changes only when the IR contract changes and may lag
  the spec version.

The version series are tied to the implementation roadmap:

| Version | Scope |
|---------|-------|
| 0.0.x | The specification baseline and the Go reference implementation |
| 0.1.0 | The Rust implementation |
| 0.2.0 | The Python implementation |
| 0.3.0 | The C++ implementation |
| 1.0.0 | All supported languages — Go, Rust, Python, and C++ — implement the same spec and vector set |
| 1.0.x | The TypeScript implementation — added after 1.0.0 with no spec change, validated against the identical vector set |
| 2.0.0 | Reasoning content and usage granularity across all faces; IR contract `0.2.0` |
| 2.1.0 | Structured-output format mapping via `Params.ResponseFormat`; additive optional IR field |
| 2.2.0 | Custom tools support across OpenAI Responses |
| 2.3.0 | Apply Patch support |
| 2.4.0 | Native request options and Anthropic request-configuration fidelity |
| 2.4.5 | Native tool declarations |
| 2.4.8 | DocumentBlock |
| 3.0.0 | Positional tool availability; IR contract `0.3.0` |
| 3.1.0 | SystemOne Jev face |
| 3.4.0 | Google Gemini face |
| 3.5.0 | Request-side audio input |
| 3.6.0 | Gemini Interactions face |
| 4.0.0 | Official Responses audio-input shape |
| 4.1.0 | Codex metadata inspector |
| 4.1.1 | Codex metadata field catalog |
| 4.3.0 | Gemini grounding web-citation companions and strict-schema host validation |
| 4.4.0 | Anthropic document sources, Chat Completions explicit web citations, and text-only system placement after server tool results |
| 4.4.1 | Cross-language performance optimizations (no protocol or IR behavior changes) |
| 4.5.0 | Anthropic async tool results (`tool_result.status`, N-AN-24) |
| 4.6.0 | Anthropic resumption tokens (N-AN-25) and Interactions `system_input` (N-IX-23) |

The authoritative release-by-release scope is recorded in
[CHANGELOG.md](CHANGELOG.md); this table lists only framing milestones.

Post-1.0 evolution ladder:

- **小版本（Patch releases, x.y.Z）** — BUG 修订、小 feature、文档与词条澄清，无基础协议结构破坏。
- **中间版本（Minor releases, x.Y.0）** — 同一个转换框架下的能力补充与扩展（例如 Custom Tools 声明/调用/流式、新参数字段支持）；保持 IR contract 在同一主要周期内平滑向后兼容。
- **高位版本（Major releases, X.0.0）** — 大的架构重构升级（例如整体转换管线重构或破坏性重写）。

Freeze rules for every series:

1. A frozen series evolves only additively. New optional semantics may
   arrive with a minor bump; within a series, existing rules, IR shapes,
   and loss semantics MUST NOT change (clarifications are patch
   releases).
2. The behavioral source of truth stays `vectors/`: any spec change that
   alters observable behavior MUST land together with the vector change
   that pins it.

## Reading order

Read the documents in this order:

1. [00 — Scope and Architecture](00-scope-and-architecture.md)
2. [01 — Intermediate Representation](01-intermediate-representation.md)
3. [02 — Loss Policy](02-loss-policy.md)
4. [03 — Model Handling](03-model-handling.md)
5. 10–12, 17–19, 22 — per-face mapping documents and request audio rules
6. [20 — streaming semantics](20-streaming-semantics.md)
7. [21 — control-plane fidelity matrix](21-capability-matrix.md)
8. [24 — schema dialect compatibility](24-schema-dialect-compatibility.md)
9. [90 — glossary](90-glossary.md)

### Core semantics

| Document | Scope | Status |
|----------|-------|--------|
| [00](00-scope-and-architecture.md) | scope, non-goals, architecture | ready |
| [01](01-intermediate-representation.md) | the IR: types and invariants | ready |
| [02](02-loss-policy.md) | loss reporting | ready |
| [03](03-model-handling.md) | model handling | ready |
| [20](20-streaming-semantics.md) | streaming semantics | ready |
| [21](21-capability-matrix.md) | 控制面保真度矩阵：3×3 定级、流生命周期摘要、loss 稳定性承诺 | ready |
| [90](90-glossary.md) | glossary | ready |

### Protocol faces

| Document | Scope | Status |
|----------|-------|--------|
| [10](10-mapping-openai-chat-completions.md) | Chat Completions face mapping | ready |
| [11](11-mapping-openai-responses.md) | Responses face mapping | ready |
| [12](12-mapping-anthropic-messages.md) | Anthropic Messages face mapping | ready |
| [17](17-systemone-jev.md) | SystemOne Jev face：评估协议到对话 IR 的投影、schema 合成与 answers 解析 | ready |
| [18](18-mapping-google-gemini.md) | Google Gemini `generateContent` 映射：part、签名、工具循环、参数、原生 kinds 与流式 | ready |
| [22](22-mapping-gemini-interactions.md) | Gemini Interactions `steps` 映射：独立 face、非流式与流式核心规则 | ready |

### Cross-face features

| Document | Scope | Status |
|----------|-------|--------|
| [13](13-custom-tools.md) | Custom Tools：IR、Responses、流式与降级 | ready |
| [14](14-apply-patch.md) | Apply Patch：专用类型、Operation 联合体、流式与目标降级 | ready |
| [15](15-native-request-options.md) | 原生请求配置受限保留、分阶段报损与回转保真 | ready |
| [16](16-native-tool-declarations.md) | 原生命名工具声明保真与跨面损失；不扩展 Advisor 内容块 | ready |
| [19](19-audio-input.md) | request-side audio input：JSON 形状、MIME、工具结果位置、跨面报损 | ready |
| [23](23-codex-metadata.md) | Codex 客户端元数据只读检查与公开字段清单，独立于协议转换和 IR；[共享检查语料](../testdata/codex-metadata.json) | ready |
| [24](24-schema-dialect-compatibility.md) | schema 方言兼容：严格 schema 编码入口、关键字表、等价改写与拒绝规则 | ready |

### Schemas

| Document | Scope | Status |
|----------|-------|--------|
| [`schema/ir.schema.json`](schema/ir.schema.json) | IR document structure and `specVersion` | ready |
| [`schema/loss.schema.json`](schema/loss.schema.json) | loss record structure | ready |
| [`schema/vector.schema.json`](schema/vector.schema.json) | golden vector structure | ready |
| [`schema/codex-report.schema.json`](schema/codex-report.schema.json) | Codex inspection report structure | ready |

Documents marked planned are intentionally not created yet; each arrives with
its milestone. Documents marked ready are complete for their stated scope.
Files under `docs/` are non-normative design decisions, research records, and
guides; they MUST NOT override this specification (see
[`docs/README.md`](../docs/README.md)).

## Source-of-truth precedence

When artifacts disagree, precedence is:

1. **`vectors/`** — behavior. The golden vectors define what correct
   conversion output is.
2. **`spec/schema/*.json`** — structure. The JSON Schemas define the exact
   shape of IR documents and loss records.
3. **Markdown (`spec/*.md`)** — semantics and rationale.

A conflict is a bug in the upstream artifact: if a vector contradicts a
schema, the schema is wrong and MUST be fixed (and, if the Markdown led the
schema astray, so must the Markdown); if a schema contradicts the Markdown,
the schema wins on structural questions and the Markdown MUST be fixed. The
Markdown remains authoritative for everything the other two artifacts cannot
express: semantics, rationale, and procedure.

## Numbering convention

- `0x` — cross-cutting documents (scope, IR, loss policy, model handling)
- `1x` — per-face mapping documents
- `2x` — streaming semantics
- `9x` — appendices

## Requirements language

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" in this
specification are to be interpreted as described in RFC 2119 and RFC 8174
when, and only when, they appear in all capitals, as shown here. This
boilerplate applies to every document under `spec/`.

## How the spec is enforced

The specification is one of three locking deliverables (see
[00, §5](00-scope-and-architecture.md)): `spec/` (this contract), `vectors/`
(the behavioral source of truth), and the per-language implementations. CI
enforces their consistency: vectors are validated against the schemas,
implementations are validated against the vectors, and no layer may drift
from the layer above it in the precedence chain.
