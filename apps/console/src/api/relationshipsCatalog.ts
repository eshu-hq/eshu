// api/relationshipsCatalog.ts
// Loaders for the typed-edge relationships workbench:
//   - POST /api/v0/relationships/catalog (limit/offset paginated verb catalog)
//   - POST /api/v0/relationships/edges (keyset cursor paginated concrete edges)
// Both endpoints are bounded reads on the Go side; these loaders forward
// AbortSignals, coalesce concurrent catalog reads safely, and normalize the
// Go envelope payloads including canonical pagination metadata.

import { runCoalescedAbortable, type CoalescedEntry } from "./abortableCoalesce";
import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import type { GraphLayer } from "../console/types";

export const RELATIONSHIPS_CATALOG_DEFAULT_LIMIT = 100;
export const RELATIONSHIPS_CATALOG_MAX_LIMIT = 200;
export const RELATIONSHIPS_CATALOG_MAX_OFFSET = 10000;
export const RELATIONSHIP_EDGES_DEFAULT_LIMIT = 50;
export const RELATIONSHIP_EDGES_MAX_LIMIT = 200;

const GRAPH_LAYERS: readonly GraphLayer[] = [
  "code",
  "deploy",
  "infra",
  "runtime",
  "security",
  "ops",
];

export type TotalCountAccuracy = "exact" | "lower_bound" | "estimate";

export interface RelationshipPaginationMetadata {
  readonly mode: "offset" | "cursor";
  readonly returned: number;
  readonly limit: number;
  readonly totalCount: number;
  readonly totalCountAccuracy: TotalCountAccuracy;
  readonly totalPages: number;
  readonly currentPage: number;
  readonly hasMore: boolean;
}

export interface RelationshipVerbTile {
  readonly verb: string;
  readonly layer: GraphLayer;
  readonly count: number;
  readonly evidence: string;
  readonly detail: string;
  // sourceTools is the per-tool edge count breakdown for Tier-2 verbs that
  // carry source_tool. It is absent for Tier-1 self-labeling and Tier-3
  // code/structural verbs that do not stamp edges with a tool.
  readonly sourceTools?: Readonly<Record<string, number>>;
}

export interface RelationshipsCatalog {
  readonly verbs: readonly RelationshipVerbTile[];
  readonly count: number;
  readonly verbCount: number;
  readonly totalEdges: number;
  readonly layerCount: number;
  readonly limit: number;
  readonly offset: number;
  readonly truncated: boolean;
  readonly nextOffset: number | null;
  readonly pagination?: RelationshipPaginationMetadata;
}

export interface RelationshipsCatalogRequest {
  readonly limit?: number;
  readonly offset?: number;
}

export interface RelationshipEdge {
  readonly sourceId: string;
  readonly sourceName: string;
  readonly sourceLabel?: string;
  readonly sourceRepoId?: string;
  readonly sourceFilePath?: string;
  readonly targetId: string;
  readonly targetName: string;
  readonly targetLabel?: string;
  readonly targetRepoId?: string;
  readonly targetFilePath?: string;
  readonly evidence: string;
  // sourceTool is present on Tier-2 resolver edges and absent on Tier-1
  // self-labeling and Tier-3 code/structural edges.
  readonly sourceTool?: string;
}

export interface RelationshipEdges {
  readonly verb: string;
  readonly layer: GraphLayer;
  readonly evidence: string;
  readonly detail: string;
  readonly edges: readonly RelationshipEdge[];
  readonly count: number;
  readonly truncated: boolean;
  readonly hasMore: boolean;
  readonly nextCursor: string | null;
  readonly limit: number;
  // sourceTool echoes the filter that was applied to fetch this slice,
  // or undefined when the slice was fetched without a source_tool filter.
  readonly sourceTool?: string;
  readonly pagination?: RelationshipPaginationMetadata;
}

export interface RelationshipEdgesRequest {
  readonly verb: string;
  readonly limit?: number;
  readonly sourceTool?: string;
  readonly cursor?: string;
}

export interface RelationshipLoadOptions {
  readonly signal?: AbortSignal;
}

interface PaginationWire {
  readonly mode?: string;
  readonly returned?: number;
  readonly limit?: number;
  readonly total_count?: number;
  readonly total_count_accuracy?: string;
  readonly total_pages?: number;
  readonly current_page?: number;
  readonly has_more?: boolean;
}

interface CatalogResponse {
  readonly verbs?: readonly VerbTileRecord[];
  readonly count?: number;
  readonly verb_count?: number;
  readonly total_edges?: number;
  readonly layer_count?: number;
  readonly limit?: number;
  readonly offset?: number;
  readonly truncated?: boolean;
  readonly next_offset?: number | null;
  readonly pagination?: PaginationWire;
}

interface VerbTileRecord {
  readonly verb?: string;
  readonly layer?: string;
  readonly count?: number;
  readonly evidence?: string;
  readonly detail?: string;
  readonly source_tools?: Record<string, number>;
}

