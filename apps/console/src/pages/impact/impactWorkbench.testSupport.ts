// Fixtures for the /impact workbench component tests: a checkout-service review
// whose change surface and deployment trace agree on identity, so both graph
// modes are selectable, plus a repository blast radius.
import type { EshuApiClient } from "../../api/client";

export interface RecordedCall {
  readonly body: Record<string, unknown>;
  readonly path: string;
}

export function truth(capability: string): Record<string, unknown> {
  return {
    basis: "hybrid_graph_and_content",
    capability,
    freshness: { state: "fresh" },
    level: "exact",
    profile: "local_authoritative",
  };
}

export function workbenchClient(
  calls: RecordedCall[] = [],
  overrides: { readonly traceWorkloadId?: string; readonly symbolCount?: number } = {},
): EshuApiClient {
  return {
    post: async (path: string, body: Record<string, unknown>) => {
      calls.push({ body, path });
      if (path === "/api/v0/impact/change-surface/investigate") {
        return {
          data: changeSurface(overrides.symbolCount ?? 7),
          error: null,
          truth: truth("platform_impact.change_surface"),
        };
      }
      if (path === "/api/v0/impact/trace-deployment-chain") {
        return {
          data: trace(overrides.traceWorkloadId ?? "workload:checkout-service"),
          error: null,
          truth: truth("platform_impact.deployment_chain"),
        };
      }
      if (path === "/api/v0/impact/blast-radius") {
        return {
          data: {
            affected: [
              { hops: 1, repo: "payments-api", repo_id: "repository:payments-api", tier: "tier-1" },
            ],
            affected_count: 1,
            limit: 25,
            target: "checkout-service",
            target_type: "repository",
            truncated: false,
          },
          error: null,
          truth: truth("platform_impact.blast_radius"),
        };
      }
      throw new Error(`unexpected path ${path}`);
    },
  } as unknown as EshuApiClient;
}

function changeSurface(symbolCount: number): Record<string, unknown> {
  return {
    code_surface: {
      matched_file_count: symbolCount,
      source_backends: ["content_store"],
      symbol_count: symbolCount,
      touched_symbols: Array.from({ length: symbolCount }, (_, index) => ({
        entity_id: `entity:fn${index}`,
        entity_name: `fn${index}`,
        entity_type: "Function",
        language: "typescript",
        relative_path: `src/fn${index}.ts`,
        repo_id:
          index === 0
            ? "repository:checkout-service"
            : index === 1
              ? ""
              : "repository:checkout-service",
      })),
    },
    coverage: {
      direct_count: 2,
      limit: 25,
      max_depth: 4,
      query_shape: "resolved_change_surface_traversal",
      transitive_count: 0,
      truncated: false,
    },
    direct_impact: [
      {
        depth: 1,
        id: "workload:payments-api",
        labels: ["Workload"],
        name: "payments-api",
        repo_id: "repository:payments-api",
      },
      { depth: 1, id: "thing:opaque", labels: ["Opaque"], name: "opaque-node", repo_id: "" },
    ],
    impact_summary: { direct_count: 2, total_count: 2, transitive_count: 0 },
    scope: { limit: 25, max_depth: 4, target: "checkout-service", target_type: "service" },
    source_backend: "hybrid_graph_and_content",
    target_resolution: {
      input: "checkout-service",
      selected: {
        id: "workload:checkout-service",
        labels: ["Workload"],
        name: "checkout-service",
        repo_id: "repository:checkout-service",
      },
      status: "resolved",
      target_type: "service",
      truncated: false,
    },
    transitive_impact: [],
    truncated: false,
  };
}

function trace(workloadId: string): Record<string, unknown> {
  return {
    cloud_resources: [
      { id: "cloud:queue", name: "checkout-events", resource_type: "aws_sqs_queue" },
    ],
    deployment_sources: [
      {
        relationship_type: "DEPLOYS_FROM",
        repo_id: "repository:checkout-deploy",
        repo_name: "checkout-deploy",
        source_id: "repository:checkout-deploy",
        target_id: "repository:checkout-service",
      },
    ],
    instances: [],
    k8s_resources: [],
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    service_name: "checkout-service",
    story: "checkout-service deploys from checkout-deploy.",
    topology_edges: [
      {
        relationship_type: "DEFINES",
        source_id: "repository:checkout-service",
        target_id: workloadId,
      },
    ],
    workload_id: workloadId,
  };
}
