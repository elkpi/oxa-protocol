# Gemini Wave 0b: Google Native Tool Identity Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let IR accept a `source: "google"` native tool whose `definition` has no `type` field, using its single member key as both the discriminator and the tool name.

**Architecture:** This changes only the N-NT-1 identity check in each language's existing native-tool validator. No face encoder changes: Chat Completions, Responses, Anthropic Messages, and Jev already omit every non-local native tool through N-NT-3. Splitting a multi-member Gemini wire tool and merging adjacent Google tools back into one wire object belong to the Gemini spoke, which is not in this plan.

**Tech Stack:** Go 1.23+, TypeScript (Node 20+, npm), Python 3.10+ (unittest), Rust (edition 2024), C++20 (CMake, CTest).

**Spec:** `docs/research/2026-11-26-gemini-face-feasibility.md` §4.3 (Q16), implemented as an addition to `spec/16-native-tool-declarations.md` §2. The current normative rule is the bullet in §2 beginning `` `definition` MUST 为字符串 ``.

## Global Constraints

- Spec version target is **3.4.0** (unreleased). The IR contract (`specVersion`) stays **`0.3.0`**.
- The recoverable sources remain exactly `anthropic` and `openai`. `google` may enter the IR, and every existing face omits it with the existing N-NT-3 loss. Do not add a Gemini encoder or decoder.
- A Google definition is a JSON object with exactly one member. That member's key is the discriminator and MUST equal the outer `name`. The member value is opaque and MUST NOT be interpreted.
- Forbidden keys are exactly `function`, `custom`, `namespace`, `toolbox`, and `type`. A forbidden key fails even when it is the only member.
- Validation MUST NOT re-serialize `definition`. The original string, including its whitespace, key spelling, and nested values, remains the stored value.
- Anthropic and OpenAI definitions keep the existing `type` / `name` / `server_label` rule unchanged. Do not add `namespace` or `toolbox` rejection to that existing rule in this plan.
- No file under `vectors/` changes, and no vector-count assertion changes.
- Commit granularity: the specification first, then one commit per language. Do not push or open a pull request.
- Project execution policy: the main session implements serially and starts no sub-agents.

## Review Focus

These are pinned by the shared rejection and acceptance table in every language task:

1. A multi-member object such as `{"googleSearch":{},"codeExecution":{}}` is a structural error. The validator does not split it into two tools.
2. `{"type":"googleSearch"}` with `source: "google"` is a structural error. The `type` rule is not reused for Google.
3. `{"googleSearch":null}`, `{"googleSearch":[]}`, and `{"googleSearch":1}` are valid. The member value is not schema-checked.
4. `{"googleSearch" : {"timeRangeFilter":"PAST_HOUR"}}` is stored and emitted with that exact character sequence, not a canonical re-encoding.
5. The same Advisor definition remains valid for `source: "anthropic"` and invalid for `source: "google"`.

## Shared Fixture

`GOOGLE_DEFINITION` is the exact string `{"googleSearch":{}}`. The valid tool has `type: "native"`, `name: "googleSearch"`, `source: "google"`, and that definition. It has no `description`, `input_schema`, `format`, or `native`.

`ADVISOR_DEFINITION` is the exact string `{"type":"advisor_20260301","name":"advisor"}`.

Every language test uses its existing native-tool error type. The new Google errors contain these substrings exactly:

- `google native tool definition requires exactly one member key`
- `google native tool definition key must match the tool name`

Acceptance and rejection table:

| Case | `source` | `name` | `definition` | Result |
|---|---|---|---|---|
| G1 | `google` | `googleSearch` | `GOOGLE_DEFINITION` | accepted |
| G2 | `google` | `googleSearch` | `{"googleSearch" : {"timeRangeFilter":"PAST_HOUR"}}` | accepted, and the stored definition equals this string |
| G3 | `google` | `googleSearch` | `{"googleSearch":null}` | accepted |
| G4 | `google` | `googleSearch` | `{}` | exactly-one-key error |
| G5 | `google` | `googleSearch` | `{"googleSearch":{},"codeExecution":{}}` | exactly-one-key error |
| G6 | `google` | `function` | `{"function":{}}` | exactly-one-key error |
| G7 | `google` | `custom` | `{"custom":{}}` | exactly-one-key error |
| G8 | `google` | `namespace` | `{"namespace":{}}` | exactly-one-key error |
| G9 | `google` | `toolbox` | `{"toolbox":{}}` | exactly-one-key error |
| G10 | `google` | `googleSearch` | `{"type":"googleSearch"}` | exactly-one-key error |
| G11 | `google` | `search` | `GOOGLE_DEFINITION` | key-match error |
| A1 | `anthropic` | `advisor` | `ADVISOR_DEFINITION` | accepted by the unchanged rule |

