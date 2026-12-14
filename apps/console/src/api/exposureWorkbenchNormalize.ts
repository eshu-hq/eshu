// api/exposureWorkbenchNormalize.ts
// Defensive wire-to-UI normalizers and error helpers for the 4 paginated Go
// exposure & attack-surface endpoints (#12795).

import { EshuApiHttpError } from "./client";
import { EshuEnvelopeError } from "./envelope";
import type {
  CloudflareDnsRecordRow,
  CloudflareEdgePageData,
  CloudflareResourceRefRow,
  CloudflareSectionPageInfo,
  CloudflareWafRuleSummaryRow,
  ComputePostureGroupRow,
  ComputePosturePageData,
  ComputePostureResourceRow,
  ComputePostureSummaryData,
  ComputePostureTotals,
  SecurityGroupAttachmentRow,
  SecurityGroupRow,
  SecurityGroupRuleRow,
  SecurityGroupsPageData,
} from "./exposureWorkbenchTypes";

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

function optNum(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}

function strArray(v: unknown): readonly string[] {
  return asArray(v)
    .filter((item): item is string => typeof item === "string")
    .map((s) => s.trim())
    .filter(Boolean);
}

function numArray(v: unknown): readonly number[] {
  return asArray(v).filter(
    (item): item is number => typeof item === "number" && Number.isFinite(item),
  );
}

function countRecord(v: unknown): Readonly<Record<string, number>> {
  const rec = asRecord(v);
  if (!rec) return {};
  const out: Record<string, number> = {};
  for (const [k, raw] of Object.entries(rec)) {
    if (typeof raw === "number" && Number.isFinite(raw)) out[k] = raw;
  }
  return out;
}

export function nonEmpty(value: string | undefined): string {
  return value ? value.trim() : "";
}

export function clampInt(
  value: number | undefined,
  fallback: number,
  min: number,
  max: number,
): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

export function isCallerAbort(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  return err instanceof DOMException && err.name === "AbortError";
}

export function extractExposureWorkbenchError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message || fallback;
  if (err instanceof EshuApiHttpError) return err.message || fallback;
  if (err instanceof Error && err.message.trim() !== "") return err.message;
  return fallback;
}

function readNextOffset(
  rec: Record<string, unknown>,
  pg: Record<string, unknown> | null,
  allowCrossSectionNextArgs = false,
): number | null {
  const direct = optNum(rec.next_offset);
  if (direct !== null) return direct;
  const nextArgs = asRecord(pg?.next_args);
  if (
    !allowCrossSectionNextArgs &&
    typeof nextArgs?.section === "string" &&
    nextArgs.section.trim() !== ""
  ) {
    return null;
  }
  return optNum(nextArgs?.offset);
}

function normalizeTotals(raw: unknown): ComputePostureTotals {
  const r = asRecord(raw) ?? {};
  return {
    totalResources: num(r.total_resources),
    eolResources: num(r.eol_resources),
    withPublicExploit: num(r.with_public_exploit),
    withFixAvailable: num(r.with_fix_available),
    criticalCount: num(r.critical_count),
    highCount: num(r.high_count),
    mediumCount: num(r.medium_count),
    lowCount: num(r.low_count),
    informationalCount: num(r.informational_count),
    totalFindingsCount: num(r.total_findings_count),
    publicExploitCount: num(r.public_exploit_count),
    criticalWithExploitAndFixCount: num(r.critical_with_exploit_and_fix_count),
    fixOsUpdate: num(r.fix_os_update),
    fixKernelReboot: num(r.fix_kernel_reboot),
    fixAppDep: num(r.fix_app_dep),
    noFixYet: num(r.no_fix_yet),
  };
}

function normalizeGroup(raw: unknown): ComputePostureGroupRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    key: str(r.key),
    resourceCount: num(r.resource_count),
    eolResourceCount: num(r.eol_resource_count),
    withPublicExploitCount: num(r.with_public_exploit_count),
    withFixAvailableCount: num(r.with_fix_available_count),
    criticalCount: num(r.critical_count),
    highCount: num(r.high_count),
    mediumCount: num(r.medium_count),
    lowCount: num(r.low_count),
    totalFindingsCount: num(r.total_findings_count),
    publicExploitCount: num(r.public_exploit_count),
    fixOsUpdate: num(r.fix_os_update),
    fixKernelReboot: num(r.fix_kernel_reboot),
    fixAppDep: num(r.fix_app_dep),
    noFixYet: num(r.no_fix_yet),
  };
}

export function normalizeComputePostureSummary(raw: unknown): ComputePostureSummaryData {
  const rec = asRecord(raw) ?? {};
  const pg = asRecord(rec.pagination);
  return {
    totals: normalizeTotals(rec.totals),
    groupBy: str(rec.group_by),
    groups: asArray(rec.groups)
      .map(normalizeGroup)
      .filter((g): g is ComputePostureGroupRow => g !== null),
    limit: num(rec.limit, 50),
    offset: num(rec.offset, 0),
    nextOffset: readNextOffset(rec, pg),
    truncated: rec.truncated === true,
  };
}

