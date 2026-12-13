// api/secretsIamTypes.ts
// Domain, query, and wire types for the 5 Go /api/v0/secrets-iam/* read-model
// endpoints (go/internal/query/secrets/).

import type { EshuTruth } from "./envelope";

export type SecretsIamState =
  | "exact"
  | "partial"
  | "unresolved"
  | "stale"
  | "permission_hidden"
  | "unsupported";

export interface SecretsIamInput {
  readonly limit?: number;
  readonly scopeId?: string;
  readonly state?: string;
}

export interface SecretsIamSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

export interface SecretsIamReview {
  readonly input: Required<SecretsIamInput>;
  readonly postureGaps: SecretsIamSection<SecretsIamPostureGaps> | SecretsIamSkippedSection;
  readonly privilegeObservations:
    | SecretsIamSection<SecretsIamPrivilegeObservations>
    | SecretsIamSkippedSection;
  readonly secretAccessPaths:
    | SecretsIamSection<SecretsIamSecretAccessPaths>
    | SecretsIamSkippedSection;
  readonly summary: SecretsIamSection<SecretsIamPostureSummary> | SecretsIamSkippedSection;
  readonly trustChains: SecretsIamSection<SecretsIamTrustChains> | SecretsIamSkippedSection;
}

export type SecretsIamSection<TData> =
  | {
      readonly data: TData;
      readonly source: string;
      readonly status: "ready";
      readonly truth: EshuTruth | null;
    }
  | { readonly error: string; readonly source: string; readonly status: "unavailable" };

export interface SecretsIamSkippedSection {
  readonly reason: string;
  readonly source: string;
  readonly status: "skipped";
}

export interface SecretsIamBucketCount {
  readonly bucket: string;
  readonly count: number;
}

export interface SecretsIamGrantPosture {
  readonly crossAccountGrants: number;
  readonly grantsByOutcome: readonly SecretsIamBucketCount[];
  readonly grantsByResolutionMode: readonly SecretsIamBucketCount[];
  readonly publicGrants: number;
  readonly servicePrincipalGrants: number;
  readonly totalGrants: number;
}

export interface SecretsIamPostureSummary {
  readonly identityTrustChainsByState: readonly SecretsIamBucketCount[];
  readonly postureGapsByGapType: readonly SecretsIamBucketCount[];
  readonly privilegeObservationsByRiskType: readonly SecretsIamBucketCount[];
  readonly privilegeObservationsBySeverity: readonly SecretsIamBucketCount[];
  readonly s3ExternalPrincipalGrantPosture: SecretsIamGrantPosture | null;
  readonly scopeId: string;
  readonly secretAccessPathsByState: readonly SecretsIamBucketCount[];
}

export interface SecretsIamTrustChains {
  readonly chains: readonly SecretsIamTrustChain[];
  readonly count: number;
  readonly limit: number;
  readonly nextCursor: { readonly afterChainId?: string } | null;
  readonly truncated: boolean;
}

export interface SecretsIamTrustChain {
  readonly chainId: string;
  readonly confidence: string;
  readonly evidenceFactIds: readonly string[];
  readonly iamRoleFingerprint: string;
  readonly missingEvidence: readonly string[];
  readonly serviceAccountJoinKey: string;
  readonly sourceGenerations: readonly string[];
  readonly sourceScopes: readonly string[];
  readonly state: string;
  readonly vaultMountJoinKey: string;
  readonly vaultPolicyJoinKeys: readonly string[];
  readonly vaultRoleJoinKey: string;
  readonly workloadKind: string;
  readonly workloadObjectId: string;
}

export interface SecretsIamPrivilegeObservations {
  readonly count: number;
  readonly limit: number;
  readonly nextCursor: { readonly afterObservationId?: string } | null;
  readonly observations: readonly SecretsIamPrivilegeObservation[];
  readonly truncated: boolean;
}

export interface SecretsIamPrivilegeObservation {
  readonly confidence: string;
  readonly evidenceFactIds: readonly string[];
  readonly observationId: string;
  readonly reason: string;
  readonly riskType: string;
  readonly severity: string;
  readonly state: string;
  readonly subjectFingerprint: string;
}

export interface SecretsIamSecretAccessPaths {
  readonly count: number;
  readonly limit: number;
  readonly nextCursor: { readonly afterPathId?: string } | null;
  readonly paths: readonly SecretsIamSecretAccessPath[];
  readonly truncated: boolean;
}

export interface SecretsIamSecretAccessPath {
  readonly capabilities: readonly string[];
  readonly chainId: string;
  readonly confidence: string;
  readonly evidenceFactIds: readonly string[];
  readonly kvPathFingerprint: string;
  readonly pathId: string;
  readonly state: string;
  readonly vaultMountJoinKey: string;
  readonly vaultPolicyJoinKey: string;
}

export interface SecretsIamPostureGaps {
  readonly count: number;
  readonly gaps: readonly SecretsIamPostureGap[];
  readonly limit: number;
  readonly nextCursor: { readonly afterGapId?: string } | null;
  readonly truncated: boolean;
}

