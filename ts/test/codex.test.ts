import assert from "node:assert/strict";
import * as responses from "../src/openai/responses/index.js";
import * as chatcompletions from "../src/openai/chatcompletions/index.js";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  CARRIER,
  catalog,
  classifyFlatKey,
  classifyTurnKey,
  inspectRequest,
  inspectTurn,
  type Field,
  type FieldCatalog,
  type Options,
  type TurnField,
  type TurnKind,
} from "../src/openai/codex/index.js";

const cases: {
  name: string;
  raw: string;
  source: "request" | "turn";
  options: Options;
  expected: unknown;
}[] = JSON.parse(
  readFileSync(
    new URL("../../../testdata/codex-metadata.json", import.meta.url),
    "utf8",
  ),
);
assert.ok(cases.length);
for (const c of cases) {
  test(`codex: ${c.name}`, () => {
    const inspect = c.source === "request" ? inspectRequest : inspectTurn;
    assert.deepEqual(inspect(c.raw, c.options), c.expected);
  });
}

// 公开清单必须等于清单文件的推导结果；期望值不经过生成表。
const catalogProbes: Record<TurnKind, string> = {
  string: '"probe"',
  number: "1",
  boolean: "true",
  object: "{}",
  array: "[]",
  null: "null",
  any: '"probe"',
};

function expectedCatalog(): FieldCatalog {
  const manifest = JSON.parse(
    readFileSync(
      new URL("../../../docs/codex-metadata-fields.json", import.meta.url),
      "utf8",
    ),
  ) as { groups?: unknown };
  assert.ok(Array.isArray(manifest.groups));
  const declaredFlat: string[] = [];
  const declaredTurn: TurnField[] = [];
  const observedTurn: string[] = [];
  for (const rawGroup of manifest.groups as Record<string, unknown>[]) {
    const path = rawGroup.path;
    const classification = rawGroup.classification;
    assert.ok(Array.isArray(path));
    assert.equal(typeof classification, "string");
    for (const [kind, bucket] of Object.entries(rawGroup)) {
      if (kind === "path" || kind === "classification" || kind === "source")
        continue;
      assert.ok(Array.isArray(bucket));
      const names = bucket as string[];
      if (classification === "observed") observedTurn.push(...names);
      else if (path.length === 1) declaredFlat.push(...names);
      else
        for (const key of names)
          declaredTurn.push({ key, kind: kind as TurnKind });
    }
  }
  declaredFlat.sort();
  declaredTurn.sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
  observedTurn.sort();
  return { declaredFlat, declaredTurn, observedTurn };
}

test("codex: catalog matches manifest", () => {
  assert.deepEqual(catalog(), expectedCatalog());
});

test("codex: catalog is sorted and unique", () => {
  const check = (name: string, keys: string[]) => {
    for (let i = 1; i < keys.length; i++) {
      const previous = keys[i - 1] ?? "";
      const current = keys[i] ?? "";
      assert.ok(previous < current, `${name}: ${current} after ${previous}`);
    }
  };
  const c = catalog();
  check("declaredFlat", [...c.declaredFlat]);
  for (const field of c.declaredTurn)
    assert.ok(field.kind in catalogProbes, `${field.key}: ${field.kind}`);
  check(
    "declaredTurn",
    c.declaredTurn.map((field) => field.key),
  );
  check("observedTurn", [...c.observedTurn]);
});

function inspectTurnField(key: string, value: string): Field {
  const report = inspectTurn(`{${JSON.stringify(key)}:${value}}`);
  assert.equal(report.code, undefined, JSON.stringify(key));
  assert.equal(report.fields.length, 1);
  const field = report.fields[0];
  assert.ok(field);
  return field;
}

function inspectFlatField(key: string, value: string): Field {
  const report = inspectRequest(
    `{"client_metadata":{${JSON.stringify(key)}:${value}}}`,
  );
  assert.equal(report.code, undefined, JSON.stringify(key));
  assert.ok(report.fields.length > 0);
  const field = report.fields[0];
  assert.ok(field);
  return field;
}

