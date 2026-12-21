import { OxaError } from "../../error.js";
import type { Loss } from "../../loss.js";
import type { WebCitation } from "../../ir/index.js";
import {
  isJsonArray,
  isJsonNumber,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";

const groundingSupportRangeDetail =
  "Gemini grounding support segment has no verifiable text range";
const groundingChunkIndexDetail =
  "Gemini grounding chunk index is out of range";
const groundingChunkDetail =
  "Gemini grounding chunk is not a verifiable web citation";
const citationSourceURIDetail =
  "Gemini citation source has no verifiable web URI";
const citationSourceRangeDetail =
  "Gemini citation source has no verifiable text range";

export interface PendingCitationMetadata {
  readonly grounding: JsonValue | undefined;
  readonly citation: JsonValue | undefined;
}

export interface CitationPart {
  readonly blockIndex: number;
  readonly text: string;
  readonly isText: boolean;
}

interface PendingWebCitation {
  readonly partIndex: number;
  readonly blockIndex: number;
  readonly url: string;
  readonly title: string;
  readonly startByte: number;
  readonly endByte: number;
}

interface CitationChunk {
  usable: boolean;
  url: string;
  title: string;
}

interface CitationSupport {
  readonly path: string;
  hasSegment: boolean;
  partIndex: number;
  hasStart: boolean;
  hasEnd: boolean;
  start: number;
  end: number;
  hasText: boolean;
  text: string;
  indices: number[];
}

interface CitationSource {
  readonly path: string;
  uri: string;
  hasURI: boolean;
  title: string;
  hasTitle: boolean;
  hasStart: boolean;
  hasEnd: boolean;
  start: number;
  end: number;
}

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();

function structural(message: string): never {
  throw new OxaError("type-violation", `gemini: ${message}`);
}

function citationObject(
  value: JsonValue | undefined,
  what: string,
): JsonObject {
  if (
    value === undefined ||
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    structural(`${what} must be an object`);
  return value;
}

function citationArray(
  value: JsonValue | undefined,
  what: string,
): readonly JsonValue[] {
  if (!isJsonArray(value)) structural(`${what} must be an array`);
  return value;
}

function citationString(value: JsonValue | undefined, what: string): string {
  if (typeof value !== "string") structural(`${what} must be a string`);
  return value;
}

function citationInt(value: JsonValue | undefined, what: string): number {
  // N-GM-63: mapped integers are signed 64-bit JSON integers. Larger tokens
  // are structural errors like non-integers; in-range values that exceed the
  // bound text's byte length subsequently fail range verification.
  if (!isJsonNumber(value) || !value.isInteger)
    structural(`${what} must be an integer`);
  const parsed = BigInt(value.token);
  if (parsed < -(1n << 63n) || parsed > (1n << 63n) - 1n)
    structural(`${what} must be an integer`);
  return Number(value.token);
}

function citationUnmappedField(path: string, field: string): Loss {
  return {
    path,
    field,
    reason: "unmapped-field",
    detail: `Gemini candidate field ${field} has no IR equivalent`,
  };
}

function parseCitationChunk(
  fields: JsonObject,
  path: string,
): { readonly chunk: CitationChunk; readonly losses: Loss[] } {
  const chunk: CitationChunk = { usable: false, url: "", title: "" };
  const losses: Loss[] = [];
  for (const key of Object.keys(fields).sort()) {
    if (key !== "web") {
      losses.push(citationUnmappedField(`${path}.${key}`, key));
      continue;
    }
    const web = citationObject(fields[key], `${path}.web`);
    let hasURI = false;
    let uri = "";
    let title = "";
    for (const webKey of Object.keys(web).sort()) {
      switch (webKey) {
        case "uri":
          uri = citationString(web[webKey], `${path}.web.uri`);
          hasURI = true;
          break;
        case "title":
          title = citationString(web[webKey], `${path}.web.title`);
          break;
        default:
          losses.push(citationUnmappedField(`${path}.web.${webKey}`, webKey));
      }
    }
    if (hasURI && uri !== "") {
      chunk.usable = true;
      chunk.url = uri;
      chunk.title = title;
    }
  }
  return { chunk, losses };
}

function parseCitationSupport(
  fields: JsonObject,
  path: string,
): { readonly support: CitationSupport; readonly losses: Loss[] } {
  const support: CitationSupport = {
    path,
    hasSegment: false,
    partIndex: 0,
    hasStart: false,
    hasEnd: false,
    start: 0,
    end: 0,
    hasText: false,
    text: "",
    indices: [],
  };
  const losses: Loss[] = [];
  for (const key of Object.keys(fields).sort()) {
    switch (key) {
      case "segment": {
        const segment = citationObject(fields[key], `${path}.segment`);
        support.hasSegment = true;
        for (const segmentKey of Object.keys(segment).sort()) {
          switch (segmentKey) {
            case "partIndex":
              support.partIndex = citationInt(
                segment[segmentKey],
                `${path}.segment.partIndex`,
              );
              break;
            case "startIndex":
              support.start = citationInt(
                segment[segmentKey],
                `${path}.segment.startIndex`,
              );
              support.hasStart = true;
              break;
            case "endIndex":
              support.end = citationInt(
                segment[segmentKey],
                `${path}.segment.endIndex`,
              );
              support.hasEnd = true;
              break;
            case "text":
              support.text = citationString(
                segment[segmentKey],
                `${path}.segment.text`,
              );
              support.hasText = true;
              break;
            default:
              losses.push(
                citationUnmappedField(
                  `${path}.segment.${segmentKey}`,
                  segmentKey,
                ),
              );
          }
        }
        break;
      }
      case "groundingChunkIndices": {
        const array = citationArray(
          fields[key],
          `${path}.groundingChunkIndices`,
        );
        for (const item of array)
          support.indices.push(
            citationInt(item, `${path}.groundingChunkIndices`),
          );
        break;
      }
      default:
        losses.push(citationUnmappedField(`${path}.${key}`, key));
    }
  }
  return { support, losses };
}

function parseCitationSource(
  fields: JsonObject,
  path: string,
): { readonly source: CitationSource; readonly losses: Loss[] } {
  const source: CitationSource = {
    path,
    uri: "",
    hasURI: false,
    title: "",
    hasTitle: false,
    hasStart: false,
    hasEnd: false,
    start: 0,
    end: 0,
  };
  const losses: Loss[] = [];
  for (const key of Object.keys(fields).sort()) {
    switch (key) {
      case "uri":
        source.uri = citationString(fields[key], `${path}.uri`);
        source.hasURI = true;
        break;
      case "title":
        source.title = citationString(fields[key], `${path}.title`);
        source.hasTitle = true;
        break;
      case "startIndex":
        source.start = citationInt(fields[key], `${path}.startIndex`);
        source.hasStart = true;
        break;
      case "endIndex":
        source.end = citationInt(fields[key], `${path}.endIndex`);
        source.hasEnd = true;
        break;
      default:
        losses.push(citationUnmappedField(`${path}.${key}`, key));
    }
  }
  return { source, losses };
}

function validUTF8Range(
  bytes: Uint8Array,
  start: number,
  end: number,
): boolean {
  if (start < 0 || end <= start || end > bytes.length) return false;
  if (start > 0 && (bytes[start]! & 0xc0) === 0x80) return false;
  if (end < bytes.length && (bytes[end]! & 0xc0) === 0x80) return false;
  return true;
}

function orderTypedLosses(losses: Loss[]): void {
  losses.sort((a, b) => {
    if (a.path !== b.path) return a.path < b.path ? -1 : 1;
    if (a.field !== b.field) return a.field < b.field ? -1 : 1;
    if (a.reason !== b.reason) return a.reason < b.reason ? -1 : 1;
    return 0;
  });
}

/** Applies spec/18 N-GM-63–N-GM-65 to the accumulated metadata documents. It
 * returns normalized citations and metadata losses. */
export function extractWebCitations(
  docs: readonly PendingCitationMetadata[],
  parts: readonly CitationPart[],
): { readonly citations: WebCitation[]; readonly losses: Loss[] } {
  const chunks: CitationChunk[] = [];
  const supports: CitationSupport[] = [];
  const sources: CitationSource[] = [];
  const losses: Loss[] = [];
  for (const doc of docs) {
    if (doc.grounding !== undefined) {
      const fields = citationObject(
        doc.grounding,
        "candidates[0].groundingMetadata",
      );
      for (const key of Object.keys(fields).sort()) {
        switch (key) {
          case "groundingChunks": {
            const array = citationArray(
              fields[key],
              "candidates[0].groundingMetadata.groundingChunks",
            );
            for (const item of array) {
              const path = `candidates[0].groundingMetadata.groundingChunks[${chunks.length}]`;
              const itemFields = citationObject(item, path);
              const parsed = parseCitationChunk(itemFields, path);
              losses.push(...parsed.losses);
              chunks.push(parsed.chunk);
            }
            break;
          }
          case "groundingSupports": {
            const array = citationArray(
              fields[key],
              "candidates[0].groundingMetadata.groundingSupports",
            );
            for (const item of array) {
              const path = `candidates[0].groundingMetadata.groundingSupports[${supports.length}]`;
              const itemFields = citationObject(item, path);
              const parsed = parseCitationSupport(itemFields, path);
              losses.push(...parsed.losses);
              supports.push(parsed.support);
            }
            break;
          }
          default:
            losses.push(
              citationUnmappedField(
                `candidates[0].groundingMetadata.${key}`,
                key,
              ),
            );
        }
      }
    }
    if (doc.citation !== undefined) {
      const fields = citationObject(
        doc.citation,
        "candidates[0].citationMetadata",
      );
      for (const key of Object.keys(fields).sort()) {
        if (key !== "citationSources") {
          losses.push(
            citationUnmappedField(`candidates[0].citationMetadata.${key}`, key),
          );
          continue;
        }
        const array = citationArray(
          fields[key],
          "candidates[0].citationMetadata.citationSources",
        );
        for (const item of array) {
          const path = `candidates[0].citationMetadata.citationSources[${sources.length}]`;
          const itemFields = citationObject(item, path);
          const parsed = parseCitationSource(itemFields, path);
          losses.push(...parsed.losses);
          sources.push(parsed.source);
        }
      }
    }
  }

  const textPartIndexes: number[] = [];
  const seenTextBlocks = new Set<number>();
  for (const [index, part] of parts.entries()) {
    if (part.isText && !seenTextBlocks.has(part.blockIndex)) {
      seenTextBlocks.add(part.blockIndex);
      textPartIndexes.push(index);
    }
  }
  const encodedParts = new Map<number, Uint8Array>();
  const bytesFor = (partIndex: number): Uint8Array => {
    let bytes = encodedParts.get(partIndex);
    if (bytes === undefined) {
      bytes = utf8Encoder.encode(parts[partIndex]!.text);
      encodedParts.set(partIndex, bytes);
    }
    return bytes;
  };
  const pendingCitations: PendingWebCitation[] = [];
  for (const support of supports) {
    if (support.indices.length === 0) continue;
    let valid =
      support.hasSegment &&
      support.hasStart &&
      support.hasEnd &&
      support.partIndex >= 0 &&
      support.partIndex < parts.length &&
      parts[support.partIndex]!.isText;
    if (valid) {
      const bytes = bytesFor(support.partIndex);
      valid = validUTF8Range(bytes, support.start, support.end);
      if (
        valid &&
        support.hasText &&
        utf8Decoder.decode(bytes.slice(support.start, support.end)) !==
          support.text
      )
        valid = false;
      if (valid) {
        const blockIndex = parts[support.partIndex]!.blockIndex;
        for (const [k, chunkIndex] of support.indices.entries()) {
          const path = `${support.path}.groundingChunkIndices[${k}]`;
          if (chunkIndex < 0 || chunkIndex >= chunks.length) {
            losses.push({
              path,
              field: "groundingChunkIndices",
              reason: "unsupported-semantic",
              detail: groundingChunkIndexDetail,
            });
            continue;
          }
          const chunk = chunks[chunkIndex]!;
          if (!chunk.usable) {
            losses.push({
              path,
              field: "groundingChunkIndices",
              reason: "unsupported-semantic",
              detail: groundingChunkDetail,
            });
            continue;
          }
          pendingCitations.push({
            partIndex: support.partIndex,
            blockIndex,
            url: chunk.url,
            title: chunk.title,
            startByte: support.start,
            endByte: support.end,
          });
        }
        continue;
      }
    }
    losses.push({
      path: support.path,
      field: "segment",
      reason: "unsupported-semantic",
      detail: groundingSupportRangeDetail,
    });
  }

  for (const source of sources) {
    if (!source.hasURI || source.uri === "") {
      losses.push({
        path: source.path,
        field: "uri",
        reason: "unsupported-semantic",
        detail: citationSourceURIDetail,
      });
      continue;
    }
    if (textPartIndexes.length !== 1) {
      losses.push({
        path: source.path,
        field: "startIndex",
        reason: "unsupported-semantic",
        detail: citationSourceRangeDetail,
      });
      continue;
    }
    const partIndex = textPartIndexes[0]!;
    const part = parts[partIndex]!;
    const bytes = bytesFor(partIndex);
    if (
      !source.hasStart ||
      !source.hasEnd ||
      !validUTF8Range(bytes, source.start, source.end)
    ) {
      losses.push({
        path: source.path,
        field: "startIndex",
        reason: "unsupported-semantic",
        detail: citationSourceRangeDetail,
      });
      continue;
    }
    pendingCitations.push({
      partIndex,
      blockIndex: part.blockIndex,
      url: source.uri,
      title: source.hasTitle ? source.title : "",
      startByte: source.start,
      endByte: source.end,
    });
  }

  const offsetsByPart = new Map<number, Set<number>>();
  for (const pending of pendingCitations) {
    let offsets = offsetsByPart.get(pending.partIndex);
    if (offsets === undefined) {
      offsets = new Set<number>();
      offsetsByPart.set(pending.partIndex, offsets);
    }
    offsets.add(pending.startByte);
    offsets.add(pending.endByte);
  }
  const scalarsByPart = new Map<number, Map<number, number>>();
  for (const [partIndex, offsets] of offsetsByPart) {
    const bytes = bytesFor(partIndex);
    const scalars = new Map<number, number>();
    let scalar = 0;
    let pos = 0;
    for (const offset of [...offsets].sort((a, b) => a - b)) {
      for (let index = pos; index < offset; index++)
        if ((bytes[index]! & 0xc0) !== 0x80) scalar += 1;
      scalars.set(offset, scalar);
      pos = offset;
    }
    scalarsByPart.set(partIndex, scalars);
  }
  const citations: WebCitation[] = pendingCitations.map((pending) => {
    const scalars = scalarsByPart.get(pending.partIndex)!;
    return {
      blockIndex: pending.blockIndex,
      url: pending.url,
      title: pending.title,
      startIndex: scalars.get(pending.startByte)!,
      endIndex: scalars.get(pending.endByte)!,
    };
  });
  orderTypedLosses(losses);
  return { citations, losses };
}
