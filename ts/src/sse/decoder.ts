import { OxaError } from "../error.js";

export interface SseEvent {
  readonly data: string;
  readonly event?: string;
}

const utf8 = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

/** Incrementally frames opaque SSE event/data records from bytes. */
export class SseDecoder {
  #buffer: Uint8Array<ArrayBufferLike> = new Uint8Array(0);
  #start = 0;
  #end = 0;
  #data: string[] = [];
  #event = "";
  #haveFields = false;

  feed(chunk: Uint8Array): readonly SseEvent[] {
    this.#append(chunk);
    const output: SseEvent[] = [];
    const view = this.#buffer.subarray(0, this.#end);
    let scan = this.#start;
    for (;;) {
      const newline = view.indexOf(10, scan);
      if (newline === -1) break;
      let end = newline;
      if (end > scan && view[end - 1] === 13) end -= 1;
      const event = this.#line(view.subarray(scan, end));
      if (event !== undefined) output.push(event);
      scan = newline + 1;
    }
    this.#start = scan;
    if (this.#start === this.#end) {
      this.#start = 0;
      this.#end = 0;
    }
    return output;
  }

  flush(): readonly SseEvent[] {
    const output: SseEvent[] = [];
    if (this.#end > this.#start) {
      let end = this.#end;
      if (this.#buffer[end - 1] === 13) end -= 1;
      const event = this.#line(this.#buffer.subarray(this.#start, end));
      if (event !== undefined) output.push(event);
      this.#start = 0;
      this.#end = 0;
    }
    const event = this.#dispatch();
    if (event !== undefined) output.push(event);
    return output;
  }

  #append(chunk: Uint8Array): void {
    if (chunk.length === 0) return;
    if (this.#end + chunk.length > this.#buffer.length) {
      const pending = this.#end - this.#start;
      const needed = pending + chunk.length;
      if (needed <= this.#buffer.length) {
        this.#buffer.copyWithin(0, this.#start, this.#end);
      } else {
        let capacity = Math.max(64, this.#buffer.length * 2);
        while (capacity < needed) capacity *= 2;
        const grown = new Uint8Array(capacity);
        grown.set(this.#buffer.subarray(this.#start, this.#end));
        this.#buffer = grown;
      }
      this.#start = 0;
      this.#end = pending;
    }
    this.#buffer.set(chunk, this.#end);
    this.#end += chunk.length;
  }

  #line(bytes: Uint8Array): SseEvent | undefined {
    const line = decode(bytes);
    if (line === "") return this.#dispatch();
    if (line.startsWith(":")) return undefined;
    const separator = line.indexOf(":");
    const field = separator === -1 ? line : line.slice(0, separator);
    let value = separator === -1 ? "" : line.slice(separator + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    if (field === "data") {
      this.#haveFields = true;
      this.#data.push(value);
    } else if (field === "event") {
      this.#haveFields = true;
      this.#event = value;
    }
    return undefined;
  }

  #dispatch(): SseEvent | undefined {
    if (!this.#haveFields) return undefined;
    const result: SseEvent = {
      data: this.#data.join("\n"),
      ...(this.#event === "" ? {} : { event: this.#event }),
    };
    this.#data = [];
    this.#event = "";
    this.#haveFields = false;
    return result;
  }
}

function decode(bytes: Uint8Array): string {
  try {
    return utf8.decode(bytes);
  } catch {
    throw new OxaError("invalid-json", "invalid UTF-8 in SSE field line");
  }
}
