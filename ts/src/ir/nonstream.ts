import {
  inspectWebSearchCall as validateWebSearchCall,
  validateWebSearchExtra,
} from "./web-search.js";

function encodeNativeAnnotation(ann: NativeAnnotation): JsonObject {
  return {
    source: ann.source,
    kind: ann.kind,
    value: ann.value,
    ...(ann.omission === undefined
      ? {}
      : {
          omission: {
            field: ann.omission.field,
            reason: ann.omission.reason,
            ...(ann.omission.detail === undefined
              ? {}
              : { detail: ann.omission.detail }),
          },
        }),
    ...(ann.projection === undefined
      ? {}
      : {
          projection: {
            origin: ann.projection.origin,
            effort: ann.projection.effort,
          },
        }),
  };
}

function decodeNativeAnnotation(value: JsonValue): NativeAnnotation {
  const obj = object(value, "nativeAnnotation");
  const source = nonEmptyString(obj.source, "nativeAnnotation.source");
  const kind = nonEmptyString(obj.kind, "nativeAnnotation.kind");
  const val = string(obj.value, "nativeAnnotation.value");
  let omission: NativeAnnotation["omission"];
  if (obj.omission !== undefined) {
    const om = object(obj.omission, "nativeAnnotation.omission");
    omission = {
      field: nonEmptyString(om.field, "nativeAnnotation.omission.field"),
      reason: string(om.reason, "nativeAnnotation.omission.reason") as any,
      ...(om.detail === undefined
        ? {}
        : { detail: string(om.detail, "nativeAnnotation.omission.detail") }),
    };
  }
  let projection: NativeAnnotation["projection"];
  if (obj.projection !== undefined) {
    const pr = object(obj.projection, "nativeAnnotation.projection");
    projection = {
      origin: string(pr.origin, "nativeAnnotation.projection.origin") as any,
      effort: string(pr.effort, "nativeAnnotation.projection.effort") as any,
    };
  }
  return {
    source,
    kind,
    value: val,
    ...(omission ? { omission } : {}),
    ...(projection ? { projection } : {}),
  };
}
import { OxaError } from "../error.js";
import {
  assertSourceMatches,
  fromValue,
  integer,
  isJsonArray,
  isJsonNumber,
  type JsonObject,
  type JsonText,
  type JsonValue,
} from "../json/index.js";
import {
  specVersion,
  type ApplyPatchOperation,
  type Block,
  type TextBlock,
  type TextCitation,
  type ImageBlock,
  type AudioSource,
  type Message,
  type Params,
  type Request,
  type Response,
  type Resumption,
  type ResponseFormat,
  type Tool,
  type ToolChangeGroup,
  type ToolChangePart,
  type ToolChange,
  type ToolChoice,
  type ToolResultBlock,
  type ToolResultStatus,
  type Usage,
  type NativeAnnotation,
  type CompactionItem,
  type CacheWriteTokensDetails,
} from "./types.js";
import { validateNativeRequest } from "./native.js";
import {
  decodeOptionalMessagePhase,
  decodeOptionalThinkingKind,
  encodeCacheWriteTokensDetails,
  presentMessagePhase,
  presentThinkingKind,
  validMessagePhase,
  validThinkingKind,
  validateInputTokensDetails,
  validateUsage,
} from "./standard-fields.js";

function isAudioMime(value: string | undefined): boolean {
  return (
    value !== undefined &&
    value.length > 6 &&
    value.slice(0, 6).toLowerCase() === "audio/"
  );
}

function rejectUnknownAudioSourceKeys(
  source: AudioSource,
  allowed: readonly string[],
): void {
  for (const key of Object.keys(source))
    if (!allowed.includes(key)) fail("ir: invalid audio source fields");
}

function validateAudioSource(source: AudioSource): void {
  if (source.type === "inline") {
    rejectUnknownAudioSourceKeys(source, ["type", "media_type", "data"]);
    if (
      typeof source.media_type !== "string" ||
      !isAudioMime(source.media_type) ||
      typeof source.data !== "string" ||
      source.data.length === 0
    )
      fail("ir: invalid inline audio source");
    return;
  }
  if (source.type !== "reference") fail("ir: invalid audio source type");
  rejectUnknownAudioSourceKeys(source, [
    "type",
    "provider",
    "reference_type",
    "value",
    "media_type",
  ]);
  if (typeof source.value !== "string" || source.value.length === 0)
    fail("ir: invalid audio reference");
  if (
    source.media_type !== undefined &&
    (typeof source.media_type !== "string" || !isAudioMime(source.media_type))
  )
    fail("ir: invalid audio reference MIME");
  if (source.provider === "openai") {
    if (source.reference_type !== "file_id")
      fail("ir: invalid openai audio reference");
    return;
  }
  if (source.provider === "google") {
    if (source.reference_type !== "file_uri" || source.media_type === undefined)
      fail("ir: invalid google audio reference");
    return;
  }
  fail("ir: invalid audio reference provider");
}

function validateRequestAudioSources(
  blocks: readonly Block[],
  path: string,
): void {
  for (let index = 0; index < blocks.length; index += 1) {
    const block = blocks[index]!;
    if (block.type === "audio") validateAudioSource(block.source);
    else if (block.type === "tool_result")
      validateRequestAudioSources(block.content, `${path}[${index}].content`);
    else if (block.type === "custom_tool_result" && Array.isArray(block.output))
      validateRequestAudioSources(block.output, `${path}[${index}].output`);
  }
}

export function encodeRequest(request: Request): JsonObject {
  validateRequest(request);
  const params = request.params;
  return {
    specVersion,
    model: request.model,
    ...(request.system === undefined || request.system.length === 0
      ? {}
      : {
          system: request.system.map((sb) => ({
            type: "text",
            text: sb.text,
            ...(sb.role === "developer" ? { role: "developer" as const } : {}),
            ...(sb.native && sb.native.length > 0
              ? { native: sb.native.map(encodeNativeAnnotation) }
              : {}),
          })),
        }),
    messages: request.messages.map((message) => ({
      role: message.role,
      content: message.content.map(encodeRequestBlock),
    })),
    ...(request.tool_change_groups === undefined
      ? {}
      : {
          tool_change_groups: request.tool_change_groups.map(
            encodeToolChangeGroup,
          ),
        }),
    ...(request.compaction_items === undefined ||
    request.compaction_items.length === 0
      ? {}
      : {
          compaction_items: request.compaction_items.map((item) => ({
            encrypted_content: item.encrypted_content,
            ...(item.id === undefined || item.id === "" ? {} : { id: item.id }),
            ...(item.created_by === undefined || item.created_by === ""
              ? {}
              : { created_by: item.created_by }),
            after_message: integer(BigInt(item.after_message)),
          })),
        }),
    ...(request.tools === undefined || request.tools.length === 0
      ? {}
      : {
          tools: request.tools.map((tool) =>
            tool.type === "apply_patch"
              ? {
                  type: "apply_patch",
                  ...(tool.native && tool.native.length > 0
                    ? { native: tool.native.map(encodeNativeAnnotation) }
                    : {}),
                }
              : tool.type === "native"
                ? {
                    type: "native",
                    name: tool.name,
                    source: tool.source,
                    definition: tool.definition,
                  }
                : tool.type === "custom"
                  ? {
                      type: "custom",
                      name: tool.name,
                      ...(tool.description === undefined
                        ? {}
                        : { description: tool.description }),
                      ...(tool.format === undefined
                        ? {}
                        : { format: encodeCustomToolFormat(tool.format) }),
                      ...(tool.native && tool.native.length > 0
                        ? { native: tool.native.map(encodeNativeAnnotation) }
                        : {}),
                    }
                  : {
                      ...(tool.type === undefined ? {} : { type: "function" }),
                      name: tool.name,
                      ...(tool.description === undefined
                        ? {}
                        : { description: tool.description }),
                      input_schema: tool.input_schema,
                      ...(tool.strict === undefined
                        ? {}
                        : { strict: tool.strict }),
                      ...(tool.native && tool.native.length > 0
                        ? { native: tool.native.map(encodeNativeAnnotation) }
                        : {}),
                    },
          ),
        }),
    ...(request.tool_choice === undefined
      ? {}
      : { tool_choice: { ...request.tool_choice } }),
    ...(params === undefined || !paramsSet(params)
      ? {}
      : { params: encodeParams(params) }),
    ...(request.metadata === undefined ||
    Object.keys(request.metadata).length === 0
      ? {}
      : { metadata: { ...request.metadata } }),
    ...(request.native === undefined || request.native.length === 0
      ? {}
      : { native: request.native.map(encodeNativeAnnotation) }),
  };
}

function encodeToolChangeGroup(group: ToolChangeGroup): JsonObject {
  return {
    message_index: integer(BigInt(group.message_index)),
    content_index: integer(BigInt(group.content_index)),
    ...(group.id === undefined ? {} : { id: group.id }),
    parts: group.parts.map((part): JsonObject => {
      if (part.type === "text")
        return {
          type: "text",
          text: part.text,
          ...(part.native === undefined
            ? {}
            : { native: part.native.map(encodeNativeAnnotation) }),
        };
      const c = part.change;
      const tool =
        c.tool === undefined
          ? undefined
          : array(
              encodeRequest({
                model: "m",
                messages: [
                  { role: "user", content: [{ type: "text", text: "" }] },
                ],
                tools: [c.tool],
              }).tools,
              "tool",
            )[0];
      return {
        type: "tool_change",
        change: {
          op: c.op,
          ...(tool === undefined ? {} : { tool }),
          ...(c.ref === undefined ? {} : { ref: { ...c.ref } }),
          ...(c.native === undefined
            ? {}
            : { native: c.native.map(encodeNativeAnnotation) }),
          ...(c.extra === undefined ? {} : { extra: c.extra }),
          ...(c.tool_extra === undefined ? {} : { tool_extra: c.tool_extra }),
          ...(c.definition_extra === undefined
            ? {}
            : { definition_extra: c.definition_extra }),
        },
      };
    }),
    ...(group.extra === undefined ? {} : { extra: group.extra }),
  };
}

