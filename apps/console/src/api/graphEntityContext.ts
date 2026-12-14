// api/graphEntityContext.ts
// Loader for one node's live entity context and provenance (#12818). Wraps
// GET /api/v0/entities/{entity_id}/context (entity/context_handler.go). The
// route is not paged: it returns one entity row, its relationships capped at
// 50 (outgoing rows carry target_*, incoming content-backed rows carry
// source_*), and a `result_limits` block that discloses the relationship
// count. result_limits.truncated is true when the cap applied OR the upstream
// relationship scan was incomplete (entity/context_limits.go), so the two are
// tracked separately here: relationshipsCapped from the count, and
// relationshipsComplete from relationships_complete.
//
// Failures throw so the inspector can show an honest error with Retry. A 404
// (`entity not found`) is mapped to a plain-language message because some
// inventory kinds are listed by a graph id the context anchor does not
// resolve; that is a real answer, not a transport failure.
import { EshuApiHttpError } from "./client";
import type { EshuApiClient } from "./client";
import type { EshuTruth } from "./envelope";
import { EshuEnvelopeError } from "./envelope";

export type RelationshipDirection = "outgoing" | "incoming";

// EntityRelationship is one edge as seen from the context entity: peerId and
// peerName name the other end (target_* for an outgoing edge, source_* for an
// incoming one).
export interface EntityRelationship {
  readonly type: string;
  readonly direction: RelationshipDirection;
  readonly peerName: string;
  readonly peerId: string;
}

export interface EntityMetadataEntry {
  readonly key: string;
  readonly value: string;
}

export interface EntityContext {
  readonly id: string;
  readonly name: string;
  readonly labels: readonly string[];
  readonly filePath: string;
  readonly repoId: string;
  readonly repoName: string;
  readonly language: string;
  readonly startLine: number;
  readonly endLine: number;
  readonly semanticSummary: string;
  readonly relationships: readonly EntityRelationship[];
  // relationshipCount is the uncapped count from result_limits; it is never
  // smaller than the relationships actually returned. It is exact only when
  // relationshipsComplete is true; otherwise it is a lower bound.
  readonly relationshipCount: number;
  readonly relationshipLimit: number;
  // relationshipsCapped is true only when the 50-row cap dropped rows
  // (relationshipCount > relationships returned). It never reflects an
  // incomplete scan, which result_limits.truncated folds in.
  readonly relationshipsCapped: boolean;
  // relationshipsComplete is false only when the server reported an
  // incomplete relationship build (relationships_complete=false).
  readonly relationshipsComplete: boolean;
  readonly truncationReason: string;
  readonly partialReasons: readonly string[];
  readonly metadata: readonly EntityMetadataEntry[];
  readonly truth: EshuTruth | null;
}

export interface EntityContextRequestOptions {
  readonly signal?: AbortSignal;
}

interface ContextResponse {
  readonly id?: unknown;
  readonly name?: unknown;
  readonly labels?: unknown;
  readonly file_path?: unknown;
  readonly repo_id?: unknown;
  readonly repo_name?: unknown;
  readonly language?: unknown;
  readonly start_line?: unknown;
  readonly end_line?: unknown;
  readonly semantic_summary?: unknown;
  readonly relationships?: unknown;
  readonly relationships_complete?: unknown;
  readonly relationships_truncation_reason?: unknown;
  readonly result_limits?: unknown;
  readonly partial_reasons?: unknown;
  readonly metadata?: unknown;
}

const METADATA_ENTRY_LIMIT = 12;
const METADATA_VALUE_LIMIT = 160;
export const ENTITY_NOT_FOUND_MESSAGE =
  "No graph context for this node: the context read could not resolve its id (entity not found).";

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function num(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function rec(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function strings(value: unknown): readonly string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === "string") : [];
}

function relationshipsOf(value: unknown): readonly EntityRelationship[] {
  if (!Array.isArray(value)) return [];
  const rows: EntityRelationship[] = [];
  for (const item of value) {
    const row = rec(item);
    const type = str(row["type"]);
    if (type === "") continue;
    const targetId = str(row["target_id"]);
    const targetName = str(row["target_name"]);
    const sourceId = str(row["source_id"]);
    const sourceName = str(row["source_name"]);
    const incoming = targetId === "" && targetName === "" && (sourceId !== "" || sourceName !== "");
    rows.push({
      type,
      direction: incoming ? "incoming" : "outgoing",
      peerName: incoming ? sourceName : targetName,
      peerId: incoming ? sourceId : targetId,
    });
  }
  return rows;
}

// metadataOf renders scalar metadata values only, bounded in count and length;
// nested objects stay out of the inspector rather than dumping raw JSON.
function metadataOf(value: unknown): readonly EntityMetadataEntry[] {
  const entries: EntityMetadataEntry[] = [];
  for (const [key, raw] of Object.entries(rec(value)).sort(([a], [b]) => (a < b ? -1 : 1))) {
    if (entries.length >= METADATA_ENTRY_LIMIT) break;
    if (typeof raw !== "string" && typeof raw !== "number" && typeof raw !== "boolean") continue;
    const text = String(raw);
    entries.push({
      key,
      value: text.length > METADATA_VALUE_LIMIT ? `${text.slice(0, METADATA_VALUE_LIMIT)}…` : text,
    });
  }
  return entries;
}

function isNotFound(err: unknown): boolean {
  if (err instanceof EshuApiHttpError) return err.status === 404 || err.error?.code === "not_found";
  if (err instanceof EshuEnvelopeError) return err.error.code === "not_found";
  return false;
}

// loadEntityContext reads one entity's context. entityId is encoded as one
// path segment because graph ids carry ":" and may carry "/".
export async function loadEntityContext(
  client: EshuApiClient,
  entityId: string,
  options: EntityContextRequestOptions = {},
): Promise<EntityContext> {
  const id = entityId.trim();
  if (id === "") throw new Error("entity_id is required");
  try {
    const env = await client.get<ContextResponse>(
      `/api/v0/entities/${encodeURIComponent(id)}/context`,
      options.signal ? { signal: options.signal } : {},
    );
    if (env.error) throw new EshuEnvelopeError(env.error);
    const data = env.data ?? {};
    const relationships = relationshipsOf(data.relationships);
    const limits = rec(data.result_limits);
    const reportedCount = num(limits["relationship_count"]);
    const relationshipLimit = num(limits["limit"]);
    const relationshipCount = Math.max(reportedCount, relationships.length);
    return {
      id: str(data.id) || id,
      name: str(data.name),
      labels: strings(data.labels),
      filePath: str(data.file_path),
      repoId: str(data.repo_id),
      repoName: str(data.repo_name),
      language: str(data.language),
      startLine: num(data.start_line),
      endLine: num(data.end_line),
      semanticSummary: str(data.semantic_summary),
      relationships,
      relationshipCount,
      relationshipLimit: relationshipLimit > 0 ? relationshipLimit : relationships.length,
      relationshipsCapped: relationshipCount > relationships.length,
      relationshipsComplete: data.relationships_complete !== false,
      truncationReason: str(data.relationships_truncation_reason),
      partialReasons: strings(data.partial_reasons),
      metadata: metadataOf(data.metadata),
      truth: env.truth ?? null,
    };
  } catch (err) {
    if (isNotFound(err)) throw new Error(ENTITY_NOT_FOUND_MESSAGE, { cause: err });
    throw err;
  }
}
