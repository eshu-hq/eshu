// api/secretsIamNormalize.ts
// Wire decoders and error/abort helpers for the 5 /api/v0/secrets-iam/* routes.

import type {
  BucketCountWire,
  GrantPostureWire,
  PostureGapsWire,
  PrivilegeObservationsWire,
  SecretAccessPathsWire,
  SecretsIamBucketCount,
  SecretsIamGrantPosture,
  SecretsIamPostureGaps,
  SecretsIamPostureSummary,
  SecretsIamPrivilegeObservations,
  SecretsIamSecretAccessPaths,
  SecretsIamTrustChains,
  SummaryWire,
  TrustChainsWire,
} from "./secretsIamTypes";

export function isCallerAbort(error: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  return (
    typeof error === "object" &&
    error !== null &&
    "name" in error &&
    (error as { readonly name?: unknown }).name === "AbortError"
  );
}

export function extractSecretsIamError(error: unknown, fallback: string): string {
  if (error instanceof Error && error.message.trim() !== "") return error.message;
  if (
    typeof error === "object" &&
    error !== null &&
    "message" in error &&
    typeof (error as { readonly message?: unknown }).message === "string"
  ) {
    const msg = (error as { readonly message: string }).message.trim();
    if (msg !== "") return msg;
  }
  return fallback;
}

export function nonEmpty(value: string | undefined): string {
  return value?.trim() ?? "";
}

export function clampInt(
  value: number | undefined,
  fallback: number,
  min: number,
  max: number,
): number {
  if (value === undefined || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

function buckets(rows: readonly BucketCountWire[] | undefined): readonly SecretsIamBucketCount[] {
  return (rows ?? []).map((row) => ({
    bucket: row.bucket ?? "unknown",
    count: typeof row.count === "number" && Number.isFinite(row.count) ? row.count : 0,
  }));
}

function numOrZero(value: number | undefined): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function normalizeGrantPosture(
  wire: GrantPostureWire | null | undefined,
): SecretsIamGrantPosture | null {
  if (!wire || typeof wire !== "object") return null;
  return {
    crossAccountGrants: numOrZero(wire.cross_account_grants),
    grantsByOutcome: buckets(wire.grants_by_outcome),
    grantsByResolutionMode: buckets(wire.grants_by_resolution_mode),
    publicGrants: numOrZero(wire.public_grants),
    servicePrincipalGrants: numOrZero(wire.service_principal_grants),
    totalGrants: numOrZero(wire.total_grants),
  };
}

export function normalizeSummary(wire: SummaryWire): SecretsIamPostureSummary {
  const summary = wire.summary ?? {};
  return {
    identityTrustChainsByState: buckets(summary.identity_trust_chains_by_state),
    postureGapsByGapType: buckets(summary.posture_gaps_by_gap_type),
    privilegeObservationsByRiskType: buckets(summary.privilege_observations_by_risk_type),
    privilegeObservationsBySeverity: buckets(summary.privilege_observations_by_severity),
    s3ExternalPrincipalGrantPosture: normalizeGrantPosture(
      summary.s3_external_principal_grant_posture,
    ),
    scopeId: wire.scope_id ?? "",
    secretAccessPathsByState: buckets(summary.secret_access_paths_by_state),
  };
}

export function normalizeTrustChains(wire: TrustChainsWire): SecretsIamTrustChains {
  const afterChainId = nonEmpty(wire.next_cursor?.after_chain_id);
  return {
    chains: (wire.identity_trust_chains ?? []).map((row) => ({
      chainId: row.chain_id ?? "",
      confidence: row.confidence ?? "",
      evidenceFactIds: row.evidence_fact_ids ?? [],
      iamRoleFingerprint: row.iam_role_fingerprint ?? "",
      missingEvidence: row.missing_evidence ?? [],
      serviceAccountJoinKey: row.service_account_join_key ?? "",
      sourceGenerations: row.source_generations ?? [],
      sourceScopes: row.source_scopes ?? [],
      state: row.state ?? "",
      vaultMountJoinKey: row.vault_mount_join_key ?? "",
      vaultPolicyJoinKeys: row.vault_policy_join_keys ?? [],
      vaultRoleJoinKey: row.vault_role_join_key ?? "",
      workloadKind: row.workload_kind ?? "",
      workloadObjectId: row.workload_object_id ?? "",
    })),
    count: numOrZero(wire.count),
    limit: numOrZero(wire.limit),
    nextCursor: afterChainId ? { afterChainId } : null,
    truncated: wire.truncated === true || afterChainId !== "",
  };
}

export function normalizePrivilegeObservations(
  wire: PrivilegeObservationsWire,
): SecretsIamPrivilegeObservations {
  const afterObservationId = nonEmpty(wire.next_cursor?.after_observation_id);
  return {
    count: numOrZero(wire.count),
    limit: numOrZero(wire.limit),
    nextCursor: afterObservationId ? { afterObservationId } : null,
    observations: (wire.privilege_posture_observations ?? []).map((row) => ({
      confidence: row.confidence ?? "",
      evidenceFactIds: row.evidence_fact_ids ?? [],
      observationId: row.observation_id ?? "",
      reason: row.reason ?? "",
      riskType: row.risk_type ?? "",
      severity: row.severity ?? "",
      state: row.state ?? "",
      subjectFingerprint: row.subject_fingerprint ?? "",
    })),
    truncated: wire.truncated === true || afterObservationId !== "",
  };
}

export function normalizeSecretAccessPaths(
  wire: SecretAccessPathsWire,
): SecretsIamSecretAccessPaths {
  const afterPathId = nonEmpty(wire.next_cursor?.after_path_id);
  return {
    count: numOrZero(wire.count),
    limit: numOrZero(wire.limit),
    nextCursor: afterPathId ? { afterPathId } : null,
    paths: (wire.secret_access_paths ?? []).map((row) => ({
      capabilities: row.capabilities ?? [],
      chainId: row.chain_id ?? "",
      confidence: row.confidence ?? "",
      evidenceFactIds: row.evidence_fact_ids ?? [],
      kvPathFingerprint: row.kv_path_fingerprint ?? "",
      pathId: row.path_id ?? "",
      state: row.state ?? "",
      vaultMountJoinKey: row.vault_mount_join_key ?? "",
      vaultPolicyJoinKey: row.vault_policy_join_key ?? "",
    })),
    truncated: wire.truncated === true || afterPathId !== "",
  };
}

export function normalizePostureGaps(wire: PostureGapsWire): SecretsIamPostureGaps {
  const afterGapId = nonEmpty(wire.next_cursor?.after_gap_id);
  return {
    count: numOrZero(wire.count),
    gaps: (wire.posture_gaps ?? []).map((row) => ({
      evidenceFactIds: row.evidence_fact_ids ?? [],
      gapId: row.gap_id ?? "",
      gapType: row.gap_type ?? "",
      missingEvidence: row.missing_evidence ?? [],
      reason: row.reason ?? "",
      serviceAccountJoinKey: row.service_account_join_key ?? "",
      state: row.state ?? "",
      unsupportedLayers: row.unsupported_layers ?? [],
    })),
    limit: numOrZero(wire.limit),
    nextCursor: afterGapId ? { afterGapId } : null,
    truncated: wire.truncated === true || afterGapId !== "",
  };
}
