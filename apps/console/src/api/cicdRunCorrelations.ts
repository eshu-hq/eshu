import {
  nonEmpty,
  normalizeCount,
  normalizeInventory,
  normalizePage,
} from "./cicdRunCorrelationsNormalize";
import type {
  CICDCollectorReadinessState,
  CICDCountWire,
  CICDInventoryWire,
  CICDListWire,
} from "./cicdRunCorrelationsWireTypes";
import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";

export type CICDRunCorrelationInventoryGroup =
  | "environment"
  | "outcome"
  | "provider"
  | "repository_id";

export type CICDEnvironmentEvidence = "deploy_event" | "declared" | "";

export type CICDCandidatePoolStatus = "unknown_at_limit" | "";

export const CICD_CORRELATION_OUTCOMES = [
  "exact",
  "derived",
  "ambiguous",
  "unresolved",
  "rejected",
] as const;

export const CICD_INVENTORY_GROUPS: readonly CICDRunCorrelationInventoryGroup[] = [
  "outcome",
  "environment",
  "repository_id",
  "provider",
] as const;

export interface CICDCollectorReadiness {
  readonly collectorKind: string;
  readonly counts: {
    readonly resultsReturned: number;
    readonly resultsTruncated: boolean;
  };
  readonly readinessState: CICDCollectorReadinessState;
}

export interface CICDRunCorrelationInput {
  readonly afterCorrelationId?: string;
  readonly artifactDigest?: string;
  readonly commitSha?: string;
  readonly environment?: string;
  readonly imageRef?: string;
  readonly inventoryGroup?: CICDRunCorrelationInventoryGroup;
  readonly inventoryLimit?: number;
  readonly inventoryOffset?: number;
  readonly limit?: number;
  readonly outcome?: string;
  readonly provider?: string;
  readonly providerRunId?: string;
  readonly repositoryId?: string;
  readonly scopeId?: string;
}

export interface CICDRunCorrelationReview {
  readonly count: CICDReviewSection<CICDRunCorrelationCount>;
  readonly input: Required<CICDRunCorrelationInput>;
  readonly inventory: CICDReviewSection<CICDRunCorrelationInventory>;
  readonly list: CICDReviewSection<CICDRunCorrelationPage> | CICDSkippedSection;
}

export type CICDReviewSection<TData> =
  | {
      readonly data: TData;
      readonly source: string;
      readonly status: "ready";
      readonly truth: EshuTruth | null;
    }
  | {
      readonly error: string;
      readonly source: string;
      readonly status: "unavailable";
    };

export interface CICDSkippedSection {
  readonly reason: string;
  readonly source: string;
  readonly status: "skipped";
}

export interface CICDRunCorrelationCount {
  readonly byEnvironment: Record<string, number>;
  readonly byOutcome: Record<string, number>;
  readonly byProvider: Record<string, number>;
  readonly scope: Record<string, string>;
  readonly totalCorrelations: number;
}

export interface CICDRunCorrelationInventory {
  readonly buckets: readonly CICDRunCorrelationBucket[];
  readonly count: number;
  readonly groupBy: CICDRunCorrelationInventoryGroup;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scope: Record<string, string>;
  readonly truncated: boolean;
}

export interface CICDRunCorrelationBucket {
  readonly count: number;
  readonly dimension: string;
  readonly value: string;
}

export interface CICDRunCorrelationPage {
  readonly collectorReadiness: CICDCollectorReadiness | null;
  readonly correlations: readonly CICDRunCorrelationRow[];
  readonly count: number;
  readonly evidenceSummary: CICDEvidenceSummary;
  readonly limit: number;
  readonly nextCursor: {
    readonly afterCorrelationId: string;
  } | null;
  readonly truncated: boolean;
}

export interface CICDRunCorrelationRow {
  readonly artifactDigest: string;
  readonly canonicalTarget: string;
  readonly canonicalWrites: number;
  readonly commitSha: string;
  readonly correlationId: string;
  readonly correlationKind: string;
  readonly environment: string;
  readonly environmentEvidence: CICDEnvironmentEvidence;
  readonly evidenceFactIds: readonly string[];
  readonly imageRef: string;
  readonly outcome: string;
  readonly provider: string;
  readonly provenanceOnly: boolean;
  readonly reason: string;
  readonly repositoryId: string;
  readonly runAttempt: string;
  readonly runId: string;
}

export interface CICDEvidenceSummary {
  readonly liveRunCorrelations: CICDEvidenceBlock;
  readonly missingEvidence: readonly string[];
  readonly reason: string;
  readonly runArtifactEvidence: CICDRunArtifactEvidence;
  readonly staticWorkflowArtifacts: CICDStaticWorkflowArtifacts;
}

export interface CICDEvidenceBlock {
  readonly count: number;
  readonly reason: string;
  readonly state: string;
  readonly truncated: boolean;
}

