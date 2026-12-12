/** Why a valid source value could not be represented exactly. */
export type LossReason =
  | "unmapped-field"
  | "unmapped-standard-field"
  | "unmapped-value"
  | "unsupported-semantic"
  | "degraded";

/** An ordered record of a semantic conversion gap. */
export interface Loss {
  readonly path: string;
  readonly field: string;
  readonly reason: LossReason;
  readonly detail?: string;
}

/** Successful conversion output and all encountered semantic losses. */
export interface ConversionResult<T> {
  readonly value: T;
  readonly losses: readonly Loss[];
}

/** Strict-schema conversion output (spec/23 N-SC-2): a refused conversion
 * has no value and carries only its refusal losses. */
export interface StrictConversionResult<T> {
  readonly value: T | null;
  readonly losses: readonly Loss[];
}