Each language also encodes a request whose only tool is the G1 tool through its existing Chat Completions request encoder. The result is one loss: path `tools[0]`, field `type`, reason `unsupported-semantic`, detail `native tool "googleSearch" from "google" cannot be represented by the target protocol`. No other loss is produced. This proves the existing N-NT-3 path without changing an encoder.

---

### Task 1: Specification

**Files:**
- Modify: `spec/16-native-tool-declarations.md` (§2, after the bullet beginning `` `definition` MUST 为字符串 ``)
- Modify: `spec/CHANGELOG.md` (the existing `## Unreleased` section)
- Modify: `CHANGELOG.md` (the existing `## [Unreleased]` / `### Added` section)

**Interfaces:**
- Produces: the normative Google identity rule consumed by Tasks 2–6.

- [ ] **Step 1: Add the rule to spec/16 §2**

Insert this paragraph immediately after the existing `definition` bullet:

```markdown
自 3.4.0 起，`source` 为 `google` 时 `definition` 不使用 `type` 判别式。
该 JSON 对象 MUST 恰好有一个成员。成员键 MUST 为非空字符串，且不得为
`function`、`custom`、`namespace`、`toolbox` 或 `type`；外层 `name` MUST
等于该成员键。成员值不解释，并且校验不得重写 `definition` 的原始文本。
多成员对象是结构错误，不在校验时拆分。`google` 不是当前可恢复来源：
在 Gemini face 落地前，现有 face 按 N-NT-3 省略整个声明。`anthropic` 与
`openai` 的 `type` / `name` / `server_label` 规则不变。
```

- [ ] **Step 2: Add the changelog entries**

Under the existing Unreleased heading in `spec/CHANGELOG.md`, add:

```markdown
- Google native tool identity: a `source: "google"` definition is a one-member JSON object whose key is the tool name (spec/16 N-NT-1). It is not recoverable by the current faces.
```

Under `### Added` in the root `CHANGELOG.md`, add the same sentence.

- [ ] **Step 3: Verify**

Run: `grep -n 'source` 为 `google`' spec/16-native-tool-declarations.md && make check-constants`
Expected: the new paragraph is found, and `check-constants` passes. No constant token is added.

- [ ] **Step 4: Commit**

`docs(spec): define google native tool identity without a type discriminator`

Timebox: 15 minutes.

---

### Task 2: Go

**Files:**
- Modify: `go/ir/native_tool.go` (`ValidateNativeTool`)
- Create: `go/ir/native_tool_google_test.go`
- Test: `go/openai/chatcompletions` request encoder through that new test

**Interfaces:**
- Consumes: Task 1's rule.
- Produces: `ValidateNativeTool` accepts G1–G3 and A1, and returns an error containing the specified substring for G4–G11. `ValidateNativeTools` therefore accepts a request carrying the G1 tool.

- [ ] **Step 1: Write the failing table test**

`TestGoogleNativeToolIdentity` constructs one `ir.Tool` per table row, calls `ValidateNativeTool`, and checks the result column. G2 additionally loads the accepted tool through `ValidateNativeTools` on a one-tool request and checks `req.Tools[0].Definition` is unchanged. `TestGoogleNativeToolDroppedByChatCompletions` encodes that request with `chatcompletions.EncodeRequest` and checks the single N-NT-3 loss.

- [ ] **Step 2: Run and confirm failure**

Run: `cd go && go test ./ir ./openai/chatcompletions -run 'TestGoogleNativeTool' -count=1`
Expected: FAIL because G1 returns `native tool definition requires a native type and matching name`.

- [ ] **Step 3: Implement the branch**

In `ValidateNativeTool`, when `tool.Source == "google"`, replace the `type` / `name` / `server_label` decision with the one-member-key rule. Leave the source-independent preamble and the non-Google branch untouched. Decode the object only to count its keys and read the key; do not assign back to `tool.Definition`.

