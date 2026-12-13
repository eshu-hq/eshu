import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import { loadDependencyChains } from "./eshuDependencyChains";

const truth = {
  profile: "production",
  level: "exact",
  capability: "package_registry.dependency_chains.list",
  basis: "semantic_facts",
  freshness: { state: "fresh" },
};

function clientFor(data: unknown, paths: string[] = [], error: unknown = null): EshuApiClient {
  return {
    get: async (path: string) => {
      paths.push(path);
      return { data, error, truth: error ? null : truth };
    },
  } as unknown as EshuApiClient;
}

const chainData = {
  chains: [
    {
      consumer_repository_id: "repo-consumer",
      consumer_repository_name: "consumer",
      package_id: "pkg:npm://registry.example/team-api",
      package_name: "@sample/team-api",
      ecosystem: "npm",
      dependency_range: "^1.2.0",
      consumption_correlation_id: "consume-1",
      consumption_provenance_only: false,
      consumption_canonical_writes: 1,
      ambiguous: true,
      publishers: [
        {
          correlation_id: "publish-1",
          relationship_kind: "publication",
          repository_id: "repo-publisher-a",
          repository_name: "team-api",
          source_url: "https://git.example.test/sample/team-api",
          outcome: "admitted",
          reason: "publisher hint",
          provenance_only: true,
          canonical_writes: 0,
        },
        { correlation_id: "publish-2", repository_name: "team-api-fork" },
      ],
    },
  ],
  repository_id: "repo-consumer",
  truncated: true,
  next_cursor: { after_correlation_id: "consume-1" },
};

describe("loadDependencyChains", () => {
  it("maps the canonical consumption leg and inferred publisher legs", async () => {
    const page = await loadDependencyChains(clientFor(chainData), "repo-consumer");
    const chain = page.chains[0];

    expect(chain.consumptionCorrelationId).toBe("consume-1");
    expect(chain.consumptionProvenanceOnly).toBe(false);
    expect(chain.consumptionCanonicalWrites).toBe(1);
    expect(chain.ambiguous).toBe(true);
    expect(chain.publishers[0]).toEqual({
      correlationId: "publish-1",
      relationshipKind: "publication",
      repositoryId: "repo-publisher-a",
      repositoryName: "team-api",
      sourceUrl: "https://git.example.test/sample/team-api",
      outcome: "admitted",
      reason: "publisher hint",
      provenanceOnly: true,
      canonicalWrites: 0,
    });
    // A publisher leg with no provenance flag is still treated as inferred.
    expect(chain.publishers[1].provenanceOnly).toBe(true);
    expect(chain.publishers[1].repositoryId).toBe("");
    expect(page.truth?.capability).toBe("package_registry.dependency_chains.list");
  });

  it("surfaces next_cursor so the page can request the following page", async () => {
    const page = await loadDependencyChains(clientFor(chainData), "repo-consumer");
    expect(page.truncated).toBe(true);
    expect(page.nextCursor).toEqual({ afterCorrelationId: "consume-1" });
  });

  it("returns a null cursor when the server sends none or an empty one", async () => {
    const none = await loadDependencyChains(
      clientFor({ ...chainData, next_cursor: undefined, truncated: false }),
      "repo-consumer",
    );
    expect(none.nextCursor).toBeNull();
    const blank = await loadDependencyChains(
      clientFor({ ...chainData, next_cursor: { after_correlation_id: "" } }),
      "repo-consumer",
    );
    expect(blank.nextCursor).toBeNull();
  });

  it("sends after_correlation_id only when a cursor is given", async () => {
    const paths: string[] = [];
    const client = clientFor(chainData, paths);
    await loadDependencyChains(client, "repo-consumer");
    await loadDependencyChains(client, "repo-consumer", 25, "consume-1");
    await loadDependencyChains(client, "repo-consumer", 25, "");

    expect(paths[0]).toBe(
      "/api/v0/package-registry/dependency-chains?repository_id=repo-consumer&limit=50",
    );
    expect(paths[1]).toBe(
      "/api/v0/package-registry/dependency-chains?repository_id=repo-consumer&limit=25&after_correlation_id=consume-1",
    );
    expect(paths[2]).not.toContain("after_correlation_id");
  });

  it("falls back to the requested repository and an empty page on a null payload", async () => {
    const page = await loadDependencyChains(clientFor(null), "repo-x");
    expect(page.repositoryId).toBe("repo-x");
    expect(page.chains).toEqual([]);
    expect(page.nextCursor).toBeNull();
  });

  it("throws the Eshu error envelope instead of rendering no chains", async () => {
    await expect(
      loadDependencyChains(
        clientFor(null, [], { code: "repository_not_found", message: "no such repository" }),
        "missing",
      ),
    ).rejects.toThrow("repository_not_found");
  });
});
