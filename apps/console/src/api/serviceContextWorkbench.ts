// api/serviceContextWorkbench.ts
// Loader and normalizer for the /service-story "Context & Instances" tab (#12802).
//
// GET /api/v0/services/{service_name}/context takes no limit, cursor, or offset.
// The Go handler caps every row list at ContextStoryItemLimit (50), reports the
// pre-cut totals on result_limits, and names each cut on partial_reasons
// (go/internal/query/querycontract/context_limits.go). The console therefore
// pages client-side over the rows the server already returned and never sends
// paging parameters the route does not read.
//
// Two different cuts feed result_limits.truncated and they must not be blurred:
//   - list-cap cut: a list held more than 50 rows, the server shipped 50, and
//     result_limits.*_count is the exact pre-cut total (total > rows.length).
//   - upstream read bound: an enrichment read hit downstream_read_limit (25 by
//     default) or its own bound before the list was built. The top-level
//     dependents_truncated, consumer_repositories_truncated, and
//     provisioning_source_chains_truncated flags (and the infrastructure and
//     deployment-artifact limitation tokens) name it, and the counts are lower
//     bounds, not pre-cut totals. A list-cap cut also writes the same family
//     token onto limitations, so the token alone cannot tell the two apart.

import { type EshuApiClient, type EshuApiRequestOptions } from "./client";
import type { EshuTruth } from "./envelope";
import { serviceContextPathSegment } from "./serviceSelector";

export type ServiceContextSectionId =
  | "instances"
  | "entrypoints"
  | "hostnames"
  | "dependents"
  | "consumers"
  | "network_paths";

export const SERVICE_CONTEXT_SECTIONS: readonly {
  readonly id: ServiceContextSectionId;
  readonly label: string;
}[] = [
  { id: "instances", label: "Instances" },
  { id: "entrypoints", label: "Entrypoints" },
  { id: "hostnames", label: "Hostnames" },
  { id: "network_paths", label: "Network paths" },
  { id: "dependents", label: "Dependents" },
  { id: "consumers", label: "Consumer repositories" },
];

// SERVICE_CONTEXT_SERVER_ROW_CAP mirrors Go's ContextStoryItemLimit.
export const SERVICE_CONTEXT_SERVER_ROW_CAP = 50;

export interface ServiceContextRow {
  readonly detail: string;
  readonly key: string;
  readonly tags: readonly string[];
  readonly title: string;
}

// UPSTREAM_BOUND_FLAGS are the top-level wire booleans the enrichment sets when
// an upstream read hit its own bound (query_enrichment / deployment/response.go).
const UPSTREAM_BOUND_FLAGS = [
  "dependents_truncated",
  "consumer_repositories_truncated",
  "provisioning_source_chains_truncated",
] as const;

// UPSTREAM_BOUND_TOKENS are limitation / partial_reason tokens that only an
// upstream read can write (never a render-cap cut).
const UPSTREAM_BOUND_TOKENS = ["infrastructure_truncated", "relationships_truncated"] as const;

const DEPLOYMENT_ARTIFACT_BOUND_PREFIX = "deployment_artifacts_";

// Sections whose lists are fed by a flagged upstream read; their counts are
// lower bounds when the matching flag fired.
const SECTION_UPSTREAM_FLAG: Partial<Record<ServiceContextSectionId, string>> = {
  consumers: "consumer_repositories_truncated",
  dependents: "dependents_truncated",
};

export interface ServiceContextWorkbench {
  readonly counts: Readonly<Record<ServiceContextSectionId, number>>;
  // downstreamReadLimit echoes result_limits.downstream_read_limit (the tighter
  // bound under the fan-out lists), or null when the server did not report it.
  readonly downstreamReadLimit: number | null;
  readonly environments: readonly string[];
  readonly limitations: readonly string[];
  // listCapSections names the sections the server cut at serverRowCap
  // (count > rows shipped); their counts are exact pre-cut totals.
  readonly listCapSections: readonly ServiceContextSectionId[];
  readonly partialReasons: readonly string[];
  readonly rows: Readonly<Record<ServiceContextSectionId, readonly ServiceContextRow[]>>;
  readonly serverRowCap: number;
  readonly serviceName: string;
  readonly truncated: boolean;
  readonly truth: EshuTruth | null;
  // upstreamBoundReasons names each upstream read bound that fired; it is empty
  // when the only cut is a list-cap cut.
  readonly upstreamBoundReasons: readonly string[];
  // upstreamBoundSections lists the sections whose counts are lower bounds
  // because their feeding read hit a bound.
  readonly upstreamBoundSections: readonly ServiceContextSectionId[];
}

