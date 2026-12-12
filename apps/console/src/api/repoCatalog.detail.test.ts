// api/repoCatalog.detail.test.ts
// loadRepositoryDetail against the real GET /api/v0/repositories/{id}/story
// contract (go/internal/query/repository/story.go), issue #12647. The legacy
// fixture shapes stay covered in repoCatalog.test.ts.
import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import {
  hasReportedRepoRole,
  humanizeGroupKey,
  loadRepositories,
  loadRepositoryDetail,
  repoInfraFamilies,
  repoPlatforms,
  repoRole,
  repoWorkloadCount,
} from "./repoCatalog";

describe("loadRepositoryDetail story contract", () => {
  it("maps the real /story contract: story, story_sections, overviews, limitations", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/stats")) {
          return {
            data: {
              repository: { name: "checkout", remote_url: "https://github.com/acme/checkout" },
              file_count: 10,
              entity_count: 20,
              languages: ["go"],
              entity_types: [],
              coverage: { source_backend: "content_store" },
              partial_reasons: ["repository_group_evidence_missing", ""],
            },
            error: null,
            truth: null,
          };
        }
        return {
          data: {
            story: "checkout is a Go service.",
            story_sections: [
              { title: "codebase", summary: "10 indexed file(s)" },
              { summary: "summary only" },
              { title: "title only" },
              { title: "", summary: "" },
            ],
            deployment_overview: {
              workloads: ["checkout-api", "checkout-api", "", "checkout-worker"],
              platforms: ["eks", "eks", "ecs"],
              infrastructure_families: ["terraform", "helm"],
            },
            gitops_overview: {
              enabled: true,
              // Mirrors go/internal/query/repository/story.go: tool_families is
              // mergeStringSets(platforms, infraFamilies), so platforms overlap here.
              tool_families: ["eks", "ecs", "argocd", "helm"],
              observed_targets: ["checkout-worker", "checkout-cron"],
            },
            documentation_overview: { remote_url: "https://example.test/ignored" },
            support_overview: { dependency_count: 3, languages: ["go"] },
            limitations: ["workload_surface_unknown", "repository_group_evidence_missing"],
          },
          error: null,
          truth: null,
        };
      },
    } as unknown as EshuApiClient;

    const detail = await loadRepositoryDetail(client, "repo-1");

    expect(detail.story).toBe("checkout is a Go service.");
    expect(detail.highlights).toEqual([
      "codebase: 10 indexed file(s)",
      "summary only",
      "title only",
    ]);
    expect(detail.workloads).toEqual(["checkout-api", "checkout-worker", "checkout-cron"]);
    expect(detail.platforms).toEqual(["eks", "ecs"]);
    expect(detail.infraFamilies).toEqual(["terraform", "helm", "argocd"]);
    expect(detail.dependencyCount).toBe(3);
    expect(detail.remoteUrl).toBe("https://github.com/acme/checkout");
    expect(detail.limitations).toEqual([
      "workload_surface_unknown",
      "repository_group_evidence_missing",
    ]);
    expect(detail.provenance).toBe("live");
  });

  it("falls back to documentation_overview.remote_url when stats has no remote", async () => {
    const client = {
      get: async (path: string) => ({
        data: path.includes("/stats")
          ? { repository: { name: "checkout" } }
          : { documentation_overview: { remote_url: "https://example.test/acme/checkout" } },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;

    const detail = await loadRepositoryDetail(client, "repo-1");

    expect(detail.remoteUrl).toBe("https://example.test/acme/checkout");
    expect(detail.dependencyCount).toBeNull();
    expect(detail.story).toBe("");
    expect(detail.workloads).toEqual([]);
    expect(detail.limitations).toEqual([]);
  });

  it("reports a story limitation instead of an empty story when /story returns an error envelope", async () => {
    const client = {
      get: async (path: string) =>
        path.includes("/stats")
          ? { data: { repository: { name: "checkout" }, file_count: 1 }, error: null, truth: null }
          : {
              data: null,
              error: { code: "backend_unavailable", message: "story unavailable" },
              truth: null,
            },
    } as unknown as EshuApiClient;

    const detail = await loadRepositoryDetail(client, "repo-1");

    expect(detail.provenance).toBe("live");
    expect(detail.stats.fileCount).toBe(1);
    expect(detail.highlights).toEqual([]);
    expect(detail.limitations).toEqual(["repository story unavailable: story unavailable"]);
  });

  it("reports a story limitation when /story throws", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/stats")) {
          return { data: { repository: { name: "checkout" } }, error: null, truth: null };
        }
        throw new Error("network down");
      },
    } as unknown as EshuApiClient;

    const detail = await loadRepositoryDetail(client, "repo-1");

    expect(detail.provenance).toBe("live");
    expect(detail.limitations).toEqual(["repository story unavailable: network down"]);
  });

  it("still adds a story limitation when an error envelope has empty message and code", async () => {
    const client = {
      get: async (path: string) =>
        path.includes("/stats")
          ? { data: { repository: { name: "checkout" } }, error: null, truth: null }
          : { data: null, error: { code: "", message: "" }, truth: null },
    } as unknown as EshuApiClient;

    const detail = await loadRepositoryDetail(client, "repo-1");

    expect(detail.provenance).toBe("live");
    expect(detail.limitations).toEqual(["repository story unavailable: request failed"]);
  });

  it("parses legacy sections-only story payloads when story_sections and highlights are absent", async () => {
    const client = {
      get: async (path: string) => ({
        data: path.includes("/stats")
          ? { repository: { name: "checkout" } }
          : {
              story: "legacy summary",
              sections: [{ title: "ownership", summary: "platform team" }],
            },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;

    const detail = await loadRepositoryDetail(client, "repo-1");

    expect(detail.highlights).toEqual(["ownership: platform team"]);
  });
});

describe("loadRepositories additive role/platform normalization (#12679)", () => {
  it("normalizes role, workload count, and case-insensitively deduped platforms/infra families", async () => {
    const client = {
      get: async () => ({
        data: {
          repositories: [
            {
              id: "repo-svc",
              name: "svc",
              role: "service",
              workload_count: 3,
              platforms: ["eks", "EKS", ""],
              infra_families: ["EKS", "terraform", "Terraform"],
            },
            {
              id: "repo-iac",
              name: "iac-repo",
              role: "iac",
              workload_count: 0,
              platforms: [],
              infra_families: ["helm"],
            },
            { id: "repo-old", name: "old-server-row" },
            { id: "repo-dep", name: "dep-row", is_dependency: true, role: "bogus" },
          ],
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;
    const repos = await loadRepositories(client);
    expect(repos[0]).toMatchObject({
      role: "service",
      roleReported: true,
      workloadCount: 3,
      platforms: ["eks"],
      infraFamilies: ["terraform"],
    });
    expect(repos[1]).toMatchObject({ role: "iac", roleReported: true, infraFamilies: ["helm"] });
    // Older servers omit role: mark roleReported=false so summary tiles do not show fake zeros.
    expect(repos[2]).toMatchObject({
      role: "repository",
      roleReported: false,
      workloadCount: 0,
      platforms: [],
      infraFamilies: [],
    });
    expect(repos[3]).toMatchObject({ role: "library", roleReported: false });
    expect(hasReportedRepoRole(repos[0]!)).toBe(true);
    expect(hasReportedRepoRole(repos[2]!)).toBe(false);
    expect(repoRole(repos[0]!)).toBe("service");
    expect(repoWorkloadCount(repos[0]!)).toBe(3);
    expect(repoPlatforms(repos[2]!)).toEqual([]);
    expect(repoInfraFamilies(repos[1]!)).toEqual(["helm"]);
  });

  it("humanizes a legacy repository: prefix only on dependency-cluster group keys", async () => {
    expect(humanizeGroupKey("repository:r_001_infra", "dependency_cluster")).toBe("r_001_infra");
    expect(humanizeGroupKey("Infra Cluster", "dependency_cluster")).toBe("Infra Cluster");
    expect(humanizeGroupKey("repository:r_001_infra", "repo_slug_namespace")).toBe(
      "repository:r_001_infra",
    );
    const client = {
      get: async () => ({
        data: {
          repositories: [
            {
              id: "repo-1",
              name: "one",
              group_key: "repository:r_001_infra",
              group_source: "dependency_cluster",
            },
          ],
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;
    expect((await loadRepositories(client))[0]?.groupKey).toBe("r_001_infra");
  });
});
