import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadDeployedInfraPage,
  loadLanguageInventoryPage,
  loadManifestDependenciesPage,
  loadRepositoriesByLanguagePage,
  loadRepositoryContextSummary,
  loadRepositoryCoverage,
} from "./repositoryWorkbench";

interface Recorded {
  readonly path: string;
  readonly signal: AbortSignal | undefined;
}

function client(data: unknown, error: unknown = null): EshuApiClient & { calls: Recorded[] } {
  const calls: Recorded[] = [];
  return {
    calls,
    get: async (path: string, options?: { signal?: AbortSignal }) => {
      calls.push({ path, signal: options?.signal });
      return { data, error, truth: null };
    },
  } as unknown as EshuApiClient & { calls: Recorded[] };
}

describe("loadLanguageInventoryPage", () => {
  it("requests one bounded offset page and normalizes buckets", async () => {
    const c = client({
      languages: [
        {
          language: "go",
          repository_count: 4,
          file_count: 90,
          last_indexed_at: "2026-01-01T00:00:00Z",
        },
        { language: "", repository_count: 1, file_count: 1 },
      ],
      limit: 25,
      offset: 25,
      truncated: true,
      next_offset: 50,
    });
    const page = await loadLanguageInventoryPage(c, { limit: 25, offset: 25 });
    expect(c.calls[0]?.path).toBe("/api/v0/repositories/language-inventory?limit=25&offset=25");
    expect(page.data.languages).toEqual([
      { language: "go", repositoryCount: 4, fileCount: 90, lastIndexedAt: "2026-01-01T00:00:00Z" },
    ]);
    expect(page.data.nextOffset).toBe(50);
  });

  it("clamps limit and offset to the Go bounds", async () => {
    const c = client({ languages: [], truncated: false });
    await loadLanguageInventoryPage(c, { limit: 9999, offset: 99999 });
    expect(c.calls[0]?.path).toBe("/api/v0/repositories/language-inventory?limit=500&offset=10000");
  });

  it("never offers a next offset on a terminal page", async () => {
    const c = client({ languages: [], truncated: false, next_offset: 25 });
    const page = await loadLanguageInventoryPage(c);
    expect(page.data.nextOffset).toBeNull();
  });

  it("throws the envelope error message", async () => {
    const c = client(null, { code: "unavailable", message: "content store unavailable" });
    await expect(loadLanguageInventoryPage(c)).rejects.toThrow("content store unavailable");
  });
});

describe("loadRepositoriesByLanguagePage", () => {
  it("passes the language family and pages by offset", async () => {
    const c = client({
      language: "typescript",
      normalized_languages: ["typescript", "tsx"],
      repository_count: 2,
      file_count: 30,
      repositories: [
        {
          id: "repository:web",
          name: "web",
          repo_slug: "sample/web",
          file_count: 20,
          languages: [{ language: "tsx", file_count: 5 }],
        },
      ],
      limit: 25,
      offset: 0,
      truncated: false,
    });
    const page = await loadRepositoriesByLanguagePage(c, { language: " typescript ", limit: 25 });
    expect(c.calls[0]?.path).toBe(
      "/api/v0/repositories/by-language?language=typescript&limit=25&offset=0",
    );
    expect(page.data.normalizedLanguages).toEqual(["typescript", "tsx"]);
    expect(page.data.repositories[0]).toMatchObject({ id: "repository:web", fileCount: 20 });
  });
});

describe("loadManifestDependenciesPage", () => {
  it("sends the keyset pair together and exposes the next cursor only when truncated", async () => {
    const c = client({
      repository_id: "repository:web",
      dependencies: [
        {
          package_name: "react",
          declared_range: "^19.0.0",
          scope: "runtime",
          fact_id: "f1",
          observed_at: "2026-01-02T00:00:00Z",
        },
      ],
      count: 1,
      limit: 50,
      truncated: true,
      next_cursor: { after_observed_at: "2026-01-02T00:00:00Z", after_fact_id: "f1" },
      freshness: { scope_found: true, freshness_state: "fresh" },
    });
    const page = await loadManifestDependenciesPage(c, {
      repositoryId: "repository:web",
      includeDevDependencies: true,
      after: { afterObservedAt: "2026-01-01T00:00:00Z", afterFactId: "f0" },
    });
    expect(c.calls[0]?.path).toBe(
      "/api/v0/repository/manifest-dependencies?repository_id=repository%3Aweb&limit=50&include_dev_dependencies=true&after_observed_at=2026-01-01T00%3A00%3A00Z&after_fact_id=f0",
    );
    expect(page.data.nextCursor).toEqual({
      afterObservedAt: "2026-01-02T00:00:00Z",
      afterFactId: "f1",
    });
    expect(page.data.freshnessState).toBe("fresh");
  });

  it("drops a half cursor instead of sending a request Go would reject", async () => {
    const c = client({ dependencies: [], truncated: true, next_cursor: { after_fact_id: "f1" } });
    const page = await loadManifestDependenciesPage(c, { repositoryId: "r" });
    expect(page.data.nextCursor).toBeNull();
  });
});

