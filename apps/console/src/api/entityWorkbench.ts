// api/entityWorkbench.ts
// Bounded loaders for the /explorer companion tabs (#12816), shaped to the Go
// handlers in go/internal/query/entity:
//   - POST /api/v0/entities/resolve (resolve_page.go): limit clamps to 1..100
//     (<= 0 becomes 10), offset must be 0..199, and the response carries
//     count, limit, offset, next_offset (null on the last page or past the
//     200-row resolve window), truncated, and pagination metadata.
//   - GET /api/v0/entities/{entity_id}/context (context_handler.go,
//     context_limits.go): no paging parameters; relationships are cut at 50
//     rows, result_limits.relationship_count is the pre-cut total, and
//     relationships_complete=false marks an upstream-bounded read.
import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";

export const ENTITY_RESOLVE_DEFAULT_LIMIT = 10;
export const ENTITY_RESOLVE_MAX_LIMIT = 100;
export const ENTITY_RESOLVE_MAX_OFFSET = 199;
export const ENTITY_CONTEXT_RELATIONSHIP_CAP = 50;

export interface EntityMatchRow {
  readonly endLine: number;
  readonly filePath: string;
  readonly id: string;
  readonly kind: string;
  readonly labels: readonly string[];
  readonly language: string;
  readonly name: string;
  readonly repoId: string;
  readonly repoName: string;
  readonly startLine: number;
}

export type TotalAccuracy = "exact" | "lower_bound" | "unknown";

export interface EntityMatchPage {
  readonly count: number;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly rows: readonly EntityMatchRow[];
  readonly totalAccuracy: TotalAccuracy;
  readonly totalCount: number;
  readonly truncated: boolean;
  // windowExhausted is true when Go reports truncated rows but advertises no
  // continuation: the next page would sit past the 200-row resolve window.
  readonly windowExhausted: boolean;
}

export interface ResolveEntityPageOptions {
  readonly limit: number;
  readonly name: string;
  readonly offset: number;
  readonly signal?: AbortSignal;
  readonly type?: string;
}

export async function resolveEntityPage(
  client: EshuApiClient,
  { limit, name, offset, signal, type }: ResolveEntityPageOptions,
): Promise<EntityMatchPage> {
  const body: Record<string, string | number> = { limit, name };
  if (offset > 0) body.offset = offset;
  if (type && type.length > 0) body.type = type;
  const raw = await client.postJson<unknown>(
    "/api/v0/entities/resolve",
    body,
    signal ? { signal } : {},
  );
  return normalizeEntityMatchPage(raw, limit, offset);
}

export function normalizeEntityMatchPage(
  raw: unknown,
  requestedLimit: number,
  requestedOffset: number,
): EntityMatchPage {
  const record = objectValue(raw);
  const rows = arrayValue(record.entities).map(normalizeMatchRow);
  const truncated = record.truncated === true;
  const nextOffset = typeof record.next_offset === "number" ? record.next_offset : null;
  const pagination = objectValue(record.pagination);
  const accuracy = stringValue(pagination.total_count_accuracy);
  const offset = numberValue(record.offset, requestedOffset);
  return {
    count: numberValue(record.count, rows.length),
    limit: numberValue(record.limit, requestedLimit),
    nextOffset,
    offset,
    rows,
    totalAccuracy: accuracy === "exact" || accuracy === "lower_bound" ? accuracy : "unknown",
    totalCount: numberValue(pagination.total_count, offset + rows.length),
    truncated,
    windowExhausted: truncated && nextOffset === null,
  };
}

function normalizeMatchRow(value: unknown): EntityMatchRow {
  const record = objectValue(value);
  const labels = arrayValue(record.labels).filter((v): v is string => typeof v === "string");
  const id = stringValue(record.id) || stringValue(record.entity_id);
  return {
    endLine: numberValue(record.end_line, 0),
    filePath: stringValue(record.file_path),
    id,
    kind: stringValue(record.kind) || stringValue(record.type) || labels[0] || "entity",
    labels,
    language: stringValue(record.language),
    name: stringValue(record.name) || id,
    repoId: stringValue(record.repo_id),
    repoName: stringValue(record.repo_name),
    startLine: numberValue(record.start_line, 0),
  };
}

