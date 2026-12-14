// api/demoServiceStoryFixtures.ts
// Wire-faithful synthetic fixtures for the /service-story workbench (#12802).
// Shared by the demo router and the Playwright route doubles so both serve the
// same bytes. Every identifier is synthetic; nothing here names a real org,
// account, or repository.
//
// Shapes follow the Go contracts:
//   - GET  /api/v0/services/{name}/story    (service dossier; no paging params)
//   - POST /api/v0/visualizations/derive    (go/internal/query/visualization/story.go)
//   - GET  /api/v0/services/{name}/context  (row lists cut at ContextStoryItemLimit=50,
//     pre-cut totals on result_limits, each cut named on partial_reasons)

type Wire = Record<string, unknown>;

export interface DemoServiceStoryResult {
  readonly capability: string;
  readonly data: Wire;
}

// Mirrors querycontract.ContextStoryItemLimit and the visualization packet caps.
export const DEMO_CONTEXT_ROW_CAP = 50;
export const DEMO_VIZ_MAX_NODES = 60;
export const DEMO_VIZ_MAX_EDGES = 120;

const LARGE_SERVICE_HINTS = ["checkout", "payments"] as const;

function isLargeService(name: string): boolean {
  return LARGE_SERVICE_HINTS.some((hint) => name.includes(hint));
}

function pad(index: number): string {
  return String(index + 1).padStart(2, "0");
}

export function demoServiceStory(serviceName: string): DemoServiceStoryResult {
  const name = serviceName.trim() || "checkout-service";
  const consumers = isLargeService(name) ? 30 : 10;
  const graphDependents = Array.from({ length: consumers }, (_, i) => ({
    repo_id: `repo:consumer-app-${pad(i)}`,
    repository: `consumer-app-${pad(i)}`,
  }));
  return {
    capability: "service.story.read",
    data: {
      service_identity: {
        repo_id: `repo:${name}`,
        repo_name: name,
        service_id: `workload:${name}`,
        service_name: name,
      },
      story: `Service ${name} is defined in repository ${name} and deployed through GitOps.`,
      story_sections: [
        { summary: "3 deployment configuration repositories", title: "deployment" },
        { summary: `${consumers} downstream consumer repositories`, title: "downstream" },
      ],
      upstream_dependencies: [
        {
          confidence: 0.93,
          relationship_type: "PROVISIONING_SOURCE_CHAIN",
          source: "platform-gitops",
          source_repo_id: "repo:platform-gitops",
          target_repo_id: `repo:${name}`,
        },
        {
          confidence: 0.88,
          relationship_type: "DEPLOYS_FROM",
          source: "platform-helm-charts",
          source_repo_id: "repo:platform-helm-charts",
          target_repo_id: `repo:${name}`,
        },
        {
          confidence: 0.62,
          relationship_type: "DEPENDS_ON",
          source: "shared-terraform-modules",
          source_repo_id: "repo:shared-terraform-modules",
          target_repo_id: `repo:${name}`,
        },
      ],
      downstream_consumers: { content_consumers: [], graph_dependents: graphDependents },
      deployment_lanes: [
        {
          environments: ["prod-us-east-1", "staging-us-east-1"],
          lane_type: "k8s_gitops",
          max_confidence: 0.93,
          source_repositories: ["platform-gitops"],
        },
      ],
      limitations: [],
    },
  };
}

interface VizNode {
  readonly category: string;
  readonly id: string;
  readonly label: string;
  readonly role: string;
  readonly truth_label?: string;
  readonly type: string;
}

interface VizEdge {
  readonly id: string;
  readonly relationship: string;
  readonly source: string;
  readonly target: string;
  readonly truth_label?: string;
}

function confidenceLabel(confidence: unknown): string {
  const value = typeof confidence === "number" ? confidence : 0;
  if (value <= 0) return "";
  if (value >= 0.85) return "exact";
  return value >= 0.5 ? "derived" : "fallback";
}