function decodeToolChangeGroup(value: JsonValue): ToolChangeGroup {
  const group = object(value, "tool_change_group");
  const index = (v: JsonValue | undefined, name: string): number => {
    if (!isJsonNumber(v) || !v.isInteger) fail(`${name} must be an integer`);
    const result = Number(v.token);
    if (!Number.isSafeInteger(result)) fail(`${name} out of range`);
    return result;
  };
  const parts: ToolChangePart[] = array(
    group.parts,
    "tool_change_group.parts",
  ).map((value) => {
    const part = object(value, "tool_change_group.part");
    if (part.type === "text")
      return {
        type: "text",
        text: string(part.text, "part.text"),
        ...(part.native === undefined
          ? {}
          : {
              native: array(part.native, "part.native").map(
                decodeNativeAnnotation,
              ),
            }),
      };
    if (part.type !== "tool_change") fail("invalid tool change part type");
    const c = object(part.change, "part.change");
    if (c.op !== "add" && c.op !== "remove")
      fail("invalid tool change operation");
    const tool =
      c.tool === undefined
        ? undefined
        : decodeRequest({
            specVersion,
            model: "m",
            messages: [{ role: "user", content: [{ type: "text", text: "" }] }],
            tools: [c.tool],
          }).tools?.[0];
    const ref =
      c.ref === undefined
        ? undefined
        : (object(c.ref, "change.ref") as unknown as ToolChange["ref"]);
    if (
      (tool === undefined) === (ref === undefined) ||
      (c.op === "remove" && tool !== undefined)
    )
      fail("invalid tool change target");
    return {
      type: "tool_change",
      change: {
        op: c.op,
        ...(tool === undefined ? {} : { tool }),
        ...(ref === undefined ? {} : { ref }),
        ...(c.native === undefined
          ? {}
          : {
              native: array(c.native, "change.native").map(
                decodeNativeAnnotation,
              ),
            }),
        ...(c.extra === undefined
          ? {}
          : { extra: object(c.extra, "change.extra") }),
        ...(c.tool_extra === undefined
          ? {}
          : { tool_extra: object(c.tool_extra, "change.tool_extra") }),
        ...(c.definition_extra === undefined
          ? {}
          : {
              definition_extra: object(
                c.definition_extra,
                "change.definition_extra",
              ),
            }),
      },
    };
  });
  return {
    message_index: index(group.message_index, "message_index"),
    content_index: index(group.content_index, "content_index"),
    parts,
    ...(group.id === undefined ? {} : { id: string(group.id, "group.id") }),
    ...(group.extra === undefined
      ? {}
      : { extra: object(group.extra, "group.extra") }),
  };
}

export function decodeRequest(document: JsonValue): Request {
  const root = documentRoot(document);
  const params =
    root.params === undefined ? undefined : decodeParams(root.params);
  const request: Request = {
    model: nonEmptyString(root.model, "request.model"),
    ...(root.system === undefined
      ? {}
      : {
          system: array(root.system, "request.system").map((entry) => {
            const obj = object(entry, "request.system[i]");
            const type = string(obj.type, "system_block.type");
            if (type !== "text") fail("system blocks must be text blocks");
            const native =
              obj.native === undefined
                ? undefined
                : array(obj.native, "system_block.native").map(
                    decodeNativeAnnotation,
                  );
            const role =
              obj.role === undefined
                ? undefined
                : string(obj.role, "system_block.role");
            if (role !== undefined && role !== "developer")
              fail(`ir: system role ${role} is not supported`);
            return {
              type: "text" as const,
              text: string(obj.text, "system_block.text"),
              ...(role === "developer" ? { role: "developer" as const } : {}),
              ...(native ? { native } : {}),
            };
          }),
        }),
    messages: array(root.messages, "request.messages").map((value, index) => {
      const message = object(value, "request.message");
      const role = string(message.role, "request.message.role");
      if (role !== "user" && role !== "assistant")
        fail("message.role must be user or assistant");
      const content = array(message.content, "request.message.content").map(
        decodeRequestBlock,
      );
      if (role !== "user")
        rejectRequestAudio(content, `messages[${index}].content`);
      return {
        role,
        content,
      };
    }),
    ...(root.tool_change_groups === undefined
      ? {}
      : {
          tool_change_groups: array(
            root.tool_change_groups,
            "request.tool_change_groups",
          ).map(decodeToolChangeGroup),
        }),
    ...(root.tools === undefined
      ? {}
      : {
          tools: array(root.tools, "request.tools").map((value) => {
            const tool = object(value, "request.tool");
            const type =
              tool.type === undefined
                ? "function"
                : string(tool.type, "request.tool.type");
            const native =
              tool.native === undefined
                ? undefined
                : array(tool.native, "tool.native").map(decodeNativeAnnotation);
            if (type !== "function" && tool.strict !== undefined) {
              fail("strict is only allowed on function tools");
            }
            if (type === "apply_patch") {
              if (
                tool.name !== undefined ||
                tool.description !== undefined ||
                tool.input_schema !== undefined ||
                tool.format !== undefined
              ) {
                fail("apply_patch declaration must only contain type");
              }
              return {
                type: "apply_patch" as const,
                ...(native ? { native } : {}),
              };
            }
            const name = nonEmptyString(tool.name, "request.tool.name");
            const description =
              tool.description === undefined
                ? undefined
                : string(tool.description, "request.tool.description");
            if (type === "custom") {
              if (tool.input_schema !== undefined)
                fail("custom tool must not contain input_schema");
              return {
                type,
                name,
                ...(description === undefined ? {} : { description }),
                ...(tool.format === undefined
                  ? {}
                  : { format: decodeCustomToolFormat(tool.format) }),
                ...(native ? { native } : {}),
              };
            }
            if (type === "native") {
              const source = nonEmptyString(tool.source, "request.tool.source");
              const definition = nonEmptyString(
                tool.definition,
                "request.tool.definition",
              );
              if (
                tool.description !== undefined ||
                tool.input_schema !== undefined ||
                tool.format !== undefined ||
                tool.native !== undefined
              ) {
                fail(
                  "native tool must only contain type, name, source, definition",
                );
              }
              let defParsed: any;
              try {
                defParsed = JSON.parse(definition);
              } catch {
                fail("native tool definition must be a valid JSON object");
              }
              if (
                typeof defParsed !== "object" ||
                defParsed === null ||
                Array.isArray(defParsed)
              ) {
                fail("native tool definition must be a valid JSON object");
              }
              if (source === "google") {
                // A google native tool has no `type` discriminator: its single
                // member key identifies the tool (spec/16 N-NT-1, since 3.4.0).
                const keys = Object.keys(defParsed);
                if (keys.length !== 1)
                  fail(
                    "google native tool definition requires exactly one member key",
                  );
                const key = keys[0]!;
                if (
                  key === "" ||
                  key === "function" ||
                  key === "custom" ||
                  key === "namespace" ||
                  key === "toolbox" ||
                  key === "type"
                )
                  fail(
                    "google native tool definition requires exactly one member key",
                  );
                if (key !== name)
                  fail(
                    "google native tool definition key must match the tool name",
                  );
                return {
                  type: "native" as const,
                  name,
                  source,
                  definition,
                };
              }
              if (
                typeof defParsed.type !== "string" ||
                !defParsed.type ||
                defParsed.type === "function" ||
                defParsed.type === "custom"
              ) {
                fail("native tool definition requires a native type");
              }
              const expectedName =
                typeof defParsed.name === "string" && defParsed.name
                  ? defParsed.name
                  : typeof defParsed.server_label === "string" &&
                      defParsed.server_label
                    ? defParsed.server_label
                    : defParsed.type;
              if (expectedName !== name) {
                fail("native tool definition name must match tool name");
              }
              return {
                type: "native" as const,
                name,
                source,
                definition,
              };
            }
            if (type !== "function" || tool.format !== undefined)
              fail("invalid function tool shape");
            return {
              ...(tool.type === undefined ? {} : { type: "function" as const }),
              name,
              ...(description === undefined ? {} : { description }),
              input_schema: object(
                tool.input_schema,
                "request.tool.input_schema",
              ),
              ...(tool.strict === undefined
                ? {}
                : { strict: boolean(tool.strict, "request.tool.strict") }),
              ...(native ? { native } : {}),
            };
          }),
        }),
    ...(root.tool_choice === undefined
      ? {}
      : { tool_choice: decodeToolChoice(root.tool_choice) }),
    ...(params === undefined ? {} : { params }),
    ...(root.metadata === undefined
      ? {}
      : {
          metadata: Object.fromEntries(
            Object.entries(object(root.metadata, "request.metadata")).map(
              ([key, value]) => {
                if (key.length === 0)
                  fail("request.metadata key cannot be empty");
                return [key, string(value, `request.metadata.${key}`)];
              },
            ),
          ),
        }),
    ...(root.native === undefined
      ? {}
      : {
          native: array(root.native, "request.native").map(
            decodeNativeAnnotation,
          ),
        }),
    ...(root.compaction_items === undefined
      ? {}
      : {
          compaction_items: array(
            root.compaction_items,
            "request.compaction_items",
          ).map(decodeCompactionItem),
        }),
  };
  validateRequest(request);
  return request;
}