type Wire = Record<string, unknown>;

// loadServiceContextWorkbench reads the bounded context for one service. A
// non-2xx response or an error envelope throws so useAsyncResource clears prior
// rows and surfaces the message with a Retry action.
export async function loadServiceContextWorkbench(
  client: EshuApiClient,
  serviceName: string,
  options: EshuApiRequestOptions = {},
  serviceId?: string,
): Promise<ServiceContextWorkbench> {
  const trimmed = serviceName.trim();
  const ctxSeg = encodeURIComponent(serviceContextPathSegment(trimmed, serviceId));
  const response = await client.get<Wire>(`/api/v0/services/${ctxSeg}/context`, options);
  if (response.error !== null) {
    throw new Error(`${response.error.code}: ${response.error.message}`);
  }
  if (response.data === null) {
    throw new Error("service context request returned no data");
  }
  return normalizeServiceContext(trimmed, response.data, response.truth);
}

export function normalizeServiceContext(
  serviceName: string,
  data: Wire,
  truth: EshuTruth | null,
): ServiceContextWorkbench {
  const limits = asRecord(data.result_limits);
  const rows: Record<ServiceContextSectionId, readonly ServiceContextRow[]> = {
    consumers: asRows(data.consumer_repositories).map((row, i) => consumerRow(row, i)),
    dependents: asRows(data.dependents).map((row, i) => consumerRow(row, i)),
    entrypoints: asRows(data.entrypoints).map(entrypointRow),
    hostnames: asRows(data.hostnames).map(hostnameRow),
    instances: asRows(data.instances).map(instanceRow),
    network_paths: asRows(data.network_paths).map(networkPathRow),
  };
  const counts: Record<ServiceContextSectionId, number> = {
    consumers: countOf(limits.consumer_count, rows.consumers.length),
    dependents: countOf(limits.dependent_count, rows.dependents.length),
    entrypoints: countOf(limits.entrypoint_count, rows.entrypoints.length),
    hostnames: countOf(limits.hostname_count, rows.hostnames.length),
    instances: countOf(limits.instance_count, rows.instances.length),
    network_paths: countOf(limits.network_path_count, rows.network_paths.length),
  };
  const limitations = asStrings(data.limitations);
  const flagged = UPSTREAM_BOUND_FLAGS.filter((flag) => data[flag] === true);
  const partialReasons = unique([...asStrings(data.partial_reasons), ...flagged]);
  const tokenBounds = [...limitations, ...partialReasons].filter(isUpstreamBoundToken);
  const upstreamBoundReasons = unique([...flagged, ...tokenBounds]);
  const listCapSections = SERVICE_CONTEXT_SECTIONS.map((entry) => entry.id).filter(
    (id) => counts[id] > rows[id].length,
  );
  const upstreamBoundSections = SERVICE_CONTEXT_SECTIONS.map((entry) => entry.id).filter((id) => {
    const flag = SECTION_UPSTREAM_FLAG[id];
    return flag !== undefined && data[flag] === true;
  });
  const downstreamReadLimit =
    typeof limits.downstream_read_limit === "number" &&
    Number.isFinite(limits.downstream_read_limit) &&
    limits.downstream_read_limit >= 0
      ? limits.downstream_read_limit
      : null;
  return {
    counts,
    downstreamReadLimit,
    environments: deploymentEnvironments(data),
    limitations,
    listCapSections,
    partialReasons,
    rows,
    serverRowCap: countOf(limits.limit, SERVICE_CONTEXT_SERVER_ROW_CAP),
    serviceName: str(data.name) || serviceName,
    truncated: limits.truncated === true || upstreamBoundReasons.length > 0,
    truth,
    upstreamBoundReasons,
    upstreamBoundSections,
  };
}

