// mockApiDependencies.ts — Playwright mock handlers for the Dependencies
// workbench: the package dependency inventory, the ecosystem dependency graph,
// and package-registry dependency chains. Bodies use the real wire fields so
// the console's loaders map them exactly as they map a live response.
//
// dependencyMockBody is pure (path + params -> envelope or null) so the
// shapes are unit-tested; handleDependencyRoute fulfils a Playwright route.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";

interface MockEdge {
  readonly target: string;
  readonly target_id: string;
  readonly verb: string;
  readonly source_tool: string;
}

interface MockRepo {
  readonly id: string;
  readonly name: string;
  readonly repo_slug: string;
  readonly file_count: number;
  readonly entity_count: number;
  readonly languages: readonly string[];
  readonly entity_types: readonly string[];
  readonly platform: boolean;
  readonly edges: readonly MockEdge[];
}

function edge(target: string, verb: string, sourceTool: string): MockEdge {
  return { target, target_id: `repository:${target}`, verb, source_tool: sourceTool };
}

function repo(
  name: string,
  languages: readonly string[],
  platform: boolean,
  edges: readonly MockEdge[],
): MockRepo {
  return {
    id: `repository:${name}`,
    name,
    repo_slug: `sample/${name}`,
    file_count: 20 + edges.length * 7,
    entity_count: 120 + edges.length * 31,
    languages,
    entity_types: ["Function", "File"],
    platform,
    edges,
  };
}

// Sample graph over the mock repository inventory in mockApi.ts. Each scope
// filter mirrors the server rule: connected = has an edge either way,
// platform = platform/IaC evidence, all = everything.
const MOCK_REPOS: readonly MockRepo[] = [
  repo("checkout-service", ["TypeScript"], false, [
    edge("payments-api", "DEPENDS_ON", "helm"),
    edge("infra-config", "DEPLOYS_FROM", "argocd"),
  ]),
  repo("frontend-app", ["TypeScript"], false, []),
  repo("infra-config", ["HCL", "YAML"], true, [
    edge("ledger-service", "PROVISIONS_PLATFORM", "terraform"),
    edge("payments-api", "SATISFIED_BY", "crossplane"),
  ]),
  repo("ledger-service", ["Go"], false, [edge("lib-common", "DEPENDS_ON", "terraform")]),
  repo("lib-common", ["Go"], false, []),
  repo("payments-api", ["Go", "Python"], false, [edge("ledger-service", "DEPENDS_ON", "helm")]),
];

function connected(candidate: MockRepo): boolean {
  return (
    candidate.edges.length > 0 ||
    MOCK_REPOS.some((other) => other.edges.some((e) => e.target_id === candidate.id))
  );
}

// ecosystemGraphMock returns the dependency-graph payload for one scope.
export function ecosystemGraphMock(scope: string, includeSummaries: boolean) {
  const validScope = scope === "platform" || scope === "all" ? scope : "connected";
  const selected = MOCK_REPOS.filter((candidate) =>
    validScope === "all"
      ? true
      : validScope === "platform"
        ? candidate.platform
        : connected(candidate),
  );
  return {
    org: "sample",
    generated_at: "2026-01-01T00:00:00Z",
    scope: validScope,
    total_repos: selected.length,
    truncated: false,
    repositories: selected.map(
      ({ platform: _platform, file_count, entity_count, languages, entity_types, ...rest }) => ({
        ...rest,
        ...(includeSummaries ? { file_count, entity_count, languages, entity_types } : {}),
        dependencies: rest.edges.map((e) => e.target),
      }),
    ),
  };
}

function dependencyRecord(direction: string, anchor: string, related: string, index: number) {
  return {
    direction,
    anchor_package: anchor,
    anchor_package_id: `npm://registry.example/${anchor}`,
    declaring_version: "1.0.0",
    related_package: related,
    related_package_id: `npm://registry.example/${related}`,
    related_ecosystem: "npm",
    dependency_range: `^${index + 1}.0.0`,
    dependency_type: "runtime",
    optional: index === 2,
    edge_id: `edge:${direction}:${anchor}:${related}`,
  };
}

// dependenciesMock answers GET /api/v0/dependencies. Forward browses the
// sample packages; reverse lists dependents of the anchor package.
export function dependenciesMock(params: URLSearchParams) {
  const direction = params.get("direction") === "reverse" ? "reverse" : "forward";
  const pkg = params.get("package") ?? "";
  const pairs: ReadonlyArray<readonly [string, string]> =
    direction === "reverse"
      ? [
          [pkg, "checkout-web"],
          [pkg, "payments-sdk"],
        ]
      : [
          [pkg || "checkout-web", "express"],
          [pkg || "checkout-web", "lodash"],
          [pkg || "payments-sdk", "axios"],
        ];
  return {
    dependencies: pairs.map(([anchor, related], index) =>
      dependencyRecord(direction, anchor, related, index),
    ),
    direction,
    truncated: false,
  };
}

// dependencyChainsMock answers GET /api/v0/package-registry/dependency-chains.
export function dependencyChainsMock(params: URLSearchParams) {
  const repository = params.get("repository_id") ?? "";
  return {
    chains: [
      {
        consumer_repository_id: repository,
        consumer_repository_name: repository,
        package_id: "pkg:npm://registry.example/@sample/lib-common",
        package_name: "@sample/lib-common",
        ecosystem: "npm",
        dependency_range: "^2.1.0",
        consumption_correlation_id: `consume:${repository}:lib-common`,
        consumption_provenance_only: false,
        consumption_canonical_writes: 1,
        ambiguous: false,
        publishers: [
          {
            correlation_id: `publish:${repository}:lib-common`,
            relationship_kind: "publication",
            repository_id: "repository:lib-common",
            repository_name: "lib-common",
            outcome: "admitted",
            provenance_only: true,
            canonical_writes: 0,
          },
        ],
      },
    ],
    repository_id: repository,
    count: 1,
    truncated: false,
  };
}

// dependencyMockBody returns the envelope for a Dependencies workbench route,
// or null when the path is not one of them.
export function dependencyMockBody(path: string, method: string, params: URLSearchParams) {
  if (method !== "GET") return null;
  if (path === "/api/v0/dependencies") {
    return envelope(dependenciesMock(params), "dependencies.list");
  }
  if (path === "/api/v0/ecosystem/dependency-graph") {
    return envelope(
      ecosystemGraphMock(
        params.get("scope") ?? "connected",
        params.get("include_summaries") !== "false",
      ),
      "platform_impact.context_overview",
    );
  }
  if (path === "/api/v0/package-registry/dependency-chains") {
    return envelope(dependencyChainsMock(params), "package_registry.dependency_chains.list");
  }
  return null;
}

export async function handleDependencyRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const body = dependencyMockBody(path, method, params);
  if (body === null) return false;
  await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
  return true;
}
