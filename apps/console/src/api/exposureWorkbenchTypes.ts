// api/exposureWorkbenchTypes.ts
// Wire and normalized types for the 4 paginated Go exposure & attack-surface
// endpoints wired into the /exposure workbench (#12795):
//   - GET /api/v0/security/compute-posture/summary
//   - GET /api/v0/security/compute-posture
//   - GET /api/v0/security/network/security-groups
//   - GET /api/v0/security/edge/cloudflare

import type { EshuTruth } from "./envelope";

export const COMPUTE_POSTURE_GROUPS = [
  "exposure_tier",
  "platform",
  "account_id",
  "env",
  "resource_type",
  "eol_status",
] as const;
export type ComputePostureGroupBy = (typeof COMPUTE_POSTURE_GROUPS)[number];

export const COMPUTE_POSTURE_ENVS = ["PROD", "NON-PROD", "UNKNOWN"] as const;
export type ComputePostureEnv = (typeof COMPUTE_POSTURE_ENVS)[number];

export const COMPUTE_POSTURE_SCAN_STATUSES = [
  "ACTIVE",
  "INACTIVE",
  "UNSUPPORTED",
  "SUSPENDED",
  "TRUNCATED",
  "UNKNOWN",
] as const;
export type ComputePostureScanStatus = (typeof COMPUTE_POSTURE_SCAN_STATUSES)[number];

export const SECURITY_GROUP_RISKS = [
  "public_non_web",
  "public_all_egress",
  "ssh",
  "db_ports",
  "unused",
] as const;
export type SecurityGroupRisk = (typeof SECURITY_GROUP_RISKS)[number];

export const CLOUDFLARE_BYPASS_STATES = ["bypass_risk", "protected", "unknown"] as const;
export type CloudflareBypassState = (typeof CLOUDFLARE_BYPASS_STATES)[number];

export const CLOUDFLARE_EDGE_SECTIONS = [
  "all",
  "dns_records",
  "zones",
  "waf_rulesets",
  "access_apps",
] as const;
export type CloudflareEdgeSection = (typeof CLOUDFLARE_EDGE_SECTIONS)[number];

export interface ExposureSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

export interface ComputePostureFilterQuery {
  readonly accountId?: string;
  readonly env?: string;
  readonly eolOnly?: boolean;
  readonly exposureTier?: string;
  readonly fixAvailable?: boolean;
  readonly hasPublicExploit?: boolean;
  readonly imageDigest?: string;
  readonly platform?: string;
  readonly region?: string;
  readonly resourceType?: string;
  readonly scanStatus?: string;
}

export interface ComputePostureSummaryQuery extends ComputePostureFilterQuery {
  readonly groupBy?: ComputePostureGroupBy;
  readonly limit?: number;
  readonly offset?: number;
}

export interface ComputePostureListQuery extends ComputePostureFilterQuery {
  readonly limit?: number;
  readonly offset?: number;
}

export interface SecurityGroupsQuery {
  readonly accountId?: string;
  readonly includeRules?: boolean;
  readonly limit?: number;
  readonly offset?: number;
  readonly query?: string;
  readonly region?: string;
  readonly risk?: string;
}

export interface CloudflareEdgeQuery {
  readonly accountId?: string;
  readonly limit?: number;
  readonly offset?: number;
  readonly originBypassRisk?: boolean;
  readonly originBypassState?: string;
  readonly proxied?: boolean;
  readonly query?: string;
  readonly section?: CloudflareEdgeSection;
}

export interface ComputePostureTotals {
  readonly criticalCount: number;
  readonly criticalWithExploitAndFixCount: number;
  readonly eolResources: number;
  readonly fixAppDep: number;
  readonly fixKernelReboot: number;
  readonly fixOsUpdate: number;
  readonly highCount: number;
  readonly informationalCount: number;
  readonly lowCount: number;
  readonly mediumCount: number;
  readonly noFixYet: number;
  readonly publicExploitCount: number;
  readonly totalFindingsCount: number;
  readonly totalResources: number;
  readonly withFixAvailable: number;
  readonly withPublicExploit: number;
}

export interface ComputePostureGroupRow {
  readonly criticalCount: number;
  readonly eolResourceCount: number;
  readonly fixAppDep: number;
  readonly fixKernelReboot: number;
  readonly fixOsUpdate: number;
  readonly highCount: number;
  readonly key: string;
  readonly lowCount: number;
  readonly mediumCount: number;
  readonly noFixYet: number;
  readonly publicExploitCount: number;
  readonly resourceCount: number;
  readonly totalFindingsCount: number;
  readonly withFixAvailableCount: number;
  readonly withPublicExploitCount: number;
}

export interface ComputePostureSummaryData {
  readonly groupBy: string;
  readonly groups: readonly ComputePostureGroupRow[];
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly totals: ComputePostureTotals;
  readonly truncated: boolean;
}

