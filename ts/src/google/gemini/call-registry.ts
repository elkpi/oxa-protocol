import { OxaError } from "../../error.js";

interface Call {
  readonly id: string;
  readonly name: string;
  readonly nativeId: string | undefined;
  matched: boolean;
}

/** Tracks earlier function calls for functionResponse pairing (N-GM-9). */
export class CallRegistry {
  readonly #calls: Call[] = [];

  add(id: string, name: string, nativeId?: string): void {
    this.#calls.push({
      id,
      name,
      nativeId: nativeId || undefined,
      matched: false,
    });
  }

  /** Entries recorded so far; a failed stream batch truncates back. */
  get size(): number {
    return this.#calls.length;
  }

  /** Drops entries recorded after `size` (spec/20 §2.6 failed-batch rollback). */
  truncate(size: number): void {
    this.#calls.length = size;
  }

  resolve(id: string | undefined, name: string): string {
    if (id !== undefined && id !== "") {
      const call = this.#calls.find(
        (entry) => entry.nativeId === id && !entry.matched,
      );
      if (call !== undefined) {
        if (call.name !== name)
          throw new OxaError(
            "type-violation",
            `gemini: functionResponse name ${JSON.stringify(name)} conflicts with call ${JSON.stringify(id)}`,
          );
        call.matched = true;
        return call.id;
      }
      const unnamed = this.#calls.find(
        (entry) =>
          entry.nativeId === undefined && entry.name === name && !entry.matched,
      );
      if (unnamed !== undefined) {
        unnamed.matched = true;
        return unnamed.id;
      }
      throw new OxaError(
        "type-violation",
        `gemini: functionResponse id ${JSON.stringify(id)} has no matching call`,
      );
    }
    const call = this.#calls.find(
      (entry) => entry.name === name && !entry.matched,
    );
    if (call === undefined)
      throw new OxaError(
        "type-violation",
        `gemini: functionResponse name ${JSON.stringify(name)} has no matching call`,
      );
    call.matched = true;
    return call.id;
  }
}
