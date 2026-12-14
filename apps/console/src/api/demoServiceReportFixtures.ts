// api/demoServiceReportFixtures.ts
// Wire-faithful demo-mode fixtures for the /service-report workbench (#12803):
//   - GET /api/v0/investigations/services/{name}
//   - GET /api/v0/services/{name}/context (honors downstream_read_limit for
//     dependents/consumer_repositories and evidence_detail=handles vs full)
// All names are synthetic; no real org or account IDs appear anywhere.

export type DemoServiceReportResult =
  | { readonly ok: true; readonly capability: string; readonly data: Record<string, unknown> }
  | {
      readonly ok: false;
      readonly capability: string;
      readonly code: string;
      readonly detail: string;
    };

const DEMO_SERVICES: readonly string[] = ["checkout-service", "payments-api", "ledger-service"];

export function isDemoServiceReportPath(path: string): boolean {
  return path.startsWith("/api/v0/investigations/services/") || isDemoServiceContextPath(path);
}

export function isDemoServiceContextPath(path: string): boolean {
  return (
    path.startsWith("/api/v0/services/") &&
    path.endsWith("/context") &&
    !path.includes("/api-surface/") &&
    !path.includes("/downstream-consumers/")
  );
}

export function demoServiceReportResponse(
  path: string,
  params: URLSearchParams,
): DemoServiceReportResult | null {
  if (path.startsWith("/api/v0/investigations/services/")) {
    const name = decodeURIComponent(path.slice("/api/v0/investigations/services/".length));
    if (name.trim().length === 0 || !DEMO_SERVICES.includes(name)) {
      return {
        capability: "platform_impact.context_overview",
        code: "not_found",
        detail: `service "${name || "(empty)"}" not found`,
        ok: false,
      };
    }
    return {
      capability: "platform_impact.context_overview",
      data: demoInvestigationPacket(name),
      ok: true,
    };
  }
  if (isDemoServiceContextPath(path)) {
    const name = decodeURIComponent(
      path.slice("/api/v0/services/".length, path.length - "/context".length),
    );
    if (name.trim().length === 0 || !DEMO_SERVICES.includes(name)) {
      return {
        capability: "platform_impact.context_overview",
        code: "not_found",
        detail: `service "${name || "(empty)"}" not found`,
        ok: false,
      };
    }
    const limitParsed = parseDownstreamReadLimit(params.get("downstream_read_limit"));
    if (!limitParsed.ok) {
      return {
        capability: "platform_impact.context_overview",
        code: "invalid_argument",
        detail: limitParsed.detail,
        ok: false,
      };
    }
    return {
      capability: "platform_impact.context_overview",
      data: demoServiceContext(
        name,
        limitParsed.value,
        params.get("evidence_detail") === "handles",
      ),
      ok: true,
    };
  }
  return null;
}

function demoInvestigationPacket(name: string): Record<string, unknown> {
  return {
    coverage_summary: {
      downstream_read_limit: 25,
      evidence_family_count: 2,
      evidence_file_read_limit: 5000,
      reason: "demo fixture carries deployment_lanes and api_surface evidence",
      repositories_truncated: false,
      repositories_with_evidence_count: 1,
      repository_count: 2,
      result_limit: 50,
      state: "partial",
      truncated: false,
    },
    evidence_families_found: ["api_surface", "deployment_lanes"],
    investigation_findings: [
      {
        evidence_path: "deployment_lanes",
        family: "deployment_lanes",
        summary: "Demo ECS deployment lane observed in demo-prod",
      },
      {
        evidence_path: "api_surface",
        family: "api_surface",
        summary: "Demo HTTP handler routes indexed for service",
      },
    ],
    recommended_next_calls: [
      {
        arguments: { workload_id: name },
        reason: "open the dependency graph",
        tool: "get_service_story",
      },
    ],
    repositories_considered: [
      {
        evidence_families: ["api_surface", "deployment_lanes"],
        evidence_family_count: 2,
        repo_id: `repository:${name}`,
        repo_name: `${name}-repo`,
        roles: ["service_owner", "deployment_source"],
      },
      {
        evidence_families: [],
        evidence_family_count: 0,
        repo_id: "repository:demo-shared-repo",
        repo_name: "demo-shared-repo",
        roles: ["graph_dependent"],
      },
    ],
    repositories_with_evidence: [
      {
        evidence_families: ["api_surface", "deployment_lanes"],
        evidence_family_count: 2,
        repo_id: `repository:${name}`,
        repo_name: `${name}-repo`,
        roles: ["service_owner", "deployment_source"],
      },
    ],
    service_context_path: `/api/v0/services/${name}/context`,
    service_name: name,
    service_story_path: `/api/v0/services/${name}/story`,
  };
}

