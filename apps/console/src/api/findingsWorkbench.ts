// api/findingsWorkbench.ts
// Single-endpoint AbortSignal-aware loaders for the 4 paginated Go security
// findings & scanning alert routes (#12791):
//   - GET /api/v0/security/findings/summary
//   - GET /api/v0/security/findings
//   - GET /api/v0/supply-chain/code-scanning/alerts
//   - GET /api/v0/supply-chain/secret-scanning/alerts

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  clampInt,
  extractFindingsWorkbenchError,
  isCallerAbort,
  nonEmpty,
  normalizeCloudFindingsPage,
  normalizeCloudFindingsSummary,
  normalizeCodeScanningAlertsPage,
  normalizeSecretScanningAlertsPage,
} from "./findingsWorkbenchNormalize";
import type {
  CloudFindingsFilterQuery,
  CloudFindingsListQuery,
  CloudFindingsSummaryData,
  CloudFindingsSummaryGroupRow,
  CloudFindingsSummaryQuery,
  CloudSecurityFindingRow,
  CloudSecurityFindingsPageData,
  CodeScanningAlertItem,
  CodeScanningAlertsPageData,
  CodeScanningAlertsQuery,
  FindingsSectionPage,
  SecretScanningAlertItem,
  SecretScanningAlertsPageData,
  SecretScanningAlertsQuery,
  SecurityFindingSeverity,
  SecurityFindingSort,
  SecurityFindingStatus,
  SecurityFindingSummaryGroupBy,
} from "./findingsWorkbenchTypes";

export {
  SECURITY_FINDING_SEVERITIES,
  SECURITY_FINDING_SORTS,
  SECURITY_FINDING_STATUSES,
  SECURITY_FINDING_SUMMARY_GROUPS,
} from "./findingsWorkbenchTypes";

export type {
  CloudFindingsFilterQuery,
  CloudFindingsListQuery,
  CloudFindingsSummaryData,
  CloudFindingsSummaryGroupRow,
  CloudFindingsSummaryQuery,
  CloudSecurityFindingRow,
  CloudSecurityFindingsPageData,
  CodeScanningAlertItem,
  CodeScanningAlertsPageData,
  CodeScanningAlertsQuery,
  FindingsSectionPage,
  SecretScanningAlertItem,
  SecretScanningAlertsPageData,
  SecretScanningAlertsQuery,
  SecurityFindingSeverity,
  SecurityFindingSort,
  SecurityFindingStatus,
  SecurityFindingSummaryGroupBy,
};

export const findingsWorkbenchPaths = {
  cloudFindings: "/api/v0/security/findings",
  cloudFindingsSummary: "/api/v0/security/findings/summary",
  codeScanningAlerts: "/api/v0/supply-chain/code-scanning/alerts",
  secretScanningAlerts: "/api/v0/supply-chain/secret-scanning/alerts",
} as const;

function appendParam(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = nonEmpty(value);
  if (trimmed !== "") params.set(key, trimmed);
}

function appendBoolParam(params: URLSearchParams, key: string, value: boolean | undefined): void {
  if (typeof value === "boolean") params.set(key, value ? "true" : "false");
}

function appendSharedCloudFilters(params: URLSearchParams, query: CloudFindingsFilterQuery): void {
  appendParam(params, "account_id", query.accountId);
  appendParam(params, "region", query.region);
  appendParam(params, "source_service", query.sourceService);
  appendParam(params, "category", query.category);
  appendParam(params, "finding_type", query.findingType);
  appendParam(params, "severity", query.severity);
  appendParam(params, "status", query.status);
  appendParam(params, "since", query.since);
  appendBoolParam(params, "exploit_available", query.exploitAvailable);
  appendBoolParam(params, "fix_available", query.fixAvailable);
  appendBoolParam(params, "deduped_only", query.dedupedOnly);
  appendBoolParam(params, "dedup_delegated_admin", query.dedupDelegatedAdmin);
}

async function fetchSingle<TData>(
  client: EshuApiClient,
  path: string,
  normalize: (raw: unknown) => TData,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<FindingsSectionPage<TData>> {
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
    throw new Error(extractFindingsWorkbenchError(err, fallbackError));
  }
}

export async function loadCloudFindingsSummary(
  client: EshuApiClient,
  query: CloudFindingsSummaryQuery = {},
  options?: EshuApiRequestOptions,
): Promise<FindingsSectionPage<CloudFindingsSummaryData>> {
  const params = new URLSearchParams();
  params.set("group_by", query.groupBy ?? "account_id");
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 10000)));
  appendSharedCloudFilters(params, query);
  return fetchSingle(
    client,
    `${findingsWorkbenchPaths.cloudFindingsSummary}?${params.toString()}`,
    normalizeCloudFindingsSummary,
    "failed to load cloud security findings summary",
    options,
  );
}

export async function loadCloudFindingsPage(
  client: EshuApiClient,
  query: CloudFindingsListQuery = {},
  options?: EshuApiRequestOptions,
): Promise<FindingsSectionPage<CloudSecurityFindingsPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 100000)));
  appendSharedCloudFilters(params, query);
  appendParam(params, "resource", query.resource);
  appendParam(params, "q", query.query);
  appendParam(params, "sort", query.sort);
  return fetchSingle(
    client,
    `${findingsWorkbenchPaths.cloudFindings}?${params.toString()}`,
    normalizeCloudFindingsPage,
    "failed to load cloud security findings",
    options,
  );
}

export async function loadCodeScanningAlertsPage(
  client: EshuApiClient,
  query: CodeScanningAlertsQuery = {},
  options?: EshuApiRequestOptions,
): Promise<FindingsSectionPage<CodeScanningAlertsPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "state", query.state);
  appendParam(params, "severity", query.severity);
  appendParam(params, "rule_id", query.ruleId);
  appendParam(params, "provider", query.provider);
  appendParam(params, "scope_id", query.scopeId);
  appendParam(params, "cursor", query.cursor);
  return fetchSingle(
    client,
    `${findingsWorkbenchPaths.codeScanningAlerts}?${params.toString()}`,
    normalizeCodeScanningAlertsPage,
    "failed to load code scanning alerts",
    options,
  );
}

export async function loadSecretScanningAlertsPage(
  client: EshuApiClient,
  query: SecretScanningAlertsQuery = {},
  options?: EshuApiRequestOptions,
): Promise<FindingsSectionPage<SecretScanningAlertsPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "state", query.state);
  appendParam(params, "secret_type", query.secretType);
  appendParam(params, "validity", query.validity);
  appendParam(params, "resolution", query.resolution);
  appendParam(params, "provider", query.provider);
  appendParam(params, "scope_id", query.scopeId);
  appendParam(params, "cursor", query.cursor);
  return fetchSingle(
    client,
    `${findingsWorkbenchPaths.secretScanningAlerts}?${params.toString()}`,
    normalizeSecretScanningAlertsPage,
    "failed to load secret scanning alerts",
    options,
  );
}