interface EdgesResponse {
  readonly verb?: string;
  readonly layer?: string;
  readonly evidence?: string;
  readonly detail?: string;
  readonly edges?: readonly EdgeRecord[];
  readonly count?: number;
  readonly truncated?: boolean;
  readonly has_more?: boolean;
  readonly next_cursor?: string | null;
  readonly limit?: number;
  readonly source_tool?: string;
  readonly pagination?: PaginationWire;
}

interface EdgeRecord {
  readonly source_id?: string;
  readonly source_name?: string;
  readonly source_label?: string;
  readonly source_repo_id?: string;
  readonly source_file_path?: string;
  readonly target_id?: string;
  readonly target_name?: string;
  readonly target_label?: string;
  readonly target_repo_id?: string;
  readonly target_file_path?: string;
  readonly evidence?: string;
  readonly source_tool?: string;
}

const pendingCatalogLoads = new WeakMap<
  object,
  Map<string, CoalescedEntry<RelationshipsCatalog>>
>();

// loadRelationshipsCatalog fetches a bounded page of the typed-edge verb
// catalog with per-verb whole-graph counts. Concurrent loads for the same
// client and pagination window share one abort-isolated in-flight request so
// React StrictMode replay does not double-hit the graph backend while still
// letting individual callers abort without poisoning siblings.
export function loadRelationshipsCatalog(
  client: EshuApiClient,
  params: RelationshipsCatalogRequest = {},
  options: RelationshipLoadOptions = {},
): Promise<RelationshipsCatalog> {
  const body = buildCatalogBody(params);
  const key = `${body.limit ?? ""}|${body.offset ?? ""}`;
  return runCoalescedAbortable(
    pendingCatalogLoads,
    client,
    key,
    (signal) => fetchRelationshipsCatalog(client, body, signal),
    options.signal,
  );
}

function buildCatalogBody(params: RelationshipsCatalogRequest): {
  readonly limit?: number;
  readonly offset?: number;
} {
  const body: { limit?: number; offset?: number } = {};
  if (params.limit !== undefined && Number.isFinite(params.limit)) {
    body.limit = Math.max(1, Math.min(RELATIONSHIPS_CATALOG_MAX_LIMIT, Math.trunc(params.limit)));
  }
  if (params.offset !== undefined && Number.isFinite(params.offset)) {
    body.offset = Math.max(
      0,
      Math.min(RELATIONSHIPS_CATALOG_MAX_OFFSET, Math.trunc(params.offset)),
    );
  }
  return body;
}

async function fetchRelationshipsCatalog(
  client: EshuApiClient,
  body: { readonly limit?: number; readonly offset?: number },
  signal: AbortSignal,
): Promise<RelationshipsCatalog> {
  const env = await client.post<CatalogResponse>("/api/v0/relationships/catalog", body, { signal });
  if (env.error) throw new EshuEnvelopeError(env.error);
  const data = env.data ?? {};
  const verbs = (data.verbs ?? []).map(normalizeVerbTile);
  const pagination = normalizePagination(data.pagination);
  const truncated = data.truncated === true || pagination?.hasMore === true;
  const nextOffset = num(data.next_offset) ?? null;
  return {
    verbs,
    count: num(data.count) ?? verbs.length,
    verbCount: num(data.verb_count) ?? verbs.length,
    totalEdges: num(data.total_edges) ?? verbs.reduce((sum, verb) => sum + verb.count, 0),
    layerCount: num(data.layer_count) ?? new Set(verbs.map((verb) => verb.layer)).size,
    limit: num(data.limit) ?? body.limit ?? RELATIONSHIPS_CATALOG_DEFAULT_LIMIT,
    offset: num(data.offset) ?? body.offset ?? 0,
    truncated,
    nextOffset: truncated ? nextOffset : null,
    ...(pagination ? { pagination } : {}),
  };
}

// loadRelationshipEdgesPage fetches a keyset-paginated concrete edge slice for
// one catalog verb via POST /api/v0/relationships/edges.
export async function loadRelationshipEdgesPage(
  client: EshuApiClient,
  params: RelationshipEdgesRequest,
  options: RelationshipLoadOptions = {},
): Promise<RelationshipEdges> {
  const verb = params.verb.trim();
  const clampedLimit =
    params.limit !== undefined && Number.isFinite(params.limit)
      ? Math.max(1, Math.min(RELATIONSHIP_EDGES_MAX_LIMIT, Math.trunc(params.limit)))
      : RELATIONSHIP_EDGES_DEFAULT_LIMIT;
  const body: Record<string, unknown> = { verb, limit: clampedLimit };
  const trimmedTool = params.sourceTool?.trim() ?? "";
  if (trimmedTool) body.source_tool = trimmedTool;
  const trimmedCursor = params.cursor?.trim() ?? "";
  if (trimmedCursor) body.cursor = trimmedCursor;

  const env = await client.post<EdgesResponse>("/api/v0/relationships/edges", body, {
    signal: options.signal,
  });
  if (env.error) throw new EshuEnvelopeError(env.error);
  const data = env.data ?? {};
  const edges = (data.edges ?? []).map(normalizeEdge);
  const pagination = normalizePagination(data.pagination);
  const truncated = data.truncated === true || data.has_more === true;
  const hasMore = data.has_more === true || truncated;
  const nextCursor = str(data.next_cursor ?? undefined) || null;
  const tool = str(data.source_tool) || undefined;
  return {
    verb: str(data.verb) || verb,
    layer: layer(data.layer),
    evidence: str(data.evidence),
    detail: str(data.detail),
    edges,
    count: num(data.count) ?? edges.length,
    truncated,
    hasMore,
    nextCursor: hasMore ? nextCursor : null,
    limit: num(data.limit) ?? clampedLimit,
    ...(tool ? { sourceTool: tool } : {}),
    ...(pagination ? { pagination } : {}),
  };
}

