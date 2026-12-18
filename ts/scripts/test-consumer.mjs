import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import path from "node:path";

const packageRoot = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "..",
);
const node = process.execPath;
const temporaryRoot = mkdtempSync(
  path.join(tmpdir(), "oxa-typescript-consumer-"),
);
const npmConfig = path.join(temporaryRoot, ".npmrc");
writeFileSync(npmConfig, "");
const npmEnvironment = { ...process.env, NPM_CONFIG_USERCONFIG: npmConfig };
delete npmEnvironment.npm_config_allow_scripts;
delete npmEnvironment.NPM_CONFIG_ALLOW_SCRIPTS;

const npmCli = process.env.npm_execpath;
if (npmCli === undefined) {
  throw new Error("test:consumer must be invoked through npm");
}

function runNpm(args, options) {
  return execFileSync(process.execPath, [npmCli, ...args], options);
}

try {
  const packDirectory = path.join(temporaryRoot, "package");
  const consumerDirectory = path.join(temporaryRoot, "consumer");
  mkdirSync(packDirectory);
  mkdirSync(consumerDirectory);
  const packResult = JSON.parse(
    runNpm(
      ["pack", "--json", "--silent", "--pack-destination", packDirectory],
      {
        cwd: packageRoot,
        encoding: "utf8",
        env: npmEnvironment,
      },
    ),
  );
  const packed = Array.isArray(packResult)
    ? packResult
    : Object.values(packResult);
  const tarball = path.join(packDirectory, packed[0].filename);

  writeFileSync(
    path.join(consumerDirectory, "package.json"),
    JSON.stringify({ private: true, type: "module" }),
  );
  runNpm(
    ["install", "--no-audit", "--no-fund", "--package-lock=false", tarball],
    { cwd: consumerDirectory, env: npmEnvironment, stdio: "inherit" },
  );

  writeFileSync(
    path.join(consumerDirectory, "runtime.mjs"),
    `import assert from "node:assert/strict";
import { packageName, ir, json, sse, stream, chatcompletions, codex, responses, anthropic, jev, interactions } from "@elkpi/oxa";
import * as codexSubpath from "@elkpi/oxa/openai/codex";
import * as error from "@elkpi/oxa/error";
import * as loss from "@elkpi/oxa/loss";
import * as modelmap from "@elkpi/oxa/modelmap";
import * as irSubpath from "@elkpi/oxa/ir";
import * as jsonSubpath from "@elkpi/oxa/json";
import * as sseSubpath from "@elkpi/oxa/sse";
import * as streamSubpath from "@elkpi/oxa/stream";
import * as chatSubpath from "@elkpi/oxa/openai/chatcompletions";
import * as responsesSubpath from "@elkpi/oxa/openai/responses";
import * as anthropicSubpath from "@elkpi/oxa/anthropic/messages";
import * as jevSubpath from "@elkpi/oxa/systemone/jev";
import * as interactionsSubpath from "@elkpi/oxa/google/interactions";

assert.equal(packageName, "@elkpi/oxa");
for (const [rootModule, subpathModule] of [
  [ir, irSubpath], [json, jsonSubpath], [sse, sseSubpath], [stream, streamSubpath],
  [chatcompletions, chatSubpath], [responses, responsesSubpath], [anthropic, anthropicSubpath],
  [codex, codexSubpath], [jev, jevSubpath], [interactions, interactionsSubpath],
]) {
  assert.deepEqual(Object.keys(rootModule), Object.keys(subpathModule));
}
assert.equal(codex.inspectTurn('{"ui_locale":"fr"}').fields[0].classification, "observed");
assert.equal(codex.CARRIER, "x-codex-turn-metadata");
assert.equal(codex.catalog().declaredTurn.length, 30);
assert.deepEqual(
  codex.classifyTurnKey("workspaces"),
  { classification: "declared", kind: "object", listed: true },
);
assert.deepEqual(
  codex.classifyFlatKey(codex.CARRIER),
  { classification: "declared", listed: true },
);
assert.equal(typeof error.OxaError, "function");
assert.deepEqual(Object.keys(loss), []);
assert.equal(modelmap.mapModel(undefined, "model"), "model");
const request = json.parseJson('{"model":"m","input":"Hello"}');
const decoded = interactionsSubpath.decodeRequest(request);
const converted = chatcompletions.encodeRequest(decoded.value);
assert.equal(converted.value.messages[0].content, "Hello");
assert.equal(converted.losses.length, 0);
console.log("clean ESM consumer import passed");
`,
  );
  writeFileSync(
    path.join(consumerDirectory, "consumer.ts"),
    `import { packageName, mapModel, type Loss } from "@elkpi/oxa";
import { OxaError, type OxaErrorCode } from "@elkpi/oxa/error";
import type { ConversionResult } from "@elkpi/oxa/loss";
import type { ModelMapper } from "@elkpi/oxa/modelmap";
import type { AudioBlock, AudioSource, Request } from "@elkpi/oxa/ir";
import type { JsonText } from "@elkpi/oxa/json";
import type { SseEvent } from "@elkpi/oxa/sse";
import type { StreamDecoder } from "@elkpi/oxa/stream";
import type { ChatCompletionsChunk } from "@elkpi/oxa/openai/chatcompletions";
import type { ResponsesStreamEvent } from "@elkpi/oxa/openai/responses";
import type { AnthropicStreamEvent } from "@elkpi/oxa/anthropic/messages";

const mapper: ModelMapper = (model) => model;
const result: ConversionResult<string> = { value: mapModel(mapper, packageName), losses: [] };
const values: [readonly Loss[], OxaError, OxaErrorCode, Request?, JsonText?, SseEvent?, StreamDecoder<unknown, unknown>?, ChatCompletionsChunk?, ResponsesStreamEvent?, AnthropicStreamEvent?] = [
  result.losses, new OxaError("invalid-json", "consumer"), "invalid-json",
];
const source: AudioSource = { type: "inline", media_type: "audio/wav", data: "QQ==" };
const audio: AudioBlock = { type: "audio", source };
const request: Request = { model: "fixture", messages: [{ role: "user", content: [audio] }] };
void values;
void request;
`,
  );
  writeFileSync(
    path.join(consumerDirectory, "tsconfig.json"),
    JSON.stringify({
      compilerOptions: {
        exactOptionalPropertyTypes: true,
        module: "NodeNext",
        moduleResolution: "NodeNext",
        noEmit: true,
        skipLibCheck: false,
        strict: true,
        target: "ES2022",
      },
      files: ["consumer.ts"],
    }),
  );

  execFileSync(
    node,
    [
      path.join(packageRoot, "node_modules", "typescript", "bin", "tsc"),
      "-p",
      "tsconfig.json",
    ],
    { cwd: consumerDirectory, stdio: "inherit" },
  );
  execFileSync(node, ["runtime.mjs"], {
    cwd: consumerDirectory,
    stdio: "inherit",
  });
  console.log("clean TypeScript consumer typecheck passed");
} finally {
  rmSync(temporaryRoot, { recursive: true, force: true });
}
