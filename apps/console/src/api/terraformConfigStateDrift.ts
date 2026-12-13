// api/terraformConfigStateDrift.ts
// Typed loader for POST /api/v0/terraform/config-state-drift/findings
// (go/internal/query/terraform/drift/handler.go). The Go handler decodes with
// DisallowUnknownFields, so the request carries only scope_id, address,
// outcome, drift_kinds, limit, and offset, and omits empty optional filters.
// limit is clamped to Go's 1..500 (default 100) and offset to >= 0, the same
// bounds normalizeTerraformConfigStateDriftRequest applies. Ambiguous and
// unresolved findings omit address, drift_kind, and evidence on the wire, and
// an empty grant answers drift_findings: null, so every list is read
// defensively.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import type { CloudDriftTruth } from "./cloudDriftTypes";
import { EshuEnvelopeError, unwrapEnvelope } from "./envelope";

export const TERRAFORM_DRIFT_OUTCOMES = ["exact", "derived", "ambiguous", "unresolved"] as const;
export type TerraformDriftOutcome = (typeof TERRAFORM_DRIFT_OUTCOMES)[number];

export const TERRAFORM_DRIFT_KINDS = [
  "added_in_state",
  "added_in_config",
  "attribute_drift",
  "removed_from_state",
  "removed_from_config",
] as const;
export type TerraformDriftKind = (typeof TERRAFORM_DRIFT_KINDS)[number];

export const TERRAFORM_DRIFT_DEFAULT_LIMIT = 100;
export const TERRAFORM_DRIFT_MAX_LIMIT = 500;

export interface TerraformConfigStateDriftQuery {
  readonly scopeId: string;
  readonly address?: string;
  readonly outcome?: TerraformDriftOutcome | "";
  readonly driftKinds?: readonly TerraformDriftKind[];
  readonly limit?: number;
  readonly offset?: number;
}

export interface TerraformDriftEvidenceAtom {
  readonly id: string;
  readonly sourceSystem: string;
  readonly evidenceType: string;
  /** Empty when the atom carried no scope_id or a scoped grant redacted it. */
  readonly scopeId: string;
  readonly key: string;
  readonly value: string;
  readonly confidence: number | null;
}

export interface TerraformDriftOwnerCandidate {
  readonly repoId: string;
  /** Every other reducer-admitted candidate field, as [key, display value]. */
  readonly fields: readonly (readonly [string, string])[];
}

export interface TerraformConfigStateDriftFinding {
  readonly factId: string;
  readonly scopeId: string;
  readonly generationId: string;
  readonly sourceSystem: string;
  readonly canonicalId: string;
  readonly candidateId: string;
  readonly candidateKind: string;
  readonly outcome: string;
  readonly address: string;
  readonly driftKind: string;
  readonly backendKind: string;
  readonly locatorHash: string;
  readonly confidence: number;
  readonly ambiguousOwnerCandidates: readonly TerraformDriftOwnerCandidate[];
  readonly ambiguousOwnerCandidatesWithheldCount: number;
  readonly evidence: readonly TerraformDriftEvidenceAtom[];
}

export interface TerraformDriftOutcomeGroup {
  readonly outcome: string;
  readonly count: number;
}

export interface TerraformConfigStateDriftPage {
  readonly scopeId: string;
  readonly address: string;
  readonly outcome: string;
  readonly driftKinds: readonly string[];
  readonly story: string;
  readonly outcomeGroups: readonly TerraformDriftOutcomeGroup[];
  readonly findings: readonly TerraformConfigStateDriftFinding[];
  readonly findingsCount: number;
  readonly totalFindingsCount: number;
  readonly limit: number;
  readonly offset: number;
  readonly truncated: boolean;
  readonly nextOffset: number | null;
  readonly truthBasis: string;
  readonly analysisStatus: string;
  readonly graphProjectionNote: string;
  readonly limitations: readonly string[];
  readonly truth: CloudDriftTruth;
}

type WireMap = Readonly<Record<string, unknown>>;

interface FindingWire {
  readonly fact_id?: unknown;
  readonly scope_id?: unknown;
  readonly generation_id?: unknown;
  readonly source_system?: unknown;
  readonly canonical_id?: unknown;
  readonly candidate_id?: unknown;
  readonly candidate_kind?: unknown;
  readonly outcome?: unknown;
  readonly address?: unknown;
  readonly drift_kind?: unknown;
  readonly backend_kind?: unknown;
  readonly locator_hash?: unknown;
  readonly confidence?: unknown;
  readonly ambiguous_owner_candidates?: readonly WireMap[] | null;
  readonly ambiguous_owner_candidates_withheld_count?: unknown;
  readonly evidence?: readonly WireMap[] | null;
}

interface PageWire {
  readonly scope_id?: unknown;
  readonly address?: unknown;
  readonly outcome?: unknown;
  readonly drift_kinds?: readonly unknown[] | null;
  readonly story?: unknown;
  readonly outcome_groups?: readonly WireMap[] | null;
  readonly drift_findings?: readonly FindingWire[] | null;
  readonly findings_count?: unknown;
  readonly total_findings_count?: unknown;
  readonly limit?: unknown;
  readonly offset?: unknown;
  readonly truncated?: unknown;
  readonly next_offset?: unknown;
  readonly truth_basis?: unknown;
  readonly analysis_status?: unknown;
  readonly graph_projection_note?: unknown;
  readonly limitations?: readonly unknown[] | null;
}

