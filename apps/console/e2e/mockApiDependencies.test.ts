import { describe, expect, it } from "vitest";

import { loadDependencies } from "../src/api/eshuDependencies";
import { loadDependencyChains } from "../src/api/eshuDependencyChains";
import { incomingEdgesByTarget, loadEcosystemDependencyGraph } from "../src/api/eshuEcosystemGraph";
import type { EshuApiClient } from "../src/api/client";
import { dependencyMockBody } from "./mockApiDependencies.ts";

// mockClient routes the console loaders through the e2e mock bodies, so the
// test proves the mocks parse the way a live response does.
function mockClient(): EshuApiClient {
  return {
    get: async (path: string) => {
      const url = new URL(path, "http://mock.test");
      const body = dependencyMockBody(url.pathname, "GET", url.searchParams);
      if (body === null) throw new Error(`unmocked ${path}`);
      return body;
    },
  } as unknown as EshuApiClient;
}

describe("dependencyMockBody", () => {
  it("ignores other paths and methods", () => {
    expect(dependencyMockBody("/api/v0/repositories", "GET", new URLSearchParams())).toBeNull();
    expect(dependencyMockBody("/api/v0/dependencies", "POST", new URLSearchParams())).toBeNull();
  });

  it("serves the package inventory in the real wire shape for both directions", async () => {
    const forward = await loadDependencies(mockClient(), { direction: "forward", limit: 50 });
    expect(forward.direction).toBe("forward");
    expect(forward.rows.map((row) => row.relatedPackage)).toEqual(["express", "lodash", "axios"]);
    expect(forward.rows[2].optional).toBe(true);
    expect(new Set(forward.rows.map((row) => row.edgeId)).size).toBe(3);

    const reverse = await loadDependencies(mockClient(), {
      direction: "reverse",
      pkg: "checkout",
      limit: 50,
    });
    expect(reverse.direction).toBe("reverse");
    expect(reverse.rows.every((row) => row.anchorPackage === "checkout")).toBe(true);
  });

  it("serves a connected graph whose edges all resolve inside the graph", async () => {
    const graph = await loadEcosystemDependencyGraph(mockClient(), { scope: "connected" });
    expect(graph.scope).toBe("connected");
    expect(graph.truncated).toBe(false);
    expect(graph.repositories.map((r) => r.name)).not.toContain("frontend-app");
    expect(graph.repositories.every((r) => r.id.startsWith("repository:"))).toBe(true);
    expect(graph.repositories[0].fileCount).not.toBeNull();
    const ids = new Set(graph.repositories.map((r) => r.id));
    for (const repo of graph.repositories) {
      for (const edge of repo.edges) expect(ids.has(edge.targetId)).toBe(true);
    }
    expect(incomingEdgesByTarget(graph.repositories).get("repository:ledger-service")).toHaveLength(
      2,
    );
  });

  it("narrows the platform scope and widens the all scope", async () => {
    const platform = await loadEcosystemDependencyGraph(mockClient(), { scope: "platform" });
    expect(platform.repositories.map((r) => r.name)).toEqual(["infra-config"]);
    const all = await loadEcosystemDependencyGraph(mockClient(), {
      scope: "all",
      includeSummaries: false,
    });
    expect(all.totalRepos).toBe(6);
    expect(all.repositories.every((r) => r.fileCount === null && r.languages.length === 0)).toBe(
      true,
    );
  });

  it("serves a chain with a canonical consumption leg and an inferred publisher", async () => {
    const page = await loadDependencyChains(mockClient(), "repository:checkout-service");
    expect(page.repositoryId).toBe("repository:checkout-service");
    expect(page.nextCursor).toBeNull();
    expect(page.chains[0].consumptionProvenanceOnly).toBe(false);
    expect(page.chains[0].publishers[0]).toMatchObject({
      repositoryId: "repository:lib-common",
      provenanceOnly: true,
    });
  });
});
