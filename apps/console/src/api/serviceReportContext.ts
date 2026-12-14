import { EshuApiHttpError, type EshuApiClient } from "./client";
import type { EshuError, EshuTruth } from "./envelope";
import { asList, text, uniqueStrings, type ContextResponse } from "./eshuServiceContext";

// api/serviceReportContext.ts
// Bounded loader for GET /api/v0/services/{name}/context behind the
// /service-report Runtime Context & Infrastructure tab. Applies Go's server-side
// bounds (downstream_read_limit=25, evidence_detail=handles) and normalizes
// deployment_overview.environments, result_limits, partial_reasons, and limitations.

export const SERVICE_CONTEXT_READ_LIMIT = 25;

export const SERVICE_CONTEXT_PAGE_SIZE = 15;

export interface ServiceContextResultLimits {
  readonly cloudResourceCount: number | null;
  readonly cloudResourcesTruncated: boolean;
  readonly dependentsCount: number | null;
  readonly dependentsTruncated: boolean;
  readonly downstreamReadLimit: number | null;
  readonly infrastructureCount: number | null;
  readonly infrastructureTruncated: boolean;
  readonly rawCounts: Readonly<Record<string, number>>;
}

export interface ServiceReportContext {
  readonly cloudResources: readonly ServiceContextCloudRow[];
  readonly counts: Readonly<Record<string, number>>;
  readonly entrypoints: readonly ServiceContextNameRow[];
  readonly environments: readonly string[];
  readonly error: EshuError | null;
  readonly hostnames: readonly ServiceContextNameRow[];
  readonly infrastructure: readonly ServiceContextInfraRow[];
  readonly limitations: readonly string[];
  readonly partialReasons: readonly string[];
  readonly resultLimits: ServiceContextResultLimits;
  readonly serviceName: string;
  readonly truth: EshuTruth | null;
}

export interface ServiceContextInfraRow {
  readonly detail: string;
  readonly kind: string;
  readonly name: string;
  readonly provider: string;
}

export interface ServiceContextCloudRow {
  readonly environment: string;
  readonly kind: string;
  readonly name: string;
  readonly provider: string;
}

export interface ServiceContextNameRow {
  readonly detail: string;
  readonly name: string;
}

export const emptyResultLimits: ServiceContextResultLimits = {
  cloudResourceCount: null,
  cloudResourcesTruncated: false,
  dependentsCount: null,
  dependentsTruncated: false,
  downstreamReadLimit: null,
  infrastructureCount: null,
  infrastructureTruncated: false,
  rawCounts: {},
};

export const emptyServiceReportContext: ServiceReportContext = {
  cloudResources: [],
  counts: {},
  entrypoints: [],
  environments: [],
  error: null,
  hostnames: [],
  infrastructure: [],
  limitations: [],
  partialReasons: [],
  resultLimits: emptyResultLimits,
  serviceName: "",
  truth: null,
};

function readOptionalInt(record: Readonly<Record<string, unknown>>, key: string): number | null {
  const val = record[key];
  return typeof val === "number" && Number.isFinite(val) ? Math.trunc(val) : null;
}

function readResultLimits(response: ContextResponse): ServiceContextResultLimits {
  const rl = response.result_limits ?? {};
  const rawCounts: Record<string, number> = {};
  for (const [k, v] of Object.entries(rl)) {
    if (typeof v === "number" && Number.isFinite(v)) {
      rawCounts[k] = Math.trunc(v);
    }
  }
  return {
    cloudResourceCount: readOptionalInt(rl, "cloud_resource_count"),
    cloudResourcesTruncated: rl.cloud_resources_truncated === true,
    dependentsCount: readOptionalInt(rl, "dependents_count"),
    dependentsTruncated: rl.dependents_truncated === true,
    downstreamReadLimit: readOptionalInt(rl, "downstream_read_limit"),
    infrastructureCount: readOptionalInt(rl, "infrastructure_count"),
    infrastructureTruncated: rl.infrastructure_truncated === true,
    rawCounts,
  };
}

