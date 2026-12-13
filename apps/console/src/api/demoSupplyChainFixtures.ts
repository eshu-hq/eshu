// api/demoSupplyChainFixtures.ts
// Package-dependency and ecosystem dependency-graph demo fixtures.
// Split out of demoFixtures.ts and dynamically imported from demoClient.ts's
// fetcher (issue #5139) so this surface's payload weight only lands in a
// session that actually queries the supply-chain pages.
// SBOM attestation and component fixtures live in demoSbomFixtures.ts (#12782).

export const dependencyList = {
  dependencies: [
    {
      anchor_package: "sample-lib",
      anchor_package_id: "pkg:npm/sample-lib",
      declaring_version: "1.0.0",
      dependency_range: "^1.3.0",
      dependency_type: "runtime",
      direction: "forward",
      edge_id: "dep:sample-lib:left-pad",
      optional: false,
      related_ecosystem: "npm",
      related_package: "left-pad",
      related_package_id: "pkg:npm/left-pad",
    },
  ],
  direction: "forward",
  truncated: false,
} as const;

// demoEcosystemDependencyGraph is the Repository Graph tab's demo graph over
// the two demo repositories: checkout-service depends on payments-api.
// The scope is echoed so a scope switch renders under its own label.
export function demoEcosystemDependencyGraph(scope: string) {
  const validScope = scope === "platform" || scope === "all" ? scope : "connected";
  // Neither demo repository carries platform or IaC evidence, so the platform
  // scope is honestly empty rather than repeating the app repositories.
  const repositories = validScope === "platform" ? [] : demoGraphRepositories;
  return {
    org: "sample",
    generated_at: "2026-01-01T00:00:00Z",
    scope: validScope,
    total_repos: repositories.length,
    truncated: false,
    repositories,
  };
}

const demoGraphRepositories = [
  {
    id: "repository:checkout-service",
    name: "checkout-service",
    repo_slug: "sample/checkout-service",
    languages: ["TypeScript"],
    dependencies: ["payments-api"],
    edges: [
      {
        target: "payments-api",
        target_id: "repository:payments-api",
        verb: "DEPENDS_ON",
        source_tool: "helm",
      },
    ],
  },
  {
    id: "repository:payments-api",
    name: "payments-api",
    repo_slug: "sample/payments-api",
    languages: ["Go"],
    dependencies: [],
    edges: [],
  },
];
