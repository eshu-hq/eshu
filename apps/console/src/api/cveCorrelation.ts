// api/cveCorrelation.ts
// Abortable loader for GET /api/v0/security/cve/{cve_id}/correlation.
// Normalizes the Go CVECorrelationResponse payload (go/internal/query/security/types.go)
// for the Vulnerability Detail Workbench's 6-stage correlation tab.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";
import {
  extractErrorMessage,
  isCallerAbort,
  num,
  sanitizeExternalHttpUrl,
  str,
  strList,
} from "./vulnerabilityNormalize";

export interface CorrelationVulnerabilitySummary {
  readonly cveId: string;
  readonly canonicalIds: readonly string[];
  readonly ghsaIds: readonly string[];
  readonly osvIds: readonly string[];
  readonly severityLabel: string | null;
  readonly cvssScore: number | null;
  readonly cvssVector: string | null;
  readonly epssProbability: string | null;
  readonly epssPercentile: string | null;
  readonly knownExploited: boolean;
  readonly kevDateAdded: string | null;
  readonly kevDueDate: string | null;
  readonly sources: readonly string[];
  readonly fixedVersions: readonly string[];
}

export interface CorrelationCodeImpactItem {
  readonly findingId: string;
  readonly repositoryId: string;
  readonly repositoryName: string;
  readonly packageId: string | null;
  readonly packageName: string | null;
  readonly ecosystem: string | null;
  readonly observedVersion: string | null;
  readonly fixedVersion: string | null;
  readonly impactStatus: string;
  readonly priorityBucket: string | null;
  readonly priorityScore: number | null;
  readonly knownExploited: boolean;
  readonly runtimeReachability: string | null;
  readonly subjectDigest: string | null;
  readonly imageRef: string | null;
  readonly workloadIds: readonly string[];
  readonly environments: readonly string[];
}

export interface CorrelationSecurityAlertItem {
  readonly reconciliationId: string;
  readonly provider: string | null;
  readonly providerAlertId: string | null;
  readonly providerState: string | null;
  readonly repositoryId: string | null;
  readonly repositoryName: string | null;
  readonly packageName: string | null;
  readonly manifestPath: string | null;
  readonly severity: string | null;
  readonly reconciliationStatus: string | null;
  readonly sourceUrl: string | null;
}

export interface CorrelationContainerImageItem {
  readonly identityId: string | null;
  readonly digest: string;
  readonly imageRef: string | null;
  readonly repositoryId: string | null;
  readonly sourceRepositoryIds: readonly string[];
  readonly sourceRevision: string | null;
  readonly sourceRevisionProvenance: string | null;
  readonly workloadIds: readonly string[];
  readonly outcome: string | null;
}

export interface CorrelationSbomAttachmentItem {
  readonly attachmentId: string;
  readonly subjectDigest: string | null;
  readonly documentId: string | null;
  readonly attachmentStatus: string | null;
  readonly verificationStatus: string | null;
  readonly artifactKind: string | null;
  readonly format: string | null;
  readonly componentCount: number | null;
}

export interface CorrelationCloudFindingItem {
  readonly uid: string;
  readonly provider: string | null;
  readonly sourceService: string | null;
  readonly accountId: string | null;
  readonly accountName: string | null;
  readonly region: string | null;
  readonly findingId: string | null;
  readonly findingType: string | null;
  readonly severityLabel: string | null;
  readonly recordState: string | null;
  readonly title: string | null;
  readonly lastSeenAt: string | null;
  readonly affectedResourceIds: readonly string[];
}

export interface CorrelationBlastRadiusHost {
  readonly findingUid: string;
  readonly ruleId: string | null;
  readonly title: string | null;
  readonly severity: string | null;
  readonly riskScore: number | null;
  readonly factorCount: number | null;
  readonly hostUid: string;
  readonly hostArn: string | null;
  readonly accountId: string | null;
  readonly region: string | null;
}

export interface CorrelationMissingBridge {
  readonly stage: string;
  readonly code: string;
  readonly detail: string;
}

export interface CorrelationSummary {
  readonly codeReposCount: number;
  readonly alertsCount: number;
  readonly containerImagesCount: number;
  readonly sbomAttachmentsCount: number;
  readonly cloudFindingsCount: number;
  readonly cloudAccounts: readonly string[];
  readonly toxicHostsCount: number;
  readonly correlatesCodeAndCloud: boolean;
}

export interface AdvisoryCveCorrelation {
  readonly cveId: string;
  readonly vulnerability: CorrelationVulnerabilitySummary | null;
  readonly codeImpact: readonly CorrelationCodeImpactItem[];
  readonly securityAlerts: readonly CorrelationSecurityAlertItem[];
  readonly containersAndSboms: {
    readonly containerImages: readonly CorrelationContainerImageItem[];
    readonly sbomAttachments: readonly CorrelationSbomAttachmentItem[];
  };
  readonly cloudRuntime: readonly CorrelationCloudFindingItem[];
  readonly blastRadius: readonly CorrelationBlastRadiusHost[];
  readonly missingBridges: readonly CorrelationMissingBridge[];
  readonly summary: CorrelationSummary;
  readonly scoped: boolean;
  readonly truth: EshuTruth | null;
}

