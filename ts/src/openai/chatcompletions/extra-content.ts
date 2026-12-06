/** Classifies the opaque `extra_content` vendor extension (spec/10 N-CC-18).
 *
 * Returns the mapped Gemini thought signature (if any) and whether the present
 * value is an unrecognized shape that must be reported as one `unmapped-field`
 * loss: a non-object wrapper, non-object `google`, or a null / non-string
 * `thought_signature`. Only exact lowercase keys are recognized; unknown
 * sibling keys are left to the raw JSON audit, and an empty signature counts
 * as absent.
 *
 * Shared by the streaming and non-streaming Chat Completions decoders so the
 * classification rule lives in exactly one place.
 */
import { isJsonNumber } from "../../json/types.js";

export interface ExtraContentClassification {
  readonly signature?: string;
  readonly invalid: boolean;
}

export function classifyExtraContentValue(
  extra: unknown,
): ExtraContentClassification {
  if (extra === undefined) return { invalid: false };
  if (
    extra === null ||
    typeof extra !== "object" ||
    Array.isArray(extra) ||
    isJsonNumber(extra)
  )
    return { invalid: true };
  const google = (extra as Record<string, unknown>).google;
  if (google === undefined) return { invalid: false };
  if (
    google === null ||
    typeof google !== "object" ||
    Array.isArray(google) ||
    isJsonNumber(google)
  )
    return { invalid: true };
  const sigRaw = (google as Record<string, unknown>).thought_signature;
  if (sigRaw === undefined) return { invalid: false };
  if (typeof sigRaw !== "string") return { invalid: true };
  if (sigRaw === "") return { invalid: false };
  return { signature: sigRaw, invalid: false };
}
