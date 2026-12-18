import {
  CARRIER,
  FLAT,
  OBSERVED_TURN,
  TURN_TYPES,
  type FieldKind,
} from "./fields.generated.js";

export { CARRIER };

export type Classification = "declared" | "observed" | "unknown";
export type TurnKind = FieldKind | "any";

/** 内层已声明键及其声明类型。 */
export interface TurnField {
  readonly key: string;
  readonly kind: TurnKind;
}

/** 本次发布内置的 Codex 字段清单（spec/23）；三个集合按键名升序。 */
export interface FieldCatalog {
  readonly declaredFlat: readonly string[];
  readonly declaredTurn: readonly TurnField[];
  readonly observedTurn: readonly string[];
}

/** 内层键的分类结果；kind 只在 declared 时存在。 */
export interface TurnClassification {
  readonly classification: Classification;
  readonly kind: TurnKind | undefined;
  readonly listed: boolean;
}

/** 外层键的分类结果；外层没有 observed 分类。 */
export interface FlatClassification {
  readonly classification: "declared" | "unknown";
  readonly listed: boolean;
}

/** spec/23，max_fields 可调高到硬上限，其余本地预算只能收紧。 */
export interface Options {
  include_ui_locale?: boolean;
  max_request_bytes?: number;
  max_turn_bytes?: number;
  max_keys?: number;
  max_depth?: number;
  max_fields?: number;
}
export interface Field {
  path: string[];
  classification: "declared" | "observed" | "unknown";
  type: FieldKind;
}
type Kind = FieldKind;
type Code =
  | "invalid_json"
  | "duplicate_key"
  | "type_mismatch"
  | "depth_limit"
  | "byte_limit"
  | "key_limit"
  | "field_limit";
export interface Report {
  source: "request" | "turn";
  status: "absent" | "parsed" | "malformed" | "limit_exceeded";
  fields: Field[];
  code?: Code;
  ui_locale?: string;
}

class Failure {
  constructor(readonly code: Code) {}
}
interface Budgets {
  include_ui_locale: boolean;
  max_request_bytes: number;
  max_turn_bytes: number;
  max_keys: number;
  max_depth: number;
  max_fields: number;
}
interface Member {
  key: string;
  kind: Kind;
  start: number;
  end: number;
  /** 值为字符串时，解码后的 UTF-8 字节数。 */
  size: number;
}

function limit(n: number | undefined, max: number): number {
  return n !== undefined && Number.isSafeInteger(n) && n > 0 && n < max
    ? n
    : max;
}
/** 报告字段数预算：默认 1,024，可调高到硬上限 1,048,576（spec/23）。 */
function fieldLimit(n: number | undefined): number {
  if (n === undefined || !Number.isSafeInteger(n) || n <= 0) return 1024;
  return n > 1 << 20 ? 1 << 20 : n;
}
/** 只读取调用方对象自身的选项，避免原型链影响隐私或预算。 */
function budgets(options: Options): Budgets {
  const own = (key: keyof Options): number | boolean | undefined =>
    Object.hasOwn(options, key)
      ? (options[key] as number | boolean | undefined)
      : undefined;
  const integer = (key: keyof Options): number | undefined => {
    if (!Object.hasOwn(options, key)) return undefined;
    const value = options[key];
    if (typeof value !== "number" || !Number.isSafeInteger(value)) {
      throw new TypeError(`${key} must be a safe integer`);
    }
    return value;
  };
  return {
    include_ui_locale: own("include_ui_locale") === true,
    max_request_bytes: limit(integer("max_request_bytes"), 32 << 20),
    max_turn_bytes: limit(integer("max_turn_bytes"), 1 << 20),
    max_keys: limit(integer("max_keys"), 1 << 20),
    max_depth: limit(integer("max_depth"), 128),
    max_fields: fieldLimit(integer("max_fields")),
  };
}
/** UTF-8 字节数，不分配编码缓冲区。 */
function utf8Length(text: string): number {
  let bytes = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i);
    if (c < 0x80) bytes += 1;
    else if (c < 0x800) bytes += 2;
    else if (c >= 0xd800 && c <= 0xdbff) {
      const next = text.charCodeAt(i + 1);
      // 孤立代理码点由输入校验拒绝；预算比较前按 3 字节计（spec/23）。
      if (next >= 0xdc00 && next <= 0xdfff) {
        bytes += 4;
        i++;
      } else bytes += 3;
    } else bytes += 3;
  }
  return bytes;
}
/** 拒绝原始输入里未配对的代理码点。 */
function assertWellFormedUtf16(text: string): void {
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i);
    if (c >= 0xd800 && c <= 0xdbff) {
      const next = text.charCodeAt(i + 1);
      if (!(next >= 0xdc00 && next <= 0xdfff))
        throw new Failure("invalid_json");
      i++;
    } else if (c >= 0xdc00 && c <= 0xdfff) throw new Failure("invalid_json");
  }
}

