// api/exposureWorkbench.ts
// Single-endpoint AbortSignal-aware loaders for the 4 paginated Go exposure &
// attack-surface endpoints (#12795):
//   - GET /api/v0/security/compute-posture/summary
//   - GET /api/v0/security/compute-posture
//   - GET /api/v0/security/network/security-groups
//   - GET /api/v0/security/edge/cloudflare

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  clampInt,
  extractExposureWorkbenchError,
  isCallerAbort,
  nonEmpty,
  normalizeCloudflareEdgePage,
  normalizeComputePosturePage,
  normalizeComputePostureSummary,
  normalizeSecurityGroupsPage,
} from "./exposureWorkbenchNormalize";
import type {
  CloudflareBypassState,
  CloudflareDnsRecordRow,
  CloudflareEdgePageData,
  CloudflareEdgeQuery,
  CloudflareEdgeSection,
  CloudflareResourceRefRow,
  ComputePostureEnv,
  ComputePostureFilterQuery,
  ComputePostureGroupBy,
  ComputePostureGroupRow,
  ComputePostureListQuery,
  ComputePosturePageData,
  ComputePostureResourceRow,
  ComputePostureScanStatus,
  ComputePostureSummaryData,
  ComputePostureSummaryQuery,
  ExposureSectionPage,
  SecurityGroupRisk,
  SecurityGroupRow,
  SecurityGroupRuleRow,
  SecurityGroupsPageData,
  SecurityGroupsQuery,
} from "./exposureWorkbenchTypes";

export {
  CLOUDFLARE_BYPASS_STATES,
  CLOUDFLARE_EDGE_SECTIONS,
  COMPUTE_POSTURE_ENVS,
  COMPUTE_POSTURE_GROUPS,
  COMPUTE_POSTURE_SCAN_STATUSES,
  SECURITY_GROUP_RISKS,
} from "./exposureWorkbenchTypes";

export type {
  CloudflareBypassState,
  CloudflareDnsRecordRow,
  CloudflareEdgePageData,
  CloudflareEdgeQuery,
  CloudflareEdgeSection,
  CloudflareResourceRefRow,
  ComputePostureEnv,
  ComputePostureFilterQuery,
  ComputePostureGroupBy,
  ComputePostureGroupRow,
  ComputePostureListQuery,
  ComputePosturePageData,
  ComputePostureResourceRow,
  ComputePostureScanStatus,
  ComputePostureSummaryData,
  ComputePostureSummaryQuery,
  ExposureSectionPage,
  SecurityGroupRisk,
  SecurityGroupRow,
  SecurityGroupRuleRow,
  SecurityGroupsPageData,
  SecurityGroupsQuery,
};

export const exposureWorkbenchPaths = {
  cloudflareEdge: "/api/v0/security/edge/cloudflare",
  computePosture: "/api/v0/security/compute-posture",
  computePostureSummary: "/api/v0/security/compute-posture/summary",
  securityGroups: "/api/v0/security/network/security-groups",
} as const;

function appendParam(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = nonEmpty(value);
  if (trimmed !== "") params.set(key, trimmed);
}

function appendBoolParam(params: URLSearchParams, key: string, value: boolean | undefined): void {
  if (typeof value === "boolean") params.set(key, value ? "true" : "false");
}

function appendSharedComputeFilters(
  params: URLSearchParams,
  query: ComputePostureFilterQuery,
): void {
  appendParam(params, "account_id", query.accountId);
  appendParam(params, "env", query.env);
  appendParam(params, "region", query.region);
  appendParam(params, "resource_type", query.resourceType);
  appendParam(params, "platform", query.platform);
  appendParam(params, "exposure_tier", query.exposureTier);
  appendParam(params, "image_digest", query.imageDigest);
  appendParam(params, "scan_status", query.scanStatus);
  appendBoolParam(params, "eol_only", query.eolOnly);
  appendBoolParam(params, "has_public_exploit", query.hasPublicExploit);
  appendBoolParam(params, "fix_available", query.fixAvailable);
}

async function fetchSingle<TData>(
  client: EshuApiClient,
  path: string,
  normalize: (raw: unknown) => TData,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<ExposureSectionPage<TData>> {
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.get<unknown>(path, { signal: options.signal })
        : await client.get<unknown>(path);
    if (envelope.error !== null) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null) throw new Error("Eshu envelope success response is missing data");
    return { data: normalize(envelope.data), truth: envelope.truth ?? null };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractExposureWorkbenchError(err, fallbackError));
  }
}

export async function loadComputePostureSummary(
  client: EshuApiClient,
  query: ComputePostureSummaryQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ExposureSectionPage<ComputePostureSummaryData>> {
  const params = new URLSearchParams();
  if (query.groupBy) params.set("group_by", query.groupBy);
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 100000)));
  appendSharedComputeFilters(params, query);
  return fetchSingle(
    client,
    `${exposureWorkbenchPaths.computePostureSummary}?${params.toString()}`,
    normalizeComputePostureSummary,
    "failed to load compute exposure posture summary",
    options,
  );
}

export async function loadComputePosturePage(
  client: EshuApiClient,
  query: ComputePostureListQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ExposureSectionPage<ComputePosturePageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 25, 1, 100)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 100000)));
  appendSharedComputeFilters(params, query);
  return fetchSingle(
    client,
    `${exposureWorkbenchPaths.computePosture}?${params.toString()}`,
    normalizeComputePosturePage,
    "failed to load compute exposure posture",
    options,
  );
}

export async function loadSecurityGroupsPage(
  client: EshuApiClient,
  query: SecurityGroupsQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ExposureSectionPage<SecurityGroupsPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 25, 1, 100)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 100000)));
  appendParam(params, "account_id", query.accountId);
  appendParam(params, "region", query.region);
  appendParam(params, "risk", query.risk);
  appendParam(params, "q", query.query);
  appendBoolParam(params, "include_rules", query.includeRules);
  return fetchSingle(
    client,
    `${exposureWorkbenchPaths.securityGroups}?${params.toString()}`,
    normalizeSecurityGroupsPage,
    "failed to load security groups posture",
    options,
  );
}

export async function loadCloudflareEdgePage(
  client: EshuApiClient,
  query: CloudflareEdgeQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ExposureSectionPage<CloudflareEdgePageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 25, 1, 100)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 100000)));
  appendParam(params, "section", query.section);
  appendParam(params, "account_id", query.accountId);
  appendParam(params, "origin_bypass_state", query.originBypassState);
  appendParam(params, "q", query.query);
  appendBoolParam(params, "proxied", query.proxied);
  appendBoolParam(params, "origin_bypass_risk", query.originBypassRisk);
  return fetchSingle(
    client,
    `${exposureWorkbenchPaths.cloudflareEdge}?${params.toString()}`,
    normalizeCloudflareEdgePage,
    "failed to load Cloudflare edge posture",
    options,
  );
}
