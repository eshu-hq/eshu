// api/relationshipEvidence.ts
// Loaders for cross-repo dependency evidence:
//   1. GET /api/v0/repositories/{repo_id}/context -> per-edge resolved_id,
//      evidence_type, evidence_kinds, evidence_count, confidence, rationale.
//   2. GET /api/v0/evidence/relationships/{resolved_id} -> durable Postgres
//      evidence_preview items with the exact referencing file path, line,
//      and matched value so engineers can verify any DEPENDS_ON / DEPLOYS_FROM
//      claim directly in the source repository.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError } from "./envelope";

export interface DependencyEdgeEvidenceSummary {
  readonly confidence: number | null;
  readonly evidenceCount: number | null;
  readonly evidenceKinds: readonly string[];
  readonly evidenceType: string;
  readonly rationale: string;
  readonly resolvedId: string;
  readonly targetId: string;
  readonly targetName: string;
  readonly verb: string;
}

export interface RelationshipEvidenceCitation {
  readonly confidence: number | null;
  readonly detailSummary: string;
  readonly filePath: string;
  readonly kind: string;
  readonly lineNumber: number | null;
  readonly matchedValue: string;
}

export interface RelationshipEvidenceDrilldown {
  readonly citations: readonly RelationshipEvidenceCitation[];
  readonly confidence: number | null;
  readonly evidenceCount: number | null;
  readonly evidenceKinds: readonly string[];
  readonly evidenceType: string;
  readonly rationale: string;
  readonly resolutionSource: string;
  readonly resolvedId: string;
  readonly sourceRepoId: string;
  readonly targetRepoId: string;
}

interface RawRepoContextDependency {
  readonly confidence?: unknown;
  readonly evidence_count?: unknown;
  readonly evidence_kinds?: unknown;
  readonly evidence_type?: unknown;
  readonly rationale?: unknown;
  readonly resolved_id?: unknown;
  readonly target_id?: unknown;
  readonly target_name?: unknown;
  readonly type?: unknown;
}

interface RawRepoContextResponse {
  readonly dependencies?: readonly RawRepoContextDependency[];
  readonly outgoing_relationships?: readonly RawRepoContextDependency[];
}

interface RawEvidenceDrilldownResponse {
  readonly confidence?: unknown;
  readonly details?: Readonly<Record<string, unknown>>;
  readonly evidence_count?: unknown;
  readonly evidence_kinds?: unknown;
  readonly evidence_preview?: unknown;
  readonly evidence_type?: unknown;
  readonly rationale?: unknown;
  readonly resolution_source?: unknown;
  readonly resolved_id?: unknown;
  readonly source?: Readonly<Record<string, unknown>>;
  readonly target?: Readonly<Record<string, unknown>>;
}

