import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { loadCloudResourceSummary } from "./cloudResourceSummary";

function summaryEnvelope(data: unknown) {
  return {
    data,
    error: null,
    truth: {
      profile: "production",
      level: "exact",
      capability: "platform_impact.cloud_resource_list",
      freshness: { state: "fresh" },
    },
  };
}

function capturingClient(data: unknown): { client: EshuApiClient; paths: string[] } {
  const paths: string[] = [];
  const client = {
    get: async (path: string) => {
      paths.push(path);
      return summaryEnvelope(data);
    },
  } as unknown as EshuApiClient;
  return { client, paths };
}

describe("loadCloudResourceSummary", () => {
  it("maps the grouped summary wire shape", async () => {
    const { client, paths } = capturingClient({
      group_by: "account_id",
      total: 1234,
      groups: [
        { key: "123456789012", count: 1000 },
        { key: "unknown", count: 234 },
      ],
      count: 2,
      limit: 100,
      truncated: false,
      scope: { provider: "aws" },
    });
    const summary = await loadCloudResourceSummary(client, {
      groupBy: "account_id",
      provider: "aws",
    });
    expect(summary).toMatchObject({
      groupBy: "account_id",
      total: 1234,
      count: 2,
      limit: 100,
      truncated: false,
      scope: { provider: "aws" },
      truth: { level: "exact", freshness: "fresh", profile: "production" },
    });
    expect(summary.groups).toEqual([
      { key: "123456789012", count: 1000 },
      { key: "unknown", count: 234 },
    ]);
    const url = new URL(paths[0] ?? "", "http://x");
    expect(url.pathname).toBe("/api/v0/cloud/resources/summary");
    expect(url.searchParams.get("group_by")).toBe("account_id");
    expect(url.searchParams.get("provider")).toBe("aws");
    expect(url.searchParams.has("limit")).toBe(false);
  });

  it("forwards every shared filter and the limit", async () => {
    const { client, paths } = capturingClient({ group_by: "region", total: 0, groups: [] });
    await loadCloudResourceSummary(client, {
      groupBy: "region",
      provider: "aws",
      resourceType: "aws_s3_bucket",
      region: "us-east-1",
      accountId: "123456789012",
      serviceKind: "s3",
      state: "active",
      managementOrigin: "applied",
      owningRepoId: "repository:checkout-service",
      q: "assets",
      limit: 25,
    });
    const params = new URL(paths[0] ?? "", "http://x").searchParams;
    expect(Object.fromEntries(params.entries())).toEqual({
      group_by: "region",
      provider: "aws",
      resource_type: "aws_s3_bucket",
      region: "us-east-1",
      account_id: "123456789012",
      service_kind: "s3",
      state: "active",
      management_origin: "applied",
      owning_repo_id: "repository:checkout-service",
      q: "assets",
      limit: "25",
    });
  });

  it("does not send a short q", async () => {
    const { client, paths } = capturingClient({ group_by: "resource_type", total: 0, groups: [] });
    await loadCloudResourceSummary(client, { groupBy: "resource_type", q: "ab" });
    expect(paths[0]).not.toContain("q=");
  });

  it("keeps truncation honest and normalizes odd groups", async () => {
    const { client } = capturingClient({
      group_by: "resource_type",
      total: 900,
      groups: [
        { key: "", count: 5 },
        { key: "aws_iam_role", count: "7" },
        { key: "aws_s3_bucket", count: 0 },
        { key: "aws_lb", count: 3 },
      ],
      limit: 2,
      truncated: true,
    });
    const summary = await loadCloudResourceSummary(client, { groupBy: "resource_type" });
    expect(summary.truncated).toBe(true);
    expect(summary.total).toBe(900);
    expect(summary.groups).toEqual([
      { key: "unknown", count: 5 },
      { key: "aws_lb", count: 3 },
    ]);
  });

  it("throws on an error envelope", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "bad_request", message: "q must be at least 3 characters" },
        truth: null,
      })),
    } as unknown as EshuApiClient;
    await expect(loadCloudResourceSummary(client, { groupBy: "provider" })).rejects.toThrow(
      "q must be at least 3 characters",
    );
  });

  it("propagates transport failures", async () => {
    const client = {
      get: vi.fn(async () => {
        throw new Error("HTTP 404");
      }),
    } as unknown as EshuApiClient;
    await expect(loadCloudResourceSummary(client, { groupBy: "provider" })).rejects.toThrow(
      "HTTP 404",
    );
  });
});