/** Validates compaction item fields and placement, positional tool-change boundaries, and change targets. */
export function validateToolChangeAvailability(request: Request): void {
  request.messages.forEach((message, i) =>
    message.content.forEach((block, j) => {
      if (block.type === "compaction" && (i !== 0 || j !== 0))
        invalid("ir: compaction block must be the first block of messages[0]");
    }),
  );
  (request.compaction_items ?? []).forEach((item, i) => {
    if (
      typeof item.encrypted_content !== "string" ||
      item.encrypted_content === ""
    )
      invalid(`ir: compaction_items[${i}].encrypted_content is required`);
    if (item.id !== undefined && typeof item.id !== "string")
      invalid(`ir: compaction_items[${i}].id must be a string`);
    if (item.created_by !== undefined && typeof item.created_by !== "string")
      invalid(`ir: compaction_items[${i}].created_by must be a string`);
    if (
      !Number.isSafeInteger(item.after_message) ||
      item.after_message < -1 ||
      item.after_message >= request.messages.length
    )
      invalid(`ir: compaction_items[${i}].after_message is out of range`);
  });
  (request.tool_change_groups ?? []).forEach((group, i) => {
    const message = group.message_index;
    const content = group.content_index;
    if (
      !Number.isSafeInteger(message) ||
      message < 0 ||
      message > request.messages.length
    )
      invalid(`ir: tool_change_groups[${i}].message_index out of range`);
    if (
      !Number.isSafeInteger(content) ||
      content < -1 ||
      (content >= 0 &&
        (message >= request.messages.length ||
          content > request.messages[message]!.content.length))
    )
      invalid(`ir: tool_change_groups[${i}].content_index out of range`);
    for (const [j, part] of group.parts.entries()) {
      const path = `tool_change_groups[${i}].parts[${j}]`;
      if (part.type === "text") continue;
      if (part.type !== "tool_change" || part.change === undefined)
        invalid(`ir: ${path} has an invalid part`);
      const change = part.change;
      if (
        (change.op !== "add" && change.op !== "remove") ||
        (change.tool === undefined) === (change.ref === undefined) ||
        (change.op === "remove" && change.tool !== undefined)
      )
        invalid(`ir: ${path} has an invalid change target`);
      if (change.ref !== undefined) {
        const ref = change.ref;
        const valid =
          ref.type === "tool_reference"
            ? Boolean(ref.name) && !ref.server_name
            : ref.type === "mcp_tool_reference"
              ? Boolean(ref.name && ref.server_name)
              : ref.type === "mcp_toolset_reference"
                ? !ref.name && Boolean(ref.server_name)
                : false;
        if (!valid) invalid(`ir: ${path} has an invalid tool reference`);
      }
    }
  });
}

/** Enforces request conversation invariants INV-2 through INV-4. */
export function validateRequest(request: Request): void {
  validateToolChangeAvailability(request);
  validateNativeRequest(request);
  if (request.metadata !== undefined) {
    for (const key of Object.keys(request.metadata)) {
      if (key.length === 0) invalid("metadata key cannot be empty");
    }
  }
  for (const tool of request.tools ?? []) {
    if (
      tool.strict !== undefined &&
      ((tool.type !== undefined && tool.type !== "function") ||
        typeof tool.strict !== "boolean")
    ) {
      invalid("strict is only allowed as a boolean on function tools");
    }
  }
  if (request.messages.length === 0)
    invalid("request.messages must not be empty");
  if (
    request.messages[0]!.role !== "user" &&
    !(
      request.messages[0]!.role === "assistant" &&
      request.messages[0]!.content.some(
        (block) => block.type === "web_search_call",
      )
    )
  )
    invalid(
      "INV-2: first message must be user or an assistant web search history",
    );
  const hasStatus = hasToolResultStatus(request);
  for (let index = 0; index < request.messages.length; index += 1) {
    const message = request.messages[index]!;
    if (message.content.length === 0)
      invalid("messages[" + index + "].content must not be empty");
    if (message.role !== "user")
      rejectRequestAudio(message.content, `messages[${index}].content`);
    validateRequestAudioSources(message.content, `messages[${index}].content`);
    for (const block of message.content) {
      if (
        (block.type === "tool_use" ||
          block.type === "custom_tool_use" ||
          block.type === "apply_patch_tool_use") &&
        block.id === ""
      )
        invalid("tool call id and name must not be empty");
      if (
        (block.type === "tool_use" || block.type === "custom_tool_use") &&
        block.name === ""
      )
        invalid("tool call id and name must not be empty");
      if (
        (block.type === "tool_result" ||
          block.type === "custom_tool_result" ||
          block.type === "apply_patch_tool_result") &&
        block.tool_use_id === ""
      )
        invalid("tool result tool_use_id must not be empty");
    }
    if (!hasStatus) validateToolTurn(request.messages, index);
  }
  if (hasStatus) validateToolResultPairs(request.messages);
}

export function hasToolResultStatus(request: Request): boolean {
  for (const message of request.messages)
    for (const block of message.content)
      if (
        (block.type === "tool_result" || block.type === "custom_tool_result") &&
        block.status !== undefined
      )
        return true;
  return false;
}

export function hasRunningToolResults(request: Request): boolean {
  for (const message of request.messages)
    for (const block of message.content)
      if (
        (block.type === "tool_result" || block.type === "custom_tool_result") &&
        block.status === "running"
      )
        return true;
  return false;
}

function validateToolResultStatus(
  status: ToolResultStatus | undefined,
  isError: boolean | undefined,
): void {
  switch (status) {
    case undefined:
      return;
    case "failed":
      if (isError !== true)
        fail('ir: tool_result status "failed" implies is_error');
      return;
    case "running":
    case "completed":
      if (isError === true)
        fail(`ir: tool_result status "${status}" conflicts with is_error`);
      return;
    default:
      fail(`ir: invalid tool_result status "${status as string}"`);
  }
}

function validateCustomToolResultStatus(
  status: ToolResultStatus | undefined,
): void {
  switch (status) {
    case undefined:
    case "running":
    case "completed":
    case "failed":
      return;
    default:
      fail(`ir: invalid custom_tool_result status "${status as string}"`);
  }
}

function decodeToolResultStatus(
  value: JsonValue | undefined,
  isError: boolean | undefined,
): ToolResultStatus | undefined {
  if (value === undefined) return undefined;
  const status = string(value, "block.status") as ToolResultStatus;
  validateToolResultStatus(status, isError);
  return status;
}

function decodeCustomToolResultStatus(
  value: JsonValue | undefined,
): ToolResultStatus | undefined {
  if (value === undefined) return undefined;
  const status = string(value, "block.status") as ToolResultStatus;
  validateCustomToolResultStatus(status);
  return status;
}

function validateToolResultPairs(messages: Request["messages"]): void {
  type Call = { id: string; kind: string };
  type Result = { id: string; kind: string; running: boolean };
  const rejectNestedResults = (blocks: readonly Block[]): void => {
    for (const b of blocks) {
      if (b.type === "tool_result") {
        for (const nested of b.content)
          if (
            nested.type === "tool_result" ||
            nested.type === "custom_tool_result" ||
            nested.type === "apply_patch_tool_result"
          )
            invalid("INV-3: nested tool results cannot answer a tool use");
        rejectNestedResults(b.content);
      } else if (
        b.type === "custom_tool_result" &&
        b.output !== undefined &&
        typeof b.output !== "string"
      ) {
        rejectNestedResults(b.output);
      }
    }
  };
  let pending: Call[] = [];
  const open = new Map<string, string>();
  for (let i = 0; i < messages.length; i += 1) {
    const m = messages[i]!;
    const calls: Call[] = [];
    const results: Result[] = [];
    rejectNestedResults(m.content);
    for (const b of m.content) {
      switch (b.type) {
        case "tool_use":
          calls.push({ id: b.id, kind: "function" });
          break;
        case "custom_tool_use":
          calls.push({ id: b.id, kind: "custom" });
          break;
        case "apply_patch_tool_use":
          calls.push({ id: b.id, kind: "apply_patch" });
          break;
        case "tool_result":
          results.push({
            id: b.tool_use_id,
            kind: "function",
            running: b.status === "running",
          });
          break;
        case "custom_tool_result":
          results.push({
            id: b.tool_use_id,
            kind: "custom",
            running: b.status === "running",
          });
          break;
        case "apply_patch_tool_result":
          results.push({
            id: b.tool_use_id,
            kind: "apply_patch",
            running: false,
          });
          break;
      }
    }
    if (calls.length > 0 && m.role !== "assistant")
      invalid("ir: tool calls require assistant role (INV-3)");
    const seen = new Set<string>();
    for (const c of calls) {
      if (c.id === "" || seen.has(c.id))
        invalid("ir: duplicate or empty call id (INV-3)");
      seen.add(c.id);
    }
    if (results.length > 0 || pending.length > 0) {
      if (m.role !== "user")
        invalid(
          `ir: messages[${i}] tool results do not match preceding calls (INV-3)`,
        );
      const answered = pending.map(() => false);
      let answerOrder = 0;
      const seenLate = new Set<string>();
      for (const r of results) {
        const match = pending.findIndex((p) => p.id === r.id);
        if (match >= 0) {
          if (answered[match])
            invalid(
              `ir: messages[${i}] duplicate tool result for call "${r.id}" (INV-3)`,
            );
          if (pending[match]!.kind !== r.kind || match < answerOrder)
            invalid(
              `ir: messages[${i}] tool result identity/type/order mismatch (INV-3)`,
            );
          answered[match] = true;
          answerOrder = match + 1;
          if (r.running) open.set(r.id, r.kind);
          continue;
        }
        const kind = open.get(r.id);
        if (kind === undefined || seenLate.has(r.id))
          invalid(
            `ir: messages[${i}] orphan tool result for call "${r.id}" (INV-3)`,
          );
        if (kind !== r.kind)
          invalid(
            `ir: messages[${i}] tool result identity/type/order mismatch (INV-3)`,
          );
        seenLate.add(r.id);
        if (!r.running) open.delete(r.id);
      }
      if (answered.some((a) => !a))
        invalid(
          `ir: messages[${i}] tool results do not match preceding calls (INV-3)`,
        );
    }
    pending = calls;
  }
  if (pending.length > 0)
    invalid("ir: tool calls require following results (INV-3)");
}

