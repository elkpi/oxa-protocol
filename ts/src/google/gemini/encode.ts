import { OxaError } from "../../error.js";
import {
  audioNativeOmissionLosses,
  NATIVE_KIND_RESUMPTION,
  RESUMPTION_LOSS_DETAIL,
} from "../../ir/native.js";
import {
  COMPACTION_ITEM_LOSS_DETAIL,
  classifyToolCalls,
  planStrictRequest,
  requestSchemaSites,
  requestSignatureGate,
  requestSignatureRef,
  responseFormatHost,
  terminalNotEncodableLoss,
  toolHost,
  validateTerminal,
  validateRequest,
  hasRunningToolResults,
  validateUsage,
  phaseOmissions,
  thinkingKindOmissions,
  validateBlockStandardFields,
  SCHEMA_DIALECT_GEMINI_SCHEMA,
  SCHEMA_TARGET_GEMINI,
  type Block,
  type NativeAnnotation,
  type Request,
  type Response,
  type SignatureBinding,
  type SignatureGate,
  type StrictRequestPlan,
  type Terminal,
} from "../../ir/index.js";
import {
  canonicalJson,
  fromValue,
  integer,
  isJsonArray,
  isJsonNumber,
  parseJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import { assertSourceMatches } from "../../json/source-validation.js";
import type {
  ConversionResult,
  Loss,
  StrictConversionResult,
} from "../../loss.js";
import { mapModel } from "../../modelmap.js";
import type { GeminiOptions } from "./request.js";
import { encodeUsage } from "./response.js";

export interface GeminiEncodeOptions extends GeminiOptions {
  /** Selects checked request encoding with these request-position bindings. */
  readonly signatureBindings?: readonly SignatureBinding[];
}

type Call = { readonly name: string; readonly native: boolean };
function fail(message: string): never {
  throw new OxaError("type-violation", `gemini: ${message}`);
}

/** N-GM-24: whether a named tool choice references a tool Gemini drops. */
function toolChoiceDropped(
  req: Request,
  name: string | undefined,
  toolType: "function" | "custom" | "native" | "apply_patch" | undefined,
): boolean {
  const kind = toolType ?? "function";
  const tools = req.tools ?? [];
  switch (kind) {
    case "function":
      return !tools.some(
        (tool) =>
          tool.name === name &&
          (tool.type === undefined || tool.type === "function"),
      );
    case "native":
      return !tools.some(
        (tool) =>
          tool.type === "native" &&
          tool.name === name &&
          tool.source === "google",
      );
    default:
      return true;
  }
}
function encodeParts(
  blocks: readonly Block[],
  path: string,
  calls: Map<string, Call>,
  losses: Loss[],
  allowAudio = false,
  gate?: SignatureGate,
  messageIndex?: number,
  sourceMessageLength?: number,
): JsonObject[] {
  const parts: JsonObject[] = [];
  let sawCall = false;
  for (const [i, block] of blocks.entries()) {
    const loc = `${path}[${i}]`;
    validateBlockStandardFields(block, loc);
    const resolved =
      gate !== undefined && messageIndex !== undefined
        ? gate.resolve(requestSignatureRef(messageIndex, i), block, loc)
        : undefined;
    if (resolved?.loss !== undefined) losses.push(resolved.loss);
    const originalSignature =
      block.type === "text" ||
      block.type === "thinking" ||
      block.type === "tool_use"
        ? block.signature
        : undefined;
    const signature =
      resolved === undefined
        ? originalSignature
        : resolved.signature === ""
          ? undefined
          : resolved.signature;
    switch (block.type) {
      case "text": {
        // `blocks` is one pre-merge message; the sole-block rule reads the
        // size of the group the block merges into (spec/18 N-GM-26).
        const soleBlock = (sourceMessageLength ?? blocks.length) === 1;
        if (
          !soleBlock &&
          block.text === "" &&
          signature === undefined &&
          !block.citations?.length &&
          !block.native?.length
        )
          break;
        if (block.citations?.length)
          losses.push({
            path: `${loc}.citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail: "Gemini has no text citations field",
          });
        losses.push(...phaseOmissions(`${loc}.phase`, block.phase));
        losses.push(...foreignNativeLosses(block.native, loc));
        parts.push({
          text: block.text,
          ...(signature === undefined ? {} : { thoughtSignature: signature }),
        });
        break;
      }
      case "thinking":
        losses.push(...foreignNativeLosses(block.native, loc));
        losses.push(...thinkingKindOmissions(`${loc}.kind`, block.kind));
        parts.push({
          text: block.thinking,
          thought: true,
          ...(signature === undefined ? {} : { thoughtSignature: signature }),
        });
        break;
      case "audio":
        if (!allowAudio)
          losses.push({
            path: loc,
            field: "type",
            reason: "unsupported-semantic",
            detail: "audio input has no representation on the target face",
          });
        else if (block.source.type === "inline") {
          parts.push({
            inlineData: {
              mimeType: block.source.media_type,
              data: block.source.data,
            },
          });
          losses.push(...audioNativeOmissionLosses(block, loc, "gemini"));
        } else if (
          block.source.provider === "google" &&
          block.source.reference_type === "file_uri"
        ) {
          parts.push({
            fileData: {
              mimeType: block.source.media_type,
              fileUri: block.source.value,
            },
          });
          losses.push(...audioNativeOmissionLosses(block, loc, "gemini"));
        } else
          losses.push({
            path: loc,
            field: "type",
            reason: "unsupported-semantic",
            detail: "audio input has no representation on the target face",
          });
        break;
      case "image":
      case "document": {
        if (
          block.type === "document" &&
          (block.file_id !== undefined ||
            (block.media_type !== undefined &&
              block.media_type !== "application/pdf"))
        )
          fail(`${loc} document must be PDF`);
        const mimeType =
          block.type === "document"
            ? "application/pdf"
            : (block.media_type ?? "");
        const sizeBefore = parts.length;
        if (block.data !== undefined)
          parts.push({ inlineData: { mimeType, data: block.data } });
        else if (block.url !== undefined && mimeType !== "")
          parts.push({ fileData: { mimeType, fileUri: block.url } });
        else if (block.url !== undefined)
          losses.push({
            path: loc,
            field: "media_type",
            reason: "unsupported-semantic",
            detail: "Gemini image URLs require a media type",
          });
        else fail(`${loc} media has no data or URL`);
        if (parts.length > sizeBefore)
          losses.push(...foreignNativeLosses(block.native, loc));
        break;
      }
      case "tool_use": {
        if (block.id === "" || block.name === "")
          fail(`${loc} functionCall requires non-empty id and name`);
        losses.push(...foreignNativeLosses(block.native, loc));
        if (!sawCall && !block.signature)
          losses.push({
            path: loc,
            field: "signature",
            reason: "degraded",
            detail: "function call history carries no thought signature",
          });
        sawCall = true;
        const args = parseJson(block.input);
        if (
          args === null ||
          typeof args !== "object" ||
          isJsonArray(args) ||
          isJsonNumber(args)
        )
          fail(`${loc} function arguments must be an object`);
        parts.push({
          functionCall: {
            ...(!block.id.startsWith("gemini_call_") ? { id: block.id } : {}),
            name: block.name,
            args,
          },
          ...(signature === undefined ? {} : { thoughtSignature: signature }),
        });
        break;
      }
      case "tool_result": {
        const call = calls.get(block.tool_use_id);
        if (call === undefined) fail(`${loc} has no matching call`);
        const key = block.is_error ? "error" : "output";
        let response: JsonValue;
        let children: JsonObject[] | undefined;
        if (block.content.length === 1 && block.content[0]?.type === "text") {
          const text = block.content[0].text;
          losses.push(
            ...foreignNativeLosses(
              block.content[0].native,
              `${loc}.content[0]`,
            ),
          );
          losses.push(
            ...phaseOmissions(
              `${loc}.content[0].phase`,
              block.content[0].phase,
            ),
          );
          const ann = block.native?.find(
            (v) => v.source === "google" && v.kind === "function_response",
          );
          let restored: JsonValue | undefined;
          if (ann !== undefined) {
            const value = parseJson(ann.value);
            if (
              value !== null &&
              typeof value === "object" &&
              !isJsonArray(value) &&
              !isJsonNumber(value)
            ) {
              const projectedKey =
                "output" in value
                  ? "output"
                  : "error" in value
                    ? "error"
                    : undefined;
              const projected =
                projectedKey === undefined ? value : value[projectedKey]!;
              const matches =
                typeof projected === "string"
                  ? projected === text
                  : canonicalJson(projected) === text;
              if (matches && (projectedKey === "error") === !!block.is_error)
                restored = value;
            }
          }
          response = restored ?? { [key]: text };
        } else {
          response = { [key]: "" };
          children = encodeParts(
            block.content,
            `${loc}.content`,
            calls,
            losses,
            true,
          );
        }
        losses.push(...foreignNativeLosses(block.native, loc));
        parts.push({
          functionResponse: {
            ...(call.native ? { id: block.tool_use_id } : {}),
            name: call.name,
            response,
            ...(children === undefined ? {} : { parts: children }),
          },
        });
        break;
      }
      case "refusal":
        losses.push({
          path: loc,
          field: "type",
          reason: "degraded",
          detail: "refusal content is rendered as text",
        });
        losses.push(...phaseOmissions(`${loc}.phase`, block.phase));
        parts.push({ text: block.refusal });
        break;
      case "compaction":
        losses.push({
          path: loc,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            "Anthropic compaction block cannot be represented on the target face",
        });
        break;
      case "compaction_item":
        losses.push({
          path: loc,
          field: "type",
          reason: "unsupported-semantic",
          detail: COMPACTION_ITEM_LOSS_DETAIL,
        });
        break;
      default:
        losses.push({
          path: loc,
          field: "type",
          reason: "unsupported-semantic",
          detail: "Gemini has no equivalent for this block",
        });
    }
  }
  return parts;
}

export function encodeRequest(
  req: Request,
  options: GeminiEncodeOptions = {},
): ConversionResult<JsonObject> {
  return encodeRequestWithPlan(req, undefined, options);
}

/** encodeRequest with strict schema handling (spec/24 N-SC-2): every schema
 * is carried verbatim, rewritten by a documented equivalence, or the request
 * is refused. Each schema selects the host the plan chose for it (N-SC-9). A
 * refusal has no value and only its refusal losses. */
export function encodeRequestStrictSchema(
  req: Request,
  options: GeminiEncodeOptions = {},
): StrictConversionResult<JsonObject> {
  // N-SC-12: a structural error from the default encoder outranks a schema
  // refusal. Probe only when the plan refuses, so a successful encode runs once.
  // Each schema's source text is checked before the plan rewrites it: a stale
  // value cannot launder its old text through a rewritten schema (spec/01
  // §3.7.1).
  for (const site of requestSchemaSites(req)) assertSourceMatches(site.schema);
  const plan = planStrictRequest(req, SCHEMA_TARGET_GEMINI, {
    responseFormatNameRequired: false,
  });
  if (!plan.request) {
    encodeRequest(req, options);
    return { value: null, losses: plan.losses };
  }
  return encodeRequestWithPlan(plan.request, plan, options);
}

function encodeRequestWithPlan(
  req: Request,
  // plan, when set, is the strict-schema plan whose hosts select the schema
  // member of each site.
  plan: StrictRequestPlan | undefined,
  options: GeminiEncodeOptions,
): ConversionResult<JsonObject> {
  if (hasRunningToolResults(req))
    fail(
      'async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)',
    );
  validateRequest(req);
  const gate = requestSignatureGate(req, "generate_content", "gemini", options);
  const losses: Loss[] = [];
  for (const [i] of (req.compaction_items ?? []).entries())
    losses.push({
      path: `compaction_items[${i}]`,
      field: "type",
      reason: "unsupported-semantic",
      detail: COMPACTION_ITEM_LOSS_DETAIL,
    });
  (req.tool_change_groups ?? []).forEach((group, i) => {
    if (!group.parts.length)
      losses.push({
        path: `tool_change_groups[${i}]`,
        field: "tools",
        reason: "unsupported-semantic",
        detail:
          "empty positional tool group cannot be represented on the target face",
      });
    group.parts.forEach((part, j) => {
      const textPart = part.type === "text";
      losses.push({
        path: `tool_change_groups[${i}].parts[${j}]`,
        field: textPart ? "type" : "op",
        reason: "unsupported-semantic",
        detail: textPart
          ? "positional system text has no equivalent on the target face"
          : "positional tool availability change cannot be represented on the target face",
      });
    });
  });
  const calls = new Map<string, Call>();
  for (const message of req.messages)
    for (const block of message.content)
      if (block.type === "tool_use") {
        // A synthetic id is positional within one turn, so the same key can
        // never address calls from two different turns (spec/18 N-GM-8).
        if (calls.has(block.id))
          fail(`duplicate tool-use id ${JSON.stringify(block.id)}`);
        calls.set(block.id, {
          name: block.name,
          native: !block.id.startsWith("gemini_call_"),
        });
      }
  const contents: { role: string; parts: JsonObject[]; hasResults: boolean }[] =
    [];
  // Parts are encoded per message (so paths and gate refs stay original),
  // but messages merge afterwards. Mirror the merge groups here so the
  // N-GM-26 sole-block rule reads the size of the group a block lands in
  // (spec/18 N-GM-20/N-GM-26/27).
  const groups: { role: string; indexes: number[]; hasResults: boolean }[] = [];
  req.messages.forEach((message, i) => {
    const role = message.role === "assistant" ? "model" : "user";
    const hasResults = message.content.some((b) => b.type === "tool_result");
    const last = groups.at(-1);
    if (last !== undefined && last.role === role && !last.hasResults) {
      last.indexes.push(i);
      last.hasResults = hasResults;
    } else {
      groups.push({ role, indexes: [i], hasResults });
    }
  });
  const mergedTotalFor: number[] = [];
  for (const group of groups) {
    const total = group.indexes.reduce(
      (sum, index) => sum + req.messages[index]!.content.length,
      0,
    );
    for (const index of group.indexes) mergedTotalFor[index] = total;
  }
  req.messages.forEach((message, i) => {
    const role = message.role === "assistant" ? "model" : "user";
    const parts = encodeParts(
      message.content,
      `messages[${i}].content`,
      calls,
      losses,
      message.role !== "assistant",
      gate,
      i,
      mergedTotalFor[i],
    );
    const last = contents.at(-1);
    if (last !== undefined && last.role === role && !last.hasResults) {
      last.parts.push(...parts);
      last.hasResults = message.content.some((b) => b.type === "tool_result");
    } else
      contents.push({
        role,
        parts,
        hasResults: message.content.some((b) => b.type === "tool_result"),
      });
  });
  const system = req.system?.map((block, i) => {
    if (block.role === "developer")
      losses.push({
        path: `system[${i}]`,
        field: "role",
        reason: "degraded",
        detail: "Gemini has no developer system tier",
      });
    losses.push(...foreignNativeLosses(block.native, `system[${i}]`));
    return { text: block.text };
  });
  const p = req.params;
  if (p?.verbosity !== undefined)
    losses.push({
      path: "params.verbosity",
      field: "verbosity",
      reason: "unmapped-field",
      detail: "Gemini has no verbosity field",
    });
  if (req.metadata !== undefined && Object.keys(req.metadata).length > 0)
    losses.push({
      path: "metadata",
      field: "metadata",
      reason: "unmapped-field",
      detail: "Gemini has no metadata field",
    });
  if ((p?.stop_sequences?.length ?? 0) > 5)
    fail("at most five stop sequences are supported");
  let effort: string | undefined;
  // A reasoning effort a thinking budget projected is restored as that budget
  // below, not as a thinkingLevel (N-NAT-3 §3.1).
  const effortFromBudget = (req.native ?? []).some(
    (ann) =>
      ann.source === "google" &&
      ann.kind === "thinking_budget" &&
      ann.projection?.origin === "budget" &&
      ann.projection.effort === p?.reasoning_effort,
  );
  if (!effortFromBudget) {
    switch (p?.reasoning_effort) {
      case undefined:
        break;
      case "max":
        effort = "XHIGH";
        losses.push({
          path: "params.reasoning_effort",
          field: "reasoning_effort",
          reason: "degraded",
          detail: "IR max reasoning effort degrades to XHIGH",
        });
        break;
      default:
        effort = p!.reasoning_effort.toUpperCase();
    }
  }
  const tools: JsonObject[] = [];
  for (const [i, tool] of (req.tools ?? []).entries()) {
    if (tool.type === "native") {
      if (tool.source !== "google") {
        losses.push({
          path: `tools[${i}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: `native tool ${JSON.stringify(tool.name)} from ${JSON.stringify(tool.source)} cannot be represented by the target protocol`,
        });
        continue;
      }
      const value = parseJson(tool.definition);
      if (
        value === null ||
        typeof value !== "object" ||
        isJsonArray(value) ||
        isJsonNumber(value) ||
        Object.keys(value).length !== 1 ||
        !(tool.name in value)
      )
        fail(`tools[${i}] invalid native definition`);
      tools.push(value);
    } else if (tool.type === undefined || tool.type === "function") {
      const keyAnnotation = tool.native?.find(
        (ann) => ann.source === "google" && ann.kind === "function_parameters",
      );
      let schemaKey: JsonValue =
        keyAnnotation === undefined
          ? "parameters"
          : parseJson(keyAnnotation.value);
      if (schemaKey !== "parameters" && schemaKey !== "parametersJsonSchema")
        fail(`tools[${i}] invalid function parameters annotation`);
      // spec/24 N-SC-9: the planned host decides between the two members.
      if (plan !== undefined)
        schemaKey =
          toolHost(plan, i) === SCHEMA_DIALECT_GEMINI_SCHEMA
            ? "parameters"
            : "parametersJsonSchema";
      const responseSchema = tool.native?.find(
        (ann) => ann.source === "google" && ann.kind === "response_schema",
      );
      const responseJsonSchema = tool.native?.find(
        (ann) => ann.source === "google" && ann.kind === "response_json_schema",
      );
      if (responseSchema !== undefined && responseJsonSchema !== undefined)
        fail(
          `tools[${i}] has both response_schema and response_json_schema annotations`,
        );
      for (const ann of tool.native ?? [])
        if (ann.source !== "google")
          losses.push({
            path: `tools[${i}].native.${ann.kind}`,
            field: ann.kind,
            reason: "unmapped-field",
            detail: `Gemini ${ann.kind} has no IR equivalent`,
          });
      tools.push({
        functionDeclarations: [
          {
            name: tool.name,
            ...(tool.description === undefined
              ? {}
              : { description: tool.description }),
            [schemaKey]: tool.input_schema,
            ...(responseSchema !== undefined
              ? { response: parseJson(responseSchema.value) }
              : responseJsonSchema !== undefined
                ? { responseJsonSchema: parseJson(responseJsonSchema.value) }
                : {}),
          },
        ],
      });
    } else
      losses.push({
        path: `tools[${i}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: "Gemini has no custom tool representation",
      });
  }
  let toolConfig: JsonObject | undefined;
  if (req.tool_choice !== undefined) {
    const choice = req.tool_choice;
    if (choice.disable_parallel !== undefined)
      losses.push({
        path: "tool_choice.disable_parallel",
        field: "disable_parallel",
        reason: "unmapped-field",
        detail: "Gemini has no parallel tool switch",
      });
    if (choice.mode === "tool" && !choice.name)
      fail("tool choice requires a function name");
    if (
      choice.mode === "tool" &&
      toolChoiceDropped(req, choice.name, choice.tool_type)
    ) {
      // N-GM-24: a choice naming a dropped tool is omitted, not widened.
      losses.push({
        path: "tool_choice",
        field: "tool_choice",
        reason: "unsupported-semantic",
        detail: "Gemini tool choice names a dropped tool",
      });
    } else {
      const mode =
        choice.mode === "auto"
          ? "AUTO"
          : choice.mode === "none"
            ? "NONE"
            : "ANY";
      toolConfig = {
        functionCallingConfig: {
          mode,
          ...(choice.mode === "tool"
            ? { allowedFunctionNames: [choice.name!] }
            : {}),
        },
      };
    }
  }
  const nativeMap = new Map(
    (req.native ?? [])
      .filter((ann) => ann.source === "google")
      .map((ann) => [ann.kind, ann.value]),
  );
  const thinkingBase: JsonObject = {
    ...(effort === undefined ? {} : { thinkingLevel: effort }),
    ...(nativeMap.has("thinking_include_thoughts")
      ? {
          includeThoughts: parseJson(
            nativeMap.get("thinking_include_thoughts")!,
          ),
        }
      : {}),
  };
  const thinking: JsonObject =
    nativeMap.has("thinking_budget") && effort === undefined
      ? {
          ...thinkingBase,
          thinkingBudget: parseJson(nativeMap.get("thinking_budget")!),
        }
      : thinkingBase;
  if (nativeMap.has("thinking_budget") && effort !== undefined)
    losses.push({
      path: "params.reasoning_effort",
      field: "thinking_budget",
      reason: "unmapped-field",
      detail: "thinking budget has no field when a thinking level is set",
    });
  for (const [index, ann] of (req.native ?? []).entries()) {
    if (ann.source === "anthropic" && ann.kind === NATIVE_KIND_RESUMPTION) {
      losses.push({
        path: `native[${index}]`,
        field: ann.omission?.field || "resumption",
        reason: ann.omission?.reason || "unsupported-semantic",
        detail: ann.omission?.detail || RESUMPTION_LOSS_DETAIL,
      });
      continue;
    }
    if (ann.source !== "google") continue;
    if (
      [
        "top_k",
        "thinking_include_thoughts",
        "thinking_budget",
        "safety_settings",
        "thinking_level",
        "response_mime_type",
        "text_enum_mime",
        "response_schema",
        "response_json_schema",
      ].includes(ann.kind)
    )
      continue;
    losses.push({
      path: `native.${ann.kind}`,
      field: ann.kind,
      reason: "unmapped-field",
      detail: `Gemini ${ann.kind} has no IR equivalent`,
    });
  }
  // N-GM-29: at most one of response_schema/response_json_schema may name the
  // dialect; both together are a structural error regardless of order.
  const dialectKinds = (req.native ?? []).filter(
    (ann) =>
      ann.source === "google" &&
      (ann.kind === "response_schema" || ann.kind === "response_json_schema"),
  );
  if (dialectKinds.length > 1)
    fail("responseSchema and responseJsonSchema are mutually exclusive");
  const dialect = dialectKinds[0]?.kind;
  // spec/24 N-SC-9: a strict plan names the response schema host outright.
  const responseHost =
    plan === undefined ? undefined : responseFormatHost(plan);
  const format = p?.response_format;
  const openApiResponseSchema =
    responseHost !== undefined
      ? responseHost === SCHEMA_DIALECT_GEMINI_SCHEMA
      : dialect === "response_schema";
  if (format?.type === "json_schema") {
    // The schema value carries its own source text; a mutated value with a
    // stale source is a structural error (spec/01 §3.7.1). Native annotations
    // only name the source dialect and never override the value.
    assertSourceMatches(format.schema);
    if (format.name !== undefined)
      losses.push({
        path: "params.response_format.name",
        field: "name",
        reason: "unmapped-field",
        detail: "Gemini has no response format name field",
      });
    if (format.description !== undefined)
      losses.push({
        path: "params.response_format.description",
        field: "description",
        reason: "unmapped-field",
        detail: "Gemini has no response format description field",
      });
    if (format.strict !== undefined)
      losses.push({
        path: "params.response_format.strict",
        field: "strict",
        reason: "unmapped-field",
        detail: "Gemini has no strict field",
      });
  }
  const generationConfig: JsonObject = {
    ...(format === undefined
      ? {}
      : format.type === "text"
        ? { responseMimeType: "text/plain" }
        : format.type === "json_object"
          ? { responseMimeType: "application/json" }
          : {
              responseMimeType: "application/json",
              ...(openApiResponseSchema
                ? {}
                : { responseJsonSchema: format.schema }),
            }),
    ...(p?.temperature === undefined
      ? {}
      : { temperature: fromValue(p.temperature) }),
    ...(p?.top_p === undefined ? {} : { topP: fromValue(p.top_p) }),
    ...(p?.max_tokens === undefined
      ? {}
      : { maxOutputTokens: integer(p.max_tokens) }),
    ...(p?.stop_sequences === undefined
      ? {}
      : { stopSequences: [...p.stop_sequences] }),
    ...(p?.logprobs === undefined ? {} : { responseLogprobs: p.logprobs }),
    ...(p?.top_logprobs === undefined
      ? {}
      : { logprobs: integer(p.top_logprobs) }),
    ...(nativeMap.has("top_k")
      ? { topK: parseJson(nativeMap.get("top_k")!) }
      : {}),
    // Same-face fidelity: the native kinds name the source dialect and MIME of
    // the json_schema projection; the schema value itself always comes from the
    // IR. Without the projection the kinds are orphans and are ignored.
    ...(format?.type !== "json_schema"
      ? {}
      : responseHost !== undefined
        ? openApiResponseSchema
          ? { responseSchema: format.schema }
          : {}
        : dialect === "response_schema"
          ? { responseSchema: format.schema }
          : dialect === "response_json_schema"
            ? { responseJsonSchema: format.schema }
            : {}),
    ...(format?.type !== "json_schema"
      ? {}
      : nativeMap.has("text_enum_mime")
        ? { responseMimeType: parseJson(nativeMap.get("text_enum_mime")!) }
        : {}),
    ...(Object.keys(thinking).length ? { thinkingConfig: thinking } : {}),
  };

  return {
    value: {
      ...(system?.length ? { systemInstruction: { parts: system } } : {}),
      contents: contents.map(({ role, parts }) => ({ role, parts })),
      ...(tools.length ? { tools } : {}),
      ...(toolConfig === undefined ? {} : { toolConfig }),
      ...(nativeMap.has("safety_settings")
        ? { safetySettings: parseJson(nativeMap.get("safety_settings")!) }
        : {}),
      ...(Object.keys(generationConfig).length ? { generationConfig } : {}),
    },
    losses,
  };
}

export function encodeResponse(
  resp: Response,
  options: GeminiOptions = {},
): ConversionResult<JsonObject> {
  validateUsage(resp.usage);
  const losses: Loss[] = [];
  const parts = encodeParts(resp.content, "content", new Map(), losses);
  let finishReason: string;
  switch (resp.stop_reason) {
    case "end_turn":
    case "tool_use":
      finishReason = "STOP";
      break;
    case "max_tokens":
      finishReason = "MAX_TOKENS";
      break;
    case "refusal":
      finishReason = "SAFETY";
      break;
    case "stop_sequence":
      finishReason = "STOP";
      losses.push({
        path: "stop_reason",
        field: "stop_reason",
        reason: "unmapped-value",
        detail: "Gemini has no stop sequence name",
      });
      break;
    default:
      return fail("unsupported stop reason");
  }
  const usage = encodeUsage(resp.usage);
  losses.push(...usage.losses);
  if (resp.resumption !== undefined)
    losses.push({
      path: "stop_details.resumption",
      field: "resumption",
      reason: "unsupported-semantic",
      detail: RESUMPTION_LOSS_DETAIL,
    });
  return {
    value: {
      responseId: resp.id,
      modelVersion: mapModel(options.modelMapper, resp.model),
      candidates: [
        { index: integer(0n), content: { role: "model", parts }, finishReason },
      ],
      usageMetadata: usage.value,
    },
    losses,
  };
}

/** Explicit Gemini encode entry reading the non-document terminal companion.
 * Refusal returns no document and one response.status loss. */
export function encodeResponseWithTerminal(
  resp: Response,
  terminal: Terminal,
  options: GeminiOptions = {},
): ConversionResult<JsonObject | null> {
  validateTerminal(terminal, resp.stop_reason);
  validateUsage(resp.usage);
  switch (terminal.category) {
    case "completed":
    case "refusal":
      return encodeResponse(resp, options);
    case "requires_action": {
      const calls = classifyToolCalls(resp.content);
      if (!calls.any)
        throw new OxaError(
          "invalid-input",
          "gemini: requires_action terminal has no tool call block",
        );
      if (!calls.function)
        return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
      return encodeResponse(resp, options);
    }
    default:
      return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
  }
}

/** Reports foreign annotations on a retained block host; projected Google
 * annotations keep their own rules (N-GM-21, N-GM-26). */
function foreignNativeLosses(
  native: readonly NativeAnnotation[] | undefined,
  loc: string,
): Loss[] {
  const out: Loss[] = [];
  for (const ann of native ?? [])
    if (ann.source !== "google")
      out.push({
        path: `${loc}.native.${ann.kind}`,
        field: ann.kind,
        reason: "unmapped-field",
        detail: `Gemini ${ann.kind} has no IR equivalent`,
      });
  return out;
}
