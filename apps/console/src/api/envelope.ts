export type TruthLevel = "exact" | "derived" | "partial" | "fallback";

export type FreshnessState = "fresh" | "stale" | "building" | "unavailable";

export type RuntimeProfile =
  | "local_lightweight"
  | "local_authoritative"
  | "local_full_stack"
  | "production"
  | "demo_fixture";

export interface EshuFreshness {
  readonly detail?: string;
  readonly state: FreshnessState;
}

export interface EshuTruth {
  readonly basis?: string;
  readonly capability: string;
  readonly freshness: EshuFreshness;
  readonly level: TruthLevel;
  readonly profile: RuntimeProfile;
  readonly reason?: string;
}

export interface EshuError {
  readonly code: string;
  readonly message: string;
  readonly capability?: string;
  readonly profiles?: {
    readonly current?: string;
    readonly required?: string;
  };
  // details is the open per-verdict map the API attaches to a structured
  // error (for example requested_ref and indexed_ref on ref_not_indexed, or
  // candidates on ambiguous). Values are unvalidated wire data: read them
  // through a narrowing helper, never render them directly.
  readonly details?: Readonly<Record<string, unknown>>;
}

export interface EshuEnvelope<TData> {
  readonly data: TData | null;
  readonly error: EshuError | null;
  readonly truth: EshuTruth | null;
}

export interface UnwrappedEnvelope<TData> {
  readonly data: TData;
  readonly truth: EshuTruth;
}

export class EshuEnvelopeError extends Error {
  readonly error: EshuError;

  constructor(error: EshuError) {
    super(`${error.code}: ${error.message}`);
    this.name = "EshuEnvelopeError";
    this.error = error;
  }
}

export function isEshuErrorEnvelope<TData>(envelope: EshuEnvelope<TData>): boolean {
  return envelope.error !== null;
}

export function unwrapEnvelope<TData>(envelope: EshuEnvelope<TData>): UnwrappedEnvelope<TData> {
  if (envelope.error !== null) {
    throw new EshuEnvelopeError(envelope.error);
  }
  if (envelope.data === null || envelope.truth === null) {
    throw new Error("Eshu envelope success response is missing data or truth");
  }
  return {
    data: envelope.data,
    truth: envelope.truth,
  };
}