export interface CICDRunArtifactEvidence extends CICDEvidenceBlock {
  readonly ambiguousCount: number;
  readonly artifactDigestCount: number;
  readonly imageRefCount: number;
}

export interface CICDStaticWorkflowArtifacts extends CICDEvidenceBlock {
  readonly ambiguousCount: number;
  readonly candidatePoolStatus: CICDCandidatePoolStatus;
  readonly evidenceClass: string;
  readonly imageRefCount: number;
  readonly paths: readonly string[];
  readonly unresolvedCount: number;
}

const sourcePaths = {
  count: "/api/v0/ci-cd/run-correlations/count",
  inventory: "/api/v0/ci-cd/run-correlations/inventory",
  list: "/api/v0/ci-cd/run-correlations",
} as const;

export async function loadCICDRunCorrelationReview(
  client: EshuApiClient,
  rawInput: CICDRunCorrelationInput,
  options?: EshuApiRequestOptions,
): Promise<CICDRunCorrelationReview> {
  const input = normalizeInput(rawInput);
  const countPromise = loadSection(
    sourcePaths.count,
    () => getWithOptionalSignal<CICDCountWire>(client, countPath(input), options),
    normalizeCount,
    options?.signal,
  );
  const inventoryPromise = loadSection(
    sourcePaths.inventory,
    () => getWithOptionalSignal<CICDInventoryWire>(client, inventoryPath(input), options),
    normalizeInventory,
    options?.signal,
  );
  const listPromise = loadListSection(client, input, options);
  const [count, inventory, list] = await Promise.all([countPromise, inventoryPromise, listPromise]);
  return { count, input, inventory, list };
}

export async function loadCICDRunCorrelationCount(
  client: EshuApiClient,
  rawInput: CICDRunCorrelationInput,
  options?: EshuApiRequestOptions,
): Promise<CICDReviewSection<CICDRunCorrelationCount>> {
  const input = normalizeInput(rawInput);
  return loadSection(
    sourcePaths.count,
    () => getWithOptionalSignal<CICDCountWire>(client, countPath(input), options),
    normalizeCount,
    options?.signal,
  );
}

export async function loadCICDRunCorrelationInventory(
  client: EshuApiClient,
  rawInput: CICDRunCorrelationInput,
  options?: EshuApiRequestOptions,
): Promise<CICDReviewSection<CICDRunCorrelationInventory>> {
  const input = normalizeInput(rawInput);
  return loadSection(
    sourcePaths.inventory,
    () => getWithOptionalSignal<CICDInventoryWire>(client, inventoryPath(input), options),
    normalizeInventory,
    options?.signal,
  );
}

export async function loadCICDRunCorrelationsList(
  client: EshuApiClient,
  rawInput: CICDRunCorrelationInput,
  options?: EshuApiRequestOptions,
): Promise<CICDReviewSection<CICDRunCorrelationPage> | CICDSkippedSection> {
  const input = normalizeInput(rawInput);
  return loadListSection(client, input, options);
}

async function loadListSection(
  client: EshuApiClient,
  input: Required<CICDRunCorrelationInput>,
  options?: EshuApiRequestOptions,
): Promise<CICDReviewSection<CICDRunCorrelationPage> | CICDSkippedSection> {
  if (!hasListAnchor(input)) {
    return {
      reason:
        "Add a scope, repository, commit, run, artifact, image, or environment anchor to load row details.",
      source: sourcePaths.list,
      status: "skipped",
    };
  }
  if (
    input.providerRunId.length > 0 &&
    input.provider.length === 0 &&
    !hasProviderRunDisambiguator(input)
  ) {
    return {
      reason: "Provider is required when provider run id is the only anchor.",
      source: sourcePaths.list,
      status: "skipped",
    };
  }
  return loadSection(
    sourcePaths.list,
    () => getWithOptionalSignal<CICDListWire>(client, listPath(input), options),
    normalizePage,
    options?.signal,
  );
}

function getWithOptionalSignal<TData>(
  client: EshuApiClient,
  path: string,
  options?: EshuApiRequestOptions,
) {
  return options?.signal !== undefined
    ? client.get<TData>(path, { signal: options.signal })
    : client.get<TData>(path);
}

async function loadSection<TWire, TData>(
  source: string,
  load: () => Promise<{
    readonly data: TWire | null;
    readonly error: { readonly code: string; readonly message: string } | null;
    readonly truth: EshuTruth | null;
  }>,
  normalize: (wire: TWire) => TData,
  signal?: AbortSignal,
): Promise<CICDReviewSection<TData>> {
  try {
    const envelope = await load();
    if (envelope.error !== null) {
      throw new EshuEnvelopeError(envelope.error);
    }
    if (envelope.data === null) {
      throw new Error("Eshu envelope success response is missing data");
    }
    return {
      data: normalize(envelope.data),
      source,
      status: "ready",
      truth: envelope.truth,
    };
  } catch (error) {
    if (signal?.aborted || isAbortError(error)) {
      throw error;
    }
    return {
      error: errorMessage(error, "request failed"),
      source,
      status: "unavailable",
    };
  }
}

