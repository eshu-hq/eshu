// api/eshuService.ts
// Service-spotlight loader. Pulls the story + context for one service from the
// API and maps it into a drawer view-model: identity, where it is deployed, and
// the IaC / delivery config that defines it. Defensive over response shape.

import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import { buildCloudResources, buildEndpoints, cloudResourcesTruncated } from "./eshuServiceCloud";
import type { ServiceCloudResource, ServiceEndpoint } from "./eshuServiceCloud";
import type { ContextResponse, DependencyRecord, StoryResponse } from "./eshuServiceContext";
import { asList, text, uniqueStrings } from "./eshuServiceContext";
import { buildIacReferences } from "./eshuServiceIac";
import type { IacReference } from "./eshuServiceIac";
import { buildDeployedTargets, collectEnvironments } from "./eshuServiceTargets";
import type { DeployedTarget } from "./eshuServiceTargets";
import type { ServiceRow, UiTruth, UiFresh } from "../console/types";
import { uiTruth, uiFresh } from "../console/types";

export { deployedTargetKey } from "./eshuServiceTargets";
export type { DeployedTarget } from "./eshuServiceTargets";
export { iacReferenceKey } from "./eshuServiceIac";
export type { IacFamily, IacReference } from "./eshuServiceIac";
export { serviceCloudResourceKey, serviceEndpointKey } from "./eshuServiceCloud";
export type { ServiceCloudResource, ServiceEndpoint } from "./eshuServiceCloud";

export interface ServiceSpotlight {
  readonly name: string;
  /** Workload kind such as service, worker, or cronjob; empty when unknown. */
  readonly kind: string;
  readonly repo: string;
  /** Canonical repository id for source links; empty when the workload is unlinked. */
  readonly repoId: string;
  readonly story: string;
  readonly environments: readonly string[];
  readonly dependencies: readonly string[];
  readonly deployedTargets: readonly DeployedTarget[];
  readonly iacReferences: readonly IacReference[];
  readonly cloudResources: readonly ServiceCloudResource[];
  readonly endpoints: readonly ServiceEndpoint[];
  /** Reasons the story or context read is partial; empty when nothing is degraded. */
  readonly limitations: readonly string[];
  readonly stats: readonly { readonly label: string; readonly value: string }[];
  readonly truth: UiTruth;
  readonly freshness: UiFresh;
  readonly source: "live" | "demo";
}

const CONTEXT_UNAVAILABLE =
  "Service context could not be loaded; deployment targets, cloud resources, endpoints, and IaC references may be incomplete.";
const CONTEXT_MISMATCH =
  "Service context resolved to a different workload than the selected service; context-derived deployment targets, cloud resources, endpoints, and IaC references were omitted.";

function dependencyNames(list: readonly DependencyRecord[] | undefined): string[] {
  return asList<DependencyRecord>(list).map((d) =>
    typeof d === "string" ? text(d) : text(d?.name) || text(d?.target_name),
  );
}

function firstText(...values: readonly unknown[]): string {
  for (const value of values) {
    const trimmed = text(value);
    if (trimmed) return trimmed;
  }
  return "";
}

export async function loadServiceSpotlight(
  client: EshuApiClient,
  name: string,
  serviceId?: string,
): Promise<ServiceSpotlight> {
  const enc = encodeURIComponent(name);
  const storyPath = serviceId
    ? `/api/v0/services/${enc}/story?service_id=${encodeURIComponent(serviceId)}`
    : `/api/v0/services/${enc}/story`;
  const storyEnv = await client.get<StoryResponse>(storyPath);
  if (storyEnv.error) throw new EshuEnvelopeError(storyEnv.error);
  const story = storyEnv.data ?? {};
  let ctx: ContextResponse = {};
  let contextFailed = false;
  let contextMismatched = false;
  const contextPath = serviceId
    ? `/api/v0/workloads/${encodeURIComponent(serviceId)}/context`
    : `/api/v0/services/${enc}/context`;
  try {
    const ctxEnv = await client.get<ContextResponse>(contextPath);
    if (ctxEnv.error) {
      contextFailed = true;
    } else {
      const candidate = ctxEnv.data ?? {};
      const resolvedId = text(candidate.id);
      if (serviceId && resolvedId && resolvedId !== serviceId) {
        contextMismatched = true;
      } else {
        ctx = candidate;
      }
    }
  } catch {
    contextFailed = true;
  }

  const repo = firstText(story.repository?.name, story.service_identity?.repo_name, ctx.repo_name);
  const repoId = firstText(story.repository?.id, story.service_identity?.repo_id, ctx.repo_id);
  const deployedTargets = buildDeployedTargets(ctx, story);
  const iacReferences = buildIacReferences(ctx, story, { repoId, repoName: repo });
  const cloudResources = buildCloudResources(ctx, story);
  const endpoints = buildEndpoints(ctx, story);
  const environments = collectEnvironments(
    story.deployment_overview?.environments,
    ctx.environments,
    deployedTargets,
  );
  const deps = uniqueStrings([
    ...dependencyNames(story.dependencies),
    ...dependencyNames(ctx.dependencies),
  ]);
  const counts =
    ctx.counts && typeof ctx.counts === "object" && !Array.isArray(ctx.counts) ? ctx.counts : {};
  const stats = Object.entries(counts)
    .filter(([, value]) => typeof value === "number" && Number.isFinite(value))
    .slice(0, 4)
    .map(([label, value]) => ({ label, value: String(value) }));

  return {
    name,
    kind: firstText(ctx.kind, story.service_identity?.kind),
    repo,
    repoId,
    story: firstText(story.story, story.summary) || `${name} resolved from the Eshu graph.`,
    environments,
    dependencies: deps,
    deployedTargets,
    iacReferences,
    cloudResources,
    endpoints,
    limitations: uniqueStrings([
      ...asList(ctx.partial_reasons),
      ...asList(ctx.limitations),
      ...asList(story.limitations),
      ...asList(story.service_identity?.limitations),
      ...(cloudResourcesTruncated(ctx, story) ? ["uncorrelated_cloud_resources_truncated"] : []),
      ...(contextFailed ? [CONTEXT_UNAVAILABLE] : []),
      ...(contextMismatched ? [CONTEXT_MISMATCH] : []),
    ]),
    stats: stats.length
      ? stats
      : [
          { label: "Environments", value: String(environments.length) },
          { label: "Dependencies", value: String(deps.length) },
        ],
    truth: uiTruth(storyEnv.truth?.level),
    freshness: uiFresh(storyEnv.truth?.freshness.state),
    source: "live",
  };
}

// Build a spotlight from an already-loaded catalog row (demo / offline).
export function spotlightFromRow(row: ServiceRow): ServiceSpotlight {
  return {
    name: row.name,
    kind: row.kind,
    repo: row.repo,
    repoId: row.repoId ?? "",
    story: `${row.name} (${row.kind}) from ${row.repo || "the indexed workspace"}.`,
    environments: row.environments,
    dependencies: [],
    deployedTargets: [],
    iacReferences: [],
    cloudResources: [],
    endpoints: [],
    limitations: [],
    stats: [
      { label: "Environments", value: String(row.environments.length) },
      { label: "Kind", value: row.kind },
    ],
    truth: uiTruth(row.truth),
    freshness: uiFresh(row.freshness),
    source: "demo",
  };
}
