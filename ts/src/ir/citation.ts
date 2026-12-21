import { OxaError } from "../error.js";
import type { Loss } from "../loss.js";
import type { Block } from "./types.js";

/** Non-document companion data for an explicit response entry (spec/01 §4.3).
 * It is never serialized into IR JSON, and default entries neither return nor
 * read it. Offsets are inclusive/exclusive Unicode scalar values relative to
 * the bound TextBlock's text. */
export interface WebCitation {
  readonly blockIndex: number;
  readonly url: string;
  readonly title: string;
  readonly startIndex: number;
  readonly endIndex: number;
}

/** Conversion output with the non-document citation companion returned by an
 * explicit decode entry. */
export interface ConversionResultWithCitations<T> {
  readonly value: T;
  readonly citations: readonly WebCitation[];
  readonly losses: readonly Loss[];
}

/** Counts Unicode scalar values, not UTF-16 code units. */
export function codePointLength(text: string): number {
  let count = 0;
  for (let index = 0; index < text.length; ) {
    const code = text.codePointAt(index)!;
    index += code > 0xffff ? 2 : 1;
    count += 1;
  }
  return count;
}

/** Checks the fields that do not depend on response content. */
export function validateWebCitation(citation: WebCitation): void {
  if (!Number.isInteger(citation.blockIndex) || citation.blockIndex < 0)
    throw new OxaError(
      "ir-invariant",
      "ir: web citation block index must be non-negative",
    );
  if (typeof citation.url !== "string" || citation.url === "")
    throw new OxaError("ir-invariant", "ir: web citation URL cannot be empty");
  if (
    !Number.isInteger(citation.startIndex) ||
    !Number.isInteger(citation.endIndex) ||
    citation.startIndex < 0 ||
    citation.endIndex <= citation.startIndex
  )
    throw new OxaError(
      "ir-invariant",
      "ir: web citation range must satisfy 0 <= start < end",
    );
}

/** Validates a companion against the response content (spec/01 §4.3). A
 * malformed companion is a structural error. */
export function validateWebCitations(
  blocks: readonly Block[],
  citations: readonly WebCitation[],
): void {
  for (const citation of citations) {
    validateWebCitation(citation);
    if (citation.blockIndex >= blocks.length)
      throw new OxaError(
        "ir-invariant",
        `ir: web citation block index ${citation.blockIndex} is out of range`,
      );
    const block = blocks[citation.blockIndex]!;
    if (block.type !== "text")
      throw new OxaError(
        "ir-invariant",
        `ir: web citation block ${citation.blockIndex} is not a text block`,
      );
    if (citation.endIndex > codePointLength(block.text))
      throw new OxaError(
        "ir-invariant",
        "ir: web citation range is out of bounds",
      );
  }
}
