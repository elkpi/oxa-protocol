import {
  assertEventSequence,
  type ApplyPatchOperation,
  type Block,
  type RedactedThinkingBlock,
  type TextCitation,
  type EventStream,
  type MessageDelta,
  type Usage,
} from "../ir/index.js";
import { compareJson } from "./compare.js";

interface NormalizedTextBlock {
  readonly type: "text";
  readonly text: string;
  readonly citations?: readonly TextCitation[];
}
interface NormalizedThinkingBlock {
  readonly type: "thinking";
  readonly thinking: string;
  readonly signature?: string;
}
interface NormalizedRedactedThinkingBlock {
  readonly type: "redacted_thinking";
  readonly data: string;
}
interface NormalizedEncryptedContentBlock {
  readonly type: "encrypted_content";
  readonly data: string;
}
interface NormalizedCompactionItemBlock {
  readonly type: "compaction_item";
  readonly encrypted_content: string;
  readonly id?: string;
  readonly created_by?: string;
}
interface NormalizedWebSearchCallBlock {
  readonly type: "web_search_call";
  readonly id: string;
  readonly status: string;
  readonly action: any;
  readonly extra?: any;
}
interface NormalizedToolUseBlock {
  readonly type: "tool_use";
  readonly id: string;
  readonly name: string;
  readonly input: string;
  readonly signature?: string;
}
interface NormalizedCustomToolUseBlock {
  readonly type: "custom_tool_use";
  readonly id: string;
  readonly name: string;
  readonly input: string;
}
interface NormalizedApplyPatchToolUseBlock {
  readonly type: "apply_patch_tool_use";
  readonly id: string;
  readonly status: string;
  readonly operation: ApplyPatchOperation;
}
interface NormalizedApplyPatchToolResultBlock {
  readonly type: "apply_patch_tool_result";
  readonly tool_use_id: string;
  readonly status: string;
  readonly output?: string;
}
type NormalizedBlock =
  | NormalizedTextBlock
  | NormalizedThinkingBlock
  | NormalizedRedactedThinkingBlock
  | NormalizedEncryptedContentBlock
  | NormalizedCompactionItemBlock
  | NormalizedWebSearchCallBlock
  | NormalizedToolUseBlock
  | NormalizedCustomToolUseBlock
  | NormalizedApplyPatchToolUseBlock
  | NormalizedApplyPatchToolResultBlock;
interface NormalizedStream {
  readonly id: string;
  readonly model: string;
  readonly blocks: readonly NormalizedBlock[];
  readonly terminal: MessageDelta;
}

/** Compares valid IR streams while ignoring legal text and argument chunking. */
export function compareStreams(
  expected: EventStream,
  actual: EventStream,
): string | undefined {
  const left = normalize(expected);
  const right = normalize(actual);
  if (left.id !== right.id || left.model !== right.model)
    return "message start differs";
  if (left.blocks.length !== right.blocks.length)
    return "content block count differs";
  for (let index = 0; index < left.blocks.length; index += 1) {
    const difference = compareBlock(left.blocks[index]!, right.blocks[index]!);
    if (difference !== undefined) return `block ${index}: ${difference}`;
  }
  if (left.terminal.stop_reason !== right.terminal.stop_reason)
    return "stop reason differs";
  if (left.terminal.stop_sequence !== right.terminal.stop_sequence)
    return "stop sequence differs";
  const usageDifference = compareUsage(
    left.terminal.usage,
    right.terminal.usage,
  );
  if (usageDifference !== undefined) return usageDifference;
  return undefined;
}

function compareUsage(expected: Usage, actual: Usage): string | undefined {
  if (
    expected.input_tokens !== actual.input_tokens ||
    expected.output_tokens !== actual.output_tokens ||
    expected.cache_read_input_tokens !== actual.cache_read_input_tokens ||
    expected.cache_creation_input_tokens !==
      actual.cache_creation_input_tokens ||
    expected.input_tokens_details?.cached_tokens !==
      actual.input_tokens_details?.cached_tokens ||
    expected.output_tokens_details?.reasoning_tokens !==
      actual.output_tokens_details?.reasoning_tokens
  )
    return "usage differs";
  return undefined;
}