export interface EntityContextRelationship {
  readonly direction: "incoming" | "outgoing";
  readonly reason: string;
  readonly sourceId: string;
  readonly sourceName: string;
  readonly targetId: string;
  readonly targetName: string;
  readonly type: string;
}

export interface EntityContext {
  readonly endLine: number;
  readonly filePath: string;
  readonly id: string;
  readonly labels: readonly string[];
  readonly language: string;
  readonly name: string;
  readonly partialReasons: readonly string[];
  readonly relationships: readonly EntityContextRelationship[];
  // relationshipCount is Go's pre-cut total (result_limits.relationship_count).
  readonly relationshipCount: number;
  readonly relationshipLimit: number;
  readonly repoId: string;
  readonly repoName: string;
  // serverCapped: Go cut the relationship list at result_limits.limit, so
  // relationshipCount is an exact total larger than the rows shipped.
  readonly serverCapped: boolean;
  readonly startLine: number;
  readonly truncationReason: string;
  // upstreamBounded: an upstream read hit its own bound
  // (relationships_complete=false), so even relationshipCount is a lower bound.
  readonly upstreamBounded: boolean;
}

export async function loadEntityContext(
  client: EshuApiClient,
  entityId: string,
  signal?: AbortSignal,
): Promise<EntityContext> {
  const envelope = await client.get<unknown>(
    `/api/v0/entities/${encodeURIComponent(entityId)}/context`,
    signal ? { signal } : {},
  );
  if (envelope.error) throw new EshuEnvelopeError(envelope.error);
  return normalizeEntityContext(envelope.data);
}

export function normalizeEntityContext(raw: unknown): EntityContext {
  const record = objectValue(raw);
  const relationships = arrayValue(record.relationships).map(normalizeRelationship);
  const limits = objectValue(record.result_limits);
  const relationshipLimit = numberValue(limits.limit, ENTITY_CONTEXT_RELATIONSHIP_CAP);
  const relationshipCount = numberValue(limits.relationship_count, relationships.length);
  const serverCapped = relationshipCount > relationships.length;
  const upstreamBounded = record.relationships_complete === false;
  const labels = arrayValue(record.labels).filter((v): v is string => typeof v === "string");
  return {
    endLine: numberValue(record.end_line, 0),
    filePath: stringValue(record.file_path),
    id: stringValue(record.id) || stringValue(record.entity_id),
    labels,
    language: stringValue(record.language),
    name: stringValue(record.name),
    partialReasons: arrayValue(record.partial_reasons).filter(
      (v): v is string => typeof v === "string" && v.length > 0,
    ),
    relationshipCount,
    relationshipLimit,
    relationships,
    repoId: stringValue(record.repo_id),
    repoName: stringValue(record.repo_name),
    serverCapped,
    startLine: numberValue(record.start_line, 0),
    truncationReason: stringValue(record.relationships_truncation_reason),
    upstreamBounded,
  };
}

function normalizeRelationship(value: unknown): EntityContextRelationship {
  const record = objectValue(value);
  const sourceId = stringValue(record.source_id);
  const direction = stringValue(record.direction).toLowerCase();
  return {
    direction:
      direction === "incoming" || (direction === "" && sourceId !== "") ? "incoming" : "outgoing",
    reason: stringValue(record.reason),
    sourceId,
    sourceName: stringValue(record.source_name),
    targetId: stringValue(record.target_id),
    targetName: stringValue(record.target_name),
    type: stringValue(record.type) || "RELATED",
  };
}

function objectValue(value: unknown): Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function arrayValue(value: unknown): readonly unknown[] {
  return Array.isArray(value) ? value : [];
}

function stringValue(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function numberValue(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}
