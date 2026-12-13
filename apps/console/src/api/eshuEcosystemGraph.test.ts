import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import {
  dependedOnCount,
  ecosystemEdgeCount,
  ecosystemGraphPath,
  ecosystemRepoKey,
  filterEcosystemRepositories,
  incomingEdgesByTarget,
  loadEcosystemDependencyGraph,
  resolveEdgeTarget,
} from "./eshuEcosystemGraph";
import type { EcosystemRepository } from "./eshuEcosystemGraph";

const truth = {
  profile: "production",
  level: "exact",
  capability: "platform_impact.context_overview",
  basis: "authoritative_graph",
  freshness: { state: "fresh" },
};

function clientFor(data: unknown, record: string[] = [], error: unknown = null): EshuApiClient {
  return {
    get: async (path: string) => {
      record.push(path);
      return { data, error, truth: error ? null : truth };
    },
  } as unknown as EshuApiClient;
}

function repo(partial: Partial<EcosystemRepository> & { name: string }): EcosystemRepository {
  return {
    id: "",
    repoSlug: "",
    fileCount: null,
    entityCount: null,
    languages: [],
    entityTypes: [],
    dependencies: [],
    edges: [],
    ...partial,
  };
}

describe("ecosystemGraphPath", () => {
  it("defaults to summaries on and omits an empty match", () => {
    expect(ecosystemGraphPath({ scope: "connected" })).toBe(
      "/api/v0/ecosystem/dependency-graph?scope=connected&include_summaries=true",
    );
  });

  it("passes a trimmed match glob and an explicit summaries opt-out", () => {
    expect(
      ecosystemGraphPath({ scope: "platform", match: " infra-* ", includeSummaries: false }),
    ).toBe(
      "/api/v0/ecosystem/dependency-graph?scope=platform&match=infra-*&include_summaries=false",
    );
  });

  it("serializes an explicit limit and cursor for a follow-up page", () => {
    expect(ecosystemGraphPath({ scope: "all", limit: 200, cursor: "opaque-cursor" })).toBe(
      "/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=true&limit=200&cursor=opaque-cursor",
    );
  });

  it("omits an empty cursor instead of sending a meaningless page token", () => {
    expect(ecosystemGraphPath({ scope: "all", cursor: "" })).toBe(
      "/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=true",
    );
  });
});

describe("loadEcosystemDependencyGraph", () => {
  it("maps a new-server payload with repository and target ids", async () => {
    const paths: string[] = [];
    const graph = await loadEcosystemDependencyGraph(
      clientFor(
        {
          org: "sample",
          generated_at: "2026-12-12T00:00:00Z",
          scope: "all",
          total_repos: 2,
          truncated: true,
          repositories: [
            {
              id: "repository:api",
              name: "api",
              repo_slug: "sample/api",
              file_count: 12,
              entity_count: 80,
              languages: ["go"],
              entity_types: ["Function"],
              dependencies: ["infra"],
              edges: [
                {
                  target: "infra",
                  target_id: "repository:infra",
                  verb: "PROVISIONS_PLATFORM",
                  source_tool: "terraform",
                },
              ],
            },
            { id: "repository:infra", name: "infra", repo_slug: "sample/infra" },
          ],
        },
        paths,
      ),
      { scope: "all" },
    );

    expect(paths[0]).toContain("scope=all");
    expect(graph.org).toBe("sample");
    expect(graph.generatedAt).toBe("2026-12-12T00:00:00Z");
    expect(graph.totalRepos).toBe(2);
    expect(graph.truncated).toBe(true);
    expect(graph.truth?.level).toBe("exact");
    expect(graph.repositories[0]).toEqual({
      id: "repository:api",
      name: "api",
      repoSlug: "sample/api",
      fileCount: 12,
      entityCount: 80,
      languages: ["go"],
      entityTypes: ["Function"],
      dependencies: ["infra"],
      edges: [
        {
          target: "infra",
          targetId: "repository:infra",
          verb: "PROVISIONS_PLATFORM",
          sourceTool: "terraform",
        },
      ],
    });
    // Missing summary and list fields are honest absences, not zero claims.
    expect(graph.repositories[1].fileCount).toBeNull();
    expect(graph.repositories[1].edges).toEqual([]);
  });

  it("keeps ids empty for an older server instead of fabricating them", async () => {
    const graph = await loadEcosystemDependencyGraph(
      clientFor({
        scope: "connected",
        total_repos: 1,
        truncated: false,
        repositories: [
          {
            name: "api",
            repo_slug: "sample/api",
            dependencies: ["infra"],
            edges: [{ target: "infra", verb: "DEPENDS_ON", source_tool: "helm" }],
          },
        ],
      }),
      { scope: "connected" },
    );
    expect(graph.repositories[0].id).toBe("");
    expect(graph.repositories[0].edges[0].targetId).toBe("");
    expect(graph.scope).toBe("connected");
  });

  it("falls back to the requested scope and an empty graph on a null payload", async () => {
    const graph = await loadEcosystemDependencyGraph(clientFor(null), { scope: "platform" });
    expect(graph.scope).toBe("platform");
    expect(graph.repositories).toEqual([]);
    expect(graph.totalRepos).toBe(0);
  });

  it("throws the Eshu error envelope instead of rendering an empty graph", async () => {
    await expect(
      loadEcosystemDependencyGraph(
        clientFor(null, [], {
          code: "unsupported_capability",
          message: "requires authoritative platform context truth",
        }),
        { scope: "connected" },
      ),
    ).rejects.toThrow("unsupported_capability");
  });
});