test("codex: catalog classifications agree with inspector", () => {
  const c = catalog();
  for (const field of c.declaredTurn) {
    const result = classifyTurnKey(field.key);
    assert.equal(result.classification, "declared");
    assert.equal(result.kind, field.kind);
    assert.equal(result.listed, true);
    const inspected = inspectTurnField(field.key, catalogProbes[field.kind]);
    assert.equal(inspected.classification, "declared");
    if (field.kind !== "any") assert.equal(inspected.type, field.kind);
  }
  for (const key of c.observedTurn) {
    assert.deepEqual(classifyTurnKey(key), {
      classification: "observed",
      kind: undefined,
      listed: true,
    });
    assert.equal(inspectTurnField(key, '"probe"').classification, "observed");
  }
  for (const key of c.declaredFlat) {
    assert.deepEqual(classifyFlatKey(key), {
      classification: "declared",
      listed: true,
    });
    const value = key === CARRIER ? '"{}"' : '"probe"';
    assert.equal(inspectFlatField(key, value).classification, "declared");
  }
  for (const key of [
    "parent_response_id",
    CARRIER,
    "UI_locale",
    "ui_locale.",
    "a.b",
    "",
  ]) {
    assert.deepEqual(classifyTurnKey(key), {
      classification: "unknown",
      kind: undefined,
      listed: false,
    });
    assert.equal(inspectTurnField(key, '"probe"').classification, "unknown");
  }
  for (const key of [
    "ui_locale",
    "request_kind",
    "workspaces",
    "UI_locale",
    "a.b",
    "",
  ]) {
    assert.deepEqual(classifyFlatKey(key), {
      classification: "unknown",
      listed: false,
    });
    assert.equal(inspectFlatField(key, '"probe"').classification, "unknown");
  }
});

test("codex: classifiers do not read or type-match payloads", () => {
  assert.deepEqual(classifyTurnKey("workspaces"), {
    classification: "declared",
    kind: "object",
    listed: true,
  });
  assert.equal(inspectTurn('{"workspaces":"wrong"}').code, "type_mismatch");
  assert.deepEqual(classifyFlatKey(CARRIER), {
    classification: "declared",
    listed: true,
  });
  assert.equal(
    inspectRequest('{"client_metadata":{"x-codex-turn-metadata":42}}').code,
    "type_mismatch",
  );
});

test("codex: catalog returns value copies", () => {
  const expected = expectedCatalog();
  const mutated = catalog() as {
    declaredFlat: string[];
    declaredTurn: TurnField[];
    observedTurn: string[];
  };
  mutated.declaredFlat[0] = "tampered";
  mutated.declaredTurn[0] = { key: "tampered", kind: "any" };
  mutated.observedTurn[0] = "tampered";
  assert.deepEqual(catalog(), expected);
  const observedKey = expected.observedTurn[0];
  assert.ok(observedKey !== undefined);
  assert.equal(classifyTurnKey(observedKey).classification, "observed");
  assert.equal(
    inspectTurn(`{${JSON.stringify(observedKey)}:"probe"}`).fields[0]
      ?.classification,
    "observed",
  );
});

test("codex: carrier constant and layers", () => {
  assert.equal(CARRIER, "x-codex-turn-metadata");
  const report = inspectRequest(
    '{"client_metadata":{"x-codex-turn-metadata":"{\\"request_kind\\":\\"turn\\"}"}}',
  );
  assert.equal(report.code, undefined);
  assert.deepEqual(report.fields[1]?.path, [
    "client_metadata",
    CARRIER,
    "request_kind",
  ]);
  assert.deepEqual(classifyFlatKey(CARRIER), {
    classification: "declared",
    listed: true,
  });
  assert.deepEqual(classifyTurnKey(CARRIER), {
    classification: "unknown",
    kind: undefined,
    listed: false,
  });
});

test("codex: invalid UTF-16 in source text", () => {
  assert.equal(inspectTurn('{"ui_locale":"\ud800"}').code, "invalid_json");
});

test("codex: byte budget precedes UTF-16 validation", () => {
  const raw = '{"ui_locale":"\ud800"}';
  assert.equal(inspectTurn(raw, { max_turn_bytes: 1 }).code, "byte_limit");
  assert.equal(
    inspectRequest(raw, { max_request_bytes: 1 }).code,
    "byte_limit",
  );
});