function demoServiceContext(
  name: string,
  downstreamLimit: number,
  handles: boolean,
): Record<string, unknown> {
  const allDependents = [
    { name: "gateway-edge", relationship_type: "CALLS", repo_id: "repository:gateway-edge" },
    { name: "orders-worker", relationship_type: "DEPENDS_ON", repo_id: "repository:orders-worker" },
  ];
  const dependents = allDependents.slice(0, downstreamLimit);
  const allConsumers = ["repository:gateway-edge", "repository:orders-worker"];
  const consumerRepositories = allConsumers.slice(0, downstreamLimit);
  const dependentsTruncated = dependents.length < allDependents.length;
  const infrastructure = [
    {
      config_path: "deploy/demo.tf",
      kind: "terraform",
      name: `demo-${name}-service`,
      provider: "demo",
    },
    {
      config_path: "deploy/demo.tf",
      kind: "ecs_service",
      name: `demo-${name}`,
      provider: "demo",
    },
    { config_path: "k8s/demo.yaml", kind: "deployment", name: `demo-${name}`, provider: "demo" },
  ];
  const cloudResources = [
    { environment: "demo-prod", kind: "ecs_service", name: `demo-${name}-svc`, provider: "demo" },
    {
      environment: "demo-prod",
      kind: "load_balancer",
      name: `demo-${name}-alb`,
      provider: "demo",
    },
  ];
  const limitations = [
    "demo fixture omits provisioning chains",
    ...(dependentsTruncated ? ["dependents_truncated"] : []),
  ];
  const partialReasons = [...new Set(limitations)].sort();
  return {
    cloud_resources: cloudResources,
    consumer_repositories: consumerRepositories,
    dependents,
    dependents_truncated: dependentsTruncated,
    deployment_evidence: handles
      ? {
          artifacts: [
            {
              artifact_family: "container_image",
              id: `demo:${name}:artifact`,
              relationship_type: "RUNS_IMAGE",
            },
          ],
        }
      : {
          artifacts: [
            {
              artifact_family: "container_image",
              artifact_name: `demo-registry/${name}:latest`,
              id: `demo:${name}:artifact`,
              relationship_type: "RUNS_IMAGE",
              source_tool: "docker",
            },
          ],
        },
    deployment_overview: {
      cloud_resource_count: cloudResources.length,
      environments: ["demo-prod"],
    },
    entrypoints: [
      {
        environment: "demo-prod",
        target: `${name}.example.test`,
        type: "hostname",
        visibility: "public",
      },
    ],
    hostnames: [
      { environment: "demo-prod", hostname: `${name}.example.test`, reason: "demo hostname" },
    ],
    infrastructure,
    limitations,
    name,
    partial_reasons: partialReasons,
    repo_name: `${name}-repo`,
    result_limits: {
      artifact_count: 1,
      consumer_count: allConsumers.length,
      dependent_count: allDependents.length,
      downstream_read_limit: downstreamLimit,
      downstream_render_limit: Math.max(50, downstreamLimit),
      entrypoint_candidate_count: 0,
      entrypoint_count: 1,
      hostname_count: 1,
      infrastructure_count: infrastructure.length,
      instance_count: 1,
      limit: 50,
      network_path_count: 0,
      ordering: "deterministic",
      truncated: dependentsTruncated,
    },
  };
}

function parseDownstreamReadLimit(
  raw: string | null,
): { readonly ok: true; readonly value: number } | { readonly ok: false; readonly detail: string } {
  const trimmed = raw?.trim() ?? "";
  if (trimmed === "") return { ok: true, value: 25 };
  if (!/^-?\d+$/.test(trimmed)) {
    return { detail: "downstream_read_limit must be a non-negative integer", ok: false };
  }
  const parsed = Number.parseInt(trimmed, 10);
  if (parsed < 0) {
    return { detail: "downstream_read_limit must be a non-negative integer", ok: false };
  }
  if (parsed === 0) return { ok: true, value: 25 };
  return { ok: true, value: Math.min(100, parsed) };
}