- [ ] **Step 4: Run and confirm success**

Run: `cd go && go test -count=1 ./ir ./openai/chatcompletions && gofmt -l ir openai/chatcompletions`
Expected: PASS, and `gofmt -l` prints nothing.

- [ ] **Step 5: Commit**

`feat(go): accept a google native tool member key`

Timebox: 25 minutes.

---

### Task 3: TypeScript

**Files:**
- Modify: `ts/src/ir/nonstream.ts` (the `tool_type === "native"` branch beginning at the `defParsed.type` check)
- Modify: `ts/test/native-tools.test.ts`

**Interfaces:**
- Consumes: the same rule and table as Task 2. There is no shared code with Go.
- Produces: `decodeRequest` accepts a request containing the G1 tool and preserves G2's definition string. The native branch throws `OxaError` whose message contains the required substring for each rejection.

- [ ] **Step 1: Write the failing test**

Add `accepts a google native tool and preserves its definition` and `rejects malformed google native tool identities` to `ts/test/native-tools.test.ts`. Drive them through `decodeRequest` with a minimal request (`specVersion`, `model`, one user text message, and `tools: [tool]`). Add `drops a google native tool when encoding Chat Completions` using the existing Chat Completions `encodeRequest`.

- [ ] **Step 2: Run and confirm failure**

Run: `cd ts && npm run build:test && node --test dist-test/test/native-tools.test.js`
Expected: the acceptance test fails with `native tool definition requires a native type`.

- [ ] **Step 3: Implement the branch**

Before the existing `defParsed.type` test, handle `source === "google"` with the one-member rule. A Google object does not fall through to the `type` rule. Do not replace `definition` with `JSON.stringify(defParsed)`.

- [ ] **Step 4: Run and confirm success**

Run: the Step 2 command, then `cd ts && npm run check`
Expected: PASS.

- [ ] **Step 5: Commit**

`feat(ts): accept a google native tool member key`

Timebox: 25 minutes.

---

### Task 4: Rust

**Files:**
- Modify: `rust/crates/oxa-ir/src/request.rs` (the native-tool check beginning at `let kind = object.get("type")`)
- Modify: `rust/crates/oxa-ir/tests/codec.rs`
- Modify: `rust/crates/oxa-chatcompletions/tests/nonstream.rs` (omission assertion only; `oxa-ir` does not depend on this crate)

**Interfaces:**
- Consumes: the shared table.
- Produces: the existing request validation function accepts G1–G3 and A1. Its `Err` text contains the required substring for G4–G11. No enum or public type changes.

- [ ] **Step 1: Write the failing test**

Add `accepts_google_native_tool_documents` and `rejects_invalid_google_native_tool_documents` to `codec.rs`, using the crate's existing request loader. Add `google_native_tool_is_omitted` to `oxa-chatcompletions/tests/nonstream.rs`.

- [ ] **Step 2: Run and confirm failure**

Run: `cd rust && cargo test -p oxa-ir --test codec google_native_tool --offline`
Expected: FAIL with `native tool definition requires a native type`.

- [ ] **Step 3: Implement the branch**

When `self.source == "google"`, apply the one-member rule to the already parsed object and return before the `type` check. Do not construct a replacement definition string.

- [ ] **Step 4: Run and confirm success**

Run: `cd rust && cargo test -p oxa-ir --test codec google_native_tool --offline && cargo test -p oxa-chatcompletions --test nonstream google_native_tool_is_omitted --offline`
Expected: PASS.

- [ ] **Step 5: Commit**

`feat(rust): accept a google native tool member key`

Timebox: 25 minutes.

---

### Task 5: Python

**Files:**
- Modify: `python/src/oxa/ir/codec.py` (the `tool_type == "native"` branch in `load_request`)
- Modify: `python/tests/test_native_tools.py`

**Interfaces:**
- Consumes: the shared table.
- Produces: `load_request` accepts G1–G3 and A1, raises `CodecError` containing the required substring for G4–G11, and leaves G2's definition string unchanged.

- [ ] **Step 1: Write the failing test**

Add `test_google_native_tool_identity` and `test_google_native_tool_is_omitted_by_chat_completions` to `python/tests/test_native_tools.py`, using `load_request` and the existing Chat Completions `encode_request`.

