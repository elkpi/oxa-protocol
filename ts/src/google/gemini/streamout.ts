import { OxaError } from "../../error.js";
import {
  phaseOmissions,
  thinkingKindOmissions,
  validateBlockStandardFields,
  terminalNotEncodableLoss,
  validateTerminal,
  validateUsage,
  type Block,
  type Event,
  type Terminal,
} from "../../ir/index.js";
import {
  integer,
  isJsonArray,
  isJsonNumber,
  parseJson,
  type JsonObject,
} from "../../json/index.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { mapModel } from "../../modelmap.js";
import { RESUMPTION_LOSS_DETAIL } from "../../ir/native.js";
import { COMPACTION_ITEM_LOSS_DETAIL } from "../../ir/types.js";
import type { GeminiOptions } from "./request.js";
import { encodeUsage } from "./response.js";

/** Stateful IR-to-Gemini streaming encoder (N-S-12). */
export class GeminiStreamEncoder {
  readonly #options: GeminiOptions;
  #started = false;
  #terminal = false;
  #done = false;
  #id = "";
  #model = "";
  #nextIndex = 0;
  #index = -1;
  #block:
    | Extract<Block, { type: "text" | "thinking" | "tool_use" }>
    | undefined;
  #dropping = false;
  #signature: string | undefined;
  #signatureDelta = false;
  #fragments: string[] = [];
  #citationSeen = false;
  #ordinal = 0;
  #toolSeen = false;
  constructor(options: GeminiOptions = {}) {
    this.#options = options;
  }

