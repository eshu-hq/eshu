import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  boundedAttributes,
  cloudResourceCursorKey,
  isSendableCloudQuery,
  loadCloudResources,
} from "./cloudResources";

// The cloud-resource adapter must:
// - map the real GET /api/v0/cloud/resources envelope into typed rows
// - forward provider/resource_type/region/account_id filters and the keyset
//   cursor as query params (after_resource_type + after_id), not SKIP/offset
// - surface next_cursor + truncated for pagination
// - capture truth.level / freshness so the page can render chips
// - never fabricate rows: an unavailable endpoint propagates as a thrown error
describe("loadCloudResources", () => {
  function fakeClient(capture: { path?: string }): EshuApiClient {
    return {
      get: async (path: string) => {
        capture.path = path;
        return {
          data: {
            resources: [
              {
                id: "aws:iam-role:r1",
                resource_type: "aws_iam_role",
                name: "role-a",
                provider: "aws",
                region: "us-east-1",
                account_id: "123456789012",
                arn: "arn:aws:iam::123456789012:role/role-a",
                service_name: "iam",
                state: "active",
              },
            ],
            count: 1,
            limit: 50,
            truncated: true,
            next_cursor: { after_resource_type: "aws_iam_role", after_id: "aws:iam-role:r1" },
            scope: { provider: "aws" },
          },
          error: null,
          truth: {
            profile: "production",
            level: "exact",
            capability: "platform_impact.cloud_resource_list",
            freshness: { state: "fresh" },
          },
        };
      },
    } as unknown as EshuApiClient;
  }

  it("maps the envelope into typed rows with truth and pagination", async () => {
    const capture: { path?: string } = {};
    const page = await loadCloudResources(fakeClient(capture), { limit: 50 });

    expect(page.rows).toHaveLength(1);
    expect(page.rows[0]).toMatchObject({
      id: "aws:iam-role:r1",
      resourceType: "aws_iam_role",
      name: "role-a",
      provider: "aws",
      region: "us-east-1",
      accountId: "123456789012",
      serviceName: "iam",
      state: "active",
    });
    expect(page.truncated).toBe(true);
    expect(page.nextCursor).toEqual({
      afterResourceType: "aws_iam_role",
      afterId: "aws:iam-role:r1",
    });
    expect(page.truth.level).toBe("exact");
    expect(page.truth.freshness).toBe("fresh");
  });

  it("forwards filters and keyset cursor as query params, never offset", async () => {
    const capture: { path?: string } = {};
    await loadCloudResources(fakeClient(capture), {
      limit: 25,
      provider: "aws",
      resourceType: "aws_s3_bucket",
      region: "us-west-2",
      accountId: "1234",
      cursor: { afterResourceType: "aws_iam_role", afterId: "aws:iam-role:r1" },
    });

    const path = capture.path ?? "";
    expect(path).toContain("/api/v0/cloud/resources");
    expect(path).toContain("limit=25");
    expect(path).toContain("provider=aws");
    expect(path).toContain("resource_type=aws_s3_bucket");
    expect(path).toContain("region=us-west-2");
    expect(path).toContain("account_id=1234");
    expect(path).toContain("after_resource_type=aws_iam_role");
    expect(path).toContain("after_id=aws%3Aiam-role%3Ar1");
    expect(path).not.toContain("offset");
    expect(path).not.toContain("skip");
  });

  it("omits empty filters from the query string", async () => {
    const capture: { path?: string } = {};
    await loadCloudResources(fakeClient(capture), { limit: 50 });
    const path = capture.path ?? "";
    expect(path).not.toContain("provider=");
    expect(path).not.toContain("after_id=");
  });

  it("omits an incomplete keyset cursor when afterId is empty", async () => {
    const capture: { path?: string } = {};
    await loadCloudResources(fakeClient(capture), {
      limit: 50,
      cursor: { afterResourceType: "aws_iam_role", afterId: "" },
    });
    const path = capture.path ?? "";
    expect(path).not.toContain("after_resource_type=");
    expect(path).not.toContain("after_id=");
  });

  it("propagates a thrown error rather than fabricating an empty page", async () => {
    const client = {
      get: vi.fn(async () => {
        throw new Error("HTTP 503");
      }),
    } as unknown as EshuApiClient;
    await expect(loadCloudResources(client, { limit: 50 })).rejects.toThrow("HTTP 503");
  });

  it("propagates an Eshu error envelope rather than rendering an empty page", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: {
          code: "unsupported_runtime_profile",
          message: "cloud resource list is unavailable in this profile",
          capability: "platform_impact.cloud_resource_list",
        },
        truth: null,
      })),
    } as unknown as EshuApiClient;

    await expect(loadCloudResources(client, { limit: 50 })).rejects.toThrow(
      "unsupported_runtime_profile",
    );
  });

  it("parses the enriched IaC ownership fields and bounded attributes", async () => {
    const client = {
      get: async () => ({
        data: {
          resources: [
            {
              id: "aws:lambda:fn",
              resource_type: "aws_lambda_function",
              service_kind: "lambda",
              management_origin: "declared",
              owning_repo_id: "repository:checkout-service",
              terraform_state_address: "module.checkout.aws_lambda_function.api",
              attributes: {
                runtime: "nodejs20.x",
                memory_mb: 512,
                tracing: true,
                tags: { a: "b" },
              },
            },
          ],
          count: 1,
          limit: 50,
          truncated: false,
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;
    const page = await loadCloudResources(client, { limit: 50 });
    expect(page.rows[0]).toMatchObject({
      serviceKind: "lambda",
      managementOrigin: "declared",
      owningRepoId: "repository:checkout-service",
      terraformStateAddress: "module.checkout.aws_lambda_function.api",
      attributes: { memory_mb: "512", runtime: "nodejs20.x", tags: '{"a":"b"}', tracing: "true" },
    });
    expect(page.nextCursor).toBeNull();
  });

  it("defaults enriched fields to empty values on older servers", async () => {
    const capture: { path?: string } = {};
    const page = await loadCloudResources(fakeClient(capture), { limit: 50 });
    expect(page.rows[0]).toMatchObject({
      serviceKind: "",
      managementOrigin: "",
      owningRepoId: "",
      terraformStateAddress: "",
      attributes: {},
    });
  });

  it("forwards every server-side filter, trimmed", async () => {
    const capture: { path?: string } = {};
    await loadCloudResources(fakeClient(capture), {
      limit: 50,
      serviceKind: " lambda ",
      state: "active",
      managementOrigin: "observed",
      owningRepoId: "repository:checkout-service",
      q: "  checkout ",
    });
    const params = new URL(capture.path ?? "", "http://x").searchParams;
    expect(params.get("service_kind")).toBe("lambda");
    expect(params.get("state")).toBe("active");
    expect(params.get("management_origin")).toBe("observed");
    expect(params.get("owning_repo_id")).toBe("repository:checkout-service");
    expect(params.get("q")).toBe("checkout");
  });

  it("never sends a 1-2 character q the server would reject with 400", async () => {
    for (const q of ["a", "ab", "  ab  ", "\u{1F600}\u{1F600}"]) {
      const capture: { path?: string } = {};
      await loadCloudResources(fakeClient(capture), { limit: 50, q });
      expect(capture.path ?? "").not.toContain("q=");
    }
    expect(isSendableCloudQuery("abc")).toBe(true);
    expect(isSendableCloudQuery("\u{1F600}\u{1F600}\u{1F600}")).toBe(true);
    expect(isSendableCloudQuery("")).toBe(false);
    expect(isSendableCloudQuery(undefined)).toBe(false);
  });

  it("drops an unknown management_origin instead of sending a 400", async () => {
    const capture: { path?: string } = {};
    await loadCloudResources(fakeClient(capture), {
      limit: 50,
      managementOrigin: "terraform" as never,
    });
    expect(capture.path ?? "").not.toContain("management_origin");
  });

  it("preserves cursor paging when afterResourceType is empty and afterId is non-empty", async () => {
    const capture: { path?: string } = {};
    await loadCloudResources(fakeClient(capture), {
      limit: 50,
      cursor: { afterResourceType: "", afterId: "cloud:untyped-9" },
    });
    const params = new URL(capture.path ?? "", "http://x").searchParams;
    expect(params.has("after_resource_type")).toBe(true);
    expect(params.get("after_resource_type")).toBe("");
    expect(params.get("after_id")).toBe("cloud:untyped-9");
  });
});

describe("boundedAttributes", () => {
  it("drops nulls, empty keys and non-object input", () => {
    expect(boundedAttributes(null)).toEqual({});
    expect(boundedAttributes(["a"])).toEqual({});
    expect(boundedAttributes({ "": "x", " ": "y", a: null, b: undefined, c: "" })).toEqual({});
  });

  it("caps value length and key count", () => {
    const long = "x".repeat(500);
    const value = boundedAttributes({ long });
    expect(value.long.length).toBe(240);
    expect(value.long.endsWith("…")).toBe(true);
    const many = Object.fromEntries(
      Array.from({ length: 80 }, (_, i) => [`k${String(i).padStart(2, "0")}`, i]),
    );
    expect(Object.keys(boundedAttributes(many))).toHaveLength(50);
  });

  it("sorts non-empty keys deterministically for plain object inputs", () => {
    expect(
      Object.keys(boundedAttributes({ zone: "us-east-1a", account: "123", env: "prod" })),
    ).toEqual(["account", "env", "zone"]);
  });
});

describe("cloudResourceCursorKey", () => {
  it("is empty for the first page and distinct per cursor", () => {
    expect(cloudResourceCursorKey(null)).toBe("");
    expect(cloudResourceCursorKey({ afterResourceType: "a", afterId: "b" })).not.toBe(
      cloudResourceCursorKey({ afterResourceType: "a", afterId: "c" }),
    );
  });
});
