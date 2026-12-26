import { OxaError } from "../../error.js";
import {
  cacheWriteUsageOmissions,
  maxUsageTokens,
  parseUsageInteger,
  responseSignatureBindings,
  validateUsage,
  type Block,
  type ConversionResultWithCitations,
  type ConversionResultWithSignatureBindings,
  type Response,
  type StopReason,
  type Usage,
  type WebCitation,
} from "../../ir/index.js";
import {
  integer,
  isJsonArray,
  isJsonNumber,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { mapModel } from "../../modelmap.js";
import { CallRegistry } from "./call-registry.js";
import { extractWebCitations, type CitationPart } from "./citations.js";
import { decodePart } from "./parts.js";
import type { GeminiOptions } from "./request.js";

function object(value: JsonValue | undefined, path: string): JsonObject {
  if (
    value === undefined ||
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    throw new OxaError("type-violation", `gemini: ${path} must be an object`);
  return value;
}

/** Decode cumulative Gemini token usage without narrowing integer tokens. */
export function decodeUsage(
  value: JsonValue | undefined,
): ConversionResult<Usage> {
  if (value === undefined)
    return { value: { input_tokens: 0n, output_tokens: 0n }, losses: [] };
  const usage = object(value, "usageMetadata");
  const count = (field: string): bigint => {
    const token = usage[field];
    if (token === undefined) return 0n;
    if (!isJsonNumber(token))
      throw new OxaError(
        "type-violation",
        `gemini: usageMetadata.${field} must be an integer`,
      );
    return parseUsageInteger(token, `usageMetadata.${field}`);
  };
  const input = count("promptTokenCount");
  const candidates = count("candidatesTokenCount");
  const thoughts = count("thoughtsTokenCount");
  const cached = count("cachedContentTokenCount");
  // Present totalTokenCount must still be a non-negative integer even though
  // the IR derives its own total (N-GM-34).
  void count("totalTokenCount");
  const outputTokens = candidates + thoughts;
  if (outputTokens > maxUsageTokens)
    throw new OxaError(
      "type-violation",
      "gemini: usageMetadata candidatesTokenCount + thoughtsTokenCount exceeds int64",
    );
  const losses: Loss[] = [];
  for (const key of Object.keys(usage))
    if (
      ![
        "promptTokenCount",
        "candidatesTokenCount",
        "thoughtsTokenCount",
        "cachedContentTokenCount",
        "totalTokenCount",
      ].includes(key)
    )
      losses.push({
        path: `usageMetadata.${key}`,
        field: key,
        reason: "unmapped-field",
        detail: `Gemini usage field ${key} has no IR equivalent`,
      });
  const decoded: Usage = {
    input_tokens: input,
    output_tokens: outputTokens,
    ...(usage.cachedContentTokenCount === undefined
      ? {}
      : { input_tokens_details: { cached_tokens: cached } }),
    ...(usage.thoughtsTokenCount === undefined
      ? {}
      : { output_tokens_details: { reasoning_tokens: thoughts } }),
  };
  validateUsage(decoded);
  return { value: decoded, losses };
}

/** Encode IR usage into Gemini cumulative usageMetadata (N-GM-37). */
export function encodeUsage(
  value: Usage,
  fail: (message: string) => never = (message) => {
    throw new OxaError("type-violation", `gemini: ${message}`);
  },
): ConversionResult<JsonObject> {
  validateUsage(value);
  const reasoning = value.output_tokens_details?.reasoning_tokens ?? 0n;
  if (reasoning > value.output_tokens)
    return fail("reasoning tokens exceed output tokens");
  const total = value.input_tokens + value.output_tokens;
  if (total > maxUsageTokens) return fail("usage total exceeds int64");
  return {
    value: {
      promptTokenCount: integer(value.input_tokens),
      candidatesTokenCount: integer(value.output_tokens - reasoning),
      totalTokenCount: integer(total),
      ...(value.input_tokens_details === undefined
        ? {}
        : {
            cachedContentTokenCount: integer(
              value.input_tokens_details.cached_tokens,
            ),
          }),
      ...(value.output_tokens_details === undefined
        ? {}
        : { thoughtsTokenCount: integer(reasoning) }),
    },
    losses: cacheWriteUsageOmissions(value),
  };
}

const INT64_MIN = -(1n << 63n);
const INT64_MAX = (1n << 63n) - 1n;

function validateCandidateInteger(
  value: JsonValue | undefined,
  path: string,
): void {
  if (value === undefined || value === null) return;
  if (!isJsonNumber(value) || !value.isInteger)
    throw new OxaError("type-violation", `gemini: ${path} must be an integer`);
  const token = value.token;
  const digits = token.length - (token.charCodeAt(0) === 45 ? 1 : 0);
  if (digits <= 18) return;
  const parsed = BigInt(token);
  if (parsed < INT64_MIN || parsed > INT64_MAX)
    throw new OxaError("type-violation", `gemini: ${path} must be an integer`);
}

/** N-GM-17 type rules for the retained candidate, shared by response decode
 * and streaming chunk decode. */
export function validateCandidateFieldTypes(candidate: JsonObject): void {
  validateCandidateInteger(candidate.index, "candidates[0].index");
  const finishMessage = candidate.finishMessage;
  if (
    finishMessage !== undefined &&
    finishMessage !== null &&
    typeof finishMessage !== "string"
  )
    throw new OxaError(
      "type-violation",
      "gemini: candidates[0].finishMessage must be a string",
    );
  const continuationToken = candidate.continuationToken;
  if (
    continuationToken !== undefined &&
    continuationToken !== null &&
    typeof continuationToken !== "string"
  )
    throw new OxaError(
      "type-violation",
      "gemini: candidates[0].continuationToken must be a string",
    );
  const avg = candidate.avgLogprobs;
  if (
    avg !== undefined &&
    avg !== null &&
    (!isJsonNumber(avg) || !Number.isFinite(Number(avg.token)))
  )
    throw new OxaError(
      "type-violation",
      "gemini: candidates[0].avgLogprobs must be a number",
    );
  validateCandidateInteger(candidate.tokenCount, "candidates[0].tokenCount");
}

/** N-GM-17 presence rule: string fields need a non-empty value, numeric
 * fields a non-null value, and raw JSON fields count whenever the member
 * exists. */
function candidateFieldPresent(
  key: string,
  value: JsonValue | undefined,
): boolean {
  if (key === "finishMessage" || key === "continuationToken")
    return value !== undefined && value !== null && value !== "";
  if (key === "avgLogprobs" || key === "tokenCount")
    return value !== undefined && value !== null;
  return true;
}

/** Decode one Gemini response candidate into the IR. */
export function decodeResponse(
  wire: JsonObject,
  options: GeminiOptions = {},
): ConversionResult<Response> {
  const result = decodeResponseInternal(wire, options, false);
  return { value: result.value, losses: result.losses };
}

/** Explicit Gemini decode entry returning the non-document WebCitation
 * companion (spec/18 N-GM-63–N-GM-65). Default decode is unchanged. */
export function decodeResponseWithCitations(
  wire: JsonObject,
  options: GeminiOptions = {},
): ConversionResultWithCitations<Response> {
  return decodeResponseInternal(wire, options, true);
}

function decodeResponseInternal(
  wire: JsonObject,
  options: GeminiOptions,
  withCitations: boolean,
): ConversionResultWithCitations<Response> {
  if (
    (wire.responseId !== undefined && typeof wire.responseId !== "string") ||
    (wire.modelVersion !== undefined && typeof wire.modelVersion !== "string")
  )
    throw new OxaError("type-violation", "gemini: invalid response identity");
  const id = typeof wire.responseId === "string" ? wire.responseId : "";
  const model = mapModel(
    options.modelMapper,
    typeof wire.modelVersion === "string" ? wire.modelVersion : "",
  );
  const losses: Loss[] = [];
  const usage = decodeUsage(wire.usageMetadata);
  if (!isJsonArray(wire.candidates) || wire.candidates.length === 0) {
    const feedback =
      wire.promptFeedback === undefined
        ? undefined
        : object(wire.promptFeedback, "promptFeedback");
    if (typeof feedback?.blockReason !== "string" || !feedback.blockReason)
      throw new OxaError(
        "type-violation",
        "gemini: response carries no candidates",
      );
    losses.push({
      path: "promptFeedback.blockReason",
      field: "blockReason",
      reason: "degraded",
      detail: "promptFeedback block reason degrades to refusal",
    });
    if (feedback.safetyRatings !== undefined) {
      if (!isJsonArray(feedback.safetyRatings))
        throw new OxaError(
          "type-violation",
          "gemini: safetyRatings must be an array",
        );
      feedback.safetyRatings.forEach((rating, i) => {
        for (const key of Object.keys(
          object(rating, `promptFeedback.safetyRatings[${i}]`),
        ))
          losses.push({
            path: `promptFeedback.safetyRatings[${i}].${key}`,
            field: key,
            reason: "unmapped-field",
            detail: `Gemini safety rating field ${key} has no IR equivalent`,
          });
      });
    }
    for (const key of Object.keys(feedback))
      if (key !== "blockReason" && key !== "safetyRatings")
        losses.push({
          path: `promptFeedback.${key}`,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
    for (const key of Object.keys(wire))
      if (
        ![
          "responseId",
          "modelVersion",
          "candidates",
          "promptFeedback",
          "usageMetadata",
        ].includes(key)
      )
        losses.push({
          path: key,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
    return {
      value: {
        id,
        model,
        content: [],
        stop_reason: "refusal",
        usage: usage.value,
      },
      citations: [],
      losses: [...losses, ...usage.losses],
    };
  }
  for (let i = 1; i < wire.candidates.length; i++)
    losses.push({
      path: `candidates[${i}]`,
      field: "type",
      reason: "unsupported-semantic",
      detail: "additional candidates are not represented",
    });
  const candidate = object(wire.candidates[0], "candidates[0]");
  validateCandidateFieldTypes(candidate);
  const blocks: Block[] = [];
  const partBlocks: (Block | undefined)[] = [];
  const partBlockIndexes: number[] = [];
  if (candidate.content !== undefined) {
    const content = object(candidate.content, "candidates[0].content");
    if (!isJsonArray(content.parts))
      throw new OxaError(
        "type-violation",
        "gemini: candidate parts must be an array",
      );
    const calls = new CallRegistry();
    content.parts.forEach((value, index) => {
      const part = decodePart(
        object(value, `candidates[0].content.parts[${index}]`),
        {
          contentIndex: 0,
          partIndex: index,
          path: `candidates[0].content.parts[${index}]`,
        },
        calls,
        "model",
        true,
      );
      partBlocks.push(part.value);
      losses.push(...part.losses);
    });
    partBlocks.forEach((block) => {
      if (block === undefined) {
        partBlockIndexes.push(-1);
        return;
      }
      const last = blocks[blocks.length - 1];
      if (
        block.type === "text" &&
        block.text === "" &&
        block.signature !== undefined &&
        last?.type === "text" &&
        last.signature === undefined
      ) {
        blocks[blocks.length - 1] = {
          ...last,
          signature: block.signature,
        };
        partBlockIndexes.push(blocks.length - 1);
      } else {
        partBlockIndexes.push(blocks.length);
        blocks.push(block);
      }
    });
  }
  if (typeof candidate.finishReason !== "string" || !candidate.finishReason)
    throw new OxaError(
      "type-violation",
      "gemini: response candidate has no finishReason",
    );
  const reason = candidate.finishReason;
  let stop: StopReason;
  if (reason === "STOP")
    stop = blocks.some((b) => b.type === "tool_use") ? "tool_use" : "end_turn";
  else if (reason === "MAX_TOKENS") stop = "max_tokens";
  else if (
    [
      "SAFETY",
      "RECITATION",
      "LANGUAGE",
      "BLOCKLIST",
      "PROHIBITED_CONTENT",
      "SPII",
      "ESCALATION",
      "PUP_LIMITED_DISABLED",
    ].includes(reason) ||
    reason.startsWith("IMAGE_")
  ) {
    stop = "refusal";
    losses.push({
      path: "candidates[0].finishReason",
      field: "finishReason",
      reason: "degraded",
      detail: `filtered finish reason ${reason} has no IR equivalent`,
    });
  } else {
    stop = "other";
    losses.push({
      path: "candidates[0].finishReason",
      field: "finishReason",
      reason: "unmapped-value",
      detail: `unmapped finish reason ${reason}`,
    });
  }
  for (const key of Object.keys(candidate)) {
    if (["index", "content", "finishReason"].includes(key)) continue;
    if (
      withCitations &&
      (key === "citationMetadata" || key === "groundingMetadata")
    )
      continue;
    if (!candidateFieldPresent(key, candidate[key])) continue;
    losses.push({
      path: `candidates[0].${key}`,
      field: key,
      reason: "unmapped-field",
      detail: `Gemini candidate field ${key} has no IR equivalent`,
    });
  }
  let citations: WebCitation[] = [];
  if (
    withCitations &&
    (candidate.groundingMetadata !== undefined ||
      candidate.citationMetadata !== undefined)
  ) {
    // N-GM-64 verifies the segment against the part's own text: a part whose
    // empty text the signed-empty merge folded into the previous block keeps
    // its empty text, so a range inside it reports L31. BlockIndex is still
    // the final IR position.
    const parts: CitationPart[] = partBlocks.map((block, j) => {
      const blockIndex = partBlockIndexes[j] ?? -1;
      if (blockIndex >= 0 && block?.type === "text")
        return { blockIndex, text: block.text, isText: true };
      return { blockIndex: -1, text: "", isText: false };
    });
    const extracted = extractWebCitations(
      [
        {
          grounding: candidate.groundingMetadata,
          citation: candidate.citationMetadata,
        },
      ],
      parts,
    );
    citations = extracted.citations;
    losses.push(...extracted.losses);
  }
  for (const key of Object.keys(wire))
    if (
      ![
        "responseId",
        "modelVersion",
        "candidates",
        "promptFeedback",
        "usageMetadata",
      ].includes(key)
    )
      losses.push({
        path: key,
        field: key,
        reason: "unmapped-field",
        detail: `Gemini ${key} has no IR equivalent`,
      });
  losses.push(...usage.losses);
  return {
    value: {
      id,
      model,
      content: blocks,
      stop_reason: stop,
      usage: usage.value,
    },
    citations,
    losses,
  };
}

/** Explicit Gemini decode entry returning native signature bindings. */
export function decodeResponseWithSignatureBindings(
  wire: JsonObject,
  options: GeminiOptions = {},
): ConversionResultWithSignatureBindings<Response> {
  const result = decodeResponse(wire, options);
  return {
    ...result,
    bindings: responseSignatureBindings(result.value, "generate_content"),
  };
}
