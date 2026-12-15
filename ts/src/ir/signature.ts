import { OxaError } from "../error.js";
import type { Loss } from "../loss.js";
import { validateToolPairs } from "./nonstream.js";
import type { Block, Event, Request, Response } from "./types.js";

/** Replay protocol a signature belongs to (spec/01 §3.10). */
export type SignatureOrigin = "anthropic" | "generate_content" | "interactions";

/** Original IR position: response uses messageIndex -1, requests use >= 0. */
export interface SignatureRef {
  readonly messageIndex: number;
  readonly blockIndex: number;
}

/** Caller-held companion data; never contains the signature text itself. */
export interface SignatureBinding {
  readonly origin: SignatureOrigin;
  readonly ref: SignatureRef;
  readonly blockType: "text" | "thinking" | "tool_use";
  readonly callId: string;
  readonly callFingerprint: string;
  readonly signatureFingerprint: string;
}

/** Explicit decode output carrying non-document signature bindings. */
export interface ConversionResultWithSignatureBindings<T> {
  readonly value: T;
  readonly bindings: readonly SignatureBinding[];
  readonly losses: readonly Loss[];
}

export type SignatureTargetName =
  | "gemini"
  | "chatcompletions"
  | "anthropic"
  | "interactions";

export function isSignatureOrigin(value: unknown): value is SignatureOrigin {
  return (
    value === "anthropic" ||
    value === "generate_content" ||
    value === "interactions"
  );
}

export function responseSignatureRef(blockIndex: number): SignatureRef {
  return { messageIndex: -1, blockIndex };
}

export function requestSignatureRef(
  messageIndex: number,
  blockIndex: number,
): SignatureRef {
  return { messageIndex, blockIndex };
}

export function signatureRefBlockPath(ref: SignatureRef): string {
  if (ref.messageIndex === -1) return `content[${ref.blockIndex}]`;
  return `messages[${ref.messageIndex}].content[${ref.blockIndex}]`;
}

const encoder = new TextEncoder();
const FNV_OFFSET = 0xcbf29ce484222325n;
const FNV_PRIME = 0x100000001b3n;
const FNV_MASK = 0xffffffffffffffffn;

/** FNV-1a 64 over the exact UTF-8 bytes, as 16 lower-case hex digits. */
export function signatureFingerprint(signature: string): string {
  let hash = FNV_OFFSET;
  for (const byte of encoder.encode(signature)) {
    hash ^= BigInt(byte);
    hash = (hash * FNV_PRIME) & FNV_MASK;
  }
  return hash.toString(16).padStart(16, "0");
}

/** Hashes the tool name, one NUL byte, and the exact unwrapped input text. */
export function callFingerprint(name: string, input: string): string {
  return signatureFingerprint(`${name}\0${input}`);
}

function blockSignature(block: Block): string {
  switch (block.type) {
    case "text":
    case "thinking":
    case "tool_use":
      return block.signature ?? "";
    default:
      return "";
  }
}

function signatureBlock(
  origin: SignatureOrigin,
  ref: SignatureRef,
  block: Block,
): SignatureBinding | undefined {
  const base = {
    origin,
    ref: { ...ref },
    callId: "",
    callFingerprint: "",
    signatureFingerprint: "",
  };
  let blockType: SignatureBinding["blockType"];
  let callId = "";
  let callFingerprintValue = "";
  switch (block.type) {
    case "text":
      blockType = "text";
      break;
    case "thinking":
      blockType = "thinking";
      break;
    case "tool_use":
      // ToolUseBlock.input is already the opaque unwrapped argument text;
      // never parse and re-serialize it for fingerprinting.
      if (block.id === "" || block.name === "") return undefined;
      blockType = "tool_use";
      callId = block.id;
      callFingerprintValue = callFingerprint(block.name, block.input);
      break;
    default:
      return undefined;
  }
  const signature = blockSignature(block);
  return {
    ...base,
    blockType,
    callId,
    callFingerprint: callFingerprintValue,
    signatureFingerprint:
      signature === "" ? "" : signatureFingerprint(signature),
  };
}

