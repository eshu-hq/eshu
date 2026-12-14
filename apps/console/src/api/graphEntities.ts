// api/graphEntities.ts
// Loader for the browsable graph entity inventory that backs the Nodes page
// (#3396, #12818). Wraps GET /api/v0/graph/entities: per-kind facet counts
// always, plus a bounded, name-searchable, offset-paginated slice of one
// kind's entities when a kind is selected.
//
// Paging follows the Go contract (graph_entity_inventory.go): offset only,
// `limit` in [1, 200], and the wire `next_offset` / `truncated` pair is the
// last-page signal. `q` only narrows the list once a kind is selected, and
// the facet counts are label totals that can include rows the list excludes.
//
// loadGraphEntities throws on a transport or envelope failure so the page can
// clear stale rows and offer Retry. Only a genuine unsupported-capability
// answer (HTTP 501 / `unsupported_capability`) resolves to an "unavailable"
// page, because retrying that never helps.
import { EshuApiHttpError } from "./client";
import type { EshuApiClient } from "./client";
import type { EshuTruth } from "./envelope";
import { EshuEnvelopeError } from "./envelope";
import type { SectionProvenance } from "./eshuConsoleLive";

// GraphEntityKindCount is one KIND filter chip: its facet key, the underlying
// graph label, and the live node count.
export interface GraphEntityKindCount {
  readonly kind: string;
  readonly label: string;
  readonly count: number;
}

// GraphEntityRow is one browsable node row in the inventory table.
export interface GraphEntityRow {
  readonly id: string;
  readonly name: string;
  readonly kind: string;
  readonly account: string;
}

// GraphEntityPage is the normalized inventory response for one request.
export interface GraphEntityPage {
  readonly kinds: readonly GraphEntityKindCount[];
  readonly total: number;
  readonly entities: readonly GraphEntityRow[];
  // nextOffset is the wire next_offset: null on the last page.
  readonly nextOffset: number | null;
  // truncated is true when more rows remain past this page.
  readonly truncated: boolean;
  readonly limit: number;
  readonly offset: number;
  readonly truth: EshuTruth | null;
  readonly provenance: SectionProvenance;
}

// GraphEntityQuery selects the facet, name filter, and page window.
export interface GraphEntityQuery {
  readonly kind?: string;
  readonly q?: string;
  readonly limit?: number;
  readonly offset?: number;
}

export interface GraphEntityRequestOptions {
  readonly signal?: AbortSignal;
}

interface GraphEntityKindRecord {
  readonly kind?: string;
  readonly label?: string;
  readonly count?: number;
}

interface GraphEntityRecord {
  readonly id?: string;
  readonly name?: string;
  readonly kind?: string;
  readonly account?: string;
}

interface GraphEntityResponse {
  readonly kinds?: readonly GraphEntityKindRecord[];
  readonly total?: number;
  readonly entities?: readonly GraphEntityRecord[];
  readonly count?: number;
  readonly limit?: number;
  readonly offset?: number;
  readonly truncated?: boolean;
  readonly next_offset?: number | null;
}

export const GRAPH_ENTITY_DEFAULT_LIMIT = 50;
export const GRAPH_ENTITY_MAX_LIMIT = 200;

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function num(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function clampLimit(limit: number | undefined): number {
  if (limit === undefined || !Number.isInteger(limit)) return GRAPH_ENTITY_DEFAULT_LIMIT;
  return Math.min(Math.max(limit, 1), GRAPH_ENTITY_MAX_LIMIT);
}

function clampOffset(offset: number | undefined): number {
  return offset !== undefined && Number.isInteger(offset) && offset > 0 ? offset : 0;
}

function buildPath(query: GraphEntityQuery): string {
  const params = new URLSearchParams();
  params.set("limit", String(clampLimit(query.limit)));
  params.set("offset", String(clampOffset(query.offset)));
  if (query.kind) params.set("kind", query.kind);
  if (query.q && query.q.trim() !== "") params.set("q", query.q.trim());
  return `/api/v0/graph/entities?${params.toString()}`;
}

function kindFromRecord(record: GraphEntityKindRecord): GraphEntityKindCount {
  return { kind: str(record.kind), label: str(record.label), count: num(record.count) };
}

function rowFromRecord(record: GraphEntityRecord): GraphEntityRow {
  return {
    id: str(record.id),
    name: str(record.name),
    kind: str(record.kind),
    account: str(record.account),
  };
}

// isUnsupportedCapability recognises the one failure that is not retryable: the
// active profile has no truth ceiling for the inventory capability.
function isUnsupportedCapability(err: unknown): boolean {
  if (err instanceof EshuApiHttpError) {
    return err.status === 501 || err.error?.code === "unsupported_capability";
  }
  if (err instanceof EshuEnvelopeError) return err.error.code === "unsupported_capability";
  return false;
}

function unavailablePage(query: GraphEntityQuery): GraphEntityPage {
  return {
    kinds: [],
    total: 0,
    entities: [],
    nextOffset: null,
    truncated: false,
    limit: clampLimit(query.limit),
    offset: clampOffset(query.offset),
    truth: null,
    provenance: "unavailable",
  };
}

// loadGraphEntities fetches one inventory page. It rejects on any transport,
// HTTP, or envelope error except unsupported-capability, which resolves to an
// "unavailable" page.
export async function loadGraphEntities(
  client: EshuApiClient,
  query: GraphEntityQuery = {},
  options: GraphEntityRequestOptions = {},
): Promise<GraphEntityPage> {
  const limit = clampLimit(query.limit);
  const offset = clampOffset(query.offset);
  try {
    const env = await client.get<GraphEntityResponse>(
      buildPath(query),
      options.signal ? { signal: options.signal } : {},
    );
    if (env.error) throw new EshuEnvelopeError(env.error);
    const data = env.data ?? {};
    const kinds = (data.kinds ?? []).map(kindFromRecord).filter((k) => k.kind !== "");
    const entities = (data.entities ?? [])
      .map(rowFromRecord)
      .filter((row) => row.id !== "" || row.name !== "");
    const truncated = data.truncated === true;
    // The wire next_offset (offset + rows returned) is authoritative; a
    // truncated page that omits it falls back to offset + rows returned.
    const wireNext = typeof data.next_offset === "number" ? data.next_offset : null;
    const nextOffset = truncated ? (wireNext ?? offset + entities.length) : null;
    return {
      kinds,
      total: num(data.total),
      entities,
      nextOffset: nextOffset !== null && nextOffset > offset ? nextOffset : null,
      truncated,
      limit: typeof data.limit === "number" ? data.limit : limit,
      offset: typeof data.offset === "number" ? data.offset : offset,
      truth: env.truth ?? null,
      provenance: "live",
    };
  } catch (err) {
    if (isUnsupportedCapability(err)) return unavailablePage(query);
    throw err;
  }
}
