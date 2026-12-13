import { EshuApiHttpError, type EshuApiClient, type EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";

export interface CICDRunWire {
  readonly actor?: string;
  readonly branch?: string;
  readonly commit_sha?: string;
  readonly environment?: string;
  readonly event?: string;
  readonly fact_id?: string;
  readonly observed_at?: string;
  readonly provider?: string;
  readonly provider_repository_id?: string;
  readonly provider_updated_at?: string | null;
  readonly repository_id?: string;
  readonly result?: string;
  readonly run_attempt?: string;
  readonly run_id?: string;
  readonly run_number?: string;
  readonly scope_id?: string;
  readonly started_at?: string | null;
  readonly status?: string;
  readonly triggering_actor?: string;
  readonly url?: string;
  readonly workflow_id?: string;
  readonly workflow_name?: string;
  readonly workflow_path?: string;
}

export interface CICDRunsWire {
  readonly count?: number;
  readonly limit?: number;
  readonly next_cursor?: string;
  readonly runs?: readonly CICDRunWire[];
  readonly truncated?: boolean;
}

export interface CICDDeploymentWire {
  readonly branch?: string;
  readonly commit_sha?: string;
  readonly deployment_id?: string;
  readonly environment?: string;
  readonly environment_url?: string;
  readonly fact_id?: string;
  readonly log_url?: string;
  readonly observed_at?: string;
  readonly original_environment?: string;
  readonly production_environment?: boolean | null;
  readonly provider?: string;
  readonly provider_created_at?: string | null;
  readonly provider_updated_at?: string | null;
  readonly repository_id?: string;
  readonly scope_id?: string;
  readonly status?: string;
  readonly status_id?: string;
  readonly task?: string;
  readonly transient_environment?: boolean | null;
}

export interface CICDDeploymentsWire {
  readonly count?: number;
  readonly deployments?: readonly CICDDeploymentWire[];
  readonly limit?: number;
  readonly next_cursor?: string;
  readonly truncated?: boolean;
}

export interface CICDRunsFilter {
  readonly branch?: string;
  readonly commitSha?: string;
  readonly cursor?: string;
  readonly environment?: string;
  readonly limit?: number;
  readonly provider?: string;
  readonly repositoryId?: string;
  readonly scopeId?: string;
  readonly status?: string;
  readonly workflowName?: string;
}

export interface CICDRunRow {
  readonly actor: string;
  readonly branch: string;
  readonly commitSha: string;
  readonly environment: string;
  readonly event: string;
  readonly factId: string;
  readonly observedAt: string;
  readonly provider: string;
  readonly providerRepositoryId: string;
  readonly providerUpdatedAt: string;
  readonly repositoryId: string;
  readonly result: string;
  readonly runAttempt: string;
  readonly runId: string;
  readonly runNumber: string;
  readonly scopeId: string;
  readonly startedAt: string;
  readonly status: string;
  readonly triggeringActor: string;
  readonly url: string;
  readonly workflowId: string;
  readonly workflowName: string;
  readonly workflowPath: string;
}

export interface CICDRunsPage {
  readonly count: number;
  readonly limit: number;
  readonly nextCursor: string | null;
  readonly runs: readonly CICDRunRow[];
  readonly truncated: boolean;
  readonly truth: EshuTruth | null;
}

export interface CICDDeploymentsFilter {
  readonly branch?: string;
  readonly commitSha?: string;
  readonly cursor?: string;
  readonly environment?: string;
  readonly limit?: number;
  readonly provider?: string;
  readonly repositoryId?: string;
  readonly scopeId?: string;
  readonly status?: string;
}

export interface CICDDeploymentRow {
  readonly branch: string;
  readonly commitSha: string;
  readonly deploymentId: string;
  readonly environment: string;
  readonly environmentUrl: string;
  readonly factId: string;
  readonly logUrl: string;
  readonly observedAt: string;
  readonly originalEnvironment: string;
  readonly productionEnvironment: boolean | null;
  readonly provider: string;
  readonly providerCreatedAt: string;
  readonly providerUpdatedAt: string;
  readonly repositoryId: string;
  readonly scopeId: string;
  readonly status: string;
  readonly statusId: string;
  readonly task: string;
  readonly transientEnvironment: boolean | null;
}

export interface CICDDeploymentsPage {
  readonly count: number;
  readonly deployments: readonly CICDDeploymentRow[];
  readonly limit: number;
  readonly nextCursor: string | null;
  readonly truncated: boolean;
  readonly truth: EshuTruth | null;
}

const RUNS_PATH = "/api/v0/ci-cd/runs";
const DEPLOYMENTS_PATH = "/api/v0/ci-cd/deployments";
const DEFAULT_LIMIT = 25;
const MAX_LIMIT = 200;

export async function loadCICDRuns(
  client: EshuApiClient,
  filter: CICDRunsFilter,
  options?: EshuApiRequestOptions,
): Promise<CICDRunsPage> {
  const limit = clampLimit(filter.limit);
  const params = new URLSearchParams();
  setIfNonEmpty(params, "repository_id", filter.repositoryId);
  setIfNonEmpty(params, "workflow_name", filter.workflowName);
  setIfNonEmpty(params, "commit_sha", filter.commitSha);
  setIfNonEmpty(params, "branch", filter.branch);
  setIfNonEmpty(params, "environment", filter.environment);
  setIfNonEmpty(params, "status", filter.status);
  setIfNonEmpty(params, "provider", filter.provider);
  setIfNonEmpty(params, "scope_id", filter.scopeId);
  setIfNonEmpty(params, "cursor", filter.cursor);
  params.set("limit", String(limit));

  try {
    const envelope = await getWithOptionalSignal<CICDRunsWire>(
      client,
      `${RUNS_PATH}?${params.toString()}`,
      options,
    );
    if (envelope.error !== null) {
      throw new EshuEnvelopeError(envelope.error);
    }
    if (envelope.data === null) {
      throw new Error("Eshu envelope success response is missing data");
    }
    const runs = (envelope.data.runs ?? []).map(normalizeRunRow);
    const nextCursor = nonEmpty(envelope.data.next_cursor);
    return {
      count: envelope.data.count ?? runs.length,
      limit: envelope.data.limit ?? limit,
      nextCursor: nextCursor.length > 0 ? nextCursor : null,
      runs,
      truncated: envelope.data.truncated ?? false,
      truth: envelope.truth,
    };
  } catch (error) {
    throw classifyReadModelError(error, "CI/CD workflow runs", options?.signal);
  }
}

export async function loadCICDDeployments(
  client: EshuApiClient,
  filter: CICDDeploymentsFilter,
  options?: EshuApiRequestOptions,
): Promise<CICDDeploymentsPage> {
  const limit = clampLimit(filter.limit);
  const params = new URLSearchParams();
  setIfNonEmpty(params, "repository_id", filter.repositoryId);
  setIfNonEmpty(params, "environment", filter.environment);
  setIfNonEmpty(params, "commit_sha", filter.commitSha);
  setIfNonEmpty(params, "branch", filter.branch);
  setIfNonEmpty(params, "status", filter.status);
  setIfNonEmpty(params, "provider", filter.provider);
  setIfNonEmpty(params, "scope_id", filter.scopeId);
  setIfNonEmpty(params, "cursor", filter.cursor);
  params.set("limit", String(limit));

  try {
    const envelope = await getWithOptionalSignal<CICDDeploymentsWire>(
      client,
      `${DEPLOYMENTS_PATH}?${params.toString()}`,
      options,
    );
    if (envelope.error !== null) {
      throw new EshuEnvelopeError(envelope.error);
    }
    if (envelope.data === null) {
      throw new Error("Eshu envelope success response is missing data");
    }
    const deployments = (envelope.data.deployments ?? []).map(normalizeDeploymentRow);
    const nextCursor = nonEmpty(envelope.data.next_cursor);
    return {
      count: envelope.data.count ?? deployments.length,
      deployments,
      limit: envelope.data.limit ?? limit,
      nextCursor: nextCursor.length > 0 ? nextCursor : null,
      truncated: envelope.data.truncated ?? false,
      truth: envelope.truth,
    };
  } catch (error) {
    throw classifyReadModelError(error, "CI/CD deployments", options?.signal);
  }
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

function classifyReadModelError(error: unknown, surface: string, signal?: AbortSignal): Error {
  if (signal?.aborted || (error instanceof Error && error.name === "AbortError")) {
    return error instanceof Error ? error : new Error("request aborted");
  }
  if (error instanceof EshuApiHttpError) {
    const codePrefix = error.error?.code ? `[${error.error.code}] ` : "";
    const detail = error.error?.message || error.message;
    if (error.status === 501) {
      return new Error(`${surface} not supported by active query profile (${codePrefix}${detail})`);
    }
    if (error.status === 503) {
      return new Error(`${surface} read model is currently unavailable (${codePrefix}${detail})`);
    }
    return new Error(`${codePrefix}${detail}`);
  }
  if (error instanceof EshuEnvelopeError) {
    return new Error(`[${error.error.code}] ${error.error.message}`);
  }
  return error instanceof Error ? error : new Error(`${surface} request failed`);
}

function normalizeRunRow(wire: CICDRunWire): CICDRunRow {
  return {
    actor: nonEmpty(wire.actor),
    branch: nonEmpty(wire.branch),
    commitSha: nonEmpty(wire.commit_sha),
    environment: nonEmpty(wire.environment),
    event: nonEmpty(wire.event),
    factId: nonEmpty(wire.fact_id),
    observedAt: nonEmpty(wire.observed_at),
    provider: nonEmpty(wire.provider),
    providerRepositoryId: nonEmpty(wire.provider_repository_id),
    providerUpdatedAt: nonEmpty(wire.provider_updated_at ?? undefined),
    repositoryId: nonEmpty(wire.repository_id),
    result: nonEmpty(wire.result),
    runAttempt: nonEmpty(wire.run_attempt, "1"),
    runId: nonEmpty(wire.run_id),
    runNumber: nonEmpty(wire.run_number),
    scopeId: nonEmpty(wire.scope_id),
    startedAt: nonEmpty(wire.started_at ?? undefined),
    status: nonEmpty(wire.status),
    triggeringActor: nonEmpty(wire.triggering_actor),
    url: nonEmpty(wire.url),
    workflowId: nonEmpty(wire.workflow_id),
    workflowName: nonEmpty(wire.workflow_name),
    workflowPath: nonEmpty(wire.workflow_path),
  };
}

function normalizeDeploymentRow(wire: CICDDeploymentWire): CICDDeploymentRow {
  return {
    branch: nonEmpty(wire.branch),
    commitSha: nonEmpty(wire.commit_sha),
    deploymentId: nonEmpty(wire.deployment_id),
    environment: nonEmpty(wire.environment),
    environmentUrl: nonEmpty(wire.environment_url),
    factId: nonEmpty(wire.fact_id),
    logUrl: nonEmpty(wire.log_url),
    observedAt: nonEmpty(wire.observed_at),
    originalEnvironment: nonEmpty(wire.original_environment),
    productionEnvironment:
      typeof wire.production_environment === "boolean" ? wire.production_environment : null,
    provider: nonEmpty(wire.provider),
    providerCreatedAt: nonEmpty(wire.provider_created_at ?? undefined),
    providerUpdatedAt: nonEmpty(wire.provider_updated_at ?? undefined),
    repositoryId: nonEmpty(wire.repository_id),
    scopeId: nonEmpty(wire.scope_id),
    status: nonEmpty(wire.status),
    statusId: nonEmpty(wire.status_id),
    task: nonEmpty(wire.task),
    transientEnvironment:
      typeof wire.transient_environment === "boolean" ? wire.transient_environment : null,
  };
}

function clampLimit(value: number | undefined): number {
  if (value === undefined || !Number.isFinite(value)) {
    return DEFAULT_LIMIT;
  }
  return Math.max(1, Math.min(MAX_LIMIT, Math.trunc(value)));
}

function setIfNonEmpty(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = value?.trim() ?? "";
  if (trimmed.length > 0) {
    params.set(key, trimmed);
  }
}

function nonEmpty(...values: readonly (string | undefined)[]): string {
  return values.find((value) => value !== undefined && value.trim().length > 0)?.trim() ?? "";
}