function validRef(ref: SignatureRef): boolean {
  return (
    Number.isInteger(ref.messageIndex) &&
    Number.isInteger(ref.blockIndex) &&
    ref.messageIndex >= -1 &&
    ref.blockIndex >= 0
  );
}

/** Records the caller-asserted protocol for a signed block. */
export function bindSignature(
  origin: SignatureOrigin,
  ref: SignatureRef,
  block: Block,
): SignatureBinding | undefined {
  if (
    !isSignatureOrigin(origin) ||
    !validRef(ref) ||
    blockSignature(block) === ""
  )
    return undefined;
  const binding = signatureBlock(origin, ref, block);
  return binding !== undefined && binding.signatureFingerprint !== ""
    ? binding
    : undefined;
}

/** Moves a copy of the binding without refreshing any fingerprints. */
export function moveSignatureBinding(
  binding: SignatureBinding,
  ref: SignatureRef,
): SignatureBinding {
  return { ...binding, ref: { ...ref } };
}

/** Checks position, block type, signature and the complete call metadata. */
export function signatureBindingMatches(
  binding: SignatureBinding,
  ref: SignatureRef,
  block: Block,
): boolean {
  const current = bindSignature(binding.origin, ref, block);
  return (
    current !== undefined &&
    current.origin === binding.origin &&
    current.ref.messageIndex === binding.ref.messageIndex &&
    current.ref.blockIndex === binding.ref.blockIndex &&
    current.blockType === binding.blockType &&
    current.callId === binding.callId &&
    current.callFingerprint === binding.callFingerprint &&
    current.signatureFingerprint === binding.signatureFingerprint
  );
}

/** Binds signed response blocks at their final IR positions. */
export function responseSignatureBindings(
  response: Response | null | undefined,
  origin: SignatureOrigin,
): SignatureBinding[] {
  if (response == null || !isSignatureOrigin(origin)) return [];
  const bindings: SignatureBinding[] = [];
  for (const [index, block] of response.content.entries()) {
    const binding = bindSignature(origin, responseSignatureRef(index), block);
    if (binding !== undefined) bindings.push(binding);
  }
  return bindings;
}

/** Explicit options that select checked request encoding. */
export interface SignatureRequestOptions {
  readonly signatureBindings?: readonly SignatureBinding[];
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

/** Enables checked replay only when the caller supplied signature options. */
export function requestSignatureGate(
  request: Request | null | undefined,
  target: SignatureOrigin,
  targetName: SignatureTargetName,
  options: SignatureRequestOptions,
): SignatureGate | undefined {
  if (
    options.signatureBindings === undefined &&
    options.expectedSignatureOrigin === undefined
  )
    return undefined;
  if (request == null)
    throw new OxaError("invalid-input", "ir: nil request for signature replay");
  validateToolPairs(request);
  return new SignatureGate(
    target,
    targetName,
    options.signatureBindings,
    options.expectedSignatureOrigin,
  );
}

/** Resolves checked request signatures at exact request positions. */
export class SignatureGate {
  readonly #target: SignatureOrigin;
  readonly #name: SignatureTargetName;
  readonly #bindings: Map<string, SignatureBinding>;
  readonly #declared: boolean;
  readonly #expected: SignatureOrigin | undefined;

  constructor(
    target: SignatureOrigin,
    targetName: SignatureTargetName,
    bindings: readonly SignatureBinding[] | undefined,
    declaration: SignatureOrigin | undefined,
  ) {
    let required: SignatureOrigin | undefined;
    switch (targetName) {
      case "gemini":
      case "chatcompletions":
        required = "generate_content";
        break;
      case "anthropic":
        required = "anthropic";
        break;
      case "interactions":
        required = "interactions";
        break;
    }
    if (
      required === undefined ||
      !isSignatureOrigin(target) ||
      target !== required
    )
      throw new OxaError("invalid-input", "ir: invalid signature target");
    this.#target = target;
    this.#name = targetName;
    this.#bindings = new Map();
    this.#declared = declaration !== undefined;
    this.#expected = declaration;
    for (const binding of bindings ?? []) {
      const { messageIndex, blockIndex } = binding.ref;
      if (
        !Number.isInteger(messageIndex) ||
        !Number.isInteger(blockIndex) ||
        messageIndex < 0 ||
        blockIndex < 0
      )
        throw new OxaError(
          "invalid-input",
          "ir: invalid request signature position",
        );
      const key = `${messageIndex}:${blockIndex}`;
      if (this.#bindings.has(key))
        throw new OxaError(
          "invalid-input",
          `ir: duplicate signature binding at messages[${messageIndex}].content[${blockIndex}]`,
        );
      this.#bindings.set(key, {
        ...binding,
        ref: { messageIndex, blockIndex },
      });
    }
  }