describe("loadDeployedInfraPage", () => {
  it("pages with the opaque cursor and normalizes items and summary", async () => {
    const c = client({
      repository_id: "repository:web",
      items: [
        {
          kind: "dns_record",
          uid: "dns:1",
          record_name: "web.example.test",
          record_type: "A",
          provenance_hops: ["ROUTES_TO"],
        },
      ],
      summary: {
        total_items: 3,
        cloud_resource_count: 2,
        terraform_state_resource_count: 0,
        dns_record_count: 1,
        truncated: true,
      },
      limit: 25,
      truncated: true,
      next_cursor: "opaque",
    });
    const controller = new AbortController();
    const page = await loadDeployedInfraPage(
      c,
      "repository:web",
      { cursor: "prev" },
      { signal: controller.signal },
    );
    expect(c.calls[0]?.path).toBe(
      "/api/v0/repositories/repository%3Aweb/deployed-infrastructure?limit=25&cursor=prev",
    );
    expect(c.calls[0]?.signal).toBe(controller.signal);
    expect(page.data.items[0]).toMatchObject({ kind: "dns_record", name: "web.example.test" });
    expect(page.data.summary?.totalItems).toBe(3);
    // More pages alone leave the Go total exact (summary.truncated is hasMore).
    expect(page.data.summary?.totalIsLowerBound).toBe(false);
    expect(page.data.nextCursor).toBe("opaque");
  });

  it("marks the total a lower bound only on a candidate cap", async () => {
    const summary = { total_items: 3, truncated: true };
    const capped = await loadDeployedInfraPage(
      client({ items: [], summary, truncated: true, partial_reasons: ["candidate_cap_reached"] }),
      "repository:web",
      {},
    );
    expect(capped.data.summary?.totalIsLowerBound).toBe(true);
    const viaPagination = await loadDeployedInfraPage(
      client({ items: [], summary, pagination: { total_count_accuracy: "lower_bound" } }),
      "repository:web",
      {},
    );
    expect(viaPagination.data.summary?.totalIsLowerBound).toBe(true);
    const otherPartial = await loadDeployedInfraPage(
      client({ items: [], summary, partial_reasons: ["security_findings_read_failed"] }),
      "repository:web",
      {},
    );
    expect(otherPartial.data.summary?.totalIsLowerBound).toBe(false);
  });
});

describe("coverage and context summary", () => {
  it("reads coverage and the handles-shaped context", async () => {
    const coverage = client({
      completeness_state: "complete",
      file_count: 12,
      languages: [{ language: "go", file_count: 12 }],
    });
    const cov = await loadRepositoryCoverage(coverage, "repository:web");
    expect(coverage.calls[0]?.path).toBe("/api/v0/repositories/repository%3Aweb/coverage");
    expect(cov.data).toMatchObject({ completenessState: "complete", fileCount: 12 });

    const context = client({
      file_count: 9,
      relationships: [{}, {}],
      consumers: [{}],
      language_breakdown: { go: 3, yaml: 5 },
    });
    const ctx = await loadRepositoryContextSummary(context, "repository:web");
    expect(context.calls[0]?.path).toBe(
      "/api/v0/repositories/repository%3Aweb/context?evidence_detail=handles",
    );
    expect(ctx.data.relationshipCount).toBe(2);
    expect(ctx.data.languageBreakdown.map((row) => row.language)).toEqual(["yaml", "go"]);
  });

  it("rethrows a caller abort unchanged", async () => {
    const controller = new AbortController();
    controller.abort();
    const abortError = new DOMException("aborted", "AbortError");
    const c = {
      get: async () => {
        throw abortError;
      },
    } as unknown as EshuApiClient;
    await expect(loadRepositoryCoverage(c, "r", { signal: controller.signal })).rejects.toBe(
      abortError,
    );
  });
});
