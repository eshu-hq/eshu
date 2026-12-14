// api/findingsWorkbenchTypes.ts
// Wire and normalized types for the 4 paginated Go security findings &
// scanning alert endpoints (#12791):
//   - GET /api/v0/security/findings/summary
//   - GET /api/v0/security/findings
//   - GET /api/v0/supply-chain/code-scanning/alerts
//   - GET /api/v0/supply-chain/secret-scanning/alerts

import type { EshuTruth } from "./envelope";

export const SECURITY_FINDING_SEVERITIES = [
  "CRITICAL",
  "HIGH",
  "MEDIUM",
  "LOW",
  "INFORMATIONAL",
] as const;

export type SecurityFindingSeverity = (typeof SECURITY_FINDING_SEVERITIES)[number];

export const SECURITY_FINDING_STATUSES = ["ACTIVE", "ARCHIVED", "ALL"] as const;
export type SecurityFindingStatus = (typeof SECURITY_FINDING_STATUSES)[number];

export const SECURITY_FINDING_SORTS = ["severity", "last_seen_desc", "event_count_desc"] as const;
export type SecurityFindingSort = (typeof SECURITY_FINDING_SORTS)[number];

export const SECURITY_FINDING_SUMMARY_GROUPS = [
  "account_id",
  "source_service",
  "severity",
  "finding_type",
  "resource_type",
  "category",
] as const;
export type SecurityFindingSummaryGroupBy = (typeof SECURITY_FINDING_SUMMARY_GROUPS)[number];

export interface FindingsSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

export interface CloudFindingsFilterQuery {
  readonly accountId?: string;
  readonly category?: string;
  readonly dedupDelegatedAdmin?: boolean;
  readonly dedupedOnly?: boolean;
  readonly exploitAvailable?: boolean;
  readonly findingType?: string;
  readonly fixAvailable?: boolean;
  readonly region?: string;
  readonly severity?: string;
  readonly since?: string;
  readonly sourceService?: string;
  readonly status?: string;
}

export interface CloudFindingsSummaryQuery extends CloudFindingsFilterQuery {
  readonly groupBy?: SecurityFindingSummaryGroupBy;
  readonly limit?: number;
  readonly offset?: number;
}

export interface CloudFindingsListQuery extends CloudFindingsFilterQuery {
  readonly limit?: number;
  readonly offset?: number;
  readonly query?: string;
  readonly resource?: string;
  readonly sort?: SecurityFindingSort;
}

export interface CodeScanningAlertsQuery {
  readonly cursor?: string;
  readonly limit?: number;
  readonly provider?: string;
  readonly repositoryId?: string;
  readonly ruleId?: string;
  readonly scopeId?: string;
  readonly severity?: string;
  readonly state?: string;
}

export interface SecretScanningAlertsQuery {
  readonly cursor?: string;
  readonly limit?: number;
  readonly provider?: string;
  readonly repositoryId?: string;
  readonly resolution?: string;
  readonly scopeId?: string;
  readonly secretType?: string;
  readonly state?: string;
  readonly validity?: string;
}

export interface CloudFindingsSummaryGroupRow {
  readonly accountName: string;
  readonly bySeverity: Readonly<Record<string, number>>;
  readonly count: number;
  readonly crossToolDedupedCount: number;
  readonly exploitAvailableCount: number;
  readonly fixAvailableCount: number;
  readonly key: string;
}

export interface CloudFindingsSummaryData {
  readonly count: number;
  readonly groupBy: string;
  readonly groups: readonly CloudFindingsSummaryGroupRow[];
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly totalFindings: number;
  readonly totalGroups: number | null;
  readonly totals: {
    readonly crossToolDeduped: number;
    readonly exploitAvailable: number;
    readonly fixAvailable: number;
  };
  readonly truncated: boolean;
}

export interface CloudFindingAffectedResource {
  readonly resourceArn: string;
  readonly resourceId: string;
  readonly resourceType: string;
  readonly resourceUid: string;
}

export interface CloudFindingActionSummary {
  readonly blocked: boolean | null;
  readonly direction: string;
  readonly domain: string;
  readonly operation: string;
  readonly protocol: string;
  readonly remotePort: number | null;
  readonly serviceName: string;
}

