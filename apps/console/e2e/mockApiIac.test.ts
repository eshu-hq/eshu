import { describe, expect, it } from "vitest";

import { iacMockResponse } from "./mockApiIac.ts";
import { EshuApiClient, EshuApiHttpError } from "../src/api/client";
import { loadIacResourcesPage } from "../src/api/iacResources";
import { loadTerraformModules, loadTerraformProviders } from "../src/api/terraformCatalog";

// mockClient is a real EshuApiClient whose fetcher answers from the e2e mock
// bodies, so status codes, plain error bodies, and envelopes take the same
// parse path a live server response does.
function mockClient(): EshuApiClient {
  return new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = new URL(new Request(input).url);
      const response = iacMockResponse(url.pathname, init?.method ?? "GET", url.searchParams);
      if (response === null) throw new Error(`unmocked ${url.pathname}`);
      return Response.json(response.body, { status: response.status });
    },
  });
}

function status(path: string): number | undefined {
  const url = new URL(path, "http://mock.test");
  return iacMockResponse(url.pathname, "GET", url.searchParams)?.status;
}

describe("iacMockResponse: IaC resources", () => {
  it("ignores other paths and methods", () => {
    const params = new URLSearchParams();
    expect(iacMockResponse("/api/v0/repositories", "GET", params)).toBeNull();
    expect(iacMockResponse("/api/v0/iac/resources", "POST", params)).toBeNull();
  });

  it("serves resource rows with a three-kind summary and keyset pages", async () => {
    const client = mockClient();
    const first = await loadIacResourcesPage(client, { includeFacets: true, limit: 2 });

    expect(first.rows.map((row) => row.name)).toEqual(["aws_lb.frontend", "aws_s3_bucket.assets"]);
    expect(first.summary?.byKind).toEqual({ "data-source": 1, module: 2, resource: 3 });
    expect(first.summary?.byKind.backend).toBeUndefined();
    expect(first.nextCursor).toEqual({ afterId: "tf-demo-2", afterName: "aws_s3_bucket.assets" });

    const second = await loadIacResourcesPage(client, { cursor: first.nextCursor, limit: 2 });
    expect(second.rows.map((row) => row.name)).toEqual(['module."checkout".aws_iam_role.this']);
    expect(second.nextCursor).toBeNull();
  });

  it("serves module source/version and extended kinds with a five-kind summary", async () => {
    const client = mockClient();
    const modules = await loadIacResourcesPage(client, { kind: "module", limit: 50 });
    expect(modules.rows.find((row) => row.name === "vpc")).toMatchObject({
      source: "sample/vpc/aws",
      version: "5.1.2",
    });

    const state = await loadIacResourcesPage(client, {
      includeFacets: true,
      kind: "state-resource",
      limit: 50,
    });
    expect(state.kind).toBe("state-resource");
    expect(state.rows).toHaveLength(1);
    expect(state.summary?.byKind).toMatchObject({ backend: 1, "state-resource": 1 });

    const backends = await loadIacResourcesPage(client, { kind: "backend", limit: 50 });
    expect(backends.rows.map((row) => row.name)).toEqual(["s3"]);
  });

  it("filters by search, module address, and repository server-side", async () => {
    const client = mockClient();
    const search = await loadIacResourcesPage(client, { limit: 50, query: "storage.tf" });
    expect(search.rows.map((row) => row.name)).toEqual(["aws_s3_bucket.assets"]);
    const member = await loadIacResourcesPage(client, { limit: 50, module: "checkout" });
    expect(member.rows.map((row) => row.id)).toEqual(["tf-demo-1"]);
    const repo = await loadIacResourcesPage(client, {
      limit: 50,
      repository: "repository:infra-config",
    });
    expect(repo.rows.map((row) => row.id)).toEqual(["tf-demo-3"]);
  });

  it("rejects an unknown kind and an out-of-range limit like the Go handler", async () => {
    expect(status("/api/v0/iac/resources?kind=provider")).toBe(400);
    expect(status("/api/v0/iac/resources?limit=0")).toBe(400);
    expect(status("/api/v0/iac/resources?limit=201")).toBe(400);
    expect(status("/api/v0/iac/resources?limit=abc")).toBe(400);
    expect(status("/api/v0/iac/resources")).toBe(200);
    await expect(mockClient().get("/api/v0/iac/resources?kind=provider")).rejects.toBeInstanceOf(
      EshuApiHttpError,
    );
  });
});

