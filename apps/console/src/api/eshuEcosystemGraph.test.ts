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

function clientForPages(pages: unknown[], record: string[] = []): EshuApiClient {
  let calls = 0;
  return {
    get: async (path: string) => {
      record.push(path);
      const data = pages[Math.min(calls, pages.length - 1)];
      calls += 1;
      return { data, error: null, truth };
    },
  } as unknown as EshuApiClient;
}

function graphPage(repositories: unknown[], extra: Record<string, unknown> = {}): unknown {
  return {
    org: "sample",
    generated_at: "2026-12-12T00:00:00Z",
    scope: "all",
    ...extra,
    repositories,
  };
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

describe("loadEcosystemDependencyGraph pagination", () => {
  it("requests limit=500 when the caller omits a page size", async () => {
    const paths: string[] = [];
    await loadEcosystemDependencyGraph(clientForPages([graphPage([{ name: "api" }])], paths), {
      scope: "connected",
    });
    expect(paths).toHaveLength(1);
    expect(paths[0]).toBe(
      "/api/v0/ecosystem/dependency-graph?scope=connected&include_summaries=true&limit=500",
    );
  });

  it("honors an explicit caller limit instead of the default page size", async () => {
    const paths: string[] = [];
    await loadEcosystemDependencyGraph(clientForPages([graphPage([{ name: "api" }])], paths), {
      scope: "connected",
      limit: 200,
    });
    expect(paths[0]).toContain("limit=200");
    expect(paths[0]).not.toContain("limit=500");
  });

  it("treats one has_more:false page as the whole graph", async () => {
    const graph = await loadEcosystemDependencyGraph(
      clientForPages([
        graphPage([{ id: "repository:api", name: "api" }], {
          total_repos: 1,
          total_count: 1,
          has_more: false,
          truncated: false,
        }),
      ]),
      { scope: "all" },
    );
    expect(graph.totalRepos).toBe(1);
    expect(graph.totalCount).toBe(1);
    expect(graph.hasMore).toBe(false);
    expect(graph.truncated).toBe(false);
    expect(graph.edgesTruncated).toBe(false);
    expect(graph.repositories.map((repo) => repo.name)).toEqual(["api"]);
    expect(graph.truth?.level).toBe("exact");
  });

  it("keeps the final page's truncated flag when a scan cap cut the result", async () => {
    const graph = await loadEcosystemDependencyGraph(
      clientForPages([
        graphPage([{ id: "repository:api", name: "api" }], {
          total_count: 1,
          has_more: false,
          truncated: true,
        }),
      ]),
      { scope: "all", match: "api-*" },
    );
    expect(graph.hasMore).toBe(false);
    expect(graph.truncated).toBe(true);
  });

  it("follows next_cursor across pages and merges repositories in order", async () => {
    const paths: string[] = [];
    const graph = await loadEcosystemDependencyGraph(
      clientForPages(
        [
          graphPage([{ id: "repository:api", name: "api" }], {
            total_repos: 1,
            total_count: 3,
            has_more: true,
            next_cursor: "cursor-1",
            truncated: true,
          }),
          graphPage([{ id: "repository:worker", name: "worker" }], {
            total_repos: 1,
            total_count: 3,
            has_more: true,
            next_cursor: "cursor-2",
            truncated: true,
          }),
          graphPage([{ id: "repository:infra", name: "infra" }], {
            total_repos: 1,
            total_count: 3,
            has_more: false,
            truncated: false,
          }),
        ],
        paths,
      ),
      { scope: "all" },
    );
    expect(paths).toHaveLength(3);
    expect(paths[1]).toContain("cursor=cursor-1");
    expect(paths[2]).toContain("cursor=cursor-2");
    for (const path of paths) expect(path).toContain("limit=500");
    expect(graph.repositories.map((repo) => repo.name)).toEqual(["api", "worker", "infra"]);
    expect(graph.totalRepos).toBe(3);
    expect(graph.totalCount).toBe(3);
    expect(graph.hasMore).toBe(false);
    // Mid-walk pages always carry truncated:true (the server sets it whenever
    // has_more is true), so only the final page marks a completed walk: a
    // fully walked graph with no cut page is complete, not truncated.
    expect(graph.truncated).toBe(false);
    expect(graph.org).toBe("sample");
    expect(graph.generatedAt).toBe("2026-12-12T00:00:00Z");
    expect(graph.scope).toBe("all");
  });

  it("deduplicates a repository repeated across pages", async () => {
    const graph = await loadEcosystemDependencyGraph(
      clientForPages([
        graphPage([{ id: "repository:api", name: "api" }], {
          total_count: 2,
          has_more: true,
          next_cursor: "cursor-1",
        }),
        graphPage(
          [
            { id: "repository:api", name: "api" },
            { id: "repository:infra", name: "infra" },
          ],
          { total_count: 2, has_more: false },
        ),
      ]),
      { scope: "all" },
    );
    expect(graph.repositories.map((repo) => repo.name)).toEqual(["api", "infra"]);
    expect(graph.totalRepos).toBe(2);
  });

  it("stops when the server repeats a cursor instead of paging forever", async () => {
    const paths: string[] = [];
    const graph = await loadEcosystemDependencyGraph(
      clientForPages(
        [
          graphPage([{ id: "repository:api", name: "api" }], {
            total_count: 99,
            has_more: true,
            next_cursor: "stuck",
          }),
          graphPage([{ id: "repository:api", name: "api" }], {
            total_count: 99,
            has_more: true,
            next_cursor: "stuck",
          }),
        ],
        paths,
      ),
      { scope: "all" },
    );
    expect(paths).toHaveLength(2);
    expect(graph.repositories.map((repo) => repo.name)).toEqual(["api"]);
    // More remained when the walk stopped, so the graph stays marked open.
    expect(graph.hasMore).toBe(true);
    expect(graph.truncated).toBe(true);
  });

  it("stops after 20 pages when the server always answers has_more", async () => {
    const paths: string[] = [];
    const pages = Array.from({ length: 25 }, (_, index) =>
      graphPage([{ id: `repository:repo-${index}`, name: `repo-${index}` }], {
        total_count: 10000,
        has_more: true,
        next_cursor: `cursor-${index}`,
      }),
    );
    const graph = await loadEcosystemDependencyGraph(clientForPages(pages, paths), {
      scope: "all",
    });
    expect(paths).toHaveLength(20);
    expect(graph.totalRepos).toBe(20);
    expect(graph.hasMore).toBe(true);
    expect(graph.truncated).toBe(true);
  });

  it("merges edges_truncated across pages and starts from a caller cursor", async () => {
    const paths: string[] = [];
    const graph = await loadEcosystemDependencyGraph(
      clientForPages(
        [
          graphPage([{ id: "repository:worker", name: "worker" }], {
            total_count: 2,
            has_more: true,
            next_cursor: "cursor-9",
            edges_truncated: true,
          }),
          graphPage([{ id: "repository:infra", name: "infra" }], {
            total_count: 2,
            has_more: false,
          }),
        ],
        paths,
      ),
      { scope: "all", cursor: "seed" },
    );
    expect(paths[0]).toContain("cursor=seed");
    expect(paths[1]).toContain("cursor=cursor-9");
    expect(graph.edgesTruncated).toBe(true);
    expect(graph.hasMore).toBe(false);
    expect(graph.repositories.map((repo) => repo.name)).toEqual(["worker", "infra"]);
  });

  it("throws instead of rendering a partial graph when a later page errors", async () => {
    let calls = 0;
    const client = {
      get: async () => {
        calls += 1;
        if (calls === 1) {
          return {
            data: graphPage([{ id: "repository:api", name: "api" }], {
              has_more: true,
              next_cursor: "cursor-1",
            }),
            error: null,
            truth,
          };
        }
        return {
          data: null,
          error: { code: "graph_unavailable", message: "backend went away mid-walk" },
          truth: null,
        };
      },
    } as unknown as EshuApiClient;
    await expect(loadEcosystemDependencyGraph(client, { scope: "all" })).rejects.toThrow(
      "graph_unavailable",
    );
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