function normalizeResource(raw: unknown): ComputePostureResourceRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    provider: str(r.provider),
    sourceService: str(r.source_service),
    accountId: str(r.account_id),
    accountAlias: str(r.account_alias),
    env: str(r.env),
    region: str(r.region),
    resourceType: str(r.resource_type),
    resourceId: str(r.resource_id),
    resourceArn: str(r.resource_arn),
    imageDigest: str(r.image_digest),
    imageTags: strArray(r.image_tags),
    repositoryName: str(r.repository_name),
    platform: str(r.platform),
    eolStatus: str(r.eol_status),
    exposureTier: str(r.exposure_tier),
    exposureSource: str(r.exposure_source),
    openInternetPorts: numArray(r.open_internet_ports),
    scanStatus: str(r.scan_status),
    scanStatusReason: str(r.scan_status_reason),
    truncated: r.truncated === true,
    criticalCount: num(r.critical_count),
    highCount: num(r.high_count),
    mediumCount: num(r.medium_count),
    lowCount: num(r.low_count),
    informationalCount: num(r.informational_count),
    totalFindingsCount: num(r.total_findings_count),
    publicExploitCount: num(r.public_exploit_count),
    criticalWithExploitAndFixCount: num(r.critical_with_exploit_and_fix_count),
    fixOsUpdate: num(r.fix_os_update),
    fixKernelReboot: num(r.fix_kernel_reboot),
    fixAppDep: num(r.fix_app_dep),
    noFixYet: num(r.no_fix_yet),
    lastScannedAt: str(r.last_scanned_at),
    observedAt: str(r.observed_at),
  };
}

export function normalizeComputePosturePage(raw: unknown): ComputePosturePageData {
  const rec = asRecord(raw) ?? {};
  const pg = asRecord(rec.pagination);
  const items = asArray(rec.items)
    .map(normalizeResource)
    .filter((item): item is ComputePostureResourceRow => item !== null);
  return {
    items,
    count: num(rec.count, items.length),
    limit: num(rec.limit, 25),
    offset: num(rec.offset, 0),
    nextOffset: readNextOffset(rec, pg),
    truncated: rec.truncated === true,
    totalCount: optNum(pg?.total_count),
    totalCountAccuracy: str(pg?.total_count_accuracy),
    scoped: rec.scoped === true,
  };
}

function normalizeSgRule(raw: unknown): SecurityGroupRuleRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    ruleUid: str(r.rule_uid),
    direction: str(r.direction),
    ipProtocol: str(r.ip_protocol),
    fromPort: optNum(r.from_port),
    toPort: optNum(r.to_port),
    sourceKind: str(r.source_kind),
    endpoint: str(r.endpoint),
    endpointType: str(r.endpoint_type),
    isInternet: r.is_internet === true,
  };
}

function normalizeSgAttachment(raw: unknown): SecurityGroupAttachmentRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    eniUid: str(r.eni_uid),
    eniId: str(r.eni_id),
    resourceUid: str(r.resource_uid),
    resourceId: str(r.resource_id),
    resourceType: str(r.resource_type),
    resourceName: str(r.resource_name),
  };
}

function normalizeSecurityGroup(raw: unknown): SecurityGroupRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    uid: str(r.uid),
    arn: str(r.arn),
    resourceId: str(r.resource_id),
    name: str(r.name),
    accountId: str(r.account_id),
    accountName: str(r.account_name),
    region: str(r.region),
    riskFlags: strArray(r.risk_flags),
    ingressRuleCount: num(r.ingress_rule_count),
    egressRuleCount: num(r.egress_rule_count),
    internetIngressCount: num(r.internet_ingress_count),
    internetEgressCount: num(r.internet_egress_count),
    attachedEniCount: num(r.attached_eni_count),
    attachments: asArray(r.attachments)
      .map(normalizeSgAttachment)
      .filter((a): a is SecurityGroupAttachmentRow => a !== null),
    ingressRules: asArray(r.ingress_rules)
      .map(normalizeSgRule)
      .filter((x): x is SecurityGroupRuleRow => x !== null),
    egressRules: asArray(r.egress_rules)
      .map(normalizeSgRule)
      .filter((x): x is SecurityGroupRuleRow => x !== null),
  };
}

export function normalizeSecurityGroupsPage(raw: unknown): SecurityGroupsPageData {
  const rec = asRecord(raw) ?? {};
  const pg = asRecord(rec.pagination);
  const securityGroups = asArray(rec.security_groups)
    .map(normalizeSecurityGroup)
    .filter((sg): sg is SecurityGroupRow => sg !== null);
  return {
    securityGroups,
    count: num(rec.count, securityGroups.length),
    totalMatched: num(rec.total_matched, securityGroups.length),
    limit: num(rec.limit, 25),
    offset: num(rec.offset, 0),
    nextOffset: readNextOffset(rec, pg),
    truncated: rec.truncated === true,
    totalCount: optNum(pg?.total_count) ?? optNum(rec.total_matched),
    totalCountAccuracy: str(pg?.total_count_accuracy),
    scoped: rec.scoped === true,
  };
}