describe("iacMockResponse: Terraform catalogs", () => {
  it("serves provider declarations, grouped rollups, and comparison exclusions", async () => {
    const client = mockClient();
    const all = await loadTerraformProviders(client, {});
    expect(all.count).toBe(9);
    expect(all.rows.some((row) => row.sourceKind === "applied_state" && row.repoId === "")).toBe(
      true,
    );
    const shortAws = await loadTerraformProviders(client, { providerSource: "aws" });
    expect(shortAws.count).toBe(6);
    expect(shortAws.filters.provider_source).toBe("registry.terraform.io/hashicorp/aws");

    const grouped = await loadTerraformProviders(client, { groupBy: "provider_source" });
    expect(grouped.rows).toEqual([]);
    expect(grouped.groups.find((group) => group.providerSource.endsWith("/aws"))).toMatchObject({
      declarationCount: 6,
      exactCount: 3,
      maxVersion: "5.42.0",
      minVersion: "4.67.0",
      repoCount: 2,
    });

    const skew = await loadTerraformProviders(client, {
      comparison: { major: 5, mode: "major_below" },
    });
    expect(skew.rows.map((row) => row.rawVersion)).toEqual(["4.67.0", "4.67", "3.6.0"]);
    expect(skew.excluded).toEqual({ bySpecKind: { range: 2, unresolved: 1 }, total: 3 });
    expect(skew.filters.version_below).toBe("5");
    expect(skew.partialReasons).toEqual([
      "terraform_provider_range_specs_excluded",
      "terraform_provider_unresolved_specs_excluded",
    ]);
  });

  it("pages with a group_by-bound opaque cursor", async () => {
    const client = mockClient();
    const first = await loadTerraformProviders(client, { limit: 4 });
    expect(first.truncated).toBe(true);
    expect(first.nextCursor).not.toBeNull();
    const second = await loadTerraformProviders(client, { cursor: first.nextCursor, limit: 4 });
    expect(second.rows).toHaveLength(4);
    expect(second.rows[0]?.relativePath).not.toBe(first.rows[0]?.relativePath);

    const cursor = encodeURIComponent(first.nextCursor ?? "");
    expect(status(`/api/v0/terraform/providers?group_by=repo&cursor=${cursor}`)).toBe(400);
    expect(status("/api/v0/terraform/providers?cursor=not-a-cursor")).toBe(400);
  });

  it("serves modules with consumer counts, resolved repos, and grouped rollups", async () => {
    const client = mockClient();
    const modules = await loadTerraformModules(client, {});
    expect(modules.rows.find((row) => row.moduleName === "network")).toMatchObject({
      consumerCount: 2,
      resolvedRepoId: "repository:platform-modules",
      sourceKind: "git",
    });
    const bySource = await loadTerraformModules(client, { groupBy: "source" });
    expect(bySource.groups.find((group) => group.sourceKind === "registry")).toMatchObject({
      consumerCount: 3,
      declarationCount: 3,
    });
    const skew = await loadTerraformModules(client, { versionBelow: "5" });
    expect(skew.excluded.bySpecKind).toEqual({ range: 1, unresolved: 1 });
  });

  it("validates catalog parameters like terraform/catalog/request.go", () => {
    for (const path of [
      "/api/v0/terraform/providers?source_kind=registry",
      "/api/v0/terraform/providers?group_by=source",
      "/api/v0/terraform/providers?version_below=5&major_below=4",
      "/api/v0/terraform/providers?major_below=5.1",
      "/api/v0/terraform/providers?version_below=1.2.3.4",
      "/api/v0/terraform/providers?limit=0",
      "/api/v0/terraform/modules?source_kind=lockfile",
      "/api/v0/terraform/modules?group_by=version",
      "/api/v0/terraform/modules?limit=201",
      `/api/v0/terraform/modules?source=${"a".repeat(513)}`,
    ]) {
      expect(status(path), path).toBe(400);
    }
    expect(status("/api/v0/terraform/providers?limit=200")).toBe(200);
    const plain = iacMockResponse(
      "/api/v0/terraform/providers",
      "GET",
      new URLSearchParams("group_by=source"),
    );
    expect(plain?.body).toEqual({
      detail: "group_by must be one of none, provider_source, version, repo",
      error: "Bad Request",
    });
  });
});