function rejectRequestAudio(blocks: readonly Block[], path: string): void {
  for (let index = 0; index < blocks.length; index += 1) {
    const block = blocks[index]!;
    if (block.type === "audio")
      invalid(
        `ir: ${path}[${index}]: audio is permitted only in user request content`,
      );
    else if (block.type === "tool_result")
      rejectRequestAudio(block.content, `${path}[${index}].content`);
    else if (
      block.type === "custom_tool_result" &&
      typeof block.output !== "string"
    )
      rejectRequestAudio(block.output, `${path}[${index}].output`);
  }
}

/**
 * Enforces the INV-3/INV-4 call identity rules checked replay needs:
 * one-to-one call ids and calls only in assistant messages. Default
 * conversion keeps the looser pairing rules of validateRequest, which do not
 * reject those two shapes.
 */
export function validateToolPairs(request: Request): void {
  if (hasToolResultStatus(request)) {
    validateToolResultPairs(request.messages);
    return;
  }
  for (let index = 0; index < request.messages.length; index += 1)
    validateToolTurn(request.messages, index, true);
}

function validateToolTurn(
  messages: Request["messages"],
  index: number,
  strict = false,
): void {
  const message = messages[index]!;
  const isToolCall = (block: Block) =>
    block.type === "tool_use" ||
    block.type === "custom_tool_use" ||
    block.type === "apply_patch_tool_use";
  const toolUses =
    strict || message.role === "assistant"
      ? message.content.filter(isToolCall)
      : [];
  const toolResults = topLevelToolResults(message.content);

  if (message.role !== "user" && toolResults.length > 0)
    invalid("INV-3: tool results must appear in a user message");

  if (strict) {
    if (message.role !== "assistant" && toolUses.length > 0)
      invalid("INV-3: tool calls require assistant role");
    const seenCallIds = new Set<string>();
    for (const toolUse of toolUses) {
      if (toolUse.id === "" || seenCallIds.has(toolUse.id))
        invalid("INV-3: duplicate or empty call id");
      seenCallIds.add(toolUse.id);
    }
  }

  if (toolUses.length > 0) {
    const following = messages[index + 1];
    if (following === undefined || following.role !== "user")
      invalid("INV-3: tool uses require one following user message");
    const followingResults = topLevelToolResults(following.content);
    if (
      followingResults.length !== toolUses.length ||
      toolUses.some((toolUse, toolIndex) => {
        const res = followingResults[toolIndex];
        if (res === undefined || res.tool_use_id !== toolUse.id) return true;
        if (toolUse.type === "tool_use") return res.type !== "tool_result";
        if (toolUse.type === "custom_tool_use")
          return res.type !== "custom_tool_result";
        if (toolUse.type === "apply_patch_tool_use")
          return res.type !== "apply_patch_tool_result";
        return true;
      })
    )
      invalid(
        "INV-3/INV-4: tool results must match preceding tool uses in order",
      );
  }

  if (toolResults.length > 0) {
    const preceding = messages[index - 1];
    if (
      preceding === undefined ||
      preceding.role !== "assistant" ||
      !preceding.content.some(
        (block) =>
          block.type === "tool_use" ||
          block.type === "custom_tool_use" ||
          block.type === "apply_patch_tool_use",
      )
    )
      invalid("INV-3: orphan or split tool results");
  }
}

function topLevelToolResults(
  content: readonly Block[],
): readonly (
  | Extract<Block, { readonly type: "tool_result" }>
  | Extract<Block, { readonly type: "custom_tool_result" }>
  | Extract<Block, { readonly type: "apply_patch_tool_result" }>
)[] {
  const results: (
    | Extract<Block, { readonly type: "tool_result" }>
    | Extract<Block, { readonly type: "custom_tool_result" }>
    | Extract<Block, { readonly type: "apply_patch_tool_result" }>
  )[] = [];
  collectToolResults(content, 0, results);
  return results;
}

function collectToolResults(
  content: readonly Block[],
  depth: number,
  results: (
    | Extract<Block, { readonly type: "tool_result" }>
    | Extract<Block, { readonly type: "custom_tool_result" }>
    | Extract<Block, { readonly type: "apply_patch_tool_result" }>
  )[],
): void {
  for (const block of content) {
    if (
      block.type !== "tool_result" &&
      block.type !== "custom_tool_result" &&
      block.type !== "apply_patch_tool_result"
    )
      continue;
    if (depth > 0)
      invalid("INV-3: nested tool results cannot answer a tool use");
    results.push(block);
    if (block.type === "tool_result")
      collectToolResults(block.content, depth + 1, results);
  }
}

export function encodeResumption(resumption: Resumption): JsonObject {
  if (!resumption.type) fail("ir: resumption type cannot be empty");
  return {
    type: resumption.type,
    ...(resumption.token === undefined ? {} : { token: resumption.token }),
  };
}

export function decodeResumption(value: JsonValue | undefined): Resumption {
  const obj = object(value, "resumption");
  const type = nonEmptyString(obj.type, "resumption.type");
  if (obj.token !== undefined && typeof obj.token !== "string") {
    fail("resumption.token must be a string");
  }
  return {
    type,
    ...(obj.token === undefined ? {} : { token: obj.token as string }),
  };
}

export function encodeResponse(response: Response): JsonObject {
  return {
    specVersion,
    id: response.id,
    model: response.model,
    content: response.content.map(encodeBlock),
    stop_reason: response.stop_reason,
    ...(response.stop_sequence === undefined
      ? {}
      : { stop_sequence: response.stop_sequence }),
    usage: encodeUsage(response.usage),
    ...(response.resumption === undefined
      ? {}
      : { resumption: encodeResumption(response.resumption) }),
  };
}

export function decodeResponse(document: JsonValue): Response {
  const root = documentRoot(document);
  return {
    id: nonEmptyString(root.id, "response.id"),
    model: nonEmptyString(root.model, "response.model"),
    content: array(root.content, "response.content").map(decodeBlock),
    stop_reason: string(
      root.stop_reason,
      "response.stop_reason",
    ) as Response["stop_reason"],
    ...(root.stop_sequence === undefined
      ? {}
      : {
          stop_sequence: string(root.stop_sequence, "response.stop_sequence"),
        }),
    usage: decodeUsage(root.usage),
    ...(root.resumption === undefined
      ? {}
      : { resumption: decodeResumption(root.resumption) }),
  };
}

function encodeBlock(block: Block): JsonObject {
  if (
    "native" in block &&
    block.native !== undefined &&
    block.native.length > 0
  ) {
    fail(
      "ir: native annotations are forbidden in response and event content blocks (spec/15)",
    );
  }
  if (block.type === "document") {
    fail('ir: unknown block type "document"');
  }
  if (block.type === "audio") {
    fail('ir: unknown block type "audio"');
  }
  return encodeBlockBase(block, encodeBlock);
}

function encodeRequestBlock(block: Block): JsonObject {
  if (block.type === "compaction") {
    const changeParts = block.tool_changes?.map(
      (change): ToolChangePart => ({ type: "tool_change", change }),
    );
    const group =
      changeParts === undefined
        ? undefined
        : encodeToolChangeGroup({
            message_index: 0,
            content_index: -1,
            parts: changeParts,
          });
    const changes =
      group === undefined
        ? undefined
        : array(group.parts, "parts").map((p) => object(p, "part").change!);
    return {
      type: "compaction",
      ...(block.content === undefined ? {} : { content: block.content }),
      ...(block.encrypted_content === undefined
        ? {}
        : { encrypted_content: block.encrypted_content }),
      ...(block.signature === undefined ? {} : { signature: block.signature }),
      ...(changes === undefined ? {} : { tool_changes: changes }),
      ...(block.native === undefined
        ? {}
        : { native: block.native.map(encodeNativeAnnotation) }),
      ...(block.extra === undefined ? {} : { extra: block.extra }),
    };
  }
  const enc = encodeBlockBase(block, encodeRequestBlock);
  return {
    ...enc,
    ...("native" in block && block.native && block.native.length > 0
      ? { native: block.native.map(encodeNativeAnnotation) }
      : {}),
  };
}