export interface SecretsIamPostureGap {
  readonly evidenceFactIds: readonly string[];
  readonly gapId: string;
  readonly gapType: string;
  readonly missingEvidence: readonly string[];
  readonly reason: string;
  readonly serviceAccountJoinKey: string;
  readonly state: string;
  readonly unsupportedLayers: readonly string[];
}

export interface TrustChainsQuery {
  readonly afterChainId?: string;
  readonly chainId?: string;
  readonly iamRoleFingerprint?: string;
  readonly limit?: number;
  readonly scopeId?: string;
  readonly serviceAccountJoinKey?: string;
  readonly state?: string;
  readonly workloadObjectId?: string;
}

export interface SecretAccessPathsQuery {
  readonly afterPathId?: string;
  readonly chainId?: string;
  readonly limit?: number;
  readonly pathId?: string;
  readonly scopeId?: string;
  readonly state?: string;
  readonly vaultMountJoinKey?: string;
}

export interface PrivilegeObservationsQuery {
  readonly afterObservationId?: string;
  readonly limit?: number;
  readonly observationId?: string;
  readonly riskType?: string;
  readonly scopeId?: string;
  readonly severity?: string;
  readonly state?: string;
}

export interface PostureGapsQuery {
  readonly afterGapId?: string;
  readonly gapId?: string;
  readonly gapType?: string;
  readonly limit?: number;
  readonly scopeId?: string;
  readonly serviceAccountJoinKey?: string;
  readonly state?: string;
}

export interface BucketCountWire {
  readonly bucket?: string;
  readonly count?: number;
}

export interface GrantPostureWire {
  readonly cross_account_grants?: number;
  readonly grants_by_outcome?: readonly BucketCountWire[];
  readonly grants_by_resolution_mode?: readonly BucketCountWire[];
  readonly public_grants?: number;
  readonly service_principal_grants?: number;
  readonly total_grants?: number;
}

export interface SummaryWire {
  readonly scope_id?: string;
  readonly summary?: {
    readonly identity_trust_chains_by_state?: readonly BucketCountWire[];
    readonly posture_gaps_by_gap_type?: readonly BucketCountWire[];
    readonly privilege_observations_by_risk_type?: readonly BucketCountWire[];
    readonly privilege_observations_by_severity?: readonly BucketCountWire[];
    readonly s3_external_principal_grant_posture?: GrantPostureWire | null;
    readonly secret_access_paths_by_state?: readonly BucketCountWire[];
  };
}

export interface TrustChainWire {
  readonly chain_id?: string;
  readonly confidence?: string;
  readonly evidence_fact_ids?: readonly string[];
  readonly iam_role_fingerprint?: string;
  readonly missing_evidence?: readonly string[];
  readonly service_account_join_key?: string;
  readonly source_generations?: readonly string[];
  readonly source_scopes?: readonly string[];
  readonly state?: string;
  readonly vault_mount_join_key?: string;
  readonly vault_policy_join_keys?: readonly string[];
  readonly vault_role_join_key?: string;
  readonly workload_kind?: string;
  readonly workload_object_id?: string;
}

export interface TrustChainsWire {
  readonly count?: number;
  readonly identity_trust_chains?: readonly TrustChainWire[];
  readonly limit?: number;
  readonly next_cursor?: { readonly after_chain_id?: string };
  readonly truncated?: boolean;
}

export interface PrivilegeObservationWire {
  readonly confidence?: string;
  readonly evidence_fact_ids?: readonly string[];
  readonly observation_id?: string;
  readonly reason?: string;
  readonly risk_type?: string;
  readonly severity?: string;
  readonly state?: string;
  readonly subject_fingerprint?: string;
}

export interface PrivilegeObservationsWire {
  readonly count?: number;
  readonly limit?: number;
  readonly next_cursor?: { readonly after_observation_id?: string };
  readonly privilege_posture_observations?: readonly PrivilegeObservationWire[];
  readonly truncated?: boolean;
}

export interface SecretAccessPathWire {
  readonly capabilities?: readonly string[];
  readonly chain_id?: string;
  readonly confidence?: string;
  readonly evidence_fact_ids?: readonly string[];
  readonly kv_path_fingerprint?: string;
  readonly path_id?: string;
  readonly state?: string;
  readonly vault_mount_join_key?: string;
  readonly vault_policy_join_key?: string;
}

export interface SecretAccessPathsWire {
  readonly count?: number;
  readonly limit?: number;
  readonly next_cursor?: { readonly after_path_id?: string };
  readonly secret_access_paths?: readonly SecretAccessPathWire[];
  readonly truncated?: boolean;
}

export interface PostureGapWire {
  readonly evidence_fact_ids?: readonly string[];
  readonly gap_id?: string;
  readonly gap_type?: string;
  readonly missing_evidence?: readonly string[];
  readonly reason?: string;
  readonly service_account_join_key?: string;
  readonly state?: string;
  readonly unsupported_layers?: readonly string[];
}

export interface PostureGapsWire {
  readonly count?: number;
  readonly limit?: number;
  readonly next_cursor?: { readonly after_gap_id?: string };
  readonly posture_gaps?: readonly PostureGapWire[];
  readonly truncated?: boolean;
}