test("codex: invalid numeric options are rejected", () => {
  for (const bad of [
    { max_depth: 1.5 },
    { max_depth: "2" },
    { max_keys: Number.NaN },
    { max_fields: Number.POSITIVE_INFINITY },
    { max_turn_bytes: true },
  ]) {
    assert.throws(
      () => inspectTurn("{}", bad as unknown as Options),
      TypeError,
    );
  }
  assert.throws(
    () => inspectRequest("{}", { max_depth: 1.5 } as unknown as Options),
    TypeError,
  );
});

// 默认预算下，大字节输入可接受；max_fields 默认 1,024，可调高到硬上限，
// 超过默认值的元数据不应被 1,024 硬截断（spec/23）。
test("codex: default budgets accept large realistic input", () => {
  const build = (n: number) =>
    `{${Array.from({ length: n }, (_, i) => `"k${i}":0`).join(",")}}`;
  const atDefault = build(1024);
  const defaultReport = inspectTurn(atDefault);
  assert.equal(defaultReport.code, undefined);
  assert.equal(defaultReport.fields.length, 1024);
  const overDefault = build(1025);
  const overReport = inspectTurn(overDefault);
  assert.equal(overReport.status, "limit_exceeded");
  assert.equal(overReport.code, "field_limit");
  const raisedReport = inspectTurn(overDefault, { max_fields: 1025 });
  assert.equal(raisedReport.code, undefined);
  assert.equal(raisedReport.fields.length, 1025);
  const large = build(20000);
  assert.equal(inspectTurn(large, { max_fields: 20000 }).fields.length, 20000);
  assert.equal(
    inspectTurn(large, { max_fields: 2000000 }).fields.length,
    20000,
  );
  assert.equal(inspectTurn(`{"x":"${"a".repeat(70000)}"}`).code, undefined);
  assert.equal(
    inspectRequest(`{"client_metadata":{"x":"${"a".repeat(8500000)}"}}`).code,
    undefined,
  );
});

test("codex: inherited option does not enable extraction", () => {
  const inherited = Object.create({ include_ui_locale: true }) as Options;
  assert.equal(
    inspectTurn('{"ui_locale":"fr"}', inherited).ui_locale,
    undefined,
  );
  assert.equal(inspectTurn('{"ui_locale":"fr"}', {}).ui_locale, undefined);
  assert.equal(
    inspectTurn('{"ui_locale":"fr"}', { include_ui_locale: true }).ui_locale,
    "fr",
  );
});

test("codex: mixed raw and escaped surrogates are rejected", () => {
  for (const value of ["\ud800\\udc00", "\\ud800\udc00"]) {
    const report = inspectTurn(`{"ui_locale":"${value}"}`);
    assert.equal(report.status, "malformed", JSON.stringify(value));
    assert.equal(report.code, "invalid_json");
  }
});

test("codex: large unrelated request is not materialized", () => {
  const raw = JSON.stringify({ input: "x".repeat(4 * 1024 * 1024) });
  assert.equal(inspectRequest(raw).status, "absent");
});

test("codex: inspection stays independent of conversion", () => {
  const raw = `{"model":"m","input":[{"role":"user","content":"Weather?"},{"type":"function_call","call_id":"c","name":"weather","arguments":"{ \\"n\\" : 1.00 }"},{"type":"function_call_output","call_id":"c","output":"ok"}],"metadata":{"visible":"yes"},"client_metadata":{"session_id":"PRIVATE","x-codex-turn-metadata":"{\\"ui_locale\\":\\"PRIVATE\\",\\"ui_locale\\":\\"PRIVATE\\"}"}}`;
  assert.equal(
    inspectRequest(raw, { include_ui_locale: true }).code,
    "duplicate_key",
  );
  const decoded = responses.decodeRequestJSON(raw);
  assert.ok(decoded.losses.some((l) => l.path === "client_metadata"));
  const encoded = responses.encodeRequest(decoded.value);
  const text = JSON.stringify(encoded.value);
  assert.ok(!text.includes("PRIVATE") && !text.includes("session_id"));
  assert.ok(text.includes("1.00"), "tool arguments preserved verbatim");
  const cross = chatcompletions.encodeRequest(decoded.value);
  assert.ok(!JSON.stringify(cross.value).includes("PRIVATE"));
});