function normalize(stream: EventStream): NormalizedStream {
  assertEventSequence(stream.events);
  const start = stream.events[0]!;
  if (start.type !== "message_start")
    throw new Error("checked stream lacks message start");
  const blocks: NormalizedBlock[] = [];
  let open:
    | {
        block: Block;
        text: string;
        citations: TextCitation[];
        thinking: string;
        signature: string | undefined;
      }
    | undefined;
  let terminal: MessageDelta | undefined;
  for (const event of stream.events.slice(1)) {
    if (event.type === "content_block_start") {
      open = {
        block: event.block,
        text: event.block.type === "text" ? event.block.text : "",
        citations:
          event.block.type === "text" && event.block.citations
            ? [...event.block.citations]
            : [],
        thinking: event.block.type === "thinking" ? event.block.thinking : "",
        signature:
          event.block.type === "thinking" || event.block.type === "tool_use"
            ? event.block.signature
            : undefined,
      };
      continue;
    }
    if (event.type === "content_block_delta") {
      if (event.delta.type === "text_delta") open!.text += event.delta.text;
      else if (event.delta.type === "citation_delta")
        open!.citations.push(event.delta.citation);
      else if (event.delta.type === "thinking_delta")
        open!.thinking += event.delta.text;
      else if (event.delta.type === "signature_delta")
        open!.signature = event.delta.signature;
      continue;
    }
    if (event.type === "content_block_stop") {
      if (open!.block.type === "text")
        blocks.push({
          type: "text",
          text: open!.text,
          ...(open!.citations.length > 0 ? { citations: open!.citations } : {}),
        });
      else if (open!.block.type === "redacted_thinking") {
        blocks.push({
          type: "redacted_thinking",
          data: open!.block.data,
        });
      } else if (open!.block.type === "encrypted_content") {
        blocks.push({
          type: "encrypted_content",
          data: open!.block.data,
        });
      } else if (open!.block.type === "compaction_item") {
        blocks.push({
          type: "compaction_item",
          encrypted_content: open!.block.encrypted_content,
          ...(open!.block.id === undefined ? {} : { id: open!.block.id }),
          ...(open!.block.created_by === undefined
            ? {}
            : { created_by: open!.block.created_by }),
        });
      } else if (open!.block.type === "web_search_call") {
        blocks.push({
          type: "web_search_call",
          id: open!.block.id,
          status: open!.block.status,
          action: open!.block.action,
          ...(open!.block.extra !== undefined
            ? { extra: open!.block.extra }
            : {}),
        });
      } else if (open!.block.type === "thinking") {
        blocks.push({
          type: "thinking",
          thinking: open!.thinking,
          ...(open!.signature === undefined
            ? {}
            : { signature: open!.signature }),
        });
      } else if (open!.block.type === "tool_use") {
        blocks.push({
          type: "tool_use",
          id: open!.block.id,
          name: open!.block.name,
          input: open!.block.input,
          ...(open!.signature === undefined
            ? {}
            : { signature: open!.signature }),
        });
      } else if (open!.block.type === "custom_tool_use") {
        blocks.push({
          type: "custom_tool_use",
          id: open!.block.id,
          name: open!.block.name,
          input: open!.block.input,
        });
      } else if (open!.block.type === "apply_patch_tool_use") {
        blocks.push({
          type: "apply_patch_tool_use",
          id: open!.block.id,
          status: open!.block.status,
          operation: open!.block.operation,
        });
      } else if (open!.block.type === "apply_patch_tool_result") {
        blocks.push({
          type: "apply_patch_tool_result",
          tool_use_id: open!.block.tool_use_id,
          status: open!.block.status,
          ...(open!.block.output !== undefined
            ? { output: open!.block.output }
            : {}),
        });
      } else {
        throw new Error(`unsupported normalized block ${open!.block.type}`);
      }
      open = undefined;
      continue;
    }
    if (event.type === "message_delta") terminal = event;
  }
  if (terminal === undefined)
    throw new Error("checked stream lacks message delta");
  return { id: start.id, model: start.model, blocks, terminal };
}

