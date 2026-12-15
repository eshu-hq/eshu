// api/observabilityAssets.ts
// Fleet observability asset loaders (#12237):
//   - GET /api/v0/observability/dashboards
//   - GET /api/v0/observability/rules
//   - GET /api/v0/observability/signals
// Exact wire contracts in go/internal/query/openapi/paths/infrastructure/observability_assets.go.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";

export const OBSERVABILITY_ASSET_MIN_QUERY_LEN = 3;
export const OBSERVABILITY_ASSET_DEFAULT_LIMIT = 50;
export const OBSERVABILITY_ASSET_MAX_LIMIT = 200;

export type ObservabilityRuleKind = "alert_rule" | "recording_rule" | "active_alert";
export type ObservabilitySignalKind =
  | "log_stream"
  | "traced_service"
  | "service_graph_edge"
  | "scrape_target";

export interface ObservabilityAssetRow {
  readonly assetId: string;
  readonly assetKind: string;
  readonly provider: string;
  readonly sourceClass: string;
  readonly sourceInstanceId: string;
  readonly providerObjectUid: string;
  readonly title: string;
  readonly name: string;
  readonly folderTitle: string;
  readonly serviceName: string;
  readonly namespace: string;
  readonly environment: string;
  readonly clusterName: string;
  readonly state: string;
  readonly severity: string;
  readonly sanitizedUrl: string;
  readonly tags: readonly string[];
  readonly datasourceUids: readonly string[];
  readonly referencedMetrics: readonly string[];
  readonly labels: Readonly<Record<string, string>>;
  readonly observedAt: string;
  readonly scopeId: string;
}

export interface ObservabilityAssetPage {
  readonly rows: readonly ObservabilityAssetRow[];
  readonly count: number;
  readonly limit: number;
  readonly truncated: boolean;
  readonly nextCursor: string;
  readonly truth: EshuTruth | null;
}

export interface ObservabilityAssetQueryParams {
  readonly assetKind?: string;
  readonly q?: string;
  readonly provider?: string;
  readonly state?: string;
  readonly severity?: string;
  readonly namespace?: string;
  readonly serviceName?: string;
  readonly scopeId?: string;
  readonly workloadId?: string;
  readonly repoId?: string;
  readonly pagerdutyServiceId?: string;
  readonly cursor?: string;
  readonly limit?: number;
}

function asRecord(v: unknown): Record<string, unknown> {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : {};
}

