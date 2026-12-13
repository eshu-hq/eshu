// api/secretsIam.ts
// Loaders for the 5 Go /api/v0/secrets-iam/* endpoints:
//   - GET /api/v0/secrets-iam/posture-summary
//   - GET /api/v0/secrets-iam/identity-trust-chains
//   - GET /api/v0/secrets-iam/secret-access-paths
//   - GET /api/v0/secrets-iam/privilege-posture-observations
//   - GET /api/v0/secrets-iam/posture-gaps
// All loaders forward AbortSignal and surface Go backend errors explicitly.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";
import {
  clampInt,
  extractSecretsIamError,
  isCallerAbort,
  nonEmpty,
  normalizePostureGaps,
  normalizePrivilegeObservations,
  normalizeSecretAccessPaths,
  normalizeSummary,
  normalizeTrustChains,
} from "./secretsIamNormalize";
import type {
  PostureGapsQuery,
  PostureGapsWire,
  PrivilegeObservationsQuery,
  PrivilegeObservationsWire,
  SecretAccessPathsQuery,
  SecretAccessPathsWire,
  SecretsIamBucketCount,
  SecretsIamGrantPosture,
  SecretsIamInput,
  SecretsIamPostureGap,
  SecretsIamPostureGaps,
  SecretsIamPostureSummary,
  SecretsIamPrivilegeObservation,
  SecretsIamPrivilegeObservations,
  SecretsIamReview,
  SecretsIamSecretAccessPath,
  SecretsIamSecretAccessPaths,
  SecretsIamSection,
  SecretsIamSectionPage,
  SecretsIamSkippedSection,
  SecretsIamState,
  SecretsIamTrustChain,
  SecretsIamTrustChains,
  SummaryWire,
  TrustChainsQuery,
  TrustChainsWire,
} from "./secretsIamTypes";

export type {
  PostureGapsQuery,
  PrivilegeObservationsQuery,
  SecretAccessPathsQuery,
  SecretsIamBucketCount,
  SecretsIamGrantPosture,
  SecretsIamInput,
  SecretsIamPostureGap,
  SecretsIamPostureGaps,
  SecretsIamPostureSummary,
  SecretsIamPrivilegeObservation,
  SecretsIamPrivilegeObservations,
  SecretsIamReview,
  SecretsIamSecretAccessPath,
  SecretsIamSecretAccessPaths,
  SecretsIamSection,
  SecretsIamSectionPage,
  SecretsIamSkippedSection,
  SecretsIamState,
  SecretsIamTrustChain,
  SecretsIamTrustChains,
  TrustChainsQuery,
};

export const secretsIamPaths = {
  postureGaps: "/api/v0/secrets-iam/posture-gaps",
  privilegeObservations: "/api/v0/secrets-iam/privilege-posture-observations",
  secretAccessPaths: "/api/v0/secrets-iam/secret-access-paths",
  summary: "/api/v0/secrets-iam/posture-summary",
  trustChains: "/api/v0/secrets-iam/identity-trust-chains",
} as const;

function appendParam(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = nonEmpty(value);
  if (trimmed !== "") params.set(key, trimmed);
}

async function fetchSingle<TWire, TData>(
  client: EshuApiClient,
  path: string,
  normalize: (wire: TWire) => TData,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamSectionPage<TData>> {
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.get<TWire>(path, { signal: options.signal })
        : await client.get<TWire>(path);
    if (envelope.error !== null) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null) throw new Error("Eshu envelope success response is missing data");
    return { data: normalize(envelope.data), truth: envelope.truth };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractSecretsIamError(err, fallbackError));
  }
}