/** JSON 标准转义字符；用 switch 而不是对象查表，避免原型链影响合法性。 */
function unescapeChar(e: string): string | undefined {
  switch (e) {
    case '"':
      return '"';
    case "\\":
      return "\\";
    case "/":
      return "/";
    case "b":
      return "\b";
    case "f":
      return "\f";
    case "n":
      return "\n";
    case "r":
      return "\r";
    case "t":
      return "\t";
    default:
      return undefined;
  }
}

const CODE_UNIT_CHUNK = 8192;
let chunkUnits: number[] | undefined;

/** 按码元分块重建成与输入不共享存储的字符串。
 *
 * 字符串切片会共享整份请求文本的存储：报告被调用方长期持有时，请求正文
 * 也无法回收。逐字符拼接又会按字符数放大分配。这里把码元写入可复用的
 * 块再整体生成字符串，分配量与结果长度成正比，密集转义同样线性。 */
class Units {
  // Array.from 生成无空洞的数组：整块展开调用时不再复制参数列表。
  private readonly units = (chunkUnits ??= Array.from(
    { length: CODE_UNIT_CHUNK },
    () => 0,
  ));
  private count = 0;
  private readonly parts: string[] = [];
  push(unit: number): void {
    this.units[this.count++] = unit;
    if (this.count === CODE_UNIT_CHUNK) {
      this.parts.push(String.fromCharCode(...this.units));
      this.count = 0;
    }
  }
  finish(): string {
    if (this.count > 0) {
      // 最后一块不足时才复制一次；整块直接展开，不再复制参数列表。
      this.parts.push(String.fromCharCode(...this.units.slice(0, this.count)));
      this.count = 0;
    }
    const [first] = this.parts;
    return this.parts.length === 1 ? (first ?? "") : this.parts.join("");
  }
}

/** 只读结构扫描：校验 JSON 语法和各层重复键，并暴露直接成员的位置。
 * 不构建完整的 JS 对象树，因此大请求不会按值数量放大内存。
 * 与 go/openai/codex/inspect.go、cpp/src/openai/codex.cpp 的 Scanner 同构，修改时同步（共享语料校验行为）。 */
