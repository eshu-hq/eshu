import { describe, expect, it } from "vitest";

import { EshuApiClient } from "../src/api/client";
import {
  loadImageIdentitiesPage,
  loadImageIdentityCount,
  loadImageIdentityInventoryPage,
  loadImagesPage,
  loadImageTagHistoryPage,
} from "../src/api/imageWorkbench";
import { inspectionRequest } from "../src/test/inspectionRequest";
import { imagesMockResponse } from "./mockApiImages.ts";

function mockClient(): EshuApiClient {
  return new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = inspectionRequest(input, init);
      const url = new URL(req.url);
      const result = imagesMockResponse(url.pathname, req.method, url.searchParams);
      if (result === null) {
        return Response.json(
          { detail: `unmocked ${url.pathname}`, error: "Not Found" },
          { status: 404 },
        );
      }
      return Response.json(result.body, { status: result.status });
    },
  });
}

describe("imagesMockResponse", () => {
  it("ignores non-GET methods and unrelated paths", () => {
    expect(imagesMockResponse("/api/v0/images", "POST", new URLSearchParams())).toBeNull();
    expect(imagesMockResponse("/api/v0/other", "GET", new URLSearchParams())).toBeNull();
  });

  it("serves OCI images, sealed string cursor tag history, aggregates, and keyset identities", async () => {
    const client = mockClient();

    const imgs = await loadImagesPage(client, { limit: 2, offset: 0 });
    expect(imgs.truth?.basis).toBe("authoritative_graph");
    expect(imgs.data.images).toHaveLength(2);
    expect(imgs.data.nextOffset).toBe(2);

    const exactMiss = await loadImagesPage(client, { tag: "LATEST" });
    expect(exactMiss.data.images).toEqual([]);

    const hist1 = await loadImageTagHistoryPage(client, {
      repositoryId: "oci-registry://ghcr.io/sample/checkout-service",
      tag: "1.4.2",
      limit: 1,
    });
    expect(hist1.data.nextCursor).toBeTruthy();
    const hist2 = await loadImageTagHistoryPage(client, {
      repositoryId: "oci-registry://ghcr.io/sample/checkout-service",
      tag: "1.4.2",
      limit: 1,
      cursor: hist1.data.nextCursor ?? undefined,
    });
    expect(hist2.data.history[0]?.mutated).toBe(true);
    expect(hist2.data.truncated).toBe(false);

    const count = await loadImageIdentityCount(client);
    expect(count.truth?.basis).toBe("semantic_facts");
    expect(count.data.totalIdentities).toBe(3);

    const inv = await loadImageIdentityInventoryPage(client, { groupBy: "outcome" });
    expect(inv.data.buckets[0]).toEqual({ dimension: "outcome", value: "exact_digest", count: 2 });

    const p1 = await loadImageIdentitiesPage(client, { outcome: "exact_digest", limit: 1 });
    expect(p1.data.identities.map((r) => r.identityId)).toEqual(["imgid:001"]);
    expect(p1.data.nextCursor).toBe("imgid:001");

    const p2 = await loadImageIdentitiesPage(client, {
      outcome: "exact_digest",
      limit: 1,
      afterIdentityId: p1.data.nextCursor ?? undefined,
    });
    expect(p2.data.identities.map((r) => r.identityId)).toEqual(["imgid:002"]);
    expect(p2.data.truncated).toBe(false);
  });

  it("returns Go-parity plain 400 WriteError responses preserved through EshuApiClient", async () => {
    const client = mockClient();

    await expect(
      loadImageTagHistoryPage(client, { repositoryId: "ghcr.io/missing-scheme", tag: "1.4.2" }),
    ).rejects.toThrow(
      "repository_id and tag are required and repository_id must be an oci-registry:// id",
    );

    await expect(loadImageIdentitiesPage(client, { limit: 25 })).rejects.toThrow(
      "digest, image_ref, source_repository_id, repository_id, or outcome is required",
    );

    await expect(
      loadImageIdentitiesPage(client, { limit: 25, outcome: "bad_outcome" }),
    ).rejects.toThrow("outcome must be exact_digest or tag_resolved");

    expect(
      imagesMockResponse(
        "/api/v0/supply-chain/container-images/identities/inventory",
        "GET",
        new URLSearchParams("limit=501"),
      ),
    ).toEqual({
      status: 400,
      body: { error: "Bad Request", detail: "limit exceeds maximum" },
    });

    expect(
      imagesMockResponse(
        "/api/v0/supply-chain/container-images/identities/inventory",
        "GET",
        new URLSearchParams("offset=10001"),
      ),
    ).toEqual({
      status: 400,
      body: { error: "Bad Request", detail: "offset exceeds maximum" },
    });
  });
});