function asString(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function asNumber(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function asStringArray(value: unknown): readonly string[] {
  if (!Array.isArray(value)) return [];
  return value.map(asString).filter((entry) => entry.length > 0);
}

const FILE_PATH_KEYS = [
  "file_path",
  "source_file",
  "source_path",
  "manifest_path",
  "workflow_path",
  "chart_path",
  "config_path",
  "relative_path",
  "path",
  "file",
] as const;

const MATCHED_VALUE_KEYS = [
  "matched_value",
  "package_name",
  "module_source",
  "workflow_ref",
  "target_repo",
  "target_ref",
  "image_ref",
  "dependency",
  "reference",
  "ref",
] as const;

function firstStringField(
  record: Readonly<Record<string, unknown>>,
  keys: readonly string[],
): string {
  for (const key of keys) {
    const value = asString(record[key]);
    if (value.length > 0) return value;
  }
  return "";
}

function parseLineNumber(record: Readonly<Record<string, unknown>>): number | null {
  for (const key of ["line", "line_number", "start_line"]) {
    const num = asNumber(record[key]);
    if (num !== null && num > 0) return Math.trunc(num);
  }
  return null;
}

function parsePreviewCitation(raw: unknown): RelationshipEvidenceCitation | null {
  if (typeof raw !== "object" || raw === null) return null;
  const entry = raw as Readonly<Record<string, unknown>>;
  const details =
    typeof entry.details === "object" && entry.details !== null
      ? (entry.details as Readonly<Record<string, unknown>>)
      : entry;
  const filePath = firstStringField(details, FILE_PATH_KEYS);
  const matchedValue = firstStringField(details, MATCHED_VALUE_KEYS);
  const kind = asString(entry.kind) || asString(details.evidence_kind);
  const lineNumber = parseLineNumber(details);
  const confidence = asNumber(entry.confidence);
  const detailSummary =
    asString(details.rationale) ||
    asString(details.reason) ||
    (matchedValue && !filePath ? matchedValue : "");
  if (!filePath && !matchedValue && !kind && !detailSummary) return null;
  return {
    confidence,
    detailSummary,
    filePath,
    kind,
    lineNumber,
    matchedValue,
  };
}

export function edgeEvidenceLookupKey(target: string, verb: string): string {
  return `${target.trim().toLowerCase()}|${verb.trim().toUpperCase()}`;
}

export function findEdgeEvidenceSummary(
  summaries: readonly DependencyEdgeEvidenceSummary[],
  edge: { readonly target: string; readonly targetId: string; readonly verb: string },
): DependencyEdgeEvidenceSummary | undefined {
  const verb = edge.verb.trim().toUpperCase();
  const targetId = edge.targetId.trim().toLowerCase();
  const targetName = edge.target.trim().toLowerCase();
  return summaries.find((summary) => {
    if (verb !== "" && summary.verb.toUpperCase() !== verb) return false;
    if (targetId !== "" && summary.targetId.toLowerCase() === targetId) return true;
    return targetName !== "" && summary.targetName.toLowerCase() === targetName;
  });
}

export async function loadRepositoryDependencyEvidence(
  client: EshuApiClient,
  repoId: string,
  options: EshuApiRequestOptions = {},
): Promise<readonly DependencyEdgeEvidenceSummary[]> {
  const trimmed = repoId.trim();
  if (trimmed.length === 0) return [];
  const env = await client.get<RawRepoContextResponse>(
    `/api/v0/repositories/${encodeURIComponent(trimmed)}/context`,
    options,
  );
  if (env.error !== null) throw new EshuEnvelopeError(env.error);
  const rows = [...(env.data?.dependencies ?? []), ...(env.data?.outgoing_relationships ?? [])];
  const seen = new Set<string>();
  const out: DependencyEdgeEvidenceSummary[] = [];
  for (const row of rows) {
    const verb = asString(row.type).toUpperCase();
    const targetId = asString(row.target_id);
    const targetName = asString(row.target_name);
    const resolvedId = asString(row.resolved_id);
    const key = `${resolvedId || targetId || targetName}|${verb}`;
    if (seen.has(key) || (targetId === "" && targetName === "")) continue;
    seen.add(key);
    out.push({
      confidence: asNumber(row.confidence),
      evidenceCount: asNumber(row.evidence_count),
      evidenceKinds: asStringArray(row.evidence_kinds),
      evidenceType: asString(row.evidence_type),
      rationale: asString(row.rationale),
      resolvedId,
      targetId,
      targetName,
      verb,
    });
  }
  return out;
}

export async function loadRelationshipEvidenceDrilldown(
  client: EshuApiClient,
  resolvedId: string,
  options: EshuApiRequestOptions = {},
): Promise<RelationshipEvidenceDrilldown> {
  const trimmed = resolvedId.trim();
  if (trimmed.length === 0) {
    throw new Error("resolvedId is required");
  }
  const env = await client.get<RawEvidenceDrilldownResponse>(
    `/api/v0/evidence/relationships/${encodeURIComponent(trimmed)}`,
    options,
  );
  if (env.error !== null) throw new EshuEnvelopeError(env.error);
  const data = env.data ?? {};
  const previewRaw = Array.isArray(data.evidence_preview)
    ? data.evidence_preview
    : Array.isArray(data.details?.evidence_preview)
      ? data.details.evidence_preview
      : [];
  const citations: RelationshipEvidenceCitation[] = [];
  const seenCitation = new Set<string>();
  for (const item of previewRaw) {
    const parsed = parsePreviewCitation(item);
    if (parsed === null) continue;
    const dedupeKey = `${parsed.filePath}|${parsed.lineNumber ?? ""}|${parsed.matchedValue}|${parsed.kind}`;
    if (seenCitation.has(dedupeKey)) continue;
    seenCitation.add(dedupeKey);
    citations.push(parsed);
  }
  return {
    citations,
    confidence: asNumber(data.confidence),
    evidenceCount: asNumber(data.evidence_count),
    evidenceKinds: asStringArray(data.evidence_kinds),
    evidenceType: asString(data.evidence_type),
    rationale: asString(data.rationale),
    resolutionSource: asString(data.resolution_source),
    resolvedId: asString(data.resolved_id) || trimmed,
    sourceRepoId: asString(data.source?.repo_id),
    targetRepoId: asString(data.target?.repo_id),
  };
}