function asRows(value: unknown): readonly Wire[] {
  return Array.isArray(value)
    ? value.filter((row): row is Wire => typeof row === "object" && row !== null)
    : [];
}

function text(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

// demoServiceDerive ports the service_story view of the Go derive route over a
// dossier: service anchor, upstream edges, downstream CONSUMED_BY edges, sorted
// by stable id and cut at the packet caps with explicit truncation counts.
export function demoServiceDerive(body: unknown): DemoServiceStoryResult {
  const request = typeof body === "object" && body !== null ? (body as Wire) : {};
  const source =
    typeof request.source_response === "object" && request.source_response !== null
      ? (request.source_response as Wire)
      : {};
  const identity = (source.service_identity ?? {}) as Wire;
  const upstream = asRows(source.upstream_dependencies);
  const downstreamWire = (source.downstream_consumers ?? {}) as Wire;
  const downstream = [
    ...asRows(downstreamWire.graph_dependents),
    ...asRows(downstreamWire.content_consumers),
  ];
  const serviceName = text(identity.service_name);
  const anchor = text(identity.service_id) || serviceName;
  if (anchor === "" && upstream.length === 0 && downstream.length === 0) {
    return {
      capability: "visualization.derive",
      data: {
        visualization_packet: {
          limitations: ["service story response carried no identity or topology to visualize"],
          recommended_next_calls: [
            {
              reason: "fetch a service story dossier before visualizing",
              tool: "get_service_story",
            },
          ],
          supported: false,
          title: "",
          view: "service_story",
        },
      },
    };
  }
  const serviceNodeId = `viznode:service:${anchor}`;
  const nodes = new Map<string, VizNode>();
  const edges: VizEdge[] = [];
  nodes.set(serviceNodeId, {
    category: "service",
    id: serviceNodeId,
    label: serviceName || anchor,
    role: "workload",
    type: "service",
  });
  for (const row of upstream) {
    const repoId = text(row.source_repo_id);
    if (repoId === "") continue;
    const id = `viznode:repository:${repoId}`;
    nodes.set(id, {
      category: "deployment",
      id,
      label: text(row.source) || repoId,
      role: "deployment_configuration",
      type: "repository",
    });
    const label = confidenceLabel(row.confidence);
    edges.push({
      id: `vizedge:${id}->${serviceNodeId}`,
      relationship: text(row.relationship_type) || "DEPENDS_ON",
      source: id,
      target: serviceNodeId,
      ...(label ? { truth_label: label } : {}),
    });
  }
  for (const row of downstream) {
    const repoId = text(row.repo_id);
    if (repoId === "") continue;
    const id = `viznode:repository:${repoId}`;
    nodes.set(id, {
      category: "downstream",
      id,
      label: text(row.repository) || repoId,
      role: "downstream_consumer",
      type: "repository",
    });
    edges.push({
      id: `vizedge:${serviceNodeId}->${id}`,
      relationship: "CONSUMED_BY",
      source: serviceNodeId,
      target: id,
    });
  }
  const sortedNodes = [...nodes.values()].sort((a, b) => a.id.localeCompare(b.id));
  const keptNodes = sortedNodes.slice(0, DEMO_VIZ_MAX_NODES);
  const keptIds = new Set(keptNodes.map((node) => node.id));
  const reachable = edges
    .filter((edge) => keptIds.has(edge.source) && keptIds.has(edge.target))
    .sort((a, b) => a.id.localeCompare(b.id));
  const keptEdges = reachable.slice(0, DEMO_VIZ_MAX_EDGES);
  const droppedNodes = sortedNodes.slice(DEMO_VIZ_MAX_NODES).map((node) => node.id);
  const droppedEdges = edges.length - keptEdges.length;
  const truncated = droppedNodes.length > 0 || droppedEdges > 0;
  return {
    capability: "visualization.derive",
    data: {
      visualization_packet: {
        edges: keptEdges,
        limitations: truncated
          ? ["visualized subgraph is a bounded subset of the service story"]
          : [],
        limits: {
          edge_count: keptEdges.length,
          max_edges: DEMO_VIZ_MAX_EDGES,
          max_nodes: DEMO_VIZ_MAX_NODES,
          node_count: keptNodes.length,
          ordering: "stable_id",
        },
        nodes: keptNodes,
        recommended_next_calls: [],
        supported: true,
        title: serviceName || anchor,
        truncation: {
          dropped_edge_count: droppedEdges,
          dropped_node_count: droppedNodes.length,
          dropped_node_ids: droppedNodes,
          truncated,
        },
        truth: { basis: "authoritative_graph", freshness: { state: "fresh" }, level: "exact" },
        view: "service_story",
      },
    },
  };
}

function capRows<T>(rows: readonly T[]): { readonly cut: boolean; readonly rows: readonly T[] } {
  return { cut: rows.length > DEMO_CONTEXT_ROW_CAP, rows: rows.slice(0, DEMO_CONTEXT_ROW_CAP) };
}

// demoServiceContext mirrors GET /services/{name}/context: instance and
// dependents lists cut at 50 with the pre-cut totals reported on result_limits.
export function demoServiceContext(serviceName: string): DemoServiceStoryResult {
  const name = serviceName.trim() || "checkout-service";
  const large = isLargeService(name);
  const instanceTotal = large ? 55 : 6;
  const dependentTotal = large ? 55 : 4;
  const instances = Array.from({ length: instanceTotal }, (_, i) => ({
    environment: i % 5 === 0 ? "staging-us-east-1" : "prod-us-east-1",
    instance_id: `workload-instance:${name}:${pad(i)}`,
    materialization_provenance: ["argocd_application_set"],
    platforms: [{ platform_kind: "eks", platform_name: `cluster-${(i % 3) + 1}` }],
  }));
  const dependents = Array.from({ length: dependentTotal }, (_, i) => ({
    evidence_count: (i % 4) + 1,
    relationship_types: ["DEPENDS_ON"],
    repository: `consumer-app-${pad(i)}`,
  }));
  const consumers = Array.from({ length: 5 }, (_, i) => ({
    consumer_kinds: ["helm_values"],
    evidence_kinds: ["file_reference"],
    repository: `consumer-config-${pad(i)}`,
  }));
  const cappedInstances = capRows(instances);
  const cappedDependents = capRows(dependents);
  const limitations = cappedDependents.cut ? ["dependents_truncated"] : [];
  return {
    capability: "service.context.read",
    data: {
      consumer_repositories: consumers,
      dependents: cappedDependents.rows,
      entrypoints: [
        {
          environment: "prod-us-east-1",
          target: `${name}.example.test`,
          type: "hostname",
          visibility: "public",
        },
      ],
      environments: ["prod-us-east-1", "staging-us-east-1"],
      hostnames: [
        {
          environment: "prod-us-east-1",
          hostname: `${name}.example.test`,
          relative_path: "values/prod.yaml",
        },
        {
          environment: "staging-us-east-1",
          hostname: `${name}.staging.example.test`,
          relative_path: "values/staging.yaml",
        },
      ],
      instances: cappedInstances.rows,
      limitations,
      name,
      network_paths: [
        {
          environment: "prod-us-east-1",
          from: `${name}.example.test`,
          from_type: "hostname",
          path_type: "hostname_to_runtime",
          platform_kind: "eks",
          to: "cluster-1",
          to_type: "runtime_platform",
          visibility: "public",
        },
      ],
      partial_reasons: limitations,
      result_limits: {
        consumer_count: consumers.length,
        dependent_count: dependentTotal,
        entrypoint_count: 1,
        hostname_count: 2,
        instance_count: instanceTotal,
        limit: DEMO_CONTEXT_ROW_CAP,
        network_path_count: 1,
        ordering: "deterministic",
        truncated: cappedInstances.cut || cappedDependents.cut,
      },
    },
  };
}