function asRecords(value: unknown): Record<string, unknown>[] {
  if (!Array.isArray(value)) return [];
  return value.filter(
    (item): item is Record<string, unknown> => !!item && typeof item === "object",
  );
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function normalizeVulnerability(
  raw: Record<string, unknown> | null,
  fallbackCveId: string,
): CorrelationVulnerabilitySummary | null {
  if (!raw) return null;
  const canonicalSingle = str(raw.canonical_id);
  const canonicalIds = strList(raw.canonical_ids);
  return {
    cveId: str(raw.cve_id) ?? canonicalSingle ?? fallbackCveId,
    canonicalIds: canonicalIds.length > 0 ? canonicalIds : canonicalSingle ? [canonicalSingle] : [],
    ghsaIds: strList(raw.ghsa_ids),
    osvIds: strList(raw.osv_ids),
    severityLabel: str(raw.severity_label) ?? str(raw.severity),
    cvssScore: num(raw.cvss_score),
    cvssVector: str(raw.cvss_vector),
    epssProbability: str(raw.epss_probability),
    epssPercentile: str(raw.epss_percentile),
    knownExploited: raw.known_exploited === true || raw.kev === true,
    kevDateAdded: str(raw.kev_date_added),
    kevDueDate: str(raw.kev_due_date),
    sources: strList(raw.sources),
    fixedVersions: strList(raw.fixed_versions),
  };
}

function normalizeCodeImpact(list: Record<string, unknown>[]): CorrelationCodeImpactItem[] {
  return list.map((item, idx) => ({
    findingId: str(item.finding_id) ?? `code-impact-${idx}`,
    repositoryId: str(item.repository_id) ?? "",
    repositoryName: str(item.repository_name) ?? str(item.repository_id) ?? "unknown-repo",
    packageId: str(item.package_id),
    packageName: str(item.package_name) ?? str(item.package_id),
    ecosystem: str(item.ecosystem),
    observedVersion: str(item.observed_version),
    fixedVersion: str(item.fixed_version),
    impactStatus: str(item.impact_status) ?? "affected",
    priorityBucket: str(item.priority_bucket),
    priorityScore: num(item.priority_score),
    knownExploited: item.known_exploited === true,
    runtimeReachability: str(item.runtime_reachability),
    subjectDigest: str(item.subject_digest),
    imageRef: str(item.image_ref),
    workloadIds: strList(item.workload_ids),
    environments: strList(item.environments),
  }));
}

function normalizeSecurityAlerts(list: Record<string, unknown>[]): CorrelationSecurityAlertItem[] {
  return list.map((item, idx) => ({
    reconciliationId: str(item.reconciliation_id) ?? str(item.id) ?? `alert-${idx}`,
    provider: str(item.provider),
    providerAlertId: str(item.provider_alert_id),
    providerState: str(item.provider_state),
    repositoryId: str(item.repository_id),
    repositoryName: str(item.repository_name) ?? str(item.repository_id),
    packageName: str(item.package_name),
    manifestPath: str(item.manifest_path),
    severity: str(item.severity),
    reconciliationStatus: str(item.reconciliation_status),
    sourceUrl: sanitizeExternalHttpUrl(str(item.source_url)),
  }));
}

function normalizeContainerImages(
  list: Record<string, unknown>[],
): CorrelationContainerImageItem[] {
  return list.map((item, idx) => ({
    identityId: str(item.identity_id),
    digest: str(item.digest) ?? `digest-${idx}`,
    imageRef: str(item.image_ref),
    repositoryId: str(item.repository_id),
    sourceRepositoryIds: strList(item.source_repository_ids),
    sourceRevision: str(item.source_revision),
    sourceRevisionProvenance: str(item.source_revision_provenance),
    workloadIds: strList(item.workload_ids),
    outcome: str(item.outcome),
  }));
}

function normalizeSbomAttachments(
  list: Record<string, unknown>[],
): CorrelationSbomAttachmentItem[] {
  return list.map((item, idx) => ({
    attachmentId: str(item.attachment_id) ?? `sbom-${idx}`,
    subjectDigest: str(item.subject_digest),
    documentId: str(item.document_id),
    attachmentStatus: str(item.attachment_status),
    verificationStatus: str(item.verification_status),
    artifactKind: str(item.artifact_kind),
    format: str(item.format),
    componentCount: num(item.component_count),
  }));
}

function normalizeCloudFindings(list: Record<string, unknown>[]): CorrelationCloudFindingItem[] {
  return list.map((item, idx) => {
    const affected = asRecords(item.affected_resources)
      .map((r) => str(r.resource_id) ?? str(r.resource_arn) ?? str(r.resource_uid))
      .filter((v): v is string => v !== null);
    return {
      uid: str(item.uid) ?? `cloud-${idx}`,
      provider: str(item.provider),
      sourceService: str(item.source_service),
      accountId: str(item.account_id),
      accountName: str(item.account_name),
      region: str(item.region),
      findingId: str(item.finding_id),
      findingType: str(item.finding_type),
      severityLabel: str(item.severity_label) ?? str(item.severity),
      recordState: str(item.record_state),
      title: str(item.title),
      lastSeenAt: str(item.last_seen_at),
      affectedResourceIds: affected,
    };
  });
}

function normalizeBlastRadius(list: Record<string, unknown>[]): CorrelationBlastRadiusHost[] {
  return list.map((item, idx) => ({
    findingUid: str(item.finding_uid) ?? str(item.host_uid) ?? `toxic-${idx}`,
    ruleId: str(item.rule_id),
    title: str(item.title) ?? str(item.name),
    severity: str(item.severity),
    riskScore: num(item.risk_score),
    factorCount: num(item.factor_count),
    hostUid: str(item.host_uid) ?? `host-${idx}`,
    hostArn: str(item.host_arn),
    accountId: str(item.account_id),
    region: str(item.region),
  }));
}

function normalizeMissingBridges(list: Record<string, unknown>[]): CorrelationMissingBridge[] {
  return list.map((item) => ({
    stage: str(item.stage) ?? "correlation",
    code: str(item.code) ?? "missing_bridge",
    detail: str(item.detail) ?? "Evidence bridge unavailable.",
  }));
}

export async function loadAdvisoryCveCorrelation(
  client: EshuApiClient,
  cveId: string,
  options?: EshuApiRequestOptions,
): Promise<AdvisoryCveCorrelation> {
  const normalizedId = cveId.trim().toUpperCase();
  const path = `/api/v0/security/cve/${encodeURIComponent(normalizedId)}/correlation`;
  try {
    const env =
      options?.signal !== undefined
        ? await client.get<Record<string, unknown>>(path, { signal: options.signal })
        : await client.get<Record<string, unknown>>(path);
    if (env.error) throw new EshuEnvelopeError(env.error);
    const wire = asRecord(env.data);
    if (!wire) {
      throw new Error("CVE correlation response contained no payload");
    }
    const resolvedCveId = str(wire.cve_id) ?? normalizedId;
    const codeImpact = normalizeCodeImpact(asRecords(wire.code_impact));
    const securityAlerts = normalizeSecurityAlerts(asRecords(wire.security_alerts));
    const containersRaw = asRecord(wire.containers_and_sboms);
    const containerImages = normalizeContainerImages(asRecords(containersRaw?.container_images));
    const sbomAttachments = normalizeSbomAttachments(asRecords(containersRaw?.sbom_attachments));
    const cloudRuntime = normalizeCloudFindings(asRecords(wire.cloud_runtime));
    const blastRadius = normalizeBlastRadius(asRecords(wire.blast_radius));
    const missingBridges = normalizeMissingBridges(asRecords(wire.missing_bridges));

    const summaryRaw = asRecord(wire.summary);
    const affectedRepos = new Set(
      codeImpact
        .filter((c) => !c.impactStatus.toLowerCase().startsWith("not_affected"))
        .map((c) => c.repositoryId || c.repositoryName)
        .filter(Boolean),
    );
    const cloudAccountsFromFindings = [
      ...new Set(cloudRuntime.map((c) => c.accountId).filter((a): a is string => Boolean(a))),
    ].sort();
    const summary: CorrelationSummary = {
      codeReposCount: num(summaryRaw?.code_repos_count) ?? affectedRepos.size,
      alertsCount: num(summaryRaw?.alerts_count) ?? securityAlerts.length,
      containerImagesCount: num(summaryRaw?.container_images_count) ?? containerImages.length,
      sbomAttachmentsCount: num(summaryRaw?.sbom_attachments_count) ?? sbomAttachments.length,
      cloudFindingsCount: num(summaryRaw?.cloud_findings_count) ?? cloudRuntime.length,
      cloudAccounts:
        summaryRaw && Array.isArray(summaryRaw.cloud_accounts)
          ? strList(summaryRaw.cloud_accounts)
          : cloudAccountsFromFindings,
      toxicHostsCount: num(summaryRaw?.toxic_hosts_count) ?? blastRadius.length,
      correlatesCodeAndCloud:
        typeof summaryRaw?.correlates_code_and_cloud === "boolean"
          ? summaryRaw.correlates_code_and_cloud
          : affectedRepos.size > 0 && cloudRuntime.length > 0,
    };

    return {
      cveId: resolvedCveId,
      vulnerability: normalizeVulnerability(asRecord(wire.vulnerability), resolvedCveId),
      codeImpact,
      securityAlerts,
      containersAndSboms: { containerImages, sbomAttachments },
      cloudRuntime,
      blastRadius,
      missingBridges,
      summary,
      scoped: wire.scoped === true,
      truth: env.truth,
    };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractErrorMessage(err, "failed to load CVE correlation"));
  }
}
