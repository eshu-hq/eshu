import type { EshuApiClient } from "./client";
import type { EshuError, EshuTruth } from "./envelope";
import { asList, text, type ContextResponse } from "./eshuServiceContext";

// api/serviceReportContext.ts
// Bounded loader for GET /api/v0/services/{name}/context behind the
// /service-report Runtime Context & Infrastructure tab. The route supports two
// server-side bounds and this loader always applies both for speed:
// downstream_read_limit=25 (the 0-100 indirect-evidence row bound) and
// evidence_detail=handles (projected rows instead of full evidence bodies).
// Lists longer than the render page are paginated client-side by the tab.

export const SERVICE_CONTEXT_READ_LIMIT = 25;

export const SERVICE_CONTEXT_PAGE_SIZE = 15;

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
  serviceName: "",
  truth: null,
};

// loadServiceReportContext fetches the bounded context dossier and normalizes
// it. Read-only; a non-2xx envelope or throw returns the error with empty
// rows so the tab renders a failure state instead of stale infrastructure.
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
    return {
      ...emptyServiceReportContext,
      error:
        error instanceof Error
          ? { code: "request_failed", message: error.message }
          : { code: "request_failed", message: "Service context request failed." },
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
  return {
    cloudResources: asList<NonNullable<ContextResponse["cloud_resources"]>[number]>(
      response.cloud_resources,
    ).map((row) => ({
      environment: text(row.environment),
      kind: text(row.kind ?? row.resource_type),
      name: text(row.name ?? row.resource_id),
      provider: text(row.provider),
    })),
    counts: { ...(response.counts ?? {}) },
    entrypoints: asList<NonNullable<ContextResponse["entrypoints"]>[number]>(
      response.entrypoints,
    ).map((row) => ({
      detail: text(row.environment ?? row.visibility ?? row.reason),
      name: text(row.target),
    })),
    environments: asList(response.environments)
      .map((value) => text(value))
      .filter((value) => value.length > 0),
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
    limitations: asList(response.limitations)
      .map((value) => text(value))
      .filter((value) => value.length > 0),
    partialReasons: asList(response.partial_reasons)
      .map((value) => text(value))
      .filter((value) => value.length > 0),
    serviceName: text(response.name) || fallbackName,
    truth,
  };
}