function encodeBlockBase(
  block: Block,
  childEncoder: (b: Block) => JsonObject = encodeBlock,
): JsonObject {
  switch (block.type) {
    case "compaction":
      fail("compaction is only permitted in requests");
    case "server_tool_use":
      return {
        type: "server_tool_use",
        id: block.id,
        name: "web_search",
        input: block.input,
        ...(block.caller === undefined ? {} : { caller: block.caller }),
      };
    case "web_search_tool_result":
      return {
        type: "web_search_tool_result",
        tool_use_id: block.tool_use_id,
        content: block.content,
        ...(block.caller === undefined ? {} : { caller: block.caller }),
      };
    case "compaction_item":
      if (block.encrypted_content === "")
        fail("ir: compaction_item encrypted_content is required");
      return {
        type: "compaction_item",
        encrypted_content: block.encrypted_content,
        ...(block.id === undefined || block.id === "" ? {} : { id: block.id }),
        ...(block.created_by === undefined || block.created_by === ""
          ? {}
          : { created_by: block.created_by }),
      };
    case "text":
      if (!validMessagePhase(block.phase))
        fail(`block.phase "${block.phase}" is not supported`);
      {
        const phase = presentMessagePhase(block.phase);
        return {
          type: "text",
          text: block.text,
          ...(block.signature === undefined
            ? {}
            : { signature: block.signature }),
          ...(phase === undefined ? {} : { phase }),
          ...(block.logprobs === undefined ? {} : { logprobs: block.logprobs }),
          ...(block.citations && block.citations.length > 0
            ? {
                citations: block.citations.map((c) => ({
                  source: c.source,
                  value: c.value,
                })),
              }
            : {}),
        };
      }
    case "thinking":
      if (!validThinkingKind(block.kind))
        fail(`block.kind "${block.kind}" is not supported`);
      {
        const kind = presentThinkingKind(block.kind);
        return {
          type: "thinking",
          thinking: block.thinking,
          ...(block.signature === undefined
            ? {}
            : { signature: block.signature }),
          ...(kind === undefined ? {} : { kind }),
        };
      }
    case "redacted_thinking":
      return {
        type: "redacted_thinking",
        data: block.data,
      };
    case "encrypted_content":
      return {
        type: "encrypted_content",
        data: block.data,
      };
    case "tool_reference":
      return {
        type: "tool_reference",
        tool_name: block.tool_name,
      };
    case "image":
      return {
        type: "image",
        ...(block.media_type === undefined
          ? {}
          : { media_type: block.media_type }),
        ...(block.data === undefined ? {} : { data: block.data }),
        ...(block.url === undefined ? {} : { url: block.url }),
      };
    case "document":
      return {
        type: "document",
        ...(block.media_type === undefined
          ? {}
          : { media_type: block.media_type }),
        ...(block.data === undefined ? {} : { data: block.data }),
        ...(block.url === undefined ? {} : { url: block.url }),
        ...(block.file_id === undefined ? {} : { file_id: block.file_id }),
        ...(block.text === undefined || block.text === ""
          ? {}
          : { text: block.text }),
        ...(block.content_text === undefined || block.content_text === ""
          ? {}
          : { content_text: block.content_text }),
        ...(block.content === undefined || block.content.length === 0
          ? {}
          : { content: block.content.map(childEncoder) }),
      };
    case "audio":
      validateAudioSource(block.source);
      return { type: "audio", source: block.source };
    case "tool_use":
      return {
        type: "tool_use",
        id: block.id,
        name: block.name,
        input: block.input,
        ...(block.signature === undefined
          ? {}
          : { signature: block.signature }),
      };
    case "custom_tool_use":
      return {
        type: block.type,
        id: block.id,
        name: block.name,
        input: block.input,
      };
    case "custom_tool_result":
      validateCustomToolResultStatus(block.status);
      return {
        type: block.type,
        tool_use_id: block.tool_use_id,
        output:
          typeof block.output === "string"
            ? block.output
            : block.output.map(childEncoder),
        ...(block.status === undefined ? {} : { status: block.status }),
      };
    case "apply_patch_tool_use":
      return {
        type: block.type,
        id: block.id,
        status: block.status,
        operation: encodeApplyPatchOperation(block.operation),
      };
    case "apply_patch_tool_result":
      return {
        type: block.type,
        tool_use_id: block.tool_use_id,
        status: block.status,
        ...(block.output === undefined ? {} : { output: block.output }),
      };
    case "web_search_call":
      validateWebSearchCall(block.id, block.status, block.action);
      validateWebSearchExtra(block.extra);
      return {
        type: block.type,
        id: block.id,
        status: block.status,
        action: block.action,
        ...(block.extra === undefined ? {} : { extra: block.extra }),
      };
    case "tool_result":
      validateToolResultStatus(block.status, block.is_error);
      return {
        type: "tool_result",
        tool_use_id: block.tool_use_id,
        content: block.content.map(childEncoder),
        ...(block.is_error === undefined ? {} : { is_error: block.is_error }),
        ...(block.status === undefined ? {} : { status: block.status }),
      };
    case "refusal":
      if (!validMessagePhase(block.phase))
        fail(`block.phase "${block.phase}" is not supported`);
      {
        const phase = presentMessagePhase(block.phase);
        return {
          type: "refusal",
          refusal: block.refusal,
          ...(block.category === undefined ? {} : { category: block.category }),
          ...(phase === undefined ? {} : { phase }),
        };
      }
  }
}

function encodeApplyPatchOperation(op: ApplyPatchOperation): JsonObject {
  switch (op.type) {
    case "create_file":
    case "update_file":
      return { type: op.type, path: op.path, diff: op.diff };
    case "delete_file":
      return { type: op.type, path: op.path };
  }
}

function decodeBlock(value: JsonValue): Block {
  const block = object(value, "block");
  if (block.native !== undefined) {
    fail(
      "ir: native annotations are forbidden in response and event content blocks (spec/15)",
    );
  }
  if (block.type === "document") {
    fail('ir: unknown block type "document"');
  }
  if (block.type === "audio") {
    fail('ir: unknown block type "audio"');
  }
  return decodeBlockBase(value, decodeBlock);
}

function decodeRequestBlock(value: JsonValue): Block {
  const block = object(value, "block");
  if (block.type === "compaction") {
    if (
      block.content !== undefined &&
      block.content !== null &&
      (typeof block.content !== "string" || block.content === "")
    )
      fail("compaction content must be nonempty string or null");
    const changes =
      block.tool_changes === undefined
        ? undefined
        : decodeToolChangeGroup({
            message_index: integer(0n),
            content_index: integer(-1n),
            parts: array(block.tool_changes, "compaction.tool_changes").map(
              (change) => ({ type: "tool_change", change }),
            ),
          }).parts.map((part) => {
            if (part.type !== "tool_change")
              fail("invalid compaction tool change");
            return part.change;
          });
    return {
      type: "compaction",
      ...(block.content === undefined
        ? {}
        : { content: block.content as string | null }),
      ...(block.encrypted_content === undefined
        ? {}
        : {
            encrypted_content: string(
              block.encrypted_content,
              "compaction.encrypted_content",
            ),
          }),
      ...(block.signature === undefined
        ? {}
        : { signature: string(block.signature, "compaction.signature") }),
      ...(changes === undefined ? {} : { tool_changes: changes }),
      ...(block.native === undefined
        ? {}
        : {
            native: array(block.native, "compaction.native").map(
              decodeNativeAnnotation,
            ),
          }),
      ...(block.extra === undefined
        ? {}
        : { extra: object(block.extra, "compaction.extra") }),
    };
  }
  const base = decodeBlockBase(value, decodeRequestBlock);
  let native: readonly NativeAnnotation[] | undefined;
  if (block.native !== undefined) {
    native = array(block.native, "block.native").map(decodeNativeAnnotation);
  }
  if (base.type === "web_search_call" || base.type === "compaction_item") {
    if (native !== undefined)
      fail(`${base.type} does not support native annotations`);
    return base;
  }
  return native ? { ...base, native } : base;
}

function documentContentField(
  value: JsonValue | undefined,
  childDecoder: (item: JsonValue) => Block,
): { readonly content?: readonly (TextBlock | ImageBlock)[] } {
  if (value === undefined || value === null) return {};
  const content = array(value, "block.content").map((item, index) => {
    const decoded = childDecoder(item);
    if (decoded.type !== "text" && decoded.type !== "image")
      fail(`ir: document content[${index}] must be a text or image block`);
    return decoded;
  });
  return content.length === 0 ? {} : { content };
}