class Scanner {
  pos = 0;
  truncated = false;
  /** 最近一个字符串值解码后的 UTF-8 字节数。 */
  private size = 0;
  constructor(
    private readonly s: string,
    private readonly collectCap: number = Infinity,
    private readonly wantKey?: string,
  ) {}
  /** 解码已校验的字符串字面量；结果不引用输入文本。 */
  static decode(text: string, start: number): string {
    const scanner = new Scanner(text);
    scanner.pos = start;
    return scanner.string(true);
  }
  private fail(): never {
    throw new Failure("invalid_json");
  }
  private at(): string | undefined {
    return this.s[this.pos];
  }
  skipWs(): void {
    for (;;) {
      const c = this.s.charCodeAt(this.pos);
      if (c === 0x20 || c === 0x0a || c === 0x0d || c === 0x09) this.pos++;
      else return;
    }
  }
  /** 解析一个值并递归校验；返回其 JSON 种类。 */
  value(open: number): Kind {
    this.skipWs();
    const c = this.at();
    if (c === "{") {
      this.object(open, false);
      return "object";
    }
    if (c === "[") {
      this.array(open);
      return "array";
    }
    if (c === '"') {
      this.string(false);
      return "string";
    }
    if (c === "t") {
      this.literal("true");
      return "boolean";
    }
    if (c === "f") {
      this.literal("false");
      return "boolean";
    }
    if (c === "n") {
      this.literal("null");
      return "null";
    }
    if (c === "-" || (c !== undefined && c >= "0" && c <= "9")) {
      this.number();
      return "number";
    }
    return this.fail();
  }
  /** 解析对象；collect 时返回直接成员（源顺序、含值区间）。 */
  object(open: number, collect: boolean): Member[] | undefined {
    this.pos++;
    this.skipWs();
    const members: Member[] | undefined = collect ? [] : undefined;
    if (this.at() === "}") {
      this.pos++;
      return members;
    }
    const seen = new Set<string>();
    for (;;) {
      this.skipWs();
      if (this.at() !== '"') this.fail();
      const key = this.string(true) as string;
      if (seen.has(key)) throw new Failure("duplicate_key");
      seen.add(key);
      this.skipWs();
      if (this.at() !== ":") this.fail();
      this.pos++;
      this.skipWs();
      const start = this.pos;
      const kind = this.value(open + 1);
      const end = this.pos;
      if (members && (this.wantKey === undefined || key === this.wantKey)) {
        if (members.length < this.collectCap)
          members.push({ key, kind, start, end, size: this.size });
        else this.truncated = true;
      }
      this.skipWs();
      const c = this.at();
      if (c === ",") {
        this.pos++;
        continue;
      }
      if (c === "}") {
        this.pos++;
        return members;
      }
      this.fail();
    }
  }
  private array(open: number): void {
    this.pos++;
    this.skipWs();
    if (this.at() === "]") {
      this.pos++;
      return;
    }
    for (;;) {
      this.value(open + 1);
      this.skipWs();
      const c = this.at();
      if (c === ",") {
        this.pos++;
        continue;
      }
      if (c === "]") {
        this.pos++;
        return;
      }
      this.fail();
    }
  }
  private hex4(): number {
    let v = 0;
    for (let k = 0; k < 4; k++) {
      const d = this.s.charCodeAt(this.pos);
      this.pos++;
      let n: number;
      if (d >= 0x30 && d <= 0x39) n = d - 0x30;
      else if (d >= 0x61 && d <= 0x66) n = d - 0x61 + 10;
      else if (d >= 0x41 && d <= 0x46) n = d - 0x41 + 10;
      else return this.fail();
      v = v * 16 + n;
    }
    return v;
  }
  /** 校验一个 JSON 字符串并记录解码后的字节数；decode 时返回独立的解码结果。 */
  private string(decode: boolean): string {
    this.pos++;
    const units = decode ? new Units() : undefined;
    let size = 0;
    for (;;) {
      const c = this.s.charCodeAt(this.pos);
      if (Number.isNaN(c)) this.fail();
      if (c === 0x22) {
        this.pos++;
        this.size = size;
        return decode ? (units as Units).finish() : "";
      }
      if (c < 0x20) this.fail();
      if (c !== 0x5c) {
        // 先写入当前码元，再处理代理对的低位，保持原始顺序。
        units?.push(c);
        let width = c < 0x80 ? 1 : c < 0x800 ? 2 : 3;
        if (c >= 0xd800 && c <= 0xdbff) {
          const next = this.s.charCodeAt(this.pos + 1);
          // 原始孤立代理码点由输入校验拒绝；这里按 3 字节计。
          if (next >= 0xdc00 && next <= 0xdfff) {
            units?.push(next);
            this.pos++;
            width = 4;
          }
        }
        size += width;
        this.pos++;
        continue;
      }
      this.pos++;
      const e = this.s[this.pos];
      if (e === undefined) this.fail();
      this.pos++;
      if (e !== "u") {
        const value = unescapeChar(e);
        if (value === undefined) this.fail();
        units?.push(value.charCodeAt(0));
        size += 1;
        continue;
      }
      let cp = this.hex4();
      if (cp >= 0xd800 && cp <= 0xdbff) {
        if (this.s[this.pos] !== "\\" || this.s[this.pos + 1] !== "u")
          this.fail();
        this.pos += 2;
        const lo = this.hex4();
        if (lo < 0xdc00 || lo > 0xdfff) this.fail();
        units?.push(cp);
        units?.push(lo);
        size += 4;
        continue;
      }
      if (cp >= 0xdc00 && cp <= 0xdfff) this.fail();
      units?.push(cp);
      size += cp < 0x80 ? 1 : cp < 0x800 ? 2 : 3;
    }
  }
  private literal(word: string): void {
    if (!this.s.startsWith(word, this.pos)) this.fail();
    this.pos += word.length;
  }
  private number(): void {
    const digit = (c: string | undefined): boolean =>
      c !== undefined && c >= "0" && c <= "9";
    if (this.at() === "-") this.pos++;
    if (this.at() === "0") this.pos++;
    else {
      if (!digit(this.at())) this.fail();
      while (digit(this.at())) this.pos++;
    }
    if (this.at() === ".") {
      this.pos++;
      if (!digit(this.at())) this.fail();
      while (digit(this.at())) this.pos++;
    }
    if (this.at() === "e" || this.at() === "E") {
      this.pos++;
      if (this.at() === "+" || this.at() === "-") this.pos++;
      if (!digit(this.at())) this.fail();
      while (digit(this.at())) this.pos++;
    }
  }
  /** 校验整份文档并要求根为对象；返回源顺序的直接成员。 */
  openDocument(): Member[] {
    this.skipWs();
    if (this.pos >= this.s.length) throw new Failure("invalid_json");
    if (this.at() !== "{") {
      this.value(0);
      this.skipWs();
      if (this.pos !== this.s.length) throw new Failure("invalid_json");
      throw new Failure("type_mismatch");
    }
    const members = this.object(0, true) ?? [];
    this.skipWs();
    if (this.pos !== this.s.length) throw new Failure("invalid_json");
    return members;
  }
}

