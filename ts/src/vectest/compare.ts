import {
  isJsonArray,
  isJsonNumber,
  type JsonObject,
  type JsonValue,
} from "../json/index.js";
import type { Loss } from "../loss.js";

/** Returns a path-specific difference, or undefined when values match. */
export function compareJson(
  expected: JsonValue,
  actual: JsonValue,
): string | undefined {
  return compareValue(expected, actual, "$");
}

/** Compares losses as sets keyed by path, field, and reason. */
export function compareLosses(
  expected: readonly Loss[],
  actual: readonly Loss[],
): string | undefined {
  const expectedKeys = expected.map(lossKey).sort();
  const actualKeys = actual.map(lossKey).sort();
  if (expectedKeys.length !== actualKeys.length)
    return `loss count differs: expected ${expectedKeys.length}, got ${actualKeys.length}`;
  for (let index = 0; index < expectedKeys.length; index += 1) {
    if (expectedKeys[index] !== actualKeys[index])
      return `loss differs: expected ${expectedKeys[index]}, got ${actualKeys[index]}`;
  }
  return undefined;
}

function compareValue(
  expected: JsonValue,
  actual: JsonValue,
  path: string,
): string | undefined {
  if (isJsonNumber(expected) || isJsonNumber(actual)) {
    if (!isJsonNumber(expected) || !isJsonNumber(actual))
      return `${path}: value kind differs`;
    if (expected.isInteger !== actual.isInteger)
      return `${path}: integer fidelity differs`;
    if (expected.isInteger)
      return BigInt(expected.token) === BigInt(actual.token)
        ? undefined
        : `${path}: integer differs`;
    return decimalIdentity(expected.token) === decimalIdentity(actual.token)
      ? undefined
      : `${path}: decimal differs`;
  }
  if (
    expected === null ||
    actual === null ||
    typeof expected !== "object" ||
    typeof actual !== "object"
  )
    return Object.is(expected, actual) ? undefined : `${path}: value differs`;
  if (isJsonArray(expected) || isJsonArray(actual)) {
    if (!isJsonArray(expected) || !isJsonArray(actual))
      return `${path}: value kind differs`;
    if (expected.length !== actual.length)
      return `${path}: array length differs`;
    for (let index = 0; index < expected.length; index += 1) {
      const difference = compareValue(
        expected[index]!,
        actual[index]!,
        `${path}[${index}]`,
      );
      if (difference !== undefined) return difference;
    }
    return undefined;
  }
  return compareObject(expected, actual, path);
}

function compareObject(
  expected: JsonObject,
  actual: JsonObject,
  path: string,
): string | undefined {
  const expectedKeys = Object.keys(expected).sort();
  const actualKeys = Object.keys(actual).sort();
  if (expectedKeys.length !== actualKeys.length)
    return `${path}: object key count differs`;
  for (let index = 0; index < expectedKeys.length; index += 1) {
    const key = expectedKeys[index]!;
    if (key !== actualKeys[index]) return `${path}: object keys differ`;
    const difference =
      key === "specVersion"
        ? compareSpecVersion(expected[key]!, actual[key]!, `${path}.${key}`)
        : compareValue(expected[key]!, actual[key]!, `${path}.${key}`);
    if (difference !== undefined) return difference;
  }
  return undefined;
}

/**
 * Transitional equivalence for legacy vectors while dual-read encoders emit
 * the current IR version. Semantic shapes are compared separately.
 */
function compareSpecVersion(
  expected: JsonValue,
  actual: JsonValue,
  path: string,
): string | undefined {
  if (
    ["0.1.0", "0.2.0", "0.3.0"].includes(expected as string) &&
    ["0.1.0", "0.2.0", "0.3.0"].includes(actual as string)
  )
    return undefined;
  return compareValue(expected, actual, path);
}

// Largest exponent magnitude the decimal-identity normalization accepts:
// 10^18 - 1, matching the Rust and C++ harnesses and a default Python decimal
// context. Beyond it the token is rejected rather than compared through a
// rounded double.
const MAX_EXPONENT_MAGNITUDE = 999_999_999_999_999_999n;

function decimalIdentity(token: string): string {
  const match = /^(-?)([0-9]+)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$/.exec(
    token,
  );
  if (match === null) throw new Error(`invalid JSON number token ${token}`);
  const sign = match[1] === "-" ? "-" : "+";
  const integer = match[2]!;
  const fraction = match[3] ?? "";
  // Zero equals any spelling of zero, however large the exponent: every digit
  // of the mantissa is a leading zero, so strip first and check before the
  // exponent bound (matching C++ and the normative rule 2 in vectors/README.md).
  const digits = (integer + fraction).replace(/^0+/, "");
  if (digits === "") return "+0e0";
  // The exponent is exact: Number.parseInt would round values beyond 2^53 and
  // silently equate two different numbers (1e9007199254740993 and
  // 1e9007199254740992). BigInt keeps every digit, and rejects magnitudes the
  // Rust/C++ harnesses also reject.
  const exponentText = match[4] ?? "0";
  const exponentMagnitude = BigInt(exponentText.replace(/^[+-]/, ""));
  if (exponentMagnitude > MAX_EXPONENT_MAGNITUDE)
    throw new Error(`invalid JSON number token ${token}`);
  const exponent = exponentText.startsWith("-")
    ? -exponentMagnitude
    : exponentMagnitude;
  let scale = BigInt(fraction.length) - exponent;
  let significant = digits;
  while (significant.endsWith("0")) {
    significant = significant.slice(0, -1);
    scale -= 1n;
  }
  return `${sign}${significant}e${scale}`;
}

function lossKey(loss: Loss): string {
  return `${loss.path}\u0000${loss.field}\u0000${loss.reason}`;
}
