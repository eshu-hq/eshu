import { describe, expect, it } from "vitest";

import { loadCloudInventory } from "../src/api/cloudInventory";
import { loadCloudResources } from "../src/api/cloudResources";
import { loadCloudResourceSummary } from "../src/api/cloudResourceSummary";
import type { EshuApiClient } from "../src/api/client";
import { MOCK_CLOUD_RESOURCES, cloudMockBody } from "./mockApiCloud.ts";

// mockClient routes the console loaders through the e2e mock bodies, so the
// test proves the mocks parse the way a live response does.
function mockClient(): EshuApiClient {
  return {
    get: async (path: string) => {
      const url = new URL(path, "http://mock.test");
      const body = cloudMockBody(url.pathname, "GET", url.searchParams);
      if (body === null) throw new Error(`unmocked ${path}`);
      return body;
    },
  } as unknown as EshuApiClient;
}

describe("cloudMockBody", () => {
  it("ignores other paths and methods", () => {
    expect(cloudMockBody("/api/v0/repositories", "GET", new URLSearchParams())).toBeNull();
    expect(cloudMockBody("/api/v0/cloud/resources", "POST", new URLSearchParams())).toBeNull();
  });

  it("serves resources in the real wire shape so no row is dropped", async () => {
    const page = await loadCloudResources(mockClient(), { limit: 50 });
    expect(page.rows).toHaveLength(MOCK_CLOUD_RESOURCES.length);
    expect(page.rows.every((row) => row.id !== "" && row.name !== "")).toBe(true);
    const owned = page.rows.find((row) => row.name === "checkout-assets");
    expect(owned).toMatchObject({
      resourceType: "aws_s3_bucket",
      accountId: "demo-account",
      managementOrigin: "declared",
      owningRepoId: "repository:checkout-service",
      attributes: { tier: "demo" },
    });
    expect(owned?.terraformStateAddress).toContain("aws_s3_bucket");
  });

  it("honors filters and q search", async () => {
    const client = mockClient();
    const byRegion = await loadCloudResources(client, { limit: 50, region: "us-west-2" });
    expect(byRegion.rows.map((row) => row.name)).toEqual(["ledger-archive"]);
    const byOrigin = await loadCloudResources(client, { limit: 50, managementOrigin: "observed" });
    expect(byOrigin.rows.map((row) => row.name)).toEqual(["checkout-task"]);
    const byQuery = await loadCloudResources(client, { limit: 50, q: "checkout" });
    expect(byQuery.rows.map((row) => row.name).sort()).toEqual([
      "checkout-assets",
      "checkout-task",
    ]);
    const byService = await loadCloudResources(client, { limit: 50, q: "elasticloadbalancing" });
    expect(byService.rows.map((row) => row.name)).toEqual(["frontend"]);
    const byOwner = await loadCloudResources(client, {
      limit: 50,
      owningRepoId: "repository:payments-api",
    });
    expect(byOwner.rows.map((row) => row.name)).toEqual(["payments-runtime"]);
  });

  it("keyset-pages in (resource_type, id) order without repeats", async () => {
    const client = mockClient();
    const first = await loadCloudResources(client, { limit: 2 });
    expect(first.truncated).toBe(true);
    expect(first.nextCursor).not.toBeNull();
    const second = await loadCloudResources(client, {
      limit: 2,
      cursor: first.nextCursor ?? undefined,
    });
    const third = await loadCloudResources(client, {
      limit: 2,
      cursor: second.nextCursor ?? undefined,
    });
    const ids = [...first.rows, ...second.rows, ...third.rows].map((row) => row.id);
    expect(new Set(ids).size).toBe(MOCK_CLOUD_RESOURCES.length);
    expect(third.nextCursor).toBeNull();
  });

  it("serves grouped summaries for the same filter scope", async () => {
    const client = mockClient();
    const byType = await loadCloudResourceSummary(client, { groupBy: "resource_type" });
    expect(byType.total).toBe(MOCK_CLOUD_RESOURCES.length);
    expect(byType.groups[0]).toEqual({ key: "aws_iam_role", count: 2 });
    const byRegion = await loadCloudResourceSummary(client, {
      groupBy: "region",
      resourceType: "aws_s3_bucket",
    });
    expect(byRegion.total).toBe(2);
    expect(byRegion.scope).toEqual({ resource_type: "aws_s3_bucket" });
    const limited = await loadCloudResourceSummary(client, { groupBy: "resource_type", limit: 1 });
    expect(limited.truncated).toBe(true);
    expect(limited.groups).toHaveLength(1);
  });

  it("rejects requests the real server rejects", async () => {
    const client = mockClient();
    await expect(loadCloudResources(client, { limit: 50, q: "abc" })).resolves.toBeDefined();
    const short = cloudMockBody("/api/v0/cloud/resources", "GET", new URLSearchParams("q=ab"));
    expect(short?.error).toMatchObject({ message: "q must be at least 3 characters" });
    const badGroup = cloudMockBody(
      "/api/v0/cloud/resources/summary",
      "GET",
      new URLSearchParams("group_by=bogus"),
    );
    expect(badGroup?.error).not.toBeNull();
    const protoGroup = cloudMockBody(
      "/api/v0/cloud/resources/summary",
      "GET",
      new URLSearchParams("group_by=constructor"),
    );
    expect(protoGroup?.error).not.toBeNull();
    const halfCursor = cloudMockBody(
      "/api/v0/cloud/resources",
      "GET",
      new URLSearchParams("after_id=r1"),
    );
    expect(halfCursor?.error).toMatchObject({
      message: "after_resource_type and after_id must be provided together",
    });
    const emptyAfterId = cloudMockBody(
      "/api/v0/cloud/resources",
      "GET",
      new URLSearchParams("after_resource_type=aws_lb&after_id="),
    );
    expect(emptyAfterId?.error).toMatchObject({ message: "after_id must not be empty" });
  });

  it("serves the canonical inventory with filters and cursor paging", async () => {
    const client = mockClient();
    const all = await loadCloudInventory(client, { limit: 50 });
    expect(all.rows).toHaveLength(MOCK_CLOUD_RESOURCES.length);
    const first = await loadCloudInventory(client, { limit: 3 });
    expect(first.truncated).toBe(true);
    const second = await loadCloudInventory(client, { limit: 3, cursor: first.nextCursor });
    expect(second.rows).toHaveLength(MOCK_CLOUD_RESOURCES.length - 3);
    expect(second.truncated).toBe(false);
    const observed = await loadCloudInventory(client, { limit: 50, managementOrigin: "observed" });
    expect(observed.rows.map((row) => row.sourceState)).toEqual(["observed_only"]);
    const missingProvider = cloudMockBody(
      "/api/v0/cloud/inventory",
      "GET",
      new URLSearchParams("account_id=demo-account"),
    );
    expect(missingProvider?.error).toMatchObject({
      message: expect.stringContaining("account_id requires provider"),
    });
    const mismatchProvider = cloudMockBody(
      "/api/v0/cloud/inventory",
      "GET",
      new URLSearchParams("provider=gcp&account_id=demo-account"),
    );
    expect(mismatchProvider?.error).toMatchObject({
      message: expect.stringContaining("account_id requires provider=aws or cloudflare"),
    });
    const gcpProject = cloudMockBody(
      "/api/v0/cloud/inventory",
      "GET",
      new URLSearchParams("provider=gcp&project_id=demo-proj"),
    );
    expect(gcpProject?.error).toBeNull();
  });
});