function str(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

function intOrNull(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : null;
}

function strList(v: unknown): readonly string[] {
  if (!Array.isArray(v)) return [];
  return v.map((item) => str(item)).filter((item) => item.length > 0);
}

function strMap(v: unknown): Readonly<Record<string, string>> {
  const rec = asRecord(v);
  const out: Record<string, string> = {};
  for (const [key, val] of Object.entries(rec)) {
    const cleaned = str(val);
    if (cleaned.length > 0) out[key] = cleaned;
  }
  return out;
}

function clampLimit(raw: number | undefined): number {
  if (raw === undefined || !Number.isFinite(raw)) return OBSERVABILITY_ASSET_DEFAULT_LIMIT;
  return Math.max(1, Math.min(OBSERVABILITY_ASSET_MAX_LIMIT, Math.trunc(raw)));
}

function setParam(qs: URLSearchParams, key: string, raw: string | undefined): void {
  const value = raw?.trim() ?? "";
  if (value.length > 0) qs.set(key, value);
}

function buildQuery(params: ObservabilityAssetQueryParams): {
  readonly limit: number;
  readonly qs: URLSearchParams;
} {
  const limit = clampLimit(params.limit);
  const qs = new URLSearchParams({ limit: String(limit) });
  setParam(qs, "asset_kind", params.assetKind);
  const q = params.q?.trim() ?? "";
  if ([...q].length >= OBSERVABILITY_ASSET_MIN_QUERY_LEN) {
    qs.set("q", q);
  }
  setParam(qs, "provider", params.provider);
  setParam(qs, "state", params.state);
  setParam(qs, "severity", params.severity);
  setParam(qs, "namespace", params.namespace);
  setParam(qs, "service_name", params.serviceName);
  setParam(qs, "scope_id", params.scopeId);
  setParam(qs, "workload_id", params.workloadId);
  setParam(qs, "repo_id", params.repoId);
  setParam(qs, "pagerduty_service_id", params.pagerdutyServiceId);
  setParam(qs, "cursor", params.cursor);
  return { limit, qs };
}

function mapAssetRow(raw: Record<string, unknown>): ObservabilityAssetRow {
  const title = str(raw.title);
  const name = str(raw.name);
  const uid = str(raw.provider_object_uid);
  const assetId = str(raw.asset_id);
  return {
    assetId,
    assetKind: str(raw.asset_kind),
    provider: str(raw.provider),
    sourceClass: str(raw.source_class),
    sourceInstanceId: str(raw.source_instance_id),
    providerObjectUid: uid,
    title: title || name || uid || assetId,
    name: name || title || uid || assetId,
    folderTitle: str(raw.folder_title),
    serviceName: str(raw.service_name),
    namespace: str(raw.namespace),
    environment: str(raw.environment),
    clusterName: str(raw.cluster_name),
    state: str(raw.state),
    severity: str(raw.severity),
    sanitizedUrl: str(raw.sanitized_url),
    tags: strList(raw.tags),
    datasourceUids: strList(raw.datasource_uids),
    referencedMetrics: strList(raw.referenced_metrics),
    labels: strMap(raw.labels),
    observedAt: str(raw.observed_at),
    scopeId: str(raw.scope_id),
  };
}

async function fetchAssetPage(
  client: EshuApiClient,
  endpoint: string,
  listKey: "dashboards" | "rules" | "signals",
  params: ObservabilityAssetQueryParams,
  options?: EshuApiRequestOptions,
): Promise<ObservabilityAssetPage> {
  const { limit, qs } = buildQuery(params);
  const env = await client.get<unknown>(`${endpoint}?${qs.toString()}`, options);
  if (env.error !== null) {
    throw new EshuEnvelopeError(env.error);
  }
  if (env.data === null || env.data === undefined) {
    throw new Error("Eshu envelope success response is missing data");
  }
  const data = asRecord(env.data);
  const rawList = Array.isArray(data[listKey]) ? (data[listKey] as unknown[]) : [];
  const rows = rawList.map((item) => mapAssetRow(asRecord(item)));
  const pagination = asRecord(data.pagination);
  const cursorDirect = str(data.next_cursor);
  const cursorFromPage = str(pagination.next_cursor);
  const truncated =
    typeof data.truncated === "boolean"
      ? data.truncated
      : pagination.has_more === true || (cursorDirect || cursorFromPage).length > 0;
  return {
    rows,
    count: intOrNull(data.count) ?? rows.length,
    limit: intOrNull(data.limit) ?? limit,
    truncated,
    nextCursor: truncated ? cursorDirect || cursorFromPage : "",
    truth: env.truth,
  };
}

export function loadObservabilityDashboards(
  client: EshuApiClient,
  params: ObservabilityAssetQueryParams = {},
  options?: EshuApiRequestOptions,
): Promise<ObservabilityAssetPage> {
  return fetchAssetPage(client, "/api/v0/observability/dashboards", "dashboards", params, options);
}

export function loadObservabilityRules(
  client: EshuApiClient,
  params: ObservabilityAssetQueryParams = {},
  options?: EshuApiRequestOptions,
): Promise<ObservabilityAssetPage> {
  return fetchAssetPage(client, "/api/v0/observability/rules", "rules", params, options);
}

export function loadObservabilitySignals(
  client: EshuApiClient,
  params: ObservabilityAssetQueryParams = {},
  options?: EshuApiRequestOptions,
): Promise<ObservabilityAssetPage> {
  return fetchAssetPage(client, "/api/v0/observability/signals", "signals", params, options);
}