function isAbortError(error: unknown): boolean {
  return (
    typeof error === "object" &&
    error !== null &&
    "name" in error &&
    (error as { readonly name?: unknown }).name === "AbortError"
  );
}

function errorMessage(error: unknown, fallback: string): string {
  if (error instanceof Error && error.message.length > 0) return error.message;
  if (
    typeof error === "object" &&
    error !== null &&
    "message" in error &&
    typeof (error as { readonly message?: unknown }).message === "string" &&
    (error as { readonly message: string }).message.length > 0
  ) {
    return (error as { readonly message: string }).message;
  }
  return fallback;
}

function normalizeInput(input: CICDRunCorrelationInput): Required<CICDRunCorrelationInput> {
  return {
    afterCorrelationId: nonEmpty(input.afterCorrelationId),
    artifactDigest: nonEmpty(input.artifactDigest),
    commitSha: nonEmpty(input.commitSha),
    environment: nonEmpty(input.environment),
    imageRef: nonEmpty(input.imageRef),
    inventoryGroup: input.inventoryGroup ?? "outcome",
    inventoryLimit: clampInt(input.inventoryLimit, 25, 1, 500),
    inventoryOffset: clampInt(input.inventoryOffset, 0, 0, 10000),
    limit: clampInt(input.limit, 25, 1, 200),
    outcome: nonEmpty(input.outcome),
    provider: nonEmpty(input.provider),
    providerRunId: nonEmpty(input.providerRunId),
    repositoryId: nonEmpty(input.repositoryId),
    scopeId: nonEmpty(input.scopeId),
  };
}

function countPath(input: Required<CICDRunCorrelationInput>): string {
  const params = new URLSearchParams();
  addCommonParams(params, input);
  return withQuery(sourcePaths.count, params);
}

function inventoryPath(input: Required<CICDRunCorrelationInput>): string {
  const params = new URLSearchParams();
  params.set("group_by", input.inventoryGroup);
  addCommonParams(params, input);
  params.set("limit", String(input.inventoryLimit));
  if (input.inventoryOffset > 0) {
    params.set("offset", String(input.inventoryOffset));
  }
  return withQuery(sourcePaths.inventory, params);
}

function listPath(input: Required<CICDRunCorrelationInput>): string {
  const params = new URLSearchParams();
  addCommonParams(params, input);
  if (input.providerRunId.length > 0) params.set("provider_run_id", input.providerRunId);
  if (input.afterCorrelationId.length > 0)
    params.set("after_correlation_id", input.afterCorrelationId);
  params.set("limit", String(input.limit));
  return withQuery(sourcePaths.list, params);
}

function addCommonParams(params: URLSearchParams, input: Required<CICDRunCorrelationInput>): void {
  if (input.scopeId.length > 0) params.set("scope_id", input.scopeId);
  if (input.repositoryId.length > 0) params.set("repository_id", input.repositoryId);
  if (input.commitSha.length > 0) params.set("commit_sha", input.commitSha);
  if (input.provider.length > 0) params.set("provider", input.provider);
  if (input.artifactDigest.length > 0) params.set("artifact_digest", input.artifactDigest);
  if (input.imageRef.length > 0) params.set("image_ref", input.imageRef);
  if (input.environment.length > 0) params.set("environment", input.environment);
  if (input.outcome.length > 0) params.set("outcome", input.outcome);
}

function withQuery(path: string, params: URLSearchParams): string {
  const query = params.toString();
  return query.length > 0 ? `${path}?${query}` : path;
}

function hasListAnchor(input: Required<CICDRunCorrelationInput>): boolean {
  return (
    input.scopeId.length > 0 ||
    input.repositoryId.length > 0 ||
    input.commitSha.length > 0 ||
    input.providerRunId.length > 0 ||
    input.artifactDigest.length > 0 ||
    input.imageRef.length > 0 ||
    input.environment.length > 0
  );
}

function hasProviderRunDisambiguator(input: Required<CICDRunCorrelationInput>): boolean {
  return (
    input.scopeId.length > 0 ||
    input.repositoryId.length > 0 ||
    input.commitSha.length > 0 ||
    input.artifactDigest.length > 0 ||
    input.imageRef.length > 0 ||
    input.environment.length > 0
  );
}

function clampInt(value: number | undefined, fallback: number, min: number, max: number): number {
  if (value === undefined || !Number.isFinite(value)) {
    return fallback;
  }
  return Math.max(min, Math.min(max, Math.trunc(value)));
}