export interface CloudFindingActorSummary {
  readonly accessKeyId: string;
  readonly principalArn: string;
  readonly principalType: string;
  readonly remoteAsn: string;
  readonly remoteCountry: string;
  readonly remoteIp: string;
  readonly userAgent: string;
}

export interface CloudSecurityFindingRow {
  readonly accountId: string;
  readonly accountName: string;
  readonly actionSummary: CloudFindingActionSummary | null;
  readonly actionType: string;
  readonly actorSummary: CloudFindingActorSummary | null;
  readonly affectedResources: readonly CloudFindingAffectedResource[];
  readonly category: string;
  readonly consoleUrl: string;
  readonly cveId: string;
  readonly dedupKey: string;
  readonly detectorId: string;
  readonly eventCount: number | null;
  readonly exploitAvailable: boolean | null;
  readonly findingArn: string;
  readonly findingId: string;
  readonly findingType: string;
  readonly firstSeenAt: string;
  readonly fixAvailable: boolean | null;
  readonly lastSeenAt: string;
  readonly productName: string;
  readonly provider: string;
  readonly recordState: string;
  readonly region: string;
  readonly severityLabel: string;
  readonly severityRank: number;
  readonly severityScore: number | null;
  readonly sourceService: string;
  readonly sourceServices: readonly string[];
  readonly title: string;
  readonly uid: string;
  readonly workflowStatus: string;
}

export interface CloudSecurityFindingsPageData {
  readonly count: number;
  readonly findings: readonly CloudSecurityFindingRow[];
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scoped: boolean;
  readonly totalCount: number | null;
  readonly totalCountAccuracy: string;
  readonly truncated: boolean;
}

export interface CodeScanningAlertItem {
  readonly alertKey: string;
  readonly category: string;
  readonly closedAt: string;
  readonly commitSha: string;
  readonly cwes: readonly string[];
  readonly dismissedReason: string;
  readonly endLine: number | null;
  readonly factId: string;
  readonly filePath: string;
  readonly observedAt: string;
  readonly provider: string;
  readonly providerAlertId: string;
  readonly providerAlertNumber: number | null;
  readonly providerCreatedAt: string;
  readonly providerRepositoryId: string;
  readonly providerUpdatedAt: string;
  readonly ref: string;
  readonly repositoryId: string;
  readonly repositoryName: string;
  readonly ruleId: string;
  readonly ruleName: string;
  readonly ruleSeverity: string;
  readonly scopeId: string;
  readonly severity: string;
  readonly sourceUrl: string;
  readonly startLine: number | null;
  readonly state: string;
  readonly toolName: string;
  readonly toolVersion: string;
}

export interface CodeScanningAlertsPageData {
  readonly alerts: readonly CodeScanningAlertItem[];
  readonly count: number;
  readonly limit: number;
  readonly nextCursor: string | null;
  readonly truncated: boolean;
}

export interface SecretScanningAlertItem {
  readonly alertKey: string;
  readonly closedAt: string;
  readonly commitSha: string;
  readonly endLine: number | null;
  readonly factId: string;
  readonly filePath: string;
  readonly locationType: string;
  readonly multiRepo: boolean | null;
  readonly observedAt: string;
  readonly provider: string;
  readonly providerAlertId: string;
  readonly providerAlertNumber: number | null;
  readonly providerCreatedAt: string;
  readonly providerRepositoryId: string;
  readonly providerUpdatedAt: string;
  readonly publiclyLeaked: boolean | null;
  readonly pushProtectionBypassed: boolean | null;
  readonly ref: string;
  readonly repositoryId: string;
  readonly repositoryName: string;
  readonly resolution: string;
  readonly scopeId: string;
  readonly secretType: string;
  readonly secretTypeDisplayName: string;
  readonly sourceUrl: string;
  readonly startLine: number | null;
  readonly state: string;
  readonly validity: string;
}

export interface SecretScanningAlertsPageData {
  readonly alerts: readonly SecretScanningAlertItem[];
  readonly count: number;
  readonly limit: number;
  readonly metadataOnly: boolean;
  readonly nextCursor: string | null;
  readonly truncated: boolean;
}