function decodeBlockBase(
  value: JsonValue,
  childDecoder: (v: JsonValue) => Block = decodeBlock,
): Block {
  const block = object(value, "block");
  switch (block.type) {
    case "text": {
      let cites: TextCitation[] | undefined;
      if (block.citations !== undefined) {
        if (!Array.isArray(block.citations)) fail("citations must be an array");
        cites = block.citations.map((c) => {
          const obj = object(c, "citation");
          const source = string(obj.source, "citation.source");
          if (source !== "anthropic" && source !== "openai")
            fail(`unknown citation source: ${source}`);
          const val = string(obj.value, "citation.value");
          validateCitation(source, val);
          return { source: source as "anthropic" | "openai", value: val };
        });
      }
      const phase = decodeOptionalMessagePhase(block.phase, "block.phase");
      return {
        type: "text",
        text: string(block.text, "block.text"),
        ...(block.signature === undefined
          ? {}
          : { signature: nonEmptyString(block.signature, "block.signature") }),
        ...(phase === undefined ? {} : { phase }),
        ...(block.logprobs === undefined
          ? {}
          : { logprobs: string(block.logprobs, "block.logprobs") }),
        ...(cites && cites.length > 0 ? { citations: cites } : {}),
      };
    }
    case "thinking": {
      const kind = decodeOptionalThinkingKind(block.kind, "block.kind");
      return {
        type: "thinking",
        thinking: string(block.thinking, "block.thinking"),
        ...(block.signature === undefined
          ? {}
          : { signature: nonEmptyString(block.signature, "block.signature") }),
        ...(kind === undefined ? {} : { kind }),
      };
    }
    case "redacted_thinking":
      return {
        type: "redacted_thinking",
        data: string(block.data, "block.data"),
      };
    case "encrypted_content":
      return {
        type: "encrypted_content",
        data: nonEmptyString(string(block.data, "block.data"), "block.data"),
      };
    case "tool_reference":
      return {
        type: "tool_reference",
        tool_name: nonEmptyString(
          string(block.tool_name, "block.tool_name"),
          "block.tool_name",
        ),
      };
    case "image":
      return {
        type: "image",
        ...(block.media_type === undefined
          ? {}
          : {
              media_type: string(block.media_type, "block.media_type"),
            }),
        ...(block.data === undefined
          ? {}
          : { data: string(block.data, "block.data") }),
        ...(block.url === undefined
          ? {}
          : { url: string(block.url, "block.url") }),
      };
    case "document":
      return {
        type: "document",
        ...(block.media_type === undefined
          ? {}
          : {
              media_type: string(block.media_type, "block.media_type"),
            }),
        ...(block.data === undefined
          ? {}
          : { data: string(block.data, "block.data") }),
        ...(block.url === undefined
          ? {}
          : { url: string(block.url, "block.url") }),
        ...(block.file_id === undefined
          ? {}
          : { file_id: string(block.file_id, "block.file_id") }),
        ...(block.text === undefined || block.text === null || block.text === ""
          ? {}
          : { text: string(block.text, "block.text") }),
        ...(block.content_text === undefined ||
        block.content_text === null ||
        block.content_text === ""
          ? {}
          : {
              content_text: string(block.content_text, "block.content_text"),
            }),
        ...documentContentField(block.content, childDecoder),
      };
    case "audio": {
      const source = object(block.source, "block.source");
      const kind = string(source.type, "block.source.type");
      const allowed =
        kind === "inline"
          ? ["type", "media_type", "data"]
          : ["type", "provider", "reference_type", "value", "media_type"];
      if (Object.keys(source).some((key) => !allowed.includes(key)))
        fail("ir: invalid audio source fields");
      if (kind === "inline") {
        const audioSource = {
          type: "inline" as const,
          media_type: string(source.media_type, "block.source.media_type"),
          data: string(source.data, "block.source.data"),
        };
        validateAudioSource(audioSource);
        return { type: "audio", source: audioSource };
      }
      if (kind !== "reference") fail("ir: invalid audio source type");
      const provider = string(source.provider, "block.source.provider");
      const referenceType = string(
        source.reference_type,
        "block.source.reference_type",
      );
      const audioSource = {
        type: "reference" as const,
        provider,
        reference_type: referenceType,
        value: string(source.value, "block.source.value"),
        ...(source.media_type === undefined
          ? {}
          : {
              media_type: string(source.media_type, "block.source.media_type"),
            }),
      } as AudioSource;
      validateAudioSource(audioSource);
      return { type: "audio", source: audioSource };
    }
    case "tool_use":
      return {
        type: "tool_use",
        id: nonEmptyString(block.id, "block.id"),
        name: nonEmptyString(block.name, "block.name"),
        input: string(block.input, "block.input") as JsonText,
        ...(block.signature === undefined
          ? {}
          : { signature: nonEmptyString(block.signature, "block.signature") }),
      };
    case "custom_tool_use":
      return {
        type: block.type,
        id: nonEmptyString(block.id, "block.id"),
        name: nonEmptyString(block.name, "block.name"),
        input: string(block.input, "block.input"),
      };
    case "custom_tool_result": {
      const output = block.output;
      const status = decodeCustomToolResultStatus(block.status);
      return {
        type: block.type,
        tool_use_id: nonEmptyString(block.tool_use_id, "block.tool_use_id"),
        ...(status === undefined ? {} : { status }),
        output:
          typeof output === "string"
            ? output
            : (array(output, "block.output")
                .map(childDecoder)
                .filter(
                  (
                    b,
                  ): b is
                    | TextBlock
                    | ImageBlock
                    | Extract<Block, { type: "audio" }> =>
                    b.type === "text" ||
                    b.type === "image" ||
                    b.type === "audio",
                ) as readonly (
                | TextBlock
                | ImageBlock
                | Extract<Block, { type: "audio" }>
              )[]),
      };
    }
    case "apply_patch_tool_use":
      return {
        type: block.type,
        id: nonEmptyString(block.id, "block.id"),
        status: decodeApplyPatchCallStatus(block.status, "block.status"),
        operation: decodeApplyPatchOperation(
          block.operation,
          "block.operation",
        ),
      };
    case "apply_patch_tool_result": {
      if (block.output !== undefined && typeof block.output !== "string") {
        fail("apply_patch_tool_result output must be a string if defined");
      }
      return {
        type: block.type,
        tool_use_id: nonEmptyString(block.tool_use_id, "block.tool_use_id"),
        status: decodeApplyPatchResultStatus(block.status, "block.status"),
        ...(block.output === undefined ? {} : { output: block.output }),
      };
    }
    case "web_search_call": {
      const action = object(block.action, "block.action");
      validateWebSearchCall(
        nonEmptyString(block.id, "block.id"),
        nonEmptyString(block.status, "block.status"),
        action,
      );
      validateWebSearchExtra(block.extra);
      return {
        type: "web_search_call",
        id: nonEmptyString(block.id, "block.id"),
        status: nonEmptyString(block.status, "block.status"),
        action,
        ...(block.extra === undefined
          ? {}
          : { extra: object(block.extra, "block.extra") }),
      };
    }
    case "tool_result": {
      const isError =
        block.is_error === undefined
          ? undefined
          : boolean(block.is_error, "block.is_error");
      const status = decodeToolResultStatus(block.status, isError);
      return {
        type: "tool_result",
        tool_use_id: string(block.tool_use_id, "block.tool_use_id"),
        content: array(block.content, "block.content").map(childDecoder),
        ...(isError === undefined ? {} : { is_error: isError }),
        ...(status === undefined ? {} : { status }),
      };
    }
    case "refusal": {
      const phase = decodeOptionalMessagePhase(block.phase, "block.phase");
      return {
        type: "refusal",
        refusal: string(block.refusal, "block.refusal"),
        ...(block.category === undefined
          ? {}
          : { category: string(block.category, "block.category") }),
        ...(phase === undefined ? {} : { phase }),
      };
    }
    case "server_tool_use":
      return {
        type: "server_tool_use",
        id: nonEmptyString(block.id, "block.id"),
        name: "web_search",
        input: nonEmptyString(block.input, "block.input"),
        ...(block.caller === undefined
          ? {}
          : { caller: nonEmptyString(block.caller, "block.caller") }),
      };
    case "web_search_tool_result":
      return {
        type: "web_search_tool_result",
        tool_use_id: nonEmptyString(block.tool_use_id, "block.tool_use_id"),
        content: nonEmptyString(block.content, "block.content"),
        ...(block.caller === undefined
          ? {}
          : { caller: nonEmptyString(block.caller, "block.caller") }),
      };
    case "compaction_item":
      return {
        type: "compaction_item",
        encrypted_content: nonEmptyString(
          block.encrypted_content,
          "block.encrypted_content",
        ),
        ...(block.id === undefined
          ? {}
          : { id: nonEmptyString(block.id, "block.id") }),
        ...(block.created_by === undefined
          ? {}
          : {
              created_by: nonEmptyString(block.created_by, "block.created_by"),
            }),
      };
    default:
      fail("unsupported IR block type");
  }
}

function decodeApplyPatchOperation(
  value: JsonValue | undefined,
  path: string,
): ApplyPatchOperation {
  const op = object(value, path);
  const type = string(op.type, `${path}.type`);
  const filePath = string(op.path, `${path}.path`);
  switch (type) {
    case "create_file":
    case "update_file":
      return {
        type,
        path: filePath,
        diff: string(op.diff, `${path}.diff`),
      };
    case "delete_file":
      if (op.diff !== undefined) {
        fail(`${path}: delete_file must not carry diff`);
      }
      return {
        type,
        path: filePath,
      };
    default:
      fail(`unsupported apply_patch operation type: ${type}`);
  }
}

function decodeApplyPatchCallStatus(
  value: JsonValue | undefined,
  path: string,
): "in_progress" | "completed" {
  const s = string(value, path);
  if (s !== "in_progress" && s !== "completed") {
    fail(`unknown apply_patch call status: ${s}`);
  }
  return s;
}

function decodeApplyPatchResultStatus(
  value: JsonValue | undefined,
  path: string,
): "completed" | "failed" {
  const s = string(value, path);
  if (s !== "completed" && s !== "failed") {
    fail(`unknown apply_patch result status: ${s}`);
  }
  return s;
}

function encodeCustomOutput(
  block: import("./types.js").TextBlock | import("./types.js").ImageBlock,
): JsonObject {
  return block.type === "text"
    ? { type: "text", text: block.text }
    : {
        type: "image",
        ...(block.media_type === undefined
          ? {}
          : { media_type: block.media_type }),
        ...(block.data === undefined ? {} : { data: block.data }),
        ...(block.url === undefined ? {} : { url: block.url }),
      };
}
function decodeCustomOutput(
  b: JsonValue,
): import("./types.js").TextBlock | import("./types.js").ImageBlock {
  const block = object(b, "block.output[]");
  if (block.type === "text")
    return { type: "text", text: string(block.text, "block.output[].text") };
  if (block.type === "image")
    return {
      type: "image",
      ...(block.media_type === undefined
        ? {}
        : {
            media_type: string(block.media_type, "block.output[].media_type"),
          }),
      ...(block.data === undefined
        ? {}
        : { data: string(block.data, "block.output[].data") }),
      ...(block.url === undefined
        ? {}
        : { url: string(block.url, "block.output[].url") }),
    };
  fail("custom tool output only supports text and image blocks");
}
function encodeParams(params: Params): JsonObject {
  return {
    ...(params.temperature === undefined
      ? {}
      : { temperature: fromValue(params.temperature) }),
    ...(params.top_p === undefined ? {} : { top_p: fromValue(params.top_p) }),
    ...(params.max_tokens === undefined
      ? {}
      : { max_tokens: integer(params.max_tokens) }),
    ...(params.stop_sequences === undefined ||
    params.stop_sequences.length === 0
      ? {}
      : { stop_sequences: [...params.stop_sequences] }),
    ...(params.reasoning_effort === undefined
      ? {}
      : { reasoning_effort: params.reasoning_effort }),
    ...(params.verbosity === undefined ? {} : { verbosity: params.verbosity }),
    ...(params.logprobs === undefined ? {} : { logprobs: params.logprobs }),
    ...(params.top_logprobs === undefined
      ? {}
      : { top_logprobs: integer(params.top_logprobs) }),
    ...(params.response_format === undefined
      ? {}
      : { response_format: encodeResponseFormat(params.response_format) }),
  };
}

function encodeCustomToolFormat(
  format: import("./types.js").CustomToolFormat,
): JsonObject {
  return format.type === "text"
    ? { type: "text" }
    : { type: "grammar", syntax: format.syntax, definition: format.definition };
}
function decodeCustomToolFormat(
  value: JsonValue,
): import("./types.js").CustomToolFormat {
  const f = object(value, "tool.format");
  if (f.type === "text") return { type: "text" };
  if (f.type === "grammar") {
    const syntax = string(f.syntax, "tool.format.syntax");
    if (syntax !== "lark" && syntax !== "regex")
      fail("tool.format.syntax is unsupported");
    return {
      type: "grammar",
      syntax,
      definition: string(f.definition, "tool.format.definition"),
    };
  }
  fail("tool.format.type is unsupported");
}
function encodeResponseFormat(format: ResponseFormat): JsonObject {
  switch (format.type) {
    case "text":
      return { type: "text" };
    case "json_object":
      return { type: "json_object" };
    case "json_schema":
      assertSourceMatches(format.schema);
      return {
        type: "json_schema",
        ...(format.name === undefined ? {} : { name: format.name }),
        ...(format.description === undefined
          ? {}
          : { description: format.description }),
        schema: format.schema,
        ...(format.strict === undefined ? {} : { strict: format.strict }),
      };
  }
}