/** 语法无关的预算扫描：深度、键数按首个超限返回，先于语法与重复键（spec/23）。 */
function preflight(text: string, maxDepth: number, maxKeys: number): void {
  let quoted = false,
    depth = 0,
    keys = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted && c === "\\") {
      i++;
      continue;
    }
    if (c === '"') quoted = !quoted;
    else if (!quoted) {
      if (c === "{" || c === "[") {
        if (++depth > maxDepth) throw new Failure("depth_limit");
      } else if (c === "}" || c === "]") {
        if (depth > 0) depth--;
      } else if (c === ":" && ++keys > maxKeys) throw new Failure("key_limit");
    }
  }
}

/** 扫描一份对象文本，返回按源顺序排列的直接成员；超过收集上限时只校验不保留。 */
function scanObject(
  text: string,
  maxDepth: number,
  maxKeys: number,
  collectCap: number = Infinity,
  wantKey?: string,
): { members: Member[]; truncated: boolean } {
  preflight(text, maxDepth, maxKeys);
  const scanner = new Scanner(text, collectCap, wantKey);
  const members = scanner.openDocument();
  return { members, truncated: scanner.truncated };
}

/** 追加字段并执行跨层累计的字段数预算（spec/23）。 */
function pushField(report: Report, b: Budgets, field: Field): void {
  if (report.fields.length + 1 > b.max_fields) throw new Failure("field_limit");
  report.fields.push(field);
}

function turnMembers(
  text: string,
  b: Budgets,
  report: Report,
  metaPath: string[],
): void {
  if (utf8Length(text) > b.max_turn_bytes) throw new Failure("byte_limit");
  const remaining = Math.max(0, b.max_fields - report.fields.length);
  const scanned = scanObject(text, b.max_depth, b.max_keys, remaining);
  if (scanned.truncated) throw new Failure("field_limit");
  for (const m of scanned.members) {
    const expected = TURN_TYPES.get(m.key);
    if (expected && expected !== "any" && expected !== m.kind)
      throw new Failure("type_mismatch");
    const classification = expected
      ? "declared"
      : OBSERVED_TURN.has(m.key)
        ? "observed"
        : "unknown";
    pushField(report, b, {
      path: [...metaPath, m.key],
      classification,
      type: m.kind,
    });
    if (m.key === "ui_locale" && b.include_ui_locale && m.kind === "string")
      report.ui_locale = Scanner.decode(text, m.start);
  }
}

