// api/demoServiceReportFixtures.ts
// Demo-mode fixtures for the /service-report workbench (#12803):
//   - GET /api/v0/investigations/services/{name}
//   - GET /api/v0/services/{name}/context (honors downstream_read_limit and
//     evidence_detail=handles like the Go route)
// All names are synthetic; no real org or account IDs appear anywhere.

export type DemoServiceReportResult =
  | { readonly ok: true; readonly capability: string; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly capability: string; readonly detail: string };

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
        detail: `demo service ${name || "(empty)"} not found`,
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
        detail: `demo service ${name || "(empty)"} not found`,
        ok: false,
      };
    }
    return {
      capability: "platform_impact.context_overview",
      data: demoServiceContext(name, params),
      ok: true,
    };
  }
  return null;
}

function demoInvestigationPacket(name: string): Record<string, unknown> {
  return {
    coverage_summary: {
      evidence_family_count: 2,
      reason: "demo fixture carries deployment and source evidence",
      repository_count: 2,
      repositories_truncated: false,
      repositories_with_evidence_count: 1,
      state: "partial",
      truncated: false,
    },
    evidence_families_found: ["deployment", "source"],
    investigation_findings: [
      {
        evidence_path: "deploy/demo.tf",
        family: "deployment",
        summary: "Demo ECS service declaration observed",
      },
      {
        evidence_path: "src/demo.ts",
        family: "source",
        summary: "Demo source handler observed",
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
        evidence_families: ["deployment", "source"],
        repo_name: `${name}-repo`,
        roles: ["service"],
      },
      { evidence_families: [], repo_name: "demo-shared-repo", roles: ["library"] },
    ],
    repositories_with_evidence: [
      {
        evidence_families: ["deployment", "source"],
        repo_name: `${name}-repo`,
        roles: ["service"],
      },
    ],
    service_context_path: `/api/v0/services/${name}/context`,
    service_name: name,
    service_story_path: `/api/v0/services/${name}/story`,
  };
}

function demoServiceContext(name: string, params: URLSearchParams): Record<string, unknown> {
  const limit = clampLimit(Number(params.get("downstream_read_limit")));
  const handles = params.get("evidence_detail") === "handles";
  return {
    counts: { cloud_resource_count: 2, infrastructure_count: 3 },
    deployment_evidence: {
      artifacts: handles ? [{ id: `demo:${name}:artifact`, relationship_type: "runs" }] : [],
    },
    environments: ["demo-prod"],
    hostnames: [
      { environment: "demo-prod", hostname: `${name}.example.test`, reason: "demo hostname" },
    ],
    entrypoints: [
      {
        environment: "demo-prod",
        target: `${name}.example.test`,
        type: "hostname",
        visibility: "public",
      },
    ],
    infrastructure: [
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
    ].slice(0, limit),
    cloud_resources: [
      { environment: "demo-prod", kind: "ecs_service", name: `demo-${name}-svc`, provider: "demo" },
      {
        environment: "demo-prod",
        kind: "load_balancer",
        name: `demo-${name}-alb`,
        provider: "demo",
      },
    ].slice(0, limit),
    limitations: ["demo fixture omits provisioning chains"],
    name,
    partial_reasons: [],
    repo_name: `${name}-repo`,
  };
}

function clampLimit(value: number): number {
  if (!Number.isFinite(value) || value < 0) {
    return 25;
  }
  return Math.min(100, Math.floor(value));
}