function decodeResponseFormat(value: JsonValue): ResponseFormat {
  const rf = object(value, "params.response_format");
  const type = string(rf.type, "params.response_format.type");
  switch (type) {
    case "text":
      return { type: "text" };
    case "json_object":
      return { type: "json_object" };
    case "json_schema":
      return {
        type: "json_schema",
        ...(rf.name === undefined
          ? {}
          : { name: nonEmptyString(rf.name, "params.response_format.name") }),
        ...(rf.description === undefined
          ? {}
          : {
              description: string(
                rf.description,
                "params.response_format.description",
              ),
            }),
        schema: object(rf.schema, "params.response_format.schema"),
        ...(rf.strict === undefined
          ? {}
          : { strict: boolean(rf.strict, "params.response_format.strict") }),
      };
    default:
      fail(`unsupported response_format type: ${type}`);
  }
}

function decodeParams(value: JsonValue): Params {
  const params = object(value, "request.params");
  return {
    ...(params.temperature === undefined
      ? {}
      : {
          temperature: finiteNumber(params.temperature, "params.temperature"),
        }),
    ...(params.top_p === undefined
      ? {}
      : { top_p: finiteNumber(params.top_p, "params.top_p") }),
    ...(params.max_tokens === undefined
      ? {}
      : {
          max_tokens: token(params.max_tokens, "params.max_tokens"),
        }),
    ...(params.stop_sequences === undefined
      ? {}
      : {
          stop_sequences: array(
            params.stop_sequences,
            "params.stop_sequences",
          ).map((entry) => string(entry, "params.stop_sequences[]")),
        }),
    ...(params.reasoning_effort === undefined
      ? {}
      : {
          reasoning_effort: reasoningEffort(
            params.reasoning_effort,
            "params.reasoning_effort",
          ),
        }),
    ...(params.verbosity === undefined
      ? {}
      : { verbosity: parseVerbosity(params.verbosity) }),
    ...(params.logprobs === undefined
      ? {}
      : { logprobs: params.logprobs === true }),
    ...(params.top_logprobs === undefined
      ? {}
      : {
          top_logprobs: token(params.top_logprobs, "params.top_logprobs"),
        }),
    ...(params.response_format === undefined
      ? {}
      : {
          response_format: decodeResponseFormat(params.response_format),
        }),
  };
}

function parseVerbosity(value: JsonValue): "low" | "medium" | "high" {
  if (value === "low" || value === "medium" || value === "high") return value;
  return fail("invalid params.verbosity");
}

function paramsSet(params: Params): boolean {
  return (
    params.temperature !== undefined ||
    params.top_p !== undefined ||
    params.max_tokens !== undefined ||
    (params.stop_sequences !== undefined && params.stop_sequences.length > 0) ||
    params.reasoning_effort !== undefined ||
    params.verbosity !== undefined ||
    params.logprobs !== undefined ||
    params.top_logprobs !== undefined ||
    params.response_format !== undefined
  );
}

function encodeUsage(usage: Usage): JsonObject {
  validateUsage(usage);
  return {
    input_tokens: integer(usage.input_tokens),
    output_tokens: integer(usage.output_tokens),
    ...(usage.cache_read_input_tokens === undefined
      ? {}
      : { cache_read_input_tokens: integer(usage.cache_read_input_tokens) }),
    ...(usage.cache_creation_input_tokens === undefined
      ? {}
      : {
          cache_creation_input_tokens: integer(
            usage.cache_creation_input_tokens,
          ),
        }),
    ...(usage.input_tokens_details === undefined
      ? {}
      : {
          input_tokens_details: encodeInputTokensDetails(
            usage.input_tokens_details,
          ),
        }),
    ...(usage.output_tokens_details === undefined
      ? {}
      : {
          output_tokens_details: encodeOutputTokensDetails(
            usage.output_tokens_details,
          ),
        }),
  };
}

export function encodeInputTokensDetails(
  details: NonNullable<Usage["input_tokens_details"]>,
): JsonObject {
  validateInputTokensDetails(details);
  return {
    cached_tokens: integer(details.cached_tokens),
    ...(details.cache_write_tokens === undefined
      ? {}
      : { cache_write_tokens: integer(details.cache_write_tokens) }),
    ...(details.cache_write_tokens_details === undefined
      ? {}
      : {
          cache_write_tokens_details: encodeCacheWriteTokensDetails(
            details.cache_write_tokens_details,
            (value) => integer(value),
          ),
        }),
  };
}

function encodeOutputTokensDetails(
  details: NonNullable<Usage["output_tokens_details"]>,
): JsonObject {
  return { reasoning_tokens: integer(details.reasoning_tokens) };
}

function decodeUsage(value: JsonValue | undefined): Usage {
  const usage = object(value, "response.usage");
  const parsed: Usage = {
    input_tokens: token(usage.input_tokens, "usage.input_tokens"),
    output_tokens: token(usage.output_tokens, "usage.output_tokens"),
    ...(usage.cache_read_input_tokens === undefined
      ? {}
      : {
          cache_read_input_tokens: token(
            usage.cache_read_input_tokens,
            "usage.cache_read_input_tokens",
          ),
        }),
    ...(usage.cache_creation_input_tokens === undefined
      ? {}
      : {
          cache_creation_input_tokens: token(
            usage.cache_creation_input_tokens,
            "usage.cache_creation_input_tokens",
          ),
        }),
    ...(usage.input_tokens_details === undefined
      ? {}
      : {
          input_tokens_details: decodeInputTokensDetails(
            usage.input_tokens_details,
          ),
        }),
    ...(usage.output_tokens_details === undefined
      ? {}
      : {
          output_tokens_details: decodeOutputTokensDetails(
            usage.output_tokens_details,
          ),
        }),
  };
  validateUsage(parsed);
  return parsed;
}

export function decodeInputTokensDetails(
  value: JsonValue,
): NonNullable<Usage["input_tokens_details"]> {
  const details = object(value, "usage.input_tokens_details");
  const parsed: NonNullable<Usage["input_tokens_details"]> = {
    cached_tokens: token(
      details.cached_tokens,
      "usage.input_tokens_details.cached_tokens",
    ),
    ...(details.cache_write_tokens === undefined
      ? {}
      : {
          cache_write_tokens: token(
            details.cache_write_tokens,
            "usage.input_tokens_details.cache_write_tokens",
          ),
        }),
    ...(details.cache_write_tokens_details === undefined
      ? {}
      : {
          cache_write_tokens_details: decodeCacheWriteTokensDetails(
            details.cache_write_tokens_details,
          ),
        }),
  };
  validateInputTokensDetails(parsed);
  return parsed;
}

function decodeCacheWriteTokensDetails(
  value: JsonValue,
): CacheWriteTokensDetails {
  const details = object(
    value,
    "usage.input_tokens_details.cache_write_tokens_details",
  );
  return {
    ...(details.ttl_30m_tokens === undefined
      ? {}
      : {
          ttl_30m_tokens: token(
            details.ttl_30m_tokens,
            "usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens",
          ),
        }),
    ...(details.ttl_12h_tokens === undefined
      ? {}
      : {
          ttl_12h_tokens: token(
            details.ttl_12h_tokens,
            "usage.input_tokens_details.cache_write_tokens_details.ttl_12h_tokens",
          ),
        }),
  };
}

function decodeOutputTokensDetails(
  value: JsonValue,
): NonNullable<Usage["output_tokens_details"]> {
  const details = object(value, "usage.output_tokens_details");
  return {
    reasoning_tokens: token(
      details.reasoning_tokens,
      "usage.output_tokens_details.reasoning_tokens",
    ),
  };
}

function decodeToolChoice(value: JsonValue): ToolChoice {
  const choice = object(value, "request.tool_choice");
  const mode = string(choice.mode, "request.tool_choice.mode");
  const disableParallel =
    choice.disable_parallel === undefined
      ? undefined
      : boolean(
          choice.disable_parallel,
          "request.tool_choice.disable_parallel",
        );
  if (mode === "tool") {
    const toolType =
      choice.tool_type === undefined
        ? undefined
        : string(choice.tool_type, "request.tool_choice.tool_type");
    if (toolType === "apply_patch") {
      if (choice.name !== undefined)
        fail("apply_patch tool choice must not have name");
      return {
        mode: "tool",
        tool_type: "apply_patch",
        ...(disableParallel !== undefined
          ? { disable_parallel: disableParallel }
          : {}),
      };
    }
    if (
      toolType !== undefined &&
      toolType !== "function" &&
      toolType !== "custom" &&
      toolType !== "native"
    )
      fail("request.tool_choice.tool_type is unsupported");
    return {
      mode,
      name: nonEmptyString(choice.name, "request.tool_choice.name"),
      ...(toolType === undefined
        ? {}
        : { tool_type: toolType as "function" | "custom" | "native" }),
      ...(disableParallel !== undefined
        ? { disable_parallel: disableParallel }
        : {}),
    };
  }
  if (mode === "auto" || mode === "any" || mode === "none") {
    if (choice.tool_type !== undefined)
      fail("tool_type is only valid for mode:tool");
    return {
      mode,
      ...(disableParallel !== undefined
        ? { disable_parallel: disableParallel }
        : {}),
    };
  }
  fail("request.tool_choice.mode is unsupported");
}

function documentRoot(document: JsonValue): JsonObject {
  const root = object(document, "IR document");
  if (!supportedSpecVersion(root.specVersion)) fail("unsupported specVersion");
  return root;
}

