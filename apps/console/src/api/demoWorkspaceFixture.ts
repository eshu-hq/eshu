// api/demoWorkspaceFixture.ts
// Shared synthetic demo workload inventory and derived workspace counts.
// Both demoHomeFixtures.ts (Home hero, browse cards, catalog, index status)
// and console/demoModel.ts (sidebar status card, navigation badges, dashboard
// posture) derive their totals from this single fixture set so demo counts
// never contradict each other across surfaces. Kept minimal so importing the
// counts from demoModel.ts does not pull the rest of demoHomeFixtures.ts into
// the eagerly loaded main bundle.
import type { CatalogWire } from "./contracts/wire/CatalogWire";

export type DemoCatalogWorkload = NonNullable<CatalogWire["workloads"]>[number];

function demoWorkload(
  name: string,
  repo: string,
  domain: string,
  tier: string,
  envs: readonly string[],
): DemoCatalogWorkload {
  return {
    id: `workload:${name}`,
    name,
    kind: "service",
    repo_id: `repository:${repo}`,
    repo_name: repo,
    environments: envs,
    instance_count: envs.length,
    same_name_siblings: 0,
    tier,
    category: "service",
    domain,
  };
}

export const demoWorkloads: readonly DemoCatalogWorkload[] = [
  demoWorkload("checkout-service", "checkout-service", "team-commerce", "tier-1", [
    "prod",
    "staging",
  ]),
  demoWorkload("payments-api", "payments-api", "team-payments", "tier-1", ["prod", "staging"]),
  demoWorkload("ledger-service", "ledger-service", "team-payments", "tier-1", ["prod"]),
  demoWorkload("search-api", "search-api", "team-discovery", "tier-1", ["prod", "staging"]),
  demoWorkload("listing-indexer", "listing-indexer", "team-discovery", "tier-2", ["prod"]),
  demoWorkload("notifications", "notifications", "team-platform", "tier-2", ["prod", "staging"]),
  demoWorkload("auth-gateway", "auth-gateway", "team-platform", "tier-1", ["prod", "staging"]),
  demoWorkload("reporting-jobs", "reporting-jobs", "team-data", "tier-3", ["prod"]),
];

export interface DemoWorkspaceCounts {
  readonly repositories: number;
  readonly workloads: number;
  readonly platforms: number;
  readonly instances: number;
}

export const demoWorkspaceCounts: DemoWorkspaceCounts = {
  repositories: new Set(
    demoWorkloads.map((w) => w.repo_id).filter((id): id is string => Boolean(id)),
  ).size,
  workloads: demoWorkloads.length,
  platforms: new Set(demoWorkloads.flatMap((w) => w.environments ?? [])).size,
  instances: demoWorkloads.reduce((total, w) => total + (w.instance_count ?? 0), 0),
};
