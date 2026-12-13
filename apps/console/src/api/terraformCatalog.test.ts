import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { EshuApiHttpError } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  isTerraformMajorBound,
  isTerraformVersionBound,
  loadTerraformModules,
  loadTerraformProviders,
  terraformCatalogUnavailable,
  terraformModulesPath,
  terraformProvidersPath,
} from "./terraformCatalog";

const truth = {
  capability: "terraform_catalog.providers.list",
  freshness: { state: "fresh" },
  level: "derived",
  profile: "production",
};

function clientFor(get: ReturnType<typeof vi.fn>): EshuApiClient {
  return { get } as unknown as EshuApiClient;
}

describe("terraform catalog paths", () => {
  it("builds the provider path with filters, comparison, grouping, and cursor", () => {
    expect(
      terraformProvidersPath({
        comparison: { major: 5, mode: "major_below" },
        cursor: "opaque-1",
        groupBy: "provider_source",
        limit: 25,
        providerSource: "hashicorp/aws",
        repoId: "repository:r1",
        sourceKind: "lockfile",
      }),
    ).toBe(
      "/api/v0/terraform/providers?provider_source=hashicorp%2Faws&repo_id=repository%3Ar1&source_kind=lockfile&major_below=5&group_by=provider_source&limit=25&cursor=opaque-1",
    );
    expect(terraformProvidersPath({})).toBe("/api/v0/terraform/providers");
  });

  it("never sends version_below and major_below together", () => {
    const below = terraformProvidersPath({
      comparison: { mode: "version_below", version: "5.10" },
    });
    expect(below).toContain("version_below=5.10");
    expect(below).not.toContain("major_below");
    const major = terraformProvidersPath({ comparison: { major: 4, mode: "major_below" } });
    expect(major).toContain("major_below=4");
    expect(major).not.toContain("version_below");
  });

  it("rejects invalid bounds and limits before sending a request", () => {
    expect(() =>
      terraformProvidersPath({ comparison: { mode: "version_below", version: "5.x" } }),
    ).toThrow(RangeError);
    expect(() =>
      terraformProvidersPath({ comparison: { major: -1, mode: "major_below" } }),
    ).toThrow(RangeError);
    expect(() => terraformModulesPath({ limit: 0 })).toThrow(RangeError);
    expect(() => terraformModulesPath({ limit: 201 })).toThrow(RangeError);
    expect(isTerraformVersionBound("5.10.3")).toBe(true);
    expect(isTerraformVersionBound("5.10.3.1")).toBe(false);
    expect(isTerraformMajorBound("6")).toBe(true);
    expect(isTerraformMajorBound("6.1")).toBe(false);
  });

  it("builds the module path and omits the default grouping", () => {
    expect(
      terraformModulesPath({
        groupBy: "none",
        repoId: "repository:r1",
        source: "registry.example.test/sample/vpc/aws",
        sourceKind: "registry",
        versionBelow: "5",
      }),
    ).toBe(
      "/api/v0/terraform/modules?source=registry.example.test%2Fsample%2Fvpc%2Faws&source_kind=registry&version_below=5&repo_id=repository%3Ar1",
    );
  });
});