function array(
  value: JsonValue | undefined,
  name: string,
): readonly JsonValue[] {
  if (!isJsonArray(value)) fail(`${name} must be an array`);
  return value;
}

function object(value: JsonValue | undefined, name: string): JsonObject {
  if (
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    fail(`${name} must be an object`);
  return value;
}

function decodeCompactionItem(value: JsonValue): CompactionItem {
  const item = object(value, "compaction_item");
  const after = signedInteger(
    item.after_message,
    "compaction_item.after_message",
  );
  return {
    encrypted_content: nonEmptyString(
      item.encrypted_content,
      "compaction_item.encrypted_content",
    ),
    ...(item.id === undefined
      ? {}
      : { id: nonEmptyString(item.id, "compaction_item.id") }),
    ...(item.created_by === undefined
      ? {}
      : {
          created_by: nonEmptyString(
            item.created_by,
            "compaction_item.created_by",
          ),
        }),
    after_message: after,
  };
}

function signedInteger(value: JsonValue | undefined, name: string): number {
  if (!isJsonNumber(value) || !value.isInteger)
    fail(`${name} must be an integer`);
  const result = Number(value.token);
  if (!Number.isSafeInteger(result)) fail(`${name} must be an integer`);
  return result;
}

function string(value: JsonValue | undefined, name: string): string {
  if (typeof value !== "string") fail(`${name} must be a string`);
  return value;
}

function nonEmptyString(value: JsonValue | undefined, name: string): string {
  const result = string(value, name);
  if (result.length === 0) fail(`${name} must not be empty`);
  return result;
}

function boolean(value: JsonValue | undefined, name: string): boolean {
  if (typeof value !== "boolean") fail(`${name} must be a boolean`);
  return value;
}

function token(value: JsonValue | undefined, name: string): bigint {
  if (!isJsonNumber(value) || !value.isInteger)
    fail(`${name} must be an integer`);
  let result: bigint;
  try {
    result = BigInt(value.token);
  } catch {
    fail(`${name} must be an integer`);
  }
  if (result < 0n || result > 9_223_372_036_854_775_807n)
    fail(`${name} must be a non-negative signed int64 integer`);
  return result;
}

function finiteNumber(value: JsonValue | undefined, name: string): number {
  if (!isJsonNumber(value)) fail(`${name} must be a number`);
  const result = Number(value.token);
  if (!Number.isFinite(result)) fail(`${name} must be finite`);
  return result;
}

function reasoningEffort(
  value: JsonValue,
  name: string,
): import("./types.js").ReasoningEffort {
  const str = string(value, name);
  if (
    str !== "minimal" &&
    str !== "low" &&
    str !== "medium" &&
    str !== "high" &&
    str !== "xhigh" &&
    str !== "max"
  )
    fail(`${name} must be minimal, low, medium, high, xhigh, or max`);
  return str;
}

function supportedSpecVersion(
  value: unknown,
): value is "0.1.0" | "0.2.0" | "0.3.0" {
  return value === "0.1.0" || value === "0.2.0" || value === "0.3.0";
}

function fail(message: string): never {
  throw new OxaError("type-violation", message);
}

function invalid(message: string): never {
  throw new OxaError("invalid-input", message);
}

export function validateCitationValue(val: string): void {
  if (!val) {
    fail("ir: citation value cannot be empty");
  }
  let obj: any;
  try {
    obj = JSON.parse(val);
  } catch {
    fail("ir: citation value must be a JSON object");
  }
  if (typeof obj !== "object" || obj === null || Array.isArray(obj)) {
    fail("ir: citation value must be a JSON object");
  }
  const type = obj.type;
  if (typeof type !== "string") {
    fail("ir: citation value requires type field");
  }
  switch (type) {
    case "char_location": {
      for (const k of Object.keys(obj)) {
        if (
          ![
            "type",
            "cited_text",
            "document_index",
            "document_title",
            "start_char_index",
            "end_char_index",
            "file_id",
          ].includes(k)
        ) {
          fail(`ir: unknown property "${k}" on char_location citation`);
        }
      }
      if (typeof obj.cited_text !== "string")
        fail("ir: char_location requires cited_text");
      if (!Number.isInteger(obj.document_index) || obj.document_index < 0)
        fail("ir: char_location requires document_index >= 0");
      if (obj.document_title !== null && typeof obj.document_title !== "string")
        fail("ir: char_location requires document_title");
      if (!Number.isInteger(obj.start_char_index) || obj.start_char_index < 0)
        fail("ir: char_location requires start_char_index >= 0");
      if (
        !Number.isInteger(obj.end_char_index) ||
        obj.end_char_index <= obj.start_char_index
      )
        fail("ir: char_location requires end_char_index > start_char_index");
      if (
        obj.file_id !== undefined &&
        obj.file_id !== null &&
        typeof obj.file_id !== "string"
      )
        fail("ir: char_location file_id must be string or null");
      break;
    }
    case "page_location": {
      for (const k of Object.keys(obj)) {
        if (
          ![
            "type",
            "cited_text",
            "document_index",
            "document_title",
            "start_page_number",
            "end_page_number",
            "file_id",
          ].includes(k)
        ) {
          fail(`ir: unknown property "${k}" on page_location citation`);
        }
      }
      if (typeof obj.cited_text !== "string")
        fail("ir: page_location requires cited_text");
      if (!Number.isInteger(obj.document_index) || obj.document_index < 0)
        fail("ir: page_location requires document_index >= 0");
      if (obj.document_title !== null && typeof obj.document_title !== "string")
        fail("ir: page_location requires document_title");
      if (!Number.isInteger(obj.start_page_number) || obj.start_page_number < 1)
        fail("ir: page_location requires start_page_number >= 1");
      if (
        !Number.isInteger(obj.end_page_number) ||
        obj.end_page_number < obj.start_page_number
      )
        fail("ir: page_location requires end_page_number >= start_page_number");
      if (
        obj.file_id !== undefined &&
        obj.file_id !== null &&
        typeof obj.file_id !== "string"
      )
        fail("ir: page_location file_id must be string or null");
      break;
    }
    case "content_block_location": {
      for (const k of Object.keys(obj)) {
        if (
          ![
            "type",
            "cited_text",
            "document_index",
            "document_title",
            "start_block_index",
            "end_block_index",
            "file_id",
          ].includes(k)
        ) {
          fail(
            `ir: unknown property "${k}" on content_block_location citation`,
          );
        }
      }
      if (typeof obj.cited_text !== "string")
        fail("ir: content_block_location requires cited_text");
      if (!Number.isInteger(obj.document_index) || obj.document_index < 0)
        fail("ir: content_block_location requires document_index >= 0");
      if (obj.document_title !== null && typeof obj.document_title !== "string")
        fail("ir: content_block_location requires document_title");
      if (!Number.isInteger(obj.start_block_index) || obj.start_block_index < 0)
        fail("ir: content_block_location requires start_block_index >= 0");
      if (
        !Number.isInteger(obj.end_block_index) ||
        obj.end_block_index <= obj.start_block_index
      )
        fail(
          "ir: content_block_location requires end_block_index > start_block_index",
        );
      if (
        obj.file_id !== undefined &&
        obj.file_id !== null &&
        typeof obj.file_id !== "string"
      )
        fail("ir: content_block_location file_id must be string or null");
      break;
    }
    case "web_search_result_location": {
      for (const k of Object.keys(obj)) {
        if (
          !["type", "cited_text", "encrypted_index", "title", "url"].includes(k)
        ) {
          fail(
            `ir: unknown property "${k}" on web_search_result_location citation`,
          );
        }
      }
      if (typeof obj.cited_text !== "string")
        fail("ir: web_search_result_location requires cited_text");
      if (typeof obj.encrypted_index !== "string")
        fail("ir: web_search_result_location requires encrypted_index");
      if (obj.title !== null && typeof obj.title !== "string")
        fail("ir: web_search_result_location requires title");
      if (typeof obj.url !== "string")
        fail("ir: web_search_result_location requires url");
      break;
    }
    case "search_result_location": {
      for (const k of Object.keys(obj)) {
        if (
          ![
            "type",
            "cited_text",
            "search_result_index",
            "source",
            "title",
            "start_block_index",
            "end_block_index",
          ].includes(k)
        ) {
          fail(
            `ir: unknown property "${k}" on search_result_location citation`,
          );
        }
      }
      if (typeof obj.cited_text !== "string")
        fail("ir: search_result_location requires cited_text");
      if (
        !Number.isInteger(obj.search_result_index) ||
        obj.search_result_index < 0
      )
        fail("ir: search_result_location requires search_result_index >= 0");
      if (typeof obj.source !== "string")
        fail("ir: search_result_location requires source");
      if (obj.title !== null && typeof obj.title !== "string")
        fail("ir: search_result_location requires title");
      if (!Number.isInteger(obj.start_block_index) || obj.start_block_index < 0)
        fail("ir: search_result_location requires start_block_index >= 0");
      if (
        !Number.isInteger(obj.end_block_index) ||
        obj.end_block_index <= obj.start_block_index
      )
        fail(
          "ir: search_result_location requires end_block_index > start_block_index",
        );
      break;
    }
    default:
      fail(`ir: unknown citation type "${type}"`);
  }
}

export function validateCitation(source: string, val: string): void {
  if (source === "anthropic") {
    validateCitationValue(val);
    return;
  }
  if (source === "openai") {
    if (!val) fail("ir: citation value cannot be empty");
    let obj: any;
    try {
      obj = JSON.parse(val);
    } catch {
      fail("ir: citation value must be a JSON object");
    }
    if (typeof obj !== "object" || obj === null || Array.isArray(obj)) {
      fail("ir: citation value must be a JSON object");
    }
    if (typeof obj.type !== "string" || obj.type.length === 0) {
      fail("ir: citation type must be a non-empty string");
    }
    return;
  }
  fail(`unknown citation source: ${source}`);
}
