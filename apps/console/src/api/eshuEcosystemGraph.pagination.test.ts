import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import { loadEcosystemDependencyGraph } from "./eshuEcosystemGraph";

const truth = {
  profile: "production",
  level: "exact",
  capability: "platform_impact.context_overview",
  basis: "authoritative_graph",
  freshness: { state: "fresh" },
};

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

  it("stays marked open when a page claims has_more but names no cursor", async () => {
    for (const extra of [{ has_more: true }, { has_more: true, next_cursor: "" }]) {
      const paths: string[] = [];
      const graph = await loadEcosystemDependencyGraph(
        clientForPages(
          [
            graphPage([{ id: "repository:api", name: "api" }], {
              total_count: 99,
              ...extra,
            }),
          ],
          paths,
        ),
        { scope: "all" },
      );
      // No cursor to follow, so the walk stops after one request — but more
      // remained, so the graph stays marked open instead of complete.
      expect(paths).toHaveLength(1);
      expect(graph.repositories.map((repo) => repo.name)).toEqual(["api"]);
      expect(graph.hasMore).toBe(true);
      expect(graph.truncated).toBe(true);
    }
  });
});
