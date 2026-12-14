// api/repositoryWorkbench.ts
// Single-page, AbortSignal-aware loaders for the /repositories workbench
// (#12804). Each call is exactly one bounded request; paging state (offset,
// keyset pair, or opaque cursor) belongs to the caller:
//   - GET /api/v0/repositories/language-inventory            offset
//   - GET /api/v0/repositories/by-language                   offset
//   - GET /api/v0/repository/manifest-dependencies           keyset pair
//   - GET /api/v0/repositories/{repo_id}/deployed-infrastructure  cursor
//   - GET /api/v0/repositories/{repo_id}/coverage            single read
//   - GET /api/v0/repositories/{repo_id}/context?evidence_detail=handles

import { EshuApiHttpError, type EshuApiClient, type EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  normalizeContextSummary,
  normalizeCoverage,
  normalizeDeployedInfra,
  normalizeLanguageInventory,
  normalizeManifestDependencies,
  normalizeRepositoriesByLanguage,
} from "./repositoryWorkbenchNormalize";
import type {
  DeployedInfraPage,
  LanguageInventoryPage,
  ManifestDependenciesPage,
  ManifestDependencyCursor,
  RepositoriesByLanguagePage,
  RepositoryContextSummary,
  RepositoryCoverage,
  WorkbenchPage,
} from "./repositoryWorkbenchTypes";

// Go bounds (go/internal/query/openapi/paths/repository/*.go).
export const LANGUAGE_PAGE_MAX = 500;
export const LIST_OFFSET_MAX = 10000;
export const MANIFEST_PAGE_MAX = 200;
export const DEPLOYED_INFRA_PAGE_MAX = 200;

function clampInt(value: number | undefined, fallback: number, min: number, max: number): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

function isCallerAbort(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  return err instanceof DOMException && err.name === "AbortError";
}

function errorMessage(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError || err instanceof EshuApiHttpError) {
    return err.message || fallback;
  }
  if (err instanceof Error && err.message.trim() !== "") return err.message;
  return fallback;
}

async function fetchPage<T>(
  client: EshuApiClient,
  path: string,
  normalize: (raw: unknown) => T,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<T>> {
  try {
    const env =
      options?.signal !== undefined
        ? await client.get<unknown>(path, { signal: options.signal })
        : await client.get<unknown>(path);
    if (env.error !== null) throw new EshuEnvelopeError(env.error);
    if (env.data === null) throw new Error("Eshu envelope success response is missing data");
    return { data: normalize(env.data), truth: env.truth ?? null };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(errorMessage(err, fallbackError));
  }
}

function repoPath(repoId: string, leaf: string): string {
  return `/api/v0/repositories/${encodeURIComponent(repoId)}/${leaf}`;
}

export interface OffsetQuery {
  readonly limit?: number;
  readonly offset?: number;
}

export function loadLanguageInventoryPage(
  client: EshuApiClient,
  query: OffsetQuery = {},
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<LanguageInventoryPage>> {
  const params = new URLSearchParams({
    limit: String(clampInt(query.limit, 25, 1, LANGUAGE_PAGE_MAX)),
    offset: String(clampInt(query.offset, 0, 0, LIST_OFFSET_MAX)),
  });
  return fetchPage(
    client,
    `/api/v0/repositories/language-inventory?${params.toString()}`,
    normalizeLanguageInventory,
    "failed to load repository language inventory",
    options,
  );
}

export function loadRepositoriesByLanguagePage(
  client: EshuApiClient,
  query: OffsetQuery & { readonly language: string },
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<RepositoriesByLanguagePage>> {
  const params = new URLSearchParams({
    language: query.language.trim(),
    limit: String(clampInt(query.limit, 25, 1, LANGUAGE_PAGE_MAX)),
    offset: String(clampInt(query.offset, 0, 0, LIST_OFFSET_MAX)),
  });
  return fetchPage(
    client,
    `/api/v0/repositories/by-language?${params.toString()}`,
    normalizeRepositoriesByLanguage,
    "failed to load repositories for language",
    options,
  );
}

export interface ManifestDependenciesQuery {
  readonly repositoryId: string;
  readonly limit?: number;
  readonly includeDevDependencies?: boolean;
  readonly after?: ManifestDependencyCursor | null;
}

export function loadManifestDependenciesPage(
  client: EshuApiClient,
  query: ManifestDependenciesQuery,
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<ManifestDependenciesPage>> {
  const params = new URLSearchParams({
    repository_id: query.repositoryId,
    limit: String(clampInt(query.limit, 50, 1, MANIFEST_PAGE_MAX)),
  });
  if (query.includeDevDependencies === true) params.set("include_dev_dependencies", "true");
  // The keyset pair travels together or not at all (Go rejects a half cursor).
  if (query.after) {
    params.set("after_observed_at", query.after.afterObservedAt);
    params.set("after_fact_id", query.after.afterFactId);
  }
  return fetchPage(
    client,
    `/api/v0/repository/manifest-dependencies?${params.toString()}`,
    normalizeManifestDependencies,
    "failed to load manifest dependencies",
    options,
  );
}

export interface DeployedInfraQuery {
  readonly limit?: number;
  readonly cursor?: string;
}

export function loadDeployedInfraPage(
  client: EshuApiClient,
  repoId: string,
  query: DeployedInfraQuery = {},
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<DeployedInfraPage>> {
  const params = new URLSearchParams({
    limit: String(clampInt(query.limit, 25, 1, DEPLOYED_INFRA_PAGE_MAX)),
  });
  const cursor = query.cursor?.trim() ?? "";
  if (cursor !== "") params.set("cursor", cursor);
  return fetchPage(
    client,
    `${repoPath(repoId, "deployed-infrastructure")}?${params.toString()}`,
    normalizeDeployedInfra,
    "failed to load deployed infrastructure",
    options,
  );
}

export function loadRepositoryCoverage(
  client: EshuApiClient,
  repoId: string,
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<RepositoryCoverage>> {
  return fetchPage(
    client,
    repoPath(repoId, "coverage"),
    normalizeCoverage,
    "failed to load repository coverage",
    options,
  );
}

export function loadRepositoryContextSummary(
  client: EshuApiClient,
  repoId: string,
  options?: EshuApiRequestOptions,
): Promise<WorkbenchPage<RepositoryContextSummary>> {
  return fetchPage(
    client,
    `${repoPath(repoId, "context")}?evidence_detail=handles`,
    normalizeContextSummary,
    "failed to load repository context",
    options,
  );
}