function errorFromThrown(err: unknown): EshuError {
  if (err instanceof EshuApiHttpError) {
    if (err.error !== null) return err.error;
    const code =
      err.status === 404
        ? "not_found"
        : err.status === 409
          ? "ambiguous"
          : err.status === 403
            ? "forbidden"
            : `http_${err.status}`;
    return { code, message: err.message };
  }
  if (err instanceof Error) {
    return { code: "request_failed", message: err.message };
  }
  return { code: "request_failed", message: "Service context request failed." };
}

// loadServiceReportContext fetches the bounded context dossier and normalizes it.
// Caller aborts propagate verbatim; envelope and HTTP errors preserve typed codes.
export async function loadServiceReportContext(
  client: EshuApiClient,
  serviceName: string,
  signal?: AbortSignal,
): Promise<ServiceReportContext> {
  const trimmed = serviceName.trim();
  if (trimmed.length === 0) {
    return {
      ...emptyServiceReportContext,
      error: { code: "invalid_argument", message: "Service name is required." },
    };
  }
  try {
    const env = await client.get<ContextResponse>(
      `/api/v0/services/${encodeURIComponent(trimmed)}/context` +
        `?downstream_read_limit=${SERVICE_CONTEXT_READ_LIMIT}&evidence_detail=handles`,
      { signal },
    );
    if (env.error !== null || env.data === null) {
      return {
        ...emptyServiceReportContext,
        error: env.error ?? { code: "request_failed", message: "Service context request failed." },
        serviceName: trimmed,
      };
    }
    return normalizeServiceReportContext(env.data, trimmed, env.truth);
  } catch (error) {
    if (signal?.aborted || (error instanceof DOMException && error.name === "AbortError")) {
      throw error;
    }
    return {
      ...emptyServiceReportContext,
      error: errorFromThrown(error),
      serviceName: trimmed,
    };
  }
}

export function normalizeServiceReportContext(
  response: ContextResponse | undefined,
  fallbackName: string,
  truth: EshuTruth | null,
): ServiceReportContext {
  if (response === undefined) {
    return { ...emptyServiceReportContext, serviceName: fallbackName, truth };
  }
  const resultLimits = readResultLimits(response);
  const overviewEnvs = asList(response.deployment_overview?.environments);
  const instanceEnvs = asList<NonNullable<ContextResponse["instances"]>[number]>(
    response.instances,
  ).map((inst) => inst.environment);
  const fallbackEnvs = asList(response.environments);
  const environments = uniqueStrings(
    overviewEnvs.length > 0 ? overviewEnvs : instanceEnvs.length > 0 ? instanceEnvs : fallbackEnvs,
  );
  const counts: Record<string, number> =
    Object.keys(resultLimits.rawCounts).length > 0
      ? { ...resultLimits.rawCounts }
      : { ...(response.counts ?? {}) };
  return {
    cloudResources: asList<NonNullable<ContextResponse["cloud_resources"]>[number]>(
      response.cloud_resources,
    ).map((row) => ({
      environment: text(row.environment),
      kind: text(row.kind ?? row.resource_type),
      name: text(row.name ?? row.resource_id),
      provider: text(row.provider),
    })),
    counts,
    entrypoints: asList<NonNullable<ContextResponse["entrypoints"]>[number]>(
      response.entrypoints,
    ).map((row) => ({
      detail: text(row.environment ?? row.visibility ?? row.reason),
      name: text(row.target),
    })),
    environments,
    error: null,
    hostnames: asList<NonNullable<ContextResponse["hostnames"]>[number]>(response.hostnames).map(
      (row) => ({
        detail: text(row.environment ?? row.reason),
        name: text(row.hostname),
      }),
    ),
    infrastructure: asList<NonNullable<ContextResponse["infrastructure"]>[number]>(
      response.infrastructure,
    ).map((row) => ({
      detail: text(row.file_path ?? row.relative_path ?? row.config_path),
      kind: text(row.kind ?? row.type ?? row.resource_category),
      name: text(row.name ?? row.terraform_source),
      provider: text(row.provider),
    })),
    limitations: uniqueStrings(asList(response.limitations)),
    partialReasons: uniqueStrings(asList(response.partial_reasons)),
    resultLimits,
    serviceName: text(response.name) || fallbackName,
    truth,
  };
}