function normalizeCfDnsRecord(raw: unknown): CloudflareDnsRecordRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    uid: str(r.uid),
    resourceId: str(r.resource_id),
    name: str(r.name),
    accountId: str(r.account_id),
    state: str(r.state),
    proxied: r.proxied === true,
    originBypassState: str(r.origin_bypass_state),
    originBypassRisk: r.origin_bypass_risk === true,
    originBypassReason: str(r.origin_bypass_reason),
    matchedOriginUid: str(r.matched_origin_uid),
    downstreamToxicHostCount: num(r.downstream_toxic_host_count),
  };
}

function normalizeWafRuleSummary(raw: unknown): CloudflareWafRuleSummaryRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    ruleId: str(r.rule_id),
    ref: str(r.ref),
    action: str(r.action),
    enabled: r.enabled === true,
    description: str(r.description),
    category: str(r.category),
    expressionFingerprint: str(r.expression_fingerprint),
  };
}

function normalizeCfRef(raw: unknown): CloudflareResourceRefRow | null {
  const r = asRecord(raw);
  if (!r) return null;
  return {
    uid: str(r.uid),
    resourceId: str(r.resource_id),
    resourceType: str(r.resource_type),
    name: str(r.name),
    accountId: str(r.account_id),
    state: str(r.state),
    sourceFactId: str(r.source_fact_id),
    zoneId: str(r.zone_id),
    zoneName: str(r.zone_name),
    zoneUid: str(r.zone_uid),
    phase: str(r.phase),
    kind: str(r.kind),
    ruleCount: optNum(r.rule_count),
    enabledRuleCount: optNum(r.enabled_rule_count),
    actionCounts: countRecord(r.action_counts),
    managedRulesetRefs: strArray(r.managed_ruleset_refs),
    ruleSummaries: asArray(r.rule_summaries)
      .map(normalizeWafRuleSummary)
      .filter((x): x is CloudflareWafRuleSummaryRow => x !== null),
    ruleSummariesTruncated: r.rule_summaries_truncated === true,
  };
}

function normalizeSectionPage(raw: unknown): CloudflareSectionPageInfo | null {
  const r = asRecord(raw);
  if (!r) return null;
  const pg = asRecord(r.pagination);
  return {
    count: num(r.count),
    limit: num(r.limit, 25),
    offset: num(r.offset, 0),
    nextOffset: readNextOffset(r, pg, true),
    truncated: r.truncated === true,
    totalCount: optNum(pg?.total_count),
    totalCountAccuracy: str(pg?.total_count_accuracy),
  };
}

export function normalizeCloudflareEdgePage(raw: unknown): CloudflareEdgePageData {
  const rec = asRecord(raw) ?? {};
  const pg = asRecord(rec.pagination);
  const sum = asRecord(rec.summary) ?? {};
  const dnsRecords = asArray(rec.dns_records)
    .map(normalizeCfDnsRecord)
    .filter((x): x is CloudflareDnsRecordRow => x !== null);
  const zones = asArray(rec.zones)
    .map(normalizeCfRef)
    .filter((x): x is CloudflareResourceRefRow => x !== null);
  const wafRulesets = asArray(rec.waf_rulesets)
    .map(normalizeCfRef)
    .filter((x): x is CloudflareResourceRefRow => x !== null);
  const accessApps = asArray(rec.access_apps)
    .map(normalizeCfRef)
    .filter((x): x is CloudflareResourceRefRow => x !== null);
  const rawSec = asRecord(rec.section_pagination) ?? {};
  const sectionPagination: Record<string, CloudflareSectionPageInfo> = {};
  for (const [key, val] of Object.entries(rawSec)) {
    const parsed = normalizeSectionPage(val);
    if (parsed) sectionPagination[key] = parsed;
  }
  return {
    dnsRecords,
    zones,
    wafRulesets,
    accessApps,
    summary: {
      totalDnsRecords: num(sum.total_dns_records, dnsRecords.length),
      proxiedRecords: num(sum.proxied_records),
      originBypassRisks: num(sum.origin_bypass_risks),
      protectedRecords: num(sum.protected_records),
      zonesCount: num(sum.zones_count, zones.length),
      wafRulesetsCount: num(sum.waf_rulesets_count, wafRulesets.length),
      accessAppsCount: num(sum.access_apps_count, accessApps.length),
      downstreamToxicHosts: num(sum.downstream_toxic_hosts),
    },
    count: num(rec.count, dnsRecords.length),
    limit: num(rec.limit, 25),
    offset: num(rec.offset, 0),
    nextOffset: readNextOffset(rec, pg),
    truncated: rec.truncated === true,
    totalCount: optNum(pg?.total_count),
    totalCountAccuracy: str(pg?.total_count_accuracy),
    sectionPagination,
    scoped: rec.scoped === true,
  };
}
