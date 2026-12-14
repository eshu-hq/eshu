// api/topologyWorkbench.ts
// AbortSignal-aware loaders for the /topology workbench (#12819):
//   - GET /api/v0/catalog?limit=&offset=  (bounded server pagination, max offset 10000)
//   - GET /api/v0/services/{name}/story   (service dossier, upstream + deployment lanes)
//   - GET /api/v0/services/{name}/context (network paths, entrypoints, hostnames,
//     runtime platforms, dependents, consumer repositories, result_limits)
//   - POST /api/v0/visualizations/derive  (bounded derived service-story lanes)

import { EshuApiHttpError, type EshuApiClient, type EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";
import { envelopePayload } from "./envelopePayload";
import type { ServiceRow } from "./eshuConsoleLive";
import {
  normalizeServiceContext,
  SERVICE_CONTEXT_SERVER_ROW_CAP,
  type ServiceContextWorkbench,
} from "./serviceContextWorkbench";
import { loadServiceEvidenceGraph, type ServiceEvidenceGraphResult } from "./serviceEvidenceGraph";
import { appendServiceIdQuery, serviceContextPathSegment } from "./serviceSelector";
import { serviceSpotlightFromContext, type ServiceContextResponse } from "./serviceSpotlight";
import { serviceContextFromStoryDossier } from "./serviceStoryDossier";
import { buildServiceTopology, mergeServiceContexts } from "./serviceTopology";
import {
  asRecord,
  asRows,
  asStrings,
  normalizeDownstreamRow,
  normalizeEntrypointRow,
  normalizeHostnameRow,
  normalizeIngressPosture,
  normalizeNetworkPathRow,
  normalizeRuntimePlatformRow,
  normalizeUpstreamRow,
  num,
  str,
  unique,
  type Wire,
} from "./topologyWorkbenchNormalizers";
import type {
  TopologyCanvasData,
  TopologyDependenciesData,
  TopologyDependenciesQuery,
  TopologyNetworkData,
  TopologyTruncationSummary,
} from "./topologyWorkbenchTypes";

export {
  loadTopologyCatalogPage,
  mapTopologyCatalogRecords,
  TOPOLOGY_CATALOG_DEFAULT_LIMIT,
  TOPOLOGY_CATALOG_MAX_LIMIT,
  TOPOLOGY_CATALOG_MAX_OFFSET,
} from "./topologyCatalogClient";
export * from "./topologyWorkbenchTypes";

export const TOPOLOGY_DOWNSTREAM_MAX_READ_LIMIT = 100;

export async function loadTopologyCanvasData(
  client: EshuApiClient,
  service: ServiceRow,
  options: EshuApiRequestOptions = {},
): Promise<TopologyCanvasData> {
  const enc = encodeURIComponent(service.name);
  const ctxEnc = encodeURIComponent(serviceContextPathSegment(service.name, service.id));
  const [storyResult, contextResult] = await Promise.allSettled([
    fetchWireEnvelope(
      client,
      appendServiceIdQuery(`/api/v0/services/${enc}/story`, service.id),
      "service story",
      options,
    ),
    fetchWireEnvelope(client, `/api/v0/services/${ctxEnc}/context`, "service context", options),
  ]);
  if (options.signal?.aborted) {
    throw new DOMException("request aborted", "AbortError");
  }

  const storyFailed = storyResult.status === "rejected";
  const contextFailed = contextResult.status === "rejected";
  if (storyFailed && contextFailed) {
    const reason = extractError(storyResult.reason, "Failed to load service topology.");
    throw new Error(reason);
  }

  const storyRaw = storyResult.status === "fulfilled" ? storyResult.value.data : undefined;
  const storyTruth = storyResult.status === "fulfilled" ? storyResult.value.truth : null;
  const contextRaw = contextResult.status === "fulfilled" ? contextResult.value.data : undefined;
  const contextTruth = contextResult.status === "fulfilled" ? contextResult.value.truth : null;

  const storyContext =
    storyRaw !== undefined ? serviceContextFromStoryDossier(storyRaw, service.name) : undefined;
  const context = contextRaw as ServiceContextResponse | undefined;

  const mergedContext = mergeServiceContexts(storyContext, context);
  const spotlight = serviceSpotlightFromContext(mergedContext, service.name);
  const topology = buildServiceTopology({
    deploymentArtifacts: mergedContext.deployment_evidence?.artifacts ?? [],
    dependencies: spotlight.dependencies,
    lanes: spotlight.lanes,
    repoName: spotlight.repoName,
    service,
    trafficPaths: spotlight.trafficPaths ?? [],
  });

  const normalizedCtx =
    contextRaw !== undefined
      ? normalizeServiceContext(service.name, contextRaw, contextTruth)
      : null;
  const storyDownstreamTruncated = isStoryDownstreamTruncated(storyRaw);
  const truncation = buildTruncationSummary(normalizedCtx, contextRaw, storyDownstreamTruncated);

  let sourcePartialNotice: string | null = null;
  const extraLimitations: string[] = [];
  if (storyFailed) {
    const msg = extractError(storyResult.reason, "unavailable");
    sourcePartialNotice = `Service story unavailable (${msg}); showing context evidence only.`;
    extraLimitations.push(sourcePartialNotice);
  } else if (contextFailed) {
    const msg = extractError(contextResult.reason, "unavailable");
    sourcePartialNotice = `Service context unavailable (${msg}); showing story evidence only.`;
    extraLimitations.push(sourcePartialNotice);
  }

  const storyLimitations = storyRaw ? asStrings(storyRaw.limitations) : [];
  const limitations = unique([
    ...(normalizedCtx?.limitations ?? []),
    ...storyLimitations,
    ...extraLimitations,
  ]);
  const partialReasons = unique([...(normalizedCtx?.partialReasons ?? []), ...storyLimitations]);

  return {
    limitations,
    partialReasons,
    sourcePartialNotice,
    topology,
    truncation,
    truth: contextTruth ?? storyTruth,
  };
}

export async function loadTopologyNetworkData(
  client: EshuApiClient,
  serviceName: string,
  options: EshuApiRequestOptions = {},
  serviceId?: string,
): Promise<TopologyNetworkData> {
  const trimmed = serviceName.trim();
  const ctxEnc = encodeURIComponent(serviceContextPathSegment(trimmed, serviceId));
  try {
    const { data, truth } = await fetchWireEnvelope(
      client,
      `/api/v0/services/${ctxEnc}/context`,
      "service context",
      options,
    );
    const ctx = normalizeServiceContext(trimmed, data, truth);
    const networkPaths = asRows(data.network_paths).map(normalizeNetworkPathRow);
    const entrypoints = asRows(data.entrypoints).map(normalizeEntrypointRow);
    const hostnames = asRows(data.hostnames).map(normalizeHostnameRow);
    const platforms = asRows(data.instances).map(normalizeRuntimePlatformRow);
    const ingressPosture = normalizeIngressPosture(data.ingress_posture);
    return {
      counts: {
        entrypoints: ctx.counts.entrypoints,
        hostnames: ctx.counts.hostnames,
        instances: ctx.counts.instances,
        network_paths: ctx.counts.network_paths,
      },
      entrypoints,
      hostnames,
      ingressPosture,
      limitations: ctx.limitations,
      networkPaths,
      partialReasons: ctx.partialReasons,
      platforms,
      serviceName: ctx.serviceName,
      truncation: buildTruncationSummary(ctx, data, false),
      truth,
    };
  } catch (err: unknown) {
    if (isAbort(err, options.signal)) throw err;
    throw new Error(extractError(err, "Failed to load network paths and entrypoints."));
  }
}

export async function loadTopologyDependenciesData(
  client: EshuApiClient,
  serviceName: string,
  query: TopologyDependenciesQuery = {},
  options: EshuApiRequestOptions = {},
): Promise<TopologyDependenciesData> {
  const trimmed = serviceName.trim();
  const enc = encodeURIComponent(trimmed);
  const ctxEnc = encodeURIComponent(serviceContextPathSegment(trimmed, query.serviceId));
  const readLimit =
    typeof query.downstreamReadLimit === "number" &&
    Number.isFinite(query.downstreamReadLimit) &&
    query.downstreamReadLimit > 0
      ? clampInt(query.downstreamReadLimit, 25, 1, TOPOLOGY_DOWNSTREAM_MAX_READ_LIMIT)
      : 0;
  const qs = readLimit > 0 ? `?downstream_read_limit=${readLimit}` : "";

  const [contextResult, storyResult] = await Promise.allSettled([
    fetchWireEnvelope(
      client,
      `/api/v0/services/${ctxEnc}/context${qs}`,
      "service context",
      options,
    ),
    fetchWireEnvelope(
      client,
      appendServiceIdQuery(`/api/v0/services/${enc}/story${qs}`, query.serviceId),
      "service story",
      options,
    ),
  ]);
  if (options.signal?.aborted) {
    throw new DOMException("request aborted", "AbortError");
  }

  const contextFailed = contextResult.status === "rejected";
  const storyFailed = storyResult.status === "rejected";
  if (contextFailed && storyFailed) {
    throw new Error(extractError(contextResult.reason, "Failed to load service dependencies."));
  }

  const contextRaw = contextResult.status === "fulfilled" ? contextResult.value.data : undefined;
  const contextTruth = contextResult.status === "fulfilled" ? contextResult.value.truth : null;
  const storyRaw = storyResult.status === "fulfilled" ? storyResult.value.data : undefined;
  const storyTruth = storyResult.status === "fulfilled" ? storyResult.value.truth : null;

  const ctx =
    contextRaw !== undefined ? normalizeServiceContext(trimmed, contextRaw, contextTruth) : null;
  const storyDownstream = asRecord(storyRaw?.downstream_consumers);
  const storyDownstreamTruncated = isStoryDownstreamTruncated(storyRaw);

  const upstream = asRows(storyRaw?.upstream_dependencies).map(normalizeUpstreamRow);
  const dependentsSource =
    contextRaw !== undefined
      ? asRows(contextRaw.dependents)
      : asRows(storyDownstream.graph_dependents);
  const consumersSource =
    contextRaw !== undefined
      ? asRows(contextRaw.consumer_repositories)
      : asRows(storyDownstream.content_consumers);

  const dependents = dependentsSource.map((row, idx) =>
    normalizeDownstreamRow(row, idx, "dependents"),
  );
  const consumers = consumersSource.map((row, idx) =>
    normalizeDownstreamRow(row, idx, "consumers"),
  );
  const all = [...upstream, ...dependents, ...consumers];

  const dependentCount =
    ctx !== null
      ? ctx.counts.dependents
      : num(storyDownstream.graph_dependent_count, dependents.length);
  const consumerCount =
    ctx !== null
      ? ctx.counts.consumers
      : num(storyDownstream.content_consumer_count, consumers.length);

  let sourcePartialNotice: string | null = null;
  const extraLimitations: string[] = [];
  if (contextFailed) {
    const msg = extractError(contextResult.reason, "unavailable");
    sourcePartialNotice = `Service context unavailable (${msg}); showing story dependency rows only.`;
    extraLimitations.push(sourcePartialNotice);
  } else if (storyFailed) {
    const msg = extractError(storyResult.reason, "unavailable");
    sourcePartialNotice = `Service story unavailable (${msg}); upstream dependencies omitted.`;
    extraLimitations.push(sourcePartialNotice);
  }

  const storyLimitations = storyRaw ? asStrings(storyRaw.limitations) : [];
  const limitations = unique([
    ...(ctx?.limitations ?? []),
    ...storyLimitations,
    ...extraLimitations,
  ]);
  const partialReasons = unique([...(ctx?.partialReasons ?? []), ...storyLimitations]);

  return {
    all,
    consumers,
    counts: {
      all: upstream.length + dependentCount + consumerCount,
      consumers: consumerCount,
      dependents: dependentCount,
      upstream: upstream.length,
    },
    dependents,
    limitations,
    partialReasons,
    serviceName:
      ctx?.serviceName ?? (str(asRecord(storyRaw?.service_identity).service_name) || trimmed),
    sourcePartialNotice,
    truncation: buildTruncationSummary(ctx, contextRaw, storyDownstreamTruncated),
    truth: contextTruth ?? storyTruth,
    upstream,
  };
}

// loadTopologyDerivedData reuses loadServiceEvidenceGraph (/story +
// POST /api/v0/visualizations/derive) and throws on error so useAsyncResource
// clears stale rows (resetDataOnReload: true) and presents Retry.
export async function loadTopologyDerivedData(
  client: EshuApiClient,
  serviceName: string,
  options: EshuApiRequestOptions = {},
  serviceId?: string,
): Promise<ServiceEvidenceGraphResult> {
  const result = await loadServiceEvidenceGraph(client, serviceName, options, serviceId);
  if (options.signal?.aborted) {
    throw new DOMException("request aborted", "AbortError");
  }
  if (result.storyError !== null) {
    throw new Error(`${result.storyError.code}: ${result.storyError.message}`);
  }
  return result;
}

async function fetchWireEnvelope(
  client: EshuApiClient,
  path: string,
  label: string,
  options: EshuApiRequestOptions,
): Promise<{ readonly data: Wire; readonly truth: EshuTruth | null }> {
  const response = await client.get<Wire>(path, options);
  return unwrapEnvelopeOrThrow<Wire>(response, label);
}

function unwrapEnvelopeOrThrow<T>(
  response: unknown,
  label: string,
): { readonly data: T; readonly truth: EshuTruth | null } {
  if (typeof response === "object" && response !== null && "error" in response) {
    const env = response as {
      readonly data?: T | null;
      readonly error?: { readonly code: string; readonly message: string } | null;
      readonly truth?: EshuTruth | null;
    };
    if (env.error !== undefined && env.error !== null) {
      throw new Error(`${env.error.code}: ${env.error.message}`);
    }
    if (env.data === undefined || env.data === null) {
      throw new Error(`${label} response returned no data`);
    }
    return { data: env.data, truth: env.truth ?? null };
  }
  const { data, truth } = envelopePayload<T>(response);
  return { data, truth: truth ?? null };
}

function buildTruncationSummary(
  ctx: ServiceContextWorkbench | null,
  rawContext: Wire | undefined,
  storyDownstreamTruncated: boolean,
): TopologyTruncationSummary {
  const limits = asRecord(rawContext?.result_limits);
  const rawRenderLimit = limits.downstream_render_limit;
  const downstreamRenderLimit =
    typeof rawRenderLimit === "number" && Number.isFinite(rawRenderLimit) && rawRenderLimit >= 0
      ? rawRenderLimit
      : null;
  const upstreamBoundReasons = unique([
    ...(ctx?.upstreamBoundReasons ?? []),
    ...(storyDownstreamTruncated ? ["story_downstream_truncated"] : []),
  ]);
  return {
    downstreamReadLimit: ctx?.downstreamReadLimit ?? null,
    downstreamRenderLimit,
    listCapSections: ctx?.listCapSections ?? [],
    serverRowCap: ctx?.serverRowCap ?? SERVICE_CONTEXT_SERVER_ROW_CAP,
    storyDownstreamTruncated,
    truncated: (ctx?.truncated ?? false) || storyDownstreamTruncated,
    upstreamBoundReasons,
    upstreamBoundSections: ctx?.upstreamBoundSections ?? [],
  };
}

function isStoryDownstreamTruncated(storyRaw: Wire | undefined): boolean {
  if (storyRaw === undefined) return false;
  const downstream = asRecord(storyRaw.downstream_consumers);
  const limits = asRecord(storyRaw.result_limits);
  return downstream.truncated === true || limits.truncated === true;
}

function clampInt(value: number | undefined, fallback: number, min: number, max: number): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

function isAbort(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  return err instanceof DOMException && err.name === "AbortError";
}

function extractError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message || fallback;
  if (err instanceof EshuApiHttpError) return err.message || fallback;
  if (err instanceof Error && err.message.trim() !== "") return err.message;
  return fallback;
}
