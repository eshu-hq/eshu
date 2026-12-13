import { describe, expect, it } from "vitest";

import { createDemoApiClient } from "./demoClient";
import { demoImagesResponse } from "./demoImagesFixtures";
import {
  loadImageIdentitiesPage,
  loadImageIdentityCount,
  loadImageIdentityInventoryPage,
  loadImagesPage,
  loadImageTagHistoryPage,
} from "./imageWorkbench";

describe("demoImagesFixtures", () => {
  it("serves all 5 container-image routes through createDemoApiClient with paging and filters", async () => {
    const client = createDemoApiClient();

    const img1 = await loadImagesPage(client, { limit: 2, offset: 0 });
    expect(img1.data.images).toHaveLength(2);
    expect(img1.data.truncated).toBe(true);
    expect(img1.data.nextOffset).toBe(2);

    const img2 = await loadImagesPage(client, { limit: 2, offset: img1.data.nextOffset ?? 0 });
    expect(img2.data.images).toHaveLength(2);
    expect(img2.data.truncated).toBe(false);

    const h1 = await loadImageTagHistoryPage(client, {
      repositoryId: "oci-registry://ghcr.io/sample/checkout-service",
      tag: "1.4.2",
      limit: 1,
    });
    expect(h1.data.history).toHaveLength(1);
    expect(h1.data.history[0]?.mutated).toBe(false);
    expect(h1.data.nextCursor).not.toBeNull();

    const h2 = await loadImageTagHistoryPage(client, {
      repositoryId: "oci-registry://ghcr.io/sample/checkout-service",
      tag: "1.4.2",
      limit: 1,
      cursor: h1.data.nextCursor ?? undefined,
    });
    expect(h2.data.history).toHaveLength(1);
    expect(h2.data.history[0]?.mutated).toBe(true);
    expect(h2.data.truncated).toBe(false);

    const count = await loadImageIdentityCount(client);
    expect(count.data.totalIdentities).toBe(3);
    expect(count.data.byOutcome).toEqual({ exact_digest: 2, tag_resolved: 1 });

    const inv = await loadImageIdentityInventoryPage(client, {
      groupBy: "repository_id",
      limit: 2,
      offset: 0,
    });
    expect(inv.data.buckets).toHaveLength(2);
    expect(inv.data.nextOffset).toBe(2);

    const ids = await loadImageIdentitiesPage(client, {
      sourceRepositoryId: "repository:checkout-service",
      limit: 10,
    });
    expect(ids.data.identities.map((r) => r.identityId)).toEqual(["imgid:001"]);
    expect(ids.data.sourceBridge?.imageRepositoryIds).toEqual([
      "oci-registry://ghcr.io/sample/checkout-service",
    ]);
  });

  it("enforces Go 400 validation messages across all 5 endpoints", () => {
    expect(demoImagesResponse("/api/v0/images", new URLSearchParams("limit=201"))).toEqual({
      ok: false,
      capability: "platform_impact.container_image_list",
      detail: "limit must be between 1 and 200",
    });
    expect(demoImagesResponse("/api/v0/images", new URLSearchParams("offset=-1"))).toEqual({
      ok: false,
      capability: "platform_impact.container_image_list",
      detail: "offset must be a non-negative integer",
    });
    expect(
      demoImagesResponse(
        "/api/v0/images/tag-history",
        new URLSearchParams("repository_id=bad&tag=1"),
      ),
    ).toEqual({
      ok: false,
      capability: "platform_impact.container_image_tag_history",
      detail: "repository_id and tag are required and repository_id must be an oci-registry:// id",
    });
    expect(
      demoImagesResponse(
        "/api/v0/images/tag-history",
        new URLSearchParams("repository_id=oci-registry://ghcr.io/a/b&tag=1&cursor=abc&offset=1"),
      ),
    ).toEqual({
      ok: false,
      capability: "platform_impact.container_image_tag_history",
      detail: "cursor and a non-zero offset are mutually exclusive; continue with cursor alone",
    });
    expect(
      demoImagesResponse(
        "/api/v0/supply-chain/container-images/identities/inventory",
        new URLSearchParams("group_by=bad"),
      ),
    ).toEqual({
      ok: false,
      capability: "supply_chain.container_image_identities.aggregate",
      detail: "group_by must be one of outcome, identity_strength, repository_id",
    });
    expect(
      demoImagesResponse("/api/v0/supply-chain/container-images/identities", new URLSearchParams()),
    ).toEqual({
      ok: false,
      capability: "supply_chain.container_image_identities.list",
      detail: "limit is required",
    });
    expect(
      demoImagesResponse(
        "/api/v0/supply-chain/container-images/identities",
        new URLSearchParams("limit=25"),
      ),
    ).toEqual({
      ok: false,
      capability: "supply_chain.container_image_identities.list",
      detail: "digest, image_ref, source_repository_id, repository_id, or outcome is required",
    });
    expect(
      demoImagesResponse(
        "/api/v0/supply-chain/container-images/identities",
        new URLSearchParams("limit=25&outcome=exact-digest"),
      ),
    ).toEqual({
      ok: false,
      capability: "supply_chain.container_image_identities.list",
      detail: "outcome must be exact_digest or tag_resolved",
    });
  });
});