export interface ComputePostureResourceRow {
  readonly accountAlias: string;
  readonly accountId: string;
  readonly criticalCount: number;
  readonly criticalWithExploitAndFixCount: number;
  readonly env: string;
  readonly eolStatus: string;
  readonly exposureSource: string;
  readonly exposureTier: string;
  readonly fixAppDep: number;
  readonly fixKernelReboot: number;
  readonly fixOsUpdate: number;
  readonly highCount: number;
  readonly imageDigest: string;
  readonly imageTags: readonly string[];
  readonly informationalCount: number;
  readonly lastScannedAt: string;
  readonly lowCount: number;
  readonly mediumCount: number;
  readonly noFixYet: number;
  readonly observedAt: string;
  readonly openInternetPorts: readonly number[];
  readonly platform: string;
  readonly provider: string;
  readonly publicExploitCount: number;
  readonly region: string;
  readonly repositoryName: string;
  readonly resourceArn: string;
  readonly resourceId: string;
  readonly resourceType: string;
  readonly scanStatus: string;
  readonly scanStatusReason: string;
  readonly sourceService: string;
  readonly totalFindingsCount: number;
  readonly truncated: boolean;
}

export interface ComputePosturePageData {
  readonly count: number;
  readonly items: readonly ComputePostureResourceRow[];
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scoped: boolean;
  readonly totalCount: number | null;
  readonly totalCountAccuracy: string;
  readonly truncated: boolean;
}

export interface SecurityGroupRuleRow {
  readonly direction: string;
  readonly endpoint: string;
  readonly endpointType: string;
  readonly fromPort: number | null;
  readonly ipProtocol: string;
  readonly isInternet: boolean;
  readonly ruleUid: string;
  readonly sourceKind: string;
  readonly toPort: number | null;
}

export interface SecurityGroupAttachmentRow {
  readonly eniId: string;
  readonly eniUid: string;
  readonly resourceId: string;
  readonly resourceName: string;
  readonly resourceType: string;
  readonly resourceUid: string;
}

export interface SecurityGroupRow {
  readonly accountId: string;
  readonly accountName: string;
  readonly arn: string;
  readonly attachedEniCount: number;
  readonly attachments: readonly SecurityGroupAttachmentRow[];
  readonly egressRuleCount: number;
  readonly egressRules: readonly SecurityGroupRuleRow[];
  readonly ingressRuleCount: number;
  readonly ingressRules: readonly SecurityGroupRuleRow[];
  readonly internetEgressCount: number;
  readonly internetIngressCount: number;
  readonly name: string;
  readonly region: string;
  readonly resourceId: string;
  readonly riskFlags: readonly string[];
  readonly uid: string;
}

export interface SecurityGroupsPageData {
  readonly count: number;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scoped: boolean;
  readonly securityGroups: readonly SecurityGroupRow[];
  readonly totalCount: number | null;
  readonly totalCountAccuracy: string;
  readonly totalMatched: number;
  readonly truncated: boolean;
}

export interface CloudflareSectionPageInfo {
  readonly count: number;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly totalCount: number | null;
  readonly totalCountAccuracy: string;
  readonly truncated: boolean;
}

export interface CloudflareDnsRecordRow {
  readonly accountId: string;
  readonly downstreamToxicHostCount: number;
  readonly matchedOriginUid: string;
  readonly name: string;
  readonly originBypassReason: string;
  readonly originBypassRisk: boolean;
  readonly originBypassState: string;
  readonly proxied: boolean;
  readonly resourceId: string;
  readonly state: string;
  readonly uid: string;
}

export interface CloudflareWafRuleSummaryRow {
  readonly action: string;
  readonly category: string;
  readonly description: string;
  readonly enabled: boolean;
  readonly expressionFingerprint: string;
  readonly ref: string;
  readonly ruleId: string;
}

export interface CloudflareResourceRefRow {
  readonly accountId: string;
  readonly actionCounts: Readonly<Record<string, number>>;
  readonly enabledRuleCount: number | null;
  readonly kind: string;
  readonly managedRulesetRefs: readonly string[];
  readonly name: string;
  readonly phase: string;
  readonly resourceId: string;
  readonly resourceType: string;
  readonly ruleCount: number | null;
  readonly ruleSummaries: readonly CloudflareWafRuleSummaryRow[];
  readonly ruleSummariesTruncated: boolean;
  readonly sourceFactId: string;
  readonly state: string;
  readonly uid: string;
  readonly zoneId: string;
  readonly zoneName: string;
  readonly zoneUid: string;
}

export interface CloudflareEdgeSummaryData {
  readonly accessAppsCount: number;
  readonly downstreamToxicHosts: number;
  readonly originBypassRisks: number;
  readonly protectedRecords: number;
  readonly proxiedRecords: number;
  readonly totalDnsRecords: number;
  readonly wafRulesetsCount: number;
  readonly zonesCount: number;
}

export interface CloudflareEdgePageData {
  readonly accessApps: readonly CloudflareResourceRefRow[];
  readonly count: number;
  readonly dnsRecords: readonly CloudflareDnsRecordRow[];
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scoped: boolean;
  readonly sectionPagination: Readonly<Record<string, CloudflareSectionPageInfo>>;
  readonly summary: CloudflareEdgeSummaryData;
  readonly totalCount: number | null;
  readonly totalCountAccuracy: string;
  readonly truncated: boolean;
  readonly wafRulesets: readonly CloudflareResourceRefRow[];
  readonly zones: readonly CloudflareResourceRefRow[];
}