// 字节预算按码点的 UTF-8 宽度计：孤立代理码点算 3 字节，预算先于编码校验（spec/23）。
test("codex: lone surrogate counts as three bytes before budget", () => {
  const raw = '{"x":"\ud800中"}';
  assert.equal(inspectTurn(raw, { max_turn_bytes: 12 }).code, "byte_limit");
  assert.equal(
    inspectRequest(raw, { max_request_bytes: 12 }).code,
    "byte_limit",
  );
  assert.equal(inspectTurn(raw, { max_turn_bytes: 14 }).code, "invalid_json");
});

// 通用向量比较器按无序集合核对 Loss；这里直接锁定 client_metadata 向量的源顺序（spec/02 §3）。
test("codex: conversion vectors keep loss order", () => {
  for (const name of ["desktop", "turn", "unknown"]) {
    const vector = JSON.parse(
      readFileSync(
        new URL(
          `../../../vectors/responses/nonstream/codex-${name}-request-to-ir.json`,
          import.meta.url,
        ),
        "utf8",
      ),
    ) as { input: unknown; expected_losses: { path: string }[] };
    // JS 对象保留非整数键的插入顺序，重新序列化不会打乱成员次序。
    const raw = JSON.stringify(vector.input);
    assert.deepEqual(
      responses.decodeRequestJSON(raw).losses.map((l) => l.path),
      vector.expected_losses.map((l) => l.path),
      name,
    );
  }
});

// 报告里的键名和提取值不能共享请求文本的存储：调用方持有报告时，请求正文必须可回收。
// 字符串切片会共享底层存储，所以在一个可强制 GC 的子进程里测量。
test("codex: reports do not retain request text", () => {
  const moduleUrl = new URL("../src/openai/codex/index.js", import.meta.url)
    .href;
  const script = `
    const { inspectRequest } = await import(${JSON.stringify(moduleUrl)});
    const heap = () => { globalThis.gc(); globalThis.gc(); return process.memoryUsage().heapUsed; };
    const tick = () => new Promise((resolve) => setImmediate(resolve));
    const MiB = 1024 * 1024;
    for (let i = 0; i < 20; i++) inspectRequest('{"client_metadata":{"x-codex-turn-metadata":"{}"}}');
    const run = () => {
      const reports = [];
      const before = heap();
      for (let i = 0; i < 5; i++) {
        reports.push(inspectRequest(
          '{"input":"' + i + 'x'.repeat(8 * MiB) + '","client_metadata":{"x-codex-turn-metadata":"{}"}}',
        ));
      }
      return { before, reports };
    };
    // 等栈帧弹出后再测量，避免调用栈上残留的指针保住最后一次迭代的输入。
    const { before, reports } = await tick().then(run);
    await tick();
    const retained = (heap() - before) / MiB;
    const escaped = [];
    for (const chunk of ["\\\\n", "\\\\u4e2d"]) {
      const raw = '{"client_metadata":{"' + chunk.repeat(4 * MiB / chunk.length) + '":"x"}}';
      raw.charCodeAt(raw.length - 1);
      heap();
      const base = process.resourceUsage().maxRSS;
      const report = inspectRequest(raw, { max_fields: 1 });
      if (report.status !== "parsed" || report.fields.length !== 1) throw new Error("escape probe");
      escaped.push((process.resourceUsage().maxRSS - base) / 1024);
    }
    console.log(JSON.stringify({ retained, escaped, bytes: JSON.stringify(reports).length }));
  `;
  const child = spawnSync(
    process.execPath,
    [
      "--expose-gc",
      "--max-old-space-size=512",
      "--input-type=module",
      "-e",
      script,
    ],
    { encoding: "utf8", timeout: 120_000 },
  );
  assert.equal(child.status, 0, child.stderr);
  const line = child.stdout.trim().split("\n").pop();
  assert.ok(line, child.stdout);
  const measured = JSON.parse(line) as {
    retained: number;
    escaped: number[];
    bytes: number;
  };
  assert.ok(measured.bytes < 4096, "reports stay small");
  // 修复前分别约为 40 MiB 与 150 MiB。
  assert.ok(measured.retained < 4, `retained ${measured.retained} MiB`);
  for (const peak of measured.escaped)
    assert.ok(peak < 64, `escaped key peak ${peak} MiB`);
});
