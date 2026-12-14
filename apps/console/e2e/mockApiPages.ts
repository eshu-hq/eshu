// mockApiPages.ts — Page-level API mock handlers for Playwright e2e tests.
//
// Called from mockApi.ts after boot-critical endpoints are handled.
// Each handler returns `true` if it matched and fulfilled the route,
// so the caller (mockApi.ts) knows not to apply the fallback.
// Overflow handlers (impact paths, code, repo, freshness, ask, SBOM) live in
// mockApiPagesExt.ts to stay within the 500-line file limit; the Cloud
// workbench routes live in mockApiCloud.ts and the /impact workbench routes
// (blast radius, change surface, deployment trace, packet) in mockApiImpact.ts;
// the /cloud-drift workbench routes live in mockApiCloudDrift.ts.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import { handleCloudDriftRoute } from "./mockApiCloudDrift.ts";
import { handlePageRouteExt } from "./mockApiPagesExt.ts";
import { demoServiceContext } from "../src/api/demoServiceStoryFixtures.ts";

export async function handlePageRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  // ── Page-level: /cloud-drift workbench (all seven routes, wire-faithful) ──
  if (await handleCloudDriftRoute(route, path, method, params)) return true;

  // ── Page-level: entity resolution / service context ──
  if (method === "POST" && path.includes("/impact/entity-map")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            from: "checkout-service",
            resolution: {
              candidates: [
                { id: "workload:checkout-service", labels: ["Workload"], name: "checkout-service" },
              ],
            },
            evidence: {
              relationships: [
                {
                  direction: "outgoing",
                  entity_id: "workload:payments-api",
                  entity_labels: ["Workload"],
                  entity_name: "payments-api",
                  relationship_type: "DEPENDS_ON",
                },
                {
                  direction: "outgoing",
                  entity_id: "service:ledger-service",
                  entity_labels: ["Service"],
                  entity_name: "ledger-service",
                  relationship_type: "DEPENDS_ON",
                },
              ],
            },
          },
          "impact.entity_map",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: code structure inventory ──
  if (method === "POST" && path === "/api/v0/code/structure/inventory") {
    let body: Record<string, unknown> = {};
    try {
      body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    } catch {
      body = {};
    }
    const repoId =
      typeof body.repo_id === "string" && body.repo_id.trim() !== ""
        ? body.repo_id.trim()
        : "repository:checkout-service";
    const repoSlug = repoId.replace(/^repository:/, "") || "checkout-service";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            next_offset: null,
            results: [
              {
                end_line: 48,
                entity_id: `content-entity:demo:${repoSlug}:handleCheckout`,
                entity_name: "handleCheckout",
                entity_type: "Function",
                file_path: "src/checkout/handler.ts",
                language: "typescript",
                repo_id: repoId,
                start_line: 12,
              },
              {
                end_line: 64,
                entity_id: `content-entity:demo:${repoSlug}:chargeCard`,
                entity_name: "chargeCard",
                entity_type: "Function",
                file_path: "src/checkout/payment.ts",
                language: "typescript",
                repo_id: repoId,
                start_line: 18,
              },
              {
                end_line: 31,
                entity_id: `content-entity:demo:${repoSlug}:validateCart`,
                entity_name: "validateCart",
                entity_type: "Function",
                file_path: "src/checkout/cart.ts",
                language: "typescript",
                repo_id: repoId,
                start_line: 5,
              },
            ],
            truncated: false,
          },
          "code.structure.inventory",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: code relationship story ──
  if (method === "POST" && path === "/api/v0/code/relationships/story") {
    let body: Record<string, unknown> = {};
    try {
      body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    } catch {
      body = {};
    }
    const repoId =
      typeof body.repo_id === "string" && body.repo_id.trim() !== ""
        ? body.repo_id.trim()
        : "repository:checkout-service";
    const repoSlug = repoId.replace(/^repository:/, "") || "checkout-service";
    const entityId =
      typeof body.entity_id === "string" && body.entity_id.trim() !== ""
        ? body.entity_id.trim()
        : `content-entity:demo:${repoSlug}:handleCheckout`;
    const entityName = entityId.split(":").pop() || "handleCheckout";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            entity_id: entityId,
            labels: ["Function"],
            name: entityName,
            relationships: [
              {
                direction: "outgoing",
                provenance: {
                  confidence: 0.94,
                  confidence_tier: "high",
                  method: "ast_call",
                  source_family: "parser",
                  truth_state: "exact",
                },
                source_end_line: 48,
                source_file_path: "src/checkout/handler.ts",
                source_id: entityId,
                source_name: entityName,
                source_repo_id: repoId,
                source_start_line: 12,
                target_end_line: 64,
                target_file_path: "src/checkout/payment.ts",
                target_id: `content-entity:demo:${repoSlug}:chargeCard`,
                target_name: "chargeCard",
                target_repo_id: repoId,
                target_start_line: 18,
                type: "CALLS",
              },
              {
                direction: "outgoing",
                provenance: {
                  confidence: 0.98,
                  confidence_tier: "high",
                  method: "ast_import",
                  source_family: "parser",
                  truth_state: "exact",
                },
                source_file_path: "src/checkout/handler.ts",
                source_id: entityId,
                source_name: entityName,
                source_repo_id: repoId,
                target_file_path: "src/checkout/cart.ts",
                target_id: `content-entity:demo:${repoSlug}:validateCart`,
                target_name: "validateCart",
                target_repo_id: repoId,
                type: "IMPORTS",
              },
            ],
            scope: { repo_id: repoId },
            target_resolution: {
              entity_id: entityId,
              name: entityName,
              repo_id: repoId,
              status: "resolved",
            },
          },
          "code.relationships.story",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: code relationships ──
  if (method === "POST" && path.includes("/code/relationships")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            from: "repository:checkout-service",
            relationships: [
              { type: "imports", count: 120, entities: [{ name: "express", kind: "package" }] },
              { type: "calls", count: 87, entities: [{ name: "processOrder", kind: "function" }] },
            ],
          },
          "code.relationships",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: relationships catalog ──
  if (method === "POST" && path.includes("/relationships/catalog")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            verbs: [
              {
                verb: "IMPORTS",
                layer: "code",
                count: 1840,
                evidence: "code analysis",
                detail: "File imports a module",
              },
              {
                verb: "DEPENDS_ON",
                layer: "deploy",
                count: 280,
                evidence: "infrastructure tooling",
                detail: "Service depends on another",
                source_tools: { terraform: 215, helm: 65 },
              },
              {
                verb: "DEPLOYS_FROM",
                layer: "deploy",
                count: 28,
                evidence: "infrastructure tooling",
                detail: "Workload built from a repo",
                source_tools: { helm: 28 },
              },
            ],
            verb_count: 3,
            total_edges: 2148,
            layer_count: 2,
          },
          "relationships.catalog",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: relationships edges ──
  if (method === "POST" && path.includes("/relationships/edges")) {
    // postDataJSON() is synchronous in Playwright (returns null | Serializable,
    // not a Promise), so it must be guarded with a try/catch, not `.catch()`.
    let body: Record<string, unknown> = {};
    try {
      body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    } catch {
      body = {};
    }
    const sourceTool = typeof body?.source_tool === "string" ? body.source_tool : "";
    const baseEdges = [
      {
        source_id: "file:server/index.ts",
        source_name: "server/index.ts",
        target_id: "pkg:express",
        target_name: "express",
        evidence: "import statement",
      },
      {
        source_id: "file:src/auth.ts",
        source_name: "src/auth.ts",
        target_id: "pkg:jsonwebtoken",
        target_name: "jsonwebtoken",
        evidence: "import statement",
        source_tool: "terraform",
      },
    ];
    const edges = sourceTool ? baseEdges.filter((e) => e.source_tool === sourceTool) : baseEdges;
    const responseData: Record<string, unknown> = {
      verb: body?.verb ?? "IMPORTS",
      layer: "code",
      evidence: "code analysis",
      detail: "File imports a module",
      edges,
      truncated: false,
      limit: 50,
    };
    if (sourceTool) responseData.source_tool = sourceTool;
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope(responseData, "relationships.edges")),
    });
    return true;
  }

  // ── Page-level: freshness causality ──
  if (method === "GET" && path === "/api/v0/status/freshness-causality") {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope({ events: [] }, "status.freshness")),
    });
    return true;
  }

  // ── Page-level: changed since ──
  if (method === "GET" && path.includes("/freshness/changed-since")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            services: [
              { name: "checkout-service", changed: true, last_change: new Date().toISOString() },
            ],
          },
          "freshness.changed_since",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: service-report investigation packet ──
  if (method === "GET" && path.startsWith("/api/v0/investigations/services/")) {
    const name =
      decodeURIComponent(path.slice("/api/v0/investigations/services/".length)) ||
      "checkout-service";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            coverage_summary: {
              downstream_read_limit: 25,
              evidence_family_count: 2,
              evidence_file_read_limit: 5000,
              reason: "e2e mock carries deployment_lanes and api_surface evidence",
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
                summary: "E2E ECS service declaration observed",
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
          },
          "platform_impact.context_overview",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: topology & exposure ingress service context ──
  if (method === "GET" && path.includes("/services/") && path.includes("/context")) {
    const rawName = decodeURIComponent(
      path.slice(path.indexOf("/services/") + "/services/".length, path.indexOf("/context")),
    );
    const shortName = rawName.replace(/^(workload|service):/, "") || "checkout-service";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            // Row lists, totals, and cut reasons come from the shared wire-faithful
            // fixture so /service-story's Context tab pages real bounded rows
            // (#12802); the ingress keys below stay as the /exposure tab expects.
            ...contextRowLists(demoServiceContext(shortName).data),
            name: shortName,
            repo_name: shortName,
            deployment_overview: {
              cloud_resource_count: 1,
              environments: ["prod-us-east-1"],
            },
            dependents_truncated: false,
            environments: ["prod-us-east-1"],
            result_limits: {
              artifact_count: 0,
              consumer_count: 0,
              dependent_count: 0,
              downstream_read_limit: 25,
              downstream_render_limit: 50,
              entrypoint_candidate_count: 0,
              entrypoint_count: 1,
              hostname_count: 0,
              infrastructure_count: 1,
              instance_count: 1,
              limit: 50,
              network_path_count: 0,
              ordering: "deterministic",
              truncated: false,
            },
            entities: [
              { id: `service:${shortName}`, kind: "service", name: shortName },
              { id: `deployment:${shortName}`, kind: "deployment", name: shortName },
            ],
            entrypoints: [
              {
                type: "hostname",
                target: `${shortName}.example.test`,
                visibility: "public",
              },
            ],
            infrastructure: [
              {
                file_path: "deploy/e2e.tf",
                kind: "terraform",
                name: `${shortName}-service`,
                provider: "e2e",
              },
            ],
            cloud_resources: [
              {
                environment: "prod-us-east-1",
                kind: "ecs_service",
                name: `${shortName}-svc`,
                provider: "e2e",
              },
            ],
            network_paths: [
              {
                path_type: "hostname_to_runtime",
                from_type: "hostname",
                from: `${shortName}.example.test`,
                to_type: "runtime_platform",
                to: `${shortName}-eks`,
                platform_kind: "eks",
                environment: "prod-us-east-1",
                visibility: "public",
                reason: "ingress host maps to the EKS runtime via Cloudflare edge",
              },
            ],
            ingress_posture: {
              waf_coverage: "protected",
              tls_termination: "terminated",
              edge_count: 1,
              waf_protected: 1,
              tls_terminated: 1,
              reason: "observed across 1 internet-facing edge resource",
            },
          },
          "services.context",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: capabilities ──
  if (method === "GET" && path === "/api/v0/capabilities") {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          [
            { capability: "graph_read", description: "Read graph data", satisfied: true },
            { capability: "security_read", description: "Read security data", satisfied: true },
          ],
          "capabilities.list",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: surface inventory ──
  if (method === "GET" && path === "/api/v0/surface-inventory") {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            surfaces: [
              {
                name: "checkout-service",
                type: "service",
                repo: "sample/checkout-service",
                language: "TypeScript",
              },
            ],
          },
          "surface_inventory.list",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: observability ──
  if (method === "GET" && path.includes("/observability/")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope({ correlations: [] }, "observability.coverage")),
    });
    return true;
  }

  // ── Page-level: replatforming ──
  if (method === "POST" && path.includes("/replatforming/")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope({ rollups: [] }, "replatforming.rollups")),
    });
    return true;
  }

  // Delegate overflow handlers (incidents, admin, impact paths, code,
  // repo, freshness, ask, SBOM) to the companion module.
  return handlePageRouteExt(route, path, method);
}

// contextRowLists keeps only the bounded row lists, totals, and cut reasons of
// the shared service-context fixture; entrypoints and network_paths stay owned
// by the exposure ingress mock above.
function contextRowLists(data: Record<string, unknown>): Record<string, unknown> {
  const keys = [
    "consumer_repositories",
    "dependents",
    "deployment_overview",
    "hostnames",
    "instances",
    "limitations",
    "partial_reasons",
    "result_limits",
  ];
  return Object.fromEntries(keys.map((key) => [key, data[key]]));
}