describe("loadTerraformProviders", () => {
  it("maps rows, exclusions, partial reasons, cursor, and truth", async () => {
    const get = vi.fn(async () => ({
      data: {
        count: 1,
        excluded_from_comparison: { by_spec_kind: { range: 2, unresolved: 1 }, total: 3 },
        filters: { group_by: "none", version_below: "5" },
        group_by: "none",
        groups: [],
        limit: 50,
        next_cursor: "opaque-next",
        partial_reasons: ["terraform_provider_range_specs_excluded"],
        providers: [
          {
            constraints: "~> 4.0",
            generation_id: "gen-1",
            hash_count: 3,
            line_number: 0,
            provider_name: "aws",
            provider_source: "registry.terraform.io/hashicorp/aws",
            raw_version: "4.67.0",
            relative_path: ".terraform.lock.hcl",
            repo_id: "repository:r1",
            scope_id: "scope-1",
            source_kind: "lockfile",
            spec_kind: "exact",
            version_major: 4,
            version_minor: 67,
            version_patch: 0,
          },
        ],
        truncated: true,
      },
      error: null,
      truth,
    }));

    const page = await loadTerraformProviders(clientFor(get), {
      comparison: { mode: "version_below", version: "5" },
    });

    expect(page.rows[0]).toMatchObject({
      hashCount: 3,
      providerAlias: "",
      providerSource: "registry.terraform.io/hashicorp/aws",
      versionMajor: 4,
      versionPatch: 0,
    });
    expect(page.excluded).toEqual({ bySpecKind: { range: 2, unresolved: 1 }, total: 3 });
    expect(page.partialReasons).toEqual(["terraform_provider_range_specs_excluded"]);
    expect(page.nextCursor).toBe("opaque-next");
    expect(page.filters).toEqual({ group_by: "none", version_below: "5" });
    expect(page.truth?.capability).toBe("terraform_catalog.providers.list");
  });

  it("defaults omitted group fields and ignores a cursor on an untruncated page", async () => {
    const get = vi.fn(async () => ({
      data: {
        count: 1,
        excluded_from_comparison: { by_spec_kind: {}, total: 0 },
        filters: { group_by: "repo" },
        group_by: "repo",
        groups: [{ declaration_count: 4, provider_source: "hashicorp/aws", repo_id: "r1" }],
        limit: 50,
        next_cursor: "stale",
        partial_reasons: [],
        providers: [],
        truncated: false,
      },
      error: null,
      truth: null,
    }));

    const page = await loadTerraformProviders(clientFor(get), { groupBy: "repo" });

    expect(page.groupBy).toBe("repo");
    expect(page.groups[0]).toMatchObject({
      declarationCount: 4,
      exactCount: 0,
      maxVersion: "",
      repoCount: 0,
      sourceKinds: [],
      versionMajor: null,
    });
    expect(page.nextCursor).toBeNull();
    expect(page.truth).toBeNull();
  });

  it("passes the abort signal through", async () => {
    const get = vi.fn(async () => ({ data: {}, error: null, truth: null }));
    const controller = new AbortController();
    await loadTerraformProviders(clientFor(get), {}, { signal: controller.signal });
    expect(get).toHaveBeenCalledWith("/api/v0/terraform/providers", {
      signal: controller.signal,
    });
  });

  it("turns 501 and 503 into envelope errors that keep their code", async () => {
    for (const [status, code] of [
      [501, "unsupported_capability"],
      [503, "backend_unavailable"],
    ] as const) {
      const get = vi.fn(async () => {
        throw new EshuApiHttpError(status, { code, message: `catalog ${status}` });
      });
      const failure = await loadTerraformProviders(clientFor(get), {}).catch(
        (error: unknown) => error,
      );
      expect(failure).toBeInstanceOf(EshuEnvelopeError);
      expect(terraformCatalogUnavailable(failure)).toEqual({ code, message: `catalog ${status}` });
    }
  });

  it("keeps other failures distinct from an unavailable catalog", async () => {
    const http = vi.fn(async () => {
      throw new EshuApiHttpError(400);
    });
    const badRequest = await loadTerraformProviders(clientFor(http), {}).catch(
      (error: unknown) => error,
    );
    expect(badRequest).toBeInstanceOf(EshuApiHttpError);
    expect(terraformCatalogUnavailable(badRequest)).toBeNull();

    const envelopeError = vi.fn(async () => ({
      data: null,
      error: { code: "demo_fixture_scope_not_covered", message: "out of scope" },
      truth: null,
    }));
    const failure = await loadTerraformModules(clientFor(envelopeError), {}).catch(
      (error: unknown) => error,
    );
    expect(failure).toBeInstanceOf(EshuEnvelopeError);
    expect(terraformCatalogUnavailable(failure)).toBeNull();
  });
});

describe("loadTerraformModules", () => {
  it("maps module rows, consumer counts, resolved repos, and grouped rollups", async () => {
    const get = vi.fn(async () => ({
      data: {
        count: 1,
        excluded_from_comparison: { by_spec_kind: {}, total: 0 },
        filters: { group_by: "source" },
        group_by: "source",
        groups: [
          {
            consumer_count: 3,
            declaration_count: 5,
            normalized_source: "registry.example.test/sample/vpc/aws",
            resolved_repo_id: "repository:modules",
            source_kind: "registry",
          },
        ],
        limit: 50,
        modules: [
          {
            consumer_count: 3,
            line_number: 4,
            module_name: "network",
            normalized_source: "registry.example.test/sample/vpc/aws",
            raw_version: "~> 5.1",
            repo_id: "repository:r1",
            source: "sample/vpc/aws",
            source_kind: "registry",
            spec_kind: "range",
            version_major: null,
          },
        ],
        partial_reasons: ["terraform_module_consumer_counts_unavailable"],
        truncated: false,
      },
      error: null,
      truth: { ...truth, capability: "terraform_catalog.modules.list" },
    }));

    const page = await loadTerraformModules(clientFor(get), { groupBy: "source", limit: 50 });

    expect(get).toHaveBeenCalledWith("/api/v0/terraform/modules?group_by=source&limit=50");
    expect(page.rows[0]).toMatchObject({
      consumerCount: 3,
      moduleName: "network",
      resolvedRepoId: "",
      specKind: "range",
      versionMajor: null,
    });
    expect(page.groups[0]).toMatchObject({
      consumerCount: 3,
      declarationCount: 5,
      resolvedRepoId: "repository:modules",
    });
    expect(page.partialReasons).toEqual(["terraform_module_consumer_counts_unavailable"]);
  });
});