// loadRelationshipEdges preserves the positional helper signature for callers
// requesting the first bounded concrete-edge slice for a verb.
export function loadRelationshipEdges(
  client: EshuApiClient,
  verb: string,
  limit = RELATIONSHIP_EDGES_DEFAULT_LIMIT,
  sourceTool?: string,
  options?: RelationshipLoadOptions,
): Promise<RelationshipEdges> {
  return loadRelationshipEdgesPage(client, { verb, limit, sourceTool }, options);
}

function normalizeVerbTile(record: VerbTileRecord): RelationshipVerbTile {
  const sourceTools = normalizeSourceTools(record.source_tools);
  return {
    verb: str(record.verb),
    layer: layer(record.layer),
    count: num(record.count) ?? 0,
    evidence: str(record.evidence),
    detail: str(record.detail),
    ...(sourceTools ? { sourceTools } : {}),
  };
}

function normalizeEdge(record: EdgeRecord): RelationshipEdge {
  const tool = str(record.source_tool) || undefined;
  const sourceLabel = str(record.source_label) || undefined;
  const sourceRepoId = str(record.source_repo_id) || undefined;
  const sourceFilePath = str(record.source_file_path) || undefined;
  const targetLabel = str(record.target_label) || undefined;
  const targetRepoId = str(record.target_repo_id) || undefined;
  const targetFilePath = str(record.target_file_path) || undefined;
  return {
    sourceId: str(record.source_id),
    sourceName: str(record.source_name) || str(record.source_id),
    ...(sourceLabel ? { sourceLabel } : {}),
    ...(sourceRepoId ? { sourceRepoId } : {}),
    ...(sourceFilePath ? { sourceFilePath } : {}),
    targetId: str(record.target_id),
    targetName: str(record.target_name) || str(record.target_id),
    ...(targetLabel ? { targetLabel } : {}),
    ...(targetRepoId ? { targetRepoId } : {}),
    ...(targetFilePath ? { targetFilePath } : {}),
    evidence: str(record.evidence),
    ...(tool ? { sourceTool: tool } : {}),
  };
}

function normalizePagination(
  raw: PaginationWire | undefined,
): RelationshipPaginationMetadata | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const mode = raw.mode === "cursor" ? "cursor" : raw.mode === "offset" ? "offset" : null;
  if (!mode) return undefined;
  const rawAcc = str(raw.total_count_accuracy);
  const totalCountAccuracy: TotalCountAccuracy =
    rawAcc === "exact" || rawAcc === "lower_bound" || rawAcc === "estimate"
      ? rawAcc
      : "lower_bound";
  return {
    mode,
    returned: num(raw.returned) ?? 0,
    limit: num(raw.limit) ?? 0,
    totalCount: num(raw.total_count) ?? 0,
    totalCountAccuracy,
    totalPages: num(raw.total_pages) ?? 0,
    currentPage: num(raw.current_page) ?? 0,
    hasMore: raw.has_more === true,
  };
}

// normalizeSourceTools coerces the wire source_tools map to a plain
// Record<string,number>, filtering out any entries with invalid counts.
// Returns undefined when the map is empty or absent.
function normalizeSourceTools(
  raw: Record<string, number> | undefined,
): Readonly<Record<string, number>> | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const result: Record<string, number> = {};
  for (const [key, value] of Object.entries(raw)) {
    const count = num(value);
    if (key && count !== undefined) result[key] = count;
  }
  return Object.keys(result).length > 0 ? result : undefined;
}

// layer coerces an API layer string to a known GraphLayer, defaulting to "code"
// for an unexpected value so the UI palette lookup never returns undefined.
function layer(value: string | undefined): GraphLayer {
  const normalized = str(value).toLowerCase();
  return (GRAPH_LAYERS as readonly string[]).includes(normalized)
    ? (normalized as GraphLayer)
    : "code";
}

function str(value: string | undefined): string {
  return value?.trim() ?? "";
}

function num(value: number | null | undefined): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}