describe("graph helpers", () => {
  const api = repo({
    id: "repository:api",
    name: "api",
    repoSlug: "sample/api",
    languages: ["go"],
    edges: [
      { target: "infra", targetId: "repository:infra", verb: "DEPLOYS_FROM", sourceTool: "argocd" },
      { target: "shared-lib", targetId: "", verb: "DEPENDS_ON", sourceTool: "helm" },
    ],
  });
  const worker = repo({
    id: "repository:worker",
    name: "worker",
    repoSlug: "sample/worker",
    edges: [{ target: "infra", targetId: "", verb: "SATISFIED_BY", sourceTool: "crossplane" }],
  });
  const infra = repo({ id: "repository:infra", name: "infra", repoSlug: "sample/infra" });
  const legacy = repo({
    name: "legacy",
    repoSlug: "sample/legacy",
    edges: [{ target: "outside", targetId: "", verb: "DEPENDS_ON", sourceTool: "terraform" }],
  });
  const repos = [api, worker, infra, legacy];

  it("keys a repository by id, then slug, then name", () => {
    expect(ecosystemRepoKey(api)).toBe("repository:api");
    expect(ecosystemRepoKey(legacy)).toBe("sample/legacy");
    expect(ecosystemRepoKey(repo({ name: "bare" }))).toBe("bare");
  });

  it("keeps same-named repositories from different orgs apart on an older server", () => {
    const first = repo({ name: "infra", repoSlug: "org-a/infra" });
    const second = repo({ name: "infra", repoSlug: "org-b/infra" });
    expect(ecosystemRepoKey(first)).not.toBe(ecosystemRepoKey(second));
  });

  it("resolves an edge by target id, then name, then slug tail", () => {
    expect(resolveEdgeTarget(repos, api.edges[0])).toBe(infra);
    expect(resolveEdgeTarget(repos, worker.edges[0])).toBe(infra);
    const slugOnly = repo({ name: "", id: "", repoSlug: "sample/slugged" });
    expect(
      resolveEdgeTarget([slugOnly], {
        target: "slugged",
        targetId: "",
        verb: "DEPENDS_ON",
        sourceTool: "helm",
      }),
    ).toBe(slugOnly);
    expect(resolveEdgeTarget(repos, legacy.edges[0])).toBeNull();
  });

  it("does not resolve a stale target id to a different same-named repository", () => {
    const edge = {
      target: "infra",
      targetId: "repository:gone",
      verb: "DEPENDS_ON",
      sourceTool: "helm",
    };
    expect(resolveEdgeTarget(repos, edge)).toBeNull();
  });

  it("refuses to guess when two loaded repositories share a name or slug tail on an older server", () => {
    const infraA = repo({ name: "infra", repoSlug: "org-a/infra" });
    const infraB = repo({ name: "infra", repoSlug: "org-b/infra" });
    const caller = repo({
      name: "app",
      repoSlug: "org-a/app",
      edges: [{ target: "infra", targetId: "", verb: "DEPENDS_ON", sourceTool: "helm" }],
    });
    const ambiguousRepos = [caller, infraA, infraB];
    expect(resolveEdgeTarget(ambiguousRepos, caller.edges[0])).toBeNull();
    const incoming = incomingEdgesByTarget(ambiguousRepos);
    expect(incoming.get(ecosystemRepoKey(infraA))).toBeUndefined();
    expect(incoming.get(ecosystemRepoKey(infraB))).toBeUndefined();
    expect(incoming.get("infra")?.[0].sourceName).toBe("app");

    const slugA = repo({ name: "", repoSlug: "org-a/shared" });
    const slugB = repo({ name: "", repoSlug: "org-b/shared" });
    expect(
      resolveEdgeTarget([slugA, slugB], {
        target: "shared",
        targetId: "",
        verb: "DEPENDS_ON",
        sourceTool: "helm",
      }),
    ).toBeNull();
  });

  it("indexes incoming dependents across mixed old and new server edges", () => {
    const incoming = incomingEdgesByTarget(repos);
    expect(incoming.get("repository:infra")).toEqual([
      {
        sourceId: "repository:api",
        sourceName: "api",
        sourceSlug: "sample/api",
        verb: "DEPLOYS_FROM",
        sourceTool: "argocd",
      },
      {
        sourceId: "repository:worker",
        sourceName: "worker",
        sourceSlug: "sample/worker",
        verb: "SATISFIED_BY",
        sourceTool: "crossplane",
      },
    ]);
    // Targets outside the loaded set stay keyed by their raw target so the
    // edge is not silently dropped.
    expect(incoming.get("shared-lib")?.[0].sourceName).toBe("api");
    expect(incoming.get("outside")?.[0].sourceId).toBe("");
    expect(incoming.get("repository:api")).toBeUndefined();
  });

  it("counts edges and depended-on repositories in the loaded set", () => {
    const incoming = incomingEdgesByTarget(repos);
    expect(ecosystemEdgeCount(repos)).toBe(4);
    expect(dependedOnCount(repos, incoming)).toBe(1);
    expect(dependedOnCount([], incoming)).toBe(0);
  });

  it("filters by repository, slug, edge target, verb, tool, or language", () => {
    expect(filterEcosystemRepositories(repos, "")).toEqual(repos);
    expect(filterEcosystemRepositories(repos, "  CROSSPLANE ").map((r) => r.name)).toEqual([
      "worker",
    ]);
    expect(filterEcosystemRepositories(repos, "sample/legacy").map((r) => r.name)).toEqual([
      "legacy",
    ]);
    expect(filterEcosystemRepositories(repos, "go").map((r) => r.name)).toEqual(["api"]);
    expect(filterEcosystemRepositories(repos, "shared-lib").map((r) => r.name)).toEqual(["api"]);
  });
});
