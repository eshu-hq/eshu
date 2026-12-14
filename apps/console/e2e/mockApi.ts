// mockApi.ts — Playwright route-based mock for Eshu console API boot endpoints.
//
// Installed via page.route('**/eshu-api/**', ...) before the app boots.
// Handles boot-critical API endpoints inline; delegates page-level endpoints
// to mockApiPages.ts. Data shapes mirror the demo fixtures.
// Kept under 500 lines by delegating page handlers to a separate module.

import type { Page } from "playwright";
import { handleBootRouteExt } from "./mockApiBootExt.ts";
import { handleCatalogWorkbenchRoute } from "./mockApiCatalogWorkbench.ts";
import { handleCicdRoute } from "./mockApiCicd.ts";
import { handleCloudRoute } from "./mockApiCloud.ts";
import { handleDeadCodeRoute } from "./mockApiDeadCode.ts";
import { demoEntityContext, ENTITY_CONTEXT_PATH } from "../src/api/demoEntityWorkbenchFixtures.ts";
import { handleEntityWorkbenchRoute } from "./mockApiEntityWorkbench.ts";
import { handleDependencyRoute } from "./mockApiDependencies.ts";
import { handleCodeWorkbenchRoute } from "./mockApiCodeWorkbench.ts";
import { handleExposureRoute } from "./mockApiExposure.ts";
import { handleFindingsRoute } from "./mockApiFindings.ts";
import { handleIacRoute } from "./mockApiIac.ts";
import { handleServiceStoryRoute } from "./mockApiServiceStory.ts";
import { handleImagesRoute } from "./mockApiImages.ts";
import { handleImpactRoute } from "./mockApiImpact.ts";
import { handleNodesRoute } from "./mockApiNodes.ts";
import { handleRelationshipsRoute } from "./mockApiRelationships.ts";
import { handleRepositoriesRoute } from "./mockApiRepositories.ts";
import { handleReplatformingRoute } from "./mockApiReplatforming.ts";
import { handleSbomRoute } from "./mockApiSbom.ts";
import { handleSecretsIamRoute } from "./mockApiSecretsIam.ts";
import { handleVulnDetailRoute } from "./mockApiVulnDetail.ts";
import { handlePageRoute } from "./mockApiPages.ts";

export const truth = {
  basis: "e2e_mock",
  capability: "e2e_mock",
  freshness: { state: "fresh" as const },
  level: "exact" as const,
  profile: "e2e",
};

export function envelope<T>(data: T, capability: string, error: unknown = null) {
  return { data, error, truth: { ...truth, capability } };
}