function inspect(
  raw: string,
  source: Report["source"],
  options: Options,
): Report {
  const b = budgets(options);
  const report: Report = { source, status: "parsed", fields: [] };
  try {
    if (source === "turn") {
      if (utf8Length(raw) > b.max_turn_bytes) throw new Failure("byte_limit");
    } else if (utf8Length(raw) > b.max_request_bytes) {
      throw new Failure("byte_limit");
    }
    assertWellFormedUtf16(raw);
    if (source === "turn") {
      turnMembers(raw, b, report, ["client_metadata", CARRIER]);
      return report;
    }
    // 根对象只保留 client_metadata 成员，其余顶层成员只校验、不留存。
    const root = scanObject(
      raw,
      b.max_depth,
      b.max_keys,
      Infinity,
      "client_metadata",
    ).members;
    const meta = root.find((m) => m.key === "client_metadata");
    if (!meta) return { source, status: "absent", fields: [] };
    if (meta.kind !== "object") throw new Failure("type_mismatch");
    const metaText = raw.slice(meta.start, meta.end);
    const metaScan = scanObject(
      metaText,
      b.max_depth,
      b.max_keys,
      Math.max(0, b.max_fields - report.fields.length),
    );
    if (metaScan.truncated) throw new Failure("field_limit");
    for (const m of metaScan.members) {
      if (m.kind !== "string") throw new Failure("type_mismatch");
      pushField(report, b, {
        path: ["client_metadata", m.key],
        classification: FLAT.has(m.key) ? "declared" : "unknown",
        type: "string",
      });
      if (m.key === CARRIER) {
        // 内层字节预算先于载体解码（spec/23）：超限时不构造解码副本。
        if (m.size > b.max_turn_bytes) throw new Failure("byte_limit");
        const turnText = Scanner.decode(metaText, m.start);
        turnMembers(turnText, b, report, ["client_metadata", CARRIER]);
      }
    }
    return report;
  } catch (error) {
    if (!(error instanceof Failure)) throw error;
    return {
      source,
      status: error.code.endsWith("_limit") ? "limit_exceeded" : "malformed",
      fields: [],
      code: error.code,
    };
  }
}

/** 只读检查请求，不验证 model 或 input，不负责准入。 */
export function inspectRequest(raw: string, options: Options = {}): Report {
  return inspect(raw, "request", options);
}
/** 直接检查 turn JSON 文本，例如调用方提供的兼容头值。 */
export function inspectTurn(raw: string, options: Options = {}): Report {
  return inspect(raw, "turn", options);
}

function compareKeys(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

/** 返回本次发布内置的字段清单值拷贝；每次调用返回新的数组与对象。 */
export function catalog(): FieldCatalog {
  const declaredTurn: TurnField[] = Array.from(TURN_TYPES, ([key, kind]) => ({
    key,
    kind,
  }));
  declaredTurn.sort((a, b) => compareKeys(a.key, b.key));
  return {
    declaredFlat: Array.from(FLAT).sort(compareKeys),
    declaredTurn,
    observedTurn: Array.from(OBSERVED_TURN).sort(compareKeys),
  };
}

/** 按清单对内层 turn 键分类；不读取载荷，不做类型匹配，键名区分大小写。 */
export function classifyTurnKey(key: string): TurnClassification {
  const kind = TURN_TYPES.get(key);
  if (kind !== undefined)
    return { classification: "declared", kind, listed: true };
  if (OBSERVED_TURN.has(key))
    return { classification: "observed", kind: undefined, listed: true };
  return { classification: "unknown", kind: undefined, listed: false };
}

/** 按清单对外层 client_metadata 键分类；外层没有观测分类。 */
export function classifyFlatKey(key: string): FlatClassification {
  if (FLAT.has(key)) return { classification: "declared", listed: true };
  return { classification: "unknown", listed: false };
}