function compareBlock(
  expected: NormalizedBlock,
  actual: NormalizedBlock,
): string | undefined {
  if (expected.type !== actual.type) return "type differs";
  if (expected.type === "text" && actual.type === "text") {
    if (expected.text !== actual.text) return "text differs";
    const expCites = expected.citations ?? [];
    const actCites = actual.citations ?? [];
    if (expCites.length !== actCites.length) return "citations count differs";
    for (let i = 0; i < expCites.length; i++) {
      if (expCites[i]?.source !== actCites[i]?.source) {
        return `citation ${i} source differs`;
      }
      try {
        const expObj = JSON.parse(expCites[i]!.value);
        const actObj = JSON.parse(actCites[i]!.value);
        const expKeys = Object.keys(expObj).sort();
        const actKeys = Object.keys(actObj).sort();
        if (expKeys.length !== actKeys.length) return `citation ${i} differs`;
        for (const k of expKeys) {
          if (expObj[k] !== actObj[k]) return `citation ${i} differs on ${k}`;
        }
      } catch {
        if (expCites[i]?.value !== actCites[i]?.value) {
          return `citation ${i} differs`;
        }
      }
    }
    return undefined;
  }
  if (
    expected.type === "redacted_thinking" &&
    actual.type === "redacted_thinking"
  ) {
    return expected.data === actual.data
      ? undefined
      : "redacted_thinking data differs";
  }
  if (
    expected.type === "encrypted_content" &&
    actual.type === "encrypted_content"
  ) {
    return expected.data === actual.data
      ? undefined
      : "encrypted_content data differs";
  }
  if (
    expected.type === "compaction_item" &&
    actual.type === "compaction_item"
  ) {
    if (expected.encrypted_content !== actual.encrypted_content)
      return "compaction_item encrypted_content differs";
    if (expected.id !== actual.id) return "compaction_item id differs";
    return expected.created_by === actual.created_by
      ? undefined
      : "compaction_item created_by differs";
  }
  if (
    expected.type === "web_search_call" &&
    actual.type === "web_search_call"
  ) {
    if (expected.id !== actual.id) return "web_search_call id differs";
    if (expected.status !== actual.status)
      return "web_search_call status differs";
    const actionDiff = compareJson(expected.action, actual.action);
    if (actionDiff !== undefined)
      return `web_search_call action differs: ${actionDiff}`;
    const expExtra = expected.extra === undefined ? {} : expected.extra;
    const actExtra = actual.extra === undefined ? {} : actual.extra;
    const extraDiff = compareJson(expExtra, actExtra);
    if (extraDiff !== undefined)
      return `web_search_call extra differs: ${extraDiff}`;
    return undefined;
  }
  if (expected.type === "thinking" && actual.type === "thinking") {
    if (expected.thinking !== actual.thinking) return "thinking differs";
    return expected.signature === actual.signature
      ? undefined
      : "thinking signature differs";
  }
  if (expected.type === "tool_use" && actual.type === "tool_use") {
    if (expected.id !== actual.id) return "tool id differs";
    if (expected.name !== actual.name) return "tool name differs";
    if (expected.signature !== actual.signature)
      return "tool signature differs";
    return expected.input === actual.input ? undefined : "tool input differs";
  }
  if (
    expected.type === "custom_tool_use" &&
    actual.type === "custom_tool_use"
  ) {
    if (expected.id !== actual.id) return "custom tool id differs";
    if (expected.name !== actual.name) return "custom tool name differs";
    return expected.input === actual.input
      ? undefined
      : "custom tool input differs";
  }
  if (
    expected.type === "apply_patch_tool_use" &&
    actual.type === "apply_patch_tool_use"
  ) {
    if (expected.id !== actual.id) return "apply_patch tool id differs";
    if (expected.status !== actual.status) return "apply_patch status differs";
    if (expected.operation.type !== actual.operation.type)
      return "apply_patch op type differs";
    if (expected.operation.path !== actual.operation.path)
      return "apply_patch op path differs";
    if ((expected.operation as any).diff !== (actual.operation as any).diff)
      return "apply_patch op diff differs";
    return undefined;
  }
  if (
    expected.type === "apply_patch_tool_result" &&
    actual.type === "apply_patch_tool_result"
  ) {
    if (expected.tool_use_id !== actual.tool_use_id)
      return "apply_patch result tool_use_id differs";
    if (expected.status !== actual.status)
      return "apply_patch result status differs";
    if (expected.output !== actual.output)
      return "apply_patch result output differs";
    return undefined;
  }
  return "block differs";
}