export async function installMockApi(page: Page): Promise<void> {
  await page.route("**/eshu-api/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    // Normalize: strip the /eshu-api proxy prefix when the console talks
    // through the Vite dev server. Without normalization the path includes
    // /eshu-api/api/v0/... but all handlers match /api/v0/...
    let path = url.pathname;
    if (path.startsWith("/eshu-api")) {
      path = path.slice("/eshu-api".length);
    }
    const method = request.method();
    const params = url.searchParams;

    // ── Boot: session ──
    if (method === "GET" && path === "/api/v0/auth/browser-session") {
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          auth: {
            mode: "browser_session",
            all_scopes: true,
            permission_catalog_enforced: true,
            allowed_permission_features: [
              "identity_admin",
              "runtime_operations",
              "security_read",
              "cloud_read",
              "supply_chain_read",
              "graph_read",
              "ci_cd_read",
            ],
          },
          csrf_token: "mock-csrf-token",
          idle_expires_at: new Date(Date.now() + 86400000).toISOString(),
          absolute_expires_at: new Date(Date.now() + 86400000 * 7).toISOString(),
        }),
      });
    }

    // ── Boot: repositories ──
    if (await handleRepositoriesRoute(route, path, method, params)) return;

    // ── Page: /explorer companion tabs (entity resolve + entity context) ──
    const entityContextMatch = method === "GET" ? ENTITY_CONTEXT_PATH.exec(path) : null;
    if (
      (method === "POST" && path === "/api/v0/entities/resolve") ||
      (entityContextMatch !== null &&
        demoEntityContext(decodeURIComponent(entityContextMatch[1] ?? "")).status === 200)
    ) {
      if (await handleEntityWorkbenchRoute(route, path, method)) return;
    }

    // ── Page: nodes workbench (graph entity inventory + entity context) ──
    if (await handleNodesRoute(route, path, method, params)) return;

    // ── Boot: catalog ──
    if (method === "GET" && path === "/api/v0/catalog") {
      const allServices = [
        {
          id: "checkout-service",
          name: "checkout-service",
          kind: "service",
          repo_name: "checkout-service",
          repo_id: "repository:checkout-service",
          environments: ["prod-us-east-1"],
          materialization_status: "materialized",
          tier: "tier-1",
          category: "service",
          domain: "payments",
          language: "TypeScript",
        },
        {
          id: "payments-api",
          name: "payments-api",
          kind: "service",
          repo_name: "payments-api",
          repo_id: "repository:payments-api",
          environments: ["prod-us-east-1"],
          materialization_status: "materialized",
          tier: "tier-1",
          category: "service",
          domain: "payments",
          language: "TypeScript",
        },
        {
          id: "ledger-service",
          name: "ledger-service",
          kind: "service",
          repo_name: "ledger-service",
          repo_id: "repository:ledger-service",
          environments: ["prod-us-east-1"],
          materialization_status: "materialized",
          tier: "tier-2",
          category: "service",
          domain: "finance",
          language: "Go",
        },
        {
          id: "lib-common",
          name: "lib-common",
          kind: "library",
          repo_name: "lib-common",
          repo_id: "repository:lib-common",
          environments: [],
          materialization_status: "materialized",
          tier: "library",
          category: "library",
          domain: "core-engineering",
          language: "TypeScript",
        },
      ];
      const rawLimit = (params.get("limit") ?? "").trim();
      const rawOffset = (params.get("offset") ?? "").trim();
      const parsedLimit = /^-?\d+$/.test(rawLimit) ? Number.parseInt(rawLimit, 10) : 2000;
      const limit = parsedLimit <= 0 ? 2000 : Math.min(5000, parsedLimit);
      const parsedOffset = /^-?\d+$/.test(rawOffset) ? Number.parseInt(rawOffset, 10) : 0;
      const offset = parsedOffset < 0 ? 0 : parsedOffset;
      if (offset > 10000) {
        return route.fulfill({
          status: 400,
          contentType: "application/json",
          body: JSON.stringify({ error: "Bad Request", detail: "offset exceeds maximum of 10000" }),
        });
      }
      const page = allServices.slice(offset, offset + limit);
      const truncated = offset + page.length < allServices.length;
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(
          envelope(
            {
              count: page.length,
              limit,
              offset,
              ...(truncated ? { next_offset: offset + limit } : {}),
              services: page,
              truncated,
              workloads: page,
              workloads_truncated: truncated,
              repositories: [
                { id: "repository:checkout-service", name: "checkout-service" },
                { id: "repository:payments-api", name: "payments-api" },
              ],
            },
            "catalog.list",
          ),
        ),
      });
    }

    // ── Boot: ecosystem overview ──
    if (method === "GET" && path === "/api/v0/ecosystem/overview") {
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(
          envelope(
            { repo_count: 6, workload_count: 9, platform_count: 2, instance_count: 14 },
            "ecosystem.overview",
          ),
        ),
      });
    }

    // ── Boot: index status ──
    if (method === "GET" && path === "/api/v0/index-status") {
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          status: "complete",
          repository_count: 6,
          queue: { outstanding: 12, pending: 0, in_flight: 2, dead_letter: 0, succeeded: 41280 },
          coordinator: { collector_instances: [] },
        }),
      });
    }

    // ── Boot: ingesters ──
    if (method === "GET" && path === "/api/v0/status/ingesters") {
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(
          envelope(
            [
              {
                id: "git-primary",
                kind: "git",
                state: "healthy",
                facts: 41280,
                freshness: "fresh",
              },
              {
                id: "k8s-observer",
                kind: "kubernetes",
                state: "healthy",
                facts: 12040,
                freshness: "fresh",
              },
              {
                id: "vuln-intel",
                kind: "vulnerability_intelligence",
                state: "healthy",
                facts: 8810,
                freshness: "fresh",
              },
            ],
            "status.ingesters",
          ),
        ),
      });
    }

    // ── Boot + page: SBOM attestations, inventory, & components (wire-faithful) ──
    if (await handleSbomRoute(route, path, method, params)) {
      return;
    }

    // ── Boot + page: dependencies, ecosystem graph, dependency chains ──
    if (await handleDependencyRoute(route, path, method, params)) {
      return;
    }

    // ── Page: cloud resources, resource summary, canonical inventory ──
    if (await handleCloudRoute(route, path, method, params)) {
      return;
    }

    // ── Page: impact workbench (blast, change surface, trace, packet) ──
    if (await handleImpactRoute(route, path, method, params)) {
      return;
    }

    // ── Boot + page: container images, tag history, & reducer identities ──
    if (await handleImagesRoute(route, path, method, params)) return;

    // ── Boot + page: IaC inventory and Terraform catalogs (wire-faithful) ──
    if (await handleIacRoute(route, path, method, params)) return;

    if (await handleBootRouteExt(route, path, method, params)) return;

    // ── Boot + page: dead code workbench (scan, cross-repo, investigate) ──
    if (await handleDeadCodeRoute(route, path, method)) {
      return;
    }

    // ── Page: replatforming workbench (selectors, rollups, plans, ownership) ──
    if (await handleReplatformingRoute(route, path, method, params)) return;

    // ── Page: /vulnerabilities/:id workbench (advisory detail, scoped findings, packet, CVE correlation) ──
    if (await handleVulnDetailRoute(route, path, method, params)) {
      return;
    }

    // ── Boot: vulnerability findings ──
    if (method === "GET" && path.includes("/supply-chain/impact/findings")) {
      const items =
        params.get("impact_status") === "affected_derived"
          ? [
              {
                finding_id: "finding:ghsa-yyyy",
                advisory_id: "GHSA-yyyy",
                package_name: "axios",
                severity: "medium",
                cvss_score: 5.3,
                kev: false,
                fixed_version: "1.7.0",
                repository_id: "repository:checkout-service",
              },
            ]
          : [
              {
                finding_id: "finding:cve-2024-0001",
                advisory_id: "CVE-2024-0001",
                package_name: "sample-lib",
                severity: "high",
                cvss_score: 8.1,
                kev: false,
                fixed_version: "2.0.1",
                repository_id: "repository:checkout-service",
              },
            ];
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(envelope({ findings: items }, "supply_chain.findings")),
      });
    }

    // ── Boot: ArgoCD apps ──
    if (method === "POST" && path.includes("/infra/resources/search")) {
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(
          envelope(
            [
              {
                id: "app:checkout-prod",
                name: "checkout-prod",
                kind: "argocd_application",
                repo_slug: "sample/infra-config",
                environment: "prod-us-east-1",
              },
            ],
            "infra.resources",
          ),
        ),
      });
    }

    // ── Page: CI/CD workbench (count, inventory, correlations, runs, deployments) ──
    if (await handleCicdRoute(route, path, method, params)) {
      return;
    }

    // ── Page: Secrets & IAM workbench (summary, chains, paths, privileges, gaps) ──
    if (await handleSecretsIamRoute(route, path, method, params)) {
      return;
    }

    // ── Page: Findings & Scanning Alerts workbench (cloud summary/list, code & secret alerts) ──
    if (await handleFindingsRoute(route, path, method, params)) {
      return;
    }

    // ── Page: Exposure & Attack Surface workbench (compute posture, security groups, Cloudflare edge) ──
    if (await handleExposureRoute(route, path, method, params)) {
      return;
    }

    // ── Page: Service Catalog & Ownership workbench (correlations, CODEOWNERS) ──
    if (await handleCatalogWorkbenchRoute(route, path, method, params)) {
      return;
    }

    // ── Page: Code Graph workbench (call-chain, divergence, flow, hints) ──
    if (await handleCodeWorkbenchRoute(route, path, method, params)) {
      return;
    }

    // ── Page: Relationships workbench (verb catalog + cursor-paginated edges) ──
    if (await handleRelationshipsRoute(route, path, method)) {
      return;
    }

    // Delegate remaining (page-level) endpoints to the separate module.
    if (await handlePageRoute(route, path, method, params)) {
      return;
    }

    // ── Page: /service-story workbench (service story dossier + visualization derive) ──
    if (await handleServiceStoryRoute(route, path, method)) {
      return;
    }

    // ── Fallback for any unmatched /eshu-api call ──
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope(null, "e2e.fallback")),
    });
  });
}