export async function loadSecretsIamPostureSummary(
  client: EshuApiClient,
  scopeId: string,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamSectionPage<SecretsIamPostureSummary>> {
  const params = new URLSearchParams();
  appendParam(params, "scope_id", scopeId);
  return fetchSingle<SummaryWire, SecretsIamPostureSummary>(
    client,
    `${secretsIamPaths.summary}?${params.toString()}`,
    normalizeSummary,
    "failed to load secrets/IAM posture summary",
    options,
  );
}

export async function loadSecretsIamTrustChainsPage(
  client: EshuApiClient,
  query: TrustChainsQuery,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamSectionPage<SecretsIamTrustChains>> {
  const params = new URLSearchParams();
  appendParam(params, "scope_id", query.scopeId);
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendParam(params, "state", query.state);
  appendParam(params, "chain_id", query.chainId);
  appendParam(params, "workload_object_id", query.workloadObjectId);
  appendParam(params, "service_account_join_key", query.serviceAccountJoinKey);
  appendParam(params, "iam_role_fingerprint", query.iamRoleFingerprint);
  appendParam(params, "after_chain_id", query.afterChainId);
  return fetchSingle<TrustChainsWire, SecretsIamTrustChains>(
    client,
    `${secretsIamPaths.trustChains}?${params.toString()}`,
    normalizeTrustChains,
    "failed to load identity trust chains",
    options,
  );
}

export async function loadSecretsIamSecretAccessPathsPage(
  client: EshuApiClient,
  query: SecretAccessPathsQuery,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamSectionPage<SecretsIamSecretAccessPaths>> {
  const params = new URLSearchParams();
  appendParam(params, "scope_id", query.scopeId);
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendParam(params, "state", query.state);
  appendParam(params, "path_id", query.pathId);
  appendParam(params, "chain_id", query.chainId);
  appendParam(params, "vault_mount_join_key", query.vaultMountJoinKey);
  appendParam(params, "after_path_id", query.afterPathId);
  return fetchSingle<SecretAccessPathsWire, SecretsIamSecretAccessPaths>(
    client,
    `${secretsIamPaths.secretAccessPaths}?${params.toString()}`,
    normalizeSecretAccessPaths,
    "failed to load secret access paths",
    options,
  );
}

export async function loadSecretsIamPrivilegeObservationsPage(
  client: EshuApiClient,
  query: PrivilegeObservationsQuery,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamSectionPage<SecretsIamPrivilegeObservations>> {
  const params = new URLSearchParams();
  appendParam(params, "scope_id", query.scopeId);
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendParam(params, "state", query.state);
  appendParam(params, "observation_id", query.observationId);
  appendParam(params, "risk_type", query.riskType);
  appendParam(params, "severity", query.severity);
  appendParam(params, "after_observation_id", query.afterObservationId);
  return fetchSingle<PrivilegeObservationsWire, SecretsIamPrivilegeObservations>(
    client,
    `${secretsIamPaths.privilegeObservations}?${params.toString()}`,
    normalizePrivilegeObservations,
    "failed to load privilege posture observations",
    options,
  );
}

export async function loadSecretsIamPostureGapsPage(
  client: EshuApiClient,
  query: PostureGapsQuery,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamSectionPage<SecretsIamPostureGaps>> {
  const params = new URLSearchParams();
  appendParam(params, "scope_id", query.scopeId);
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendParam(params, "state", query.state);
  appendParam(params, "gap_id", query.gapId);
  appendParam(params, "gap_type", query.gapType);
  appendParam(params, "service_account_join_key", query.serviceAccountJoinKey);
  appendParam(params, "after_gap_id", query.afterGapId);
  return fetchSingle<PostureGapsWire, SecretsIamPostureGaps>(
    client,
    `${secretsIamPaths.postureGaps}?${params.toString()}`,
    normalizePostureGaps,
    "failed to load posture gaps",
    options,
  );
}

export async function loadSecretsIamPosture(
  client: EshuApiClient,
  rawInput: SecretsIamInput,
  options?: EshuApiRequestOptions,
): Promise<SecretsIamReview> {
  const input: Required<SecretsIamInput> = {
    limit: clampInt(rawInput.limit, 25, 1, 200),
    scopeId: nonEmpty(rawInput.scopeId),
    state: nonEmpty(rawInput.state),
  };
  if (input.scopeId.length === 0) {
    const reason = "Add scope_id to load reducer-owned secrets/IAM posture.";
    return {
      input,
      postureGaps: skipped(secretsIamPaths.postureGaps, reason),
      privilegeObservations: skipped(secretsIamPaths.privilegeObservations, reason),
      secretAccessPaths: skipped(secretsIamPaths.secretAccessPaths, reason),
      summary: skipped(secretsIamPaths.summary, reason),
      trustChains: skipped(secretsIamPaths.trustChains, reason),
    };
  }
  const [summary, trustChains, privilegeObservations, secretAccessPaths, postureGaps] =
    await Promise.all([
      loadSection(
        secretsIamPaths.summary,
        () => loadSecretsIamPostureSummary(client, input.scopeId, options),
        options?.signal,
      ),
      loadSection(
        secretsIamPaths.trustChains,
        () => loadSecretsIamTrustChainsPage(client, input, options),
        options?.signal,
      ),
      loadSection(
        secretsIamPaths.privilegeObservations,
        () => loadSecretsIamPrivilegeObservationsPage(client, input, options),
        options?.signal,
      ),
      loadSection(
        secretsIamPaths.secretAccessPaths,
        () => loadSecretsIamSecretAccessPathsPage(client, input, options),
        options?.signal,
      ),
      loadSection(
        secretsIamPaths.postureGaps,
        () => loadSecretsIamPostureGapsPage(client, input, options),
        options?.signal,
      ),
    ]);
  return { input, postureGaps, privilegeObservations, secretAccessPaths, summary, trustChains };
}

async function loadSection<TData>(
  source: string,
  load: () => Promise<{ readonly data: TData; readonly truth: EshuTruth | null }>,
  signal?: AbortSignal,
): Promise<SecretsIamSection<TData>> {
  try {
    const page = await load();
    return { data: page.data, source, status: "ready", truth: page.truth };
  } catch (error) {
    if (isCallerAbort(error, signal)) throw error;
    return {
      error: extractSecretsIamError(error, "request failed"),
      source,
      status: "unavailable",
    };
  }
}

function skipped(source: string, reason: string): SecretsIamSkippedSection {
  return { reason, source, status: "skipped" };
}
