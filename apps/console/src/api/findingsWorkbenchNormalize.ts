// api/findingsWorkbenchNormalize.ts
// Wire-response normalizers, error extraction, and caller-abort detection for
// the 4 paginated Go security findings & scanning alert routes (#12791).

import { EshuEnvelopeError } from "./envelope";
import type {
  CloudFindingActionSummary,
  CloudFindingActorSummary,
  CloudFindingAffectedResource,
  CloudFindingsSummaryData,
  CloudSecurityFindingRow,
  CloudSecurityFindingsPageData,
  CodeScanningAlertItem,
  CodeScanningAlertsPageData,
  SecretScanningAlertItem,
  SecretScanningAlertsPageData,
} from "./findingsWorkbenchTypes";

export function nonEmpty(value: string | undefined): string {
  return value === undefined ? "" : value.trim();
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
  if (!(err instanceof Error)) return false;
  return err.name === "AbortError" && signal !== undefined && signal.aborted;
}

export function extractFindingsWorkbenchError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message;
  if (err instanceof Error && err.message.trim() !== "") return err.message.trim();
  return fallback;
}

export function safeHttpsUrl(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed === "") return "";
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === "https:" ? parsed.toString() : "";
  } catch {
    return "";
  }
}

function asStr(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function asNum(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function asOptNum(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function asOptBool(value: unknown): boolean | null {
  return typeof value === "boolean" ? value : null;
}

function asRecord(value: unknown): Record<string, unknown> {
  if (value !== null && typeof value === "object" && !Array.isArray(value)) {
    return value as Record<string, unknown>;
  }
  return {};
}

function asRecordList(value: unknown): readonly Record<string, unknown>[] {
  if (!Array.isArray(value)) return [];
  const out: Record<string, unknown>[] = [];
  for (const item of value) {
    if (item !== null && typeof item === "object" && !Array.isArray(item)) {
      out.push(item as Record<string, unknown>);
    }
  }
  return out;
}

function asStrList(value: unknown): readonly string[] {
  if (!Array.isArray(value)) return [];
  const out: string[] = [];
  for (const item of value) {
    if (typeof item === "string" && item.trim() !== "") out.push(item.trim());
  }
  return out;
}

function asUpperNumberMap(value: unknown): Readonly<Record<string, number>> {
  const rec = asRecord(value);
  const out: Record<string, number> = {};
  for (const [k, raw] of Object.entries(rec)) {
    if (typeof raw === "number" && Number.isFinite(raw)) out[k.toUpperCase()] = raw;
  }
  return out;
}

export function normalizeCloudFindingsSummary(raw: unknown): CloudFindingsSummaryData {
  const wire = asRecord(raw);
  const groups = asRecordList(wire.groups).map((g) => ({
    key: asStr(g.key),
    accountName: asStr(g.account_name),
    count: asNum(g.count),
    bySeverity: asUpperNumberMap(g.by_severity),
    exploitAvailableCount: asNum(g.exploit_available_count),
    fixAvailableCount: asNum(g.fix_available_count),
    crossToolDedupedCount: asNum(g.cross_tool_deduped_count),
  }));
  const totals = asRecord(wire.totals);
  const pg = asRecord(wire.pagination);
  return {
    groupBy: asStr(wire.group_by) || "account_id",
    totalFindings: asNum(wire.total_findings, asNum(wire.total)),
    groups,
    count: asNum(wire.count, groups.length),
    limit: asNum(wire.limit, 50),
    offset: asNum(wire.offset, 0),
    nextOffset: asOptNum(wire.next_offset),
    totalGroups: asOptNum(pg.total_count),
    totals: {
      exploitAvailable: asNum(totals.exploit_available),
      fixAvailable: asNum(totals.fix_available),
      crossToolDeduped: asNum(totals.cross_tool_deduped),
    },
    truncated: wire.truncated === true,
  };
}

function normalizeActionSummary(raw: unknown): CloudFindingActionSummary | null {
  const rec = asRecord(raw);
  if (Object.keys(rec).length === 0) return null;
  return {
    serviceName: asStr(rec.service_name),
    operation: asStr(rec.operation),
    direction: asStr(rec.direction),
    protocol: asStr(rec.protocol),
    remotePort: asOptNum(rec.remote_port),
    domain: asStr(rec.domain),
    blocked: asOptBool(rec.blocked),
  };
}

function normalizeActorSummary(raw: unknown): CloudFindingActorSummary | null {
  const rec = asRecord(raw);
  if (Object.keys(rec).length === 0) return null;
  return {
    principalArn: asStr(rec.principal_arn),
    principalType: asStr(rec.principal_type),
    accessKeyId: asStr(rec.access_key_id),
    remoteIp: asStr(rec.remote_ip),
    remoteAsn: asStr(rec.remote_asn),
    remoteCountry: asStr(rec.remote_country),
    userAgent: asStr(rec.user_agent),
  };
}

function normalizeAffectedResource(raw: Record<string, unknown>): CloudFindingAffectedResource {
  return {
    resourceUid: asStr(raw.resource_uid || raw.uid),
    resourceType: asStr(raw.resource_type),
    resourceArn: asStr(raw.resource_arn),
    resourceId: asStr(raw.resource_id),
  };
}

function normalizeCloudFindingRow(raw: Record<string, unknown>): CloudSecurityFindingRow {
  const sourceService = asStr(raw.source_service || raw.source_tool);
  const sourceServices = asStrList(raw.source_services);
  return {
    uid: asStr(raw.uid || raw.finding_id),
    provider: asStr(raw.provider),
    sourceService,
    sourceServices:
      sourceServices.length > 0 ? sourceServices : sourceService ? [sourceService] : [],
    accountId: asStr(raw.account_id),
    accountName: asStr(raw.account_name),
    region: asStr(raw.region),
    findingId: asStr(raw.finding_id || raw.uid),
    dedupKey: asStr(raw.dedup_key),
    findingType: asStr(raw.finding_type),
    severityLabel: asStr(raw.severity_label || raw.severity).toUpperCase(),
    severityRank: asNum(raw.severity_rank),
    recordState: asStr(raw.record_state || raw.status),
    productName: asStr(raw.product_name),
    findingArn: asStr(raw.finding_arn),
    detectorId: asStr(raw.detector_id),
    category: asStr(raw.category),
    title: asStr(raw.title || raw.finding_type),
    severityScore: asOptNum(raw.severity_score),
    workflowStatus: asStr(raw.workflow_status),
    firstSeenAt: asStr(raw.first_seen_at || raw.first_seen),
    lastSeenAt: asStr(raw.last_seen_at || raw.last_seen),
    eventCount: asOptNum(raw.event_count),
    actionType: asStr(raw.action_type),
    actionSummary: normalizeActionSummary(raw.action_summary),
    actorSummary: normalizeActorSummary(raw.actor_summary),
    affectedResources: asRecordList(raw.affected_resources).map(normalizeAffectedResource),
    consoleUrl: safeHttpsUrl(asStr(raw.console_url)),
    cveId: asStr(raw.cve_id),
    exploitAvailable: asOptBool(raw.exploit_available),
    fixAvailable: asOptBool(raw.fix_available),
  };
}

export function normalizeCloudFindingsPage(raw: unknown): CloudSecurityFindingsPageData {
  const wire = asRecord(raw);
  const findings = asRecordList(wire.findings).map(normalizeCloudFindingRow);
  const limit = asNum(wire.limit, 50);
  const offset = asNum(wire.offset, 0);
  const truncated = wire.truncated === true;
  const pg = asRecord(wire.pagination);
  const nextArgs = asRecord(pg.next_args);
  const nextOffset =
    asOptNum(nextArgs.offset) ??
    (truncated && findings.length > 0 ? offset + findings.length : null);
  return {
    findings,
    count: asNum(wire.count, findings.length),
    limit,
    offset,
    truncated,
    nextOffset: nextOffset !== null && nextOffset <= 100000 ? nextOffset : null,
    totalCount: asOptNum(pg.total_count),
    totalCountAccuracy: asStr(pg.total_count_accuracy),
    scoped: wire.scoped === true,
  };
}

function normalizeCodeScanningAlert(raw: Record<string, unknown>): CodeScanningAlertItem {
  return {
    scopeId: asStr(raw.scope_id),
    provider: asStr(raw.provider),
    repositoryId: asStr(raw.repository_id),
    repositoryName: asStr(raw.repository_name),
    alertKey: asStr(raw.alert_key),
    factId: asStr(raw.fact_id),
    providerRepositoryId: asStr(raw.provider_repository_id),
    providerAlertId: asStr(raw.provider_alert_id),
    providerAlertNumber: asOptNum(raw.provider_alert_number),
    state: asStr(raw.state),
    severity: asStr(raw.severity),
    ruleId: asStr(raw.rule_id),
    ruleName: asStr(raw.rule_name),
    ruleSeverity: asStr(raw.rule_severity),
    cwes: asStrList(raw.cwes),
    toolName: asStr(raw.tool_name),
    toolVersion: asStr(raw.tool_version),
    category: asStr(raw.category),
    dismissedReason: asStr(raw.dismissed_reason),
    filePath: asStr(raw.file_path),
    startLine: asOptNum(raw.start_line),
    endLine: asOptNum(raw.end_line),
    commitSha: asStr(raw.commit_sha),
    ref: asStr(raw.ref),
    sourceUrl: safeHttpsUrl(asStr(raw.source_url)),
    providerCreatedAt: asStr(raw.provider_created_at),
    providerUpdatedAt: asStr(raw.provider_updated_at),
    closedAt: asStr(raw.closed_at),
    observedAt: asStr(raw.observed_at),
  };
}

export function normalizeCodeScanningAlertsPage(raw: unknown): CodeScanningAlertsPageData {
  const wire = asRecord(raw);
  const alerts = asRecordList(wire.alerts).map(normalizeCodeScanningAlert);
  const nextCursor = asStr(wire.next_cursor);
  return {
    alerts,
    count: asNum(wire.count, alerts.length),
    limit: asNum(wire.limit, 50),
    truncated: wire.truncated === true,
    nextCursor: nextCursor !== "" ? nextCursor : null,
  };
}

function normalizeSecretScanningAlert(raw: Record<string, unknown>): SecretScanningAlertItem {
  return {
    scopeId: asStr(raw.scope_id),
    provider: asStr(raw.provider),
    repositoryId: asStr(raw.repository_id),
    repositoryName: asStr(raw.repository_name),
    alertKey: asStr(raw.alert_key),
    factId: asStr(raw.fact_id),
    providerRepositoryId: asStr(raw.provider_repository_id),
    providerAlertId: asStr(raw.provider_alert_id),
    providerAlertNumber: asOptNum(raw.provider_alert_number),
    state: asStr(raw.state),
    secretType: asStr(raw.secret_type),
    secretTypeDisplayName: asStr(raw.secret_type_display_name),
    validity: asStr(raw.validity),
    resolution: asStr(raw.resolution),
    pushProtectionBypassed: asOptBool(raw.push_protection_bypassed),
    publiclyLeaked: asOptBool(raw.publicly_leaked),
    multiRepo: asOptBool(raw.multi_repo),
    locationType: asStr(raw.location_type),
    filePath: asStr(raw.file_path),
    startLine: asOptNum(raw.start_line),
    endLine: asOptNum(raw.end_line),
    commitSha: asStr(raw.commit_sha),
    ref: asStr(raw.ref),
    sourceUrl: safeHttpsUrl(asStr(raw.source_url)),
    providerCreatedAt: asStr(raw.provider_created_at),
    providerUpdatedAt: asStr(raw.provider_updated_at),
    closedAt: asStr(raw.closed_at),
    observedAt: asStr(raw.observed_at),
  };
}

export function normalizeSecretScanningAlertsPage(raw: unknown): SecretScanningAlertsPageData {
  const wire = asRecord(raw);
  const alerts = asRecordList(wire.alerts).map(normalizeSecretScanningAlert);
  const nextCursor = asStr(wire.next_cursor);
  return {
    alerts,
    count: asNum(wire.count, alerts.length),
    limit: asNum(wire.limit, 50),
    truncated: wire.truncated === true,
    metadataOnly: wire.metadata_only !== false,
    nextCursor: nextCursor !== "" ? nextCursor : null,
  };
}
