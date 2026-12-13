import type {
  CICDCandidatePoolStatus,
  CICDCollectorReadiness,
  CICDEnvironmentEvidence,
  CICDEvidenceBlock,
  CICDEvidenceSummary,
  CICDRunArtifactEvidence,
  CICDRunCorrelationCount,
  CICDRunCorrelationInventory,
  CICDRunCorrelationPage,
  CICDRunCorrelationRow,
  CICDStaticWorkflowArtifacts,
} from "./cicdRunCorrelations";
import type {
  CICDCollectorReadinessState,
  CICDCollectorReadinessWire,
  CICDCountWire,
  CICDEvidenceBlockWire,
  CICDEvidenceSummaryWire,
  CICDInventoryWire,
  CICDListWire,
  CICDRunArtifactEvidenceWire,
  CICDRunCorrelationWire,
  CICDStaticWorkflowArtifactsWire,
} from "./cicdRunCorrelationsWireTypes";

export function normalizeCount(wire: CICDCountWire): CICDRunCorrelationCount {
  return {
    byEnvironment: wire.by_environment ?? {},
    byOutcome: wire.by_outcome ?? {},
    byProvider: wire.by_provider ?? {},
    scope: wire.scope ?? {},
    totalCorrelations: wire.total_correlations ?? 0,
  };
}

export function normalizeInventory(wire: CICDInventoryWire): CICDRunCorrelationInventory {
  return {
    buckets: (wire.buckets ?? []).map((bucket) => ({
      count: bucket.count ?? 0,
      dimension: nonEmpty(bucket.dimension),
      value: nonEmpty(bucket.value, "unlabeled"),
    })),
    count: wire.count ?? wire.buckets?.length ?? 0,
    groupBy: wire.group_by ?? "outcome",
    limit: wire.limit ?? 25,
    nextOffset: wire.next_offset ?? null,
    offset: wire.offset ?? 0,
    scope: wire.scope ?? {},
    truncated: wire.truncated ?? false,
  };
}

export function normalizePage(wire: CICDListWire): CICDRunCorrelationPage {
  return {
    collectorReadiness: normalizeCollectorReadiness(wire.collector_readiness),
    correlations: (wire.correlations ?? []).map(normalizeRow),
    count: wire.count ?? wire.correlations?.length ?? 0,
    evidenceSummary: normalizeEvidenceSummary(wire.evidence_summary),
    limit: wire.limit ?? 25,
    nextCursor: wire.next_cursor?.after_correlation_id
      ? { afterCorrelationId: wire.next_cursor.after_correlation_id }
      : null,
    truncated: wire.truncated ?? false,
  };
}

function normalizeCollectorReadiness(
  wire: CICDCollectorReadinessWire | undefined,
): CICDCollectorReadiness | null {
  if (wire === undefined || wire === null) return null;
  const state = normalizeReadinessState(wire.readiness_state);
  if (state === null) return null;
  return {
    collectorKind: nonEmpty(wire.collector_kind, "ci_cd_run"),
    counts: {
      resultsReturned: wire.counts?.results_returned ?? 0,
      resultsTruncated: wire.counts?.results_truncated ?? false,
    },
    readinessState: state,
  };
}

function normalizeReadinessState(value: string | undefined): CICDCollectorReadinessState | null {
  switch (value) {
    case "not_configured":
    case "ready_zero_results":
    case "ready_with_results":
    case "readiness_unavailable":
      return value;
    default:
      return null;
  }
}

function normalizeRow(wire: CICDRunCorrelationWire): CICDRunCorrelationRow {
  return {
    artifactDigest: nonEmpty(wire.artifact_digest),
    canonicalTarget: nonEmpty(wire.canonical_target),
    canonicalWrites: wire.canonical_writes ?? 0,
    commitSha: nonEmpty(wire.commit_sha),
    correlationId: nonEmpty(wire.correlation_id, "correlation"),
    correlationKind: nonEmpty(wire.correlation_kind),
    environment: nonEmpty(wire.environment),
    environmentEvidence: normalizeEnvironmentEvidence(wire.environment_evidence),
    evidenceFactIds: wire.evidence_fact_ids ?? [],
    imageRef: nonEmpty(wire.image_ref),
    outcome: nonEmpty(wire.outcome, "unresolved"),
    provider: nonEmpty(wire.provider),
    provenanceOnly: wire.provenance_only ?? false,
    reason: nonEmpty(wire.reason),
    repositoryId: nonEmpty(wire.repository_id),
    runAttempt: nonEmpty(wire.run_attempt),
    runId: nonEmpty(wire.run_id),
  };
}

function normalizeEnvironmentEvidence(value: string | undefined): CICDEnvironmentEvidence {
  return value === "deploy_event" || value === "declared" ? value : "";
}

function normalizeCandidatePoolStatus(value: string | undefined): CICDCandidatePoolStatus {
  return value === "unknown_at_limit" ? "unknown_at_limit" : "";
}

function normalizeEvidenceSummary(wire: CICDEvidenceSummaryWire | undefined): CICDEvidenceSummary {
  return {
    liveRunCorrelations: normalizeEvidenceBlock(wire?.live_run_correlations),
    missingEvidence: wire?.missing_evidence ?? [],
    reason: nonEmpty(wire?.reason),
    runArtifactEvidence: normalizeRunArtifactEvidence(wire?.run_artifact_evidence),
    staticWorkflowArtifacts: normalizeStaticWorkflowArtifacts(wire?.static_workflow_artifacts),
  };
}

function normalizeEvidenceBlock(wire: CICDEvidenceBlockWire | undefined): CICDEvidenceBlock {
  return {
    count: wire?.count ?? 0,
    reason: nonEmpty(wire?.reason),
    state: nonEmpty(wire?.state, "missing"),
    truncated: wire?.truncated ?? false,
  };
}

function normalizeRunArtifactEvidence(
  wire: CICDRunArtifactEvidenceWire | undefined,
): CICDRunArtifactEvidence {
  return {
    ...normalizeEvidenceBlock(wire),
    ambiguousCount: wire?.ambiguous_count ?? 0,
    artifactDigestCount: wire?.artifact_digest_count ?? 0,
    imageRefCount: wire?.image_ref_count ?? 0,
  };
}

function normalizeStaticWorkflowArtifacts(
  wire: CICDStaticWorkflowArtifactsWire | undefined,
): CICDStaticWorkflowArtifacts {
  return {
    ...normalizeEvidenceBlock(wire),
    ambiguousCount: wire?.ambiguous_count ?? 0,
    candidatePoolStatus: normalizeCandidatePoolStatus(wire?.candidate_pool_status),
    evidenceClass: nonEmpty(wire?.evidence_class),
    imageRefCount: wire?.image_ref_count ?? 0,
    paths: wire?.paths ?? [],
    unresolvedCount: wire?.unresolved_count ?? 0,
  };
}

export function nonEmpty(...values: readonly (string | undefined)[]): string {
  return values.find((value) => value !== undefined && value.trim().length > 0)?.trim() ?? "";
}
