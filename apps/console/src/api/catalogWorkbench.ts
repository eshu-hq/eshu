// api/catalogWorkbench.ts
// Single-endpoint AbortSignal-aware loaders and normalizers for the /catalog
// workbench endpoints (#12801):
//   - GET /api/v0/service-catalog/correlations
//   - GET /api/v0/codeowners/ownership (bulk & single-repository modes)

import type {
  CatalogCorrelationRow,
  CatalogCorrelationsPageData,
  CatalogCorrelationsQuery,
  CatalogEvidenceSummaryData,
  CatalogInventoryPageData,
  CatalogInventoryQuery,
  CatalogLocalDescriptorFactRow,
  CatalogMissingEvidenceRow,
  CatalogSectionPage,
  CodeownersBulkPageData,
  CodeownersBulkQuery,
  CodeownersPathOverrideRow,
  CodeownersRepoRulesPageData,
  CodeownersRepoRulesQuery,
  CodeownersRepoSummaryRow,
  CodeownersRuleCursor,
  CodeownersRuleRow,
  EffectiveOwnerInfo,
} from "./catalogWorkbenchTypes";
import { EshuApiHttpError, type EshuApiClient, type EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";
import { mapCatalogRecordsToServiceRows, type CatalogResponse } from "./eshuConsoleCatalogServices";

export type {
  CatalogCorrelationRow,
  CatalogCorrelationsPageData,
  CatalogCorrelationsQuery,
  CatalogEvidenceSummaryData,
  CatalogInventoryPageData,
  CatalogInventoryQuery,
  CatalogLocalDescriptorFactRow,
  CatalogMissingEvidenceRow,
  CatalogSectionPage,
  CodeownersBulkPageData,
  CodeownersBulkQuery,
  CodeownersPathOverrideRow,
  CodeownersRepoRulesPageData,
  CodeownersRepoRulesQuery,
  CodeownersRepoSummaryRow,
  CodeownersRuleCursor,
  CodeownersRuleRow,
  EffectiveOwnerInfo,
};

export const catalogWorkbenchPaths = {
  catalog: "/api/v0/catalog",
  codeownersOwnership: "/api/v0/codeowners/ownership",
  serviceCatalogCorrelations: "/api/v0/service-catalog/correlations",
} as const;

function asRecord(v: unknown): Record<string, unknown> | null {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : null;
}

function asArray(v: unknown): readonly unknown[] {
  return Array.isArray(v) ? v : [];
}

function str(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

function num(v: unknown, fallback = 0): number {
  return typeof v === "number" && Number.isFinite(v) ? v : fallback;
}

function strArray(v: unknown): readonly string[] {
  return asArray(v)
    .filter((item): item is string => typeof item === "string")
    .map((s) => s.trim())
    .filter(Boolean);
}

function clampInt(value: number | undefined, fallback: number, min: number, max: number): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

function isCallerAbort(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  return err instanceof DOMException && err.name === "AbortError";
}

function extractError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message || fallback;
  if (err instanceof EshuApiHttpError) return err.message || fallback;
  if (err instanceof Error && err.message.trim() !== "") return err.message;
  return fallback;
}

function appendParam(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = value?.trim() ?? "";
  if (trimmed !== "") params.set(key, trimmed);
}

function normalizeCorrelation(raw: unknown): CatalogCorrelationRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  const correlationId = str(r.correlation_id);
  if (!correlationId) return null;
  return {
    candidateRepositoryIds: strArray(r.candidate_repository_ids),
    correlationId,
    displayName: str(r.display_name),
    driftKind: str(r.drift_kind),
    driftStatus: str(r.drift_status),
    entityRef: str(r.entity_ref),
    entityType: str(r.entity_type),
    evidenceFactIds: strArray(r.evidence_fact_ids),
    lifecycle: str(r.lifecycle),
    outcome: str(r.outcome) || "unknown",
    ownerRef: str(r.owner_ref),
    provenanceOnly: r.provenance_only === true,
    provider: str(r.provider),
    reason: str(r.reason),
    repositoryId: str(r.repository_id),
    requiredAnchorKeys: strArray(r.required_anchor_keys),
    serviceId: str(r.service_id),
    tier: str(r.tier),
    workloadId: str(r.workload_id),
  };
}

function normalizeEvidenceSummary(raw: unknown): CatalogEvidenceSummaryData | null {
  const r = asRecord(raw);
  if (!r) return null;
  const local = asRecord(r.local_descriptors) ?? {};
  const ext = asRecord(r.external_catalog_confirmation) ?? {};
  const facts = asArray(local.facts)
    .map((item): CatalogLocalDescriptorFactRow | null => {
      const f = asRecord(item);
      if (!f) return null;
      return {
        entityRef: str(f.entity_ref),
        factId: str(f.fact_id),
        factKind: str(f.fact_kind),
        provider: str(f.provider),
        sourceUri: str(f.source_uri),
      };
    })
    .filter((f): f is CatalogLocalDescriptorFactRow => f !== null);
  return {
    externalCatalogConfirmation: {
      count: num(ext.count),
      reason: str(ext.reason),
      state: str(ext.state) || "missing",
      truncated: ext.truncated === true,
    },
    localDescriptors: {
      count: num(local.count),
      facts,
      providers: strArray(local.providers),
      reason: str(local.reason),
      sourceUris: strArray(local.source_uris),
      state: str(local.state) || "not_checked",
      truncated: local.truncated === true,
    },
    reason: str(r.reason),
  };
}

