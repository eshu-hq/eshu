// api/demoWorkspaceFixture.test.ts
import { describe, expect, it } from "vitest";

import { demoCatalog, demoEcosystemOverview, demoIndexStatus } from "./demoHomeFixtures";
import { demoWorkloads, demoWorkspaceCounts } from "./demoWorkspaceFixture";

describe("demoWorkspaceFixture", () => {
  it("derives counts directly from demoWorkloads", () => {
    const distinctRepos = new Set(demoWorkloads.map((w) => w.repo_id).filter(Boolean)).size;
    const distinctPlatforms = new Set(demoWorkloads.flatMap((w) => w.environments ?? [])).size;
    const totalInstances = demoWorkloads.reduce((sum, w) => sum + (w.instance_count ?? 0), 0);

    expect(demoWorkspaceCounts).toEqual({
      repositories: distinctRepos,
      workloads: demoWorkloads.length,
      platforms: distinctPlatforms,
      instances: totalInstances,
    });
    expect(demoWorkspaceCounts).toEqual({
      repositories: 8,
      workloads: 8,
      platforms: 2,
      instances: 13,
    });
  });

  it("keeps demoHomeFixtures overview, index status, and catalog aligned with demoWorkspaceCounts", () => {
    expect(demoEcosystemOverview).toMatchObject({
      repo_count: demoWorkspaceCounts.repositories,
      workload_count: demoWorkspaceCounts.workloads,
      platform_count: demoWorkspaceCounts.platforms,
      instance_count: demoWorkspaceCounts.instances,
    });
    expect(demoIndexStatus).toMatchObject({
      repository_count: demoWorkspaceCounts.repositories,
      repository_count_by_state: {
        indexed: demoWorkspaceCounts.repositories,
        stub: 0,
      },
    });
    expect(demoCatalog.workloads).toBe(demoWorkloads);
    expect(demoCatalog.services).toBe(demoWorkloads);
  });
});
