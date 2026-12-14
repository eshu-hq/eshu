// api/topologyCatalogClient.ts
// Bounded server-paginated loader for GET /api/v0/catalog used by the
// /topology service selector (#12819). Go caps limit at 5000 and offset at
// 10000; this client defaults to 50 rows per page and never fetches unbounded.

import { EshuApiHttpError, type EshuApiClient, type EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";
import { envelopePayload } from "./envelopePayload";
import type { ServiceRow } from "./eshuConsoleLive";
import type { TopologyCatalogPage, TopologyCatalogQuery } from "./topologyWorkbenchTypes";

export const TOPOLOGY_CATALOG_DEFAULT_LIMIT = 50;
export const TOPOLOGY_CATALOG_MAX_LIMIT = 5000;
export const TOPOLOGY_CATALOG_MAX_OFFSET = 10000;

interface TopologyCatalogRecord {
  readonly id?: string;
  readonly name?: string;
  readonly kind?: string;
  readonly repo_name?: string;
  readonly repo_id?: string;
  readonly environments?: readonly string[];
}

export interface TopologyCatalogWire {
  readonly count?: number;
  readonly limit?: number;
  readonly limitations?: readonly string[];
  readonly next_offset?: number | null;
  readonly offset?: number;
  readonly repositories?: readonly TopologyCatalogRecord[];
  readonly services?: readonly TopologyCatalogRecord[];
  readonly truncated?: boolean;
  readonly workloads?: readonly TopologyCatalogRecord[];
  readonly workloads_truncated?: boolean;
}

export interface MapTopologyCatalogOptions {
  readonly allowRepositoryFallback?: boolean;
}

export function mapTopologyCatalogRecords(
  catalog: TopologyCatalogWire,
  options: MapTopologyCatalogOptions = {},
): readonly ServiceRow[] {
  const byId = new Map<string, ServiceRow>();

  const addRecord = (record: TopologyCatalogRecord, defaultKind: string): void => {
    const id = str(record.id) || str(record.name);
    if (id === "" || byId.has(id)) return;
    byId.set(id, {
      id,
      name: str(record.name) || str(record.id),
      kind: str(record.kind) || defaultKind,
      repo: str(record.repo_name) || str(record.repo_id),
      environments: record.environments ?? [],
      truth: "exact",
      freshness: "fresh",
    });
  };

  const hasServiceEntries =
    (catalog.services?.length ?? 0) > 0 || (catalog.workloads?.length ?? 0) > 0;
  const allowRepositoryFallback = options.allowRepositoryFallback ?? num(catalog.offset, 0) === 0;

  if (hasServiceEntries) {
    for (const s of catalog.services ?? []) addRecord(s, "service");
    for (const w of catalog.workloads ?? []) addRecord(w, "workload");
  } else if (allowRepositoryFallback) {
    for (const r of catalog.repositories ?? []) addRecord(r, "repository");
  }

  const rows = [...byId.values()];
  rows.sort((a, b) => {
    if (a.name.length === 0 && b.name.length > 0) return 1;
    if (a.name.length > 0 && b.name.length === 0) return -1;
    return a.name.localeCompare(b.name);
  });
  return rows;
}

// loadTopologyCatalogPage fetches one bounded server page from GET /api/v0/catalog
// with AbortSignal propagation and throws on HTTP/envelope errors so
// useAsyncResource clears stale rows and offers Retry.
// Go pages repositories and workloads with one shared offset and sets
// next_offset from the longer list (go/internal/query/repository/catalog.go).
// This loader only falls back to repositories on offset === 0 when no workloads
// exist, and drives workload paging strictly from workloads_truncated so later
// pages never leak repository names into the service picker.
export async function loadTopologyCatalogPage(
  client: EshuApiClient,
  query: TopologyCatalogQuery = {},
  options: EshuApiRequestOptions = {},
): Promise<TopologyCatalogPage> {
  const limit = clampInt(
    query.limit,
    TOPOLOGY_CATALOG_DEFAULT_LIMIT,
    1,
    TOPOLOGY_CATALOG_MAX_LIMIT,
  );
  const offset = clampInt(query.offset, 0, 0, TOPOLOGY_CATALOG_MAX_OFFSET);
  const path = `/api/v0/catalog?limit=${limit}&offset=${offset}`;
  try {
    const response = await client.get<TopologyCatalogWire>(path, options);
    const { data, truth } = unwrapCatalogResponse(response);
    const allowRepoFallback = query.allowRepositoryFallback ?? offset === 0;
    const hasServiceEntries = (data.services?.length ?? 0) > 0 || (data.workloads?.length ?? 0) > 0;
    const usedRepositoryFallback =
      !hasServiceEntries && allowRepoFallback && (data.repositories?.length ?? 0) > 0;
    const source: "workloads" | "repositories" = usedRepositoryFallback
      ? "repositories"
      : "workloads";
    const services = mapTopologyCatalogRecords(data, {
      allowRepositoryFallback: allowRepoFallback,
    });
    const effectiveLimit = num(data.limit, limit);
    const workloadsTruncated =
      data.workloads_truncated !== undefined
        ? data.workloads_truncated === true
        : hasServiceEntries && data.truncated === true;
    const rawHasMore =
      source === "repositories" ? data.truncated === true : hasServiceEntries && workloadsTruncated;
    const candidateNext =
      typeof data.next_offset === "number" && Number.isFinite(data.next_offset)
        ? Math.trunc(data.next_offset)
        : offset + effectiveLimit;
    const hasMore = rawHasMore && candidateNext <= TOPOLOGY_CATALOG_MAX_OFFSET;
    const truncated = source === "repositories" ? data.truncated === true : rawHasMore;
    const nextOffset = hasMore ? candidateNext : null;
    return {
      count: num(data.count, services.length),
      hasMore,
      limit: effectiveLimit,
      limitations: asStrings(data.limitations),
      nextOffset,
      offset: num(data.offset, offset),
      services,
      source,
      truncated,
      truth,
      workloadsTruncated,
    };
  } catch (err: unknown) {
    if (options.signal?.aborted || (err instanceof DOMException && err.name === "AbortError")) {
      throw err;
    }
    throw new Error(extractError(err, "Failed to load catalog services."));
  }
}

function unwrapCatalogResponse(response: unknown): {
  readonly data: TopologyCatalogWire;
  readonly truth: EshuTruth | null;
} {
  if (typeof response === "object" && response !== null && "error" in response) {
    const env = response as {
      readonly data?: TopologyCatalogWire | null;
      readonly error?: { readonly code: string; readonly message: string } | null;
      readonly truth?: EshuTruth | null;
    };
    if (env.error !== undefined && env.error !== null) {
      throw new Error(`${env.error.code}: ${env.error.message}`);
    }
    if (env.data === undefined || env.data === null) {
      throw new Error("catalog response returned no data");
    }
    return { data: env.data, truth: env.truth ?? null };
  }
  const { data, truth } = envelopePayload<TopologyCatalogWire>(response);
  return { data, truth: truth ?? null };
}

function asStrings(value: unknown): readonly string[] {
  return Array.isArray(value)
    ? value.filter((v): v is string => typeof v === "string" && v.trim().length > 0)
    : [];
}

function str(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function num(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : fallback;
}

function clampInt(value: number | undefined, fallback: number, min: number, max: number): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

function extractError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message || fallback;
  if (err instanceof EshuApiHttpError) return err.message || fallback;
  if (err instanceof Error && err.message.trim() !== "") return err.message;
  return fallback;
}