export function normalizeCatalogCorrelationsPage(raw: unknown): CatalogCorrelationsPageData {
  const rec = asRecord(raw) ?? {};
  const correlations = asArray(rec.correlations)
    .map(normalizeCorrelation)
    .filter((x): x is CatalogCorrelationRow => x !== null);
  const missingEvidence = asArray(rec.missing_evidence)
    .map((item): CatalogMissingEvidenceRow | null => {
      const m = asRecord(item);
      if (!m) return null;
      return { class: str(m.class), reason: str(m.reason) };
    })
    .filter((x): x is CatalogMissingEvidenceRow => x !== null);
  const nextCursor = asRecord(rec.next_cursor);
  const pgNext = asRecord(asRecord(rec.pagination)?.next_args);
  const nextId = str(nextCursor?.after_correlation_id) || str(pgNext?.after_correlation_id) || null;
  return {
    correlations,
    count: num(rec.count, correlations.length),
    evidenceSummary: normalizeEvidenceSummary(rec.evidence_summary),
    limit: num(rec.limit, 25),
    missingEvidence,
    nextAfterCorrelationId: rec.truncated === true ? nextId : null,
    truncated: rec.truncated === true,
  };
}

function normalizePathOverride(raw: unknown): CodeownersPathOverrideRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    orderIndex: num(r.order_index),
    owners: strArray(r.owners),
    pattern: str(r.pattern),
    sourcePath: str(r.source_path),
  };
}

export function normalizeCodeownersBulkPage(raw: unknown): CodeownersBulkPageData {
  const rec = asRecord(raw) ?? {};
  const repositories = asArray(rec.repositories)
    .map((item): CodeownersRepoSummaryRow | null => {
      const r = asRecord(item);
      if (!r) return null;
      const repositoryId = str(r.repository_id);
      if (!repositoryId) return null;
      return {
        defaultOwners: strArray(r.default_owners),
        hasCodeowners: r.has_codeowners === true,
        pathOverrideOwners: asArray(r.path_override_owners)
          .map(normalizePathOverride)
          .filter((x): x is CodeownersPathOverrideRow => x !== null),
        repositoryId,
        repositoryName: str(r.repository_name),
        ruleCount: num(r.rule_count),
      };
    })
    .filter((x): x is CodeownersRepoSummaryRow => x !== null);
  const nextCursor = asRecord(rec.next_cursor);
  const pgNext = asRecord(asRecord(rec.pagination)?.next_args);
  const nextRepo = str(nextCursor?.after_repository_id) || str(pgNext?.after_repository_id) || null;
  return {
    count: num(rec.count, repositories.length),
    limit: num(rec.limit, 50),
    nextAfterRepositoryId: rec.truncated === true ? nextRepo : null,
    repositories,
    truncated: rec.truncated === true,
  };
}

function readRuleCursor(raw: unknown): CodeownersRuleCursor | null {
  const r = asRecord(raw);
  if (!r) return null;
  const idx = r.after_order_index;
  const pat = str(r.after_pattern);
  const ref = str(r.after_ref);
  if (typeof idx !== "number" || !Number.isFinite(idx) || idx < 0 || !pat || !ref) return null;
  return { afterOrderIndex: Math.trunc(idx), afterPattern: pat, afterRef: ref };
}

export function normalizeCodeownersRepoRulesPage(raw: unknown): CodeownersRepoRulesPageData {
  const rec = asRecord(raw) ?? {};
  const ownership = asArray(rec.ownership)
    .map((item): CodeownersRuleRow | null => {
      const r = asRecord(item);
      if (!r) return null;
      return {
        orderIndex: num(r.order_index),
        ownerRef: str(r.owner_ref),
        pattern: str(r.pattern),
        sourcePath: str(r.source_path),
      };
    })
    .filter((x): x is CodeownersRuleRow => x !== null);
  const effRec = asRecord(rec.effective_owner);
  const effOwnerRef = str(effRec?.owner_ref);
  const effSource = str(effRec?.source);
  const effectiveOwner: EffectiveOwnerInfo | null =
    effOwnerRef || effSource ? { ownerRef: effOwnerRef, source: effSource } : null;
  const nextCursor =
    rec.truncated === true
      ? (readRuleCursor(rec.next_cursor) ?? readRuleCursor(asRecord(rec.pagination)?.next_args))
      : null;
  return {
    count: num(rec.count, ownership.length),
    defaultOwners: strArray(rec.default_owners),
    effectiveOwner,
    limit: num(rec.limit, 50),
    nextCursor,
    ownership,
    repositoryId: str(rec.repository_id),
    truncated: rec.truncated === true,
  };
}