  /** Returns either the original signature or one safe omission loss. */
  resolve(
    ref: SignatureRef,
    block: Block,
    blockPath: string,
  ): { readonly signature: string; readonly loss?: Loss } {
    const signature = blockSignature(block);
    if (signature === "") return { signature };
    const binding = this.#bindings.get(`${ref.messageIndex}:${ref.blockIndex}`);
    const bound = binding !== undefined;
    const origin: SignatureOrigin | undefined =
      binding !== undefined ? binding.origin : this.#expected;
    let detail: string;
    if (!bound && !this.#declared) {
      detail = `signature origin is not verified for target "${this.#name}"`;
    } else if (origin !== this.#target) {
      const normalized = isSignatureOrigin(origin) ? origin : "unknown";
      detail = `signature origin "${normalized}" is not accepted by target "${this.#name}"`;
    } else if (
      binding !== undefined &&
      !signatureBindingMatches(binding, ref, block)
    ) {
      detail = "signature binding does not match this block";
    } else {
      return { signature };
    }
    return {
      signature: "",
      loss: {
        path: `${blockPath}.signature`,
        field: "signature",
        reason: "unmapped-field",
        detail,
      },
    };
  }
}

/** Options for opted-in stream binding collection. */
export interface SignatureCollectionOptions {
  readonly signatureBindings?: boolean;
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

/** Observes successful decoder batches and publishes bindings at block stop. */
export class SignatureCollector {
  readonly #origin: SignatureOrigin;
  #pending: SignatureBinding | undefined;
  readonly #closed: SignatureBinding[] = [];

  constructor(origin: SignatureOrigin) {
    if (!isSignatureOrigin(origin))
      throw new OxaError("invalid-input", "ir: invalid signature target");
    this.#origin = origin;
  }

  observe(events: readonly Event[]): void {
    for (const event of events) {
      switch (event.type) {
        case "content_block_start":
          this.#pending = signatureBlock(
            this.#origin,
            responseSignatureRef(event.index),
            event.block,
          );
          break;
        case "content_block_delta":
          if (
            event.delta.type === "signature_delta" &&
            event.delta.signature !== "" &&
            this.#pending !== undefined &&
            this.#pending.ref.messageIndex === -1 &&
            this.#pending.ref.blockIndex === event.index &&
            this.#pending.signatureFingerprint === ""
          ) {
            this.#pending = {
              ...this.#pending,
              signatureFingerprint: signatureFingerprint(event.delta.signature),
            };
          }
          break;
        case "content_block_stop":
          if (
            this.#pending !== undefined &&
            this.#pending.ref.messageIndex === -1 &&
            this.#pending.ref.blockIndex === event.index &&
            this.#pending.signatureFingerprint !== ""
          ) {
            this.#closed.push(this.#pending);
          }
          this.#pending = undefined;
          break;
      }
    }
  }

  /** Returns a caller-owned snapshot of closed blocks only. */
  bindings(): readonly SignatureBinding[] {
    return this.#closed.map((binding) => ({
      ...binding,
      ref: { ...binding.ref },
    }));
  }
}

/** Creates an opted-in collector, using the declaration only for Chat's
 * compatibility channel (native origin empty). */
export function createSignatureCollector(
  native: SignatureOrigin | "",
  options: SignatureCollectionOptions,
): SignatureCollector | undefined {
  if (options.signatureBindings !== true) return undefined;
  let origin: SignatureOrigin | "" = native;
  if (origin === "" && options.expectedSignatureOrigin !== undefined)
    origin = options.expectedSignatureOrigin;
  if (!isSignatureOrigin(origin)) return undefined;
  return new SignatureCollector(origin);
}