function isUpstreamBoundToken(token: string): boolean {
  return (
    (UPSTREAM_BOUND_TOKENS as readonly string[]).includes(token) ||
    token.startsWith(DEPLOYMENT_ARTIFACT_BOUND_PREFIX)
  );
}

function unique(values: readonly string[]): readonly string[] {
  return [...new Set(values)];
}

// deploymentEnvironments reads deployment_overview.environments, the Go wire
// location (service/story_overview.go), and falls back to the sorted
// observed_config_environments the same builder merges from content evidence.
// There is no top-level "environments" field on the context route.
function deploymentEnvironments(data: Wire): readonly string[] {
  const fromOverview = asStrings(asRecord(data.deployment_overview).environments);
  return fromOverview.length > 0 ? fromOverview : asStrings(data.observed_config_environments);
}

function instanceRow(row: Wire, index: number): ServiceContextRow {
  const platforms = asRows(row.platforms);
  const platformLabels = platforms
    .map((p) => [str(p.platform_kind), str(p.platform_name)].filter(Boolean).join(" "))
    .filter(Boolean);
  const direct = [str(row.platform_kind), str(row.platform_name)].filter(Boolean).join(" ");
  const environment = str(row.environment);
  return {
    detail: [environment, ...(platformLabels.length > 0 ? platformLabels : [direct])]
      .filter(Boolean)
      .join(" · "),
    key: `instance:${str(row.instance_id) || index}`,
    tags: asStrings(row.materialization_provenance),
    title: str(row.instance_id) || environment || `instance ${index + 1}`,
  };
}

function entrypointRow(row: Wire, index: number): ServiceContextRow {
  return {
    detail: [str(row.type), str(row.environment)].filter(Boolean).join(" · "),
    key: `entrypoint:${index}:${str(row.target)}`,
    tags: [str(row.visibility)].filter(Boolean),
    title: str(row.target) || str(row.type) || `entrypoint ${index + 1}`,
  };
}

function hostnameRow(row: Wire, index: number): ServiceContextRow {
  return {
    detail: [str(row.environment), str(row.relative_path)].filter(Boolean).join(" · "),
    key: `hostname:${index}:${str(row.hostname)}`,
    tags: [],
    title: str(row.hostname) || `hostname ${index + 1}`,
  };
}

function networkPathRow(row: Wire, index: number): ServiceContextRow {
  const from = str(row.from);
  const to = str(row.to);
  return {
    detail: [str(row.path_type), str(row.platform_kind), str(row.environment)]
      .filter(Boolean)
      .join(" · "),
    key: `network_path:${index}:${from}:${to}`,
    tags: [str(row.visibility)].filter(Boolean),
    title: from && to ? `${from} → ${to}` : from || to || `path ${index + 1}`,
  };
}

function consumerRow(row: Wire, index: number): ServiceContextRow {
  const name = str(row.repository) || str(row.repo_name) || str(row.name) || str(row.repo_id);
  // dependents carry relationship_types; consumer_repositories carry
  // graph_relationship_types plus consumer_kinds (both route families).
  const kinds = unique([
    ...asStrings(row.relationship_types),
    ...asStrings(row.graph_relationship_types),
    ...asStrings(row.consumer_kinds),
  ]);
  return {
    detail: kinds.join(", "),
    key: `consumer:${index}:${name}`,
    tags: asStrings(row.evidence_kinds),
    title: name || `repository ${index + 1}`,
  };
}

function asRecord(value: unknown): Wire {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Wire)
    : {};
}

function asRows(value: unknown): readonly Wire[] {
  return Array.isArray(value) ? value.map(asRecord) : [];
}

function asStrings(value: unknown): readonly string[] {
  return Array.isArray(value)
    ? value.filter((v): v is string => typeof v === "string" && v.trim().length > 0)
    : [];
}

function str(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function countOf(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : fallback;
}