- [ ] **Step 2: Run and confirm failure**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_native_tools.NativeToolsTest.test_google_native_tool_identity`
Expected: FAIL with `native tool definition requires a native type`.

- [ ] **Step 3: Implement the branch**

When `source == "google"`, apply the one-member rule to `def_parsed` and continue to the existing `tools.append(...)` without reassigning `definition`. Do not change the Anthropic/OpenAI condition below it.

- [ ] **Step 4: Run and confirm success**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_native_tools`
Expected: PASS.

- [ ] **Step 5: Commit**

`feat(py): accept a google native tool member key`

Timebox: 25 minutes.

---

### Task 6: C++

**Files:**
- Modify: `cpp/src/ir.cpp` (the `t.type == "native"` branch beginning at the `def_type` check)
- Modify: `cpp/tests/test_native_tools.cpp`

**Interfaces:**
- Consumes: the shared table.
- Produces: `load_request` returns success for G1–G3 and A1. Rejection statuses contain the required substring. G2's loaded `definition` equals its input string.

- [ ] **Step 1: Write the failing test**

Add the table and the Chat Completions omission assertion to `cpp/tests/test_native_tools.cpp`, following the file's existing `CHECK` style and request loader.

- [ ] **Step 2: Run and confirm failure**

Run: `cmake --build cpp/build --config Debug --target test_native_tools && ctest --test-dir cpp/build -C Debug -R '^test_native_tools$' --output-on-failure`
Expected: the new acceptance check fails with `native tool definition requires a native type`.

- [ ] **Step 3: Implement the branch**

When `t.source == "google"`, inspect `def_json` for exactly one member and compare that key with `t.name`, then skip the `def_type` rule. Do not replace `t.definition`.

- [ ] **Step 4: Run and confirm success**

Run: the Step 2 command.
Expected: PASS.

- [ ] **Step 5: Commit**

`feat(cpp): accept a google native tool member key`

Timebox: 30 minutes.

---

### Task 7: Cross-language verification

- [ ] **Step 1: Run the focused suites and the constant gate**

Run: `make check-constants && cd go && go test -count=1 ./ir ./openai/chatcompletions && cd ../ts && npm run check && npm run build:test && node --test dist-test/test/native-tools.test.js && cd ../rust && cargo test -p oxa-ir --test codec google_native_tool --offline && cargo test -p oxa-chatcompletions --test nonstream google_native_tool_is_omitted --offline && cd ../python && PYTHONPATH=src python3 -m unittest tests.test_native_tools && cd .. && cmake --build cpp/build --config Debug --target test_native_tools && ctest --test-dir cpp/build -C Debug -R '^test_native_tools$' --output-on-failure`
Expected: every command exits 0.

- [ ] **Step 2: Confirm the vector suite is untouched**

Run: `git diff --name-only main...HEAD -- vectors spec/schema`
Expected: no file under `vectors/` or `spec/schema/` is listed for this plan's commits. Wave 0a commits already changed `vectors/`; inspect only commits created by Tasks 1–6.

- [ ] **Step 3: Report**

List the commits and every command result. Do not push or open a pull request.

Timebox: 20 minutes.

## Execution Notes

- **Ruling — Rust test names.** The plan named one test `google_native_tool_identity`, but the implementation has two tests with names that share the `google_native_tool` prefix. The filter is `google_native_tool`, so both run; the original filter would have matched zero tests and reported a meaningless `0 passed`.
- **Tasks 1–6 — verified, 2026-11-27.** Spec and both changelogs updated; five language commits landed. Go: `go test ./...` and `go vet` passed. TypeScript: `check`, `test:node` (313), and the native-tool file (9 tests) passed. Rust: workspace tests, clippy `-D warnings`, and `fmt --check` passed. Python: 242 unittest tests passed. C++: `ctest` 18/18 passed. No file under `vectors/` or `spec/schema/` changed in Tasks 1–6. Not pushed.

## Out of Scope

- The Gemini spoke, including decoding a wire `tools[]` item and merging adjacent `source: "google"` tools into one wire object.
- Splitting a multi-member Gemini tool during validation or decoding.
- Changing the Anthropic or OpenAI `type` / `name` / `server_label` rule, including its current lack of a `namespace` / `toolbox` rejection.
- New golden vectors, manifest regeneration, or vector-count updates.
- Version tags and `spec/README.md`'s current spec version.