export function isTerraformDriftOutcome(value: string): value is TerraformDriftOutcome {
  return (TERRAFORM_DRIFT_OUTCOMES as readonly string[]).includes(value);
}

export function isTerraformDriftKind(value: string): value is TerraformDriftKind {
  return (TERRAFORM_DRIFT_KINDS as readonly string[]).includes(value);
}

/** Builds the exact request body the Go handler accepts. */
export function terraformConfigStateDriftRequest(
  query: TerraformConfigStateDriftQuery,
): Record<string, unknown> {
  const body: Record<string, unknown> = { scope_id: query.scopeId.trim() };
  const address = query.address?.trim() ?? "";
  if (address !== "") body.address = address;
  if (query.outcome) body.outcome = query.outcome;
  if (query.driftKinds && query.driftKinds.length > 0) body.drift_kinds = [...query.driftKinds];
  body.limit = boundedLimit(query.limit);
  body.offset = Math.max(0, Math.trunc(query.offset ?? 0));
  return body;
}

export async function loadTerraformConfigStateDriftFindings(
  client: EshuApiClient,
  query: TerraformConfigStateDriftQuery,
  options?: EshuApiRequestOptions,
): Promise<TerraformConfigStateDriftPage> {
  const path = "/api/v0/terraform/config-state-drift/findings";
  const body = terraformConfigStateDriftRequest(query);
  const env =
    options === undefined
      ? await client.post<PageWire>(path, body)
      : await client.post<PageWire>(path, body, options);
  if (env.error) throw new EshuEnvelopeError(env.error);
  const { data, truth } = unwrapEnvelope(env);
  const findings = (data.drift_findings ?? []).map(findingFromWire);
  return {
    address: str(data.address),
    analysisStatus: str(data.analysis_status),
    driftKinds: stringList(data.drift_kinds),
    findings,
    findingsCount: numberOr(data.findings_count, findings.length),
    graphProjectionNote: str(data.graph_projection_note),
    limit: numberOr(data.limit, boundedLimit(query.limit)),
    limitations: stringList(data.limitations),
    nextOffset: nullableNumber(data.next_offset),
    offset: numberOr(data.offset, query.offset ?? 0),
    outcome: str(data.outcome),
    outcomeGroups: (data.outcome_groups ?? []).map((group) => ({
      count: numberOr(group.count, 0),
      outcome: str(group.outcome),
    })),
    scopeId: str(data.scope_id) || query.scopeId,
    story: str(data.story),
    totalFindingsCount: numberOr(data.total_findings_count, 0),
    truncated: data.truncated === true,
    truth: {
      capability: truth.capability,
      freshness: truth.freshness.state,
      level: truth.level,
      profile: truth.profile,
    },
    truthBasis: str(data.truth_basis),
  };
}

function findingFromWire(wire: FindingWire): TerraformConfigStateDriftFinding {
  return {
    address: str(wire.address),
    ambiguousOwnerCandidates: (wire.ambiguous_owner_candidates ?? []).map(candidateFromWire),
    ambiguousOwnerCandidatesWithheldCount: numberOr(
      wire.ambiguous_owner_candidates_withheld_count,
      0,
    ),
    backendKind: str(wire.backend_kind),
    candidateId: str(wire.candidate_id),
    candidateKind: str(wire.candidate_kind),
    canonicalId: str(wire.canonical_id),
    confidence: numberOr(wire.confidence, 0),
    driftKind: str(wire.drift_kind),
    evidence: (wire.evidence ?? []).map(atomFromWire),
    factId: str(wire.fact_id),
    generationId: str(wire.generation_id),
    locatorHash: str(wire.locator_hash),
    outcome: str(wire.outcome),
    scopeId: str(wire.scope_id),
    sourceSystem: str(wire.source_system),
  };
}

function atomFromWire(wire: WireMap): TerraformDriftEvidenceAtom {
  return {
    confidence: typeof wire.confidence === "number" ? wire.confidence : null,
    evidenceType: str(wire.evidence_type),
    id: str(wire.id),
    key: str(wire.key),
    scopeId: str(wire.scope_id),
    sourceSystem: str(wire.source_system),
    value: displayValue(wire.value),
  };
}

function candidateFromWire(wire: WireMap): TerraformDriftOwnerCandidate {
  return {
    fields: Object.entries(wire)
      .filter(([key]) => key !== "repo_id")
      .map(([key, value]) => [key, displayValue(value)] as const),
    repoId: str(wire.repo_id),
  };
}

function boundedLimit(limit: number | undefined): number {
  if (limit === undefined || !Number.isFinite(limit) || limit <= 0) {
    return TERRAFORM_DRIFT_DEFAULT_LIMIT;
  }
  return Math.min(Math.trunc(limit), TERRAFORM_DRIFT_MAX_LIMIT);
}

function displayValue(value: unknown): string {
  if (typeof value === "string") return value;
  if (value === null || value === undefined) return "";
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  return JSON.stringify(value);
}

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function numberOr(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function nullableNumber(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function stringList(value: readonly unknown[] | null | undefined): readonly string[] {
  if (!Array.isArray(value)) return [];
  return value.filter((item): item is string => typeof item === "string" && item.trim() !== "");
}