async function fetchSingle<TData>(
  client: EshuApiClient,
  path: string,
  normalize: (raw: unknown) => TData,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<CatalogSectionPage<TData>> {
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.get<unknown>(path, { signal: options.signal })
        : await client.get<unknown>(path);
    if (envelope.error) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null || envelope.data === undefined) {
      throw new Error("Eshu envelope success response is missing data");
    }
    return { data: normalize(envelope.data), truth: envelope.truth ?? null };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractError(err, fallbackError));
  }
}

export function normalizeCatalogInventoryPage(
  raw: unknown,
  truth: EshuTruth | null,
): CatalogInventoryPageData {
  const c = (asRecord(raw) ?? {}) as CatalogResponse;
  const source = c.workloads && c.workloads.length > 0 ? c.workloads : (c.services ?? []);
  const lvl = truth?.level ?? "exact";
  const fresh = truth?.freshness.state ?? "fresh";
  const services = mapCatalogRecordsToServiceRows(source, lvl, fresh);
  const limit = num(c.limit, 50);
  const offset = num(c.offset, 0);
  const workloadsTruncated =
    c.workloads_truncated !== undefined ? c.workloads_truncated === true : c.truncated === true;
  const truncated = c.truncated === true || workloadsTruncated;
  const nextOffset =
    workloadsTruncated && typeof c.next_offset === "number" && Number.isFinite(c.next_offset)
      ? Math.trunc(c.next_offset)
      : null;
  return {
    count: num(c.count, services.length),
    limit,
    limitations: strArray(c.limitations),
    nextOffset,
    offset,
    services,
    truncated,
    workloadsTruncated,
  };
}

export async function loadCatalogInventoryPage(
  client: EshuApiClient,
  query: CatalogInventoryQuery = {},
  options?: EshuApiRequestOptions,
): Promise<CatalogSectionPage<CatalogInventoryPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 5000)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 10000)));
  const path = `${catalogWorkbenchPaths.catalog}?${params.toString()}`;
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.get<unknown>(path, { signal: options.signal })
        : await client.get<unknown>(path);
    if (envelope.error) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null || envelope.data === undefined) {
      throw new Error("Eshu envelope success response is missing data");
    }
    const truth = envelope.truth ?? null;
    return { data: normalizeCatalogInventoryPage(envelope.data, truth), truth };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractError(err, "failed to load catalog page"));
  }
}

export async function loadCatalogCorrelationsPage(
  client: EshuApiClient,
  query: CatalogCorrelationsQuery,
  options?: EshuApiRequestOptions,
): Promise<CatalogSectionPage<CatalogCorrelationsPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendParam(params, "scope_id", query.scopeId);
  appendParam(params, "provider", query.provider);
  appendParam(params, "entity_ref", query.entityRef);
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "service_id", query.serviceId);
  appendParam(params, "workload_id", query.workloadId);
  appendParam(params, "owner_ref", query.ownerRef);
  appendParam(params, "outcome", query.outcome);
  appendParam(params, "drift_status", query.driftStatus);
  appendParam(params, "after_correlation_id", query.afterCorrelationId);
  return fetchSingle(
    client,
    `${catalogWorkbenchPaths.serviceCatalogCorrelations}?${params.toString()}`,
    normalizeCatalogCorrelationsPage,
    "failed to load service catalog correlations",
    options,
  );
}

export async function loadCodeownersBulkPage(
  client: EshuApiClient,
  query: CodeownersBulkQuery = {},
  options?: EshuApiRequestOptions,
): Promise<CatalogSectionPage<CodeownersBulkPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  appendParam(params, "owner_ref", query.ownerRef);
  appendParam(params, "after_repository_id", query.afterRepositoryId);
  const cleanedIds = (query.repositoryIds ?? []).map((id) => id.trim()).filter(Boolean);
  if (cleanedIds.length > 0) params.set("repository_ids", cleanedIds.join(","));
  return fetchSingle(
    client,
    `${catalogWorkbenchPaths.codeownersOwnership}?${params.toString()}`,
    normalizeCodeownersBulkPage,
    "failed to load CODEOWNERS repository summaries",
    options,
  );
}

export async function loadCodeownersRepoRulesPage(
  client: EshuApiClient,
  query: CodeownersRepoRulesQuery,
  options?: EshuApiRequestOptions,
): Promise<CatalogSectionPage<CodeownersRepoRulesPageData>> {
  const params = new URLSearchParams();
  params.set("repository_id", query.repositoryId.trim());
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  if (query.cursor) {
    params.set("after_order_index", String(Math.max(0, Math.trunc(query.cursor.afterOrderIndex))));
    params.set("after_pattern", query.cursor.afterPattern);
    params.set("after_ref", query.cursor.afterRef);
  }
  return fetchSingle(
    client,
    `${catalogWorkbenchPaths.codeownersOwnership}?${params.toString()}`,
    normalizeCodeownersRepoRulesPage,
    "failed to load repository CODEOWNERS rules",
    options,
  );
}