  #error(message: string): never {
    throw new OxaError("stream-lifecycle", `gemini: ${message}`);
  }
  #chunk(part: JsonObject): JsonObject {
    return {
      responseId: this.#id,
      modelVersion: this.#model,
      candidates: [
        { index: integer(0n), content: { role: "model", parts: [part] } },
      ],
    };
  }
  Apply(event: Event): ConversionResult<readonly JsonObject[]> {
    if (
      !this.#started &&
      event.type !== "message_start" &&
      event.type !== "message_done"
    )
      this.#error("stream must start with message_start");
    const ordinal = this.#ordinal++;
    if (this.#done || (this.#terminal && event.type !== "message_done"))
      this.#error("event after terminal");
    switch (event.type) {
      case "message_start":
        if (this.#started) this.#error("duplicate message_start");
        this.#started = true;
        this.#id = event.id;
        this.#model = mapModel(this.#options.modelMapper, event.model);
        return { value: [], losses: [] };
      case "content_block_start":
        if (
          !this.#started ||
          this.#block !== undefined ||
          this.#dropping ||
          event.index !== this.#nextIndex
        )
          this.#error("invalid block start");
        if (event.block.type === "compaction_item") {
          if (!event.block.encrypted_content)
            this.#error("compaction item encrypted_content is required");
          this.#dropping = true;
          this.#index = event.index;
          this.#signature = undefined;
          this.#signatureDelta = false;
          return {
            value: [],
            losses: [
              {
                path: `events[${ordinal}].block`,
                field: "type",
                reason: "unsupported-semantic",
                detail: COMPACTION_ITEM_LOSS_DETAIL,
              },
            ],
          };
        }
        if (
          event.block.type !== "text" &&
          event.block.type !== "thinking" &&
          event.block.type !== "tool_use"
        )
          this.#error("unsupported block type");
        validateBlockStandardFields(event.block, `events[${ordinal}].block`);
        if (
          event.block.type === "tool_use" &&
          (event.block.id === "" || event.block.name === "")
        )
          this.#error("functionCall requires non-empty id and name");
        this.#block = event.block;
        this.#index = event.index;
        if (event.block.type === "tool_use") this.#toolSeen = true;
        this.#signature = event.block.signature;
        this.#signatureDelta = false;
        this.#fragments = [];
        this.#citationSeen = false;
        const value =
          event.block.type === "text" && event.block.text !== ""
            ? [this.#chunk({ text: event.block.text })]
            : event.block.type === "thinking" && event.block.thinking !== ""
              ? [this.#chunk({ text: event.block.thinking, thought: true })]
              : [];
        return {
          value,
          losses:
            event.block.type === "text"
              ? phaseOmissions(
                  `events[${ordinal}].block.phase`,
                  event.block.phase,
                )
              : event.block.type === "thinking"
                ? thinkingKindOmissions(
                    `events[${ordinal}].block.kind`,
                    event.block.kind,
                  )
                : [],
        };
      case "content_block_delta": {
        if (this.#dropping)
          this.#error("compaction item does not accept deltas");
        const block = this.#block;
        if (
          block === undefined ||
          event.index !== this.#index ||
          this.#signatureDelta
        )
          this.#error("invalid block delta");
        const d = event.delta;
        if (d.type === "signature_delta") {
          this.#signatureDelta = true;
          this.#signature = d.signature;
          return { value: [], losses: [] };
        }
        if (d.type === "text_delta" && block.type === "text")
          return { value: [this.#chunk({ text: d.text })], losses: [] };
        if (d.type === "thinking_delta" && block.type === "thinking")
          return {
            value: [this.#chunk({ text: d.text, thought: true })],
            losses: [],
          };
        if (d.type === "input_json_delta" && block.type === "tool_use") {
          this.#fragments.push(d.partial_json);
          return { value: [], losses: [] };
        }
        if (d.type === "citation_delta" && block.type === "text") {
          const losses: Loss[] = this.#citationSeen
            ? []
            : [
                {
                  path: `events[${ordinal}].delta.citation`,
                  field: "citations",
                  reason: "unsupported-semantic",
                  detail: "Gemini has no text citations field",
                },
              ];
          this.#citationSeen = true;
          return { value: [], losses };
        }
        return this.#error("delta does not match block");
      }
      case "content_block_stop": {
        if (this.#dropping) {
          if (event.index !== this.#index) this.#error("invalid block stop");
          this.#dropping = false;
          this.#nextIndex++;
          return { value: [], losses: [] };
        }
        const block = this.#block;
        if (block === undefined || event.index !== this.#index)
          this.#error("invalid block stop");
        let part: JsonObject | undefined;
        if (block.type === "tool_use") {
          if (
            this.#fragments.length &&
            this.#fragments.join("") !== block.input
          )
            this.#error("tool input does not match fragments");
          const args = parseJson(block.input);
          if (
            args === null ||
            typeof args !== "object" ||
            isJsonArray(args) ||
            isJsonNumber(args)
          )
            this.#error("function arguments must be an object");
          const functionCall: JsonObject = {
            ...(!block.id.startsWith("gemini_call_") ? { id: block.id } : {}),
            name: block.name,
            args,
          };
          part = {
            functionCall,
            ...(this.#signature === undefined
              ? {}
              : { thoughtSignature: this.#signature }),
          };
        } else if (this.#signature !== undefined)
          part = {
            text: "",
            ...(block.type === "thinking" ? { thought: true } : {}),
            thoughtSignature: this.#signature,
          };
        this.#block = undefined;
        this.#nextIndex++;
        return {
          value: part === undefined ? [] : [this.#chunk(part)],
          losses: [],
        };
      }
      case "message_delta": {
        if (!this.#started || this.#block !== undefined || this.#dropping)
          this.#error("terminal event before block stop");
        try {
          if (
            this.#options.terminalFacts === true &&
            event.terminal !== undefined
          ) {
            const terminal: Terminal = event.terminal;
            validateUsage(event.usage);
            validateTerminal(terminal, event.stop_reason);
            switch (terminal.category) {
              case "completed":
              case "refusal":
                break;
              case "requires_action":
                if (!this.#toolSeen)
                  this.#error("requires_action terminal has no call block");
                break;
              default:
                this.#terminal = true;
                return {
                  value: [],
                  losses: [terminalNotEncodableLoss(terminal)],
                };
            }
          }
          const losses: Loss[] = [];
          let reason: string;
          switch (event.stop_reason) {
            case "end_turn":
            case "tool_use":
              reason = "STOP";
              break;
            case "max_tokens":
              reason = "MAX_TOKENS";
              break;
            case "refusal":
              reason = "SAFETY";
              break;
            case "stop_sequence":
              reason = "STOP";
              losses.push({
                path: "stop_reason",
                field: "stop_reason",
                reason: "unmapped-value",
                detail: "Gemini has no stop sequence name",
              });
              break;
            default:
              return this.#error("unsupported stop reason");
          }
          const usage = encodeUsage(event.usage, (message) =>
            this.#error(message),
          );
          losses.push(...usage.losses);
          if (event.resumption !== undefined)
            losses.push({
              path: "stop_details.resumption",
              field: "resumption",
              reason: "unsupported-semantic",
              detail: RESUMPTION_LOSS_DETAIL,
            });
          this.#terminal = true;
          return {
            value: [
              {
                responseId: this.#id,
                modelVersion: this.#model,
                candidates: [{ index: integer(0n), finishReason: reason }],
                usageMetadata: usage.value,
              },
            ],
            losses,
          };
        } catch (error) {
          this.#ordinal--;
          throw error;
        }
      }
      case "message_done":
        if (!this.#terminal) this.#error("message_done before terminal");
        this.#done = true;
        return { value: [], losses: [] };
    }
  }
}
